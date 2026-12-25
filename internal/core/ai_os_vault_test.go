package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tailnet"
)

func TestOSProtectedVaultLifecycleAndRestartUnseal(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("OS-protected provider vault targets Linux")
	}
	dir := fixtureDir(t)
	osKey := &testTaskSecrets{key: bytes.Repeat([]byte{91}, 32)}
	localModels := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data":   []map[string]any{{"id": "gemma4:e2b", "object": "model", "owned_by": "local"}},
		})
	}))
	t.Cleanup(localModels.Close)

	s, err := openStoreWithTaskSecrets(dir, osKey)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.AI.AIConnection()
	if err != nil || !v.OSVaultAvailable || !v.PersistentTaskAccessAvailable || !v.LiveCallsEnabled {
		_ = s.Close()
		t.Fatalf("unexpected OS vault view: %+v err=%v", v, err)
	}
	// Passwordless save when OS protection is available.
	added, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:         "add",
		Provider:       "local",
		Name:           "Passwordless Local",
		Endpoint:       localModels.URL + "/v1",
		CredentialMode: "local",
	})
	if err != nil || added.Locked || !added.OSProtected || added.Ref == "" {
		_ = s.Close()
		t.Fatalf("passwordless save failed: %+v err=%v", added, err)
	}
	raw, err := ReadPrivateFile(s.AI.AiVaultPath())
	if err != nil || bytes.Contains(raw, []byte(localModels.URL)) {
		_ = s.Close()
		t.Fatal("plaintext leaked in vault", err)
	}
	env, err := s.AI.ReadAIVault(added.Ref)
	if err != nil || !env.OSProtected {
		_ = s.Close()
		t.Fatal("envelope missing osProtected", err)
	}
	if _, err = s.AI.OpenAIVault(env, testVaultPassword); err == nil {
		_ = s.Close()
		t.Fatal("OS-protected envelope accepted explicit passphrase")
	}
	// Verify tampering with AAD fields fails closed.
	for _, mutate := range []func(*providers.AiVaultEnvelope){
		func(e *providers.AiVaultEnvelope) { e.OSProtected = false },
		func(e *providers.AiVaultEnvelope) { e.Provider = "openai" },
		func(e *providers.AiVaultEnvelope) {
			e.Ciphertext = append([]byte(nil), e.Ciphertext...)
			e.Ciphertext[0] ^= 1
		},
	} {
		bad := env
		mutate(&bad)
		if plain, err := s.AI.OpenAIVault(bad, ""); err == nil {
			clear(plain)
			_ = s.Close()
			t.Fatal("tampered OS-protected envelope decrypted")
		}
	}
	wrongKeyStore, err := openStoreWithTaskSecrets(dir, &testTaskSecrets{key: bytes.Repeat([]byte{92}, 32)})
	if err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	if locked, err := wrongKeyStore.AI.AIConnection(added.Ref); err != nil || !locked.Locked {
		_ = wrongKeyStore.Close()
		_ = s.Close()
		t.Fatal("wrong OS key unlocked account", locked, err)
	}
	_ = wrongKeyStore.Close()

	// Time past 15m does NOT re-lock OS-protected interactive access.
	origNow := s.now
	s.now = func() time.Time { return origNow().Add(2 * time.Hour) }
	if !s.AI.AiConnectionValid(added.Ref) {
		_ = s.Close()
		t.Fatal("OS-protected account expired after 15m")
	}
	s.now = origNow
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen: OS-protected account auto-unseals cleanly without passphrase.
	n, err := openStoreWithTaskSecrets(dir, osKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	restored, err := n.AI.AIConnection(added.Ref)
	if err != nil || restored.Locked || !restored.OSProtected || !n.AI.AiConnectionValid(added.Ref) {
		t.Fatalf("restart did not auto-unseal OS-protected account: %+v err=%v", restored, err)
	}

	// Explicit lock holds across NewSession; 1-click passwordless unlock restores.
	if locked, err := n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "lock", Ref: added.Ref}); err != nil || !locked.Locked {
		t.Fatal("explicit lock failed", err)
	}
	token, err := n.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if locked, err := n.AI.AIConnection(added.Ref); err != nil || !locked.Locked {
		t.Fatal("NewSession bypassed explicit manual lock", err)
	}
	if unlocked, err := n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: added.Ref}); err != nil || unlocked.Locked {
		t.Fatal("passwordless unlock failed", err)
	}
	// Logout revokes interactive access while signed out; NewSession auto-restores.
	if err = n.endSession(t.Context(), token, signOut); err != nil {
		t.Fatal(err)
	}
	if afterLogout, err := n.AI.AIConnection(added.Ref); err != nil || !afterLogout.Locked {
		t.Fatal("logout failed to lock OS-protected account", err)
	}
	if _, err = n.NewSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	if afterLogin, err := n.AI.AIConnection(added.Ref); err != nil || afterLogin.Locked {
		t.Fatal("NewSession failed to restore OS-protected account after logout", afterLogin, err)
	}
	// Passwordless remove clears the account completely.
	if _, err = n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "remove", Ref: added.Ref}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(n.AI.AiVaultPath()); !os.IsNotExist(err) {
		t.Fatal("remove left credential vault")
	}
}

func TestOSProtectedVaultSignInOAuthAndTaskAccessWithoutPassphrase(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("OS-protected provider vault targets Linux")
	}
	osKey := &testTaskSecrets{key: bytes.Repeat([]byte{93}, 32)}
	for _, provider := range []string{"openai", "openrouter", "google"} {
		t.Run(provider, func(t *testing.T) {
			s := fixtureStore(t)
			s.taskSecrets = osKey // Non-fixture taskSecrets unlocks OSVaultAvailable.
			startCmd := AIConnectionCommand{Action: "sign-in-start", Provider: provider, Name: provider + " OS"}
			if provider == "google" {
				startCmd = googleStartCommand(t, false)
			}
			v, err := s.AI.ChangeAIConnection(t.Context(), startCmd)
			if err != nil || v.SignIn == nil || !v.OSVaultAvailable {
				t.Fatalf("sign-in start failed: %+v err=%v", v, err)
			}
			resp, err := http.Get(v.SignIn.URL)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatal("callback status", resp.StatusCode)
			}
			account, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
				Action:   "sign-in-complete",
				SignInID: v.SignIn.ID,
			})
			if err != nil || account.Locked || !account.OSProtected {
				t.Fatalf("passwordless sign-in-complete failed: %+v err=%v", account, err)
			}
			if provider == "openai" || provider == "google" {
				refreshed, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-refresh", Ref: account.Ref})
				if err != nil || refreshed.Locked || !refreshed.OSProtected {
					t.Fatalf("passwordless sign-in-refresh failed: %+v err=%v", refreshed, err)
				}
				disconnected, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-disconnect", Ref: account.Ref})
				if err != nil || !disconnected.Locked {
					t.Fatalf("passwordless sign-in-disconnect failed: %+v err=%v", disconnected, err)
				}
				// Reopening must keep signed-out OAuth accounts locked.
				s.AI.State.Mu.Lock()
				s.AI.State.Accounts = map[string]*providers.ProviderCredential{}
				s.AI.State.Mu.Unlock()
				s.AI.RestoreOSProtectedConnections(t.Context())
				stillLocked, err := s.AI.AIConnection(account.Ref)
				if err != nil || !stillLocked.Locked {
					t.Fatalf("signed-out OS account auto-unlocked: %+v err=%v", stillLocked, err)
				}
				return
			}
			// OpenRouter issues an API key: verify OS-protected unlock & lock without passphrase.
			if account.AuthMethod != "api_key" && account.CredentialMode == "" {
				t.Fatalf("unexpected openrouter account metadata: %+v", account)
			}
			if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "lock", Ref: account.Ref}); err != nil {
				t.Fatal(err)
			}
			if restored, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: account.Ref}); err != nil || restored.Locked || !restored.OSProtected {
				t.Fatalf("passwordless openrouter unlock failed: %+v err=%v", restored, err)
			}
		})
	}
}

func TestOSProtectedVaultRefusesWithoutOSSecretsAndPreventsLegacyDowngrade(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("OS-protected provider vault targets Linux")
	}
	dir := fixtureDir(t)
	s, err := openStoreWithTaskSecrets(dir, &testTaskSecrets{unavailable: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	v, err := s.AI.AIConnection()
	if err != nil || v.OSVaultAvailable {
		t.Fatalf("expected unavailable OS vault, got %+v err=%v", v, err)
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:         "add",
		Provider:       "openai",
		Name:           "Should refuse",
		CredentialMode: "openai",
		Key:            disposableAPIInput,
	}); err == nil {
		t.Fatal("empty passphrase accepted when OS secrets unavailable")
	}

	// Now inject OS secrets, save a legacy passphrase account explicitly, and confirm empty passphrase is refused on unlock/remove.
	s.taskSecrets = &testTaskSecrets{key: bytes.Repeat([]byte{94}, 32)}
	legacy, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:         "add",
		Provider:       "local",
		Name:           "Legacy passphrase",
		Endpoint:       "http://127.0.0.1:11434/v1",
		CredentialMode: "local",
		Passphrase:     testVaultPassword,
	})
	if err != nil || legacy.OSProtected {
		t.Fatalf("explicit passphrase unexpectedly marked osProtected: %+v err=%v", legacy, err)
	}
	s.AI.LockAIConnection()
	for _, action := range []string{"unlock", "remove"} {
		if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: action, Ref: legacy.Ref}); err == nil {
			t.Fatalf("legacy passphrase account accepted empty passphrase for %s", action)
		}
	}
}

func TestNativeProviderRouterAndLongDeadline(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.AI.State.ApiCredentials = true
	// OpenAI transport must respect caller deadline > 5s instead of killing streams at 5s.
	tr := providers.NewOpenAITransport()
	var seenHeader string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(server.Close)
	router := s.AI.ProviderRuntimeTransport()
	if _, ok := router.(providers.NativeProviderRouter); !ok {
		t.Fatalf("expected nativeProviderRouter, got %T", router)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, providers.ProviderNameContextKey{}, "openai")
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://api.openai.com/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+disposableAPIInput)
	var (
		seenDeadline    time.Time
		seenHasDeadline bool
	)
	tr.Wire.TLSClientConfig.RootCAs = server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	tr.Wire.TLSClientConfig.InsecureSkipVerify = true
	tr.Wire.Proxy = func(pr *http.Request) (*url.URL, error) {
		seenDeadline, seenHasDeadline = pr.Context().Deadline()
		return nil, nil
	}
	tr.Wire.DialContext = func(c context.Context, netw, addr string) (net.Conn, error) {
		if addr != "api.openai.com:443" {
			return nil, errors.New("unexpected origin: " + addr)
		}
		return (&net.Dialer{}).DialContext(c, netw, server.Listener.Addr().String())
	}
	res, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("long-deadline RoundTrip failed: %v", err)
	}
	res.Body.Close()
	if !seenHasDeadline || time.Until(seenDeadline) < 40*time.Second || tr.Wire.ResponseHeaderTimeout < 60*time.Second {
		t.Fatalf("request deadline truncated or timeout unsafe: has=%v until=%v headerTimeout=%v", seenHasDeadline, time.Until(seenDeadline), tr.Wire.ResponseHeaderTimeout)
	}
	if res.StatusCode != http.StatusOK || seenHeader != "Bearer "+disposableAPIInput {
		t.Fatalf("unexpected response/header: status=%d auth=%q", res.StatusCode, seenHeader)
	}
	// Verify nativeProviderRouter rejects mismatched provider/origin before any network dial.
	badReq, _ := http.NewRequestWithContext(context.WithValue(t.Context(), providers.ProviderNameContextKey{}, "anthropic"), "POST", "https://api.openai.com/v1/responses", strings.NewReader(`{}`))
	badReq.Header.Set("x-api-key", disposableAPIInput)
	badReq.Header.Set("anthropic-version", "2026-10-21")
	if _, err = router.RoundTrip(badReq); err == nil {
		t.Fatal("nativeProviderRouter routed anthropic request to openai origin")
	}
	// A testOnly credential must never acquire a live provider transport even on an enabled store.
	s.providerFixture = false
	testConn, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:         "add",
		Provider:       "openai",
		Name:           "Test-only guard",
		CredentialMode: "test",
		Key:            testAPIKey,
		Passphrase:     testVaultPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rt := s.AI.ProviderModelTransport(testConn.Ref); rt != nil {
		t.Fatalf("expected nil providerModelTransport for TestOnly account, got %T", rt)
	}
}

func TestOSProtectedConnectionsRestoreOnLocalAndRemoteRelogin(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("OS-protected provider vault targets Linux")
	}
	dir := fixtureDir(t)
	s, err := openStoreWithTaskSecrets(dir, &testTaskSecrets{key: bytes.Repeat([]byte{92}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.providerFixture = true
	added, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:         "add",
		Provider:       "openai",
		Name:           "OS Relogin Fixture",
		CredentialMode: "test",
		Key:            testAPIKey,
	})
	if err != nil || added.Locked || !added.OSProtected {
		t.Fatalf("setup OS-protected account failed: %+v err=%v", added, err)
	}
	// Locking clears in-memory decrypted secrets; passwordless Local & Remote
	// session issuance must restore them identically to password login.
	s.AI.LockAIConnection()
	locked, _ := s.AI.AIConnection(added.Ref)
	if !locked.Locked {
		t.Fatal("lock did not lock OS-protected account")
	}
	wake := s.AI.ModelRestores()
	localToken, err := s.localOwnerSession(t.Context())
	if err != nil {
		t.Fatalf("localOwnerSession failed: %v", err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("restoring a non-CLI account missed discovery")
	}
	restoredLocal, _ := s.AI.AIConnection(added.Ref)
	if restoredLocal.Locked {
		t.Fatal("localOwnerSession did not restore OS-protected AI connection")
	}
	// Enroll a Remote Tailscale identity using existing authenticated session,
	// lock credentials again, and verify passwordless Remote device re-login restores them.
	device := tailnet.Identity{UserID: 42, NodeID: "node-relogin-1", Login: "owner@example.test"}
	if _, err = s.remoteSession(t.Context(), device, "", localToken); err != nil {
		t.Fatalf("remoteSession initial enrollment failed: %v", err)
	}
	s.AI.LockAIConnection()
	if _, err = s.remoteSession(t.Context(), device, "", ""); err != nil {
		t.Fatalf("remoteSession re-login failed: %v", err)
	}
	restoredRemote, _ := s.AI.AIConnection(added.Ref)
	if restoredRemote.Locked {
		t.Fatal("remoteSession did not restore OS-protected AI connection")
	}
}

func TestCodexReloginWakesDiscovery(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux OS vault")
	}
	s, err := openStoreWithTaskSecrets(fixtureDir(t), &testTaskSecrets{key: bytes.Repeat([]byte{92}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.AI.State.ApiCredentials = true
	s.AI.State.CliRunner = &fakeCLIRunner{paths: map[string]string{"codex": "/usr/bin/codex"}, runHandler: func(string, []string, string) ([]byte, []byte, int, error) {
		return []byte("Logged in using ChatGPT"), nil, 0, nil
	}}
	v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "cli-connect", Provider: "openai", Binary: "codex"})
	if err != nil || !v.OSProtected {
		t.Fatalf("setup: %v", err)
	}
	restored := s.AI.ModelRestores()
	s.AI.LockAIConnection()
	if _, err = s.localOwnerSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-restored:
	default:
		t.Fatal("login missed discovery")
	}
	s.AI.RestoreOSProtectedConnections(t.Context())
	select {
	case <-restored:
		t.Fatal("duplicate refresh on active account")
	default:
	}
	discoverCodexFixture(t, s, v.Ref, true)
}
