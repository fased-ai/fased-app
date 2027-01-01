package automation

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/permissions"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/scheduler"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

// Config parameterizes the event-driven automation and notification Service.
type Config struct {
	DataDir          string
	FixtureMode      bool
	Now              func() time.Time
	SecretSource     providersecrets.Source
	HTTPTransport    http.RoundTripper // Tests only.
	MarketReader     func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error)
	DrawingReader    func(ctx context.Context, id string) (marketdata.ChartDrawing, bool, error)
	IntelEvents      func(ctx context.Context, filter worldintel.EventFilter) ([]worldintel.IntelEvent, error)
	IntelPredictions func(ctx context.Context, filter worldintel.PredictionFilter) (worldintel.PredictionList, error)
	Scorer           func(ctx context.Context, req decision.EvaluateRequest) (decision.EvaluateResponse, error)
	ScriptReader     func(ctx context.Context, scriptID string) (string, error)

	OnAgentPrompt     func(ctx context.Context, tr Trigger, prompt string, untrusted bool)
	OnNotify          func(ctx context.Context, n Notification) string
	OnTriggersChanged func()
	RunNoticeChannels func(context.Context, string) []string
}

const notificationPrefsKey = "notification_preferences_v1"

// Service manages event-driven triggers, pause/kill-switch controls, bounded
// notifications, encrypted webhook/telegram KV storage, and live SSE broadcasts.
type Service struct {
	store             *store
	bus               *Bus
	webhookClient     *http.Client
	fixtureMode       bool
	now               func() time.Time
	cfg               Config
	webhookMu         sync.Mutex
	notifyMu          sync.RWMutex
	onNotify          func(ctx context.Context, n Notification) string
	prefsMu           sync.RWMutex
	prefsLoaded       bool
	cachedPrefs       NotificationPreferences
	promptMu          sync.RWMutex
	onAgentPrompt     func(ctx context.Context, tr Trigger, prompt string, untrusted bool)
	triggersChangedMu sync.RWMutex
	onTriggersChanged func()
	promptBudgetMu    sync.Mutex
	promptWindowHour  int64
	promptHourCount   int
	promptInFlight    bool
}

// NewService opens isolated <dataDir>/automation/automation.sqlite storage.
func NewService(cfg Config) (*Service, error) {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	st, err := openStore(cfg.DataDir, nowFn, cfg.SecretSource)
	if err != nil {
		return nil, err
	}
	return &Service{
		store:             st,
		bus:               NewBus(),
		webhookClient:     NotificationClient(cfg.HTTPTransport, 10*time.Second, 8*time.Second),
		fixtureMode:       cfg.FixtureMode,
		now:               nowFn,
		cfg:               cfg,
		onNotify:          cfg.OnNotify,
		onAgentPrompt:     cfg.OnAgentPrompt,
		onTriggersChanged: cfg.OnTriggersChanged,
	}, nil
}

// SetTriggersChangedHook registers a callback invoked whenever triggers are created, updated, deleted, or auto-disabled.
func (s *Service) SetTriggersChangedHook(fn func()) {
	s.triggersChangedMu.Lock()
	defer s.triggersChangedMu.Unlock()
	s.onTriggersChanged = fn
}

func (s *Service) notifyTriggersChanged() {
	s.triggersChangedMu.RLock()
	fn := s.onTriggersChanged
	s.triggersChangedMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// SetNotifyHook registers or updates the downstream notification delivery hook.
func (s *Service) SetNotifyHook(fn func(ctx context.Context, n Notification) string) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.onNotify = fn
}

// SetAgentPromptHook registers or updates the read-only Agent V2 prompt injection hook.
func (s *Service) SetAgentPromptHook(fn func(ctx context.Context, tr Trigger, prompt string, untrusted bool)) {
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	s.onAgentPrompt = fn
}

const maxAgentPromptsPerHour = 12

func (s *Service) acquireAgentPromptSlot() bool {
	s.promptBudgetMu.Lock()
	defer s.promptBudgetMu.Unlock()
	if s.promptInFlight {
		return false
	}
	curHour := s.now().UTC().Unix() / 3600
	if curHour != s.promptWindowHour {
		s.promptWindowHour = curHour
		s.promptHourCount = 0
	}
	if s.promptHourCount >= maxAgentPromptsPerHour {
		return false
	}
	s.promptHourCount++
	s.promptInFlight = true
	return true
}

func (s *Service) releaseAgentPromptSlot() {
	s.promptBudgetMu.Lock()
	s.promptInFlight = false
	s.promptBudgetMu.Unlock()
}

// Close closes the pub/sub bus, idle webhook connections, and isolated SQLite database cleanly.
func (s *Service) Close() error {
	if s.webhookClient != nil {
		s.webhookClient.CloseIdleConnections()
	}
	if s.bus != nil {
		s.bus.Close()
	}
	if s.store != nil {
		return s.store.close()
	}
	return nil
}

// Subscribe attaches a live automation stream listener.
func (s *Service) Subscribe() (<-chan StreamEvent, func()) {
	return s.bus.Subscribe()
}

// PublishStream broadcasts a raw StreamEvent to active subscribers.
func (s *Service) PublishStream(evt StreamEvent) {
	if evt.Timestamp == 0 {
		evt.Timestamp = s.now().UTC().UnixMilli()
	}
	s.bus.Publish(evt)
}

// GetState returns the persistent pause & kill-switch control state.
func (s *Service) GetState(ctx context.Context) (ControlState, error) {
	return s.store.getState(ctx)
}

// IsKillSwitchActive denies execution when a configured control is unreadable.
func (s *Service) IsKillSwitchActive(ctx context.Context) bool {
	state, err := s.GetState(ctx)
	return err != nil || state.KillSwitchActive
}

// SetState updates persistent pause or kill-switch state and broadcasts/alerts on kill switch.
func (s *Service) SetState(ctx context.Context, action, reason, actor string) (ControlState, error) {
	state, err := s.store.setState(ctx, action, reason, actor)
	if err != nil {
		return ControlState{}, err
	}
	nowMs := s.now().UTC().UnixMilli()
	s.bus.Publish(StreamEvent{
		Type:      "state_changed",
		Timestamp: nowMs,
		State:     &state,
	})
	if strings.EqualFold(strings.TrimSpace(action), StateActionKill) {
		ntf, rErr := s.RecordNotification(ctx, Notification{
			Source:      SourceTasks,
			Category:    "security",
			EventKey:    "kill_switch",
			Kind:        "kill_switch",
			Severity:    SeverityCritical,
			Tone:        "error",
			Sound:       "error",
			Title:       "Kill switch activated",
			Body:        fmt.Sprintf("All automated triggers paused by %s. Reason: %s", state.UpdatedBy, state.KillSwitchReason),
			ActionRoute: "tasks",
			ActionLabel: "Open Tasks",
			Urgency:     1.0,
			Untrusted:   false,
		})
		if rErr == nil && ntf.ID != "" {
			s.deliverNotification(ctx, &ntf, true, true, nil)
		}
	}
	return state, nil
}

// ListTriggers lists configured event-driven triggers.
func (s *Service) ListTriggers(ctx context.Context) ([]Trigger, error) {
	return s.store.listTriggers(ctx)
}

// PrepareTrigger computes the script revision from the actual source, never
// from a caller-supplied digest. Both preview and persistence use this path.
func PrepareTrigger(ctx context.Context, in TriggerInput, read func(context.Context, string) (string, error)) (Trigger, error) {
	tr, err := NormalizeTriggerInput(in)
	if err != nil {
		return Trigger{}, err
	}
	tr.Condition.ScriptDigest = ""
	if tr.Kind == KindFasedScript && tr.Enabled {
		if read == nil {
			return Trigger{}, errors.New("script reader unavailable")
		}
		src, err := read(ctx, tr.Condition.ScriptID)
		if err != nil {
			return Trigger{}, err
		}
		tr.Condition.ScriptDigest = fasedscript.SourceDigest(src)
	}
	return tr, nil
}

func (s *Service) SaveTrigger(ctx context.Context, in TriggerInput) (Trigger, error) {
	return s.saveTrigger(ctx, in, false)
}

// SaveReviewedTrigger rejects a source change even after the decision was claimed.
func (s *Service) SaveReviewedTrigger(ctx context.Context, in TriggerInput) (Trigger, error) {
	return s.saveTrigger(ctx, in, true)
}

func (s *Service) saveTrigger(ctx context.Context, in TriggerInput, reviewed bool) (Trigger, error) {
	tr, err := PrepareTrigger(ctx, in, s.cfg.ScriptReader)
	if err != nil {
		return Trigger{}, err
	}
	if reviewed && tr.Condition.ScriptDigest != in.Condition.ScriptDigest {
		return Trigger{}, errors.New("trigger script changed, request fresh approval")
	}
	saved, err := s.store.saveTrigger(ctx, tr)
	if err != nil {
		return Trigger{}, err
	}
	s.bus.Publish(StreamEvent{
		Type:      "trigger_updated",
		Timestamp: s.now().UTC().UnixMilli(),
		Trigger:   &saved,
	})
	s.notifyTriggersChanged()
	return saved, nil
}

// DeleteTrigger deletes a configured trigger by ID.
func (s *Service) DeleteTrigger(ctx context.Context, id string) (bool, error) {
	deleted, err := s.store.deleteTrigger(ctx, id)
	if err != nil {
		return false, err
	}
	if deleted {
		safeID, _ := ValidateSafeID(id)
		if safeID == "" {
			safeID = strings.TrimSpace(id)
		}
		s.bus.Publish(StreamEvent{
			Type:      "trigger_deleted",
			Timestamp: s.now().UTC().UnixMilli(),
			Trigger:   &Trigger{ID: safeID},
		})
		s.notifyTriggersChanged()
	}
	return deleted, nil
}

// ListNotifications returns filtered recent alerts plus unread count.
func (s *Service) ListNotifications(ctx context.Context, filter NotificationFilter) (NotificationList, error) {
	return s.store.listNotifications(ctx, filter)
}

// MarkNotificationsRead marks one or all unread notifications as read.
func (s *Service) MarkNotificationsRead(ctx context.Context, id string, all bool) (int, error) {
	return s.store.markNotificationsRead(ctx, id, all)
}

// ClearNotifications deletes persisted notifications (all or scoped to one source) and broadcasts reset.
func (s *Service) ClearNotifications(ctx context.Context, source string) (int, error) {
	deleted, err := s.store.clearNotifications(ctx, source)
	if err != nil {
		return 0, err
	}
	s.bus.Publish(StreamEvent{
		Type:      "notifications_cleared",
		Source:    strings.TrimSpace(source),
		Timestamp: s.now().UTC().UnixMilli(),
	})
	return deleted, nil
}

// GetNotificationPreferences loads normalized notification settings across all Fased engines.
func (s *Service) GetNotificationPreferences(ctx context.Context) (NotificationPreferences, error) {
	s.prefsMu.RLock()
	if s.prefsLoaded {
		cp := NormalizeNotificationPreferences(s.cachedPrefs)
		s.prefsMu.RUnlock()
		return cp, nil
	}
	s.prefsMu.RUnlock()

	var stored NotificationPreferences
	found, err := s.GetJSONValue(ctx, notificationPrefsKey, &stored)
	if err != nil {
		return DefaultNotificationPreferences(), err
	}
	norm := DefaultNotificationPreferences()
	if found {
		norm = NormalizeNotificationPreferences(stored)
	}
	s.prefsMu.Lock()
	if !s.prefsLoaded {
		s.cachedPrefs = norm
		s.prefsLoaded = true
	}
	// A concurrent save wins over a cold read. Never expose cached maps.
	cp := NormalizeNotificationPreferences(s.cachedPrefs)
	s.prefsMu.Unlock()
	return cp, nil
}

// SaveNotificationPreferences validates, seals, caches, and broadcasts notification preferences.
func (s *Service) SaveNotificationPreferences(ctx context.Context, in NotificationPreferences) (NotificationPreferences, error) {
	norm := NormalizeNotificationPreferences(in)
	s.prefsMu.Lock()
	if err := s.SetJSONValue(ctx, notificationPrefsKey, norm); err != nil {
		s.prefsMu.Unlock()
		return NotificationPreferences{}, err
	}
	s.cachedPrefs = norm
	s.prefsLoaded = true
	s.prefsMu.Unlock()
	s.bus.Publish(StreamEvent{
		Type:      "preferences_updated",
		Timestamp: s.now().UTC().UnixMilli(),
	})
	return NormalizeNotificationPreferences(norm), nil
}

// Publish a snapshot. Delivery updates the caller's status after enqueue.
func (s *Service) publishNotification(saved Notification) {
	s.bus.Publish(StreamEvent{
		Type:         "notification",
		Timestamp:    s.now().UTC().UnixMilli(),
		Notification: &saved,
	})
}

// RecordNotification persists an alert, honors engine preferences & dedupe rules, and broadcasts via stream.
func (s *Service) RecordNotification(ctx context.Context, n Notification) (Notification, error) {
	return s.recordNotification(ctx, n, true)
}

// RecoverNotification rebuilds the local inbox only. Delivery before a crash
// may have succeeded even if its acknowledgement was lost.
func (s *Service) RecoverNotification(ctx context.Context, n Notification) (Notification, error) {
	n.DeliveryStatus = "unknown"
	return s.recordNotification(ctx, n, false)
}

func (p NotificationPreferences) mutes(source, event string) bool {
	pref, ok := p.Engines[source]
	enabled, configured := pref.Events[event]
	return ok && (!pref.Enabled || pref.Style == StyleOff || (event != "" && configured && !enabled))
}

// RoutineRunsMuted is a cache-only hint for the Task outbox. An unknown
// preference must take the durable delivery path, including during startup.
func (s *Service) RoutineRunsMuted() bool {
	if s == nil || !s.prefsMu.TryRLock() {
		return false
	}
	defer s.prefsMu.RUnlock()
	return s.prefsLoaded && s.cachedPrefs.mutes(SourceTasks, TaskRunEvent)
}

func (s *Service) recordNotification(ctx context.Context, n Notification, outbound bool) (Notification, error) {
	n.Source = InferNotificationSource(n.Source, n.Kind)
	n.Tone = NormalizeNotificationTone(n.Tone, n.Severity)
	n.Sound = InferNotificationSound(n.Sound, n.Severity, n.Tone, n.Kind, n.Category)

	prefs, pErr := s.GetNotificationPreferences(ctx)
	if pErr != nil && n.Source == SourceTasks && n.Kind == "task" {
		return Notification{}, pErr
	}
	// Rules and emergency stops bypass ambient notification filters.
	if pErr == nil && strings.TrimSpace(n.TriggerID) == "" && n.Kind != "kill_switch" && prefs.mutes(n.Source, n.EventKey) {
		return Notification{}, nil
	}

	saved, deduped, err := s.store.insertNotification(ctx, n)
	if err != nil {
		return Notification{}, err
	}
	if deduped {
		return saved, nil
	}

	s.publishNotification(saved)

	if outbound && pErr == nil && saved.TriggerID == "" && saved.Kind != "kill_switch" && saved.Kind != "approval" {
		err = s.deliverNotification(ctx, &saved, true, true, nil)
	}
	return saved, err
}

// RecordTestNotification records and broadcasts an explicit user-triggered test notification
// bypassing DND/engine suppression so end-to-end delivery (WS/SSE, toast, audio, inbox, outbound) can be verified.
func (s *Service) RecordTestNotification(ctx context.Context, n Notification) (Notification, error) {
	n.Source = InferNotificationSource(n.Source, n.Kind)
	if strings.TrimSpace(n.Kind) == "" {
		n.Kind = "test"
	}
	if strings.TrimSpace(n.Category) == "" {
		n.Category = "test"
	}
	n.Title, n.Body = strings.TrimSpace(n.Title), strings.TrimSpace(n.Body)
	if n.Title == "" {
		n.Title = fmt.Sprintf("Test notification (%s)", n.Source)
	}
	if n.Body == "" {
		n.Body = "Live delivery check via notification stream, audio, and inbox."
	}
	n.Ticker, n.Venue = strings.TrimSpace(n.Ticker), strings.TrimSpace(n.Venue)
	n.ActionRoute, n.ActionLabel = strings.TrimSpace(n.ActionRoute), strings.TrimSpace(n.ActionLabel)
	if n.ActionRoute == "" {
		switch n.Source {
		case SourceTrade, SourceMine, SourceTasks, SourceNews, SourceWallets, SourceChat:
			n.ActionRoute = n.Source
		default:
			n.ActionRoute = "notifications/inbox"
		}
	}
	if n.Urgency == 0 {
		n.Urgency = 0.8
	}
	if strings.TrimSpace(n.Severity) == "" {
		n.Severity = SeverityInfo
	}
	n.Tone = NormalizeNotificationTone(n.Tone, n.Severity)
	n.Sound = InferNotificationSound(n.Sound, n.Severity, n.Tone, n.Kind, n.Category)
	n.DedupeKey = "" // Test notifications are never deduplicated.

	saved, _, err := s.store.insertNotification(ctx, n)
	if err != nil {
		return Notification{}, err
	}
	s.publishNotification(saved)
	if prefs, pErr := s.GetNotificationPreferences(ctx); pErr == nil {
		if enginePref, ok := prefs.Engines[n.Source]; ok && (enginePref.Channels.Telegram || enginePref.Channels.Webhook) {
			stillEnabled := func() bool {
				current, err := s.GetNotificationPreferences(ctx)
				return err == nil && current.Engines[saved.Source].Channels.Webhook
			}
			err = s.dispatchRecorded(ctx, &saved, enginePref.Channels.Telegram, enginePref.Channels.Webhook, stillEnabled)
		}
	}
	return saved, err
}

// NotifyApproval records a guarded approval notification and dispatches outbound Telegram alerts when enabled.
func (s *Service) NotifyApproval(ctx context.Context, title, body, metadataJSON string) (Notification, error) {
	source := SourceTasks
	actionRoute := "tasks"
	lowMeta := strings.ToLower(metadataJSON + " " + title)
	if strings.Contains(lowMeta, "desk") || strings.Contains(lowMeta, "pm approval") || strings.Contains(lowMeta, "ticket") {
		source = SourceTrade
		actionRoute = "trade/desk"
	}
	ntf, err := s.RecordNotification(ctx, Notification{
		Source:       source,
		Category:     "approval",
		EventKey:     "approvals",
		Kind:         "approval",
		Severity:     SeverityWarn,
		Tone:         "warn",
		Sound:        "closing",
		Title:        title,
		Body:         body,
		ActionRoute:  actionRoute,
		ActionLabel:  "Review",
		Urgency:      0.90,
		Untrusted:    false,
		MetadataJSON: metadataJSON,
	})
	if err != nil {
		return Notification{}, err
	}
	if ntf.ID != "" {
		err = s.deliverNotification(ctx, &ntf, true, false, nil)
	}
	return ntf, err
}

// GetWebhookConfig returns the masked outbound webhook status and settings.
func (s *Service) GetWebhookConfig(ctx context.Context) (WebhookConfig, error) {
	var cfg persistedWebhookConfig
	_, _ = s.GetJSONValue(ctx, webhookConfigKey, &cfg)
	secret, hasSecret, _ := s.GetSealedValue(ctx, webhookSecretKey)
	return WebhookConfig{
		Enabled:      cfg.Enabled,
		Endpoint:     cfg.Endpoint,
		HasSecret:    hasSecret && secret != "",
		SecretMasked: maskSecret(secret),
		LastStatus:   cfg.LastStatus,
		LastError:    cfg.LastError,
		LastSentAt:   cfg.LastSentAt,
	}, nil
}

// SaveWebhookConfig updates outbound HTTPS webhook endpoint and encrypted signing secret.
func (s *Service) SaveWebhookConfig(ctx context.Context, in WebhookInput) (WebhookConfig, error) {
	s.webhookMu.Lock()
	defer s.webhookMu.Unlock()
	if len(strings.TrimSpace(in.Secret)) > 512 {
		return WebhookConfig{}, errors.New("webhook secret exceeds 512 characters")
	}
	var cur persistedWebhookConfig
	_, _ = s.GetJSONValue(ctx, webhookConfigKey, &cur)

	endpoint := strings.TrimSpace(in.Endpoint)
	if endpoint != "" || in.Enabled {
		validated, err := ValidateWebhookEndpoint(endpoint)
		if err != nil {
			return WebhookConfig{}, err
		}
		endpoint = validated
	}
	cur.Enabled = in.Enabled
	cur.Revision = rand.Text()
	cur.Endpoint = endpoint
	if err := s.SetJSONValue(ctx, webhookConfigKey, cur); err != nil {
		return WebhookConfig{}, err
	}
	if in.ClearSecret {
		if err := s.DeleteSealedValue(ctx, webhookSecretKey); err != nil {
			return WebhookConfig{}, err
		}
	} else if trimmed := strings.TrimSpace(in.Secret); trimmed != "" {
		if len(trimmed) > 512 {
			return WebhookConfig{}, errors.New("webhook secret exceeds 512 characters")
		}
		if err := s.SetSealedValue(ctx, webhookSecretKey, trimmed); err != nil {
			return WebhookConfig{}, err
		}
	}
	return s.GetWebhookConfig(ctx)
}

// GetSealedValue retrieves an AES-256-GCM encrypted secret value.
func (s *Service) GetSealedValue(ctx context.Context, key string) (string, bool, error) {
	return s.store.getSealedValue(ctx, key)
}

// SetSealedValue seals an encrypted secret value into isolated storage.
func (s *Service) SetSealedValue(ctx context.Context, key, plaintext string) error {
	return s.store.setSealedValue(ctx, key, plaintext)
}

// DeleteSealedValue removes a stored encrypted key-value record.
func (s *Service) DeleteSealedValue(ctx context.Context, key string) error {
	return s.store.deleteSealedValue(ctx, key)
}

// GetJSONValue decodes a sealed JSON blob into dst.
func (s *Service) GetJSONValue(ctx context.Context, key string, dst any) (bool, error) {
	raw, ok, err := s.store.getSealedValue(ctx, key)
	if err != nil || !ok || raw == "" {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, err
	}
	return true, nil
}

// SetJSONValue marshals src and stores it sealed into kv_secrets.
func (s *Service) SetJSONValue(ctx context.Context, key string, src any) error {
	raw, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return s.store.setSealedValue(ctx, key, string(raw))
}

// EvaluateTrigger evaluates one rule by ID. When dryRun is true, runtime counters
// and outbound notifications are skipped; when ignoreCooldown is false, cooldown
// and identical fingerprints suppress duplicate firings.
func (s *Service) EvaluateTrigger(ctx context.Context, id string, dryRun, ignoreCooldown bool) (EvalResult, error) {
	tr, found, err := s.store.getTrigger(ctx, id)
	if err != nil {
		return EvalResult{}, err
	}
	if !found {
		return EvalResult{}, os.ErrNotExist
	}
	if tr.UnsupportedAction {
		return EvalResult{}, fmt.Errorf("unsupported action type %q", tr.Action.Type)
	}
	return s.evaluateTrigger(ctx, tr, dryRun, ignoreCooldown)
}

// EvaluateNow sweeps all enabled triggers unless paused or kill-switched.
func (s *Service) EvaluateNow(ctx context.Context) (SweepResult, error) {
	return s.EvaluateScope(ctx, SweepAll)
}

type SweepScope uint8

const (
	SweepAll SweepScope = iota + 1
	SweepMarket
	SweepIntel
)

func (scope SweepScope) includes(kind string) bool {
	switch scope {
	case SweepAll:
		return true
	case SweepMarket:
		return kind == KindPrice || kind == KindIndicator || kind == KindDrawingBreach || kind == KindFasedScript
	case SweepIntel:
		return kind == KindNews || kind == KindPrediction
	}
	return false
}

func (s *Service) ActiveFeedTargets(ctx context.Context) ([][2]string, error) {
	triggers, err := s.ListTriggers(ctx)
	if err != nil {
		return nil, err
	}
	var targets [][2]string
	for _, tr := range triggers {
		if tr.Enabled && SweepMarket.includes(tr.Kind) {
			targets = append(targets, [2]string{tr.Condition.Venue, tr.Condition.Symbol})
		}
	}
	return targets, nil
}

// IntelFeed is owned by the evaluator loop. Notifications only invalidate
// the durable query, never execute a trigger directly.
type IntelFeed struct {
	Events      <-chan worldintel.StreamEvent
	source      *worldintel.Service
	unsubscribe func()
	sequence    uint64
	closed      bool
}

func (f *IntelFeed) Close() { f.Attach(nil); f.closed = true }
func (f *IntelFeed) Attach(s *worldintel.Service) {
	if f.closed || f.source == s {
		return
	}
	if f.unsubscribe != nil {
		f.unsubscribe()
	}
	*f = IntelFeed{source: s}
	if s != nil {
		f.Events, f.unsubscribe = s.Subscribe(worldintel.StreamFilter{})
	}
}
func (f *IntelFeed) Refresh(ctx context.Context, current *worldintel.Service, ev worldintel.StreamEvent, ok bool) bool {
	if ctx.Err() != nil || f.Events == nil {
		return false
	}
	if current != f.source {
		f.Attach(current)
		return false
	}
	if !ok {
		f.Attach(nil)
		f.source = current
		return false
	}
	if ev.Delivery <= f.sequence {
		return false
	}
	missed := ev.Delivery != f.sequence+1 || ev.Gap
	f.sequence = ev.Delivery
	return missed || ev.Type == "event" && ev.Event != nil || ev.Type == "prediction" && ev.Prediction != nil
}

func (s *Service) EvaluateScope(ctx context.Context, scope SweepScope) (SweepResult, error) {
	if scope < SweepAll || scope > SweepIntel {
		return SweepResult{}, errors.New("unknown automation sweep scope")
	}
	state, err := s.store.getState(ctx)
	if err != nil {
		return SweepResult{}, err
	}
	if state.KillSwitchActive {
		return SweepResult{Skipped: "kill_switch", Results: []EvalResult{}}, nil
	}
	if state.Paused {
		return SweepResult{Skipped: "paused", Results: []EvalResult{}}, nil
	}

	triggers, err := s.store.listTriggers(ctx)
	if err != nil {
		return SweepResult{}, err
	}
	sweep := SweepResult{Results: make([]EvalResult, 0, len(triggers))}
	for _, tr := range triggers {
		if !tr.Enabled {
			continue
		}
		if !scope.includes(tr.Kind) {
			continue
		}
		res, eErr := s.evaluateTrigger(ctx, tr, false, false)
		sweep.Evaluated++
		if eErr != nil {
			sweep.Results = append(sweep.Results, EvalResult{
				TriggerID: tr.ID,
				Summary:   eErr.Error(),
			})
			continue
		}
		if res.Fired {
			sweep.Fired++
		}
		sweep.Results = append(sweep.Results, res)
	}
	return sweep, nil
}

func normalizeAlertSymbolMatch(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	for _, suffix := range []string{"-USDC", "-USD", "-PERP", "/USDC", "/USD", "USDT"} {
		if strings.HasSuffix(s, suffix) && len(s) > len(suffix) {
			s = strings.TrimSuffix(s, suffix)
			break
		}
	}
	return s
}

func venueMatchesTrigger(tickVenue, condVenue string) bool {
	tv := strings.ToLower(strings.TrimSpace(tickVenue))
	cv := strings.ToLower(strings.TrimSpace(condVenue))
	if tv == cv {
		return true
	}
	// Treat hyperliquid & hyperliquid_testnet interchangeably only when identical; exact match otherwise.
	return false
}

// EvaluateTick evaluates enabled price and horizontal drawing triggers in real time on every incoming trade tick.
func (s *Service) EvaluateTick(ctx context.Context, venue, symbol string, price float64, ts time.Time) (int, error) {
	if s == nil || s.store == nil || math.IsNaN(price) || math.IsInf(price, 0) || price <= 0 {
		return 0, nil
	}
	state, err := s.store.getState(ctx)
	if err != nil || state.KillSwitchActive || state.Paused {
		return 0, err
	}
	triggers, err := s.store.listTriggers(ctx)
	if err != nil {
		return 0, err
	}
	tickSym := normalizeAlertSymbolMatch(symbol)
	nowSec := s.now().UTC().Unix()
	if !ts.IsZero() {
		if tsSec := ts.UTC().Unix(); tsSec > 0 {
			nowSec = tsSec
		}
	}

	firedCount := 0
	for _, tr := range triggers {
		if !tr.Enabled || (tr.Kind != KindPrice && tr.Kind != KindDrawingBreach) {
			continue
		}
		if !venueMatchesTrigger(venue, tr.Condition.Venue) {
			continue
		}
		if !strings.EqualFold(tr.Condition.Symbol, symbol) && normalizeAlertSymbolMatch(tr.Condition.Symbol) != tickSym {
			continue
		}

		threshold := tr.Condition.Threshold
		titleLabel := fmt.Sprintf("Price %.4f", price)
		drawingKind := ""
		if tr.Kind == KindDrawingBreach {
			if s.cfg.DrawingReader == nil {
				continue
			}
			drawing, found, dErr := s.cfg.DrawingReader(ctx, tr.Condition.DrawingID)
			if dErr != nil || !found {
				continue
			}
			levelCur, ok := marketdata.EvaluateDrawingPrice(drawing, nowSec)
			if !ok || levelCur <= 0 {
				continue
			}
			threshold = levelCur
			drawingKind = drawing.Kind
			label := drawing.Label
			if label == "" {
				label = drawing.ID
			}
			titleLabel = label
		}
		if threshold <= 0 {
			continue
		}

		hasPrev := tr.LastEvaluatedAt > 0 && tr.LastValue > 0 && !math.IsNaN(tr.LastValue) && !math.IsInf(tr.LastValue, 0)
		prevVal := tr.LastValue
		isCrossingComp := tr.Condition.Comparator == CompCrossAbove || tr.Condition.Comparator == CompCrossBelow || tr.Condition.Comparator == CompPctChangeGTE
		if !hasPrev && isCrossingComp {
			// Seed baseline price on first live tick so the next crossing tick fires cleanly.
			s.store.observeTrigger(ctx, tr, nowSec, price)
			continue
		}
		if !hasPrev {
			prevVal = price
		}

		matched := CompareMetric(tr.Condition.Comparator, price, prevVal, threshold)
		if !matched {
			s.store.observeTrigger(ctx, tr, nowSec, price)
			continue
		}

		bucket := int64(tr.CooldownSeconds)
		if bucket < 1 {
			bucket = 1
		}
		fp := hashFingerprint(fmt.Sprintf("tick:%s:%s:%s:%s:%d", tr.Kind, tr.Condition.Venue, tr.Condition.Symbol, tr.Condition.Comparator, nowSec/bucket))
		ev := conditionEval{
			matched:     true,
			metric:      price,
			fingerprint: fp,
			ticker:      tr.Condition.Symbol,
			venue:       tr.Condition.Venue,
			urgency:     severityUrgency(tr.Action.Severity),
			untrusted:   false,
			meta: map[string]any{
				"venue":      tr.Condition.Venue,
				"symbol":     tr.Condition.Symbol,
				"comparator": tr.Condition.Comparator,
				"threshold":  threshold,
				"current":    price,
				"previous":   prevVal,
				"drawingId":  tr.Condition.DrawingID,
				"tickTs":     nowSec,
			},
		}
		if tr.Kind == KindDrawingBreach {
			ev.title = fmt.Sprintf("%s: %s %s breached %s", tr.Name, tr.Condition.Venue, tr.Condition.Symbol, titleLabel)
			ev.body = fmt.Sprintf("Live price %.4f %s %s level %.4f (prev %.4f)", price, tr.Condition.Comparator, drawingKind, threshold, prevVal)
		} else {
			ev.title = fmt.Sprintf("%s: %s %s %s", tr.Name, tr.Condition.Venue, tr.Condition.Symbol, titleLabel)
			ev.body = fmt.Sprintf("Live price %.4f %s threshold %.4f (prev %.4f)", price, tr.Condition.Comparator, threshold, prevVal)
		}

		res, fErr := s.finalizeTriggerMatch(ctx, tr, ev, false, false)
		if fErr == nil && res.Fired {
			firedCount++
		}
	}
	return firedCount, nil
}

type conditionEval struct {
	matched     bool
	metric      float64
	fingerprint string
	title       string
	body        string
	ticker      string
	venue       string
	urgency     float64
	untrusted   bool
	meta        map[string]any
}

func (s *Service) evaluateTrigger(ctx context.Context, tr Trigger, dryRun, ignoreCooldown bool) (EvalResult, error) {
	ev, err := s.evaluateCondition(ctx, tr, dryRun, ignoreCooldown)
	if err != nil {
		return EvalResult{TriggerID: tr.ID, Summary: err.Error()}, err
	}
	return s.finalizeTriggerMatch(ctx, tr, ev, dryRun, ignoreCooldown)
}

func (s *Service) finalizeTriggerMatch(ctx context.Context, tr Trigger, ev conditionEval, dryRun, ignoreCooldown bool) (EvalResult, error) {
	res := EvalResult{
		TriggerID:   tr.ID,
		Matched:     ev.matched,
		MetricValue: ev.metric,
		Summary:     ev.body,
	}
	if !ev.matched {
		res.Summary = fmt.Sprintf("%s condition not met", tr.Name)
		if !dryRun {
			s.store.observeTrigger(ctx, tr, s.now().UTC().Unix(), ev.metric)
		}
		return res, nil
	}

	nowSec := s.now().UTC().Unix()
	if dryRun {
		return res, nil
	}

	before := tr
	tr.LastEvaluatedAt = nowSec
	tr.LastValue = ev.metric

	if !ignoreCooldown {
		if tr.LastFiredAt > 0 && nowSec-tr.LastFiredAt < int64(tr.CooldownSeconds) {
			res.Suppressed = "cooldown"
			s.store.observeTrigger(ctx, before, nowSec, ev.metric)
			return res, nil
		}
		if ev.fingerprint != "" && ev.fingerprint == tr.LastFingerprint && tr.LastFiredAt > 0 {
			permanentDedup := tr.Kind == KindNews || tr.Kind == KindCron || tr.Kind == KindFasedScript
			if permanentDedup || nowSec-tr.LastFiredAt < int64(tr.CooldownSeconds)*2 {
				res.Suppressed = "duplicate"
				s.store.observeTrigger(ctx, before, nowSec, ev.metric)
				return res, nil
			}
		}
	}

	title := ev.title
	body := ev.body
	urgency := ev.urgency
	if tr.Action.Type == ActionAITriage && s.cfg.Scorer != nil {
		if !before.Enabled || !s.store.currentTrigger(ctx, before) {
			return res, errors.New("trigger changed or automation stopped")
		}
		if scoredSummary, scoredUrgency := s.scoreWithAI(ctx, title+" — "+body); scoredSummary != "" {
			body = body + "\n" + scoredSummary
			if scoredUrgency > urgency {
				urgency = scoredUrgency
			}
		}
	}
	trigSource := InferNotificationSource("", tr.Kind)
	trigRoute := "tasks"
	switch trigSource {
	case SourceNews:
		trigRoute = "news"
	case SourceTrade:
		trigRoute = "trade"
	}
	trigSound := "reveal"
	if tr.Action.Severity == SeverityCritical {
		trigSound = "error"
	}
	metaBytes, _ := json.Marshal(ev.meta)
	tr.LastFiredAt = nowSec
	tr.LastFingerprint = ev.fingerprint
	tr.FireCount++
	if tr.OneShot {
		tr.Enabled = false
	}
	ntf, err := s.store.fireTrigger(ctx, before, tr, Notification{
		TriggerID:    tr.ID,
		TriggerName:  tr.Name,
		Source:       trigSource,
		Category:     "trigger",
		EventKey:     "triggers",
		Kind:         tr.Kind,
		Severity:     tr.Action.Severity,
		Sound:        trigSound,
		Title:        title,
		Body:         body,
		Ticker:       ev.ticker,
		Venue:        ev.venue,
		ActionRoute:  trigRoute,
		ActionLabel:  "View",
		Urgency:      urgency,
		Untrusted:    ev.untrusted,
		MetadataJSON: string(metaBytes),
	})
	if err != nil {
		return res, err
	}

	s.publishNotification(ntf)
	if tr.OneShot {
		s.notifyTriggersChanged()
	}
	deliveryErr := s.deliverNotification(ctx, &ntf, tr.Action.SendTelegram, tr.Action.SendWebhook, &tr)

	if tr.Action.Type == ActionAgentPrompt || tr.Action.Type == ActionPaperAlert {
		prompt := s.buildAgentPrompt(tr, ntf)
		s.promptMu.RLock()
		promptHook := s.onAgentPrompt
		s.promptMu.RUnlock()
		if promptHook != nil && s.store.currentTrigger(ctx, tr) {
			canRun := s.acquireAgentPromptSlot()
			if canRun {
				promptCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
				promptHook(promptCtx, tr, prompt, ev.untrusted)
				cancel()
				s.releaseAgentPromptSlot()
			}
		}
	}

	s.bus.Publish(StreamEvent{
		Type:      "trigger_fired",
		Timestamp: s.now().UTC().UnixMilli(),
		Trigger:   &tr,
	})

	res.Fired = true
	res.Notification = &ntf
	return res, deliveryErr
}

// Delivery and manual retries share the same current grants. An explicit
// channel test uses dispatchOutbound directly and never resends an incident.
func (s *Service) allowedChannels(ctx context.Context, n Notification, fired *Trigger) EngineNotificationChannels {
	prefs, err := s.GetNotificationPreferences(ctx)
	p := prefs.Engines[n.Source]
	allowed, known := p.Events[n.EventKey]
	if err != nil || prefs.DND || !p.Enabled || p.Style == StyleOff || known && !allowed {
		return EngineNotificationChannels{}
	}
	c := p.Channels
	if n.Kind == "approval" {
		c.Webhook = false
	}
	runID, taskRun := strings.CutPrefix(n.DedupeKey, "task-run:")
	if n.TriggerID != "" || taskRun {
		state, err := s.store.getState(ctx)
		if err != nil || state.Paused || state.KillSwitchActive {
			return EngineNotificationChannels{}
		}
	}
	if n.TriggerID != "" {
		tr, ok, err := s.store.getTrigger(ctx, n.TriggerID)
		// Only the firing that consumed a one-shot may use its original grant.
		if err != nil || !ok || tr.UnsupportedAction || (fired == nil && !tr.Enabled) || (fired != nil && tr != *fired) {
			return EngineNotificationChannels{}
		}
		c.Telegram = c.Telegram && tr.Action.SendTelegram
		c.Webhook = c.Webhook && tr.Action.SendWebhook
	}
	if taskRun {
		var grants []string
		if s.cfg.RunNoticeChannels != nil {
			grants = s.cfg.RunNoticeChannels(ctx, runID)
		}
		c.Telegram = c.Telegram && slices.Contains(grants, "telegram")
		c.Webhook = c.Webhook && slices.Contains(grants, "webhook")
	}
	return c
}

func (s *Service) deliverNotification(ctx context.Context, n *Notification, telegram, webhook bool, fired *Trigger) error {
	if !telegram && !webhook {
		return nil
	}
	c := s.allowedChannels(ctx, *n, fired)
	stillAllowed := func() bool { return s.allowedChannels(ctx, *n, fired).Webhook }
	return s.dispatchRecorded(ctx, n, telegram && c.Telegram, webhook && c.Webhook, stillAllowed)
}

func (s *Service) dispatchRecorded(ctx context.Context, n *Notification, telegram, webhook bool, stillAllowed func() bool) error {
	if !telegram && !webhook {
		return nil
	}
	if err := s.store.claimNotificationDelivery(ctx, n.ID); err != nil {
		return err
	}
	status := s.dispatchOutbound(ctx, *n, telegram, webhook, stillAllowed)
	n.DeliveryStatus = "unknown"
	if status == "" && ctx.Err() != nil {
		return ctx.Err()
	}
	// Cancellation stops outbound work, but cannot erase its acknowledgement.
	ack, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := s.store.updateNotificationDelivery(ack, n.ID, status); err != nil {
		return err
	}
	n.DeliveryStatus = status
	return nil
}

func (s *Service) dispatchOutbound(ctx context.Context, ntf Notification, wantTelegram, wantWebhook bool, stillAllowed func() bool) string {
	var parts []string
	if ctx.Err() != nil {
		return ""
	}
	if ntf.Untrusted {
		if wantTelegram {
			parts = append(parts, "telegram:blocked-untrusted")
		}
		if wantWebhook {
			parts = append(parts, "webhook-blocked-untrusted")
		}
		return strings.Join(parts, ",")
	}
	// Pin the destination before Telegram can block or the owner can change it.
	var cfg persistedWebhookConfig
	if wantWebhook {
		ok, err := s.GetJSONValue(ctx, webhookConfigKey, &cfg)
		wantWebhook = err == nil && ok && cfg.Enabled && cfg.Endpoint != ""
	}
	permitted := func(destination bool) bool {
		return permissions.Evaluate(permissions.NotificationDelivery, permissions.Evidence{
			permissions.Activity:    permissions.Check(ctx.Err() == nil),
			permissions.Policy:      permissions.Check(!ntf.Untrusted),
			permissions.Destination: permissions.Check(destination),
		}).Effect == permissions.Allow
	}
	if permitted(wantTelegram) {
		s.notifyMu.RLock()
		hook := s.onNotify
		s.notifyMu.RUnlock()
		if hook != nil && permitted(wantTelegram) {
			if st := hook(ctx, ntf); st != "" {
				parts = append(parts, "telegram:"+st)
			}

		}
	}
	if wantWebhook && (stillAllowed == nil || !stillAllowed() || !permitted(wantWebhook)) {
		parts = append(parts, "webhook-permission-changed")
	} else if wantWebhook {
		parts = append(parts, s.sendNotice(ctx, cfg, ntf))
	}
	return strings.Join(parts, ",")
}

func (s *Service) scoreWithAI(ctx context.Context, stateText string) (string, float64) {
	req := decision.EvaluateRequest{
		State: strings.TrimSpace(stateText),
		Questions: map[string]decision.QuestionSpec{
			"urgent": {
				Type:         decision.TypeNoul,
				Instructions: "Rate immediate market urgency from 0 to 1.",
			},
			"bias": {
				Type:    decision.TypeChoice,
				Choices: []string{"bullish", "bearish", "neutral"},
			},
		},
	}
	resp, err := s.cfg.Scorer(ctx, req)
	if err != nil {
		resp, err = decision.EvaluateFallback(req, s.now())
		if err != nil {
			return "", 0
		}
	}
	var urgency float64
	if a, ok := resp.Answers["urgent"]; ok && a.Noul != nil {
		urgency = *a.Noul
	}
	bias := "neutral"
	if a, ok := resp.Answers["bias"]; ok && a.Choice != "" {
		bias = a.Choice
	}
	return fmt.Sprintf("AI Triage (%s): urgency %.2f · bias %s", resp.Provider, urgency, bias), urgency
}

func (s *Service) buildAgentPrompt(tr Trigger, ntf Notification) string {
	header := fmt.Sprintf("[AUTOMATION TRIGGER: %s (%s)]", tr.Name, tr.Kind)
	if ntf.Untrusted {
		header += " [untrusted=true — verify independently before acting]"
	}
	if tpl := strings.TrimSpace(tr.Action.PromptTemplate); tpl != "" {
		return fmt.Sprintf("%s\nAlert: %s\nDetails: %s\nInstruction: %s\nNote: Paper/analysis only; live execution stays gated off.", header, ntf.Title, ntf.Body, tpl)
	}
	return fmt.Sprintf("%s\nAlert: %s\nDetails: %s\nProvide a concise risk-first read-only assessment (paper/analysis only).", header, ntf.Title, ntf.Body)
}

func latestScriptSignal(ev fasedscript.EvalResult, idx int) string {
	if signal := ev.Strategy.SignalAt(idx); signal != "" {
		return strings.ToUpper(signal)
	}
	for _, marker := range ev.Signals {
		if idx >= 0 && idx < len(marker.Bars) && marker.Bars[idx] {
			return strings.ToUpper(strings.TrimSpace(marker.Kind))
		}
	}
	if len(ev.Strategy.Long) == 0 && len(ev.Strategy.Short) == 0 && len(ev.Strategy.ExitLong) == 0 && len(ev.Strategy.ExitShort) == 0 {
		if len(ev.Plots) > 0 && idx < len(ev.Plots[0].Values) {
			val := float64(ev.Plots[0].Values[idx])
			if !math.IsNaN(val) && !math.IsInf(val, 0) && val > 0 {
				return "SIGNAL"
			}
		}
	}
	return ""
}

func (s *Service) evaluateCondition(ctx context.Context, tr Trigger, dryRun, ignoreCooldown bool) (conditionEval, error) {
	cond := tr.Condition
	switch tr.Kind {
	case KindPrice, KindIndicator:
		if s.cfg.MarketReader == nil {
			return conditionEval{}, errors.New("market reader unavailable")
		}
		candles, err := s.cfg.MarketReader(ctx, cond.Venue, cond.Symbol, cond.Interval, 64)
		if err != nil {
			return conditionEval{}, err
		}
		if len(candles) < 2 {
			return conditionEval{}, errors.New("insufficient candle history")
		}
		latest := candles[len(candles)-1]
		prev := candles[len(candles)-2]

		var curVal, prevVal, evalVal float64
		var metricLabel string
		var ok bool
		if tr.Kind == KindPrice {
			curVal = latest.Close
			prevVal = prev.Close
			if tr.LastEvaluatedAt > 0 && tr.LastValue > 0 && !math.IsNaN(tr.LastValue) && !math.IsInf(tr.LastValue, 0) {
				prevVal = tr.LastValue
			}
			// Check intra-bar wicks (High/Low) in addition to Close so spike touches trigger cleanly.
			evalVal = curVal
			switch cond.Comparator {
			case CompAbove, CompCrossAbove:
				if latest.High > evalVal {
					evalVal = latest.High
				}
			case CompBelow, CompCrossBelow:
				if latest.Low > 0 && latest.Low < evalVal {
					evalVal = latest.Low
				}
			}
			metricLabel = fmt.Sprintf("Price %.4f", evalVal)
			ok = true
		} else {
			switch cond.Indicator {
			case IndRSI14:
				curVal, prevVal, ok = ComputeRSI14(candles)
				metricLabel = fmt.Sprintf("RSI(14) %.2f", curVal)
			case IndEMACross:
				curVal, prevVal, ok = ComputeEMACross(candles, 9, 21)
				metricLabel = fmt.Sprintf("EMA(9-21) %.4f", curVal)
			case IndVWAPCross:
				curVal, prevVal, ok = ComputeVWAPDelta(candles)
				metricLabel = fmt.Sprintf("Close-VWAP %.4f", curVal)
			case IndVolumeSpike:
				curVal, prevVal, ok = ComputeVolumeSpike(candles, 20)
				metricLabel = fmt.Sprintf("VolSpike %.2fx", curVal)
			case IndCVDDelta:
				curVal, prevVal, ok = ComputeCVDDelta(candles, 10)
				metricLabel = fmt.Sprintf("CVD %.2f", curVal)
			}
			evalVal = curVal
		}
		if !ok {
			return conditionEval{}, errors.New("insufficient data for indicator")
		}
		matched := CompareMetric(cond.Comparator, evalVal, prevVal, cond.Threshold)
		fp := hashFingerprint(fmt.Sprintf("%s:%s:%s:%s:%d", tr.Kind, cond.Venue, cond.Symbol, cond.Indicator, latest.Time))
		return conditionEval{
			matched:     matched,
			metric:      curVal,
			fingerprint: fp,
			title:       fmt.Sprintf("%s: %s %s %s", tr.Name, cond.Venue, cond.Symbol, metricLabel),
			body:        fmt.Sprintf("%s %s threshold %.4f (prev %.4f, current %.4f)", metricLabel, cond.Comparator, cond.Threshold, prevVal, evalVal),
			ticker:      cond.Symbol,
			venue:       cond.Venue,
			urgency:     severityUrgency(tr.Action.Severity),
			untrusted:   false,
			meta: map[string]any{
				"venue":      cond.Venue,
				"symbol":     cond.Symbol,
				"interval":   cond.Interval,
				"indicator":  cond.Indicator,
				"comparator": cond.Comparator,
				"threshold":  cond.Threshold,
				"current":    evalVal,
				"close":      curVal,
				"previous":   prevVal,
				"candleTime": latest.Time,
			},
		}, nil

	case KindDrawingBreach:
		if s.cfg.DrawingReader == nil {
			return conditionEval{}, errors.New("drawing reader unavailable")
		}
		if s.cfg.MarketReader == nil {
			return conditionEval{}, errors.New("market reader unavailable")
		}
		drawing, found, err := s.cfg.DrawingReader(ctx, cond.DrawingID)
		if err != nil {
			return conditionEval{}, err
		}
		if !found {
			return conditionEval{}, fmt.Errorf("chart drawing %q not found", cond.DrawingID)
		}
		if !strings.EqualFold(drawing.Venue, cond.Venue) || !strings.EqualFold(drawing.Symbol, cond.Symbol) {
			return conditionEval{}, errors.New("drawing venue/symbol mismatch")
		}
		candles, err := s.cfg.MarketReader(ctx, cond.Venue, cond.Symbol, cond.Interval, 64)
		if err != nil {
			return conditionEval{}, err
		}
		if len(candles) < 2 {
			return conditionEval{}, errors.New("insufficient candle history")
		}
		latest := candles[len(candles)-1]
		prev := candles[len(candles)-2]
		levelCur, ok1 := marketdata.EvaluateDrawingPrice(drawing, latest.Time)
		if !ok1 {
			return conditionEval{}, errors.New("drawing price unavailable at current bar")
		}
		levelPrev, ok2 := marketdata.EvaluateDrawingPrice(drawing, prev.Time)
		if !ok2 {
			levelPrev = levelCur
		}
		prevPx := prev.Close
		if tr.LastEvaluatedAt > 0 && tr.LastValue > 0 && !math.IsNaN(tr.LastValue) && !math.IsInf(tr.LastValue, 0) {
			prevPx = tr.LastValue
		}
		evalPx := latest.Close
		switch cond.Comparator {
		case CompAbove, CompCrossAbove:
			if latest.High > evalPx {
				evalPx = latest.High
			}
		case CompBelow, CompCrossBelow:
			if latest.Low > 0 && latest.Low < evalPx {
				evalPx = latest.Low
			}
		}
		matched := CompareMetric(cond.Comparator, evalPx-levelCur, prevPx-levelPrev, 0)
		fp := hashFingerprint(fmt.Sprintf("%s:%s:%s:%s:%s:%d", tr.Kind, cond.Venue, cond.Symbol, cond.DrawingID, cond.Comparator, latest.Time))
		label := drawing.Label
		if label == "" {
			label = drawing.ID
		}
		return conditionEval{
			matched:     matched,
			metric:      latest.Close,
			fingerprint: fp,
			title:       fmt.Sprintf("%s: %s %s breached %s", tr.Name, cond.Venue, cond.Symbol, label),
			body:        fmt.Sprintf("Price %.4f %s %s level %.4f (prev %.4f vs %.4f)", evalPx, cond.Comparator, drawing.Kind, levelCur, prevPx, levelPrev),
			ticker:      cond.Symbol,
			venue:       cond.Venue,
			urgency:     severityUrgency(tr.Action.Severity),
			untrusted:   false,
			meta: map[string]any{
				"venue":       cond.Venue,
				"symbol":      cond.Symbol,
				"interval":    cond.Interval,
				"drawingId":   cond.DrawingID,
				"drawingKind": drawing.Kind,
				"comparator":  cond.Comparator,
				"level":       levelCur,
				"current":     latest.Close,
				"previous":    prev.Close,
				"candleTime":  latest.Time,
			},
		}, nil

	case KindNews:
		if s.cfg.IntelEvents == nil {
			return conditionEval{}, errors.New("worldintel event reader unavailable")
		}
		events, err := s.cfg.IntelEvents(ctx, worldintel.EventFilter{
			Category:   cond.Category,
			Region:     cond.Region,
			Ticker:     cond.Ticker,
			Query:      cond.Query,
			MinUrgency: cond.MinUrgency,
			Limit:      25,
		})
		if err != nil {
			return conditionEval{}, err
		}
		var best *worldintel.IntelEvent
		for i := range events {
			ev := events[i]
			if !OriginalNewsEvent(ev) {
				continue
			}
			if tr.LastFiredAt > 0 && !dryRun && !ignoreCooldown && ev.PublishedAt > 0 && ev.PublishedAt <= tr.LastFiredAt {
				continue
			}
			if cond.Sentiment != "" && !strings.EqualFold(ev.Sentiment, cond.Sentiment) {
				continue
			}
			if best == nil || ev.Urgency > best.Urgency {
				copyEv := ev
				best = &copyEv
			}
		}
		if best == nil {
			return conditionEval{matched: false}, nil
		}
		ticker := cond.Ticker
		if ticker == "" && len(best.Tickers) > 0 {
			ticker = best.Tickers[0]
		}
		return conditionEval{
			matched:     true,
			metric:      best.Urgency,
			fingerprint: hashFingerprint("news:" + best.ID),
			title:       fmt.Sprintf("%s: %s", tr.Name, best.Title),
			body:        fmt.Sprintf("Source: %s · Region: %s · Urgency: %.2f · Sentiment: %s (untrusted)", best.SourceName, best.Region, best.Urgency, best.Sentiment),
			ticker:      ticker,
			venue:       "worldintel",
			urgency:     best.Urgency,
			untrusted:   true,
			meta: map[string]any{
				"eventId":   best.ID,
				"category":  best.Category,
				"region":    best.Region,
				"sentiment": best.Sentiment,
				"url":       best.URL,
			},
		}, nil

	case KindPrediction:
		if s.cfg.IntelPredictions == nil {
			return conditionEval{}, errors.New("worldintel prediction reader unavailable")
		}
		list, err := s.cfg.IntelPredictions(ctx, worldintel.PredictionFilter{
			Category: cond.Category,
			Query:    cond.Query,
			Limit:    50,
		})
		if err != nil {
			return conditionEval{}, err
		}
		var bestMkt *worldintel.PredictionMarket
		var bestShiftPct float64
		for i := range list.Markets {
			m := list.Markets[i]
			shiftPct := math.Abs(m.Change24h) * 100.0
			if shiftPct+1e-9 < cond.MinSpreadPct {
				continue
			}
			if bestMkt == nil || shiftPct > bestShiftPct {
				cp := m
				bestMkt = &cp
				bestShiftPct = shiftPct
			}
		}
		if bestMkt == nil {
			return conditionEval{matched: false}, nil
		}
		ticker := ""
		if len(bestMkt.Tickers) > 0 {
			ticker = bestMkt.Tickers[0]
		}
		return conditionEval{
			matched:     true,
			metric:      bestShiftPct,
			fingerprint: hashFingerprint(fmt.Sprintf("pred-shift:%s:%.1f", bestMkt.ID, math.Round(bestShiftPct*2))),
			title:       fmt.Sprintf("%s: %.1f%% Polymarket odds shift", tr.Name, bestShiftPct),
			body:        fmt.Sprintf("%s · YES %.0f%% (24h %+.1f%%)", bestMkt.Question, bestMkt.YesProb*100, bestMkt.Change24h*100),
			ticker:      ticker,
			venue:       "prediction",
			urgency:     math.Min(1.0, math.Max(0.55, bestShiftPct/25.0)),
			untrusted:   true,
			meta: map[string]any{
				"marketId":       bestMkt.ID,
				"polymarketProb": bestMkt.YesProb,
				"shiftPct":       bestShiftPct,
			},
		}, nil

	case KindCron:
		rule, err := scheduler.ParseCron(cond.CronExpr)
		if err != nil {
			return conditionEval{}, err
		}
		nowUTC := s.now().UTC()
		if !rule.Matches(nowUTC) {
			return conditionEval{matched: false}, nil
		}
		minuteBucket := nowUTC.Unix() / 60
		return conditionEval{
			matched:     true,
			metric:      float64(minuteBucket),
			fingerprint: hashFingerprint(fmt.Sprintf("cron:%s:%d", tr.ID, minuteBucket)),
			title:       fmt.Sprintf("%s (%s)", tr.Name, cond.CronExpr),
			body:        fmt.Sprintf("Scheduled cron trigger matched UTC %s", nowUTC.Format("2006-01-02 15:04")),
			venue:       "cron",
			urgency:     severityUrgency(tr.Action.Severity),
			untrusted:   false,
			meta: map[string]any{
				"cronExpr": cond.CronExpr,
				"utc":      nowUTC.Format(time.RFC3339),
			},
		}, nil

	case KindFasedScript:
		if s.cfg.MarketReader == nil {
			return conditionEval{}, errors.New("market reader unavailable")
		}
		if s.cfg.ScriptReader == nil {
			return conditionEval{}, errors.New("script reader unavailable")
		}
		asOf := s.now().Unix()
		candles, err := s.cfg.MarketReader(ctx, cond.Venue, cond.Symbol, cond.Interval, 160)
		if err != nil {
			return conditionEval{}, err
		}
		candles, err = marketdata.DecisionCandles(candles, cond.Interval, 0, asOf, 160, true)
		if err != nil {
			return conditionEval{}, err
		}
		if len(candles) < 30 {
			return conditionEval{}, errors.New("insufficient candle history for script")
		}
		src, err := s.cfg.ScriptReader(ctx, cond.ScriptID)
		if err != nil {
			return conditionEval{}, err
		}
		if cond.ScriptDigest != fasedscript.SourceDigest(src) {
			return conditionEval{}, errors.New("script changed, review and save the trigger again")
		}
		ev, err := fasedscript.EvaluateSource(ctx, cond.ScriptID, src, candles)
		if err != nil {
			return conditionEval{}, fmt.Errorf("evaluate script %q: %w", cond.ScriptID, err)
		}
		idx := len(candles) - 1
		latest := candles[idx]
		signal := latestScriptSignal(ev, idx)
		if signal == "" {
			return conditionEval{matched: false, metric: latest.Close}, nil
		}
		fp := hashFingerprint(fmt.Sprintf("fasedscript:%s:%s:%s:%s:%s:%d", cond.ScriptID, cond.Venue, cond.Symbol, cond.Interval, signal, latest.Time))
		return conditionEval{
			matched:     true,
			metric:      latest.Close,
			fingerprint: fp,
			title:       fmt.Sprintf("%s: %s %s %s (%s)", tr.Name, cond.ScriptID, cond.Symbol, cond.Interval, signal),
			body:        fmt.Sprintf("FasedScript %s fired %s on %s %s (%s) @ %.4f", cond.ScriptID, signal, cond.Venue, cond.Symbol, cond.Interval, latest.Close),
			ticker:      cond.Symbol,
			venue:       cond.Venue,
			urgency:     severityUrgency(tr.Action.Severity),
			untrusted:   false,
			meta: map[string]any{
				"scriptId":   cond.ScriptID,
				"signal":     signal,
				"candleTime": latest.Time,
				"venue":      cond.Venue,
				"symbol":     cond.Symbol,
				"interval":   cond.Interval,
			},
		}, nil

	default:
		return conditionEval{}, fmt.Errorf("unsupported trigger kind %q", tr.Kind)
	}
}

func severityUrgency(severity string) float64 {
	switch severity {
	case SeverityCritical:
		return 0.95
	case SeverityWarn:
		return 0.75
	default:
		return 0.45
	}
}

func hashFingerprint(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

// SweepSchedule keeps short bursts in one source from delaying the other.
// Only the evaluator goroutine accesses these timers.
type SweepSchedule struct{ Market, Intel sweepTimer }
type sweepTimer struct{ timer *time.Timer }

func (t *sweepTimer) Reset() {
	const delay = 500 * time.Millisecond
	if t.timer == nil {
		t.timer = time.NewTimer(delay)
	} else {
		t.timer.Reset(delay)
	}
}
func (t *sweepTimer) Ready() <-chan time.Time {
	if t.timer == nil {
		return nil
	}
	return t.timer.C
}
func (s *SweepSchedule) Stop() {
	for _, t := range []*sweepTimer{&s.Market, &s.Intel} {
		if t.timer != nil {
			t.timer.Stop()
			t.timer = nil
		}
	}
}

func (s *Service) CreateNotification(ctx context.Context, in NotificationInput) (Notification, error) {
	if strings.TrimSpace(in.Title) == "" {
		return Notification{}, errors.New("title is required")
	}
	n := in.Notification()
	n.Category, n.Kind, n.EventKey = in.Category, in.Kind, in.EventKey
	n.TxSignature, n.DedupeKey, n.Urgency = in.TxSignature, in.DedupeKey, in.Urgency
	return s.RecordNotification(ctx, n)
}

func (s *Service) PublishTelegramCommand(command string) {
	s.PublishStream(StreamEvent{Type: "telegram_command", Timestamp: s.now().UnixMilli(), Command: command})
}
