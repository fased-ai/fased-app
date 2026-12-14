// Package desktop contains the native window's bounded, unprivileged transport.
// It never loads CLI sessions, starts another engine, or owns signing material.
package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/connection"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/httpapi"
)

type acquireResult struct {
	client   *core.Client
	enrolled bool
	health   json.RawMessage
	pooled   bool
	err      error
}

type acquireFlightCall struct {
	done chan struct{}
	res  acquireResult
}

type Handler struct {
	openBrowser    func(string, string) error
	dir            string
	assets         fs.FS
	newClient      func(context.Context, string) (*core.Client, bool, json.RawMessage, error)
	connectLimiter auth.RateLimiter
	mu             sync.Mutex
	instance       string
	// Pooled keep-alive client for local desktop sessions.
	pooledClient *core.Client
	pooledAt     time.Time
	poolEnabled  bool
	flight       *acquireFlightCall
}

const unenrolledClientPoolTTL = 5 * time.Minute

var proxyCopyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32*1024)
		return &buf
	},
}

func newPublicClient(ctx context.Context, dir string) (*core.Client, bool, json.RawMessage, error) {
	c, err := core.NewClient(ctx, dir)
	if err != nil {
		return nil, false, nil, err
	}
	return c, false, nil, nil
}

func NewHandler(dir string, assets fs.FS) *Handler {
	return &Handler{
		dir:         dir,
		assets:      assets,
		newClient:   newPublicClient,
		openBrowser: func(url, id string) error { return connection.OpenBrowser(url, id) },
		poolEnabled: true,
	}
}

// Close releases any pooled local desktop core client connections.
func (h *Handler) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	c := h.pooledClient
	h.pooledClient = nil
	h.pooledAt = time.Time{}
	h.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

func (h *Handler) acquireClient(ctx context.Context) (client *core.Client, enrolled bool, health json.RawMessage, pooled bool, err error) {
	if h.poolEnabled {
		h.mu.Lock()
		if h.pooledClient != nil && time.Since(h.pooledAt) < unenrolledClientPoolTTL {
			c := h.pooledClient
			h.mu.Unlock()
			return c, false, nil, true, nil
		}
		if h.flight != nil {
			call := h.flight
			h.mu.Unlock()
			select {
			case <-call.done:
				return call.res.client, call.res.enrolled, call.res.health, call.res.pooled, call.res.err
			case <-ctx.Done():
				return nil, false, nil, false, ctx.Err()
			}
		}
		stale := h.pooledClient
		h.pooledClient = nil
		h.pooledAt = time.Time{}
		call := &acquireFlightCall{done: make(chan struct{})}
		h.flight = call
		h.mu.Unlock()
		if stale != nil {
			stale.Close()
		}

		// Use a detached bounded context for the shared singleflight dial so one canceled request
		// never aborts other concurrent desktop callers awaiting the same pool refresh.
		dialCtx, cancelDial := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		c, enr, hth, e := h.newClient(dialCtx, h.dir)
		cancelDial()

		res := acquireResult{client: c, enrolled: enr, health: hth, pooled: false, err: e}
		h.mu.Lock()
		if e == nil && h.poolEnabled && !enr && c != nil {
			if h.pooledClient != nil {
				h.pooledClient.Close()
			}
			h.pooledClient = c
			h.pooledAt = time.Now()
			res.pooled = true
		}
		if h.flight == call {
			h.flight = nil
		}
		call.res = res
		close(call.done)
		h.mu.Unlock()
		return res.client, res.enrolled, res.health, res.pooled, res.err
	}
	c, enr, hth, e := h.newClient(ctx, h.dir)
	if e != nil {
		return nil, false, nil, false, e
	}
	return c, enr, hth, false, nil
}

func (h *Handler) evictPooledClient(target *core.Client) {
	if target == nil {
		return
	}
	h.mu.Lock()
	if h.pooledClient == target {
		h.pooledClient = nil
		h.pooledAt = time.Time{}
	}
	h.mu.Unlock()
	target.Close()
}

// Wails v2 uses these fixed local origins on its supported platforms. No network
// origin, external URL, path argument, file reader or generic Go binding is exposed.
func nativeOrigin(origin string) bool {
	return origin == "wails://wails" || origin == "http://wails.localhost" || origin == "https://wails.localhost"
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self' wails://wails; script-src 'self' wails://wails; style-src 'self' wails://wails; img-src 'self' wails://wails data:; connect-src 'self' wails://wails ws://wails.localhost wss://wails.localhost; frame-src https://www.youtube-nocookie.com; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
	if r.Host != "wails" && r.Host != "wails.localhost" {
		fail(w, 403, "unexpected desktop host")
		return
	}
	origin := r.Header.Get("Origin")
	// WebKit's Wails adapter normalizes away the scheme and Origin. Its fixed
	// native asset host identifies this transport; it is never a TCP listener.
	// The custom WebKit scheme may also have an opaque origin. This exception is
	// limited to the native asset handler, never the browser's HTTP listener.
	// It supplies no credentials: bearer authentication and CSRF remain required.
	opaque := (r.URL.Scheme == "wails" || r.URL.Scheme == "") && r.Host == "wails" && (origin == "null" || origin == "")
	if origin != "" && !nativeOrigin(origin) && !opaque || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		fail(w, 403, "unexpected desktop origin")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/llms.txt" {
		httpapi.ServeDesktopStaticAsset(w, r, h.assets)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !allowed(r.Method, r.URL.Path) || !allowedQuery(r) {
		fail(w, 404, "unknown desktop operation")
		return
	}
	if r.Method != "GET" && !nativeOrigin(origin) && !opaque {
		fail(w, 403, "desktop origin required")
		return
	}
	isStreamUpload := isStreamingUploadRoute(r.URL.Path)
	var body []byte
	if !isStreamUpload {
		reqLimit := RequestBodyLimit(r.URL.Path)
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, reqLimit+1))
		if err != nil || int64(len(body)) > reqLimit {
			fail(w, 413, "request too large")
			return
		}
	}
	if r.URL.Path == "/api/v1/installation/connect" {
		if !h.connectLimiter.Allow(time.Now(), "desktop-connect", 10) {
			fail(w, 429, "too many connection probes; wait a moment")
			return
		}
		var target struct {
			URL        string `json:"url"`
			InstanceID string `json:"instanceId"`
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&target) != nil || decoder.Decode(new(any)) != io.EOF {
			fail(w, 400, "choose one instance address")
			return
		}
		parsedTarget, pErr := url.Parse(strings.TrimSpace(target.URL))
		if pErr != nil || parsedTarget.Host == "" || parsedTarget.User != nil {
			fail(w, 400, "choose one valid instance address")
			return
		}
		switch strings.ToLower(parsedTarget.Scheme) {
		case "https":
			if _, oErr := connection.RemoteHTTPSOrigin(target.URL); oErr != nil {
				fail(w, 400, oErr.Error())
				return
			}
		case "http":
			host := strings.ToLower(parsedTarget.Hostname())
			if host != "127.0.0.1" && host != "localhost" && host != "::1" {
				fail(w, 400, "Remote requires an HTTPS address (Tailscale HTTPS, Cloudflare Tunnel, or your own HTTPS domain)")
				return
			}
		default:
			fail(w, 400, "Remote requires an HTTPS address (Tailscale HTTPS, Cloudflare Tunnel, or your own HTTPS domain)")
			return
		}
		result, e := connection.Probe(r.Context(), target.URL, target.InstanceID)
		if e != nil {
			fail(w, 400, e.Error())
			return
		}
		if e = h.openBrowser(result.URL, result.InstanceID); e != nil {
			fail(w, 503, "cannot open the browser; use fased-app connect --url with this address")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
		return
	}
	client, enrolled, health, pooled, err := h.acquireClient(r.Context())
	if err != nil {
		fail(w, 503, "Fased is unavailable. Reopen the app.")
		return
	}
	if !pooled {
		defer client.Close()
	}
	h.mu.Lock()
	if h.instance == "" {
		h.instance = client.Endpoint.InstanceID
	}
	match := h.instance == client.Endpoint.InstanceID
	h.mu.Unlock()
	if !match {
		if pooled {
			h.evictPooledClient(client)
		}
		fail(w, 409, "instance identity changed; close the window and select the instance again")
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/health" && health != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(health)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/stream" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		proxyWebSocket(w, r, client)
		return
	}
	if r.URL.Path == "/api/v1/installation/local-owner" {
		if len(bytes.TrimSpace(body)) != 2 || string(bytes.TrimSpace(body)) != "{}" {
			fail(w, 400, "invalid Local access request")
			return
		}
		if enrolled {
			err = client.NativeLocalOwner(r.Context())
		} else {
			err = client.LocalOwner(r.Context())
		}
		if err != nil {
			fail(w, 403, "Local OS owner access required")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"authenticated": true, "sessionToken": client.Token, "csrfToken": client.CSRF, "sessionMode": "bearer"})
		return
	}
	if r.URL.Path == "/api/v1/installation/browser-url" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"url": strings.TrimRight(client.Endpoint.URL, "/"),
		})
		return
	}
	if r.URL.Path == "/api/v1/installation/claim-code" {
		var auth struct {
			Claimed bool `json:"claimed"`
		}
		if err = client.Do(r.Context(), http.MethodGet, "/api/v1/auth/state", nil, &auth); err != nil || auth.Claimed {
			fail(w, 409, "workspace is already claimed or unavailable")
			return
		}
		data, e := core.ReadPrivateFile(filepath.Join(h.dir, "claim-code.json"))
		var code core.ClaimCode
		if e != nil || len(data) > 4096 || json.Unmarshal(data, &code) != nil || time.Now().After(code.ExpiresAt) {
			code, e = client.IssueClaimCode(r.Context())
			if e != nil {
				fail(w, 409, "Reopen Fased to finish setup.")
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(code)
		return
	}
	var response *http.Response
	if isStreamUpload {
		r.Body = http.MaxBytesReader(w, r.Body, maxBackupRestoreUploadBytes)
		response, err = forwardStream(r.Context(), client, r)
	} else {
		response, err = forward(r.Context(), client, r, body)
	}
	if err != nil && pooled && !isStreamUpload {
		h.evictPooledClient(client)
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			freshClient, _, _, freshPooled, aErr := h.acquireClient(r.Context())
			if aErr == nil && freshClient != nil {
				if !freshPooled {
					defer freshClient.Close()
				}
				h.mu.Lock()
				freshMatch := h.instance == "" || h.instance == freshClient.Endpoint.InstanceID
				h.mu.Unlock()
				if freshMatch {
					response, err = forward(r.Context(), freshClient, r, body)
				}
			}
		}
	}
	if err != nil {
		fail(w, 503, "Fased is unavailable. Reconnect.")
		return
	}
	defer response.Body.Close()
	if r.URL.Path == "/api/v1/system/restore" && response.StatusCode == http.StatusOK {
		h.mu.Lock()
		h.instance = ""
		h.mu.Unlock()
		if pooled {
			h.evictPooledClient(client)
		}
	}
	if r.URL.Path == "/api/v1/mcp" && response.StatusCode == http.StatusAccepted {
		n, readErr := io.Copy(io.Discard, io.LimitReader(response.Body, 1025))
		if readErr != nil || n > 1024 {
			fail(w, 502, "invalid private core response")
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if StreamingRoute(r.URL.Path) && response.StatusCode == http.StatusOK && strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		var sseLimit int64 = sseStreamResponseLimit
		if isLongLivedSSERoute(r.URL.Path) {
			sseLimit = 0
		}
		streamSSEResponse(r.Context(), w, response.Body, sseLimit)
		return
	}
	limit := responseLimit(r.URL.Path)
	ct := response.Header.Get("Content-Type")
	isTokenIcon := r.URL.Path == "/api/v1/solana/token-icon" && response.StatusCode == http.StatusOK &&
		(strings.HasPrefix(ct, "image/png") || strings.HasPrefix(ct, "image/jpeg") || strings.HasPrefix(ct, "image/webp") || strings.HasPrefix(ct, "image/gif") || strings.HasPrefix(ct, "image/svg+xml"))
	isPassthrough := allowedPassthroughContentType(r.URL.Path, ct)
	isJSON := strings.HasPrefix(ct, "application/json")

	if !isTokenIcon && !isPassthrough && !isJSON {
		fail(w, 502, "invalid private core response")
		return
	}
	effectiveLimit := limit
	if isTokenIcon && effectiveLimit > 256*1024 {
		effectiveLimit = 256 * 1024
	}
	if response.ContentLength > effectiveLimit {
		fail(w, 502, "invalid private core response")
		return
	}

	// Only buffer in RAM for enrolled /api/v1/auth/state (mutates localAccess=true).
	if enrolled && r.URL.Path == "/api/v1/auth/state" && response.StatusCode == 200 {
		data, readErr := io.ReadAll(io.LimitReader(response.Body, effectiveLimit+1))
		if readErr != nil || int64(len(data)) > effectiveLimit {
			fail(w, 502, "invalid private core response")
			return
		}
		var state map[string]any
		if json.Unmarshal(data, &state) != nil {
			fail(w, 502, "invalid protected owner state")
			return
		}
		state["localAccess"] = true
		data, _ = json.Marshal(state)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(data)
		return
	}

	// Stream all non-mutated proxy responses directly with a pooled 32 KiB buffer (zero full-body RAM copy).
	if isTokenIcon {
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else if isPassthrough {
		w.Header().Set("Content-Type", ct)
		if disp := strings.TrimSpace(response.Header.Get("Content-Disposition")); disp != "" {
			w.Header().Set("Content-Disposition", disp)
		}
		if fmtHdr := strings.TrimSpace(response.Header.Get("X-Fased-Backup-Format")); fmtHdr != "" {
			w.Header().Set("X-Fased-Backup-Format", fmtHdr)
		}
		if custodyHdr := strings.TrimSpace(response.Header.Get("X-Fased-Custody-Included")); custodyHdr != "" {
			w.Header().Set("X-Fased-Custody-Included", custodyHdr)
		}
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	if response.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(response.ContentLength, 10))
		w.WriteHeader(response.StatusCode)
		bufPtr := proxyCopyBufPool.Get().(*[]byte)
		_, _ = io.CopyBuffer(w, io.LimitReader(response.Body, effectiveLimit), *bufPtr)
		proxyCopyBufPool.Put(bufPtr)
		return
	}
	// Unknown Content-Length (chunked): stream large routes directly, or validate small bounds cleanly.
	if effectiveLimit > 64*1024 {
		w.WriteHeader(response.StatusCode)
		bufPtr := proxyCopyBufPool.Get().(*[]byte)
		_, _ = io.CopyBuffer(w, io.LimitReader(response.Body, effectiveLimit), *bufPtr)
		proxyCopyBufPool.Put(bufPtr)
		return
	}
	data, readErr := io.ReadAll(io.LimitReader(response.Body, effectiveLimit+1))
	if readErr != nil || int64(len(data)) > effectiveLimit {
		fail(w, 502, "invalid private core response")
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(data)
}

const (
	// MaxNativeRequestBytes caps the raw HTTP wire request read by the protected
	// app-identity stdio transport (headers + largest allowed desktop body).
	MaxNativeRequestBytes  = 704 * 1024
	sseStreamResponseLimit = 16 * 1024 * 1024
)

func isLongLivedSSERoute(route string) bool {
	return route == "/api/v1/stream/sse" || route == "/api/v1/market/stream" || route == "/api/v1/intel/stream" || route == "/api/v1/automation/stream" || route == "/api/v1/tasks/stream" || route == "/api/v1/mining/stream"
}

func streamSSEResponse(ctx context.Context, w http.ResponseWriter, body io.Reader, limit int64) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	buf := make([]byte, 4096)
	var written int64
	for {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		n, err := body.Read(buf)
		if n > 0 {
			if limit > 0 {
				remaining := limit - written
				if remaining <= 0 {
					return
				}
				if int64(n) > remaining {
					n = int(remaining)
				}
			}
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			written += int64(n)
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func proxyWebSocket(w http.ResponseWriter, r *http.Request, client *core.Client) {
	if _, ok := w.(http.Hijacker); !ok {
		fail(w, http.StatusNotImplemented, "websocket upgrade unsupported on this transport; use SSE")
		return
	}
	wsURL := strings.Replace(client.Endpoint.URL, "http://", "ws://", 1)
	wsURL = strings.Replace(wsURL, "https://", "wss://", 1)
	wsURL += r.URL.RequestURI()

	hdr := http.Header{}
	hdr.Set("Origin", client.Endpoint.URL)
	if authHdr := r.Header.Get("Authorization"); authHdr != "" {
		hdr.Set("Authorization", authHdr)
	}
	var subprotocols []string
	for _, raw := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				subprotocols = append(subprotocols, p)
			}
		}
	}
	dialClient := *client.HTTP
	dialClient.Timeout = 0
	upstream, resp, err := websocket.Dial(r.Context(), wsURL, &websocket.DialOptions{
		HTTPClient:   &dialClient,
		HTTPHeader:   hdr,
		Subprotocols: subprotocols,
	})
	if err != nil {
		status := http.StatusBadGateway
		if resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 600 {
			status = resp.StatusCode
		}
		fail(w, status, "unable to connect core stream")
		return
	}
	defer upstream.CloseNow()

	acceptOpts := &websocket.AcceptOptions{
		OriginPatterns: []string{"wails", "wails.localhost", "127.0.0.1:*", "localhost:*"},
	}
	if chosen := upstream.Subprotocol(); chosen != "" {
		acceptOpts.Subprotocols = []string{chosen}
	}
	downstream, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		return
	}
	defer downstream.CloseNow()

	downstream.SetReadLimit(32 * 1024)
	upstream.SetReadLimit(1024 * 1024)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	errCh := make(chan error, 2)
	go func() {
		for {
			mt, data, rErr := downstream.Read(ctx)
			if rErr != nil {
				errCh <- rErr
				return
			}
			if wErr := upstream.Write(ctx, mt, data); wErr != nil {
				errCh <- wErr
				return
			}
		}
	}()
	go func() {
		for {
			mt, data, rErr := upstream.Read(ctx)
			if rErr != nil {
				errCh <- rErr
				return
			}
			if wErr := downstream.Write(ctx, mt, data); wErr != nil {
				errCh <- wErr
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
	case <-errCh:
	}
	cancel()
	_ = downstream.Close(websocket.StatusNormalClosure, "")
	_ = upstream.Close(websocket.StatusNormalClosure, "")
}

func validPathSegment(seg string) bool {
	if len(seg) == 0 || len(seg) > 128 || seg == "." || seg == ".." {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// StreamingRoute reports whether route may return a long-lived text/event-stream
// response from the core.
func StreamingRoute(route string) bool {
	if route == "/api/v1/stream/sse" || route == "/api/v1/market/stream" || route == "/api/v1/intel/stream" || route == "/api/v1/automation/stream" || route == "/api/v1/tasks/stream" || route == "/api/v1/mining/stream" {
		return true
	}
	if !strings.HasPrefix(route, "/api/v1/agents/v2/") {
		return false
	}
	rel := strings.TrimPrefix(route, "/api/v1/agents/v2/")
	if strings.HasPrefix(rel, "threads/") {
		sub := strings.TrimPrefix(rel, "threads/")
		if strings.HasSuffix(sub, "/messages") {
			return validPathSegment(strings.TrimSuffix(sub, "/messages"))
		}
		if strings.HasSuffix(sub, "/side") {
			return validPathSegment(strings.TrimSuffix(sub, "/side"))
		}
		return false
	}
	if strings.HasPrefix(rel, "approvals/") {
		return validPathSegment(strings.TrimPrefix(rel, "approvals/"))
	}
	return false
}

// RequestBodyLimit returns the maximum request body size admitted for route.
// Legacy routes keep their original 16 KiB bound while Agent V2 and MCP match
// the core's validated schema limits.
func RequestBodyLimit(route string) int64 {
	switch {
	case strings.HasPrefix(route, "/api/v1/agents/v2/threads/") && strings.HasSuffix(route, "/messages"):
		return 3 * 1024 * 1024
	case route == "/api/v1/agents/v2/model-manifest":
		return 640 * 1024
	case route == "/api/v1/desk/journal" || strings.HasPrefix(route, "/api/v1/desk/journal/"):
		return 1024 * 1024
	case route == "/api/v1/market/ingest":
		return 512 * 1024
	case route == "/api/v1/wallets/watch/batch" || strings.HasPrefix(route, "/api/v1/agents/v2/") || strings.HasPrefix(route, "/api/v1/tasks") || strings.HasPrefix(route, "/api/v1/mining"):
		return 256 * 1024
	case route == "/api/v1/mcp" || strings.HasPrefix(route, "/api/v1/mcp/clients") || strings.HasPrefix(route, "/api/v1/market/") || strings.HasPrefix(route, "/api/v1/intel/") || strings.HasPrefix(route, "/api/v1/predictions/") || strings.HasPrefix(route, "/api/v1/automation/") || strings.HasPrefix(route, "/api/v1/lab/") || strings.HasPrefix(route, "/api/v1/desk/") || strings.HasPrefix(route, "/api/v1/trade/") || strings.HasPrefix(route, "/api/v1/cex/") || strings.HasPrefix(route, "/api/v1/equities/") || strings.HasPrefix(route, "/api/v1/data-plugins") || strings.HasPrefix(route, "/api/v1/wallets") || strings.HasPrefix(route, "/api/v1/evm/") || strings.HasPrefix(route, "/api/v1/solana/") || route == "/api/v1/settings/service-quotas" || strings.HasPrefix(route, "/api/v1/cloud/"):
		return 64 * 1024
	default:
		return 16 * 1024
	}
}

func allowedAgentsV2(method, route string) bool {
	if !strings.HasPrefix(route, "/api/v1/agents/v2/") {
		return false
	}
	rel := strings.TrimPrefix(route, "/api/v1/agents/v2/")
	switch rel {
	case "tools", "usage", "task-threads", "approvals":
		return method == http.MethodGet
	case "profiles":
		return method == http.MethodGet || method == http.MethodPost
	case "model-manifest":
		return method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
	case "threads":
		return method == http.MethodGet || method == http.MethodPost
	case "memories":
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(rel, "profiles/") {
		return (method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(strings.TrimPrefix(rel, "profiles/"))
	}
	if strings.HasPrefix(rel, "threads/") {
		sub := strings.TrimPrefix(rel, "threads/")
		if strings.HasSuffix(sub, "/messages") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(sub, "/messages"))
		}
		if strings.HasSuffix(sub, "/compact") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(sub, "/compact"))
		}
		if strings.HasSuffix(sub, "/side") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(sub, "/side"))
		}
		if !validPathSegment(sub) {
			return false
		}
		return method == http.MethodGet || method == http.MethodPatch || method == http.MethodPut || method == http.MethodDelete
	}
	if strings.HasPrefix(rel, "approvals/") {
		return method == http.MethodPost && validPathSegment(strings.TrimPrefix(rel, "approvals/"))
	}
	if strings.HasPrefix(rel, "memories/") {
		return (method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(strings.TrimPrefix(rel, "memories/"))
	}
	return false
}

func allowed(method, route string) bool {
	if allowedAgentsV2(method, route) {
		return true
	}
	if strings.HasPrefix(route, "/api/v1/market/watchlists/") {
		return method == http.MethodDelete && validPathSegment(strings.TrimPrefix(route, "/api/v1/market/watchlists/"))
	}
	if strings.HasPrefix(route, "/api/v1/market/drawings/") {
		return method == http.MethodDelete && validPathSegment(strings.TrimPrefix(route, "/api/v1/market/drawings/"))
	}
	if strings.HasPrefix(route, "/api/v1/mcp/clients/") {
		rel := strings.TrimPrefix(route, "/api/v1/mcp/clients/")
		switch {
		case strings.HasSuffix(rel, "/sync"):
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/sync"))
		case strings.HasSuffix(rel, "/call"):
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/call"))
		case strings.HasSuffix(rel, "/approve-schema"):
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/approve-schema"))
		default:
			return method == http.MethodDelete && validPathSegment(rel)
		}
	}
	if strings.HasPrefix(route, "/api/v1/intel/sources/") {
		rel := strings.TrimPrefix(route, "/api/v1/intel/sources/")
		if strings.HasSuffix(rel, "/toggle") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/toggle"))
		}
		if strings.HasSuffix(rel, "/retry") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/retry"))
		}
		return method == http.MethodDelete && validPathSegment(rel)
	}
	if strings.HasPrefix(route, "/api/v1/intel/packs/") && strings.HasSuffix(route, "/toggle") {
		seg := strings.TrimSuffix(strings.TrimPrefix(route, "/api/v1/intel/packs/"), "/toggle")
		return method == http.MethodPost && validPathSegment(seg)
	}
	if strings.HasPrefix(route, "/api/v1/intel/stories/") && strings.HasSuffix(route, "/triage") {
		seg := strings.TrimSuffix(strings.TrimPrefix(route, "/api/v1/intel/stories/"), "/triage")
		return method == http.MethodPost && validPathSegment(seg)
	}
	if strings.HasPrefix(route, "/api/v1/automation/triggers/") {
		rel := strings.TrimPrefix(route, "/api/v1/automation/triggers/")
		if strings.HasSuffix(rel, "/test") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/test"))
		}
		return method == http.MethodDelete && validPathSegment(rel)
	}
	if strings.HasPrefix(route, "/api/v1/lab/scripts/") {
		rel := strings.TrimPrefix(route, "/api/v1/lab/scripts/")
		if strings.HasSuffix(rel, "/versions") {
			id := strings.TrimSuffix(rel, "/versions")
			return method == http.MethodGet && validPathSegment(id)
		}
		if strings.Contains(rel, "/versions/") && strings.HasSuffix(rel, "/restore") {
			parts := strings.Split(rel, "/")
			if len(parts) == 4 && parts[1] == "versions" && parts[3] == "restore" && validPathSegment(parts[0]) {
				ver, err := strconv.Atoi(parts[2])
				return method == http.MethodPost && err == nil && ver > 0
			}
			return false
		}
		return method == http.MethodDelete && validPathSegment(rel)
	}
	if strings.HasPrefix(route, "/api/v1/lab/runs/") {
		return method == http.MethodGet && validPathSegment(strings.TrimPrefix(route, "/api/v1/lab/runs/"))
	}
	if strings.HasPrefix(route, "/api/v1/desk/journal/") {
		rel := strings.TrimPrefix(route, "/api/v1/desk/journal/")
		if rel == "import" || rel == "sync" {
			return method == http.MethodPost
		}
		return (method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(rel)
	}
	if strings.HasPrefix(route, "/api/v1/desk/lessons/") {
		return method == http.MethodDelete && validPathSegment(strings.TrimPrefix(route, "/api/v1/desk/lessons/"))
	}
	if strings.HasPrefix(route, "/api/v1/trade/paper/positions/") {
		rel := strings.TrimPrefix(route, "/api/v1/trade/paper/positions/")
		if strings.HasSuffix(rel, "/close") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/close"))
		}
		if strings.HasSuffix(rel, "/reverse") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/reverse"))
		}
		if strings.HasSuffix(rel, "/tpsl") {
			return method == http.MethodPatch && validPathSegment(strings.TrimSuffix(rel, "/tpsl"))
		}
		return false
	}
	if strings.HasPrefix(route, "/api/v1/trade/orders/") {
		rel := strings.TrimPrefix(route, "/api/v1/trade/orders/")
		if strings.HasSuffix(rel, "/cancel") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/cancel"))
		}
		return method == http.MethodPatch && validPathSegment(rel)
	}
	if route == "/api/v1/wallets" {
		return method == http.MethodGet
	}
	if route == "/api/v1/wallets/create" {
		return method == http.MethodPost
	}
	if strings.HasPrefix(route, "/api/v1/trade/bots/") {
		rel := strings.TrimPrefix(route, "/api/v1/trade/bots/")
		if strings.Contains(rel, "/") {
			parts := strings.SplitN(rel, "/", 2)
			if len(parts) == 2 && validPathSegment(parts[0]) && (parts[1] == "start" || parts[1] == "pause" || parts[1] == "stop") {
				return method == http.MethodPost
			}
			return false
		}
		return method == http.MethodDelete && validPathSegment(rel)
	}
	if strings.HasPrefix(route, "/api/v1/trade/solana/triggers/") {
		rel := strings.TrimPrefix(route, "/api/v1/trade/solana/triggers/")
		if rel == "evaluate" || rel == "reconcile" {
			return method == http.MethodPost
		}
		if strings.HasSuffix(rel, "/cancel") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/cancel"))
		}
		return (method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(rel)
	}
	if route == "/api/v1/tasks" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(route, "/api/v1/tasks/") {
		rel := strings.TrimPrefix(route, "/api/v1/tasks/")
		if rel == "libraries" || rel == "edges" || rel == "stream" || rel == "pulses" {
			return method == http.MethodGet
		}
		if rel == "from-template" || rel == "swarm" || rel == "kill-all" {
			return method == http.MethodPost
		}
		parts := strings.Split(rel, "/")
		if len(parts) == 1 && validPathSegment(parts[0]) {
			return method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete
		}
		if len(parts) == 2 && validPathSegment(parts[0]) {
			switch parts[1] {
			case "activate", "pause", "stop", "run", "reflect":
				return method == http.MethodPost
			case "runs", "logs", "revisions", "lessons":
				return method == http.MethodGet
			case "graph":
				return method == http.MethodGet || method == http.MethodPut
			case "edges":
				return method == http.MethodGet || method == http.MethodPost
			}
		}
		if len(parts) == 3 && validPathSegment(parts[0]) && parts[1] == "edges" && validPathSegment(parts[2]) {
			return method == http.MethodDelete
		}
		if len(parts) == 4 && validPathSegment(parts[0]) && parts[1] == "revisions" && validPathSegment(parts[2]) {
			switch parts[3] {
			case "approve", "reject", "rollback":
				return method == http.MethodPost
			}
		}
		return false
	}
	if strings.HasPrefix(route, "/api/v1/mining/") || route == "/api/v1/mining" {
		rel := strings.TrimPrefix(route, "/api/v1/mining")
		rel = strings.TrimPrefix(rel, "/")
		switch rel {
		case "", "status", "round", "presets", "history", "candles", "stream", "protocol-stats", "leaderboard", "portfolio", "staking", "manifest", "oracle", "self-keeper", "wallet-ledger", "fcod-staking/state", "lifecycle", "lifecycle/preflight-stop":
			return method == http.MethodGet
		case "preview", "commit", "reveal", "claim", "claim-all", "close-nonce", "reclaim-lp", "stake", "activate-stake", "unstake", "claim-staking", "strategies/simulate", "manifest/sync", "self-keeper/sweep", "self-keeper/toggle", "salts/export", "salts/import", "pipeline/backtest", "fcod-staking/deposit", "fcod-staking/redeem", "lifecycle/activate", "lifecycle/resume", "lifecycle/reconcile", "lifecycle/deactivate", "rpc/test":
			return method == http.MethodPost
		case "settings":
			return method == http.MethodPut
		case "strategies":
			return method == http.MethodGet || method == http.MethodPost
		case "sessions":
			return method == http.MethodGet || method == http.MethodPost
		case "policy", "journal-notes":
			return method == http.MethodGet || method == http.MethodPut
		default:
			parts := strings.Split(rel, "/")
			if len(parts) == 2 && parts[0] == "strategies" && validPathSegment(parts[1]) {
				return method == http.MethodDelete
			}
			if len(parts) == 3 && parts[0] == "sessions" && validPathSegment(parts[1]) && (parts[2] == "stop" || parts[2] == "close" || parts[2] == "deposit") {
				return method == http.MethodPost
			}
			return false
		}
	}
	if route == "/api/v1/settings/service-quotas" {
		return method == http.MethodGet || method == http.MethodPut
	}
	if strings.HasPrefix(route, "/api/v1/cloud/") {
		rel := strings.TrimPrefix(route, "/api/v1/cloud/")
		switch rel {
		case "status", "runner/status", "remote-status":
			return method == http.MethodGet
		case "config":
			return method == http.MethodPut
		case "entitlement":
			return method == http.MethodPost || method == http.MethodDelete
		case "runner/sync", "runner/alerts/test", "checkout/stripe", "claim/crypto", "claim/wallet":
			return method == http.MethodPost
		case "runner/alerts":
			return method == http.MethodGet || method == http.MethodPost
		case "api-keys":
			return method == http.MethodGet || method == http.MethodPost
		default:
			if strings.HasPrefix(rel, "api-keys/") {
				return method == http.MethodDelete && validPathSegment(strings.TrimPrefix(rel, "api-keys/"))
			}
			return false
		}
	}
	if strings.HasPrefix(route, "/api/v1/evm/") {
		rel := strings.TrimPrefix(route, "/api/v1/evm/")
		switch rel {
		case "rpc/default":
			return method == http.MethodGet || method == http.MethodPut
		case "wallets":
			return method == http.MethodGet || method == http.MethodPost
		case "bridge/quote", "bridge/send", "private-send/quote", "private-send/send":
			return method == http.MethodPost
		}
		if strings.HasPrefix(rel, "wallets/") {
			parts := strings.Split(strings.TrimPrefix(rel, "wallets/"), "/")
			if len(parts) == 1 {
				return (method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(parts[0])
			}
			if len(parts) == 2 && validPathSegment(parts[0]) {
				switch parts[1] {
				case "balance", "ledger":
					return method == http.MethodGet
				case "policy", "rpc":
					return method == http.MethodPut
				case "freeze", "send", "sign-typed-data", "backup", "export-key":
					return method == http.MethodPost
				}
			}
		}
		return false
	}
	if strings.HasPrefix(route, "/api/v1/wallets/") {
		rel := strings.TrimPrefix(route, "/api/v1/wallets/")
		switch rel {
		case "create", "attach", "restore", "panic-evacuate", "address-book/check", "bridge/hyperliquid/quote", "bridge/hyperliquid/prepare", "bridge/quote", "bridge/prepare", "private-send/quote", "private-send/prepare", "private-deposit/quote", "clusters/create", "clusters/import-recovery", "batch/disperse", "batch/consolidate", "batch/reclaim-rent", "batch/swap", "vault/unlock", "watch/batch", "watch/check", "osint/detect", "osint/sleuth", "osint/token-map":
			return method == http.MethodPost
		case "vault/lock", "balances/summary", "watch":
			return method == http.MethodGet || method == http.MethodPost
		case "vault/idle-lock":
			return method == http.MethodPut
		case "rpc/default", "rpc/helius-usage", "jupiter/config", "private-send/config":
			return method == http.MethodGet || method == http.MethodPut
		case "address-book", "venues":
			return method == http.MethodGet || method == http.MethodPost
		case "export/tax-csv", "clusters", "audit/verify", "private-deposit/status":
			return method == http.MethodGet
		}
		if strings.HasPrefix(rel, "watch/") {
			return (method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(strings.TrimPrefix(rel, "watch/"))
		}
		if strings.HasPrefix(rel, "clusters/") {
			tail := strings.TrimPrefix(rel, "clusters/")
			if strings.HasSuffix(tail, "/freeze") {
				return method == http.MethodPost && validPathSegment(strings.TrimSuffix(tail, "/freeze"))
			}
			if strings.HasSuffix(tail, "/derive") {
				return method == http.MethodPost && validPathSegment(strings.TrimSuffix(tail, "/derive"))
			}
			if strings.HasSuffix(tail, "/export-recovery") {
				return method == http.MethodPost && validPathSegment(strings.TrimSuffix(tail, "/export-recovery"))
			}
			return (method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(tail)
		}
		if strings.HasPrefix(rel, "address-book/") {
			return method == http.MethodDelete && validPathSegment(strings.TrimPrefix(rel, "address-book/"))
		}
		if strings.HasPrefix(rel, "venues/") {
			vParts := strings.Split(strings.TrimPrefix(rel, "venues/"), "/")
			switch len(vParts) {
			case 1:
				return (method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(vParts[0])
			case 2:
				if vParts[0] == "lighter" && vParts[1] == "lookup" {
					return method == http.MethodGet
				}
				if !validPathSegment(vParts[0]) {
					return false
				}
				switch vParts[1] {
				case "balance":
					return method == http.MethodGet || method == http.MethodPost
				case "positions", "orders", "order-history", "fills", "funding", "portfolio", "spot-balances", "subaccounts":
					return method == http.MethodGet
				case "live-trading":
					return method == http.MethodPut
				case "approve-builder-fee", "test", "leverage", "isolated-margin", "twap", "schedule-cancel", "usd-class-transfer", "approve-agent", "generate-agent", "withdraw", "deposit":
					return method == http.MethodPost
				default:
					return false
				}
			case 3:
				if !validPathSegment(vParts[0]) {
					return false
				}
				if method == http.MethodGet && vParts[1] == "twap" && (vParts[2] == "fills" || vParts[2] == "states") {
					return true
				}
				if method == http.MethodGet && vParts[1] == "lighter" && (vParts[2] == "nonce" || vParts[2] == "account-limits") {
					return true
				}
				return method == http.MethodPost &&
					((vParts[1] == "positions" && (vParts[2] == "close" || vParts[2] == "reverse")) ||
						(vParts[1] == "orders" && (vParts[2] == "prepare" || vParts[2] == "confirm" || vParts[2] == "batch" || vParts[2] == "batch-modify" || vParts[2] == "batch-cancel")) ||
						(vParts[1] == "lighter" && (vParts[2] == "register-key" || vParts[2] == "approve-integrator" || vParts[2] == "auth-token" || vParts[2] == "account-tier")))
			case 4:
				return method == http.MethodPost && validPathSegment(vParts[0]) &&
					((vParts[1] == "orders" && validPathSegment(vParts[2]) && (vParts[3] == "cancel" || vParts[3] == "modify")) ||
						(vParts[1] == "twap" && validPathSegment(vParts[2]) && vParts[3] == "cancel"))
			default:
				return false
			}
		}
		parts := strings.Split(rel, "/")
		switch len(parts) {
		case 1:
			return (method == http.MethodPatch || method == http.MethodDelete) && validPathSegment(parts[0])
		case 2:
			if !validPathSegment(parts[0]) {
				return false
			}
			switch parts[1] {
			case "policy":
				return method == http.MethodGet || method == http.MethodPut
			case "connections", "rpc":
				return method == http.MethodPut
			case "activity", "history", "removal-preflight", "pnl":
				return method == http.MethodGet
			case "freeze", "balance", "backup", "export-key", "reviews", "ownership-proof", "drain", "archive", "unarchive":
				return method == http.MethodPost
			default:
				return false
			}
		case 3:
			if validPathSegment(parts[0]) && parts[1] == "jupiter" && parts[2] == "quote" {
				return method == http.MethodPost
			}
			if validPathSegment(parts[0]) && parts[1] == "sweep" && (parts[2] == "plan" || parts[2] == "prepare") {
				return method == http.MethodPost
			}
			if validPathSegment(parts[0]) && parts[1] == "defi" && parts[2] == "positions" {
				return method == http.MethodGet
			}
			return false
		case 4:
			if !validPathSegment(parts[0]) || !validPathSegment(parts[2]) {
				return false
			}
			if parts[1] == "reviews" && (parts[3] == "execute" || parts[3] == "submit-signed") {
				return method == http.MethodPost
			}
			if parts[1] == "ledger" && parts[3] == "reconcile" {
				return method == http.MethodPost
			}
			return false
		default:
			return false
		}
	}
	if strings.HasPrefix(route, "/api/v1/auth/passkeys/") {
		seg := strings.TrimPrefix(route, "/api/v1/auth/passkeys/")
		if !strings.Contains(seg, "/") && method == http.MethodDelete {
			return validPathSegment(seg)
		}
	}
	if strings.HasPrefix(route, "/api/v1/auth/sessions/") {
		seg := strings.TrimPrefix(route, "/api/v1/auth/sessions/")
		if seg == "revoke-all" {
			return method == http.MethodPost
		}
		if !strings.Contains(seg, "/") && method == http.MethodDelete {
			return validPathSegment(seg)
		}
	}
	if strings.HasPrefix(route, "/api/v1/mcp/tokens/") {
		return method == http.MethodDelete && validPathSegment(strings.TrimPrefix(route, "/api/v1/mcp/tokens/"))
	}
	if route == "/api/v1/data-plugins" {
		return method == http.MethodGet
	}
	if route == "/api/v1/data-plugins/custom" {
		return method == http.MethodPost
	}
	if strings.HasPrefix(route, "/api/v1/data-plugins/custom/") {
		return method == http.MethodDelete && validPathSegment(strings.TrimPrefix(route, "/api/v1/data-plugins/custom/"))
	}
	if strings.HasPrefix(route, "/api/v1/data-plugins/") {
		rel := strings.TrimPrefix(route, "/api/v1/data-plugins/")
		if strings.HasSuffix(rel, "/test") {
			return method == http.MethodPost && validPathSegment(strings.TrimSuffix(rel, "/test"))
		}
		return method == http.MethodPut && validPathSegment(rel)
	}
	switch route {
	case "/api/v1/health", "/api/v1/auth/state", "/api/v1/signer/status", "/api/v1/installation/claim-code", "/api/v1/installation/browser-url":
		return method == "GET"
	case "/api/v1/installation/connect", "/api/v1/installation/local-owner":
		return method == "POST"
	case "/api/v1/mcp":
		return method == "GET" || method == "POST"
	case "/api/v1/ai/connection":
		return method == "GET" || method == "POST"
	case "/api/v1/updates/preferences":
		return method == "GET" || method == "PUT"
	case "/api/v1/updates/status", "/api/v1/updates/desktop-release", "/api/v1/updates/summary":
		return method == "GET"
	case "/api/v1/updates/apply":
		return method == "GET" || method == "POST"
	case "/api/v1/system/doctor", "/api/v1/system/audit-log", "/api/v1/system/support-bundle", "/api/v1/system/backup/status":
		return method == http.MethodGet
	case "/api/v1/system/backup", "/api/v1/system/backup/recovery-key", "/api/v1/system/restore", "/api/v1/system/restore/verify":
		return method == http.MethodPost
	case "/api/v1/setup":
		return method == "GET" || method == "PUT"
	case "/api/v1/auth/claim", "/api/v1/auth/login", "/api/v1/auth/logout", "/api/v1/auth/lock", "/api/v1/auth/pair", "/api/v1/auth/password", "/api/v1/auth/password/change", "/api/v1/auth/step-up",
		"/api/v1/auth/step-up/passkey/begin", "/api/v1/auth/step-up/passkey/finish",
		"/api/v1/auth/passkey/login/begin", "/api/v1/auth/passkey/login/finish",
		"/api/v1/auth/passkeys/register/begin", "/api/v1/auth/passkeys/register/finish":
		return method == "POST"
	case "/api/v1/auth/passkeys", "/api/v1/auth/sessions":
		return method == "GET"
	case "/api/v1/auth/session-lock", "/api/v1/security/mainnet-live":
		return method == "GET" || method == "PUT"
	case "/api/v1/mcp/tokens":
		return method == "GET" || method == "POST"
	case "/api/v1/auth/devices", "/api/v1/auth/pair/devices":
		return method == "GET" || method == "POST"
	case "/api/v1/stream", "/api/v1/stream/sse":
		return method == http.MethodGet
	case "/api/v1/stream/ticket":
		return method == http.MethodPost
	case "/llms.txt":
		return method == http.MethodGet || method == http.MethodHead
	case "/api/v1/market/instruments", "/api/v1/market/mids", "/api/v1/market/icon", "/api/v1/market/icons", "/api/v1/market/candles", "/api/v1/market/orderbook", "/api/v1/market/trades", "/api/v1/market/footprint", "/api/v1/market/macro", "/api/v1/market/sec", "/api/v1/market/cohorts", "/api/v1/market/stream",
		"/api/v1/market/points", "/api/v1/market/composite", "/api/v1/market/heatmap", "/api/v1/market/tpo", "/api/v1/market/liquidations", "/api/v1/market/options/gex", "/api/v1/market/recorder/status",
		"/api/v1/market/solana/pools", "/api/v1/market/solana/markers", "/api/v1/market/dex/pools",
		"/api/v1/market/intel/hyperliquid", "/api/v1/market/intel/defillama", "/api/v1/market/intel/calendar",
		"/api/v1/market/intel/perps-matrix", "/api/v1/market/intel/screener", "/api/v1/market/intel/liqmap", "/api/v1/market/intel/seasonality",
		"/api/v1/market/intel/cot", "/api/v1/market/intel/treasury-yields", "/api/v1/market/intel/etf-flows", "/api/v1/market/intel/btc-onchain",
		"/api/v1/market/telemetry", "/api/v1/market/storage/inventory", "/api/v1/market/storage/export", "/api/v1/market/sync/status":
		return method == http.MethodGet
	case "/api/v1/market/storage/series":
		return method == http.MethodDelete
	case "/api/v1/market/custom-feeds":
		return method == http.MethodGet || method == http.MethodDelete
	}
	if strings.HasPrefix(route, "/api/v1/market/custom-feeds/") {
		seg := strings.TrimPrefix(route, "/api/v1/market/custom-feeds/")
		return method == http.MethodDelete && seg != "" && !strings.Contains(seg, "/") && !strings.Contains(seg, "..")
	}
	switch route {
	case "/api/v1/market/recorder/config":
		return method == http.MethodPut
	case "/api/v1/market/ingest", "/api/v1/market/backfill", "/api/v1/market/recorder/prune", "/api/v1/market/core-feeds/start",
		"/api/v1/market/feeds/bootstrap", "/api/v1/market/storage/scan-gaps", "/api/v1/market/storage/repair-gaps", "/api/v1/market/sync/trigger":
		return method == http.MethodPost
	case "/api/v1/market/watchlists", "/api/v1/market/drawings":
		return method == http.MethodGet || method == http.MethodPut
	case "/api/v1/mcp/clients":
		return method == http.MethodGet || method == http.MethodPut
	case "/api/v1/intel/events", "/api/v1/intel/stories", "/api/v1/intel/pulse", "/api/v1/intel/packs", "/api/v1/intel/scorecards", "/api/v1/intel/outcomes", "/api/v1/intel/map", "/api/v1/intel/predictions", "/api/v1/intel/match-markets", "/api/v1/intel/x-list/catalog", "/api/v1/intel/directory", "/api/v1/intel/live-video/resolve", "/api/v1/intel/stream":
		return method == http.MethodGet
	case "/api/v1/intel/sources", "/api/v1/intel/triage-config", "/api/v1/intel/x-list":
		return method == http.MethodGet || method == http.MethodPut
	case "/api/v1/intel/sync", "/api/v1/intel/packs/activate", "/api/v1/intel/x-list/audit", "/api/v1/intel/connectors/test", "/api/v1/intel/directory/toggle", "/api/v1/intel/directory/bulk", "/api/v1/intel/translate":
		return method == http.MethodPost
	case "/api/v1/predictions/polymarket/book", "/api/v1/predictions/polymarket/orders", "/api/v1/predictions/polymarket/l2-status", "/api/v1/predictions/polymarket/readiness", "/api/v1/predictions/polymarket/positions", "/api/v1/predictions/polymarket/search":
		return method == http.MethodGet
	case "/api/v1/predictions/polymarket/wallet-config":
		return method == http.MethodGet || method == http.MethodPut
	case "/api/v1/predictions/polymarket/order", "/api/v1/predictions/polymarket/l2-derive", "/api/v1/predictions/polymarket/orders/cancel", "/api/v1/predictions/polymarket/orders/sync", "/api/v1/predictions/polymarket/approve", "/api/v1/predictions/polymarket/redeem", "/api/v1/predictions/polymarket/journal/sync":
		return method == http.MethodPost
	case "/api/v1/automation/state":
		return method == http.MethodGet || method == http.MethodPost
	case "/api/v1/automation/triggers", "/api/v1/automation/webhook", "/api/v1/automation/inbound-webhook", "/api/v1/automation/telegram":
		return method == http.MethodGet || method == http.MethodPut
	case "/api/v1/automation/evaluate", "/api/v1/automation/notifications/read", "/api/v1/automation/notifications/test", "/api/v1/automation/webhook/test", "/api/v1/automation/inbound-webhook/rotate", "/api/v1/automation/telegram/test", "/api/v1/automation/telegram/simulate":
		return method == http.MethodPost
	case "/api/v1/automation/notifications":
		return method == http.MethodGet || method == http.MethodPost || method == http.MethodDelete
	case "/api/v1/automation/notifications/preferences":
		return method == http.MethodGet || method == http.MethodPut
	case "/api/v1/automation/stream":
		return method == http.MethodGet
	case "/api/v1/lab/scripts":
		return method == http.MethodGet || method == http.MethodPut
	case "/api/v1/lab/evaluate", "/api/v1/lab/backtest", "/api/v1/lab/validate", "/api/v1/lab/walk-forward", "/api/v1/lab/monte-carlo", "/api/v1/lab/news-event-study":
		return method == http.MethodPost
	case "/api/v1/lab/runs":
		return method == http.MethodGet
	case "/api/v1/desk/journal":
		return method == http.MethodGet || method == http.MethodPost
	case "/api/v1/desk/lessons":
		return method == http.MethodGet || method == http.MethodPut
	case "/api/v1/execution/status", "/api/v1/vaults":
		return method == http.MethodGet
	case "/api/v1/execution/solana-devnet/rehearse", "/api/v1/execution/solana-mainnet/execute":
		return method == http.MethodPost
	case "/api/v1/cex/status", "/api/v1/cex/venues", "/api/v1/equities/status", "/api/v1/equities/quotes", "/api/v1/equities/options":
		return method == http.MethodGet
	case "/api/v1/cex/credentials":
		return method == http.MethodPost || method == http.MethodDelete
	case "/api/v1/cex/orders", "/api/v1/equities/orders":
		return method == http.MethodPost
	case "/api/v1/hub/packages", "/api/v1/hub/versions", "/api/v1/hub/diff", "/api/v1/swarm/status":
		return method == http.MethodGet
	case "/api/v1/hub/sources":
		return method == http.MethodGet || method == http.MethodPost || method == http.MethodDelete
	case "/api/v1/hub/publish", "/api/v1/hub/install", "/api/v1/hub/fork", "/api/v1/hub/export-task", "/api/v1/hub/export-script", "/api/v1/hub/sync":
		return method == http.MethodPost
	case "/api/v1/swarm/config":
		return method == http.MethodPut
	case "/api/v1/swarm/peers", "/api/v1/swarm/signals":
		return method == http.MethodGet || method == http.MethodPost
	case "/api/v1/solana/tokens/search", "/api/v1/solana/tokens/discover", "/api/v1/solana/tokens/meta", "/api/v1/solana/tokens/audit", "/api/v1/solana/prices", "/api/v1/solana/token-icon", "/api/v1/solana/token-icons", "/api/v1/solana/defi/pools":
		return method == http.MethodGet
	case "/api/v1/solana/defi/action/preview", "/api/v1/solana/defi/action/prepare":
		return method == http.MethodPost
	case "/api/v1/trade/state", "/api/v1/trade/accounts", "/api/v1/trade/paper/funding", "/api/v1/trade/drawdown":
		return method == http.MethodGet
	case "/api/v1/trade/bots", "/api/v1/trade/solana/triggers":
		return method == http.MethodGet || method == http.MethodPost
	case "/api/v1/trade/orders", "/api/v1/trade/evaluate", "/api/v1/trade/kill", "/api/v1/trade/jupiter/quote", "/api/v1/trade/paper/reset", "/api/v1/trade/paper/mark", "/api/v1/trade/drawdown/reset":
		return method == http.MethodPost
	case "/api/v1/trade/policy", "/api/v1/trade/paper/account":
		return method == http.MethodPut
	}
	return false
}

// PublicRequestAllowed is shared by the protected app-identity stdio client.
// Native-only bootstrap and every private owner/signer route stay excluded.
func PublicRequestAllowed(r *http.Request) bool {
	return !strings.HasPrefix(r.URL.Path, "/api/v1/installation/") && allowed(r.Method, r.URL.Path) && allowedQuery(r)
}

const maxBackupRestoreUploadBytes int64 = 2 * 1024 * 1024 * 1024

func isStreamingUploadRoute(route string) bool {
	return route == "/api/v1/system/restore" || route == "/api/v1/system/restore/verify"
}

func forwardStream(ctx context.Context, client *core.Client, original *http.Request) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, original.Method, client.Endpoint.URL+original.URL.RequestURI(), original.Body)
	if err != nil {
		return nil, err
	}
	if original.ContentLength >= 0 && original.ContentLength <= maxBackupRestoreUploadBytes {
		r.ContentLength = original.ContentLength
	}
	for _, name := range []string{
		"Authorization",
		"Content-Type",
		"X-CSRF-Token",
		"Accept",
		"X-Fased-Pair",
		"X-Fased-Step-Up",
		"X-Fased-Backup-Passphrase",
		"X-Fased-Backup-Filename",
		"X-Fased-Claim-Code",
	} {
		if value := original.Header.Get(name); value != "" {
			r.Header.Set(name, value)
		}
	}
	if r.Method != "GET" {
		r.Header.Set("Origin", client.Endpoint.URL)
	}
	httpClient := *client.HTTP
	httpClient.Timeout = 5 * time.Minute
	return httpClient.Do(r)
}

func forward(ctx context.Context, client *core.Client, original *http.Request, body []byte) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, original.Method, client.Endpoint.URL+original.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"Authorization", "Content-Type", "X-CSRF-Token", "Accept", "X-Fased-Pair", "X-Fased-Step-Up"} {
		if value := original.Header.Get(name); value != "" {
			r.Header.Set(name, value)
		}
	}
	if r.Method != "GET" {
		r.Header.Set("Origin", client.Endpoint.URL)
	}
	httpClient := *client.HTTP
	if StreamingRoute(original.URL.Path) {
		httpClient.Timeout = 0
	} else if original.URL.Path == "/api/v1/system/backup" {
		httpClient.Timeout = 5 * time.Minute
	} else if needsExtendedTimeout(original.URL.Path) {
		if httpClient.Timeout > 0 && httpClient.Timeout < 2*time.Minute {
			httpClient.Timeout = 2 * time.Minute
		}
	}
	return httpClient.Do(r)
}

func needsExtendedTimeout(path string) bool {
	return strings.HasPrefix(path, "/api/v1/agents/v2/") ||
		path == "/api/v1/mcp" ||
		path == "/api/v1/ai/connection" ||
		strings.HasPrefix(path, "/api/v1/lab/") ||
		strings.HasPrefix(path, "/api/v1/desk/") ||
		strings.HasPrefix(path, "/api/v1/intel/") ||
		strings.HasPrefix(path, "/api/v1/predictions/") ||
		strings.HasPrefix(path, "/api/v1/tasks/") ||
		strings.HasPrefix(path, "/api/v1/wallets/watch") ||
		strings.HasPrefix(path, "/api/v1/wallets/osint/") ||
		strings.HasPrefix(path, "/api/v1/wallets/batch/") ||
		path == "/api/v1/wallets/balances/summary" ||
		path == "/api/v1/wallets/panic-evacuate" ||
		path == "/api/v1/wallets/export/tax-csv" ||
		path == "/api/v1/market/backfill" ||
		path == "/api/v1/market/storage/scan-gaps" ||
		path == "/api/v1/market/storage/repair-gaps" ||
		path == "/api/v1/market/storage/export" ||
		path == "/api/v1/market/sync/trigger" ||
		path == "/api/v1/hub/sync" ||
		path == "/api/v1/mining/pipeline/backtest" ||
		path == "/api/v1/mining/claim-all" ||
		path == "/api/v1/mining/wallet-ledger" ||
		strings.HasPrefix(path, "/api/v1/system/")
}
func fail(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func allowedPassthroughContentType(route, ct string) bool {
	switch route {
	case "/llms.txt":
		return strings.HasPrefix(ct, "text/plain")
	case "/api/v1/wallets/export/tax-csv":
		return strings.HasPrefix(ct, "text/csv")
	case "/api/v1/system/backup":
		return strings.HasPrefix(ct, "application/gzip") || strings.HasPrefix(ct, "application/octet-stream")
	case "/api/v1/market/storage/export":
		return strings.HasPrefix(ct, "text/csv") ||
			strings.HasPrefix(ct, "application/json") ||
			strings.HasPrefix(ct, "application/zip") ||
			strings.HasPrefix(ct, "application/octet-stream")
	case "/api/v1/market/points":
		return strings.HasPrefix(ct, "application/json") ||
			strings.HasPrefix(ct, "application/x-ndjson") ||
			strings.HasPrefix(ct, "text/csv")
	default:
		return false
	}
}

func responseLimit(route string) int64 {
	// The agent view includes the bounded 512 KiB document plus JSON escaping,
	// progress and view fields. Other routes keep their original small bound.
	if route == "/api/v1/system/backup" {
		return 2 * 1024 * 1024 * 1024
	}
	if route == "/api/v1/market/storage/export" {
		return 64 * 1024 * 1024
	}
	if route == "/api/v1/agents" || strings.HasPrefix(route, "/api/v1/agents/v2/") || route == "/api/v1/market/instruments" || route == "/api/v1/solana/token-icons" {
		return 4 * 1024 * 1024
	}
	if strings.HasPrefix(route, "/api/v1/lab/") || route == "/api/v1/system/support-bundle" {
		return 2 * 1024 * 1024
	}
	if route == "/api/v1/mcp" || strings.HasPrefix(route, "/api/v1/mcp/clients") || strings.HasPrefix(route, "/api/v1/market/") || strings.HasPrefix(route, "/api/v1/intel/") || strings.HasPrefix(route, "/api/v1/predictions/") || strings.HasPrefix(route, "/api/v1/automation/") || strings.HasPrefix(route, "/api/v1/desk/") || strings.HasPrefix(route, "/api/v1/trade/") || strings.HasPrefix(route, "/api/v1/cex/") || strings.HasPrefix(route, "/api/v1/equities/") || strings.HasPrefix(route, "/api/v1/hub/") || strings.HasPrefix(route, "/api/v1/swarm/") || strings.HasPrefix(route, "/api/v1/tasks") || strings.HasPrefix(route, "/api/v1/mining") || strings.HasPrefix(route, "/api/v1/wallets") || strings.HasPrefix(route, "/api/v1/evm/") || strings.HasPrefix(route, "/api/v1/solana/") || route == "/api/v1/data-plugins" || strings.HasPrefix(route, "/api/v1/data-plugins/") || route == "/api/v1/settings/service-quotas" || strings.HasPrefix(route, "/api/v1/cloud/") || strings.HasPrefix(route, "/api/v1/system/") {
		return 1 * 1024 * 1024
	}
	if route == "/api/v1/updates/desktop-release" || route == "/llms.txt" {
		return 128 * 1024
	}
	return 32 * 1024
}
func allowedQuery(r *http.Request) bool {
	if r.URL.RawQuery == "" {
		return true
	}
	if len(r.URL.RawQuery) > 4096 {
		return false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return false
	}
	allowLargeMints := r.Method == http.MethodGet && (r.URL.Path == "/api/v1/solana/prices" || r.URL.Path == "/api/v1/solana/tokens/meta" || r.URL.Path == "/api/v1/solana/token-icons")
	allowLargeTopics := r.Method == http.MethodGet && r.URL.Path == "/api/v1/stream/sse"
	for key, values := range q {
		maxLen := 800
		if (allowLargeMints && key == "mints") || (allowLargeTopics && key == "topics") {
			maxLen = 3072
		}
		if len(values) != 1 || len(values[0]) > maxLen {
			return false
		}
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/stream/sse":
		for key := range q {
			if key != "topics" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/wallets/private-deposit/status":
		for key := range q {
			if key != "depositAddress" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/system/audit-log":
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/system/backup":
		for key := range q {
			if key != "envelope" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/storage/inventory":
		for key := range q {
			if key != "venue" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/storage/export":
		for key := range q {
			if key != "venue" && key != "symbol" && key != "interval" && key != "format" && key != "from" && key != "to" {
				return false
			}
		}
		return true
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/market/storage/series":
		for key := range q {
			if key != "venue" && key != "symbol" && key != "interval" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/v2/usage":
		for key := range q {
			if key != "profileId" && key != "days" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/v2/approvals":
		for key := range q {
			if key != "status" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/v2/task-threads":
		for key := range q {
			if key != "profileId" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/v2/threads":
		for key := range q {
			if key != "profileId" && key != "archived" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/agents/v2/threads/") && validPathSegment(strings.TrimPrefix(r.URL.Path, "/api/v1/agents/v2/threads/")):
		for key := range q {
			if key != "limit" && key != "beforeSeq" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/v2/memories":
		for key := range q {
			switch key {
			case "profileId", "q", "scope", "limit", "excludeDrafts":
			default:
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/market/instruments" || r.URL.Path == "/api/v1/market/mids"):
		for key := range q {
			if key != "venue" && key != "network" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/icon":
		for key := range q {
			if key != "symbol" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/icons":
		for key := range q {
			if key != "symbols" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/candles":
		for key := range q {
			switch key {
			case "venue", "network", "symbol", "interval", "style", "limit", "from", "to", "pool", "mode", "provider", "brickSize", "rangeSize", "reversal", "boxSize", "lineBreakCount", "tickCount", "volumeThreshold":
			default:
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/solana/pools":
		for key := range q {
			if key != "mint" && key != "fresh" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/solana/markers":
		for key := range q {
			if key != "walletId" && key != "mint" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/dex/pools":
		for key := range q {
			if key != "chain" && key != "q" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/market/orderbook" || r.URL.Path == "/api/v1/market/trades"):
		for key := range q {
			if key != "venue" && key != "network" && key != "symbol" && key != "limit" && key != "pool" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/footprint":
		for key := range q {
			if key != "venue" && key != "network" && key != "symbol" && key != "interval" && key != "stepSize" && key != "tickMult" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/macro":
		for key := range q {
			if key != "seriesId" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/sec":
		for key := range q {
			if key != "cik" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/cohorts":
		for key := range q {
			if key != "window" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/drawings":
		for key := range q {
			if key != "venue" && key != "symbol" && key != "interval" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/stream":
		for key := range q {
			if key != "venue" && key != "network" && key != "symbol" && key != "interval" && key != "style" && key != "subs" && key != "noSnapshot" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/points":
		for key := range q {
			switch key {
			case "dataset", "venue", "network", "symbol", "base", "interval", "from", "to", "limit", "format":
			default:
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/composite":
		for key := range q {
			if key != "base" && key != "windowSec" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/options/gex":
		for key := range q {
			if key != "base" && key != "expiry" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/heatmap":
		for key := range q {
			if key != "venue" && key != "network" && key != "symbol" && key != "from" && key != "to" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/tpo":
		for key := range q {
			if key != "venue" && key != "network" && key != "symbol" && key != "interval" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/liquidations":
		for key := range q {
			if key != "base" && key != "venue" && key != "network" && key != "from" && key != "to" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/intel/hyperliquid":
		for key := range q {
			if key != "window" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/market/intel/calendar" || r.URL.Path == "/api/v1/market/intel/treasury-yields"):
		for key := range q {
			if key != "days" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/market/intel/perps-matrix":
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/market/intel/liqmap" || r.URL.Path == "/api/v1/market/intel/seasonality"):
		for key := range q {
			if key != "venue" && key != "symbol" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/market/intel/defillama" || r.URL.Path == "/api/v1/market/intel/screener" || r.URL.Path == "/api/v1/market/intel/cot" || r.URL.Path == "/api/v1/market/intel/etf-flows" || r.URL.Path == "/api/v1/market/intel/btc-onchain"):
		return len(q) == 0
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/events":
		for key := range q {
			switch key {
			case "category", "region", "ticker", "q", "minUrgency", "since", "lang", "translateLang", "signalOnly", "limit":
			default:
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/stories":
		for key := range q {
			switch key {
			case "category", "catalyst", "region", "ticker", "lane", "q", "minImportance", "minCredibility", "excludeNoise", "hours", "lang", "translateLang", "limit":
			default:
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/pulse":
		for key := range q {
			if key != "hours" && key != "category" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/outcomes":
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/map":
		for key := range q {
			if key != "category" && key != "minUrgency" && key != "hours" && key != "lang" && key != "translateLang" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/predictions":
		for key := range q {
			if key != "venue" && key != "category" && key != "q" && key != "limit" && key != "includeSports" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/match-markets":
		for key := range q {
			switch key {
			case "storyId", "title", "summary", "tickers", "category", "limit", "live":
			default:
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/directory":
		for key := range q {
			switch key {
			case "lang", "topic", "category", "region", "method", "tier", "q", "enabledOnly", "offset", "limit":
			default:
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/live-video/resolve":
		for key := range q {
			if key != "channel" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/predictions/polymarket/book":
		for key := range q {
			if key != "marketId" && key != "slug" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/predictions/polymarket/orders":
		for key := range q {
			if key != "marketId" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/predictions/polymarket/l2-status":
		for key := range q {
			if key != "walletId" && key != "network" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/predictions/polymarket/readiness":
		for key := range q {
			if key != "walletId" && key != "network" && key != "negRisk" && key != "force" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/predictions/polymarket/positions":
		for key := range q {
			if key != "walletId" && key != "force" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/predictions/polymarket/search":
		for key := range q {
			if key != "q" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/predictions/polymarket/wallet-config":
		for key := range q {
			if key != "walletId" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/intel/stream":
		for key := range q {
			if key != "category" && key != "region" && key != "ticker" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/automation/notifications":
		for key := range q {
			if key != "limit" && key != "unreadOnly" && key != "severity" && key != "source" {
				return false
			}
		}
		return true
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/automation/notifications":
		for key := range q {
			if key != "source" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/lab/runs" || (strings.HasPrefix(r.URL.Path, "/api/v1/lab/scripts/") && strings.HasSuffix(r.URL.Path, "/versions"))):
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/desk/lessons":
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/desk/journal":
		for key := range q {
			if key != "symbol" && key != "outcome" && key != "source" && key != "tag" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/trade/solana/triggers":
		for key := range q {
			if key != "walletId" && key != "status" {
				return false
			}
		}
		return true
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/cex/credentials":
		for key := range q {
			if key != "venue" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/equities/quotes" || r.URL.Path == "/api/v1/equities/options"):
		for key := range q {
			if key != "symbol" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/swarm/signals":
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks":
		for key := range q {
			if key != "goal" && key != "status" && key != "q" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/pulses":
		for key := range q {
			if key != "goal" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/tasks/") &&
		(strings.HasSuffix(r.URL.Path, "/runs") || strings.HasSuffix(r.URL.Path, "/logs")):
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case (r.Method == http.MethodGet && (r.URL.Path == "/api/v1/mining/status" || r.URL.Path == "/api/v1/mining/round" || r.URL.Path == "/api/v1/mining/oracle" || r.URL.Path == "/api/v1/mining/protocol-stats" || r.URL.Path == "/api/v1/mining/lifecycle" || r.URL.Path == "/api/v1/mining/lifecycle/preflight-stop")) ||
		(r.Method == http.MethodPost && (r.URL.Path == "/api/v1/mining/lifecycle/activate" || r.URL.Path == "/api/v1/mining/lifecycle/resume" || r.URL.Path == "/api/v1/mining/lifecycle/reconcile" || r.URL.Path == "/api/v1/mining/lifecycle/deactivate" || r.URL.Path == "/api/v1/mining/self-keeper/toggle")) ||
		(r.Method == http.MethodPut && (r.URL.Path == "/api/v1/mining/settings" || r.URL.Path == "/api/v1/mining/journal-notes")):
		for key := range q {
			if key != "cluster" && key != "walletId" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mining/candles":
		for key := range q {
			if key != "interval" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mining/stream":
		for key := range q {
			if key != "mode" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mining/leaderboard":
		for key := range q {
			if key != "cluster" && key != "window" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/mining/portfolio" || r.URL.Path == "/api/v1/mining/staking" || r.URL.Path == "/api/v1/mining/journal-notes" || r.URL.Path == "/api/v1/mining/fcod-staking/state"):
		for key := range q {
			if key != "cluster" && key != "walletId" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mining/wallet-ledger":
		for key := range q {
			if key != "cluster" && key != "walletId" && key != "sync" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mining/history":
		for key := range q {
			if key != "limit" && key != "walletId" {
				return false
			}
		}
		return true
	case (r.Method == http.MethodGet || r.Method == http.MethodPut) && r.URL.Path == "/api/v1/mining/policy" ||
		r.Method == http.MethodGet && r.URL.Path == "/api/v1/mining/sessions":
		for key := range q {
			if key != "walletId" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/wallets/export/tax-csv":
		for key := range q {
			if key != "format" && key != "envelope" {
				return false
			}
		}
		return true
	case (r.Method == http.MethodGet || r.Method == http.MethodPost) && r.URL.Path == "/api/v1/wallets/balances/summary":
		for key := range q {
			if key != "force" {
				return false
			}
		}
		return true
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/wallets/") && strings.HasSuffix(r.URL.Path, "/balance"):
		for key := range q {
			if key != "force" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/wallets/") && strings.HasSuffix(r.URL.Path, "/history"):
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/wallets/venues/lighter/lookup":
		for key := range q {
			if key != "l1Address" && key != "network" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/wallets/venues/") &&
		(strings.HasSuffix(r.URL.Path, "/balance") || strings.HasSuffix(r.URL.Path, "/positions") || strings.HasSuffix(r.URL.Path, "/orders") || strings.HasSuffix(r.URL.Path, "/order-history") || strings.HasSuffix(r.URL.Path, "/fills") || strings.HasSuffix(r.URL.Path, "/funding") || strings.HasSuffix(r.URL.Path, "/portfolio") || strings.HasSuffix(r.URL.Path, "/spot-balances") || strings.HasSuffix(r.URL.Path, "/twap/fills")):
		for key := range q {
			if key != "limit" && key != "vaultAddress" {
				return false
			}
		}
		return true
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/wallets/"):
		for key := range q {
			if key != "ackFundedDelete" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/evm/wallets/") && strings.HasSuffix(r.URL.Path, "/balance"):
		for key := range q {
			if key != "tokens" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/evm/wallets/") && strings.HasSuffix(r.URL.Path, "/ledger"):
		for key := range q {
			if key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solana/tokens/search":
		for key := range q {
			if key != "q" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solana/tokens/discover":
		for key := range q {
			if key != "category" && key != "limit" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solana/tokens/meta":
		for key := range q {
			if key != "mints" && key != "walletId" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solana/tokens/audit":
		for key := range q {
			if key != "mint" && key != "walletId" && key != "fresh" {
				return false
			}
		}
		return true
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/market/custom-feeds":
		for key := range q {
			if key != "venue" && key != "symbol" && key != "interval" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solana/prices":
		for key := range q {
			if key != "mints" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solana/token-icons":
		for key := range q {
			if key != "mints" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solana/token-icon":
		for key := range q {
			if key != "mint" && key != "format" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solana/defi/pools":
		for key := range q {
			if key != "category" && key != "q" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/hub/versions":
		for key := range q {
			if key != "id" {
				return false
			}
		}
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/hub/diff":
		for key := range q {
			if key != "id" && key != "version" && key != "against" {
				return false
			}
		}
		return true
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/hub/sources":
		for key := range q {
			if key != "id" {
				return false
			}
		}
		return true
	case r.Method == http.MethodPost && StreamingRoute(r.URL.Path):
		for key, values := range q {
			if key != "stream" || (values[0] != "0" && values[0] != "1") {
				return false
			}
		}
		return true
	default:
		return false
	}
}
