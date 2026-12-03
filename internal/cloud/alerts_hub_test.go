package cloud

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRunnerWakeupSignatureVerification(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)
	now := time.Unix(1_760_000_000, 0).UTC()
	body := []byte(`{"schema":"fased-runner-alert/1","deliveryId":"dlv_abc","kind":"task_due","title":"Task due"}`)

	sig, err := SignRunnerWakeupBody(priv, "dlv_abc", now.Unix(), body)
	if err != nil {
		t.Fatalf("SignRunnerWakeupBody: %v", err)
	}
	if err := VerifyRunnerWakeupSignature(pubHex, "dlv_abc", strconv.FormatInt(now.Unix(), 10), body, sig, now); err != nil {
		t.Fatalf("expected valid signature, got: %v", err)
	}

	// Tampered body must fail.
	tampered := []byte(`{"schema":"fased-runner-alert/1","deliveryId":"dlv_abc","kind":"task_due","title":"Tampered"}`)
	if err := VerifyRunnerWakeupSignature(pubHex, "dlv_abc", strconv.FormatInt(now.Unix(), 10), tampered, sig, now); err == nil {
		t.Fatal("expected tampered body rejection")
	}

	// Stale timestamp (> 300s) must fail replay guard.
	if err := VerifyRunnerWakeupSignature(pubHex, "dlv_abc", strconv.FormatInt(now.Unix(), 10), body, sig, now.Add(6*time.Minute)); err == nil {
		t.Fatal("expected stale timestamp rejection")
	}

	// Wrong key must fail.
	otherPub, _, _ := ed25519.GenerateKey(nil)
	if err := VerifyRunnerWakeupSignature(hex.EncodeToString(otherPub), "dlv_abc", strconv.FormatInt(now.Unix(), 10), body, sig, now); err == nil {
		t.Fatal("expected untrusted pubkey rejection")
	}
}

func TestCloudAlertsAndHubHTTPHelpers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/runner/alerts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subjectKey":    "tok-1",
				"telegramReady": true,
				"targets": []map[string]any{
					{"targetId": "tok-1:webhook", "channel": "webhook", "webhookUrl": "https://example.com/hook", "minNewsUrgency": 0.85, "enabled": true},
				},
				"deliveries": []map[string]any{},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/runner/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":           "ok",
				"totalSyncedTasks": 4,
				"activeWorkspaces": 2,
				"regions":          []string{"us-east"},
				"recentTicks": []map[string]any{
					{"tick_at": 1760000100, "region": "global-edge", "due_tasks": 1, "dispatched_tasks": 1, "news_refreshed": 5, "duration_ms": 42, "summary": "evaluated=4 due=1"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/hub/catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"packages": []map[string]any{
					{"id": "remote-pkg", "kind": "wen_curve", "name": "Remote Curve", "version": "1.0.0", "authorPubKeyHex": "aa", "signatureHex": "bb", "payload": "{}"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/hub/publish":
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(map[string]any{"published": true})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	alerts, err := FetchRunnerAlerts(ctx, srv.Client(), srv.URL, "tok-1")
	if err != nil || len(alerts.Targets) != 1 || !alerts.TelegramReady {
		t.Fatalf("FetchRunnerAlerts: %+v err=%v", alerts, err)
	}
	st, err := FetchRunnerStatus(ctx, srv.Client(), srv.URL, "tok-1")
	if err != nil || st.TotalSyncedTasks != 4 || len(st.RecentTicks) != 1 || st.RecentTicks[0].DurationMs != 42 {
		t.Fatalf("FetchRunnerStatus: %+v err=%v", st, err)
	}
	pkgs, err := FetchRemoteHubCatalog(ctx, srv.Client(), srv.URL)
	if err != nil || len(pkgs) != 1 || pkgs[0].ID != "remote-pkg" {
		t.Fatalf("FetchRemoteHubCatalog: %+v err=%v", pkgs, err)
	}
	if err := PublishRemoteHubPackage(ctx, srv.Client(), srv.URL, pkgs[0]); err != nil {
		t.Fatalf("PublishRemoteHubPackage: %v", err)
	}
}

func TestFormatCloudHTTPErrorSanitizesAndTruncates(t *testing.T) {
	t.Parallel()
	// > 10 KiB body with control chars, newlines, and multi-byte UTF-8 rune boundary around 512 bytes.
	payload := append([]byte("line1\nline2\r\t\x00\x1b"), []byte(strings.Repeat("é", 6000))...)
	err := formatCloudHTTPError("cloud runner relay", 502, payload)
	if err == nil {
		t.Fatal("expected formatted error")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "cloud runner relay HTTP 502: ") {
		t.Fatalf("unexpected prefix: %q", msg)
	}
	if !strings.HasSuffix(msg, "...[truncated]") {
		t.Fatalf("expected truncated suffix, got %q", msg)
	}
	if !utf8.ValidString(msg) {
		t.Fatalf("truncated error is not valid UTF-8: %q", msg)
	}
	if strings.ContainsAny(msg, "\n\r\t\x00\x1b") {
		t.Fatalf("control/newline leaked into formatted error: %q", msg)
	}
	bodyPart := strings.TrimSuffix(strings.TrimPrefix(msg, "cloud runner relay HTTP 502: "), "...[truncated]")
	if len(bodyPart) > maxCloudErrorBodyBytes {
		t.Fatalf("truncated body exceeded %d bytes: %d", maxCloudErrorBodyBytes, len(bodyPart))
	}
	if emptyErr := formatCloudHTTPError("runner status", 503, []byte(" \n\t ")); emptyErr.Error() != "runner status HTTP 503" {
		t.Fatalf("unexpected empty body formatting: %q", emptyErr.Error())
	}
}
