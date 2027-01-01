package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestPRS4DesktopStreamingBackupAndRestoreProxy(t *testing.T) {
	t.Parallel()

	// Mock Core server that validates streaming > 64 KiB upload on /restore and binary download on /backup.
	const digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	var gotRestoreLen int
	var gotPassphrase, gotClaimCode, gotStepUp string
	mockCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/backup/status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"staleWarning":true,"staleReason":"never_backed_up"}`))
		case "/api/v1/system/backup":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="fased-backup-test.fasedbackup"`)
			w.Header().Set("X-Fased-Archive-Bytes", "96000")
			w.Header().Set("X-Fased-Archive-SHA256", digest)
			w.Header().Set("X-Fased-Backup-Format", "fased-backup/2")
			w.Header().Set("X-Fased-Custody-Included", "true")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("FASEDBK2"), 12000)) // 96 KiB streaming response
		case "/api/v1/system/restore/verify":
			if r.Header.Get("X-Fased-Backup-Passphrase-B64") != "5a+G6ZKl" || r.Header.Get("X-Fased-Backup-Passphrase") != "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if n, err := io.Copy(io.Discard, r.Body); err != nil || n != 96*1024 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"valid":true}`))
		case "/api/v1/system/restore":
			if hashes := r.Header.Values("X-Fased-Archive-SHA256"); len(hashes) != 1 || hashes[0] != digest {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			gotPassphrase = r.Header.Get("X-Fased-Backup-Passphrase")
			gotClaimCode = r.Header.Get("X-Fased-Claim-Code")
			gotStepUp = r.Header.Get("X-Fased-Step-Up")
			raw, _ := io.ReadAll(r.Body)
			gotRestoreLen = len(raw)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"restored":true,"format":"fased-backup/2","reloadRequired":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(mockCore.Close)

	h := NewHandler(t.TempDir(), nil)
	h.poolEnabled = false
	h.newClient = func(_ context.Context, _ string) (*core.Client, bool, json.RawMessage, error) {
		return &core.Client{
			Endpoint: core.Endpoint{URL: mockCore.URL, InstanceID: "inst-desktop-a"},
			HTTP:     mockCore.Client(),
		}, false, nil, nil
	}

	// 1. GET /api/v1/system/backup/status allowed and proxied.
	reqStatus := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/system/backup/status", nil)
	reqStatus.Host = "wails.localhost"
	reqStatus.Header.Set("Origin", "http://wails.localhost")
	recStatus := httptest.NewRecorder()
	h.ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK {
		t.Fatalf("desktop backup status proxy failed: %d %s", recStatus.Code, recStatus.Body.String())
	}

	// 2. POST /api/v1/system/backup streams application/octet-stream + preserves backup headers.
	reqBk := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/system/backup", bytes.NewReader([]byte(`{"mode":"full","passphrase":"test-passphrase-1234"}`)))
	reqBk.Host = "wails.localhost"
	reqBk.Header.Set("Origin", "http://wails.localhost")
	reqBk.Header.Set("Content-Type", "application/json")
	recBk := httptest.NewRecorder()
	h.ServeHTTP(recBk, reqBk)
	if recBk.Code != http.StatusOK || recBk.Body.Len() != 96000 {
		t.Fatalf("desktop backup download proxy failed: code=%d len=%d", recBk.Code, recBk.Body.Len())
	}
	if recBk.Header().Get("X-Fased-Backup-Format") != "fased-backup/2" || recBk.Header().Get("X-Fased-Custody-Included") != "true" {
		t.Fatalf("desktop proxy dropped backup headers: %+v", recBk.Header())
	}

	if recBk.Header().Get("X-Fased-Archive-Bytes") != "96000" || recBk.Header().Get("X-Fased-Archive-SHA256") != digest {
		t.Error("desktop dropped the archive size or digest")
	}
	const maxArchive int64 = 4160 << 20
	if maxBackupRestoreUploadBytes != maxArchive || responseLimit("/api/v1/system/backup") != maxArchive {
		t.Error("desktop upload and download limits disagree with Core")
	}

	// 3. POST /api/v1/system/restore streams > 64 KiB upload body (bypassing 16 KiB RequestBodyLimit!)
	// and resets pinned h.instance after HTTP 200 so reload reconnects cleanly!
	uploadPayload := bytes.Repeat([]byte{0xAB}, 96*1024)
	reqRest := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/system/restore", bytes.NewReader(uploadPayload))
	reqRest.Host = "wails.localhost"
	reqRest.Header.Set("Origin", "http://wails.localhost")
	reqRest.Header.Set("Content-Type", "application/octet-stream")
	reqRest.Header.Set("X-Fased-Backup-Passphrase", "pass-desktop-999")
	reqRest.Header.Set("X-Fased-Claim-Code", "claim-123")
	reqRest.Header.Set("X-Fased-Archive-SHA256", digest)
	reqRest.Header.Set("X-Fased-Step-Up", "stepup-456")
	verify := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/system/restore/verify", bytes.NewReader(uploadPayload))
	verify.Header.Set("Origin", "http://wails.localhost")
	verify.Header.Set("Content-Type", "application/octet-stream")
	verify.Header.Set("X-Fased-Backup-Passphrase-B64", "5a+G6ZKl")
	recVerify := httptest.NewRecorder()
	h.ServeHTTP(recVerify, verify)
	if recVerify.Code != http.StatusOK {
		t.Fatalf("encoded verify failed: %d", recVerify.Code)
	}
	oversized := httptest.NewRequest(http.MethodPost, reqRest.URL.String(), nil)
	oversized.Header = reqRest.Header.Clone()
	oversized.ContentLength = maxArchive + 1
	tooLarge := httptest.NewRecorder()
	h.ServeHTTP(tooLarge, oversized)
	if tooLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized request returned %d", tooLarge.Code)
	}
	duplicate := httptest.NewRequest(http.MethodPost, reqRest.URL.String(), bytes.NewReader(uploadPayload))
	duplicate.Header = reqRest.Header.Clone()
	duplicate.Header.Add("X-Fased-Archive-SHA256", digest)
	rejected := httptest.NewRecorder()
	h.ServeHTTP(rejected, duplicate)
	if rejected.Code != http.StatusBadRequest {
		t.Fatalf("ambiguous digest was not rejected: %d", rejected.Code)
	}
	recRest := httptest.NewRecorder()
	h.ServeHTTP(recRest, reqRest)
	if recRest.Code != http.StatusOK {
		t.Fatalf("desktop streaming restore failed: %d %s", recRest.Code, recRest.Body.String())
	}
	if gotRestoreLen != len(uploadPayload) || gotPassphrase != "pass-desktop-999" || gotClaimCode != "claim-123" || gotStepUp != "stepup-456" {
		t.Fatalf("desktop streaming restore headers/body mismatch: len=%d pass=%q claim=%q stepup=%q", gotRestoreLen, gotPassphrase, gotClaimCode, gotStepUp)
	}
	h.mu.Lock()
	pinnedAfter := h.instance
	h.mu.Unlock()
	if pinnedAfter != "" {
		t.Fatalf("expected desktop h.instance to reset after restore 200 OK, got %q", pinnedAfter)
	}
}
