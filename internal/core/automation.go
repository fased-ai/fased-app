package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/telegram"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func (s *Store) automationService() (*automation.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.automationSvc.load(s, s.openAutomationService, s.notifyReactiveBus)
}

func (s *Store) openAutomationService(in serviceInputs) (*automation.Service, error) {
	svc, err := automation.NewService(automation.Config{
		DataDir:       in.dir,
		FixtureMode:   in.fixture,
		Now:           in.now,
		SecretSource:  s.taskSecrets,
		HTTPTransport: s.automationTransport,
		RunNoticeChannels: func(ctx context.Context, id string) []string {
			eng, err := s.tasksEngine()
			if err != nil {
				return nil
			}
			return eng.Store().RunNoticeChannels(ctx, id)
		},
		MarketReader: marketdata.HistoryReader(s.marketDataService).Standard,
		DrawingReader: func(ctx context.Context, id string) (marketdata.ChartDrawing, bool, error) {
			md, mErr := s.marketDataService()
			if mErr != nil {
				return marketdata.ChartDrawing{}, false, mErr
			}
			return md.GetDrawing(ctx, id)
		},
		IntelEvents: func(ctx context.Context, filter worldintel.EventFilter) ([]worldintel.IntelEvent, error) {
			wi, wErr := s.worldIntelService()
			if wErr != nil {
				return nil, wErr
			}
			return wi.ListEvents(ctx, filter)
		},
		IntelPredictions: func(ctx context.Context, filter worldintel.PredictionFilter) (worldintel.PredictionList, error) {
			wi, wErr := s.worldIntelService()
			if wErr != nil {
				return worldintel.PredictionList{}, wErr
			}
			return wi.ListPredictions(ctx, filter)
		},
		Scorer:        s.AI.ClassifyWithAI,
		ScriptReader:  s.workflows().ScriptSource,
		OnAgentPrompt: s.dispatchAutomationAgentPrompt,
	})
	if err != nil {
		return nil, err
	}
	svc.SetNotifyHook(func(ctx context.Context, n automation.Notification) string {
		tg, tErr := s.telegramService()
		if tErr != nil {
			return ""
		}
		return tg.SendNotification(ctx, n)
	})
	return svc, nil
}

func (s *Store) telegramService() (*telegram.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.telegramSvc.load(s, s.openTelegramService, s.notifyReactiveBus)
}

func (s *Store) openTelegramService(in serviceInputs) (*telegram.Service, error) {
	autoSvc, err := s.automationService()
	if err != nil {
		return nil, err
	}
	return telegram.NewService(telegram.Config{
		Secrets: autoSvc,
		Hooks: &telegram.Workspace{
			Automation: autoSvc, Approvals: s.History.TelegramApprovals, Accounts: s.accounts.List, InstanceID: func() string { return s.instanceID },
			Trade: func() telegram.Paper {
				if tr := s.loadedOrExistingTradeService(); tr != nil {
					return tr
				}
				return nil
			},
			Tasks: func() (telegram.TaskAccess, error) {
				e, err := s.tasksEngine()
				if err != nil {
					return telegram.TaskAccess{}, err
				}
				return telegram.TaskAccess{ListTasks: e.Store().ListTasks, ListLogs: e.Store().ListLogs, Control: e.ControlFromTelegram, Draft: e.DraftFromTelegram}, nil
			},
			LoadedTasks: func() telegram.TaskLossReader {
				if e := s.loadedTasksEngine(); e != nil {
					return e.Store()
				}
				return nil
			}, Now: in.now,
			Decide: s.Turns.ResolveTelegramApproval,
			Kill: func(ctx context.Context, reason, actor string) error {
				_, err := s.syncGlobalKill(ctx, true, reason, actor)
				return err
			},
			Positions: func(ctx context.Context, id string) ([]tradeaccounts.VenuePosition, error) {
				return tradeexec.ReadPositions(ctx, &s.hl, &s.lt, id, "")
			},
			Balance: func(ctx context.Context, id string) (tradeaccounts.VenueAccountPublic, error) {
				return tradeexec.ReadBalance(ctx, &s.hl, &s.lt, id, "")
			},
			CloseLive: func(ctx context.Context, id, symbol string) (string, error) {
				r, err := s.hl.CloseHyperliquidPosition(ctx, id, tradeexec.HyperliquidPositionActionRequest{Symbol: symbol})
				return r.VenueOrderID, err
			},
		},
		FixtureMode:   in.fixture,
		Now:           in.now,
		HTTPTransport: s.telegramTransport,
	})
}

func (s *Store) dispatchAutomationAgentPrompt(ctx context.Context, tr automation.Trigger, prompt string, untrusted bool) {
	target, err := s.History.SourceThread(ctx, "", "automation", tr.ID, "Event Automation Feed")
	if err != nil {
		return
	}
	targetID, profileID := target.ID, target.ProfileID
	// Background automation triggers (especially untrusted news/world-intel events) MUST run
	// with tools disabled so an indirect prompt injection cannot exfiltrate workspace state or
	// spam action approval cards autonomously.
	toolsOff := false
	framedPrompt := prompt
	if untrusted {
		framedPrompt = agents.WrapUntrustedContextBlock("untrusted_trigger_event", prompt)
	}
	var fallbackMsg string
	if _, pErr := providers.Resolve(ctx, s.AI, "", "", "", "", profileID); pErr == nil {
		turnCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, tErr := s.Turns.Run(turnCtx, targetID, AgentV2PromptInput{Content: framedPrompt, ToolsEnabled: &toolsOff}, nil)
		if tErr == nil {
			return
		}
		fallbackMsg = "Trigger recorded. Autonomous AI triage failed: " + providers.SanitizeDiagValue(tErr.Error(), 160)
	} else {
		fallbackMsg = "Trigger recorded. Connect an AI provider in Settings to run autonomous triage."
	}
	_, _ = s.History.AppendMessage(ctx, AgentV2Message{
		ThreadID: targetID,
		Role:     "user",
		Content:  framedPrompt,
		Status:   "completed",
	})
	_, _ = s.History.AppendMessage(ctx, AgentV2Message{
		ThreadID: targetID,
		Role:     "assistant",
		Content:  fallbackMsg,
		Status:   "completed",
	})
}

func (s *Store) notifyApprovalRequired(ctx context.Context, approvalID, title, summary string, allowTelegramButtons bool) {
	if s == nil {
		return
	}
	initialized := s.automationSvc.current.Load() != nil
	if !initialized {
		if _, err := os.Stat(filepath.Join(s.dir, "automation", "automation.sqlite")); err != nil {
			return
		}
	}
	autoSvc, err := s.automationService()
	if err != nil {
		return
	}
	_, _ = s.telegramService()
	metaBytes, _ := json.Marshal(map[string]any{
		"approvalId":           approvalID,
		"allowTelegramButtons": allowTelegramButtons,
	})
	_, _ = autoSvc.NotifyApproval(ctx, title, summary, string(metaBytes))
}

func (h *HTTPHandler) automationAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "automation", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	autoSvc, err := h.store.automationService()
	if err != nil {
		writeError(w, 500, "automation service unavailable")
		return
	}
	tgSvc, err := h.store.telegramService()
	if err != nil {
		writeError(w, 500, "telegram controller unavailable")
		return
	}

	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/automation/"), "/")
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	switch {
	case rel == "state":
		switch r.Method {
		case http.MethodGet:
			st, err := autoSvc.GetState(ctx)
			if err != nil {
				writeError(w, 500, "automation state unavailable")
				return
			}
			writeJSON(w, 200, st)
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Action string `json:"action"`
				Reason string `json:"reason"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			act := strings.ToLower(strings.TrimSpace(in.Action))
			autoCtx := ctx
			if act == automation.StateActionUnkill {
				if h.hasAnyOwnerAuth(ctx) {
					var ok bool
					autoCtx, ok = h.requireStepUpCtx(w, r, token, "unfreeze", "global")
					if !ok {
						return
					}
				}
			}
			var st automation.ControlState
			if act == automation.StateActionKill || act == automation.StateActionUnkill {
				state, stopErr := h.store.syncGlobalKill(autoCtx, act == automation.StateActionKill, in.Reason, "owner")
				if stopErr != nil {
					writeStopError(w, state, nil)
					return
				}
				st, err = autoSvc.GetState(autoCtx)
			} else {
				st, err = autoSvc.SetState(autoCtx, in.Action, in.Reason, "owner")
			}
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, st)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "triggers":
		switch r.Method {
		case http.MethodGet:
			items, err := autoSvc.ListTriggers(ctx)
			if err != nil {
				writeError(w, 500, "triggers unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"triggers": items, "count": len(items)})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in automation.TriggerInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			saved, err := autoSvc.SaveTrigger(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "triggers/") && strings.HasSuffix(rel, "/test"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "triggers/"), "/test")
		var in struct {
			DryRun bool `json:"dryRun"`
		}
		if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") && r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
		}
		res, err := autoSvc.EvaluateTrigger(ctx, id, in.DryRun, true)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "trigger not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case strings.HasPrefix(rel, "triggers/") && !strings.Contains(strings.TrimPrefix(rel, "triggers/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "triggers/")
		deleted, err := autoSvc.DeleteTrigger(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "trigger not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	case rel == "evaluate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		sweep, err := autoSvc.EvaluateNow(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, sweep)

	case rel == "notifications":
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 50, 200)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			unreadOnly := q.Get("unreadOnly") == "1" || strings.EqualFold(q.Get("unreadOnly"), "true")
			list, err := autoSvc.ListNotifications(ctx, automation.NotificationFilter{
				UnreadOnly: unreadOnly,
				Severity:   q.Get("severity"),
				Source:     q.Get("source"),
				Limit:      limit,
			})
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, list)
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Source      string  `json:"source"`
				Category    string  `json:"category"`
				Kind        string  `json:"kind"`
				Severity    string  `json:"severity"`
				Tone        string  `json:"tone"`
				Sound       string  `json:"sound"`
				EventKey    string  `json:"eventKey"`
				Title       string  `json:"title"`
				Body        string  `json:"body"`
				Ticker      string  `json:"ticker"`
				Venue       string  `json:"venue"`
				TxSignature string  `json:"txSignature"`
				ActionRoute string  `json:"actionRoute"`
				ActionLabel string  `json:"actionLabel"`
				DedupeKey   string  `json:"dedupeKey"`
				Urgency     float64 `json:"urgency"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			if strings.TrimSpace(in.Title) == "" {
				writeError(w, 400, "title is required")
				return
			}
			saved, err := autoSvc.RecordNotification(ctx, automation.Notification{
				Source:      in.Source,
				Category:    in.Category,
				Kind:        in.Kind,
				Severity:    in.Severity,
				Tone:        in.Tone,
				Sound:       in.Sound,
				EventKey:    in.EventKey,
				Title:       in.Title,
				Body:        in.Body,
				Ticker:      in.Ticker,
				Venue:       in.Venue,
				TxSignature: in.TxSignature,
				ActionRoute: in.ActionRoute,
				ActionLabel: in.ActionLabel,
				DedupeKey:   in.DedupeKey,
				Urgency:     in.Urgency,
			})
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			deleted, err := autoSvc.ClearNotifications(ctx, q.Get("source"))
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]int{"deleted": deleted})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "notifications/preferences":
		switch r.Method {
		case http.MethodGet:
			prefs, err := autoSvc.GetNotificationPreferences(ctx)
			if err != nil {
				writeError(w, 500, "notification preferences unavailable")
				return
			}
			writeJSON(w, 200, prefs)
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in automation.NotificationPreferences
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			prefs, err := autoSvc.SaveNotificationPreferences(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, prefs)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "notifications/retry-webhook":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var input struct {
			ID string `json:"id"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4096, &input) {
			return
		}
		status, err := autoSvc.RetryWebhook(ctx, input.ID)
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"deliveryStatus": status})
	case rel == "notifications/read":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			ID  string `json:"id"`
			All bool   `json:"all"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		updated, err := autoSvc.MarkNotificationsRead(ctx, in.ID, in.All)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]int{"updated": updated})

	case rel == "notifications/test":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var in struct {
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
		if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") && r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
		}
		src := automation.InferNotificationSource(in.Source, "test")
		title := strings.TrimSpace(in.Title)
		if title == "" {
			title = fmt.Sprintf("Test notification (%s)", src)
		}
		body := strings.TrimSpace(in.Body)
		if body == "" {
			body = "Live delivery check via notification stream, audio, and inbox."
		}
		actionRoute := strings.TrimSpace(in.ActionRoute)
		if actionRoute == "" {
			switch src {
			case automation.SourceTrade:
				actionRoute = "trade"
			case automation.SourceMine:
				actionRoute = "mine"
			case automation.SourceTasks:
				actionRoute = "tasks"
			case automation.SourceNews:
				actionRoute = "news"
			case automation.SourceWallets:
				actionRoute = "wallets"
			case automation.SourceChat:
				actionRoute = "chat"
			default:
				actionRoute = "notifications/inbox"
			}
		}
		saved, err := autoSvc.RecordTestNotification(ctx, automation.Notification{
			Source:      src,
			Category:    "test",
			Kind:        "test",
			Severity:    in.Severity,
			Tone:        in.Tone,
			Sound:       in.Sound,
			Title:       title,
			Body:        body,
			Ticker:      strings.TrimSpace(in.Ticker),
			Venue:       strings.TrimSpace(in.Venue),
			ActionRoute: actionRoute,
			ActionLabel: strings.TrimSpace(in.ActionLabel),
			Urgency:     0.8,
		})
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, saved)

	case rel == "webhook":
		switch r.Method {
		case http.MethodGet:
			cfg, err := autoSvc.GetWebhookConfig(ctx)
			if err != nil {
				writeError(w, 500, "webhook configuration unavailable")
				return
			}
			writeJSON(w, 200, cfg)
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in automation.WebhookInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			cfg, err := autoSvc.SaveWebhookConfig(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "webhook/test":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		cfg, err := autoSvc.SendWebhookTest(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, cfg)

	case rel == "inbound-webhook":
		switch r.Method {
		case http.MethodGet:
			cfg, err := autoSvc.GetInboundWebhookConfig(ctx)
			if err != nil {
				writeError(w, 500, "inbound webhook configuration unavailable")
				return
			}
			writeJSON(w, 200, cfg)
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in automation.InboundWebhookInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			cfg, err := autoSvc.SaveInboundWebhookConfig(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "inbound-webhook/rotate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		resp, err := autoSvc.RotateInboundWebhookSecret(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, resp)

	case rel == "telegram":
		switch r.Method {
		case http.MethodGet:
			cfg, err := tgSvc.GetConfig(ctx)
			if err != nil {
				writeError(w, 500, "telegram configuration unavailable")
				return
			}
			writeJSON(w, 200, cfg)
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in telegram.ConfigInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			cfg, err := tgSvc.SaveConfig(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "telegram/test":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		cfg, err := tgSvc.SendTest(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, cfg)

	case rel == "telegram/simulate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			ChatID int64  `json:"chatId"`
			Text   string `json:"text"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		reply, err := tgSvc.SimulateCommand(ctx, in.ChatID, in.Text)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		autoSvc.PublishStream(automation.StreamEvent{
			Type:      "telegram_command",
			Timestamp: h.store.now().UTC().UnixMilli(),
			Command:   reply.Command,
		})
		writeJSON(w, 200, reply)

	case rel == "stream":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		h.automationStreamSSE(w, r, token, autoSvc)

	default:
		writeError(w, 404, "unknown automation operation")
	}
}

func (h *HTTPHandler) handleTradingViewWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.allowRate(r, "tv-webhook", 60) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32*1024+1))
	if err != nil {
		writeError(w, 400, "failed to read webhook body")
		return
	}
	if len(raw) > 32*1024 {
		writeError(w, 413, "webhook payload too large")
		return
	}
	autoSvc, err := h.store.automationService()
	if err != nil {
		writeError(w, 500, "automation service unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	alert, normJSON, status, err := autoSvc.AcceptTradingView(ctx, raw, r.Header.Get("X-Fased-Webhook-Secret"), r.Header.Get("X-Fased-Signature-256"))
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	eng, err := h.store.tasksEngine()
	if err != nil {
		writeError(w, 500, "tasks engine unavailable")
		return
	}
	run, dispatched, err := eng.DispatchWebhook(ctx, alert.TaskID, string(normJSON))
	if alert.TaskID != "" {
		if err != nil {
			switch {
			case errors.Is(err, sql.ErrNoRows):
				writeError(w, 404, "target task not found")
			case errors.Is(err, tasks.ErrWebhookInactive):
				writeError(w, 409, err.Error())
			default:
				writeError(w, 400, err.Error())
			}
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":     true,
			"alert":  alert,
			"taskId": alert.TaskID,
			"runId":  run.ID,
			"status": run.Status,
		})
		return
	}

	writeJSON(w, 200, map[string]any{
		"ok":             true,
		"alert":          alert,
		"dispatchedRuns": dispatched,
	})
}

func (h *HTTPHandler) automationStreamSSE(w http.ResponseWriter, r *http.Request, token string, autoSvc *automation.Service) {
	streamCtx, releaseStream, ok := h.acquireSSEStream(w, r, token)
	if !ok {
		return
	}
	defer releaseStream()

	subCh, unsubscribe := autoSvc.Subscribe()
	defer unsubscribe()
	snapCtx, cancel := context.WithTimeout(streamCtx, 10*time.Second)
	st, err := autoSvc.GetState(snapCtx)
	ntfs, nErr := autoSvc.ListNotifications(snapCtx, automation.NotificationFilter{Limit: 15})
	cancel()
	if err != nil || nErr != nil {
		writeError(w, 500, "automation snapshot unavailable")
		return
	}

	serveModuleSSE(streamCtx, w, subCh, 25*time.Second, "ready", map[string]any{
		"state": st, "notifications": ntfs.Notifications, "unreadCount": ntfs.UnreadCount, "timestamp": h.store.now().UTC().UnixMilli(),
	}, func(evt automation.StreamEvent, send func(string, any) bool) bool { return send(evt.Type, evt) })
}

func toolListEventTriggers(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct{}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.automationService()
	if err != nil {
		return nil, err
	}
	st, err := svc.GetState(ctx)
	if err != nil {
		return nil, err
	}
	items, err := svc.ListTriggers(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"state":    st,
		"triggers": items,
		"count":    len(items),
	}, nil
}

func toolListNotifications(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		UnreadOnly bool   `json:"unreadOnly"`
		Severity   string `json:"severity"`
		Limit      int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.automationService()
	if err != nil {
		return nil, err
	}
	return svc.ListNotifications(ctx, automation.NotificationFilter{
		UnreadOnly: args.UnreadOnly,
		Severity:   args.Severity,
		Limit:      args.Limit,
	})
}
