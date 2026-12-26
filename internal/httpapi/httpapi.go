package httpapi

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/permissions"
)

// OwnerAccess requires a live, device-bound owner session and request.
// The caller still checks origin, CSRF and operation-specific grants.
func OwnerAccess(r *http.Request, authenticated bool) bool {
	return permissions.Evaluate(permissions.OwnerAccess, permissions.Evidence{
		permissions.Session: permissions.Check(authenticated), permissions.Activity: permissions.Check(r.Context().Err() == nil),
	}).Effect == permissions.Allow
}

// SetSecurityHeaders applies Fased's default strict browser CSP, isolation, and framing headers.
func SetSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-src https://www.youtube-nocookie.com; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
}

// IsLoopbackHost reports whether host parses as a loopback IP literal.
func IsLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidatePublicOrigin validates an HTTPS public origin without credentials, path, query, or fragment.
func ValidatePublicOrigin(publicOrigin string) (string, string, error) {
	parsed, err := url.Parse(publicOrigin)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", errors.New("public origin must be an exact HTTPS origin without credentials or a path")
	}
	return strings.TrimSuffix(publicOrigin, "/"), parsed.Host, nil
}

func RequireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	return true
}

// WebAuthnOrigin uses the browser origin admitted by the host. A forwarded
// scheme or another configured listener cannot select the relying party.
func WebAuthnOrigin(r *http.Request, allowed map[string]bool) (string, string, error) {
	origin := r.Header.Get("Origin")
	u, err := url.Parse(origin)
	if err != nil || !allowed[origin] || len(r.Header.Values("Origin")) != 1 ||
		u.Hostname() == "" || !strings.EqualFold(u.Host, r.Host) || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "localhost")) {
		return "", "", errors.New("origin not permitted for WebAuthn")
	}
	return strings.ToLower(u.Hostname()), origin, nil
}

var jsonBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 1024))
	},
}

// WriteJSON encodes value as UTF-8 application/json with HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, value any) {
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	encErr := json.NewEncoder(buf).Encode(value)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if encErr == nil {
		if w.Header().Get("Content-Encoding") == "" {
			w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
		}
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	} else {
		w.WriteHeader(status)
	}
	if buf.Cap() <= 64*1024 {
		buf.Reset()
		jsonBufPool.Put(buf)
	}
}

const gzipMinBytes = 1024

var gzipWriterPool = sync.Pool{
	New: func() any {
		zw, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return zw
	},
}

func isStreamingAPIPath(p string) bool {
	switch p {
	case "/api/v1/stream",
		"/api/v1/stream/sse",
		"/api/v1/market/stream",
		"/api/v1/intel/stream",
		"/api/v1/automation/stream",
		"/api/v1/tasks/stream",
		"/api/v1/mining/stream":
		return true
	default:
		return false
	}
}

func isCompressibleContentType(ct string) bool {
	if ct == "" {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(ct))
	if idx := strings.IndexByte(lower, ';'); idx >= 0 {
		lower = strings.TrimSpace(lower[:idx])
	}
	switch lower {
	case "text/event-stream",
		"application/gzip",
		"application/x-gzip",
		"application/zip",
		"application/octet-stream",
		"image/png",
		"image/jpeg",
		"image/webp",
		"image/gif",
		"font/woff2":
		return false
	default:
		return true
	}
}

func appendVaryAcceptEncoding(h http.Header) {
	for _, existing := range h.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "Accept-Encoding") {
				return
			}
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

type gzipResponseWriter struct {
	w           http.ResponseWriter
	status      int
	wroteHeader bool
	decided     bool
	useGzip     bool
	buf         bytes.Buffer
	gz          *gzip.Writer
}

func (g *gzipResponseWriter) Header() http.Header {
	return g.w.Header()
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.w
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.status = code
	g.wroteHeader = true
	if code < 200 || code == http.StatusAccepted || code == http.StatusNoContent || code == http.StatusNotModified {
		g.commitRaw()
	}
}

func (g *gzipResponseWriter) canCompressLocked() bool {
	status := g.status
	if status == 0 {
		status = http.StatusOK
	}
	if status < 200 || status == http.StatusAccepted || status == http.StatusNoContent || status == http.StatusNotModified {
		return false
	}
	hdr := g.w.Header()
	if hdr.Get("Content-Encoding") != "" || hdr.Get("ETag") != "" {
		return false
	}
	return isCompressibleContentType(hdr.Get("Content-Type"))
}

func (g *gzipResponseWriter) commitRaw() {
	if g.decided {
		return
	}
	g.decided = true
	g.useGzip = false
	status := g.status
	if status == 0 {
		status = http.StatusOK
	}
	g.w.WriteHeader(status)
	if g.buf.Len() > 0 {
		_, _ = g.w.Write(g.buf.Bytes())
		g.buf.Reset()
	}
}

func (g *gzipResponseWriter) commitGzip() {
	if g.decided {
		return
	}
	g.decided = true
	g.useGzip = true
	status := g.status
	if status == 0 {
		status = http.StatusOK
	}
	hdr := g.w.Header()
	hdr.Del("Content-Length")
	hdr.Set("Content-Encoding", "gzip")
	appendVaryAcceptEncoding(hdr)
	g.w.WriteHeader(status)
	zw := gzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(g.w)
	g.gz = zw
	if g.buf.Len() > 0 {
		_, _ = g.gz.Write(g.buf.Bytes())
		g.buf.Reset()
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.status = http.StatusOK
		g.wroteHeader = true
	}
	if g.decided {
		if g.useGzip {
			return g.gz.Write(p)
		}
		return g.w.Write(p)
	}
	if !g.canCompressLocked() {
		g.commitRaw()
		return g.w.Write(p)
	}
	if g.buf.Len()+len(p) > gzipMinBytes {
		g.commitGzip()
		return g.gz.Write(p)
	}
	return g.buf.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if !g.decided {
		// Streaming responses (e.g. POST SSE turns) call Flush early; commit uncompressed immediately.
		g.commitRaw()
	} else if g.useGzip && g.gz != nil {
		_ = g.gz.Flush()
	}
	if fl, ok := g.w.(http.Flusher); ok {
		fl.Flush()
	}
}

func (g *gzipResponseWriter) Close() {
	if !g.decided {
		if g.wroteHeader || g.buf.Len() > 0 {
			g.commitRaw()
		}
		return
	}
	if g.useGzip && g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}

// WrapGzip executes fn with transparent gzip compression for compressible responses > 1 KiB
// when the client advertises Accept-Encoding: gzip. Streaming, WebSocket, HEAD, and small/binary
// responses bypass compression with zero overhead.
func WrapGzip(w http.ResponseWriter, r *http.Request, fn func(http.ResponseWriter, *http.Request)) {
	if r == nil ||
		r.Method == http.MethodHead ||
		!acceptsGzip(r) ||
		r.Header.Get("Upgrade") != "" ||
		strings.Contains(r.Header.Get("Accept"), "text/event-stream") ||
		isStreamingAPIPath(r.URL.Path) {
		fn(w, r)
		return
	}
	gw := &gzipResponseWriter{w: w}
	defer gw.Close()
	fn(gw, r)
}

// WriteError writes a JSON {"error": message} response body.
func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, map[string]string{"error": message})
}

// DecodeStrictJSON enforces maxBytes body bounds, rejects unknown JSON fields, and rejects trailing tokens.
func DecodeStrictJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid JSON request")
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		WriteError(w, http.StatusBadRequest, "one JSON object required")
		return false
	}
	return true
}

const maxDecompressedAssetBytes = 16 << 20

func acceptsGzip(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, header := range r.Header.Values("Accept-Encoding") {
		for _, item := range strings.Split(header, ",") {
			token := strings.TrimSpace(item)
			if token == "" {
				continue
			}
			parts := strings.Split(token, ";")
			name := strings.TrimSpace(parts[0])
			if !strings.EqualFold(name, "gzip") {
				continue
			}
			allowed := true
			for _, param := range parts[1:] {
				kv := strings.SplitN(strings.TrimSpace(param), "=", 2)
				if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
					if q, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64); err == nil && q <= 0 {
						allowed = false
					}
				}
			}
			if allowed {
				return true
			}
		}
	}
	return false
}

func staticContentType(clean string) string {
	ext := strings.ToLower(path.Ext(clean))
	if kind := mime.TypeByExtension(ext); kind != "" {
		return kind
	}
	switch ext {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".woff2":
		return "font/woff2"
	default:
		return ""
	}
}

type cachedPlainAsset struct {
	plain []byte
	etag  string
}

var (
	decompressedAssetCacheMu sync.RWMutex
	decompressedAssetCache   = make(map[[32]byte]cachedPlainAsset, 64)
)

const maxDecompressedAssetCacheEntries = 256

func gunzipAssetCached(gzData []byte) ([]byte, string, error) {
	key := sha256.Sum256(gzData)
	decompressedAssetCacheMu.RLock()
	if hit, ok := decompressedAssetCache[key]; ok {
		decompressedAssetCacheMu.RUnlock()
		return hit.plain, hit.etag, nil
	}
	decompressedAssetCacheMu.RUnlock()

	plain, err := gunzipAsset(gzData)
	if err != nil {
		return nil, "", err
	}
	etag := staticAssetETag(plain, "")

	decompressedAssetCacheMu.Lock()
	if len(decompressedAssetCache) >= maxDecompressedAssetCacheEntries {
		clear(decompressedAssetCache)
	}
	decompressedAssetCache[key] = cachedPlainAsset{plain: plain, etag: etag}
	decompressedAssetCacheMu.Unlock()
	return plain, etag, nil
}

func gunzipAsset(gzData []byte) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(gzData))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	plain, err := io.ReadAll(io.LimitReader(gr, maxDecompressedAssetBytes+1))
	if err != nil {
		return nil, err
	}
	if len(plain) > maxDecompressedAssetBytes {
		return nil, errors.New("decompressed asset exceeds limit")
	}
	return plain, nil
}

func staticAssetETag(data []byte, suffix string) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:8]) + suffix + `"`
}

func ifNoneMatchMatches(headerVal, etag string) bool {
	if headerVal == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(headerVal, ",") {
		tok := strings.TrimSpace(part)
		if tok == "*" {
			return true
		}
		tok = strings.TrimPrefix(tok, "W/")
		if tok == etag {
			return true
		}
	}
	return false
}

func setStaticCacheHeaders(w http.ResponseWriter, clean string, forceNoStore bool, rawForETag []byte, etagSuffix string) (etag string) {
	return setStaticCacheHeadersWithETag(w, clean, forceNoStore, rawForETag, etagSuffix, "")
}

func setStaticCacheHeadersWithETag(w http.ResponseWriter, clean string, forceNoStore bool, rawForETag []byte, etagSuffix, precomputedETag string) (etag string) {
	if forceNoStore || clean == "index.html" {
		w.Header().Set("Cache-Control", "no-store")
		return ""
	}
	if strings.HasPrefix(clean, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	if precomputedETag != "" {
		etag = precomputedETag
	} else {
		etag = staticAssetETag(rawForETag, etagSuffix)
	}
	w.Header().Set("ETag", etag)
	return etag
}

func serveStaticAsset(w http.ResponseWriter, r *http.Request, assets fs.FS, allowGzip bool, forceNoStore bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if assets == nil {
		WriteError(w, http.StatusServiceUnavailable, "UI assets unavailable")
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" || !strings.Contains(path.Base(clean), ".") {
		clean = "index.html"
	}
	if !fs.ValidPath(clean) {
		WriteError(w, http.StatusNotFound, "not found")
		return
	}
	if gzData, err := fs.ReadFile(assets, clean+".gz"); err == nil {
		if kind := staticContentType(clean); kind != "" {
			w.Header().Set("Content-Type", kind)
		}
		if allowGzip {
			w.Header().Set("Vary", "Accept-Encoding")
		}
		if allowGzip && acceptsGzip(r) {
			etag := setStaticCacheHeaders(w, clean, forceNoStore, gzData, "-gz")
			if etag != "" && ifNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", strconv.Itoa(len(gzData)))
			if r.Method == http.MethodGet {
				_, _ = w.Write(gzData)
			}
			return
		}
		plain, cachedETag, gErr := gunzipAssetCached(gzData)
		if gErr != nil {
			WriteError(w, http.StatusInternalServerError, "UI asset corrupt")
			return
		}
		etag := setStaticCacheHeadersWithETag(w, clean, forceNoStore, plain, "", cachedETag)
		if etag != "" && ifNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(plain)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(plain)
		}
		return
	}
	data, err := fs.ReadFile(assets, clean)
	if err != nil {
		WriteError(w, http.StatusNotFound, "not found")
		return
	}
	if kind := staticContentType(clean); kind != "" {
		w.Header().Set("Content-Type", kind)
	}
	etag := setStaticCacheHeaders(w, clean, forceNoStore, data, "")
	if etag != "" && ifNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

// ServeStaticAsset serves read-only embedded SPA assets with no-store on index.html and immutable caching on hashed assets.
func ServeStaticAsset(w http.ResponseWriter, r *http.Request, assets fs.FS) {
	serveStaticAsset(w, r, assets, true, false)
}

// ServeDesktopStaticAsset serves embedded SPA assets for native desktop WebViews:
// decompresses .gz assets via an in-memory cache (Content-Encoding stays empty for WebKit),
// keeps index.html strictly no-store, and enables ETag/304 + immutable caching for hashed assets.
func ServeDesktopStaticAsset(w http.ResponseWriter, r *http.Request, assets fs.FS) {
	serveStaticAsset(w, r, assets, false, false)
}

// RateIP groups IPv6 peers by /64 and leaves non-IP transports distinct.
func RateIP(raw string) string {
	raw = strings.TrimSpace(raw)
	ip := net.ParseIP(raw)
	if ip == nil {
		return raw
	}
	if ip.To4() != nil {
		return ip.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// ProxyRateKey is only for requests already admitted by the trusted proxy.
func ProxyRateKey(h http.Header, cloudflare bool) string {
	if cloudflare {
		if ip := net.ParseIP(strings.TrimSpace(h.Get("CF-Connecting-IP"))); ip != nil {
			return "proxy:" + RateIP(ip.String())
		}
		return "proxy:cloudflare-unknown"
	}
	values := h.Values("X-Forwarded-For")
	for i := len(values) - 1; i >= 0; i-- {
		parts := strings.Split(values[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			if ip := net.ParseIP(strings.TrimSpace(parts[j])); ip != nil {
				return "proxy:" + RateIP(ip.String())
			}
		}
	}
	return "proxy:loopback"
}

// RequireMutation validates the transport before Core checks the session proof.
func RequireMutation(w http.ResponseWriter, r *http.Request, origins map[string]bool, binaryBody bool) bool {
	if r.Method != http.MethodPost && (binaryBody || r.Method != http.MethodPut) {
		WriteError(w, 405, "method not allowed")
		return false
	}
	if !origins[r.Header.Get("Origin")] {
		WriteError(w, 403, "same-origin request required")
		return false
	}
	want, label := "application/json", "JSON"
	if binaryBody {
		want, label = "application/octet-stream", "application/octet-stream"
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != want {
		WriteError(w, 415, label+" content type required")
		return false
	}
	return true
}
