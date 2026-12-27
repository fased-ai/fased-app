package providers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/localprovider"
	"github.com/fased-ai/fased-app/internal/netguard"
)

// OpenAITransport binds the provider's request policy to its own network policy.
type OpenAITransport struct {
	provider string
	Wire     *http.Transport
	Enabled  bool
}

func NewOpenAITransport() *OpenAITransport {
	return NewNativeProviderTransport("openai")
}

func NewNativeProviderTransport(provider string) *OpenAITransport {
	return &OpenAITransport{provider: provider, Enabled: ActivationEnabled, Wire: netguard.NewSafeTransport(netguard.Options{
		// Only the local connector maps a bound credential to a literal loopback endpoint.
		TailscaleOnly:          provider == "private-gpu",
		LoopbackOnly:           provider == "local",
		DialTimeout:            10 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  120 * time.Second,
		MaxResponseHeaderBytes: 32768,
		MaxIdleConns:           8,
		IdleConnTimeout:        30 * time.Second,
	})}
}

var defaultNativeProviderTransports sync.Map

type NativeProviderRouter struct {
	transports *sync.Map
}

func NewNativeProviderRouter() NativeProviderRouter {
	return NativeProviderRouter{transports: &sync.Map{}}
}

func (r NativeProviderRouter) TransportFor(provider string) *OpenAITransport {
	if provider == "" {
		provider = "openai"
	}
	cache := r.transports
	if cache == nil {
		cache = &defaultNativeProviderTransports
	}
	if cached, ok := cache.Load(provider); ok {
		return cached.(*OpenAITransport)
	}
	fresh := NewNativeProviderTransport(provider)
	actual, _ := cache.LoadOrStore(provider, fresh)
	return actual.(*OpenAITransport)
}

func (r NativeProviderRouter) RoundTrip(req *http.Request) (*http.Response, error) {
	provider, _ := req.Context().Value(ProviderNameContextKey{}).(string)
	return r.TransportFor(provider).RoundTrip(req)
}

func (t *OpenAITransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t == nil || !t.Enabled || t.Wire == nil {
		return nil, errors.New("provider execution disabled")
	}
	if t.provider == "local" {
		return (&localprovider.Transport{Enabled: t.Enabled, Wire: t.Wire}).RoundTrip(r)
	}
	provider := t.provider
	if provider == "" {
		provider = "openai"
	}
	if endpointProvider(provider) {
		if !endpointBound(r, provider) {
			return nil, errors.New("endpoint origin refused")
		}
	} else if !ProviderRequestAllowed(provider, r) {
		return nil, errors.New("provider origin refused")
	}
	header := "Authorization"
	if provider == "anthropic" {
		header = "x-api-key"
	}
	auth := r.Header.Values(header)
	anonymous := provider == "compatible" && len(auth) == 0
	if !anonymous {
		if len(auth) != 1 || (provider != "anthropic" && !strings.HasPrefix(auth[0], "Bearer ")) || (provider == "anthropic" && r.Header.Get("anthropic-version") != "2026-10-21") {
			return nil, errors.New("provider authentication required")
		}
		token := auth[0]
		if provider != "anthropic" {
			token = strings.TrimPrefix(token, "Bearer ")
		}
		if len(token) < 1 || len(token) > 8192 || strings.ContainsAny(token, " \t\r\n") {
			return nil, errors.New("provider authentication required")
		}
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if _, hasDeadline := r.Context().Deadline(); hasDeadline {
		ctx, cancel = context.WithCancel(r.Context())
	} else {
		ctx, cancel = context.WithTimeout(r.Context(), 120*time.Second)
	}
	copy := r.Clone(ctx)
	// Do not inherit cookies, routing headers, idempotency keys or ambient auth.
	copy.Header = make(http.Header)
	if !anonymous {
		copy.Header.Set(header, auth[0])
	}
	if provider == "google" && r.Context().Value(providerMethodContextKey{}) == "oauth" {
		project := r.Header.Values("X-Goog-User-Project")
		if len(project) != 1 || !validGoogleProject(project[0]) {
			cancel()
			return nil, errors.New("Google quota project required")
		}
		copy.Header.Set("X-Goog-User-Project", project[0])
	}
	if provider == "anthropic" {
		if workspace, ok := r.Context().Value(AnthropicWorkspaceContextKey{}).(string); ok {
			values := r.Header.Values("anthropic-workspace-id")
			if !validAnthropicWorkspace(workspace) || len(values) != 1 || values[0] != workspace {
				cancel()
				return nil, errors.New("Anthropic workspace binding changed")
			}
			copy.Header.Set("anthropic-workspace-id", workspace)
		}
		copy.Header.Set("anthropic-version", "2026-10-21")
	}
	copy.Header.Set("User-Agent", "Fased/"+platform.Version)
	if provider == "kimi-code" {
		copy.Header.Set("User-Agent", "Fased")
	}
	copy.Header.Set("Content-Type", "application/json")
	copy.Header.Set("Accept", "application/json, text/event-stream")
	copy.GetBody = nil
	response, err := t.Wire.RoundTrip(copy)
	copy.Header.Del(header)
	if err != nil {
		cancel()
		return nil, errors.New("provider transport unavailable")
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		response.Body.Close()
		cancel()
		return nil, errors.New("provider redirect refused")
	}
	response.Body = &openAIResponseBody{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

type openAIResponseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *openAIResponseBody) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}

// LoopbackModel binds direct, keyless probes and completions to the local
// provider policy. Callers cannot select a path, origin or request headers.
type LoopbackModel struct{ credential localprovider.Credential }

func NewLoopbackModel(endpoint string) (LoopbackModel, error) {
	raw, err := localprovider.NewCredential(endpoint, "")
	if err != nil {
		return LoopbackModel{}, errors.New("localEndpoint must be a valid loopback /v1 URL (e.g. http://127.0.0.1:11434/v1)")
	}
	c, err := localprovider.ParseCredential(raw)
	return LoopbackModel{credential: c}, err
}

func (m LoopbackModel) Models(ctx context.Context, wire http.RoundTripper) (*http.Response, error) {
	if wire == nil {
		wire = &http.Transport{TLSHandshakeTimeout: 4 * time.Second, ResponseHeaderTimeout: 6 * time.Second, IdleConnTimeout: 15 * time.Second}
	}
	return m.request(ctx, wire, http.MethodGet, "/v1/models", nil)
}

func (m LoopbackModel) Complete(ctx context.Context, wire http.RoundTripper, body []byte) (*http.Response, error) {
	if wire == nil {
		wire = &http.Transport{TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 25 * time.Second, IdleConnTimeout: 30 * time.Second}
	}
	return m.request(ctx, wire, http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
}

func (m LoopbackModel) request(ctx context.Context, wire http.RoundTripper, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, localprovider.Origin+path, body)
	if err != nil {
		return nil, err
	}
	t := localprovider.Transport{Enabled: true, Wire: wire}
	return t.RoundTrip(localprovider.Bind(req, m.credential))
}
