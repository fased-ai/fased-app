package providers

// OpenRouter's public PKCE contract issues an API key. It is stored and billed
// exactly like an entered API key; no subscription, refresh token or plan grant.
// https://openrouter.ai/docs/guides/overview/auth/oauth
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
)

func (s *Connections) startRouterSignIn(c AIConnectionCommand) (AIConnectionView, error) {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	if !s.providerSignInAvailableLocked() || s.State.SignIn != nil || c.Ref != "" {
		return AIConnectionView{}, platform.Conflict
	}
	a := &ProviderSignInAttempt{name: strings.TrimSpace(c.Name), accentColor: c.AccentColor, fixture: s.ProviderFixture()}
	var err error
	if a.State, err = auth.RandomToken(); err != nil {
		return AIConnectionView{}, err
	}
	if a.Verifier, err = auth.RandomToken(); err != nil {
		return AIConnectionView{}, err
	}
	id, err := auth.RandomToken()
	if err != nil {
		return AIConnectionView{}, err
	}
	a.View = ProviderSignInView{ID: id, Provider: "openrouter", State: "waiting", ExpiresAt: s.Now().Add(5 * time.Minute).Unix(), Remote: c.Remote}
	var listener net.Listener
	if !c.Remote {
		listener, err = s.listenProviderSignInLocked(a)
		if err != nil {
			return AIConnectionView{}, err
		}
	}
	challenge := sha256.Sum256([]byte(a.Verifier))
	q := url.Values{"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}, "key_label": {"Fased"}}
	if !c.Remote {
		q.Set("callback_url", a.Redirect)
		q.Set("state", a.State)
	}
	a.View.URL = "https://openrouter.ai/auth?" + q.Encode()
	a.Wire = s.State.SignInTransport
	if a.Wire == nil && a.fixture {
		a.Wire = routerSignInFixture{verifier: a.Verifier}
		if !c.Remote {
			a.View.URL = a.Redirect + "?" + url.Values{"code": {"fixture-router-code"}, "state": {a.State}}.Encode()
		}
	} else if a.Wire == nil && ActivationEnabled && s.State.ApiCredentials {
		a.Wire = NewNativeProviderTransport("openrouter").Wire
	}
	if a.Wire == nil {
		if listener != nil {
			listener.Close()
		}
		return AIConnectionView{}, errors.New("sign-in transport unavailable")
	}
	s.State.SignIn = a
	a.timer = time.AfterFunc(5*time.Minute, func() {
		s.State.Mu.Lock()
		defer s.State.Mu.Unlock()
		if s.State.SignIn == a {
			s.CancelProviderSignInLocked()
		}
	})
	if listener != nil {
		go a.Server.Serve(listener)
	}
	return s.aiConnectionLocked()
}
func RouterSignInCallback(a *ProviderSignInAttempt, callback string) (string, error) {
	callback = strings.TrimSpace(callback)
	if a.View.Remote {
		if strings.HasPrefix(callback, "http://") || strings.HasPrefix(callback, "https://") {
			u, err := url.Parse(callback)
			if u != nil {
				u.Fragment = ""
			}
			if err != nil || len(callback) > 4096 || u.Host == "" || u.RawPath != "" || u.User != nil || u.Opaque != "" || u.ForceQuery {
				LogProviderDiag("openrouter-callback", map[string]any{"remote": true, "reason": "url_parse"})
				return "", errors.New("enter the authorization code")
			}
			q, err := url.ParseQuery(u.RawQuery)
			if err != nil || len(q["code"]) != 1 || !ValidSignInValue(q.Get("code"), 2048) {
				LogProviderDiag("openrouter-callback", map[string]any{"remote": true, "reason": "missing_code"})
				return "", errors.New("enter the authorization code")
			}
			return q.Get("code"), nil
		}
		if !ValidSignInValue(callback, 2048) || strings.ContainsAny(callback, "?/#&=") {
			LogProviderDiag("openrouter-callback", map[string]any{"remote": true, "reason": "invalid_code"})
			return "", errors.New("enter the authorization code")
		}
		return callback, nil
	}
	u, err := url.Parse(callback)
	if u != nil {
		u.Fragment = ""
	}
	base, _ := url.Parse(a.Redirect)
	if err != nil || len(callback) > 4096 || u.Scheme != base.Scheme || u.Host != base.Host || u.Path != base.Path || u.RawPath != "" || u.User != nil || u.Opaque != "" || u.ForceQuery {
		LogProviderDiag("openrouter-callback", map[string]any{"remote": false, "reason": "url_parse"})
		return "", errors.New("invalid sign-in callback")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["state"]) != 1 || q.Get("state") != a.State || len(q["code"]) != 1 || !ValidSignInValue(q.Get("code"), 2048) {
		LogProviderDiag("openrouter-callback", map[string]any{"remote": false, "reason": "state_or_code_mismatch"})
		return "", errors.New("sign-in state or code mismatch")
	}
	return q.Get("code"), nil
}
func (s *Connections) completeRouterSignIn(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	s.State.Mu.Lock()
	a := s.State.SignIn
	if a == nil || a.View.Provider != "openrouter" || a.View.ID != c.SignInID || a.Busy || a.View.ExpiresAt <= s.Now().Unix() {
		s.State.Mu.Unlock()
		return AIConnectionView{}, platform.Conflict
	}
	callback := strings.TrimSpace(c.Callback)
	if callback == "" {
		callback = strings.TrimSpace(a.callback)
	}
	code, err := RouterSignInCallback(a, callback)
	if err != nil {
		s.State.Mu.Unlock()
		return AIConnectionView{}, err
	}
	a.Busy = true
	wire, verifier := a.Wire, a.Verifier
	s.State.Mu.Unlock()
	// No retries: an authorization code can create exactly one API key.
	key, err := exchangeRouterSignIn(ctx, wire, code, verifier)
	mode := "openrouter"
	if a.fixture {
		mode = "test"
	}
	defer func() {
		s.State.Mu.Lock()
		defer s.State.Mu.Unlock()
		if s.State.SignIn == a {
			s.CancelProviderSignInLocked()
		}
	}()
	if err != nil || !ValidAICredential(mode, key) {
		errText := ""
		if err != nil {
			errText = err.Error()
		}
		LogProviderDiag("openrouter-sign-in-complete", map[string]any{"reason": "exchange_or_key_invalid", "err": errText})
		return AIConnectionView{}, errors.New("Sign-in incomplete; review OpenRouter keys before reconnecting")
	}
	tx, err := s.Db.BeginTx(ctx, nil)
	if err != nil {
		return AIConnectionView{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE instance SET revision=revision WHERE id=1"); err != nil {
		return AIConnectionView{}, s.MetadataError(err)
	}
	s.State.Mu.Lock()
	if s.State.SignIn != a || !s.providerSignInAvailableLocked() || a.View.ExpiresAt <= s.Now().Unix() || !s.aiCredentialModeAllowed(mode) {
		s.State.Mu.Unlock()
		return AIConnectionView{}, platform.Conflict
	}
	col, err := s.ReadAIVaultCollection()
	if errors.Is(err, os.ErrNotExist) {
		col = AiVaultCollection{Version: 3}
		err = nil
	}
	var view AIConnectionView
	if err == nil && len(col.Accounts) >= aiMaxAccounts {
		err = errors.New("connection limit reached")
	}
	if err == nil {
		view, err = s.PersistAIConnectionLocked(ctx, AIConnectionCommand{Action: "add", Provider: "openrouter", Name: a.name, AccentColor: a.accentColor, Key: key, Passphrase: c.Passphrase}, col, "openrouter", mode, false, PreDerivedKDF{})
	}
	s.CancelProviderSignInLocked()
	s.State.Mu.Unlock()
	if err != nil {
		LogProviderDiag("openrouter-sign-in-complete", map[string]any{"reason": "vault_save_failed", "err": err.Error()})
		return AIConnectionView{}, err
	}
	// Release the SQLite write lock before refresh, just like ordinary key setup.
	tx.Rollback()
	return s.RefreshProviderModels(ctx, view.Ref, s.ProviderModelTransport(view.Ref))
}
func exchangeRouterSignIn(ctx context.Context, wire http.RoundTripper, code, verifier string) (string, error) {
	if wire == nil {
		return "", errors.New("sign-in unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"code": code, "code_verifier": verifier, "code_challenge_method": "S256"})
	defer clear(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://openrouter.ai/api/v1/auth/keys", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client := http.Client{Transport: wire, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("sign-in redirect refused") }}
	res, err := client.Do(req)
	if err != nil {
		LogProviderDiag("openrouter-exchange", map[string]any{"err": err.Error()})
		return "", errors.New("sign-in exchange unavailable")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	defer clear(raw)
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || res.StatusCode != 200 || len(raw) > 4096 || media != "application/json" || res.Header.Get("Content-Encoding") != "" || !UniqueJSON(raw) {
		oauthErr, oauthDesc := extractOAuthError(raw)
		LogProviderDiag("openrouter-exchange", map[string]any{
			"status": res.StatusCode, "contentType": res.Header.Get("Content-Type"),
			"contentEncoding": res.Header.Get("Content-Encoding"), "bodyBytes": len(raw),
			"oauthError": oauthErr, "oauthErrorDesc": oauthDesc,
		})
		return "", errors.New("sign-in exchange refused")
	}
	var data struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(raw, &data) != nil {
		LogProviderDiag("openrouter-exchange", map[string]any{"status": res.StatusCode, "reason": "json_invalid"})
		return "", errors.New("sign-in key invalid")
	}
	return data.Key, nil
}

type routerSignInFixture struct{ verifier string }

func (f routerSignInFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "POST" || r.URL.String() != "https://openrouter.ai/api/v1/auth/keys" || r.Header.Get("Authorization") != "" {
		return nil, errors.New("fixture exchange route")
	}
	var body map[string]string
	if json.NewDecoder(io.LimitReader(r.Body, 4097)).Decode(&body) != nil || len(body) != 3 || body["code"] != "fixture-router-code" || body["code_verifier"] != f.verifier || body["code_challenge_method"] != "S256" {
		return nil, errors.New("fixture PKCE mismatch")
	}
	return FixtureAdmissionResponse(r, map[string]string{"key": "fased-test-router-oauth-disposable-key"}), nil
}
