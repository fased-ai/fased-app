package httpapi

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSecurityHeadersAndOrigins(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	SetSecurityHeaders(rec)
	csp := rec.Header().Get("Content-Security-Policy")
	if rec.Header().Get("X-Frame-Options") != "DENY" ||
		!strings.Contains(csp, "default-src 'self'") ||
		!strings.Contains(csp, "frame-src https://www.youtube-nocookie.com") ||
		!strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("unexpected security headers: %v", rec.Header())
	}
	if !IsLoopbackHost("127.0.0.1") || !IsLoopbackHost("::1") || IsLoopbackHost("10.0.0.1") || IsLoopbackHost("localhost") {
		t.Fatal("unexpected IsLoopbackHost result")
	}
	canon, host, err := ValidatePublicOrigin("https://fased.tail123.ts.net/")
	if err != nil || canon != "https://fased.tail123.ts.net" || host != "fased.tail123.ts.net" {
		t.Fatalf("ValidatePublicOrigin failed: %q %q %v", canon, host, err)
	}
	for _, bad := range []string{"http://example.com", "https://user@example.com", "https://example.com/api", "https://example.com?a=1"} {
		if _, _, err := ValidatePublicOrigin(bad); err == nil {
			t.Fatalf("admitted bad public origin %q", bad)
		}
	}
}

func TestDecodeStrictJSONGuards(t *testing.T) {
	t.Parallel()
	type payload struct {
		Name string `json:"name"`
	}

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"ok"}`))
	rec := httptest.NewRecorder()
	var dst payload
	if !DecodeStrictJSON(rec, req, 1024, &dst) || dst.Name != "ok" {
		t.Fatalf("expected valid decode, got ok=%v dst=%+v", false, dst)
	}

	for _, body := range []string{
		`{"name":"ok","extra":1}`,
		`{"name":"ok"}{"name":"two"}`,
		`{"name":"` + strings.Repeat("x", 2000) + `"}`,
	} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		if DecodeStrictJSON(rec, req, 128, &dst) {
			t.Fatalf("admitted strict JSON violation: %q", body)
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 status, got %d", rec.Code)
		}
	}

	rec = httptest.NewRecorder()
	WriteError(rec, http.StatusForbidden, "denied")
	var errBody map[string]string
	if rec.Code != http.StatusForbidden || json.Unmarshal(rec.Body.Bytes(), &errBody) != nil || errBody["error"] != "denied" {
		t.Fatalf("unexpected WriteError output: %d %q", rec.Code, rec.Body.String())
	}
}

func TestServeStaticAsset(t *testing.T) {
	t.Parallel()
	assets := fstest.MapFS{
		"index.html":        {Data: []byte("<html>ok</html>")},
		"favicon.svg":       {Data: []byte("<svg></svg>")},
		"assets/app-123.js": {Data: []byte("console.log(1)")},
	}

	rec := httptest.NewRecorder()
	ServeStaticAsset(rec, httptest.NewRequest(http.MethodGet, "/unknown-route", nil), assets)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || rec.Body.String() != "<html>ok</html>" {
		t.Fatalf("unexpected SPA fallback response: %d %v %q", rec.Code, rec.Header(), rec.Body.String())
	}

	rec = httptest.NewRecorder()
	ServeStaticAsset(rec, httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil), assets)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") || rec.Header().Get("ETag") == "" {
		t.Fatalf("unexpected hashed asset response: %d %v", rec.Code, rec.Header())
	}

	// Non-hashed static assets must not receive immutable caching, and should support ETag/304.
	favRec := httptest.NewRecorder()
	ServeStaticAsset(favRec, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil), assets)
	if favRec.Code != http.StatusOK || strings.Contains(favRec.Header().Get("Cache-Control"), "immutable") || !strings.Contains(favRec.Header().Get("Cache-Control"), "max-age=3600") {
		t.Fatalf("unexpected non-hashed asset response: %d %v", favRec.Code, favRec.Header())
	}
	etag := favRec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on static asset")
	}
	condReq := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
	condReq.Header.Set("If-None-Match", etag)
	condRec := httptest.NewRecorder()
	ServeStaticAsset(condRec, condReq, assets)
	if condRec.Code != http.StatusNotModified || condRec.Body.Len() != 0 {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d len=%d", condRec.Code, condRec.Body.Len())
	}

	rec = httptest.NewRecorder()
	ServeStaticAsset(rec, httptest.NewRequest(http.MethodPost, "/", nil), assets)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	ServeStaticAsset(rec, httptest.NewRequest(http.MethodGet, "/", nil), nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on nil FS, got %d", rec.Code)
	}
}

func TestServePrecompressedStaticAsset(t *testing.T) {
	t.Parallel()
	const plainJS = "export const hello = 'precompressed';\n"
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	if _, err := zw.Write([]byte(plainJS)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	gzBytes := gzBuf.Bytes()
	assets := fstest.MapFS{
		"index.html":           {Data: []byte("<html>ok</html>")},
		"assets/app-123.js.gz": {Data: gzBytes},
	}

	// Client accepts gzip: serve raw .gz with Content-Encoding: gzip + Vary
	req := httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil)
	req.Header.Set("Accept-Encoding", "gzip, br")
	rec := httptest.NewRecorder()
	ServeStaticAsset(rec, req, assets)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("unexpected gzip response: %d headers=%v", rec.Code, rec.Header())
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") || !bytes.Equal(rec.Body.Bytes(), gzBytes) {
		t.Fatalf("unexpected gzip payload/type: ct=%q len=%d", rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// HEAD returns exact gzip Content-Length and empty body
	headReq := httptest.NewRequest(http.MethodHead, "/assets/app-123.js", nil)
	headReq.Header.Set("Accept-Encoding", "gzip")
	headRec := httptest.NewRecorder()
	ServeStaticAsset(headRec, headReq, assets)
	if headRec.Code != http.StatusOK || headRec.Header().Get("Content-Length") != strconv.Itoa(len(gzBytes)) || headRec.Body.Len() != 0 {
		t.Fatalf("unexpected HEAD gzip response: code=%d cl=%q bodyLen=%d", headRec.Code, headRec.Header().Get("Content-Length"), headRec.Body.Len())
	}

	// Client does not accept gzip or explicitly sets gzip;q=0: serve decompressed body
	for _, ae := range []string{"", "gzip;q=0, deflate"} {
		plainReq := httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil)
		if ae != "" {
			plainReq.Header.Set("Accept-Encoding", ae)
		}
		plainRec := httptest.NewRecorder()
		ServeStaticAsset(plainRec, plainReq, assets)
		if plainRec.Code != http.StatusOK || plainRec.Header().Get("Content-Encoding") != "" || plainRec.Body.String() != plainJS {
			t.Fatalf("Accept-Encoding=%q: expected plain decompressed body, got code=%d enc=%q body=%q", ae, plainRec.Code, plainRec.Header().Get("Content-Encoding"), plainRec.Body.String())
		}
		if plainRec.Header().Get("Content-Length") != strconv.Itoa(len(plainJS)) {
			t.Fatalf("Accept-Encoding=%q: expected Content-Length=%d, got %q", ae, len(plainJS), plainRec.Header().Get("Content-Length"))
		}
		if plainRec.Header().Get("ETag") == rec.Header().Get("ETag") {
			t.Fatalf("expected distinct gzip vs plain ETag, both were %q", plainRec.Header().Get("ETag"))
		}
	}

	// Cross-encoding If-None-Match must not return 304 when gzip ETag is sent by non-gzip client.
	crossReq := httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil)
	crossReq.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	crossRec := httptest.NewRecorder()
	ServeStaticAsset(crossRec, crossReq, assets)
	if crossRec.Code != http.StatusOK || crossRec.Body.String() != plainJS {
		t.Fatalf("expected 200 plain body on cross-encoding ETag, got code=%d body=%q", crossRec.Code, crossRec.Body.String())
	}
}

func TestC8WebAuthnOrigin(t *testing.T) {
	const local = "http://localhost:7331"
	const remote = "https://app.test"
	allowed := map[string]bool{local: true, remote: true}
	for _, tc := range []struct{ base, origin, rp string }{
		{local, local, "localhost"}, {remote, remote, "app.test"}, {local, remote, ""}, {remote, "", ""}, {remote, "https://other.test", ""},
	} {
		r := httptest.NewRequest("POST", tc.base, nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-Forwarded-Proto", "https")
		rp, origin, err := WebAuthnOrigin(r, allowed)
		if rp != tc.rp || (err == nil) != (tc.rp != "") || (err == nil && origin != tc.origin) {
			t.Error(tc, err)
		}
	}
}

func TestD3MutationTransport(t *testing.T) {
	const origin = "https://example.test"
	for _, tc := range []struct {
		method, media, origin string
		binary                bool
		want                  int
	}{
		{"POST", "application/json; charset=utf-8", origin, false, 200},
		{"PUT", "application/json", origin, false, 200},
		{"PUT", "application/octet-stream", origin, true, 405},
		{"POST", "application/octet-stream", origin, true, 200},
		{"POST", "application/json", origin, true, 415},
		{"POST", "application/octet-stream", origin, false, 415},
		{"POST", "application/json", "", false, 403},
	} {
		r := httptest.NewRequest(tc.method, "/", nil)
		r.Header.Set("Content-Type", tc.media)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		ok := RequireMutation(w, r, map[string]bool{origin: true}, tc.binary)
		if ok != (tc.want == 200) || w.Code != tc.want {
			t.Errorf("%+v got %d", tc, w.Code)
		}
	}
}
