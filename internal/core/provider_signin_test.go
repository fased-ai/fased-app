package core

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/providers"
)

func completeSignInFixture(t *testing.T, s *Store, remote bool) AIConnectionView {
	t.Helper()
	v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: remote, Name: "ChatGPT"})
	if err != nil || v.SignIn == nil || !v.SignInAvailable {
		t.Fatal("start sign-in", err)
	}
	command := AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Passphrase: testVaultPassword}
	if remote {
		command.Callback = v.SignIn.URL
	} else {
		response, err := http.Get(v.SignIn.URL)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatal("callback", response.StatusCode)
		}
		state, err := s.AI.AIConnection()
		if err != nil || state.SignIn == nil || state.SignIn.State != "callback-ready" {
			t.Fatal("callback not captured", err)
		}
	}
	v, err = s.AI.ChangeAIConnection(t.Context(), command)
	if err != nil || v.Ref == "" || v.Locked || v.AuthMethod != "sign-in" || v.CredentialMode != "openai-signin" || !v.TestOnly || v.LiveCallsEnabled || !v.PlanUse {
		t.Fatal("complete sign-in", err, v.AuthMethod, v.Catalog.State)
	}
	return v
}

func TestProviderSignInLocalRemoteStorageAndNoGeneration(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		t.Run(map[bool]string{false: "Local", true: "Remote"}[remote], func(t *testing.T) {
			s := fixtureStore(t)
			old := saveTestConnection(t, s)
			oldEnvelope, _ := s.AI.ReadAIVault(old.Ref)
			oldBytes, _ := json.Marshal(oldEnvelope)
			v := completeSignInFixture(t, s, remote)
			if v.Ref == old.Ref {
				t.Fatal("account reference reused")
			}
			current, _ := s.AI.ReadAIVault(old.Ref)
			currentBytes, _ := json.Marshal(current)
			if !bytes.Equal(oldBytes, currentBytes) {
				t.Fatal("existing API account changed")
			}
			env, err := s.AI.ReadAIVault(v.Ref)
			if err != nil || env.Version != 5 || !env.TestOnly || env.Mode != "openai-signin" {
				t.Fatal("distinct vault format missing")
			}
			plain, err := s.AI.OpenAIVault(env, testVaultPassword)
			if err != nil {
				t.Fatal(err)
			}
			defer clear(plain)
			credential, ok := providers.ParseProviderSignInCredential(plain)
			if !ok {
				t.Fatal("credential invalid")
			}
			stored, _ := os.ReadFile(s.AI.AiVaultPath())
			viewBytes, _ := json.Marshal(v)
			for _, secret := range []string{credential.AccessToken, credential.RefreshToken, credential.IDToken, credential.ClientID, testVaultPassword} {
				if bytes.Contains(stored, []byte(secret)) || bytes.Contains(viewBytes, []byte(secret)) {
					t.Fatal("credential disclosed")
				}
			}
			selected := false
			for _, model := range v.Catalog.Models {
				if model.ID == providers.AdmittedOpenAIModel && model.Selectable && model.Method == "sign-in" {
					selected = true
				}
			}
			if !selected {
				t.Fatal("account-specific current sign-in model unavailable", v.Catalog.State)
			}
			if threads, err := s.History.ListThreads(t.Context(), "", false); err != nil || len(threads) != 0 {
				t.Fatal("authentication created unexpected threads", len(threads), err)
			}
			if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "save", Ref: v.Ref, Provider: "openai", Key: testAPIKey, Passphrase: testVaultPassword}); err == nil {
				t.Fatal("sign-in silently became API billing")
			}
		})
	}
}

func TestProviderSignInRefreshRestartAndDisconnect(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	v := completeSignInFixture(t, s, true)
	readCredential := func() providers.ProviderSignInCredential {
		t.Helper()
		env, err := s.AI.ReadAIVault(v.Ref)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := s.AI.OpenAIVault(env, testVaultPassword)
		if err != nil {
			t.Fatal(err)
		}
		defer clear(raw)
		c, ok := providers.ParseProviderSignInCredential(raw)
		if !ok {
			t.Fatal("invalid saved credential")
		}
		return c
	}
	before := readCredential()
	s.AI.State.Mu.Lock()
	epoch := s.AI.CredentialLocked(v.Ref).Epoch
	s.AI.State.Mu.Unlock()
	refreshed, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-refresh", Ref: v.Ref, Passphrase: testVaultPassword})
	if err != nil || refreshed.Ref != v.Ref || refreshed.Locked {
		t.Fatal("refresh", err)
	}
	after := readCredential()
	if before.ClientID != after.ClientID || before.Subject != after.Subject || before.RefreshToken == after.RefreshToken {
		t.Fatal("refresh failed identity/rotation")
	}
	s.AI.State.Mu.Lock()
	if s.AI.CredentialLocked(v.Ref).Epoch <= epoch {
		t.Fatal("refresh did not advance credential epoch")
	}
	s.AI.State.Mu.Unlock()
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	n, err := OpenStore(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	n.providerFixture = true
	locked, err := n.AI.AIConnection(v.Ref)
	if err != nil || !locked.Locked || locked.SignIn != nil || locked.AuthMethod != "sign-in" {
		t.Fatal("restart retained auth session", err)
	}
	if _, err = n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: "incorrect-long-password"}); err == nil {
		t.Fatal("wrong password unlocked sign-in")
	}
	if _, err = n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	disconnected, err := n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-disconnect", Ref: v.Ref, Passphrase: testVaultPassword})
	if err != nil || !disconnected.Locked || disconnected.PlanUse || disconnected.Ref != v.Ref {
		t.Fatal("disconnect", err)
	}
	env, _ := n.AI.ReadAIVault(v.Ref)
	raw, _ := n.AI.OpenAIVault(env, testVaultPassword)
	retained, ok := providers.ParseProviderSignInCredential(raw)
	clear(raw)
	if !ok || !retained.SignedOut || retained.ClientID != before.ClientID || retained.Subject != before.Subject || retained.AccessToken != "" || retained.RefreshToken != "" {
		t.Fatal("disconnect lost registration or retained tokens")
	}
	if _, err = n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: v.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	start, err := n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Ref: v.Ref, Remote: true})
	if err != nil {
		t.Fatal(err)
	}
	finished, err := n.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Callback: start.SignIn.URL, Passphrase: testVaultPassword})
	if err != nil || finished.Ref != v.Ref || !finished.PlanUse {
		t.Fatal("registration reauthorization", err)
	}
}

func TestProviderSignInRefusesCallbackReplayExpiryAndDowngrade(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"state", "host", "duplicate", "missing-client", "expiry", "cancel", "logout"} {
		t.Run(kind, func(t *testing.T) {
			s := fixtureStore(t)
			v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true})
			if err != nil {
				t.Fatal(err)
			}
			callback, _ := url.Parse(v.SignIn.URL)
			q := callback.Query()
			switch kind {
			case "state":
				q.Set("state", "wrong")
			case "host":
				callback.Host = "attacker.invalid"
			case "duplicate":
				q.Add("code", "second")
			case "missing-client":
				q.Del("client_id")
			case "expiry":
				now := s.now()
				s.now = func() time.Time { return now.Add(11 * time.Minute) }
			case "cancel":
				_, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-cancel", SignInID: v.SignIn.ID})
				if err != nil {
					t.Fatal(err)
				}
			case "logout":
				s.AI.LockAIConnection()
			}
			callback.RawQuery = q.Encode()
			_, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Callback: callback.String(), Passphrase: testVaultPassword})
			if err == nil {
				t.Fatal("invalid callback/session accepted")
			}
			if _, err = os.Stat(s.AI.AiVaultPath()); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("refused sign-in created credential")
			}
		})
	}
	s := fixtureStore(t)
	v := completeSignInFixture(t, s, true)
	env, _ := s.AI.ReadAIVault(v.Ref)
	env.Mode = "openai"
	if providers.ValidAIVaultMode(env) {
		t.Fatal("v5 downgraded to API mode")
	}
	env.Mode = "openai-signin"
	env.TestOnly = false
	if _, err := s.AI.OpenAIVault(env, testVaultPassword); err == nil {
		t.Fatal("fixture/live marker not authenticated")
	}
	s.providerFixture = false
	status, err := s.AI.AIConnection(v.Ref)
	if err != nil || !status.Locked || status.SignInAvailable {
		t.Fatal("ordinary runtime admitted fixture sign-in", err)
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai"}); err == nil {
		t.Fatal("ordinary live auth enabled")
	}
}

// The official origin is retained at the interface; this test-only transport
// rewrites the physical destination to a trusted HTTPS fixture, never runtime.
func TestProviderSignInControlledHTTPSAndTokenScope(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true})
	if err != nil {
		t.Fatal(err)
	}
	a := s.AI.State.SignIn
	inert := a.Wire
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "auth.openai.com" {
			t.Error("official auth origin lost")
		}
		copy := r.Clone(r.Context())
		target := *r.URL
		target.Scheme, target.Host = "https", "auth.openai.com"
		copy.URL = &target
		response, err := inert.RoundTrip(copy)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		w.WriteHeader(response.StatusCode)
		io.Copy(w, response.Body)
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	a.Wire = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		if !providers.SignInEndpoint(r.URL.String()) {
			return nil, errors.New("untrusted endpoint")
		}
		copy := r.Clone(r.Context())
		u := *r.URL
		u.Scheme, u.Host = target.Scheme, target.Host
		copy.URL = &u
		copy.Host = "auth.openai.com"
		return server.Client().Transport.RoundTrip(copy)
	})
	v, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID, Callback: v.SignIn.URL, Passphrase: testVaultPassword})
	if err != nil {
		t.Fatal("HTTPS auth", err)
	}
	request, _ := http.NewRequestWithContext(context.Background(), "GET", "https://api.openai.com/v1/models", nil)
	calls := 0
	rt := providers.AuthenticatedAITransport{Store: s.AI, Ref: v.Ref, ModelsOnly: true, Next: aiTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer fased-test-signin-access-") {
			t.Error("wrong sign-in bearer")
		}
		return (providers.FixtureAITransport{}).RoundTrip(r)
	})}
	response, err := rt.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if calls != 1 {
		t.Fatal("missing discovery")
	}
	s.AI.State.Mu.Lock()
	state := s.AI.CredentialLocked(v.Ref)
	credential, _ := providers.ParseProviderSignInCredential(state.Key)
	credential.ExpiresAt = s.now().Unix()
	state.Key, _ = json.Marshal(credential)
	s.AI.State.Mu.Unlock()
	if _, err = rt.RoundTrip(request); err == nil || calls != 1 {
		t.Fatal("expired access token used")
	}
}

func TestProviderSignInVaultMaximumAccountsAndOversizePreservation(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	credential := providers.ProviderSignInCredential{Version: 1, Issuer: providers.SignInIssuer, Subject: "disposable-max-user", ClientID: "oaiapp_disposable_max", AccessToken: strings.Repeat("a", 8192), RefreshToken: strings.Repeat("r", 8192), IDToken: "i", Scope: providers.SignInScope, ExpiresAt: s.now().Add(time.Hour).Unix()}
	raw, _ := json.Marshal(credential)
	credential.IDToken = strings.Repeat("i", 1+providers.ProviderSignInMaxPlaintext-len(raw))
	raw, _ = json.Marshal(credential)
	defer clear(raw)
	if len(raw) != providers.ProviderSignInMaxPlaintext {
		t.Fatal("not testing plaintext bound", len(raw))
	}
	if _, ok := providers.ParseProviderSignInCredential(raw); !ok {
		t.Fatal("maximum credential refused")
	}
	salt := bytes.Repeat([]byte{0x42}, 16)
	key := passwordHash(testVaultPassword, salt)
	block, _ := aes.NewCipher(key)
	clear(key)
	gcm, _ := cipher.NewGCM(block)
	col := providers.AiVaultCollection{Version: 3}
	for i := 0; i < 16; i++ {
		ref, err := auth.RandomToken()
		if err != nil {
			t.Fatal(err)
		}
		env := providers.AiVaultEnvelope{Version: 5, Provider: "openai", Mode: "openai-signin", TestOnly: true, Ref: ref, Name: "Disposable maximum account", Salt: append([]byte(nil), salt...), Nonce: make([]byte, 12)}
		if _, err = rand.Read(env.Nonce); err != nil {
			t.Fatal(err)
		}
		env.Ciphertext = gcm.Seal(nil, env.Nonce, raw, s.AI.AiVaultAAD(env))
		col.Accounts = append(col.Accounts, env)
	}
	col.Default = col.Accounts[0].Ref
	if err := s.AI.WriteAIVaultCollection(col); err != nil {
		t.Fatal("maximum collection write", err)
	}
	original, err := os.ReadFile(s.AI.AiVaultPath())
	if err != nil || len(original) <= 131072 {
		t.Fatal("not exercising former file limit", len(original), err)
	}
	read, err := s.AI.ReadAIVaultCollection()
	if err != nil || len(read.Accounts) != 16 {
		t.Fatal("writer produced unreadable maximum collection", err)
	}
	for _, env := range read.Accounts {
		plain, err := s.AI.OpenAIVault(env, testVaultPassword)
		if err != nil || !bytes.Equal(plain, raw) {
			clear(plain)
			t.Fatal("maximum credential did not round trip", err)
		}
		clear(plain)
	}
	assertPreserved := func(candidate providers.AiVaultCollection) {
		t.Helper()
		if err := s.AI.WriteAIVaultCollection(candidate); err == nil {
			t.Fatal("invalid/oversized replacement accepted")
		}
		after, err := os.ReadFile(s.AI.AiVaultPath())
		if err != nil || !bytes.Equal(original, after) {
			t.Fatal("rejected replacement changed original vault", err)
		}
	}
	clone := func() providers.AiVaultCollection {
		copy := col
		copy.Accounts = append([]providers.AiVaultEnvelope(nil), col.Accounts...)
		return copy
	}
	overflow := clone()
	extra := col.Accounts[0]
	extra.Ref, _ = auth.RandomToken()
	overflow.Accounts = append(overflow.Accounts, extra)
	assertPreserved(overflow)
	oversize := clone()
	oversize.Accounts[0].Ciphertext = append(append([]byte(nil), col.Accounts[0].Ciphertext...), 0)
	assertPreserved(oversize)
	tooLong := clone()
	tooLong.Accounts[0].Name = strings.Repeat("x", 262144)
	assertPreserved(tooLong)
	credential.IDToken += "i"
	oversizedPlain, _ := json.Marshal(credential)
	defer clear(oversizedPlain)
	if _, ok := providers.ParseProviderSignInCredential(oversizedPlain); ok {
		t.Fatal("oversized plaintext admitted")
	}
}

func TestProviderSignInLiveCallbackIssWhitespaceReconnectRefModelsAndOIDC(t *testing.T) {
	t.Parallel()
	t.Run("iss-and-whitespace-remote-and-reconnect-ref", func(t *testing.T) {
		s := fixtureStore(t)
		start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true, Name: "Live SIWC"})
		if err != nil || start.SignIn == nil || start.SignIn.Ref != "" {
			t.Fatal("new sign-in ref should be empty", err, start.SignIn)
		}
		u, _ := url.Parse(start.SignIn.URL)
		q := u.Query()
		q.Set("iss", providers.SignInIssuer)
		q.Set("scope", "chatgpt.tokens.use.direct email offline_access openid profile resource.invoke")
		u.RawQuery = q.Encode()
		account, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{
			Action:     "sign-in-complete",
			SignInID:   start.SignIn.ID,
			Callback:   "  " + u.String() + " \n",
			Passphrase: testVaultPassword,
		})
		if err != nil || account.Ref == "" || account.AuthMethod != "sign-in" || !account.PlanUse {
			t.Fatal("live-style iss+whitespace callback failed", err)
		}
		recon, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Ref: account.Ref, Remote: true})
		if err != nil || recon.SignIn == nil || recon.SignIn.Ref != account.Ref {
			t.Fatal("reconnect sign-in ref missing", err, recon.SignIn)
		}
		if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-cancel", SignInID: recon.SignIn.ID}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("local-listener-iss-and-mismatched-iss", func(t *testing.T) {
		s := fixtureStore(t)
		start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: false})
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(start.SignIn.URL)
		bad := *u
		bq := bad.Query()
		bq.Set("iss", "https://evil.invalid")
		bad.RawQuery = bq.Encode()
		resBad, err := http.Get(bad.String())
		if err != nil {
			t.Fatal(err)
		}
		resBad.Body.Close()
		if resBad.StatusCode != 400 {
			t.Fatal("mismatched iss callback accepted on loopback listener", resBad.StatusCode)
		}
		q := u.Query()
		q.Set("iss", providers.SignInIssuer)
		u.RawQuery = q.Encode()
		resGood, err := http.Get(u.String())
		if err != nil {
			t.Fatal(err)
		}
		resGood.Body.Close()
		if resGood.StatusCode != 200 {
			t.Fatal("valid iss callback rejected on loopback listener", resGood.StatusCode)
		}
		account, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Passphrase: testVaultPassword})
		if err != nil || account.Ref == "" {
			t.Fatal("local iss completion failed", err)
		}

		// Direct callback rejection on Remote mismatched iss
		start2, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true})
		if err != nil {
			t.Fatal(err)
		}
		u2, _ := url.Parse(start2.SignIn.URL)
		q2 := u2.Query()
		q2.Set("iss", "https://evil.invalid")
		u2.RawQuery = q2.Encode()
		if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start2.SignIn.ID, Callback: u2.String(), Passphrase: testVaultPassword}); err == nil {
			t.Fatal("remote mismatched iss accepted")
		}
	})

	t.Run("parseProviderSignInModels-visibility", func(t *testing.T) {
		raw, _ := json.Marshal(map[string]any{
			"models": []any{
				map[string]string{"slug": providers.AdmittedOpenAIModel, "display_name": "GPT-6.1 Terra", "visibility": "list"},
				map[string]string{"slug": "internal model!", "display_name": "Bad\nName", "visibility": "private"},
				map[string]string{"slug": "hidden-model", "display_name": "Hidden", "visibility": "none"},
				map[string]string{"slug": "legacy-hidden", "display_name": "Legacy", "visibility": "hide"},
			},
		})
		rows, err := providers.ParseProviderSignInModels(raw, 1795219200)
		if err != nil || len(rows) != 1 || rows[0].ID != providers.AdmittedOpenAIModel {
			t.Fatal("failed skipping non-list visibility models", rows, err)
		}
		badControl, _ := json.Marshal(map[string]any{
			"models": []any{
				map[string]string{"slug": providers.AdmittedOpenAIModel, "display_name": "Bad Vis", "visibility": "list\n"},
			},
		})
		if _, err = providers.ParseProviderSignInModels(badControl, 1795219200); err == nil {
			t.Fatal("control character visibility accepted")
		}
		badListEntry, _ := json.Marshal(map[string]any{
			"models": []any{
				map[string]string{"slug": "bad slug", "display_name": "Broken", "visibility": "list"},
			},
		})
		if _, err = providers.ParseProviderSignInModels(badListEntry, 1795219200); err == nil {
			t.Fatal("invalid listed model accepted")
		}
	})

	t.Run("validateOIDCIDToken-multi-audience-and-azp", func(t *testing.T) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		now := int64(1795267200)
		client := "oaiapp_test_client"
		jwksJSON, _ := json.Marshal(map[string]any{
			"keys": []any{map[string]string{
				"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": "AQAB",
			}},
		})
		fetch := func(_ context.Context, _ http.RoundTripper, _, _ string, _ url.Values, target any) error {
			return json.Unmarshal(jwksJSON, target)
		}
		signToken := func(claims map[string]any) string {
			h, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1"})
			c, _ := json.Marshal(claims)
			msg := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
			d := sha256.Sum256([]byte(msg))
			sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
			return msg + "." + base64.RawURLEncoding.EncodeToString(sig)
		}
		good := signToken(map[string]any{
			"iss": providers.SignInIssuer, "sub": "user-1", "nonce": "n1", "azp": client,
			"aud": []string{client, providers.SignInResource}, "iat": now, "exp": now + 3600,
		})
		if sub, err := providers.ValidateOIDCIDToken(t.Context(), nil, providers.SignInIssuer+"/.well-known/jwks.json", good, client, "n1", now, providers.SignInIssuer, fetch); err != nil || sub != "user-1" {
			t.Fatal("multi-audience azp-matched id_token refused", sub, err)
		}
		missingAzp := signToken(map[string]any{
			"iss": providers.SignInIssuer, "sub": "user-1", "nonce": "n1",
			"aud": []string{client, providers.SignInResource}, "iat": now, "exp": now + 3600,
		})
		if sub, err := providers.ValidateOIDCIDToken(t.Context(), nil, providers.SignInIssuer+"/.well-known/jwks.json", missingAzp, client, "n1", now, providers.SignInIssuer, fetch); err != nil || sub != "user-1" {
			t.Fatal("multi-audience without azp matching client_id refused", sub, err)
		}
		wrongAzp := signToken(map[string]any{
			"iss": providers.SignInIssuer, "sub": "user-1", "nonce": "n1", "azp": "oaiapp_other",
			"aud": client, "iat": now, "exp": now + 3600,
		})
		if _, err := providers.ValidateOIDCIDToken(t.Context(), nil, providers.SignInIssuer+"/.well-known/jwks.json", wrongAzp, client, "n1", now, providers.SignInIssuer, fetch); err == nil {
			t.Fatal("mismatched azp accepted")
		}
	})
}

func TestProviderSignInOAuthToleranceAutoRefreshAndOSPersist(t *testing.T) {
	t.Parallel()

	t.Run("callback-extra-params-fragment-trailing-iss-retry-and-default", func(t *testing.T) {
		s := fixtureStore(t)
		start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true, Name: "Flexible Callback"})
		if err != nil || start.SignIn == nil {
			t.Fatal(err)
		}
		// Wrong state must NOT cancel the pending sign-in attempt; user can retry with corrected paste.
		badURL, _ := url.Parse(start.SignIn.URL)
		bq := badURL.Query()
		bq.Set("state", "wrong-state")
		badURL.RawQuery = bq.Encode()
		if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Callback: badURL.String(), Passphrase: testVaultPassword}); err == nil {
			t.Fatal("mismatched state accepted")
		}
		stillPending, _ := s.AI.AIConnection()
		if stillPending.SignIn == nil || stillPending.SignIn.ID != start.SignIn.ID {
			t.Fatal("callback error destructively cancelled pending sign-in")
		}
		// Valid callback with extra unknown params, #fragment, and trailing / on iss succeeds.
		u, _ := url.Parse(start.SignIn.URL)
		q := u.Query()
		q.Set("iss", providers.SignInIssuer+"/")
		q.Set("session_state", "extra-session-state")
		q.Set("authuser", "0")
		u.RawQuery = q.Encode()
		u.Fragment = "_=done"
		done, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Callback: u.String(), Passphrase: testVaultPassword})
		if err != nil || done.Ref == "" || !done.PlanUse {
			t.Fatalf("flexible callback completion failed: %+v err=%v", done, err)
		}
		// First sign-in save leaves legacy API-key default slot untouched while surfacing the connection in top-level Connections.
		col, err := s.AI.ReadAIVaultCollection()
		if err != nil || col.Default != "" {
			t.Fatalf("sign-in save mutated legacy col.Default: %+v err=%v", col.Default, err)
		}
		top, err := s.AI.AIConnection()
		if err != nil || len(top.Connections) != 1 || top.Connections[0].Ref != done.Ref || top.Connections[0].Locked || !top.Connections[0].PlanUse {
			t.Fatalf("top-level AIConnection Connections missing saved sign-in account: %+v err=%v", top, err)
		}
	})

	t.Run("omitted-scope-and-missing-refresh-token", func(t *testing.T) {
		s := fixtureStore(t)
		s.providerFixture = false
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		var currentNonce, issuedCode string
		clientID := "oaiapp_no_refresh"
		s.AI.State.SignInTransport = aiTestTransport(func(r *http.Request) (*http.Response, error) {
			var payload any
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				payload = map[string]any{"issuer": providers.SignInIssuer, "jwks_uri": providers.SignInIssuer + "/.well-known/jwks.json", "revocation_endpoint": providers.SignInIssuer + "/api/accounts/oauth/revoke"}
			case "/.well-known/jwks.json":
				payload = map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k1", "jwk": nil, "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": "AQAB"}}}
			case "/api/accounts/oauth/token":
				_ = r.ParseForm()
				if r.Form.Get("code") != issuedCode {
					return nil, errors.New("unexpected code")
				}
				now := s.now().Unix()
				hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "jwk": nil})
				cls, _ := json.Marshal(map[string]any{
					"iss": providers.SignInIssuer, "sub": "user-no-refresh", "nonce": currentNonce,
					"aud": clientID, "iat": now + 250, "exp": now + 3600,
					"pad": strings.Repeat("x", 8500),
				})
				msg := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(cls)
				d := sha256.Sum256([]byte(msg))
				sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
				// RFC 6749 §5.1 omitted scope + optional omitted refresh_token.
				payload = map[string]any{
					"access_token": "tok-" + strings.Repeat("a", 50),
					"id_token":     msg + "." + base64.RawURLEncoding.EncodeToString(sig),
					"token_type":   "Bearer",
					"expires_in":   3600,
				}
			case "/v1/models":
				payload = map[string]any{"models": []any{map[string]any{"slug": providers.AdmittedOpenAIModel, "display_name": "GPT Test", "visibility": "list"}}}
			default:
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
			b, _ := json.Marshal(payload)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
		})
		start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true, Name: "No Refresh"})
		if err != nil || start.SignIn == nil {
			t.Fatal(err)
		}
		s.AI.State.Mu.Lock()
		currentNonce = s.AI.State.SignIn.Nonce
		csrfState := s.AI.State.SignIn.State
		callbackURL := s.AI.State.SignIn.Redirect
		s.AI.State.Mu.Unlock()
		issuedCode = "code-no-refresh"
		u, _ := url.Parse(callbackURL)
		q := url.Values{"state": {csrfState}, "code": {issuedCode}, "client_id": {clientID}}
		u.RawQuery = q.Encode()
		v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Callback: u.String(), Passphrase: testVaultPassword})
		if err != nil || v.Ref == "" || !v.PlanUse {
			t.Fatalf("omitted scope/refresh sign-in failed: %+v err=%v", v, err)
		}
		if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-refresh", Ref: v.Ref, Passphrase: testVaultPassword}); err == nil {
			t.Fatal("manual refresh without refresh_token succeeded")
		}
		disconnected, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-disconnect", Ref: v.Ref, Passphrase: testVaultPassword})
		if err != nil || !disconnected.Locked {
			t.Fatalf("disconnect without refresh_token failed: %+v err=%v", disconnected, err)
		}
	})

	t.Run("validateOIDCIDToken-iat-clock-skew-and-jwks-optional-alg-use", func(t *testing.T) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		now := int64(1795267200)
		client := "oaiapp_test_client"
		jwksJSON, _ := json.Marshal(map[string]any{
			"keys": []any{map[string]any{
				"kty": "RSA", "kid": "k1",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": "AQAB",
			}},
		})
		fetch := func(_ context.Context, _ http.RoundTripper, _, _ string, _ url.Values, target any) error {
			return json.Unmarshal(jwksJSON, target)
		}
		signWithHeader := func(iat int64) string {
			h, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "jwk": nil})
			c, _ := json.Marshal(map[string]any{"iss": providers.SignInIssuer, "sub": "user-skew", "nonce": "n1", "aud": client, "iat": iat, "exp": now + 3600})
			msg := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
			d := sha256.Sum256([]byte(msg))
			sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
			return msg + "." + base64.RawURLEncoding.EncodeToString(sig)
		}
		if sub, err := providers.ValidateOIDCIDToken(t.Context(), nil, providers.SignInIssuer+"/.well-known/jwks.json", signWithHeader(now+300), client, "n1", now, providers.SignInIssuer, fetch); err != nil || sub != "user-skew" {
			t.Fatalf("iat+300s / null jwk / omitted alg+use refused: %v", err)
		}
		if _, err := providers.ValidateOIDCIDToken(t.Context(), nil, providers.SignInIssuer+"/.well-known/jwks.json", signWithHeader(now+301), client, "n1", now, providers.SignInIssuer, fetch); err == nil {
			t.Fatal("iat+301s skew accepted")
		}
	})

	t.Run("os-protected-auto-refresh-persists-and-keeps-epoch", func(t *testing.T) {
		dir := fixtureDir(t)
		s, err := openStoreWithTaskSecrets(dir, &testTaskSecrets{key: bytes.Repeat([]byte{93}, 32)})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.providerFixture = true
		v := completeSignInFixtureOS(t, s)
		env, _ := s.AI.ReadAIVault(v.Ref)
		if !env.OSProtected {
			t.Fatal("expected OS-protected sign-in vault")
		}
		s.AI.State.Mu.Lock()
		rawOld, _ := json.Marshal(env)
		plainOld, _ := s.AI.OpenAIVault(env, "")
		credOld, _ := providers.ParseProviderSignInCredential(plainOld)
		clear(plainOld)
		f, err := providers.StartProviderSignInRenewFixture(credOld, s.now)
		if err != nil {
			s.AI.State.Mu.Unlock()
			t.Fatal(err)
		}
		s.AI.State.SignInTransport = aiTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.Host == "auth.openai.com" {
				return f.RoundTrip(r)
			}
			if !strings.Contains(r.Header.Get("Authorization"), "fased-test-signin-access-") {
				return nil, errors.New("missing bearer")
			}
			return (providers.FixtureAITransport{}).RoundTrip(r)
		})
		state := s.AI.CredentialLocked(v.Ref)
		beforeEpoch := state.Epoch
		credOld.ExpiresAt = s.now().Unix() + 10
		state.Key, _ = json.Marshal(credOld)
		_ = rawOld
		s.AI.State.Mu.Unlock()

		req, _ := http.NewRequestWithContext(t.Context(), "GET", "https://api.openai.com/v1/models", nil)
		rt := providers.AuthenticatedAITransport{Store: s.AI, Ref: v.Ref, ModelsOnly: true, Next: s.AI.State.SignInTransport}
		res, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatalf("auto-refresh RoundTrip failed: %v", err)
		}
		res.Body.Close()

		s.AI.State.Mu.Lock()
		afterEpoch := s.AI.CredentialLocked(v.Ref).Epoch
		s.AI.State.Mu.Unlock()
		if afterEpoch != beforeEpoch {
			t.Fatalf("auto-refresh mutated epoch %d -> %d", beforeEpoch, afterEpoch)
		}
		// Restore from disk into fresh map to verify rotated refresh_token was persisted to OS vault.
		s.AI.LockAIConnection()
		s.AI.RestoreOSProtectedConnections(t.Context())
		s.AI.State.Mu.Lock()
		reloaded, ok := providers.ParseProviderSignInCredential(s.AI.CredentialLocked(v.Ref).Key)
		s.AI.State.Mu.Unlock()
		if !ok || reloaded.RefreshToken == credOld.RefreshToken || reloaded.AccessToken == credOld.AccessToken {
			t.Fatalf("rotated OS-protected refresh token not persisted across reload: ok=%v", ok)
		}
	})

	t.Run("busy-reset-on-db-cancel", func(t *testing.T) {
		s := fixtureStore(t)
		s.providerFixture = false
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var currentNonce, issuedCode string
		clientID := "oaiapp_busy_reset"
		s.AI.State.SignInTransport = aiTestTransport(func(r *http.Request) (*http.Response, error) {
			var payload any
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				payload = map[string]any{"issuer": providers.SignInIssuer, "jwks_uri": providers.SignInIssuer + "/.well-known/jwks.json", "revocation_endpoint": providers.SignInIssuer + "/api/accounts/oauth/revoke"}
			case "/.well-known/jwks.json":
				payload = map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": "AQAB"}}}
				b, _ := json.Marshal(payload)
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       &cancelOnCloseReader{Reader: bytes.NewReader(b), onClose: cancel},
					Request:    r,
				}, nil
			case "/api/accounts/oauth/token":
				_ = r.ParseForm()
				if r.Form.Get("code") != issuedCode {
					return nil, errors.New("unexpected code")
				}
				now := s.now().Unix()
				hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1"})
				cls, _ := json.Marshal(map[string]any{"iss": providers.SignInIssuer, "sub": "user-busy-reset", "nonce": currentNonce, "aud": clientID, "iat": now, "exp": now + 3600})
				msg := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(cls)
				d := sha256.Sum256([]byte(msg))
				sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
				payload = map[string]any{
					"access_token": "tok-" + strings.Repeat("b", 50),
					"id_token":     msg + "." + base64.RawURLEncoding.EncodeToString(sig),
					"token_type":   "Bearer",
					"expires_in":   3600,
				}
			case "/v1/models":
				payload = map[string]any{"models": []any{map[string]any{"slug": providers.AdmittedOpenAIModel, "display_name": "GPT Test", "visibility": "list"}}}
			default:
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
			b, _ := json.Marshal(payload)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
		})
		start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true, Name: "Busy Reset"})
		if err != nil || start.SignIn == nil {
			t.Fatal(err)
		}
		s.AI.State.Mu.Lock()
		currentNonce = s.AI.State.SignIn.Nonce
		csrfState := s.AI.State.SignIn.State
		callbackURL := s.AI.State.SignIn.Redirect
		s.AI.State.Mu.Unlock()
		issuedCode = "code-busy-reset"
		u, _ := url.Parse(callbackURL)
		u.RawQuery = url.Values{"state": {csrfState}, "code": {issuedCode}, "client_id": {clientID}}.Encode()
		if _, err = s.AI.ChangeAIConnection(ctx, AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Callback: u.String(), Passphrase: testVaultPassword}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from aborted DB transaction, got err=%v", err)
		}
		s.AI.State.Mu.Lock()
		attempt := s.AI.State.SignIn
		busy := attempt != nil && attempt.Busy
		s.AI.State.Mu.Unlock()
		if attempt == nil || busy {
			t.Fatalf("signIn busy remained wedged or cleared unexpectedly: attempt=%v busy=%v", attempt != nil, busy)
		}
		// Retry with a healthy context should now succeed instead of failing ErrConflict.
		done, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Callback: u.String(), Passphrase: testVaultPassword})
		if err != nil || done.Ref == "" || !done.PlanUse {
			t.Fatalf("retry after busy reset failed: %+v err=%v", done, err)
		}
	})
}

type cancelOnCloseReader struct {
	io.Reader
	onClose func()
}

func (r *cancelOnCloseReader) Close() error {
	if r.onClose != nil {
		r.onClose()
	}
	return nil
}

type lockedDiagBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedDiagBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedDiagBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func completeSignInFixtureOS(t *testing.T, s *Store) AIConnectionView {
	t.Helper()
	v, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Name: "ChatGPT OS"})
	if err != nil || v.SignIn == nil {
		t.Fatal(err)
	}
	res, err := http.Get(v.SignIn.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	out, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: v.SignIn.ID})
	if err != nil || !out.OSProtected || out.Locked {
		t.Fatalf("complete OS sign-in failed: %+v err=%v", out, err)
	}
	return out
}

func TestProviderSignInRedactedDiagnostics(t *testing.T) {
	var buf lockedDiagBuffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prevOut)

	s := fixtureStore(t)
	s.providerFixture = false
	secretToken := "sk-secret-do-not-leak-1234567890"
	s.AI.State.SignInTransport = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"error":"invalid_grant","error_description":"bad token Bearer ` + secretToken + `"}`
		hdr := http.Header{}
		hdr.Set("Content-Type", "application/json")
		hdr.Set("CF-Ray", "ray-999-dfw")
		hdr.Set("x-request-id", "req-abc")
		return &http.Response{
			StatusCode: 403,
			Header:     hdr,
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})
	start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true})
	if err != nil || start.SignIn == nil {
		t.Fatal(err)
	}
	s.AI.State.Mu.Lock()
	callbackBase := s.AI.State.SignIn.Redirect
	csrfState := s.AI.State.SignIn.State
	s.AI.State.Mu.Unlock()
	u, _ := url.Parse(callbackBase)
	q := url.Values{"state": {csrfState}, "code": {"secret-auth-code-999"}, "client_id": {"oaiapp_diag"}}
	u.RawQuery = q.Encode()
	_, _ = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Callback: u.String(), Passphrase: testVaultPassword})
	logged := buf.String()
	for _, want := range []string{`"stage":"signin-http"`, `"status":403`, `"cfRay":"ray-999-dfw"`, `"requestId":"req-abc"`, `"oauthError":"invalid_grant"`, `[redacted]`} {
		if !strings.Contains(logged, want) {
			t.Fatalf("diagnostic log missing %s: %s", want, logged)
		}
	}
	for _, secret := range []string{secretToken, "secret-auth-code-999", testVaultPassword, csrfState} {
		if strings.Contains(logged, secret) {
			t.Fatalf("diagnostic log leaked secret %q: %s", secret, logged)
		}
	}
}

func TestRemoteProviderSignInOpensNoVPSLoopbackSocket(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true, Name: "Remote No Socket"})
	if err != nil || start.SignIn == nil {
		t.Fatal(err)
	}
	s.AI.State.Mu.Lock()
	attempt := s.AI.State.SignIn
	s.AI.State.Mu.Unlock()
	if attempt == nil || attempt.Server != nil {
		t.Fatalf("Remote OpenAI sign-in opened a loopback callback server: %+v", attempt)
	}
	u, err := url.Parse(attempt.Redirect)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "/auth/callback" {
		t.Fatalf("unexpected Remote redirect URI: %q err=%v", attempt.Redirect, err)
	}
	client := &http.Client{Timeout: 500 * time.Millisecond}
	if res, getErr := client.Get(attempt.Redirect); getErr == nil {
		res.Body.Close()
		t.Fatalf("unexpected listening callback socket on VPS in Remote mode: %d", res.StatusCode)
	}
}

func TestRemoteProviderSignInPersistsAccentColor(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	if _, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true, AccentColor: "not-a-color"}); err == nil {
		t.Fatal("invalid sign-in accentColor should be refused")
	}
	start, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-start", Provider: "openai", Remote: true, Name: "Remote Accent", AccentColor: "#27C5DA"})
	if err != nil || start.SignIn == nil || !start.SignIn.Remote {
		t.Fatalf("remote sign-in-start failed: err=%v signIn=%+v", err, start.SignIn)
	}
	done, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "sign-in-complete", SignInID: start.SignIn.ID, Callback: start.SignIn.URL, Passphrase: testVaultPassword})
	if err != nil {
		t.Fatalf("sign-in-complete failed: %v", err)
	}
	if done.AccentColor != "#27C5DA" {
		t.Fatalf("expected persisted AccentColor #27C5DA, got %q", done.AccentColor)
	}
}

func TestRepeatedProviderIdentity(t *testing.T) {
	s := fixtureStore(t)
	a := completeSignInFixture(t, s, true)
	b := completeSignInFixture(t, s, true)
	saved, err := s.AI.AIConnection()
	if err != nil || a.Ref != b.Ref || len(saved.Connections) != 1 {
		t.Fatal("repeat OAuth login duplicated the same subject")
	}
}
