package automation

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	webhookConfigKey = "webhook_config"
	webhookSecretKey = "webhook_secret"
)

type persistedWebhookConfig struct {
	Revision   string `json:"revision,omitempty"`
	Enabled    bool   `json:"enabled"`
	Endpoint   string `json:"endpoint"`
	LastStatus string `json:"lastStatus,omitempty"`
	LastError  string `json:"lastError,omitempty"`
	LastSentAt int64  `json:"lastSentAt,omitempty"`
}

// NotificationClient applies the same egress and redirect policy to webhooks
// and long-polling notification channels, including injected transports.
func NotificationClient(override http.RoundTripper, timeout, headers time.Duration) *http.Client {
	if override != nil {
		return &http.Client{
			Transport:     override,
			Timeout:       timeout,
			CheckRedirect: netguard.RefuseRedirects,
		}
	}
	return netguard.NewSafeClient(timeout, netguard.Options{
		DialTimeout:           5 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: headers,
		MaxIdleConns:          4,
	})
}

func signWebhookPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) sendNotice(ctx context.Context, cfg persistedWebhookConfig, n Notification) string {
	_, status, _ := s.sendWebhookPayload(ctx, cfg, map[string]any{
		"source":       "fased-automation",
		"notification": n,
	})
	return status
}

// SendWebhookTest dispatches (or simulates in FixtureMode) a signed test webhook event.
func (s *Service) SendWebhookTest(ctx context.Context) (WebhookConfig, error) {
	var cfg persistedWebhookConfig
	found, err := s.GetJSONValue(ctx, webhookConfigKey, &cfg)
	if err != nil || !found || strings.TrimSpace(cfg.Endpoint) == "" {
		return WebhookConfig{}, errors.New("save a webhook HTTPS URL first")
	}
	_, _, sendErr := s.sendWebhookPayload(ctx, cfg, map[string]any{
		"source":    "fased-automation",
		"event":     "fased.webhook.test",
		"timestamp": s.now().UTC().Unix(),
		"message":   "Fased webhook test delivery",
	})
	view, viewErr := s.GetWebhookConfig(ctx)
	if sendErr != nil {
		return view, sendErr
	}
	return view, viewErr
}

func (s *Service) sendWebhookPayload(ctx context.Context, cfg persistedWebhookConfig, payload any) (persistedWebhookConfig, string, error) {
	// Read the signing settings for this exact destination revision. Never hold
	// the settings lock over network I/O, including on a manual retry.
	s.webhookMu.Lock()
	var current persistedWebhookConfig
	ok, err := s.GetJSONValue(ctx, webhookConfigKey, &current)
	if err != nil || !ok || current.Revision != cfg.Revision || current.Endpoint != cfg.Endpoint || current.Enabled != cfg.Enabled {
		s.webhookMu.Unlock()
		return cfg, "webhook-destination-changed", errors.New("webhook destination changed")
	}
	secret, hasSecret, err := s.GetSealedValue(ctx, webhookSecretKey)
	s.webhookMu.Unlock()
	if err != nil {
		return cfg, "webhook-error", errors.New("webhook signing settings unavailable")
	}
	endpoint, err := ValidateWebhookEndpoint(cfg.Endpoint)
	if err != nil {
		cfg.LastStatus = "invalid-endpoint"
		cfg.LastError = err.Error()
		s.saveDeliveryResult(ctx, cfg)
		return cfg, "webhook-error", err
	}

	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		cfg.LastStatus = "fixture-delivered"
		cfg.LastError = ""
		cfg.LastSentAt = nowSec
		s.saveDeliveryResult(ctx, cfg)
		return cfg, "fixture-delivered", nil
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return cfg, "webhook-error", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payloadBytes))
	if err != nil {
		return cfg, "webhook-error", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "fased-automation/1.0")
	if hasSecret && secret != "" {
		req.Header.Set("X-Fased-Signature-256", signWebhookPayload(secret, payloadBytes))
	}

	resp, err := s.webhookClient.Do(req)
	if err != nil {
		cfg.LastStatus = "error"
		cfg.LastError = err.Error()
		cfg.LastSentAt = nowSec
		s.saveDeliveryResult(ctx, cfg)
		return cfg, "webhook-error", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxWebhookResponseBytes+1))

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		redirectErr := errors.New("webhook upstream redirect blocked")
		cfg.LastStatus = "error"
		cfg.LastError = redirectErr.Error()
		cfg.LastSentAt = nowSec
		s.saveDeliveryResult(ctx, cfg)
		return cfg, "webhook-error", redirectErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		httpErr := fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
		cfg.LastStatus = fmt.Sprintf("http-%d", resp.StatusCode)
		cfg.LastError = httpErr.Error()
		cfg.LastSentAt = nowSec
		s.saveDeliveryResult(ctx, cfg)
		if resp.StatusCode == http.StatusTooManyRequests && cfg.Revision != "" {
			return cfg, "webhook-rate-limited:" + cfg.Revision, httpErr
		}
		return cfg, "webhook-error", httpErr
	}

	cfg.LastStatus = "delivered"
	cfg.LastError = ""
	cfg.LastSentAt = nowSec
	s.saveDeliveryResult(ctx, cfg)
	return cfg, "webhook-delivered", nil
}

// A delayed response must not restore a revoked endpoint or signing settings.
func (s *Service) saveDeliveryResult(ctx context.Context, cfg persistedWebhookConfig) {
	s.webhookMu.Lock()
	defer s.webhookMu.Unlock()
	var current persistedWebhookConfig
	if ok, err := s.GetJSONValue(ctx, webhookConfigKey, &current); err == nil && ok && current.Revision == cfg.Revision && current.Endpoint == cfg.Endpoint {
		_ = s.SetJSONValue(ctx, webhookConfigKey, cfg)
	}
}

// RetryWebhook is an owner action on a previously rejected delivery, never a
// trigger replay. Keep all other channel outcomes and the original incident ID.
func (s *Service) RetryWebhook(ctx context.Context, id string) (string, error) {
	st := s.store
	st.mu.Lock()
	n, err := scanNotificationRow(st.db.QueryRowContext(ctx, "SELECT "+notificationColumnsSQL+" FROM notifications WHERE id=?", id))
	st.mu.Unlock()
	if err != nil {
		return "", err
	}
	if n.Untrusted || !s.allowedChannels(ctx, n, nil).Webhook {
		return "", errors.New("webhook delivery is not permitted")
	}
	var cfg persistedWebhookConfig
	found, err := s.GetJSONValue(ctx, webhookConfigKey, &cfg)
	if err != nil || !found || !cfg.Enabled || cfg.Revision == "" {
		return "", errors.New("webhook unavailable")
	}
	key := "webhook-rate-limited:" + cfg.Revision
	parts := strings.Split(n.DeliveryStatus, ",")
	idx := -1
	for i, p := range parts {
		if p == key {
			idx = i
		}
	}
	if idx < 0 {
		return "", errors.New("delivery not retryable or destination changed")
	}
	parts[idx] = "webhook-unknown"
	pending := strings.Join(parts, ",")
	st.mu.Lock()
	res, err := st.db.ExecContext(ctx, "UPDATE notifications SET delivery_status=? WHERE id=? AND delivery_status=?", pending, id, n.DeliveryStatus)
	st.mu.Unlock()
	if err != nil {
		return "", err
	}
	if count, err := res.RowsAffected(); err != nil || count != 1 {
		return "", errors.New("another review claimed this delivery")
	}
	n.DeliveryStatus = ""
	if ctx.Err() != nil || !s.allowedChannels(ctx, n, nil).Webhook {
		parts[idx] = "webhook-permission-changed"
	} else {
		parts[idx] = s.sendNotice(ctx, cfg, n)
	}
	if parts[idx] == key {
		parts[idx] = "webhook-rate-limited-again"
	}
	status := strings.Join(parts, ",")
	if err := st.updateNotificationDelivery(ctx, id, status); err != nil {
		return pending, err
	}
	return status, nil
}
