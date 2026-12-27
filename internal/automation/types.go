package automation

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/scheduler"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

const (
	KindPrice         = "price"
	KindIndicator     = "indicator"
	KindNews          = "news"
	KindPrediction    = "prediction"
	KindCron          = "cron"
	KindFasedScript   = "fasedscript"
	KindDrawingBreach = "drawing_breach"

	CompAbove        = "above"
	CompBelow        = "below"
	CompCrossAbove   = "cross_above"
	CompCrossBelow   = "cross_below"
	CompPctChangeGTE = "pct_change_gte"

	IndRSI14       = "rsi_14"
	IndEMACross    = "ema_cross"
	IndVWAPCross   = "vwap_cross"
	IndVolumeSpike = "volume_spike"
	IndCVDDelta    = "cvd_delta"

	ActionNotify      = "notify"
	ActionAITriage    = "ai_triage"
	ActionJevTriage   = "jev_triage" // Compatibility input only, never dispatched.
	ActionAgentPrompt = "agent_prompt"
	ActionPaperAlert  = "paper_alert"

	SeverityInfo     = "info"
	SeverityWarn     = "warn"
	SeverityCritical = "critical"

	SourceMine    = "mine"
	SourceTrade   = "trade"
	SourceTasks   = "tasks"
	SourceNews    = "news"
	SourceChat    = "chat"
	SourceWallets = "wallets"
	SourceSystem  = "system"

	StyleToast      = "toast"
	StyleTicker     = "ticker"
	StylePill       = "pill"
	StyleActionCard = "action_card"
	StyleBanner     = "banner"
	StyleInbox      = "inbox"
	StyleOff        = "off"

	SoundModeAll       = "all"
	SoundModeImportant = "important"
	SoundModeMuted     = "muted"

	DismissPresetShort  = "short"
	DismissPresetNormal = "normal"
	DismissPresetLong   = "long"

	StateActionPause  = "pause"
	StateActionResume = "resume"
	StateActionKill   = "kill"
	StateActionUnkill = "unkill"

	defaultCooldownSeconds   = 300
	minCooldownSeconds       = 10
	maxCooldownSeconds       = 86400
	maxTriggers              = 64
	maxNotificationsRetained = 1000
	maxWebhookResponseBytes  = 64 << 10
)

var (
	safeIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

	validKinds = map[string]bool{
		KindPrice:         true,
		KindIndicator:     true,
		KindNews:          true,
		KindPrediction:    true,
		KindCron:          true,
		KindFasedScript:   true,
		KindDrawingBreach: true,
	}

	validComparators = map[string]bool{
		CompAbove:        true,
		CompBelow:        true,
		CompCrossAbove:   true,
		CompCrossBelow:   true,
		CompPctChangeGTE: true,
	}

	validIndicators = map[string]bool{
		IndRSI14:       true,
		IndEMACross:    true,
		IndVWAPCross:   true,
		IndVolumeSpike: true,
		IndCVDDelta:    true,
	}

	validActions = map[string]bool{
		ActionNotify:      true,
		ActionAITriage:    true,
		ActionAgentPrompt: true,
		ActionPaperAlert:  true,
	}

	validSeverities = map[string]bool{
		SeverityInfo:     true,
		SeverityWarn:     true,
		SeverityCritical: true,
	}

	validSources = map[string]bool{
		SourceMine:    true,
		SourceTrade:   true,
		SourceTasks:   true,
		SourceNews:    true,
		SourceChat:    true,
		SourceWallets: true,
		SourceSystem:  true,
	}

	validStyles = map[string]bool{
		StyleToast:      true,
		StyleTicker:     true,
		StylePill:       true,
		StyleActionCard: true,
		StyleBanner:     true,
		StyleInbox:      true,
		StyleOff:        true,
	}

	validTones = map[string]bool{
		"success": true,
		"info":    true,
		"warn":    true,
		"error":   true,
	}
)

// SecretStore exposes isolated AES-256-GCM encrypted key-value persistence shared
// with Stage 2 notification subsystems such as internal/telegram.
type SecretStore interface {
	GetSealedValue(ctx context.Context, key string) (string, bool, error)
	SetSealedValue(ctx context.Context, key, plaintext string) error
	DeleteSealedValue(ctx context.Context, key string) error
	GetJSONValue(ctx context.Context, key string, dst any) (bool, error)
	SetJSONValue(ctx context.Context, key string, src any) error
}

// TriggerCondition parameterizes when a rule evaluates to matched.
type TriggerCondition struct {
	Venue        string  `json:"venue,omitempty"`
	Symbol       string  `json:"symbol,omitempty"`
	Interval     string  `json:"interval,omitempty"`
	Indicator    string  `json:"indicator,omitempty"`
	ScriptID     string  `json:"scriptId,omitempty"`
	ScriptDigest string  `json:"scriptDigest,omitempty"`
	DrawingID    string  `json:"drawingId,omitempty"`
	Comparator   string  `json:"comparator,omitempty"`
	Threshold    float64 `json:"threshold,omitempty"`
	Category     string  `json:"category,omitempty"`
	Region       string  `json:"region,omitempty"`
	Ticker       string  `json:"ticker,omitempty"`
	Query        string  `json:"query,omitempty"`
	MinUrgency   float64 `json:"minUrgency,omitempty"`
	Sentiment    string  `json:"sentiment,omitempty"`
	MinSpreadPct float64 `json:"minSpreadPct,omitempty"`
	CronExpr     string  `json:"cronExpr,omitempty"`
}

// TriggerAction defines the read-only/paper response when a trigger fires.
type TriggerAction struct {
	Type           string `json:"type"`
	PromptTemplate string `json:"promptTemplate,omitempty"`
	SendTelegram   bool   `json:"sendTelegram,omitempty"`
	SendWebhook    bool   `json:"sendWebhook,omitempty"`
	Severity       string `json:"severity,omitempty"`
}

// Only the known alias is portable. Unknown or malformed saved actions stay disabled.
func canonicalAction(kind string) string {
	if kind == ActionJevTriage {
		return ActionAITriage
	}
	return kind
}

// Trigger describes a persistent event-driven automation rule.
type Trigger struct {
	UnsupportedAction bool             `json:"unsupportedAction,omitempty"`
	ID                string           `json:"id"`
	Name              string           `json:"name"`
	Kind              string           `json:"kind"`
	Enabled           bool             `json:"enabled"`
	OneShot           bool             `json:"oneShot,omitempty"`
	CooldownSeconds   int              `json:"cooldownSeconds"`
	Condition         TriggerCondition `json:"condition"`
	Action            TriggerAction    `json:"action"`
	LastEvaluatedAt   int64            `json:"lastEvaluatedAt,omitempty"`
	LastFiredAt       int64            `json:"lastFiredAt,omitempty"`
	LastValue         float64          `json:"lastValue,omitempty"`
	LastFingerprint   string           `json:"lastFingerprint,omitempty"`
	FireCount         int              `json:"fireCount"`
	CreatedAt         int64            `json:"createdAt"`
	UpdatedAt         int64            `json:"updatedAt"`
}

// TriggerInput creates or updates a Trigger cleanly.
type TriggerInput struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Kind            string           `json:"kind"`
	Enabled         *bool            `json:"enabled,omitempty"`
	OneShot         bool             `json:"oneShot,omitempty"`
	CooldownSeconds int              `json:"cooldownSeconds,omitempty"`
	Condition       TriggerCondition `json:"condition"`
	Action          TriggerAction    `json:"action"`
}

// Notification captures a persisted automation alert or system notice.
type Notification struct {
	ID             string  `json:"id"`
	TriggerID      string  `json:"triggerId,omitempty"`
	TriggerName    string  `json:"triggerName,omitempty"`
	Source         string  `json:"source,omitempty"`
	Category       string  `json:"category,omitempty"`
	Kind           string  `json:"kind"`
	Severity       string  `json:"severity"`
	Tone           string  `json:"tone,omitempty"`
	Sound          string  `json:"sound,omitempty"`
	EventKey       string  `json:"eventKey,omitempty"`
	Title          string  `json:"title"`
	Body           string  `json:"body"`
	Ticker         string  `json:"ticker,omitempty"`
	Venue          string  `json:"venue,omitempty"`
	TxSignature    string  `json:"txSignature,omitempty"`
	ActionRoute    string  `json:"actionRoute,omitempty"`
	ActionLabel    string  `json:"actionLabel,omitempty"`
	DedupeKey      string  `json:"dedupeKey,omitempty"`
	Urgency        float64 `json:"urgency"`
	Read           bool    `json:"read"`
	Untrusted      bool    `json:"untrusted"`
	MetadataJSON   string  `json:"metadataJson,omitempty"`
	DeliveryStatus string  `json:"deliveryStatus,omitempty"`
	CreatedAt      int64   `json:"createdAt"`
}

// NotificationFilter narrows notification queries.
type NotificationFilter struct {
	UnreadOnly bool
	Severity   string
	Source     string
	Limit      int
}

// EngineNotificationChannels controls delivery targets for one engine/service.
type EngineNotificationChannels struct {
	InApp    bool `json:"inApp"`
	Sound    bool `json:"sound"`
	OSPush   bool `json:"osPush"`
	Telegram bool `json:"telegram"`
	Webhook  bool `json:"webhook"`
}

// TaskRunEvent is the preference key for completed runs, including threshold hits.
const TaskRunEvent = "runs"

// EngineNotificationPref controls visual style, channels, and per-event filters for an engine.
type EngineNotificationPref struct {
	Enabled    bool                       `json:"enabled"`
	Style      string                     `json:"style"`
	Channels   EngineNotificationChannels `json:"channels"`
	MinUrgency float64                    `json:"minUrgency,omitempty"`
	Events     map[string]bool            `json:"events,omitempty"`
}

// NotificationPreferences configures global and per-engine Fased notifications.
type NotificationPreferences struct {
	DND                  bool                              `json:"dnd"`
	SoundMode            string                            `json:"soundMode"`
	MaxVisibleToasts     int                               `json:"maxVisibleToasts"`
	DismissPreset        string                            `json:"dismissPreset"`
	OSPushOnlyWhenHidden bool                              `json:"osPushOnlyWhenHidden"`
	Engines              map[string]EngineNotificationPref `json:"engines"`
}

// InferNotificationSource resolves a canonical notification source from an explicit source or kind.
func InferNotificationSource(source, kind string) string {
	s := strings.ToLower(strings.TrimSpace(source))
	if validSources[s] {
		return s
	}
	k := strings.ToLower(strings.TrimSpace(kind))
	switch {
	case strings.HasPrefix(k, "mine") || k == "mining" || k == "wen_mining":
		return SourceMine
	case k == "trade" || k == "desk" || k == KindPrice || k == KindIndicator || k == KindDrawingBreach || k == KindFasedScript:
		return SourceTrade
	case k == KindNews || k == KindPrediction:
		return SourceNews
	case k == "task" || k == "tasks" || k == KindCron || k == "kill_switch" || k == "approval":
		return SourceTasks
	case strings.HasPrefix(k, "wallet") || strings.HasPrefix(k, "custody") || k == "signer":
		return SourceWallets
	case k == "chat" || k == "agent":
		return SourceChat
	default:
		return SourceSystem
	}
}

// NormalizeNotificationTone resolves the semantic UI tone for a notification.
func NormalizeNotificationTone(tone, severity string) string {
	t := strings.ToLower(strings.TrimSpace(tone))
	if validTones[t] {
		return t
	}
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case SeverityCritical:
		return "error"
	case SeverityWarn:
		return "warn"
	default:
		return "info"
	}
}

// InferNotificationSound resolves a default audio cue when callers omit an explicit sound.
func InferNotificationSound(sound, severity, tone, kind, category string) string {
	s := strings.ToLower(strings.TrimSpace(sound))
	if s != "" {
		return s
	}
	sev := strings.ToLower(strings.TrimSpace(severity))
	tn := strings.ToLower(strings.TrimSpace(tone))
	k := strings.ToLower(strings.TrimSpace(kind))
	cat := strings.ToLower(strings.TrimSpace(category))
	switch {
	case sev == SeverityCritical || tn == "error" || k == "kill_switch" || cat == "liquidation" || cat == "reject" || cat == "drawdown" || cat == "risk":
		return "error"
	case k == KindPrice || k == KindDrawingBreach || k == KindIndicator || k == KindFasedScript || cat == "trigger":
		return "reveal"
	case k == "approval" || cat == "approval":
		return "closing"
	case k == "trade" || cat == "fill" || cat == "stop" || cat == "order":
		return "fill"
	case tn == "success":
		return "win"
	default:
		return "fill"
	}
}

// DefaultNotificationPreferences returns canonical defaults across all 7 Fased engines.
func DefaultNotificationPreferences() NotificationPreferences {
	return NotificationPreferences{
		DND:                  false,
		SoundMode:            SoundModeImportant,
		MaxVisibleToasts:     4,
		DismissPreset:        DismissPresetNormal,
		OSPushOnlyWhenHidden: true,
		Engines: map[string]EngineNotificationPref{
			SourceMine: {
				Enabled: true,
				Style:   StyleToast,
				Channels: EngineNotificationChannels{
					InApp: true, Sound: true, OSPush: true, Telegram: true, Webhook: false,
				},
				Events: map[string]bool{
					"fills": true, "wins": true, "reveal": true, "keeper": true, "sessions": true, "oracle": true,
				},
			},
			SourceTrade: {
				Enabled: true,
				Style:   StyleToast,
				Channels: EngineNotificationChannels{
					InApp: true, Sound: true, OSPush: true, Telegram: true, Webhook: true,
				},
				Events: map[string]bool{
					"fills": true, "stops": true, "approvals": true, "triggers": true, "cancels": true, "rejections": true, "liquidations": true, "risk": true, "drawdown": true,
				},
			},
			SourceNews: {
				Enabled:    true,
				Style:      StyleTicker,
				MinUrgency: 0.75,
				Channels: EngineNotificationChannels{
					InApp: true, Sound: false, OSPush: false, Telegram: false, Webhook: false,
				},
				Events: map[string]bool{
					"breaking": true, "watchlist": true, "predictions": false,
				},
			},
			SourceTasks: {
				Enabled: true,
				Style:   StylePill,
				Channels: EngineNotificationChannels{
					InApp: true, Sound: false, OSPush: true, Telegram: true, Webhook: true,
				},
				Events: map[string]bool{
					TaskRunEvent: false, "failures": true, "approvals": true, "kill_switch": true, "macro_guard": true, "risk": true,
				},
			},
			SourceChat: {
				Enabled: true,
				Style:   StylePill,
				Channels: EngineNotificationChannels{
					InApp: true, Sound: false, OSPush: true, Telegram: false, Webhook: false,
				},
				Events: map[string]bool{
					"completed": true, "approvals": true, "errors": true,
				},
			},
			SourceWallets: {
				Enabled: true,
				Style:   StyleToast,
				Channels: EngineNotificationChannels{
					InApp: true, Sound: true, OSPush: true, Telegram: true, Webhook: false,
				},
				Events: map[string]bool{
					"transfers": true, "signer": true, "caps": true, "rpc": true, "watch": true,
				},
			},
			SourceSystem: {
				Enabled: true,
				Style:   StylePill,
				Channels: EngineNotificationChannels{
					InApp: true, Sound: false, OSPush: false, Telegram: false, Webhook: false,
				},
				Events: map[string]bool{
					"updates": true, "connection": true, "health": true,
				},
			},
		},
	}
}

// NormalizeNotificationPreferences validates and fills missing defaults safely.
func NormalizeNotificationPreferences(in NotificationPreferences) NotificationPreferences {
	def := DefaultNotificationPreferences()
	out := NotificationPreferences{
		DND:                  in.DND,
		SoundMode:            strings.ToLower(strings.TrimSpace(in.SoundMode)),
		MaxVisibleToasts:     in.MaxVisibleToasts,
		DismissPreset:        strings.ToLower(strings.TrimSpace(in.DismissPreset)),
		OSPushOnlyWhenHidden: in.OSPushOnlyWhenHidden,
		Engines:              make(map[string]EngineNotificationPref, len(def.Engines)),
	}
	if out.SoundMode != SoundModeAll && out.SoundMode != SoundModeImportant && out.SoundMode != SoundModeMuted {
		out.SoundMode = def.SoundMode
	}
	if out.MaxVisibleToasts < 2 {
		if out.MaxVisibleToasts == 0 {
			out.MaxVisibleToasts = def.MaxVisibleToasts
		} else {
			out.MaxVisibleToasts = 2
		}
	} else if out.MaxVisibleToasts > 4 {
		out.MaxVisibleToasts = 4
	}
	if out.DismissPreset != DismissPresetShort && out.DismissPreset != DismissPresetNormal && out.DismissPreset != DismissPresetLong {
		out.DismissPreset = def.DismissPreset
	}

	for source, defEng := range def.Engines {
		rawEng, exists := in.Engines[source]
		if !exists {
			copiedEvents := make(map[string]bool, len(defEng.Events))
			for k, v := range defEng.Events {
				copiedEvents[k] = v
			}
			defEng.Events = copiedEvents
			out.Engines[source] = defEng
			continue
		}
		style := strings.ToLower(strings.TrimSpace(rawEng.Style))
		if !validStyles[style] {
			style = defEng.Style
		}
		minUrg := rawEng.MinUrgency
		if math.IsNaN(minUrg) || math.IsInf(minUrg, 0) || minUrg < 0 {
			minUrg = defEng.MinUrgency
		} else if minUrg > 1 {
			minUrg = 1
		}
		if source == SourceNews && minUrg == 0 && rawEng.MinUrgency == 0 {
			minUrg = defEng.MinUrgency
		}
		events := make(map[string]bool, len(defEng.Events))
		for k, v := range defEng.Events {
			events[k] = v
		}
		for k, v := range rawEng.Events {
			cleanKey := strings.ToLower(strings.TrimSpace(k))
			if cleanKey != "" && len(cleanKey) <= 48 {
				events[cleanKey] = v
			}
		}
		out.Engines[source] = EngineNotificationPref{
			Enabled:    rawEng.Enabled,
			Style:      style,
			Channels:   rawEng.Channels,
			MinUrgency: minUrg,
			Events:     events,
		}
	}
	return out
}

// NotificationList bundles queried notifications and live unread totals.
type NotificationList struct {
	Notifications []Notification `json:"notifications"`
	UnreadCount   int            `json:"unreadCount"`
	Total         int            `json:"total"`
}

// ControlState tracks persistent safety pause & kill-switch state.
type ControlState struct {
	Paused           bool   `json:"paused"`
	KillSwitchActive bool   `json:"killSwitchActive"`
	KillSwitchReason string `json:"killSwitchReason,omitempty"`
	UpdatedAt        int64  `json:"updatedAt"`
	UpdatedBy        string `json:"updatedBy,omitempty"`
}

// WebhookConfig stores non-secret outbound HTTPS webhook configuration.
type WebhookConfig struct {
	Enabled      bool   `json:"enabled"`
	Endpoint     string `json:"endpoint"`
	HasSecret    bool   `json:"hasSecret"`
	SecretMasked string `json:"secretMasked,omitempty"`
	LastStatus   string `json:"lastStatus,omitempty"`
	LastError    string `json:"lastError,omitempty"`
	LastSentAt   int64  `json:"lastSentAt,omitempty"`
}

// WebhookInput updates webhook delivery settings without exposing existing secrets.
type WebhookInput struct {
	Enabled     bool   `json:"enabled"`
	Endpoint    string `json:"endpoint"`
	Secret      string `json:"secret,omitempty"`
	ClearSecret bool   `json:"clearSecret,omitempty"`
}

// EvalResult reports the outcome of evaluating one trigger rule.
type EvalResult struct {
	TriggerID    string        `json:"triggerId"`
	Matched      bool          `json:"matched"`
	Fired        bool          `json:"fired"`
	Suppressed   string        `json:"suppressed,omitempty"`
	MetricValue  float64       `json:"metricValue,omitempty"`
	Summary      string        `json:"summary"`
	Notification *Notification `json:"notification,omitempty"`
}

// SweepResult summarizes one evaluation pass across enabled triggers.
type SweepResult struct {
	Evaluated int          `json:"evaluated"`
	Fired     int          `json:"fired"`
	Skipped   string       `json:"skipped,omitempty"`
	Results   []EvalResult `json:"results"`
}

// StreamEvent broadcasts automation state and notification updates over SSE.
type StreamEvent struct {
	Gap          bool          `json:"gap,omitempty"` // This subscriber lost earlier updates. Reload durable state.
	Type         string        `json:"type"`
	Timestamp    int64         `json:"timestamp"`
	Source       string        `json:"source,omitempty"`
	Trigger      *Trigger      `json:"trigger,omitempty"`
	Notification *Notification `json:"notification,omitempty"`
	State        *ControlState `json:"state,omitempty"`
	Command      string        `json:"command,omitempty"`
}

// ValidateSafeID validates a bounded identifier slug.
func ValidateSafeID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if !safeIDPattern.MatchString(id) {
		return "", fmt.Errorf("invalid identifier %q", raw)
	}
	return id, nil
}

// NormalizeTriggerInput validates and normalizes user-supplied trigger settings.
func NormalizeTriggerInput(in TriggerInput) (Trigger, error) {
	id, err := ValidateSafeID(in.ID)
	if err != nil {
		return Trigger{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 120 {
		return Trigger{}, errors.New("trigger name must be 1-120 characters")
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if !validKinds[kind] {
		return Trigger{}, fmt.Errorf("unsupported trigger kind %q", in.Kind)
	}

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	cooldown := in.CooldownSeconds
	if cooldown == 0 {
		cooldown = defaultCooldownSeconds
	}
	if cooldown < minCooldownSeconds || cooldown > maxCooldownSeconds {
		return Trigger{}, fmt.Errorf("cooldownSeconds must be between %d and %d", minCooldownSeconds, maxCooldownSeconds)
	}

	cond := in.Condition
	if math.IsNaN(cond.Threshold) || math.IsInf(cond.Threshold, 0) {
		return Trigger{}, errors.New("threshold must be finite")
	}
	if math.IsNaN(cond.MinUrgency) || math.IsInf(cond.MinUrgency, 0) {
		return Trigger{}, errors.New("minUrgency must be finite")
	}
	if math.IsNaN(cond.MinSpreadPct) || math.IsInf(cond.MinSpreadPct, 0) {
		return Trigger{}, errors.New("minSpreadPct must be finite")
	}
	if len(cond.Query) > 240 {
		return Trigger{}, errors.New("query exceeds 240 characters")
	}
	cond.Query = strings.TrimSpace(cond.Query)

	switch kind {
	case KindPrice, KindIndicator, KindDrawingBreach:
		v, vErr := marketdata.NormalizeVenue(cond.Venue)
		if vErr != nil {
			return Trigger{}, vErr
		}
		sym, sErr := marketdata.NormalizeSymbol(cond.Symbol)
		if sErr != nil {
			return Trigger{}, sErr
		}
		iv := strings.TrimSpace(cond.Interval)
		if iv == "" {
			iv = "1h"
		}
		normIV, ivErr := marketdata.NormalizeInterval(iv)
		if ivErr != nil {
			return Trigger{}, ivErr
		}
		defaultComp := CompAbove
		if kind == KindDrawingBreach {
			defaultComp = CompCrossAbove
		}
		comp := strings.ToLower(strings.TrimSpace(cond.Comparator))
		if comp == "" {
			comp = defaultComp
		}
		if !validComparators[comp] {
			return Trigger{}, fmt.Errorf("unsupported comparator %q", cond.Comparator)
		}
		switch kind {
		case KindPrice:
			if cond.Threshold <= 0 {
				return Trigger{}, errors.New("price threshold must be positive")
			}
			cond.Indicator = ""
			if strings.TrimSpace(cond.DrawingID) != "" {
				drawingID, dErr := ValidateSafeID(cond.DrawingID)
				if dErr != nil {
					return Trigger{}, errors.New("drawingId must be a valid identifier")
				}
				cond.DrawingID = drawingID
			} else {
				cond.DrawingID = ""
			}
		case KindIndicator:
			ind := strings.ToLower(strings.TrimSpace(cond.Indicator))
			if !validIndicators[ind] {
				return Trigger{}, fmt.Errorf("unsupported indicator %q", cond.Indicator)
			}
			cond.Indicator = ind
			cond.DrawingID = ""
		case KindDrawingBreach:
			if comp == CompPctChangeGTE {
				return Trigger{}, errors.New("drawing_breach does not support pct_change_gte comparator")
			}
			drawingID, dErr := ValidateSafeID(cond.DrawingID)
			if dErr != nil {
				return Trigger{}, errors.New("drawingId is required and must be a valid identifier")
			}
			cond.DrawingID = drawingID
			cond.Indicator = ""
			cond.Threshold = 0
		}
		cond.Venue = v
		cond.Symbol = sym
		cond.Interval = normIV
		cond.Comparator = comp

	case KindNews:
		cond.Category = worldintel.NormalizeCategory(cond.Category)
		cond.Region = worldintel.NormalizeRegion(cond.Region)
		cond.Ticker = worldintel.NormalizeTicker(cond.Ticker)
		if cond.MinUrgency < 0 || cond.MinUrgency > 1 {
			return Trigger{}, errors.New("minUrgency must be between 0 and 1")
		}
		if cond.Sentiment != "" {
			sent := strings.ToLower(strings.TrimSpace(cond.Sentiment))
			if sent != "bullish" && sent != "bearish" && sent != "neutral" {
				return Trigger{}, fmt.Errorf("unsupported sentiment %q", cond.Sentiment)
			}
			cond.Sentiment = sent
		}

	case KindPrediction:
		cond.Category = worldintel.NormalizeCategory(cond.Category)
		if cond.MinSpreadPct < 0 || cond.MinSpreadPct > 100 {
			return Trigger{}, errors.New("minSpreadPct must be between 0 and 100")
		}
		if cond.MinSpreadPct == 0 && cond.Query == "" && cond.Category == "" {
			cond.MinSpreadPct = 5.0
		}

	case KindCron:
		expr := strings.TrimSpace(cond.CronExpr)
		if _, cErr := scheduler.ParseCron(expr); cErr != nil {
			return Trigger{}, cErr
		}
		cond.CronExpr = expr

	case KindFasedScript:
		venueRaw := strings.TrimSpace(cond.Venue)
		if venueRaw == "" {
			venueRaw = marketdata.VenueHyperliquid
		}
		v, vErr := marketdata.NormalizeVenue(venueRaw)
		if vErr != nil {
			return Trigger{}, vErr
		}
		symRaw := strings.TrimSpace(cond.Symbol)
		if symRaw == "" {
			symRaw = "BTC"
		}
		sym, sErr := marketdata.NormalizeSymbol(symRaw)
		if sErr != nil {
			return Trigger{}, sErr
		}
		ivRaw := strings.TrimSpace(cond.Interval)
		if ivRaw == "" {
			ivRaw = "1h"
		}
		normIV, ivErr := marketdata.NormalizeInterval(ivRaw)
		if ivErr != nil {
			return Trigger{}, ivErr
		}
		sid, sidErr := ValidateSafeID(cond.ScriptID)
		if sidErr != nil {
			return Trigger{}, sidErr
		}
		cond.Venue = v
		cond.Symbol = sym
		cond.Interval = normIV
		cond.ScriptID = sid
	}

	act := in.Action
	actType := strings.ToLower(strings.TrimSpace(act.Type))
	if actType == "" {
		actType = ActionNotify
	}
	actType = canonicalAction(actType)
	if !validActions[actType] {
		return Trigger{}, fmt.Errorf("unsupported action type %q", act.Type)
	}
	if len(act.PromptTemplate) > 600 {
		return Trigger{}, errors.New("promptTemplate exceeds 600 characters")
	}
	act.Type = actType
	act.PromptTemplate = strings.TrimSpace(act.PromptTemplate)
	sev := strings.ToLower(strings.TrimSpace(act.Severity))
	if sev == "" {
		if kind == KindNews && cond.MinUrgency >= 0.75 {
			sev = SeverityWarn
		} else {
			sev = SeverityInfo
		}
	}
	if !validSeverities[sev] {
		return Trigger{}, fmt.Errorf("unsupported severity %q", act.Severity)
	}
	act.Severity = sev

	return Trigger{
		ID:              id,
		Name:            name,
		Kind:            kind,
		Enabled:         enabled,
		OneShot:         in.OneShot,
		CooldownSeconds: cooldown,
		Condition:       cond,
		Action:          act,
	}, nil
}

// ValidateWebhookEndpoint validates a strict https:// webhook endpoint URL.
func ValidateWebhookEndpoint(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("webhook endpoint URL required")
	}
	if len(trimmed) > 512 {
		return "", errors.New("webhook endpoint exceeds 512 characters")
	}
	u, err := url.Parse(trimmed)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return "", errors.New("invalid webhook URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("webhook endpoint must use https://")
	}
	if u.User != nil {
		return "", errors.New("webhook URL must not embed credentials")
	}
	return u.String(), nil
}

var (
	orderToastNoiseRe      = regexp.MustCompile(`(?i)\b(?:hyperliquid(?:_testnet)?|lighter(?:_testnet)?|solana(?:_devnet)?|binance|bybit|okx|coinbase|mainnet|testnet|devnet)\b`)
	orderToastModePrefixRe = regexp.MustCompile(`(?i)^\s*(?:paper|live)\s+`)
	orderToastMultiSpaceRe = regexp.MustCompile(`\s{2,}`)
)

// sanitizeOrderToastText removes exchange/network/source prefixes so order toast
// alerts stay focused strictly on symbol and order status/fill details.
func sanitizeOrderToastText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = orderToastNoiseRe.ReplaceAllString(s, " ")
	s = orderToastModePrefixRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "( )", "")
	s = strings.ReplaceAll(s, "()", "")
	s = strings.ReplaceAll(s, " · · ", " · ")
	s = orderToastMultiSpaceRe.ReplaceAllString(s, " ")
	s = strings.TrimLeft(s, " ·:-–—")
	s = strings.TrimRight(s, " ·-–—")
	return strings.TrimSpace(s)
}

// TradeNotice applies trading-specific display and delivery defaults.
// Preserve the complete text of safety notices.
func TradeNotice(n Notification) Notification {
	n.Source = SourceTrade
	n.Kind = "trade"
	n.Severity = strings.ToLower(strings.TrimSpace(n.Severity))
	if n.Severity == "" {
		n.Severity = SeverityInfo
	}
	n.Urgency = 0.60
	switch n.Severity {
	case SeverityCritical:
		n.Urgency = 0.98
	case SeverityWarn:
		n.Urgency = 0.80
	}
	n.Category = strings.TrimSpace(n.Category)
	if n.Category == "" {
		n.Category = "order"
	}
	n.EventKey = strings.TrimSpace(n.EventKey)
	if n.EventKey == "" {
		n.EventKey = "fills"
	}
	n.Title = strings.TrimSpace(n.Title)
	n.Body = strings.TrimSpace(n.Body)
	switch n.Category {
	case "kill_switch":
		n.Kind = "kill_switch"
	case "drawdown":
	default:
		if title := sanitizeOrderToastText(n.Title); title != "" {
			n.Title = title
		}
		n.Body = sanitizeOrderToastText(n.Body)
	}
	n.Ticker = strings.TrimSpace(n.Ticker)
	n.DedupeKey = strings.TrimSpace(n.DedupeKey)
	n.Tone = strings.TrimSpace(n.Tone)
	n.Sound = strings.TrimSpace(n.Sound)
	return n
}

// TestNotificationInput limits delivery tests to display fields.
type TestNotificationInput struct {
	Source      string `json:"source"`
	Severity    string `json:"severity"`
	Tone        string `json:"tone"`
	Sound       string `json:"sound"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Ticker      string `json:"ticker"`
	Venue       string `json:"venue"`
	ActionRoute string `json:"actionRoute"`
	ActionLabel string `json:"actionLabel"`
}

func (in TestNotificationInput) Notification() Notification {
	return Notification{
		Source: in.Source, Severity: in.Severity, Tone: in.Tone, Sound: in.Sound,
		Title: in.Title, Body: in.Body, Ticker: in.Ticker, Venue: in.Venue,
		ActionRoute: in.ActionRoute, ActionLabel: in.ActionLabel,
	}
}

// NotificationInput excludes server-assigned identity, read and delivery state.
type NotificationInput struct {
	TestNotificationInput
	Category    string  `json:"category"`
	Kind        string  `json:"kind"`
	EventKey    string  `json:"eventKey"`
	TxSignature string  `json:"txSignature"`
	DedupeKey   string  `json:"dedupeKey"`
	Urgency     float64 `json:"urgency"`
}
