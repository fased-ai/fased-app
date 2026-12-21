package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
)

func googleStartCommand(t *testing.T, remote bool) AIConnectionCommand {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"action": "sign-in-start", "provider": "google", "name": "Google project", "googleProject": "fased-fixture-project", "remote": remote})
	var c AIConnectionCommand
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGoogleAPIOAuthUsesSharedAccountAndModels(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	old := addNativeAccount(t, s, "google", false)
	env, _ := s.AI.ReadAIVault(old.Ref)
	before, _ := json.Marshal(env)
	v, err := s.AI.ChangeAIConnection(t.Context(), googleStartCommand(t, false))
	if err != nil || v.SignIn == nil || v.SignIn.Provider != "google" {
		t.Fatal("Google API OAuth unavailable", err)
	}
	res, err := http.Get(v.SignIn.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal("callback", res.StatusCode)
	}
	a, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Passphrase: testVaultPassword})
	if err != nil || a.Provider != "google" || a.AuthMethod != "oauth" || a.PlanUse || a.Catalog.State != "ready" || a.LiveCallsEnabled {
		t.Fatal("Google API account incomplete", err, a.AuthMethod)
	}
	if !modelChoice(a, "gemini-3.8-flash").Selectable {
		t.Fatal("signed-in account model missing")
	}
	retained, _ := s.AI.ReadAIVault(old.Ref)
	after, _ := json.Marshal(retained)
	if !bytes.Equal(before, after) {
		t.Fatal("API key account changed")
	}
	threads, _ := s.History.ListThreads(t.Context(), "", false)
	if len(threads) != 0 {
		t.Fatal("sign-in generated a reply")
	}
}

func connectGoogleFixture(t *testing.T, s *Store, remote bool) AIConnectionView {
	t.Helper()
	v, err := s.AI.ChangeAIConnection(t.Context(), googleStartCommand(t, remote))
	if err != nil {
		t.Fatal(err)
	}
	command := AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Passphrase: testVaultPassword}
	if remote {
		if s.AI.State.SignIn == nil || s.AI.State.SignIn.Server != nil {
			t.Fatal("remote Google sign-in opened a VPS loopback listener")
		}
		command.Callback = v.SignIn.URL
	} else {
		response, err := http.Get(v.SignIn.URL)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatal("private loopback callback failed", response.StatusCode)
		}
	}
	a, err := s.AI.ChangeAIConnection(t.Context(), command)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func TestGoogleOAuthChatRefreshAndRestart(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	account := connectGoogleFixture(t, s, true)
	s.AI.State.ApiCredentials = true
	posts := 0
	transport := nativeHTTPSFixture(t, "google", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fased-fixture-google-access-token" || r.Header.Get("X-Goog-User-Project") != "fased-fixture-project" || r.Header.Get("X-Api-Key") != "" {
			t.Error("Google principal/quota project changed")
		}
		if r.Method == "POST" {
			posts++
		}
		response, err := providers.CompatibleFixtureResponse(r, "google")
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		io.Copy(w, response.Body)
	})
	res, err := runV2TestTurn(t, s, account.Ref, "gemini-3.8-flash", "Synthetic Google API OAuth note", transport)
	if err != nil || res.LastMessage == nil || posts != 1 {
		t.Fatal("OAuth not joined to V2 Chat", err, posts)
	}
	dir := s.dir
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	a, _ := reopened.AI.AIConnection(account.Ref)
	if !a.Locked || a.AuthMethod != "oauth" {
		t.Fatal("restart granted OAuth authority")
	}
}
func TestGoogleOAuthRefreshDisconnectAndEncryptedBinding(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := connectGoogleFixture(t, s, false)
	env, _ := s.AI.ReadAIVault(a.Ref)
	plain, err := s.AI.OpenAIVault(env, testVaultPassword)
	if err != nil {
		t.Fatal(err)
	}
	credential, ok := providers.ParseGoogleCredential(plain)
	clear(plain)
	if !ok {
		t.Fatal("invalid encrypted Google credential")
	}
	for _, mutate := range []func(*providers.AiVaultEnvelope){func(e *providers.AiVaultEnvelope) { e.Provider = "openai" }, func(e *providers.AiVaultEnvelope) { e.Mode = "openai-signin" }, func(e *providers.AiVaultEnvelope) { e.TestOnly = false }} {
		bad := env
		mutate(&bad)
		if _, err = s.AI.OpenAIVault(bad, testVaultPassword); err == nil {
			t.Fatal("OAuth AAD/credential class tamper accepted")
		}
	}
	refreshed, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-refresh", Ref: a.Ref, Passphrase: testVaultPassword})
	if err != nil || refreshed.Ref != a.Ref || refreshed.GoogleProject != credential.Project || refreshed.PlanUse {
		t.Fatal("protected Google refresh failed", err)
	}
	disconnected, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-disconnect", Ref: a.Ref, Passphrase: testVaultPassword})
	if err != nil || !disconnected.Locked {
		t.Fatal("Google revocation failed", err)
	}
	env, _ = s.AI.ReadAIVault(a.Ref)
	plain, err = s.AI.OpenAIVault(env, testVaultPassword)
	signedOut, ok := providers.ParseGoogleCredential(plain)
	clear(plain)
	if err != nil || !ok || !signedOut.SignedOut {
		t.Fatal("revocation not retained")
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: a.Ref, Provider: "google", Key: "fased-test-no-api-fallback", Passphrase: testVaultPassword}); err == nil {
		t.Fatal("OAuth silently replaced by API key")
	}
}
func TestGoogleOAuthReconnectAndExpiredAccessNeedsPermission(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := connectGoogleFixture(t, s, false)
	_, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-disconnect", Ref: a.Ref, Passphrase: testVaultPassword})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: a.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	c := googleStartCommand(t, false)
	c.Ref = a.Ref
	start, err := s.AI.ChangeAIConnection(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Get(start.SignIn.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	reconnected, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Passphrase: testVaultPassword})
	if err != nil || reconnected.Ref != a.Ref || reconnected.GoogleProject != "fased-fixture-project" {
		t.Fatal("protected reconnect lost account identity", err)
	}
	later := s.now().Add(61 * time.Minute)
	s.now = func() time.Time { return later }
	called := false
	s.AI.State.SignInTransport = aiTestTransport(func(*http.Request) (*http.Response, error) { called = true; return nil, nil })
	rt := providers.AuthenticatedAITransport{Store: s.AI, Ref: a.Ref, Next: providers.FixtureAITransport{}, ModelsOnly: true}
	request, _ := http.NewRequest("GET", providers.ProviderOrigin("google")+providers.ProviderModelsPath("google"), nil)
	if _, err = rt.RoundTrip(request); err == nil || called {
		t.Fatal("expired account refreshed without unlock or current grant")
	}
}

func TestGoogleOAuthCallbackOriginScopeAndCancellation(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"wrong-state", "foreign-origin", "raw-code", "cancel", "expired"} {
		t.Run(mode, func(t *testing.T) {
			s := fixtureStore(t)
			old := addNativeAccount(t, s, "google", false)
			before, _ := ReadPrivateFile(s.AI.AiVaultPath())
			v, err := s.AI.ChangeAIConnection(t.Context(), googleStartCommand(t, true))
			if err != nil {
				t.Fatal(err)
			}
			callback := v.SignIn.URL
			switch mode {
			case "wrong-state":
				callback = strings.Replace(callback, "state=", "state=wrong-", 1)
			case "foreign-origin":
				u, _ := url.Parse(callback)
				u.Host = "foreign.invalid"
				callback = u.String()
			case "raw-code":
				callback = "fixture-google-code"
			case "cancel":
				_, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-cancel", SignInID: v.SignIn.ID})
				if err != nil {
					t.Fatal(err)
				}
			case "expired":
				later := s.now().Add(6 * time.Minute)
				s.now = func() time.Time { return later }
			}
			_, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Callback: callback, Passphrase: testVaultPassword})
			if err == nil {
				t.Fatal("invalid OAuth completion accepted")
			}
			after, _ := ReadPrivateFile(s.AI.AiVaultPath())
			if !bytes.Equal(before, after) {
				t.Fatal("refused callback changed prior account", old.Ref)
			}
		})
	}
	s := fixtureStore(t)
	pending, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openrouter"})
	if err != nil {
		t.Fatal(err)
	}
	bad := googleStartCommand(t, false)
	bad.GoogleProject = "invalid/project"
	if _, err = s.AI.ChangeAIConnection(t.Context(), bad); err == nil {
		t.Fatal("invalid project accepted")
	}
	if s.AI.State.SignIn == nil || s.AI.State.SignIn.View.ID != pending.SignIn.ID {
		t.Fatal("Google altered unrelated login")
	}
}

func TestGoogleOAuthCallbackAcceptsIssAndWorkspaceHdAndRejectsWrongIssuer(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	start, err := s.AI.ChangeAIConnection(t.Context(), googleStartCommand(t, true))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(start.SignIn.URL)
	q := u.Query()
	q.Set("iss", providers.GoogleIssuer)
	q.Set("hd", "example.com")
	u.RawQuery = q.Encode()
	a, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "sign-in-complete",
		SignInID:   start.SignIn.ID,
		Callback:   " " + u.String() + "\n",
		Passphrase: testVaultPassword,
	})
	if err != nil || a.Ref == "" || a.AuthMethod != "oauth" {
		t.Fatal("Google callback with iss and hd refused", err)
	}

	start2, err := s.AI.ChangeAIConnection(t.Context(), googleStartCommand(t, true))
	if err != nil {
		t.Fatal(err)
	}
	u2, _ := url.Parse(start2.SignIn.URL)
	q2 := u2.Query()
	q2.Set("iss", "https://evil.invalid")
	u2.RawQuery = q2.Encode()
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "sign-in-complete",
		SignInID:   start2.SignIn.ID,
		Callback:   u2.String(),
		Passphrase: testVaultPassword,
	}); err == nil {
		t.Fatal("Google callback with mismatched iss accepted")
	}
}

func TestGoogleOAuthHardeningFragmentNoCancelOnTypoAndOSVaultRotation(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	start, err := s.AI.ChangeAIConnection(t.Context(), googleStartCommand(t, true))
	if err != nil {
		t.Fatal(err)
	}

	// Paste typo must fail without cancelling pending attempt, allowing immediate retry.
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "sign-in-complete",
		SignInID:   start.SignIn.ID,
		Callback:   "not-a-valid-callback",
		Passphrase: testVaultPassword,
	}); err == nil {
		t.Fatal("invalid callback accepted")
	}
	if s.AI.State.SignIn == nil || s.AI.State.SignIn.View.ID != start.SignIn.ID {
		t.Fatal("callback typo destroyed pending Google sign-in attempt")
	}

	// Valid callback with trailing slash on iss and hash fragment completes cleanly.
	u, _ := url.Parse(start.SignIn.URL)
	q := u.Query()
	q.Set("iss", providers.GoogleIssuer+"/")
	q.Set("g_csrf_token", "harmless-extra")
	u.RawQuery = q.Encode()
	u.Fragment = "section=done"
	completed, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:     "sign-in-complete",
		SignInID:   start.SignIn.ID,
		Callback:   u.String(),
		Passphrase: testVaultPassword,
	})
	if err != nil || completed.AuthMethod != "oauth" || completed.Locked {
		t.Fatalf("retry with cleaned callback + fragment failed: err=%v view=%+v", err, completed)
	}

	if runtime.GOOS != "linux" {
		return
	}
	dir := fixtureDir(t)
	osStore, err := openStoreWithTaskSecrets(dir, &testTaskSecrets{key: bytes.Repeat([]byte{93}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	defer osStore.Close()
	osStore.providerFixture = true

	osStart, err := osStore.AI.ChangeAIConnection(t.Context(), googleStartCommand(t, true))
	if err != nil {
		t.Fatal(err)
	}
	osAcc, err := osStore.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
		Action:   "sign-in-complete",
		SignInID: osStart.SignIn.ID,
		Callback: osStart.SignIn.URL,
	})
	if err != nil || !osAcc.OSProtected || osAcc.Locked {
		t.Fatalf("OS-protected Google sign-in failed: err=%v acc=%+v", err, osAcc)
	}

	// Expire access token and inject rotated refresh token response.
	osStore.AI.State.Mu.Lock()
	cred, ok := providers.ParseGoogleCredential(osStore.AI.State.Accounts[osAcc.Ref].Key)
	if !ok {
		osStore.AI.State.Mu.Unlock()
		t.Fatal("missing stored Google OS credential")
	}
	baseFix := providers.StartGoogleSignInFixture(cred, "", "", osStore.now)
	if baseFix == nil {
		osStore.AI.State.Mu.Unlock()
		t.Fatal("Google sign-in fixture unavailable")
	}
	cred.ExpiresAt = osStore.now().Add(-5 * time.Minute).Unix()
	osStore.AI.State.Accounts[osAcc.Ref].Key, _ = json.Marshal(cred)
	osStore.AI.State.SignInTransport = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == providers.GoogleTokenURL {
			return providers.FixtureAdmissionResponse(r, map[string]any{
				"access_token":  "fased-rotated-google-access",
				"refresh_token": "fased-rotated-google-refresh",
				"token_type":    "Bearer",
				"expires_in":    3600,
				"scope":         providers.GoogleScope,
			}), nil
		}
		return baseFix.RoundTrip(r)
	})
	osStore.AI.State.Mu.Unlock()

	rt := providers.AuthenticatedAITransport{
		Store:      osStore.AI,
		Ref:        osAcc.Ref,
		ModelsOnly: true,
		Next: aiTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "Bearer fased-rotated-google-access" {
				return nil, http.ErrNotSupported
			}
			return providers.CompatibleFixtureResponse(r, "google")
		}),
	}
	req, _ := http.NewRequest("GET", providers.ProviderOrigin("google")+providers.ProviderModelsPath("google"), nil)
	res, err := rt.RoundTrip(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("OS-protected Google refresh rotation failed: err=%v", err)
	}
	res.Body.Close()

	// Verify rotated refresh token persisted to the OS-protected vault across lock+restore.
	osStore.AI.LockAIConnection()
	osStore.AI.RestoreOSProtectedConnections(t.Context())
	restored, _ := osStore.AI.AIConnection(osAcc.Ref)
	if restored.Locked {
		t.Fatal("OS-protected Google connection failed to restore after rotation")
	}
	osStore.AI.State.Mu.Lock()
	afterCred, ok := providers.ParseGoogleCredential(osStore.AI.State.Accounts[osAcc.Ref].Key)
	osStore.AI.State.Mu.Unlock()
	if !ok || afterCred.RefreshToken != "fased-rotated-google-refresh" {
		t.Fatalf("rotated Google refresh token not persisted: %+v", afterCred)
	}
}
