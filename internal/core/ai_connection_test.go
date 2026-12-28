package core

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tasks"
)

const testAPIKey = "fased-test-disposable-openai-connection-key"
const testVaultPassword = "disposable-vault-password"

func TestAIConnectionEncryptedStorage(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	v, e := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Key: testAPIKey, Passphrase: testVaultPassword})
	if e != nil || v.Ref == "" || v.Locked || v.LiveCallsEnabled {
		t.Fatal("save", v, e)
	}
	b, e := os.ReadFile(filepath.Join(s.dir, "ai-credentials.json"))
	if e != nil || strings.Contains(string(b), testAPIKey) || strings.Contains(string(b), testVaultPassword) {
		t.Fatal("plaintext credential")
	}
	s.AI.LockAIConnection()
	if _, e = s.AI.ChangeAIConnection(context.Background(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: "wrong-password"}); e == nil {
		t.Fatal("wrong password unlocked vault")
	}
	if _, e = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: testVaultPassword}); e != nil {
		t.Fatal(e)
	}
	token, e := s.NewSession(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	if e = s.endSession(t.Context(), token, signOut); e != nil {
		t.Fatal(e)
	}
	if s.AI.AiConnectionValid(v.Ref) {
		t.Fatal("logout left credentials unlocked")
	}
}

func saveTestConnection(t *testing.T, s *Store) AIConnectionView {
	t.Helper()
	v, e := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Key: testAPIKey, Passphrase: testVaultPassword})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func httpsFixture(t *testing.T, handler http.HandlerFunc) http.RoundTripper {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	rt, e := newOpenAIHTTPSFixture(server.URL, roots)
	if e != nil {
		t.Fatal(e)
	}
	return rt
}
func TestAIConnectionRestartExpiryRotationAndRemoval(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	v := saveTestConnection(t, s)
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(s.AI.AiVaultPath())
		if info.Mode().Perm() != 0600 {
			t.Fatal("vault permissions")
		}
	}
	if _, e := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: v.Ref, Key: "sk-not-a-real-key", Passphrase: testVaultPassword}); e == nil {
		t.Fatal("nonfixture key admitted")
	}
	old := s.now
	s.now = func() time.Time { return old().Add(16 * time.Minute) }
	if s.AI.AiConnectionValid(v.Ref) {
		t.Fatal("unlock never expires")
	}
	s.now = old
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	n, e := OpenStore(s.dir)
	if e != nil {
		t.Fatal(e)
	}
	defer n.Close()
	got, e := n.AI.AIConnection()
	if e != nil || !got.Locked || got.Ref != v.Ref {
		t.Fatal("restart unlocked", e)
	}
	if _, e = n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: testVaultPassword}); e != nil {
		t.Fatal(e)
	}
	rotated, e := n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: v.Ref, Key: testAPIKey + "-replacement", Passphrase: testVaultPassword})
	if e != nil || rotated.Ref == v.Ref || n.AI.AiConnectionValid(v.Ref) {
		t.Fatal("rotation", e)
	}
	if _, e = n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "remove", Ref: rotated.Ref, Passphrase: "wrong-password"}); e == nil {
		t.Fatal("removed without unlock")
	}
	if _, e = n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "remove", Ref: rotated.Ref, Passphrase: testVaultPassword}); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(n.AI.AiVaultPath()); !os.IsNotExist(e) {
		t.Fatal("vault remains")
	}
}
func TestAIConnectionTamperInstanceAndPause(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	v := saveTestConnection(t, s)
	original, _ := os.ReadFile(s.AI.AiVaultPath())
	var env providers.AiVaultEnvelope
	_ = json.Unmarshal(original, &env)
	env.Ciphertext[0] ^= 1
	if e := WritePrivateJSON(s.AI.AiVaultPath(), env); e != nil {
		t.Fatal(e)
	}
	if s.AI.AiConnectionValid(v.Ref) {
		t.Fatal("changed ciphertext remains unlocked")
	}
	if _, e := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: testVaultPassword}); e == nil {
		t.Fatal("tamper decrypted")
	}
	if e := os.WriteFile(s.AI.AiVaultPath(), original, 0600); e != nil {
		t.Fatal(e)
	}
	other := fixtureStore(t)
	if e := os.WriteFile(other.AI.AiVaultPath(), original, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := other.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: testVaultPassword}); e == nil {
		t.Fatal("instance binding missing")
	}
	_, _ = s.db.Exec("UPDATE update_pause SET phase='paused'")
	if _, e := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: v.Ref, Key: testAPIKey, Passphrase: testVaultPassword}); e == nil {
		t.Fatal("vault changed during pause")
	}
	after, _ := os.ReadFile(s.AI.AiVaultPath())
	if string(after) != string(original) {
		t.Fatal("paused write touched vault")
	}
}
func TestAIConnectionHTTPSConsentAndNoReplay(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	connection := saveTestConnection(t, s)
	var calls atomic.Int32
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+testAPIKey || r.URL.Path != "/v1/responses" || r.Method != "POST" {
			t.Error("auth or origin")
		}
		canonical := r.Clone(r.Context())
		target := *r.URL
		target.Scheme, target.Host = "https", "api.openai.com"
		canonical.URL = &target
		res, e := (providers.FixtureAITransport{}).RoundTrip(canonical)
		if e != nil {
			t.Error(e)
			return
		}
		defer res.Body.Close()
		_, _ = io.Copy(w, res.Body)
	})
	res, err := runV2TestTurn(t, s, connection.Ref, providers.AdmittedOpenAIModel, "Connected paper analysis", rt)
	if err != nil || res.LastMessage == nil || calls.Load() != 1 {
		t.Fatal("HTTPS completion", err, calls.Load())
	}
	for _, f := range []string{"core.sqlite", "core.sqlite-wal", "agents.sqlite"} {
		b, _ := os.ReadFile(filepath.Join(s.dir, f))
		if strings.Contains(string(b), testAPIKey) || strings.Contains(string(b), testVaultPassword) {
			t.Fatal("secret persisted in metadata")
		}
	}
}
func TestAIConnectionStaleAndLockedConsent(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	connection := saveTestConnection(t, s)
	s.AI.LockAIConnection()
	if _, e := runV2TestTurn(t, s, connection.Ref, providers.AdmittedOpenAIModel, "Must fail while locked", nil); e == nil {
		t.Fatal("locked credential resolved")
	}
	if _, e := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: connection.Ref, Passphrase: testVaultPassword}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: connection.Ref, Key: testAPIKey + "-replacement", Passphrase: testVaultPassword}); e != nil {
		t.Fatal(e)
	}
	calls := 0
	if _, e := runV2TestTurn(t, s, connection.Ref, providers.AdmittedOpenAIModel, "Must not use rotated ref", aiTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return (providers.FixtureAITransport{}).RoundTrip(r)
	})); e == nil || calls != 0 {
		t.Fatal("rotated ref dispatched", calls, e)
	}
}
func TestAIConnectionHTTPSFailuresHoldAndDoNotLeak(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"401", "429", "redirect", "echo", "lock"} {
		t.Run(mode, func(t *testing.T) {
			s := fixtureStore(t)
			connection := saveTestConnection(t, s)
			var calls atomic.Int32
			rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch mode {
				case "401":
					w.WriteHeader(401)
					_, _ = io.WriteString(w, testAPIKey)
				case "429":
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(429)
				case "redirect":
					w.Header().Set("Location", "https://api.openai.com/v1/responses")
					w.WriteHeader(307)
				case "echo":
					_, _ = io.WriteString(w, testAPIKey)
				case "lock":
					s.AI.LockAIConnection()
					_, _ = io.WriteString(w, `{}`)
				}
			})
			_, err := runV2TestTurn(t, s, connection.Ref, providers.AdmittedOpenAIModel, "Failure handling check", rt)
			if mode == "lock" {
				// Active request already held valid credential before lock; verify subsequent call fails.
				if _, e2 := runV2TestTurn(t, s, connection.Ref, providers.AdmittedOpenAIModel, "After lock", rt); e2 == nil {
					t.Fatal("locked credential accepted after lock")
				}
			} else if err == nil {
				t.Fatal("expected provider failure for mode", mode)
			} else if strings.Contains(err.Error(), testAPIKey) {
				t.Fatal("secret leaked in error", mode)
			}
		})
	}
}
func TestAIConnectionTLSAdmissionAndOwnerAPI(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"http://127.0.0.1:1", "https://api.openai.com", "https://127.0.0.1:1/redirect", "https://user@127.0.0.1:1", "https://localhost:1"} {
		if _, e := newOpenAIHTTPSFixture(u, x509.NewCertPool()); e == nil {
			t.Fatal("unsafe fixture URL", u)
		}
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted TLS reached handler") }))
	defer server.Close()
	rt, _ := newOpenAIHTTPSFixture(server.URL, x509.NewCertPool())
	req, _ := http.NewRequestWithContext(t.Context(), "POST", "https://api.openai.com/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	if res, e := rt.RoundTrip(req); e == nil {
		res.Body.Close()
		t.Fatal("untrusted TLS accepted")
	}
	s := fixtureStore(t)
	token, e := s.NewSession(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		auth, csrf   bool
		origin, body string
		status       int
	}{
		{false, false, "http://127.0.0.1:7331", `{}`, 401},
		{true, false, "http://127.0.0.1:7331", `{}`, 403},
		{true, true, "https://foreign.invalid", `{}`, 403},
		{true, true, "http://127.0.0.1:7331", `{"action":"save","key":"fased-test-secret-never-echo","unknown":"private"}`, 400},
	} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:7331/api/v1/ai/connection", strings.NewReader(tc.body))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/json")
		if tc.auth {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if tc.csrf {
			r.Header.Set("X-CSRF-Token", csrfToken(token))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || strings.Contains(w.Body.String(), "fased-test-secret") {
			t.Fatal("owner boundary", w.Code, w.Body.String())
		}
	}
}
func TestAIConnectionActiveCancellation(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	connection := saveTestConnection(t, s)
	started := make(chan struct{})
	var cancelled atomic.Bool
	rt := httpsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			cancelled.Store(true)
		case <-time.After(2 * time.Second):
		}
	})
	th, err := s.History.CreateThread(t.Context(), "news-researcher", "Cancel test", connection.Ref, providers.AdmittedOpenAIModel)
	if err != nil {
		t.Fatal(err)
	}
	s.agentV2TransportOverride = rt
	defer func() { s.agentV2TransportOverride = nil }()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	toolsDisabled := false
	go func() {
		_, turnErr := s.Turns.Run(ctx, th.ID, AgentV2PromptInput{
			Content:       "Trigger slow HTTPS call",
			ConnectionRef: connection.Ref,
			Model:         providers.AdmittedOpenAIModel,
			ToolsEnabled:  &toolsDisabled,
		}, nil)
		done <- turnErr
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("no dispatch")
	}
	cancel()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("expected cancelled turn error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active call not cancelled")
	}
	for deadline := time.Now().Add(time.Second); !cancelled.Load() && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if !cancelled.Load() {
		t.Fatal("HTTPS request did not observe cancellation")
	}
}

func TestProviderAccessReview(t *testing.T) {
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	ctx := t.Context()
	if _, err := s.History.CreateThread(ctx, "wen-operator", "Bound conversation", a.Ref, a.Model); err != nil {
		t.Fatal(err)
	}
	if _, err := s.History.CreateThread(ctx, "wen-operator", "Unrelated conversation", "", ""); err != nil {
		t.Fatal(err)
	}
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().CreateTask(ctx, tasks.Task{Name: "Research plan", GoalDomain: tasks.GoalNews, Attachments: tasks.TaskAttachments{AIProvider: a.Ref, AIModel: a.Model}}); err != nil {
		t.Fatal(err)
	}
	srv, token, csrf := startV2HTTPTestServer(t, s)
	review := func(ref string) *httptest.ResponseRecorder {
		return stage4Req(srv.Config.Handler, "POST", srv.URL, "/api/v1/ai/connection", `{"action":"review-access","ref":"`+ref+`"}`, token, srv.URL, csrf)
	}
	if w := review(a.Ref); w.Code != 200 || !strings.Contains(w.Body.String(), "Bound conversation") || !strings.Contains(w.Body.String(), "Research plan") || strings.Contains(w.Body.String(), "Unrelated") || strings.Contains(w.Body.String(), testAPIKey) {
		t.Fatal("missing or unscoped dependency review", w.Code)
	}
	if _, err = e.Store().CreateTask(ctx, tasks.Task{Name: "Other model", GoalDomain: tasks.GoalNews, Attachments: tasks.TaskAttachments{AIProvider: a.Ref, AIModel: "another-model"}}); err != nil {
		t.Fatal(err)
	}
	mreview := func(model string) *httptest.ResponseRecorder {
		return stage4Req(srv.Config.Handler, "POST", srv.URL, "/api/v1/ai/connection", `{"action":"review-access","ref":"`+a.Ref+`","modelId":"`+model+`"}`, token, srv.URL, csrf)
	}
	if w := mreview("another-model"); w.Code != 200 || strings.Contains(w.Body.String(), "Bound conversation") || strings.Contains(w.Body.String(), "Research plan") || !strings.Contains(w.Body.String(), "Other model") || strings.Contains(w.Body.String(), testAPIKey) {
		t.Error("model impact should exclude other pins on the same account")
	}
	if w := mreview("invalid model"); w.Code == 200 {
		t.Error("invalid model widened review")
	}
	if w := review("unknown"); w.Code == 200 {
		t.Fatal("reviewed missing account")
	}
	if _, err := s.AI.ChangeAIConnection(ctx, AIConnectionCommand{Action: "remove", Ref: a.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	if review(a.Ref).Code == 200 {
		t.Fatal("removed connection still available")
	}
	threads, err := s.History.ListThreads(ctx, "", true)
	if err != nil || len(threads) < 2 {
		t.Fatal("lost chat history")
	}
}
