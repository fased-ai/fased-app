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
)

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

// WriteJSON encodes value as UTF-8 application/json with HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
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
	if forceNoStore || clean == "index.html" {
		w.Header().Set("Cache-Control", "no-store")
		return ""
	}
	if strings.HasPrefix(clean, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	etag = staticAssetETag(rawForETag, etagSuffix)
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
		plain, gErr := gunzipAsset(gzData)
		if gErr != nil {
			WriteError(w, http.StatusInternalServerError, "UI asset corrupt")
			return
		}
		etag := setStaticCacheHeaders(w, clean, forceNoStore, plain, "")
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

// ServeDesktopStaticAsset serves embedded SPA assets for native desktop WebViews, always decompressing .gz assets and keeping no-store.
func ServeDesktopStaticAsset(w http.ResponseWriter, r *http.Request, assets fs.FS) {
	serveStaticAsset(w, r, assets, false, true)
}
