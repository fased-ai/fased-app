package httpapi

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPRS3bWrapGzipCompressionBypassAndResponseController(t *testing.T) {
	t.Parallel()

	bigPayload := map[string]string{"data": strings.Repeat("fased-efficiency-", 120)}
	smallPayload := map[string]string{"ok": "yes"}

	mux := http.NewServeMux()
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, bigPayload)
	})
	mux.HandleFunc("/small", func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, smallPayload)
	})
	mux.HandleFunc("/sse", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+strings.Repeat("x", 2048)+"\n\n")
	})
	mux.HandleFunc("/etag", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		WriteJSON(w, http.StatusOK, bigPayload)
	})
	mux.HandleFunc("/deadline", func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		if err := rc.SetWriteDeadline(time.Now().Add(time.Minute)); err != nil {
			http.Error(w, "deadline failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		WriteJSON(w, http.StatusOK, bigPayload)
	})

	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WrapGzip(w, r, mux.ServeHTTP)
	})

	// 1. >1 KiB JSON with Accept-Encoding: gzip gets compressed cleanly and decodes back identically.
	req := httptest.NewRequest(http.MethodGet, "/big", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected gzipped response for >1 KiB JSON, got code=%d hdr=%v", rec.Code, rec.Header())
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	plain, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil || !strings.Contains(string(plain), "fased-efficiency-") {
		t.Fatalf("unexpected gunzipped body: err=%v len=%d", err, len(plain))
	}

	// 2. <=1 KiB JSON skips gzip to avoid header/CPU overhead.
	smallReq := httptest.NewRequest(http.MethodGet, "/small", nil)
	smallReq.Header.Set("Accept-Encoding", "gzip")
	smallRec := httptest.NewRecorder()
	wrapped.ServeHTTP(smallRec, smallReq)
	if smallRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected <=1 KiB JSON not to be gzipped, got %q", smallRec.Header().Get("Content-Encoding"))
	}

	// 3. HEAD requests, missing Accept-Encoding, SSE streams, and ETag responses bypass gzip.
	headReq := httptest.NewRequest(http.MethodHead, "/big", nil)
	headReq.Header.Set("Accept-Encoding", "gzip")
	headRec := httptest.NewRecorder()
	wrapped.ServeHTTP(headRec, headReq)
	if headRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected HEAD to bypass gzip, got %q", headRec.Header().Get("Content-Encoding"))
	}

	noGzipReq := httptest.NewRequest(http.MethodGet, "/big", nil)
	noGzipRec := httptest.NewRecorder()
	wrapped.ServeHTTP(noGzipRec, noGzipReq)
	if noGzipRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected missing Accept-Encoding to bypass gzip, got %q", noGzipRec.Header().Get("Content-Encoding"))
	}

	sseReq := httptest.NewRequest(http.MethodGet, "/sse", nil)
	sseReq.Header.Set("Accept-Encoding", "gzip")
	sseRec := httptest.NewRecorder()
	wrapped.ServeHTTP(sseRec, sseReq)
	if sseRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected text/event-stream to bypass gzip, got %q", sseRec.Header().Get("Content-Encoding"))
	}

	etagReq := httptest.NewRequest(http.MethodGet, "/etag", nil)
	etagReq.Header.Set("Accept-Encoding", "gzip")
	etagRec := httptest.NewRecorder()
	wrapped.ServeHTTP(etagRec, etagReq)
	if etagRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected strong ETag response to bypass gzip, got %q", etagRec.Header().Get("Content-Encoding"))
	}

	// 4. Unwrap() forwards to underlying net/http server writer so ResponseController.SetWriteDeadline works.
	srv := httptest.NewServer(wrapped)
	defer srv.Close()
	dlReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/deadline", nil)
	dlReq.Header.Set("Accept-Encoding", "gzip")
	dlResp, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(dlReq)
	if err != nil {
		t.Fatalf("deadline request failed: %v", err)
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || dlResp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected 200 gzip through ResponseController deadline route, got %d hdr=%v", dlResp.StatusCode, dlResp.Header)
	}
}
