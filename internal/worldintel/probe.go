package worldintel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ConnectorProbeRequest identifies a single non-mutating connector diagnostic probe.
type ConnectorProbeRequest struct {
	Target     string `json:"target"`
	Channel    string `json:"channel,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	Model      string `json:"model,omitempty"`
	AccountRef string `json:"accountRef,omitempty"`
	Provider   string `json:"provider,omitempty"`
}

// ConnectorProbeResult returns sanitized reachability, latency, and sample counts.
// It NEVER echoes API keys, bearer tokens, or raw secrets.
type ConnectorProbeResult struct {
	OK          bool   `json:"ok"`
	Target      string `json:"target"`
	StatusCode  int    `json:"statusCode,omitempty"`
	LatencyMs   int64  `json:"latencyMs"`
	SampleCount int    `json:"sampleCount,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Error       string `json:"error,omitempty"`
}

// ProbeConnector executes a bounded, non-mutating live diagnostic against a configured
// local LLM, public Telegram channel, or BYOK news provider (finnhub, cryptopanic, alpaca).
func (s *Service) ProbeConnector(ctx context.Context, req ConnectorProbeRequest) ConnectorProbeResult {
	target := strings.ToLower(strings.TrimSpace(req.Target))
	start := time.Now()
	done := func(res ConnectorProbeResult) ConnectorProbeResult {
		res.Target = target
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	if s == nil {
		return done(ConnectorProbeResult{OK: false, Error: "worldintel service unavailable"})
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	// Deterministic synthetic response in fixture mode when no mock transport is installed.
	if s.fixtureMode && s.httpTransport == nil && s.localTriageWire == nil {
		switch target {
		case "local_llm":
			ep := strings.TrimSpace(req.Endpoint)
			if ep == "" {
				ep = s.GetStage2Config().LocalEndpoint
			}
			if _, err := ValidateStage2Config(Stage2Config{LocalEnabled: true, LocalEndpoint: ep, LocalModel: req.Model}); err != nil {
				return done(ConnectorProbeResult{OK: false, Error: err.Error()})
			}
			return done(ConnectorProbeResult{
				OK:          true,
				StatusCode:  200,
				SampleCount: 1,
				Detail:      "Fixture loopback LLM ready",
			})
		case "telegram_channel":
			ch := strings.TrimSpace(req.Channel)
			if ch == "" {
				ch = "WatcherGuru"
			}
			handle, _, err := NormalizeTelegramChannelEndpoint(ch)
			if err != nil {
				return done(ConnectorProbeResult{OK: false, Error: err.Error()})
			}
			return done(ConnectorProbeResult{
				OK:          true,
				StatusCode:  200,
				SampleCount: 5,
				Detail:      fmt.Sprintf("@%s reachable (fixture)", handle),
			})
		case "finnhub", "cryptopanic", "alpaca":
			return done(ConnectorProbeResult{
				OK:          true,
				StatusCode:  200,
				SampleCount: 3,
				Detail:      fmt.Sprintf("%s reachable (fixture)", target),
			})
		default:
			return done(ConnectorProbeResult{OK: false, Error: fmt.Sprintf("unsupported probe target %q", target)})
		}
	}

	switch target {
	case "local_llm":
		cfg := s.GetStage2Config()
		ep := strings.TrimSpace(req.Endpoint)
		if ep == "" {
			ep = cfg.LocalEndpoint
		}
		model := strings.TrimSpace(req.Model)
		if model == "" {
			model = cfg.LocalModel
		}
		probe, err := ProbeLocalLoopbackLLM(probeCtx, s.localTriageWire, ep, model)
		if err != nil {
			return done(ConnectorProbeResult{
				OK:         false,
				StatusCode: probe.StatusCode,
				Error:      trimText(err.Error(), 220),
			})
		}
		detail := fmt.Sprintf("%d models available", probe.ModelCount)
		if probe.ModelFound {
			detail = fmt.Sprintf("%s ready (%d models)", probe.TargetModel, probe.ModelCount)
		} else if probe.ModelCount > 0 {
			detail = fmt.Sprintf("Reachable (%d models; %s not listed)", probe.ModelCount, probe.TargetModel)
		}
		return done(ConnectorProbeResult{
			OK:          true,
			StatusCode:  probe.StatusCode,
			SampleCount: probe.ModelCount,
			Detail:      detail,
		})

	case "telegram_channel":
		ch := strings.TrimSpace(req.Channel)
		if ch == "" {
			ch = "WatcherGuru"
		}
		handle, endpoint, err := NormalizeTelegramChannelEndpoint(ch)
		if err != nil {
			return done(ConnectorProbeResult{OK: false, Error: err.Error()})
		}
		src := SourceConfig{
			ID:       "tg-probe-" + strings.ToLower(handle),
			Name:     "Telegram · " + handle,
			Kind:     KindTelegramChannel,
			Endpoint: endpoint,
			Category: CategoryMacro,
			Region:   RegionGlobal,
			Lane:     LaneFast,
		}
		outcome, err := fetchSourceConditionalWithAuth(probeCtx, s.publicClient, s.httpTransport, src, nil, s.now().UTC(), nil)
		if err != nil {
			return done(ConnectorProbeResult{OK: false, Error: trimText(err.Error(), 220)})
		}
		events, err := ParseTelegramPublicHTML(outcome.Body, src, s.now().UTC().Unix())
		if err != nil {
			return done(ConnectorProbeResult{OK: false, StatusCode: 200, Error: trimText(err.Error(), 220)})
		}
		return done(ConnectorProbeResult{
			OK:          true,
			StatusCode:  200,
			SampleCount: len(events),
			Detail:      fmt.Sprintf("@%s · %d recent posts parsed", handle, len(events)),
		})

	case "finnhub":
		if s.byokCreds == nil {
			return done(ConnectorProbeResult{OK: false, Error: "Finnhub API key not configured"})
		}
		apiKey, _, ok := s.byokCreds("finnhub")
		if !ok || strings.TrimSpace(apiKey) == "" {
			return done(ConnectorProbeResult{OK: false, Error: "Finnhub API key not configured in Data & APIs"})
		}
		src := SourceConfig{
			ID:       "finnhub-probe",
			Name:     "Finnhub",
			Kind:     KindFinnhub,
			Endpoint: "https://finnhub.io/api/v1/news?category=general",
			Category: CategoryEquities,
			Region:   RegionNA,
		}
		outcome, err := fetchSourceConditionalWithAuth(probeCtx, s.publicClient, s.httpTransport, src, nil, s.now().UTC(), s.byokCreds)
		if err != nil {
			return done(ConnectorProbeResult{OK: false, Error: sanitizeProbeErr(err, apiKey)})
		}
		events, err := ParseFinnhubNewsJSON(outcome.Body, src, s.now().UTC().Unix())
		if err != nil {
			return done(ConnectorProbeResult{OK: false, StatusCode: 200, Error: sanitizeProbeErr(err, apiKey)})
		}
		return done(ConnectorProbeResult{
			OK:          true,
			StatusCode:  200,
			SampleCount: len(events),
			Detail:      fmt.Sprintf("Finnhub wire active (%d items)", len(events)),
		})

	case "cryptopanic":
		if s.byokCreds == nil {
			return done(ConnectorProbeResult{OK: false, Error: "CryptoPanic API key not configured"})
		}
		apiKey, _, ok := s.byokCreds("cryptopanic")
		if !ok || strings.TrimSpace(apiKey) == "" {
			return done(ConnectorProbeResult{OK: false, Error: "CryptoPanic API key not configured in Data & APIs"})
		}
		src := SourceConfig{
			ID:       "cryptopanic-probe",
			Name:     "CryptoPanic",
			Kind:     KindCryptoPanic,
			Endpoint: "https://cryptopanic.com/api/v1/posts/?public=true",
			Category: CategoryCrypto,
			Region:   RegionGlobal,
		}
		outcome, err := fetchSourceConditionalWithAuth(probeCtx, s.publicClient, s.httpTransport, src, nil, s.now().UTC(), s.byokCreds)
		if err != nil {
			return done(ConnectorProbeResult{OK: false, Error: sanitizeProbeErr(err, apiKey)})
		}
		events, err := ParseCryptoPanicJSON(outcome.Body, src, s.now().UTC().Unix())
		if err != nil {
			return done(ConnectorProbeResult{OK: false, StatusCode: 200, Error: sanitizeProbeErr(err, apiKey)})
		}
		return done(ConnectorProbeResult{
			OK:          true,
			StatusCode:  200,
			SampleCount: len(events),
			Detail:      fmt.Sprintf("CryptoPanic wire active (%d items)", len(events)),
		})

	case "alpaca":
		if s.byokCreds == nil {
			return done(ConnectorProbeResult{OK: false, Error: "Alpaca API credentials not configured"})
		}
		apiKey, apiSecret, ok := s.byokCreds("alpaca")
		if !ok || strings.TrimSpace(apiKey) == "" || strings.TrimSpace(apiSecret) == "" {
			return done(ConnectorProbeResult{OK: false, Error: "Alpaca API key & secret not configured in Data & APIs"})
		}
		u := "https://data.alpaca.markets/v1beta1/news?limit=3"
		if _, err := url.Parse(u); err != nil {
			return done(ConnectorProbeResult{OK: false, Error: "invalid Alpaca URL"})
		}
		httpReq, err := http.NewRequestWithContext(probeCtx, http.MethodGet, u, nil)
		if err != nil {
			return done(ConnectorProbeResult{OK: false, Error: sanitizeProbeErr(err, apiKey, apiSecret)})
		}
		httpReq.Header.Set("APCA-API-KEY-ID", strings.TrimSpace(apiKey))
		httpReq.Header.Set("APCA-API-SECRET-KEY", strings.TrimSpace(apiSecret))
		httpReq.Header.Set("Accept", "application/json")
		httpReq.Header.Set("User-Agent", "fased-worldintel/1.0")
		client := s.publicClient
		if client == nil {
			client = newHTTPClient(s.httpTransport, KindRSS, false)
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			return done(ConnectorProbeResult{OK: false, Error: sanitizeProbeErr(err, apiKey, apiSecret)})
		}
		defer resp.Body.Close()
		raw, rErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		if rErr != nil {
			return done(ConnectorProbeResult{OK: false, StatusCode: resp.StatusCode, Error: sanitizeProbeErr(rErr, apiKey, apiSecret)})
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return done(ConnectorProbeResult{
				OK:         false,
				StatusCode: resp.StatusCode,
				Error:      fmt.Sprintf("Alpaca returned HTTP %d", resp.StatusCode),
			})
		}
		var doc struct {
			News []json.RawMessage `json:"news"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return done(ConnectorProbeResult{OK: false, StatusCode: resp.StatusCode, Error: "unexpected Alpaca news response"})
		}
		return done(ConnectorProbeResult{
			OK:          true,
			StatusCode:  resp.StatusCode,
			SampleCount: len(doc.News),
			Detail:      fmt.Sprintf("Alpaca Benzinga credentials verified (%d items)", len(doc.News)),
		})

	default:
		return done(ConnectorProbeResult{OK: false, Error: errors.New("unsupported connector target").Error()})
	}
}

func sanitizeProbeErr(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, sec := range secrets {
		s := strings.TrimSpace(sec)
		if len(s) >= 4 {
			msg = strings.ReplaceAll(msg, s, "[redacted]")
		}
	}
	return trimText(msg, 220)
}
