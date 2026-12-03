package cloud

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

var (
	safeCloudHTTPClient         = netguard.NewSafeClient(8*time.Second, netguard.Options{})
	safeCloudLoopbackHTTPClient = netguard.NewSafeClient(8*time.Second, netguard.Options{AllowLoopback: true})
)

// NewHTTPClient returns an SSRF-hardened *http.Client for Fased Cloud calls.
// Loopback hosts are denied unless allowLoopbackForTest is explicitly true;
// redirects, proxy env overrides, and non-public/metadata IPs are always blocked.
func NewHTTPClient(allowLoopbackForTest bool) *http.Client {
	if allowLoopbackForTest {
		return safeCloudLoopbackHTTPClient
	}
	return safeCloudHTTPClient
}

const (
	maxCloudRelayRespBytes = 512 * 1024
	maxCloudErrorBodyBytes = 512
)

// formatCloudHTTPError formats an upstream HTTP failure while bounding
// untrusted response bodies so oversized error pages never bloat logs or errors.
func formatCloudHTTPError(prefix string, status int, raw []byte) error {
	msg := strings.TrimSpace(string(raw))
	msg = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, msg)
	if len(msg) > maxCloudErrorBodyBytes {
		cut := maxCloudErrorBodyBytes
		for cut > 0 && (msg[cut]&0xc0) == 0x80 {
			cut--
		}
		msg = strings.TrimSpace(msg[:cut]) + "...[truncated]"
	}
	if msg == "" {
		return fmt.Errorf("%s HTTP %d", prefix, status)
	}
	return fmt.Errorf("%s HTTP %d: %s", prefix, status, msg)
}

// RunnerAlertTarget represents a Cloud Runner wake-up alert destination (webhook or Telegram chat).
type RunnerAlertTarget struct {
	TargetID       string  `json:"targetId"`
	SubjectKey     string  `json:"subjectKey,omitempty"`
	Channel        string  `json:"channel"` // webhook | telegram
	WebhookURL     string  `json:"webhookUrl,omitempty"`
	TelegramChatID string  `json:"telegramChatId,omitempty"`
	MinNewsUrgency float64 `json:"minNewsUrgency"`
	Enabled        bool    `json:"enabled"`
	CreatedAt      int64   `json:"createdAt,omitempty"`
	UpdatedAt      int64   `json:"updatedAt,omitempty"`
}

// RunnerAlertDelivery summarizes one signed wake-up alert delivery attempt from api.fased.ai.
type RunnerAlertDelivery struct {
	DeliveryID string `json:"deliveryId"`
	TargetID   string `json:"targetId"`
	Kind       string `json:"kind"` // task_due | news_urgent | test
	TaskID     string `json:"taskId,omitempty"`
	StatusCode int    `json:"statusCode"`
	Delivered  bool   `json:"delivered"`
	Summary    string `json:"summary"`
	CreatedAt  int64  `json:"createdAt"`
}

// RunnerAlertsView holds configured alert targets and recent delivery receipts.
type RunnerAlertsView struct {
	SubjectKey      string                `json:"subjectKey"`
	IssuerPubKeyHex string                `json:"issuerPubKeyHex,omitempty"`
	TelegramReady   bool                  `json:"telegramReady"`
	Mode            string                `json:"mode,omitempty"` // remote | local_cached
	Targets         []RunnerAlertTarget   `json:"targets"`
	Deliveries      []RunnerAlertDelivery `json:"deliveries"`
}

// RunnerAlertUpsertRequest creates, updates, or deletes a Cloud Runner wake-up alert target.
type RunnerAlertUpsertRequest struct {
	EntitlementTokenID string  `json:"entitlementTokenId,omitempty"`
	TargetID           string  `json:"targetId,omitempty"`
	Channel            string  `json:"channel"`
	WebhookURL         string  `json:"webhookUrl,omitempty"`
	TelegramChatID     string  `json:"telegramChatId,omitempty"`
	MinNewsUrgency     float64 `json:"minNewsUrgency,omitempty"`
	Enabled            *bool   `json:"enabled,omitempty"`
	Delete             bool    `json:"delete,omitempty"`
}

// RunnerAlertTestResult reports the outcome of a live signed wake-up test delivery.
type RunnerAlertTestResult struct {
	Delivered  bool   `json:"delivered"`
	StatusCode int    `json:"statusCode"`
	DeliveryID string `json:"deliveryId"`
	Summary    string `json:"summary"`
}

// RunnerTickRecord normalizes a Cloud Runner Cron tick log entry.
type RunnerTickRecord struct {
	TickAt          int64  `json:"tickAt"`
	Region          string `json:"region"`
	DueTasks        int    `json:"dueTasks"`
	DispatchedTasks int    `json:"dispatchedTasks"`
	NewsRefreshed   int    `json:"newsRefreshed"`
	DurationMs      int64  `json:"durationMs"`
	Summary         string `json:"summary"`
}

// RunnerRemoteStatus summarizes live Cloud Runner worker status and recent Cron ticks.
type RunnerRemoteStatus struct {
	Status           string             `json:"status"`
	TotalSyncedTasks int                `json:"totalSyncedTasks"`
	ActiveWorkspaces int                `json:"activeWorkspaces"`
	Regions          []string           `json:"regions"`
	RecentTicks      []RunnerTickRecord `json:"recentTicks"`
}

// RunnerWakeupDueTask describes one scheduled task flagged due by api.fased.ai's Cron Runner.
type RunnerWakeupDueTask struct {
	TaskID     string `json:"taskId"`
	Name       string `json:"name"`
	GoalDomain string `json:"goalDomain"`
	Region     string `json:"region"`
}

// RunnerWakeupEnvelope is the Ed25519-signed wake-up alert payload delivered by api.fased.ai.
type RunnerWakeupEnvelope struct {
	Schema     string                `json:"schema"`
	DeliveryID string                `json:"deliveryId"`
	Kind       string                `json:"kind"` // task_due | news_urgent | test
	TaskID     string                `json:"taskId,omitempty"`
	SubjectKey string                `json:"subjectKey,omitempty"`
	SentAt     int64                 `json:"sentAt"`
	Title      string                `json:"title,omitempty"`
	Detail     string                `json:"detail,omitempty"`
	DueTasks   []RunnerWakeupDueTask `json:"dueTasks,omitempty"`
}

// RemoteHubPackage mirrors api.fased.ai /v1/hub/catalog and /v1/hub/publish JSON contracts.
type RemoteHubPackage struct {
	ID               string  `json:"id"`
	Kind             string  `json:"kind"`
	Name             string  `json:"name"`
	Version          string  `json:"version"`
	AuthorName       string  `json:"authorName,omitempty"`
	Description      string  `json:"description,omitempty"`
	Category         string  `json:"category,omitempty"`
	PriceMonthlyUSD  float64 `json:"priceMonthlyUsd,omitempty"`
	PriceMonthlyFCOD float64 `json:"priceMonthlyFcod,omitempty"`
	PlatformFeePct   int     `json:"platformFeePct,omitempty"`
	Verified4Gate    bool    `json:"verified4Gate,omitempty"`
	AuthorPubKeyHex  string  `json:"authorPubKeyHex"`
	SignatureHex     string  `json:"signatureHex"`
	Payload          string  `json:"payload"`
	PayloadSHA256    string  `json:"payloadSha256,omitempty"`
	CreatedAt        int64   `json:"createdAt,omitempty"`
}

// CanonicalRunnerAlertBytes returns the exact Ed25519 signed message for Cloud Runner wake-up alerts:
// "fased-runner-alert-v1|<deliveryId>|<timestampSec>|<sha256(body)>".
func CanonicalRunnerAlertBytes(deliveryID string, timestampSec int64, rawBody []byte) []byte {
	sum := sha256.Sum256(rawBody)
	return []byte(fmt.Sprintf(
		"fased-runner-alert-v1|%s|%d|%s",
		strings.TrimSpace(deliveryID),
		timestampSec,
		hex.EncodeToString(sum[:]),
	))
}

// SignRunnerWakeupBody signs a Cloud Runner wake-up alert envelope body with an Ed25519 private key.
func SignRunnerWakeupBody(priv ed25519.PrivateKey, deliveryID string, timestampSec int64, rawBody []byte) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("valid Ed25519 private key required")
	}
	if strings.TrimSpace(deliveryID) == "" || timestampSec <= 0 {
		return "", errors.New("deliveryId and positive timestamp required")
	}
	sig := ed25519.Sign(priv, CanonicalRunnerAlertBytes(deliveryID, timestampSec, rawBody))
	return hex.EncodeToString(sig), nil
}

// VerifyRunnerWakeupSignature validates X-Fased-Cloud-Signature-Ed25519 with a strict ±300s replay window.
func VerifyRunnerWakeupSignature(
	trustedPubKeyHex string,
	deliveryID string,
	timestampHeader string,
	rawBody []byte,
	sigHex string,
	now time.Time,
) error {
	pubHex := strings.ToLower(strings.TrimSpace(trustedPubKeyHex))
	if pubHex == "" {
		return ErrVerifierUnconfigured
	}
	pub, err := hex.DecodeString(pubHex)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return ErrVerifierUnconfigured
	}
	deliveryID = strings.TrimSpace(deliveryID)
	if deliveryID == "" || len(deliveryID) > 96 {
		return errors.New("invalid wake-up delivery id")
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(timestampHeader), 10, 64)
	if err != nil || ts <= 0 {
		return errors.New("invalid wake-up timestamp header")
	}
	if math.Abs(float64(now.UTC().Unix()-ts)) > float64(maxClockSkewSeconds) {
		return errors.New("wake-up alert timestamp outside 300s replay window")
	}
	sig, err := hex.DecodeString(strings.TrimSpace(sigHex))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("invalid Ed25519 wake-up signature encoding")
	}
	msg := CanonicalRunnerAlertBytes(deliveryID, ts, rawBody)
	if !ed25519.Verify(pub, msg, sig) {
		return errors.New("Ed25519 wake-up signature verification failed")
	}
	return nil
}

func defaultCloudHTTPClient(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return safeCloudHTTPClient
}

// FetchRunnerAlerts queries configured wake-up targets and recent deliveries from api.fased.ai.
func FetchRunnerAlerts(ctx context.Context, client *http.Client, apiBaseURL, tokenID string) (RunnerAlertsView, error) {
	c := defaultCloudHTTPClient(client)
	q := url.Values{}
	if id := strings.TrimSpace(tokenID); id != "" {
		q.Set("tokenId", id)
	}
	u := strings.TrimRight(apiBaseURL, "/") + "/v1/runner/alerts"
	if enc := q.Encode(); enc != "" {
		u += "?" + enc
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return RunnerAlertsView{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-runner")
	resp, err := c.Do(req)
	if err != nil {
		return RunnerAlertsView{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudRelayRespBytes))
	if err != nil {
		return RunnerAlertsView{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RunnerAlertsView{}, formatCloudHTTPError("cloud runner alerts", resp.StatusCode, raw)
	}
	var out RunnerAlertsView
	if err := json.Unmarshal(raw, &out); err != nil {
		return RunnerAlertsView{}, fmt.Errorf("decode runner alerts: %w", err)
	}
	if out.Targets == nil {
		out.Targets = []RunnerAlertTarget{}
	}
	if out.Deliveries == nil {
		out.Deliveries = []RunnerAlertDelivery{}
	}
	out.Mode = "remote"
	return out, nil
}

// SaveRunnerAlert creates, updates, or deletes a wake-up alert target on api.fased.ai.
func SaveRunnerAlert(ctx context.Context, client *http.Client, apiBaseURL string, payload RunnerAlertUpsertRequest) (map[string]any, error) {
	c := defaultCloudHTTPClient(client)
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(apiBaseURL, "/")+"/v1/runner/alerts", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-runner")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, formatCloudHTTPError("save runner alert", resp.StatusCode, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SendTestRunnerAlert triggers a live signed test delivery from api.fased.ai.
func SendTestRunnerAlert(ctx context.Context, client *http.Client, apiBaseURL, tokenID, targetID string) (RunnerAlertTestResult, error) {
	c := defaultCloudHTTPClient(client)
	body, err := json.Marshal(map[string]string{
		"entitlementTokenId": strings.TrimSpace(tokenID),
		"targetId":           strings.TrimSpace(targetID),
	})
	if err != nil {
		return RunnerAlertTestResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(apiBaseURL, "/")+"/v1/runner/alerts/test", bytes.NewReader(body))
	if err != nil {
		return RunnerAlertTestResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-runner")
	resp, err := c.Do(req)
	if err != nil {
		return RunnerAlertTestResult{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return RunnerAlertTestResult{}, err
	}
	var out RunnerAlertTestResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return RunnerAlertTestResult{}, formatCloudHTTPError("test runner alert", resp.StatusCode, raw)
	}
	if resp.StatusCode >= 400 && out.DeliveryID == "" {
		return RunnerAlertTestResult{}, formatCloudHTTPError("test runner alert", resp.StatusCode, raw)
	}
	return out, nil
}

// FetchRunnerStatus queries live Cloud Runner metrics and recent Cron ticks from api.fased.ai.
func FetchRunnerStatus(ctx context.Context, client *http.Client, apiBaseURL, tokenID string) (RunnerRemoteStatus, error) {
	c := defaultCloudHTTPClient(client)
	q := url.Values{}
	if id := strings.TrimSpace(tokenID); id != "" {
		q.Set("tokenId", id)
	}
	u := strings.TrimRight(apiBaseURL, "/") + "/v1/runner/status"
	if enc := q.Encode(); enc != "" {
		u += "?" + enc
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return RunnerRemoteStatus{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-runner")
	resp, err := c.Do(req)
	if err != nil {
		return RunnerRemoteStatus{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudRelayRespBytes))
	if err != nil {
		return RunnerRemoteStatus{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RunnerRemoteStatus{}, formatCloudHTTPError("runner status", resp.StatusCode, raw)
	}
	var wire struct {
		Status           string   `json:"status"`
		TotalSyncedTasks int      `json:"totalSyncedTasks"`
		ActiveWorkspaces int      `json:"activeWorkspaces"`
		Regions          []string `json:"regions"`
		RecentTicks      []struct {
			TickAt          int64  `json:"tick_at"`
			TickAtCamel     int64  `json:"tickAt"`
			Region          string `json:"region"`
			DueTasks        int    `json:"due_tasks"`
			DueTasksCamel   int    `json:"dueTasks"`
			Dispatched      int    `json:"dispatched_tasks"`
			DispatchedCamel int    `json:"dispatchedTasks"`
			NewsRefreshed   int    `json:"news_refreshed"`
			NewsCamel       int    `json:"newsRefreshed"`
			DurationMs      int64  `json:"duration_ms"`
			DurationCamel   int64  `json:"durationMs"`
			Summary         string `json:"summary"`
		} `json:"recentTicks"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return RunnerRemoteStatus{}, fmt.Errorf("decode runner status: %w", err)
	}
	ticks := make([]RunnerTickRecord, 0, len(wire.RecentTicks))
	for _, tk := range wire.RecentTicks {
		tickAt := tk.TickAt
		if tickAt == 0 {
			tickAt = tk.TickAtCamel
		}
		due := tk.DueTasks
		if due == 0 {
			due = tk.DueTasksCamel
		}
		disp := tk.Dispatched
		if disp == 0 {
			disp = tk.DispatchedCamel
		}
		news := tk.NewsRefreshed
		if news == 0 {
			news = tk.NewsCamel
		}
		dur := tk.DurationMs
		if dur == 0 {
			dur = tk.DurationCamel
		}
		ticks = append(ticks, RunnerTickRecord{
			TickAt:          tickAt,
			Region:          tk.Region,
			DueTasks:        due,
			DispatchedTasks: disp,
			NewsRefreshed:   news,
			DurationMs:      dur,
			Summary:         tk.Summary,
		})
	}
	return RunnerRemoteStatus{
		Status:           wire.Status,
		TotalSyncedTasks: wire.TotalSyncedTasks,
		ActiveWorkspaces: wire.ActiveWorkspaces,
		Regions:          wire.Regions,
		RecentTicks:      ticks,
	}, nil
}

// FetchRemoteHubCatalog pulls signed Community Hub packages from api.fased.ai/v1/hub/catalog.
func FetchRemoteHubCatalog(ctx context.Context, client *http.Client, apiBaseURL string) ([]RemoteHubPackage, error) {
	c := defaultCloudHTTPClient(client)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBaseURL, "/")+"/v1/hub/catalog", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/hub-sync")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudRelayRespBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, formatCloudHTTPError("remote hub catalog", resp.StatusCode, raw)
	}
	var parsed struct {
		Packages []RemoteHubPackage `json:"packages"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode remote hub catalog: %w", err)
	}
	return parsed.Packages, nil
}

// PublishRemoteHubPackage pushes an Ed25519-signed non-custodial package to api.fased.ai/v1/hub/publish.
func PublishRemoteHubPackage(ctx context.Context, client *http.Client, apiBaseURL string, pkg RemoteHubPackage) error {
	c := defaultCloudHTTPClient(client)
	body, err := json.Marshal(pkg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(apiBaseURL, "/")+"/v1/hub/publish", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/hub-sync")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return formatCloudHTTPError("remote hub publish", resp.StatusCode, raw)
	}
	return nil
}
