package automation

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	inboundWebhookConfigKey = "inbound_webhook_config"
	inboundWebhookSecretKey = "inbound_webhook_secret"
)

// InboundWebhookConfig stores redacted status & settings for inbound TradingView webhooks.
type InboundWebhookConfig struct {
	Enabled        bool     `json:"enabled"`
	DefaultVenue   string   `json:"defaultVenue"`
	AllowedSymbols []string `json:"allowedSymbols,omitempty"`
	HasSecret      bool     `json:"hasSecret"`
	SecretMasked   string   `json:"secretMasked,omitempty"`
	LastReceivedAt int64    `json:"lastReceivedAt,omitempty"`
	LastSummary    string   `json:"lastSummary,omitempty"`
	ReceivedCount  int64    `json:"receivedCount"`
}

// InboundWebhookInput updates inbound TradingView webhook settings.
type InboundWebhookInput struct {
	Enabled        bool     `json:"enabled"`
	DefaultVenue   string   `json:"defaultVenue,omitempty"`
	AllowedSymbols []string `json:"allowedSymbols,omitempty"`
	Secret         string   `json:"secret,omitempty"`
}

// InboundWebhookRotateResponse returns updated config plus the plaintext secret once on rotation.
type InboundWebhookRotateResponse struct {
	Config InboundWebhookConfig `json:"config"`
	Secret string               `json:"secret"`
}

// TradingViewAlert captures normalized fields parsed from an inbound TradingView alert payload.
type TradingViewAlert struct {
	TaskID      string  `json:"taskId,omitempty"`
	AlertID     string  `json:"alertId,omitempty"`
	Venue       string  `json:"venue"`
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side,omitempty"`
	Action      string  `json:"action,omitempty"`
	OrderType   string  `json:"orderType,omitempty"`
	Price       float64 `json:"price,omitempty"`
	Qty         float64 `json:"qty,omitempty"`
	NotionalUSD float64 `json:"notionalUsd,omitempty"`
	Interval    string  `json:"interval,omitempty"`
	Secret      string  `json:"-"`
	Message     string  `json:"message,omitempty"`
}

type persistedInboundWebhookConfig struct {
	Enabled        bool     `json:"enabled"`
	DefaultVenue   string   `json:"defaultVenue"`
	AllowedSymbols []string `json:"allowedSymbols,omitempty"`
	LastReceivedAt int64    `json:"lastReceivedAt,omitempty"`
	LastSummary    string   `json:"lastSummary,omitempty"`
	ReceivedCount  int64    `json:"receivedCount"`
}

func generateInboundWebhookSecret() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "fwh_" + hex.EncodeToString(raw[:]), nil
}

func normalizeTradingViewSymbol(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if idx := strings.Index(s, ":"); idx >= 0 {
		s = strings.TrimSpace(s[idx+1:])
	}
	s = strings.TrimSuffix(s, ".P")
	s = strings.TrimSuffix(s, "PERP")
	s = strings.TrimSuffix(s, "-PERP")
	s = strings.TrimSuffix(s, "-USDC")
	s = strings.TrimSuffix(s, "-USD")
	s = strings.TrimSuffix(s, "/USDC")
	s = strings.TrimSuffix(s, "/USDT")
	s = strings.TrimSuffix(s, "/USD")
	if len(s) > 4 && strings.HasSuffix(s, "USDT") {
		s = strings.TrimSuffix(s, "USDT")
	} else if len(s) > 4 && strings.HasSuffix(s, "USDC") {
		s = strings.TrimSuffix(s, "USDC")
	} else if len(s) > 3 && strings.HasSuffix(s, "USD") && !strings.HasSuffix(s, "USDT") {
		s = strings.TrimSuffix(s, "USD")
	}
	return strings.TrimSpace(s)
}

// NormalizeTradingViewSide maps TradingView order/alert side variants cleanly.
func NormalizeTradingViewSide(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "buy", "long", "enter_long", "open_long":
		return "buy"
	case "sell", "short", "enter_short", "open_short":
		return "sell"
	case "close", "exit", "flat", "close_long", "close_short":
		return "close"
	default:
		return ""
	}
}

// GetInboundWebhookConfig returns redacted inbound TradingView webhook settings.
func (s *Service) GetInboundWebhookConfig(ctx context.Context) (InboundWebhookConfig, error) {
	var cfg persistedInboundWebhookConfig
	_, _ = s.GetJSONValue(ctx, inboundWebhookConfigKey, &cfg)
	if strings.TrimSpace(cfg.DefaultVenue) == "" {
		cfg.DefaultVenue = "hyperliquid"
	}
	secret, hasSecret, _ := s.GetSealedValue(ctx, inboundWebhookSecretKey)
	return InboundWebhookConfig{
		Enabled:        cfg.Enabled,
		DefaultVenue:   cfg.DefaultVenue,
		AllowedSymbols: append([]string(nil), cfg.AllowedSymbols...),
		HasSecret:      hasSecret && secret != "",
		SecretMasked:   maskSecret(secret),
		LastReceivedAt: cfg.LastReceivedAt,
		LastSummary:    cfg.LastSummary,
		ReceivedCount:  cfg.ReceivedCount,
	}, nil
}

// SaveInboundWebhookConfig updates inbound webhook settings and auto-mints a secret when enabled without one.
func (s *Service) SaveInboundWebhookConfig(ctx context.Context, in InboundWebhookInput) (InboundWebhookConfig, error) {
	var cur persistedInboundWebhookConfig
	_, _ = s.GetJSONValue(ctx, inboundWebhookConfigKey, &cur)
	cur.Enabled = in.Enabled
	venue := strings.ToLower(strings.TrimSpace(in.DefaultVenue))
	if venue == "" {
		venue = "hyperliquid"
	}
	cur.DefaultVenue = venue
	cleanedSyms := make([]string, 0, len(in.AllowedSymbols))
	seen := map[string]bool{}
	for _, sym := range in.AllowedSymbols {
		n := normalizeTradingViewSymbol(sym)
		if n != "" && !seen[n] {
			seen[n] = true
			cleanedSyms = append(cleanedSyms, n)
		}
	}
	cur.AllowedSymbols = cleanedSyms
	if err := s.SetJSONValue(ctx, inboundWebhookConfigKey, cur); err != nil {
		return InboundWebhookConfig{}, err
	}
	if trimmed := strings.TrimSpace(in.Secret); trimmed != "" {
		if len(trimmed) < 12 || len(trimmed) > 512 {
			return InboundWebhookConfig{}, errors.New("inbound webhook secret must be 12..512 characters")
		}
		if err := s.SetSealedValue(ctx, inboundWebhookSecretKey, trimmed); err != nil {
			return InboundWebhookConfig{}, err
		}
	} else if cur.Enabled {
		if curSec, ok, _ := s.GetSealedValue(ctx, inboundWebhookSecretKey); !ok || curSec == "" {
			sec, gErr := generateInboundWebhookSecret()
			if gErr != nil {
				return InboundWebhookConfig{}, gErr
			}
			if err := s.SetSealedValue(ctx, inboundWebhookSecretKey, sec); err != nil {
				return InboundWebhookConfig{}, err
			}
		}
	}
	return s.GetInboundWebhookConfig(ctx)
}

// RotateInboundWebhookSecret mints and seals a fresh inbound webhook token, returning it once.
func (s *Service) RotateInboundWebhookSecret(ctx context.Context) (InboundWebhookRotateResponse, error) {
	sec, err := generateInboundWebhookSecret()
	if err != nil {
		return InboundWebhookRotateResponse{}, err
	}
	if err := s.SetSealedValue(ctx, inboundWebhookSecretKey, sec); err != nil {
		return InboundWebhookRotateResponse{}, err
	}
	cfg, err := s.GetInboundWebhookConfig(ctx)
	if err != nil {
		return InboundWebhookRotateResponse{}, err
	}
	return InboundWebhookRotateResponse{
		Config: cfg,
		Secret: sec,
	}, nil
}

// VerifyInboundWebhookRequest validates enabled state and constant-time secret / HMAC authentication.
func (s *Service) VerifyInboundWebhookRequest(ctx context.Context, headerSecret, sig256Header, bodySecret string, rawBody []byte) (InboundWebhookConfig, error) {
	cfg, err := s.GetInboundWebhookConfig(ctx)
	if err != nil {
		return InboundWebhookConfig{}, err
	}
	if !cfg.Enabled {
		return cfg, errors.New("inbound webhook receiver is disabled")
	}
	expected, ok, sErr := s.GetSealedValue(ctx, inboundWebhookSecretKey)
	if sErr != nil || !ok || expected == "" {
		return cfg, errors.New("inbound webhook secret is not configured")
	}
	hdr := strings.TrimSpace(headerSecret)
	bsec := strings.TrimSpace(bodySecret)
	sig := strings.TrimSpace(sig256Header)

	if hdr != "" && subtle.ConstantTimeCompare([]byte(hdr), []byte(expected)) == 1 {
		return cfg, nil
	}
	if bsec != "" && subtle.ConstantTimeCompare([]byte(bsec), []byte(expected)) == 1 {
		return cfg, nil
	}
	if sig != "" {
		expectedSig := signWebhookPayload(expected, rawBody)
		rawHex := strings.TrimPrefix(expectedSig, "sha256=")
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(sig)), []byte(strings.ToLower(expectedSig))) == 1 ||
			subtle.ConstantTimeCompare([]byte(strings.ToLower(sig)), []byte(strings.ToLower(rawHex))) == 1 {
			return cfg, nil
		}
	}
	return cfg, errors.New("invalid webhook authentication secret")
}

// RecordInboundWebhookDelivery updates persisted receive stats after validation.
func (s *Service) RecordInboundWebhookDelivery(ctx context.Context, summary string) {
	var cur persistedInboundWebhookConfig
	_, _ = s.GetJSONValue(ctx, inboundWebhookConfigKey, &cur)
	if strings.TrimSpace(cur.DefaultVenue) == "" {
		cur.DefaultVenue = "hyperliquid"
	}
	cur.LastReceivedAt = s.now().UTC().Unix()
	cur.LastSummary = strings.TrimSpace(summary)
	cur.ReceivedCount++
	_ = s.SetJSONValue(ctx, inboundWebhookConfigKey, cur)
}

// ParseTradingViewWebhookPayload parses flexible TradingView JSON alert bodies into normalized event fields.
func ParseTradingViewWebhookPayload(raw []byte, defaultVenue string) (TradingViewAlert, string, map[string]any, error) {
	var body struct {
		TaskID      string  `json:"taskId"`
		AlertID     string  `json:"alertId"`
		Venue       string  `json:"venue"`
		Exchange    string  `json:"exchange"`
		Symbol      string  `json:"symbol"`
		Ticker      string  `json:"ticker"`
		Action      string  `json:"action"`
		Side        string  `json:"side"`
		OrderType   string  `json:"orderType"`
		Price       float64 `json:"price"`
		Close       float64 `json:"close"`
		Qty         float64 `json:"qty"`
		Contracts   float64 `json:"contracts"`
		NotionalUSD float64 `json:"notionalUsd"`
		Interval    string  `json:"interval"`
		Secret      string  `json:"secret"`
		Passphrase  string  `json:"passphrase"`
		Message     string  `json:"message"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return TradingViewAlert{}, "", nil, errors.New("invalid TradingView webhook JSON")
	}
	sym := normalizeTradingViewSymbol(firstNonEmpty(body.Symbol, body.Ticker))
	if sym == "" {
		return TradingViewAlert{}, "", nil, errors.New("webhook symbol or ticker is required")
	}
	action := strings.ToLower(strings.TrimSpace(firstNonEmpty(body.Action, body.Side)))
	side := NormalizeTradingViewSide(action)
	if side == "" {
		return TradingViewAlert{}, "", nil, errors.New("webhook action or side (buy/sell/long/short/close) is required")
	}
	venue := strings.ToLower(strings.TrimSpace(body.Venue))
	if venue == "" {
		venue = strings.ToLower(strings.TrimSpace(defaultVenue))
	}
	if venue == "" {
		venue = "hyperliquid"
	}
	price := body.Price
	if price <= 0 {
		price = body.Close
	}
	qty := body.Qty
	if qty <= 0 {
		qty = body.Contracts
	}
	orderType := strings.ToLower(strings.TrimSpace(body.OrderType))
	if orderType == "" {
		orderType = "market"
	}
	secret := strings.TrimSpace(firstNonEmpty(body.Secret, body.Passphrase))
	alert := TradingViewAlert{
		TaskID:      strings.TrimSpace(body.TaskID),
		AlertID:     strings.TrimSpace(body.AlertID),
		Venue:       venue,
		Symbol:      sym,
		Side:        side,
		Action:      action,
		OrderType:   orderType,
		Price:       price,
		Qty:         qty,
		NotionalUSD: body.NotionalUSD,
		Interval:    strings.TrimSpace(body.Interval),
		Secret:      secret,
		Message:     strings.TrimSpace(body.Message),
	}
	norm := map[string]any{
		"source":     "tradingview",
		"venue":      alert.Venue,
		"symbol":     alert.Symbol,
		"side":       alert.Side,
		"signalSide": alert.Side,
		"action":     alert.Action,
		"orderType":  alert.OrderType,
	}
	if alert.AlertID != "" {
		norm["alertId"] = alert.AlertID
	}
	if alert.Price > 0 {
		norm["price"] = alert.Price
		norm["lastPrice"] = alert.Price
	}
	if alert.Qty > 0 {
		norm["qty"] = alert.Qty
	}
	if alert.NotionalUSD > 0 {
		norm["notionalUsd"] = alert.NotionalUSD
		norm["amountUsd"] = alert.NotionalUSD
	}
	if alert.Interval != "" {
		norm["interval"] = alert.Interval
	}
	if alert.Message != "" {
		norm["message"] = alert.Message
	}
	return alert, secret, norm, nil
}

// AcceptTradingView validates the request and checks recent confirmations.
// Tasks owns admission. A partial fanout must remain immediately retryable.
func (s *Service) AcceptTradingView(ctx context.Context, raw []byte, secret, signature string) (TradingViewAlert, []byte, int, error) {
	var empty TradingViewAlert
	cfg, err := s.GetInboundWebhookConfig(ctx)
	if err != nil {
		return empty, nil, 500, errors.New("inbound webhook configuration unavailable")
	}
	if !cfg.Enabled || !cfg.HasSecret {
		return empty, nil, 403, errors.New("inbound TradingView webhook is disabled")
	}
	alert, bodySecret, norm, err := ParseTradingViewWebhookPayload(raw, cfg.DefaultVenue)
	if err != nil {
		return empty, nil, 400, err
	}
	cfg, err = s.VerifyInboundWebhookRequest(ctx, secret, signature, bodySecret, raw)
	if err != nil {
		return empty, nil, 403, err
	}
	alert.Secret = ""
	allowed := len(cfg.AllowedSymbols) == 0
	for _, sym := range cfg.AllowedSymbols {
		if strings.EqualFold(strings.TrimSpace(sym), alert.Symbol) {
			allowed = true
			break
		}
	}
	if !allowed {
		return empty, nil, 403, errors.New("symbol not allowed by inbound webhook policy")
	}
	st, err := s.GetState(ctx)
	if err != nil || st.KillSwitchActive || st.Paused {
		return empty, nil, 409, errors.New("automation unavailable, paused or kill switch active")
	}
	if alert.AlertID == "" || len(alert.AlertID) > 256 {
		return empty, nil, 400, errors.New("TradingView requires a stable alert ID")
	}
	var confirmed bool
	if err = s.store.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM inbound_alerts WHERE id=? AND claimed_at>=?)", alert.AlertID, s.now().Unix()-300).Scan(&confirmed); err != nil {
		return empty, nil, 500, errors.New("cannot verify alert")
	}
	if confirmed {
		return empty, nil, 409, errors.New("duplicate alertId ignored")
	}
	payload, err := json.Marshal(norm)
	if err != nil {
		return empty, nil, 400, err
	}
	return alert, payload, 200, nil
}

// ConfirmTradingView records receipt only after durable task admission.
// A failed confirmation never rolls back a task's replay protection.
func (s *Service) ConfirmTradingView(ctx context.Context, alert TradingViewAlert) error {
	ok, err := s.claimInboundAlert(ctx, alert.AlertID)
	if err != nil || !ok {
		return errors.New("cannot confirm alert")
	}
	s.RecordInboundWebhookDelivery(ctx, fmt.Sprintf("%s %s %s", strings.ToUpper(alert.Side), alert.Symbol, alert.Venue))
	s.PublishStream(StreamEvent{Type: "inbound_webhook", Timestamp: s.now().UnixMilli()})
	return nil
}

func (s *Service) claimInboundAlert(ctx context.Context, id string) (bool, error) {
	now := s.now().Unix()
	tx, err := s.store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM inbound_alerts WHERE claimed_at<?`, now-300); err != nil {
		return false, err
	}
	r, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO inbound_alerts(id,claimed_at) VALUES(?,?)`, id, now)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 1 {
		var intact bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM inbound_alerts WHERE id=? AND claimed_at=?)", id, now).Scan(&intact); err != nil || !intact {
			return false, errors.New("alert confirmation missing")
		}
	}
	return n == 1, tx.Commit()
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
