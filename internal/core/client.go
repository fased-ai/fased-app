package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/fased-ai/fased-app/internal/httpapi"
)

var ErrCoreUnavailable = errors.New("core temporarily unavailable")

func clientTransportError(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	var network net.Error
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF) || (errors.As(err, &network) && network.Timeout()) {
		return fmt.Errorf("cannot reach local core: %w", errors.Join(ErrCoreUnavailable, err))
	}
	return fmt.Errorf("core connection refused: %w", err)
}

type Client struct {
	Endpoint   Endpoint
	HTTP       *http.Client
	Token      string
	CSRF       string
	cookie     string
	cookieName string
	localOwner bool
	remote     bool
}
type SavedSession struct {
	InstanceID string `json:"instanceId"`
	Token      string `json:"token"`
}

func NewClient(ctx context.Context, dir string) (*Client, error) {
	endpointPath := filepath.Join(dir, "endpoint.json")
	data, err := ReadPrivateFile(endpointPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("core is not running; start the engine first: %w", ErrCoreUnavailable)
		}
		return nil, fmt.Errorf("cannot read core endpoint: %w", err)
	}
	var endpoint Endpoint
	if json.Unmarshal(data, &endpoint) != nil {
		return nil, errors.New("invalid core endpoint; restart the engine")
	}
	parsed, err := url.Parse(endpoint.URL)
	if err != nil || parsed.Scheme != "http" || !httpapi.IsLoopbackHost(parsed.Hostname()) || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("CLI endpoint must be a verified local core")
	}
	if err = validateIPC(dir, endpoint); err != nil {
		return nil, err
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialIPC(ctx, endpoint.Network, endpoint.Address)
		},
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}
	c := &Client{Endpoint: endpoint, HTTP: &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return errors.New("redirects are not allowed") }}}
	var health Health
	if err = c.Do(ctx, http.MethodGet, "/api/v1/health", nil, &health); err != nil {
		c.Close()
		return nil, err
	}
	if health.InstanceID != endpoint.InstanceID || health.APIVersion != APIVersion {
		c.Close()
		return nil, errors.New("core instance or API version mismatch")
	}
	c.localOwner = health.Connection != nil && health.Connection.Location == "local" && health.Connection.OwnerUID == 0 && health.Connection.Transport == "loopback"
	return c, nil
}
func (c *Client) Close() { c.HTTP.CloseIdleConnections() }
func (c *Client) Do(ctx context.Context, method, route string, input, output any) error {
	return c.DoWithHeaders(ctx, method, route, nil, input, output)
}

func (c *Client) DoWithHeaders(ctx context.Context, method, route string, headers map[string]string, input, output any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Endpoint.URL+route, body)
	if err != nil {
		return err
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", c.Endpoint.URL)
		req.Header.Set("Content-Type", "application/json")
		if c.CSRF != "" {
			req.Header.Set("X-CSRF-Token", c.CSRF)
		}
	}
	for k, v := range headers {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	if c.remote {
		req.Header.Set("X-Fased-Instance", c.Endpoint.InstanceID)
	}
	if c.cookie != "" {
		name := c.cookieName
		if name == "" {
			name = sessionCookie
		}
		req.AddCookie(&http.Cookie{Name: name, Value: c.cookie})
	} else if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	response, err := c.HTTP.Do(req)
	if err != nil {
		return clientTransportError(err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if c.remote && method == http.MethodGet && route == "/api/v1/updates/application" && response.StatusCode == http.StatusBadGateway {
			return ErrRemoteUpdateStatusUnavailable
		}
		var message struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(response.Body, 16*1024)).Decode(&message)
		if message.Error == "" {
			message.Error = http.StatusText(response.StatusCode)
		}
		return fmt.Errorf("core request failed (%d): %s", response.StatusCode, message.Error)
	}
	if output != nil {
		limit := int64(32 * 1024)
		if method == http.MethodGet && route == "/api/v1/hub/packages" {
			// The catalog includes signed payloads. Match the Hub index ceiling.
			limit = 8 << 20
		}
		if route == "/api/v1/ai/connection" {
			// Account responses include the model catalog for every connection.
			limit = 1 << 20
		}
		if route == "/api/v1/agents" || strings.HasPrefix(route, "/api/v1/agents?") {
			limit = agentDocumentLimit + 32*1024
		}
		// Status includes up to 50 sessions across wallets, plus round and oracle detail.
		if method == http.MethodGet && (route == "/api/v1/mining/status" || strings.HasPrefix(route, "/api/v1/mining/status?")) {
			limit = 1 << 20
		}
		reader := &io.LimitedReader{R: response.Body, N: limit}
		if err = json.NewDecoder(reader).Decode(output); err != nil {
			if reader.N == 0 {
				return fmt.Errorf("core response exceeds %d-byte limit", limit)
			}
			return errors.New("invalid core response")
		}
	}
	return nil
}
func (c *Client) Login(ctx context.Context, password string) error {
	return c.authenticate(ctx, "/api/v1/auth/login", map[string]string{"password": password})
}
func (c *Client) Claim(ctx context.Context, code, password string) error {
	return c.authenticate(ctx, "/api/v1/auth/claim", map[string]string{"code": code, "password": password})
}
func (c *Client) authenticate(ctx context.Context, route string, credentials any) error {
	request, err := json.Marshal(credentials)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint.URL+route, bytes.NewReader(request))
	if err != nil {
		return err
	}
	if c.remote {
		req.Header.Set("X-Fased-Instance", c.Endpoint.InstanceID)
	}
	req.Header.Set("Origin", c.Endpoint.URL)
	req.Header.Set("Content-Type", "application/json")
	response, err := c.HTTP.Do(req)
	if err != nil {
		return clientTransportError(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		if response.StatusCode == http.StatusUnauthorized {
			return ErrUnauthorized
		}
		return fmt.Errorf("owner authentication failed (HTTP %d %s)", response.StatusCode, http.StatusText(response.StatusCode))
	}
	var result struct {
		CSRFToken    string `json:"csrfToken"`
		SessionToken string `json:"sessionToken"`
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result); err != nil {
		return err
	}
	c.Token = result.SessionToken
	c.cookie = ""
	c.cookieName = ""
	if c.Token == "" {
		for _, ck := range response.Cookies() {
			if (ck.Name == hostSessionCookie || ck.Name == sessionCookie) && ck.Value != "" {
				c.cookie = ck.Value
				c.cookieName = ck.Name
				break
			}
		}
	}
	if (c.Token == "" && c.cookie == "") || result.CSRFToken == "" {
		return errors.New("core did not create a session")
	}
	c.CSRF = result.CSRFToken
	return nil
}
func (c *Client) LoadSession(ctx context.Context, dir string) error {
	// Only the private OS transport can grant Local owner access. Remote and
	// separately owned managed installs refuse this route and retain their
	// existing authentication. Never infer ownership from loopback HTTP.
	err := c.loadSavedSession(ctx, dir)
	if errors.Is(err, ErrUnauthorized) && c.localOwner {
		if err = c.LocalOwner(ctx); err != nil {
			return err
		}
		return c.SaveSession(dir)
	}
	return err
}

// RefreshCSRF obtains the token for the current authenticated session through
// the core's normal private endpoint. It never creates or copies a session.
func (c *Client) RefreshCSRF(ctx context.Context) error {
	c.CSRF = ""
	var auth struct {
		Authenticated bool   `json:"authenticated"`
		CSRFToken     string `json:"csrfToken"`
	}
	if err := c.Do(ctx, http.MethodGet, "/api/v1/auth/state", nil, &auth); err != nil {
		return err
	}
	if !auth.Authenticated || auth.CSRFToken == "" {
		return ErrUnauthorized
	}
	c.CSRF = auth.CSRFToken
	return nil
}

func (c *Client) loadSavedSession(ctx context.Context, dir string) error {
	file := filepath.Join(dir, "cli-session.json")
	data, err := ReadPrivateFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("CLI login required: %w", ErrUnauthorized)
		}
		return fmt.Errorf("cannot read protected CLI session; preserve it: %w", err)
	}
	var saved SavedSession
	if json.Unmarshal(data, &saved) != nil || saved.InstanceID != c.Endpoint.InstanceID {
		return errors.New("CLI session does not match this workspace; preserve it")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(saved.Token)
	if err != nil || len(saved.Token) != 43 || len(decoded) != 32 {
		return errors.New("CLI session is malformed; preserve it")
	}
	c.Token = saved.Token
	var result struct {
		Authenticated bool   `json:"authenticated"`
		CSRFToken     string `json:"csrfToken"`
	}
	if err = c.Do(ctx, http.MethodGet, "/api/v1/auth/state", nil, &result); err != nil {
		return err
	}
	if !result.Authenticated {
		return fmt.Errorf("CLI session expired: %w", ErrUnauthorized)
	}
	c.CSRF = result.CSRFToken
	return nil
}
func (c *Client) IssueClaimCode(ctx context.Context) (ClaimCode, error) {
	var code ClaimCode
	if err := c.Do(ctx, http.MethodPost, "/api/v1/auth/claim-code", map[string]any{}, &code); err != nil {
		return ClaimCode{}, err
	}
	return code, nil
}

func (c *Client) SaveSession(dir string) error {
	return WritePrivateJSON(filepath.Join(dir, "cli-session.json"), SavedSession{InstanceID: c.Endpoint.InstanceID, Token: c.Token})
}
