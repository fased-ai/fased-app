package providers

// Google API OAuth is separate from the prohibited third-party Gemini CLI /
// Code Assist login. It uses a registered Desktop application and the owner's
// explicit quota project, retaining ordinary API billing and finite grants.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
)

const GoogleIssuer = "https://accounts.google.com"
const GoogleScope = "openid https://www.googleapis.com/auth/cloud-platform"
const GoogleTokenURL = "https://oauth2.googleapis.com/token"
const GoogleCertsURL = "https://www.googleapis.com/oauth2/v3/certs"
const GoogleRevokeURL = "https://oauth2.googleapis.com/revoke"

type googleOAuthCredential struct {
	Version      int    `json:"version"`
	Issuer       string `json:"issuer"`
	Subject      string `json:"subject"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	Project      string `json:"project"`
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	Scope        string `json:"scope"`
	ExpiresAt    int64  `json:"expiresAt"`
	SignedOut    bool   `json:"signedOut,omitempty"`
}

func validGoogleProject(p string) bool {
	if len(p) < 6 || len(p) > 30 || p[0] < 'a' || p[0] > 'z' || p[len(p)-1] == '-' {
		return false
	}
	for _, b := range p {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
			return false
		}
	}
	return true
}
func ParseGoogleCredential(raw []byte) (googleOAuthCredential, bool) {
	var c googleOAuthCredential
	if len(raw) > ProviderSignInMaxPlaintext || !UniqueJSON(raw, ProviderSignInMaxPlaintext) || json.Unmarshal(raw, &c) != nil || c.Version != 1 || c.Issuer != GoogleIssuer || !ValidSignInValue(c.Subject, 512) || !ValidSignInValue(c.ClientID, 256) || !strings.HasSuffix(c.ClientID, ".apps.googleusercontent.com") || !ValidSignInValue(c.ClientSecret, 256) || !validGoogleProject(c.Project) {
		return c, false
	}
	if c.SignedOut {
		return c, c.AccessToken == "" && c.RefreshToken == "" && c.Scope == "" && c.ExpiresAt == 0
	}
	return c, ValidSignInValue(c.AccessToken, 4096) && ValidSignInValue(c.RefreshToken, 4096) && len(c.Scope) <= 2048 && strings.Contains(" "+c.Scope+" ", " https://www.googleapis.com/auth/cloud-platform ") && !strings.ContainsAny(c.Scope, "\r\n\t") && c.ExpiresAt > 0
}
func (s *Connections) googleClient() googleOAuthCredential {
	if s.ProviderFixture() {
		return googleOAuthCredential{Version: 1, Issuer: GoogleIssuer, ClientID: "123-fased-fixture.apps.googleusercontent.com", ClientSecret: "fased-fixture-google-client-secret"}
	}
	c := googleOAuthCredential{Version: 1, Issuer: GoogleIssuer, ClientID: os.Getenv("FASED_GOOGLE_OAUTH_CLIENT_ID"), ClientSecret: os.Getenv("FASED_GOOGLE_OAUTH_CLIENT_SECRET")}
	if !ValidSignInValue(c.ClientID, 256) || !strings.HasSuffix(c.ClientID, ".apps.googleusercontent.com") || !ValidSignInValue(c.ClientSecret, 256) {
		return googleOAuthCredential{}
	}
	return c
}
func GoogleOAuthHTTP(ctx context.Context, wire http.RoundTripper, method, endpoint string, form url.Values, target any) error {
	if wire == nil || !(method == "GET" && endpoint == GoogleCertsURL || method == "POST" && (endpoint == GoogleTokenURL || endpoint == GoogleRevokeURL)) {
		return errors.New("Google OAuth endpoint refused")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(form.Encode()))
	if method == "POST" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	client := http.Client{Transport: wire, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Google OAuth redirect refused") }}
	res, err := client.Do(req)
	if err != nil {
		LogProviderDiag("google-oauth-http", map[string]any{"method": method, "endpoint": safeEndpointPath(endpoint), "err": err.Error()})
		return errors.New("Google OAuth unavailable")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	defer clear(raw)
	if err != nil || len(raw) > 65536 || res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "" {
		oauthErr, oauthDesc := extractOAuthError(raw)
		LogProviderDiag("google-oauth-http", map[string]any{
			"method": method, "endpoint": safeEndpointPath(endpoint), "status": res.StatusCode,
			"contentType": res.Header.Get("Content-Type"), "contentEncoding": res.Header.Get("Content-Encoding"),
			"bodyBytes": len(raw), "oauthError": oauthErr, "oauthErrorDesc": oauthDesc,
		})
		return errors.New("Google OAuth refused; reconnect or retry the credential operation")
	}
	if target == nil {
		return nil
	}
	kind, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || !UniqueJSON(raw, 32768) || json.Unmarshal(raw, target) != nil {
		LogProviderDiag("google-oauth-http", map[string]any{
			"method": method, "endpoint": safeEndpointPath(endpoint), "status": res.StatusCode,
			"contentType": res.Header.Get("Content-Type"), "reason": "json_refused",
		})
		return errors.New("Google OAuth response refused")
	}
	return nil
}
func (s *Connections) googleOAuthWire(c googleOAuthCredential) http.RoundTripper {
	if s.State.SignInTransport != nil {
		return s.State.SignInTransport
	}
	if s.ProviderFixture() {
		return StartGoogleSignInFixture(c, "", "", s.Now)
	}
	if ActivationEnabled && s.State.ApiCredentials {
		return NewNativeProviderTransport("google").Wire
	}
	return nil
}
func (s *Connections) startGoogleSignIn(c AIConnectionCommand) (AIConnectionView, error) {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	if !s.providerSignInAvailableLocked() || s.State.SignIn != nil {
		return AIConnectionView{}, platform.Conflict
	}
	client := s.googleClient()
	if client.ClientID == "" {
		return AIConnectionView{}, errors.New("Google API sign-in requires Fased's registered OAuth client; use an API key")
	}
	client.Project = c.GoogleProject
	a := &ProviderSignInAttempt{ref: c.Ref, name: strings.TrimSpace(c.Name), accentColor: c.AccentColor, Client: client.ClientID, fixture: s.ProviderFixture()}
	if c.Ref != "" {
		env, err := s.ReadAIVault(c.Ref)
		state := s.CredentialLocked(c.Ref)
		previous, ok := ParseGoogleCredential(state.Key)
		if err != nil || env.Version != 5 || env.Provider != "google" || env.Mode != "google-oauth" || !ok || (!state.osProtected && state.Expires <= s.Now().Unix()) || !s.aiVaultModeAllowed(env) {
			return AIConnectionView{}, errors.New("unlock the Google sign-in account before reconnecting")
		}
		if c.GoogleProject != "" && c.GoogleProject != previous.Project {
			return AIConnectionView{}, errors.New("add a separate Google project account")
		}
		configured := client
		client = previous
		if configured.ClientID == previous.ClientID {
			client.ClientSecret = configured.ClientSecret
		}
		a.Client = client.ClientID
		encoded, _ := json.Marshal(env)
		a.digest = sha256.Sum256(encoded)
		a.epoch = state.Epoch
		if a.name == "" {
			a.name = env.Name
		}
	}
	if !validGoogleProject(client.Project) {
		return AIConnectionView{}, errors.New("enter a valid Google Cloud project ID")
	}
	if a.name == "" {
		a.name = client.Project
	}
	a.google = &client
	var err error
	if a.State, err = auth.RandomToken(); err != nil {
		return AIConnectionView{}, err
	}
	if a.Nonce, err = auth.RandomToken(); err != nil {
		return AIConnectionView{}, err
	}
	if a.Verifier, err = auth.RandomToken(); err != nil {
		return AIConnectionView{}, err
	}
	id, err := auth.RandomToken()
	if err != nil {
		return AIConnectionView{}, err
	}
	a.View = ProviderSignInView{ID: id, Ref: c.Ref, Provider: "google", State: "waiting", ExpiresAt: s.Now().Add(5 * time.Minute).Unix(), Remote: c.Remote}
	listener, err := s.prepareSignInCallbackLocked(a)
	if err != nil {
		return AIConnectionView{}, err
	}
	challenge := sha256.Sum256([]byte(a.Verifier))
	query := url.Values{"client_id": {a.Client}, "redirect_uri": {a.Redirect}, "response_type": {"code"}, "scope": {GoogleScope}, "state": {a.State}, "nonce": {a.Nonce}, "access_type": {"offline"}, "prompt": {"consent"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}}
	a.View.URL = GoogleIssuer + "/o/oauth2/v2/auth?" + query.Encode()
	a.Wire = s.State.SignInTransport
	if a.Wire == nil && a.fixture {
		a.Wire = StartGoogleSignInFixture(client, a.Nonce, a.Verifier, s.Now)
		if a.Wire == nil {
			err = errors.New("Google fixture unavailable")
		}
		a.View.URL = a.Redirect + "?" + url.Values{"code": {"fixture-google-code"}, "state": {a.State}}.Encode()
	} else if a.Wire == nil {
		a.Wire = s.googleOAuthWire(client)
	}
	if err != nil || a.Wire == nil {
		if listener != nil {
			listener.Close()
		}
		return AIConnectionView{}, errors.New("Google sign-in unavailable")
	}
	s.State.SignIn = a
	a.timer = time.AfterFunc(5*time.Minute, func() {
		s.State.Mu.Lock()
		defer s.State.Mu.Unlock()
		if s.State.SignIn == a {
			s.CancelProviderSignInLocked()
		}
	})
	if listener != nil && a.Server != nil {
		go a.Server.Serve(listener)
	}
	return s.aiConnectionLocked(c.Ref)
}
func GoogleSignInCallback(a *ProviderSignInAttempt, callback string) (string, error) {
	callback = strings.TrimSpace(callback)
	u, err := url.Parse(callback)
	if u != nil {
		u.Fragment = ""
	}
	base, _ := url.Parse(a.Redirect)
	if err != nil || len(callback) > 4096 || u.Scheme != base.Scheme || u.Host != base.Host || u.Path != base.Path || u.RawPath != "" || u.User != nil || u.Opaque != "" || u.ForceQuery {
		LogProviderDiag("google-callback", map[string]any{"remote": a.View.Remote, "reason": "url_parse"})
		return "", errors.New("Google callback refused")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["state"]) != 1 || q.Get("state") != a.State {
		LogProviderDiag("google-callback", map[string]any{"remote": a.View.Remote, "reason": "state_mismatch"})
		return "", errors.New("Google callback state/code refused")
	}
	for _, key := range []string{"code", "state", "scope", "authuser", "prompt", "iss", "hd", "error", "error_description"} {
		if values, present := q[key]; present && len(values) != 1 {
			LogProviderDiag("google-callback", map[string]any{"remote": a.View.Remote, "reason": "duplicate_param", "param": key})
			return "", errors.New("Google callback fields refused")
		}
	}
	if iss := strings.TrimSuffix(strings.TrimSpace(q.Get("iss")), "/"); iss != "" && iss != GoogleIssuer {
		LogProviderDiag("google-callback", map[string]any{"remote": a.View.Remote, "reason": "issuer_mismatch"})
		return "", errors.New("Google callback issuer refused")
	}
	if oauthErr := q.Get("error"); oauthErr != "" {
		LogProviderDiag("google-callback", map[string]any{
			"remote": a.View.Remote, "reason": "provider_error",
			"oauthError": oauthErr, "oauthErrorDesc": q.Get("error_description"),
		})
		return "", errors.New("Google sign-in was not authorized")
	}
	if hd := q.Get("hd"); hd != "" && !ValidSignInValue(hd, 256) {
		LogProviderDiag("google-callback", map[string]any{"remote": a.View.Remote, "reason": "invalid_hd"})
		return "", errors.New("Google callback fields refused")
	}
	if len(q["code"]) != 1 || !ValidSignInValue(q.Get("code"), 2048) {
		LogProviderDiag("google-callback", map[string]any{"remote": a.View.Remote, "reason": "missing_code"})
		return "", errors.New("Google callback state/code refused")
	}
	return q.Get("code"), nil
}
func exchangeGoogle(ctx context.Context, wire http.RoundTripper, previous googleOAuthCredential, code, verifier, redirect, nonce string, now time.Time) (googleOAuthCredential, error) {
	form := url.Values{"client_id": {previous.ClientID}, "client_secret": {previous.ClientSecret}}
	if code != "" {
		form.Set("grant_type", "authorization_code")
		form.Set("code", code)
		form.Set("code_verifier", verifier)
		form.Set("redirect_uri", redirect)
	} else {
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", previous.RefreshToken)
	}
	var result struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		ID      string `json:"id_token"`
		Scope   string `json:"scope"`
		Kind    string `json:"token_type"`
		Expires int64  `json:"expires_in"`
	}
	if err := GoogleOAuthHTTP(ctx, wire, "POST", GoogleTokenURL, form, &result); err != nil {
		return previous, err
	}
	if result.Kind != "Bearer" || !ValidSignInValue(result.Access, 4096) || result.Expires < 60 || result.Expires > 86400 {
		return previous, errors.New("Google token response refused")
	}
	c := previous
	if code != "" || result.ID != "" {
		sub, err := ValidateOIDCIDToken(ctx, wire, GoogleCertsURL, result.ID, previous.ClientID, nonce, now.Unix(), GoogleIssuer, GoogleOAuthHTTP)
		if err != nil || previous.Subject != "" && sub != previous.Subject {
			return previous, errors.New("Google sign-in identity changed or invalid")
		}
		c.Subject = sub
	}
	if result.Refresh != "" {
		c.RefreshToken = result.Refresh
	}
	if result.Scope != "" {
		c.Scope = result.Scope
	}
	c.AccessToken, c.ExpiresAt, c.SignedOut = result.Access, now.Add(time.Duration(result.Expires)*time.Second).Unix(), false
	raw, _ := json.Marshal(c)
	defer clear(raw)
	if _, ok := ParseGoogleCredential(raw); !ok {
		return previous, errors.New("Google credential scope or refresh token missing")
	}
	return c, nil
}
func (s *Connections) saveGoogleCredentialLocked(ctx context.Context, c googleOAuthCredential, passphrase, ref, name, accentColor string, fixture bool, expected [32]byte) (AIConnectionView, error) {
	raw, _ := json.Marshal(c)
	defer clear(raw)
	if _, ok := ParseGoogleCredential(raw); !ok {
		return AIConnectionView{}, errors.New("Google credential refused")
	}
	return s.persistSignInCredentialLocked(ctx, raw, passphrase, ref, name, accentColor, "google", "google-oauth", fixture, expected)
}
func (s *Connections) completeGoogleSignIn(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	s.State.Mu.Lock()
	a := s.State.SignIn
	if a == nil || a.google == nil || a.View.Provider != "google" || a.View.ID != c.SignInID || a.Busy || a.View.ExpiresAt <= s.Now().Unix() {
		s.State.Mu.Unlock()
		return AIConnectionView{}, platform.Conflict
	}
	callback := strings.TrimSpace(c.Callback)
	if callback == "" {
		callback = a.callback
	}
	code, err := GoogleSignInCallback(a, callback)
	if err != nil {
		s.State.Mu.Unlock()
		return AIConnectionView{}, err
	}
	a.Busy = true
	settled := false
	previous, verifier, redirect, nonce, wire := *a.google, a.Verifier, a.Redirect, a.Nonce, a.Wire
	s.State.Mu.Unlock()
	defer func() {
		if !settled {
			s.State.Mu.Lock()
			if s.State.SignIn == a {
				a.Busy = false
			}
			s.State.Mu.Unlock()
		}
	}()
	credential, err := exchangeGoogle(ctx, wire, previous, code, verifier, redirect, nonce, s.Now())
	if err != nil {
		LogProviderDiag("google-sign-in-complete", map[string]any{"reason": "token_exchange_failed", "err": err.Error()})
		s.State.Mu.Lock()
		if s.State.SignIn == a {
			s.CancelProviderSignInLocked()
		}
		settled = true
		s.State.Mu.Unlock()
		return AIConnectionView{}, err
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
	if s.State.SignIn != a || !s.providerSignInAvailableLocked() || a.View.ExpiresAt <= s.Now().Unix() || a.ref != "" && s.CredentialLocked(a.ref).Epoch != a.epoch {
		if s.State.SignIn == a && (a.View.ExpiresAt <= s.Now().Unix() || a.ref != "" && s.CredentialLocked(a.ref).Epoch != a.epoch) {
			s.CancelProviderSignInLocked()
			settled = true
		}
		s.State.Mu.Unlock()
		return AIConnectionView{}, platform.Conflict
	}
	v, err := s.saveGoogleCredentialLocked(ctx, credential, c.Passphrase, a.ref, a.name, a.accentColor, a.fixture, a.digest)
	if err != nil {
		LogProviderDiag("google-sign-in-complete", map[string]any{"reason": "vault_save_failed", "err": err.Error()})
	}
	s.CancelProviderSignInLocked()
	settled = true
	s.State.Mu.Unlock()
	if err != nil {
		return v, err
	}
	tx.Rollback()
	return s.RefreshProviderModels(ctx, v.Ref, s.ProviderModelTransport(v.Ref))
}
func (s *Connections) renewGoogleSignIn(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	s.State.Mu.Lock()
	if s.State.signInRenewals == nil {
		s.State.signInRenewals = map[string]bool{}
	}
	if s.State.signInRenewals[c.Ref] {
		s.State.Mu.Unlock()
		return AIConnectionView{}, platform.Conflict
	}
	env, err := s.ReadAIVault(c.Ref)
	if err != nil || env.Version != 5 || env.Provider != "google" || !s.aiVaultModeAllowed(env) {
		s.State.Mu.Unlock()
		return AIConnectionView{}, errors.New("Google sign-in account unavailable")
	}
	plain, err := s.OpenAIVaultWithContext(ctx, env, c.Passphrase)
	credential, ok := ParseGoogleCredential(plain)
	clear(plain)
	if err != nil || !ok || credential.SignedOut {
		s.State.Mu.Unlock()
		return AIConnectionView{}, errors.New("unlock or reconnect this Google account")
	}
	s.State.signInRenewals[c.Ref] = true
	defer func() { s.State.Mu.Lock(); delete(s.State.signInRenewals, c.Ref); s.State.Mu.Unlock() }()
	raw, _ := json.Marshal(env)
	expected := sha256.Sum256(raw)
	wire := s.googleOAuthWire(credential)
	s.clearAIConnectionLocked(c.Ref)
	epoch := s.CredentialLocked(c.Ref).Epoch
	s.State.Mu.Unlock()
	if c.Action == "sign-in-disconnect" {
		err = GoogleOAuthHTTP(ctx, wire, "POST", GoogleRevokeURL, url.Values{"token": {credential.RefreshToken}}, nil)
		credential.AccessToken, credential.RefreshToken, credential.Scope, credential.ExpiresAt, credential.SignedOut = "", "", "", 0, true
	} else {
		credential, err = exchangeGoogle(ctx, wire, credential, "", "", "", "", s.Now())
	}
	if err != nil {
		return AIConnectionView{}, err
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
	if s.CredentialLocked(c.Ref).Epoch != epoch {
		s.State.Mu.Unlock()
		return AIConnectionView{}, platform.Conflict
	}
	v, err := s.saveGoogleCredentialLocked(ctx, credential, c.Passphrase, c.Ref, env.Name, env.AccentColor, env.TestOnly, expected)
	if c.Action == "sign-in-disconnect" {
		s.clearAIConnectionLocked(c.Ref)
		v, _ = s.aiConnectionLocked(c.Ref)
	}
	s.State.Mu.Unlock()
	if err != nil || c.Action == "sign-in-disconnect" {
		return v, err
	}
	return s.RefreshProviderModels(ctx, v.Ref, s.ProviderModelTransport(v.Ref))
}

// Access-token refresh confers no generation authority. It is allowed only while
// the account is unlocked or the exact current task grant permits this request.
// Refresh-token rotation needs the explicit passphrase-protected writer above;
// automatic refresh never rewrites the encrypted vault or extends a task grant.
func (a AuthenticatedAITransport) ensureGoogleAccess(request *http.Request) error {
	ctx := request.Context()
	s := a.Store
	s.State.Mu.Lock()
	v, err := s.aiConnectionLocked(a.Ref)
	if err != nil || v.AuthMethod != "oauth" {
		s.State.Mu.Unlock()
		return err
	}
	if !ProviderRequestAllowed("google", request) {
		s.State.Mu.Unlock()
		return errors.New("Google API route refused")
	}
	state := s.CredentialLocked(a.Ref)
	credential, ok := ParseGoogleCredential(state.Key)
	if !ok || credential.SignedOut {
		s.State.Mu.Unlock()
		return errors.New("Google credential unavailable")
	}
	if credential.ExpiresAt > s.Now().Unix()+30 {
		s.State.Mu.Unlock()
		return nil
	}
	allowed := !v.Locked && (a.ModelsOnly || a.route != nil && a.route.matches(v)) && !s.State.signInRenewals[a.Ref]
	if !allowed {
		s.State.Mu.Unlock()
		return errors.New("Google refresh requires current account permission")
	}
	if s.State.signInRenewals == nil {
		s.State.signInRenewals = map[string]bool{}
	}
	s.State.signInRenewals[a.Ref] = true
	digest, epoch, osProt, previous := state.digest, state.Epoch, state.osProtected, append([]byte(nil), state.Key...)
	wire := s.googleOAuthWire(credential)
	s.State.Mu.Unlock()
	defer clear(previous)
	defer func() { s.State.Mu.Lock(); delete(s.State.signInRenewals, a.Ref); s.State.Mu.Unlock() }()
	renewed, err := exchangeGoogle(ctx, wire, credential, "", "", "", "", s.Now())
	if err != nil {
		LogProviderDiag("google-auto-refresh", map[string]any{"ref": a.Ref, "err": err.Error()})
		return err
	}
	rotated := renewed.RefreshToken != credential.RefreshToken
	if rotated && !osProt {
		return errors.New("Google refresh token rotated; use protected Refresh")
	}
	raw, _ := json.Marshal(renewed)
	defer clear(raw)
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	state = s.CredentialLocked(a.Ref)
	if state.Epoch != epoch || state.digest != digest || !bytes.Equal(state.Key, previous) || ctx.Err() != nil {
		return platform.Conflict
	}
	if rotated && osProt {
		nextDigest, err := s.persistOSProtectedOAuthLocked(ctx, a.Ref, "google", "google-oauth", raw, digest)
		if err != nil {
			LogProviderDiag("google-auto-refresh-os-vault", map[string]any{"ref": a.Ref, "err": err.Error()})
			return err
		}
		state.digest = nextDigest
	}
	clear(state.Key)
	state.Key = append([]byte(nil), raw...)
	return nil
}
