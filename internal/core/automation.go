package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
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
			return eng.RunNoticeChannels(ctx, id)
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
		Scorer:       s.AI.ClassifyWithAI,
		ScriptReader: s.workflows().ScriptSource,
		OnAgentPrompt: func(ctx context.Context, tr automation.Trigger, prompt string, untrusted bool) {
			_ = s.Turns.RunTrigger(ctx, tr.ID, prompt, untrusted)
		},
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
				return telegram.TaskAccess{ListTasks: e.ListTasks, ListLogs: e.ListLogs, Control: e.ControlFromTelegram, Draft: e.DraftFromTelegram}, nil
			},
			LoadedTasks: func() telegram.TaskLossReader {
				if e := s.loadedTasksEngine(); e != nil {
					return e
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
				r, err := s.hl.CloseDraft(ctx, tradeexec.PositionCloseDraft{AccountID: id, Symbol: symbol})
				return r.VenueOrderID, err
			},
		},
		FixtureMode:   in.fixture,
		Now:           in.now,
		HTTPTransport: s.telegramTransport,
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
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/automation/"), "/")
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	mutate := func(method string, jsonBody bool) bool {
		return httpapi.RequireMethod(w, r, method) && h.v2Mutation(w, r, token, jsonBody)
	}
	input := func(dst any) bool {
		return h.v2Mutation(w, r, token, true) && httpapi.DecodeStrictJSON(w, r, 64*1024, dst)
	}
	optional := func(dst any) bool {
		return r.ContentLength == 0 || !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") || httpapi.DecodeStrictJSON(w, r, 64*1024, dst)
	}
	result := func(value any, err error) {
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, value)
	}
	read := func(value any, err error, msg string) {
		if err != nil {
			writeError(w, 500, msg)
			return
		}
		writeJSON(w, 200, value)
	}
	path, trigger := strings.CutPrefix(rel, "triggers/")
	id, op, _ := strings.Cut(path, "/")
	var tgSvc *telegram.Service
	if rel == "telegram" || rel == "telegram/test" || rel == "telegram/simulate" {
		tgSvc, err = h.store.telegramService()
		if err != nil {
			writeError(w, 500, "telegram controller unavailable")
			return
		}
	}
	switch {
	case rel == "state":
		switch r.Method {
		case http.MethodGet:
			st, err := autoSvc.GetState(ctx)
			read(st, err, "automation state unavailable")
		case http.MethodPost:
			var in struct {
				Action string `json:"action"`
				Reason string `json:"reason"`
			}
			if !input(&in) {
				return
			}
			act := strings.ToLower(strings.TrimSpace(in.Action))
			autoCtx := ctx
			if act == automation.StateActionUnkill && h.hasAnyOwnerAuth(ctx) {
				var ok bool
				autoCtx, ok = h.requireStepUpCtx(w, r, token, "unfreeze", "global")
				if !ok {
					return
				}
			}
			if act != automation.StateActionKill && act != automation.StateActionUnkill {
				result(autoSvc.SetState(autoCtx, in.Action, in.Reason, "owner"))
				return
			}
			state, stopErr := h.store.syncGlobalKill(autoCtx, act == automation.StateActionKill, in.Reason, "owner")
			if stopErr != nil {
				writeStopError(w, state, nil)
				return
			}
			result(autoSvc.GetState(autoCtx))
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
			var in automation.TriggerInput
			if !input(&in) {
				return
			}
			result(autoSvc.SaveTrigger(ctx, in))
		default:
			writeError(w, 405, "method not allowed")
		}

	case trigger && op == "test" && id != "":
		if !mutate(http.MethodPost, false) {
			return
		}
		var in struct {
			DryRun bool `json:"dryRun"`
		}
		if !optional(&in) {
			return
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

	case trigger && op == "" && id != "":
		if !mutate(http.MethodDelete, false) {
			return
		}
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
		if !mutate(http.MethodPost, false) {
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
			var in automation.NotificationInput
			if input(&in) {
				result(autoSvc.CreateNotification(ctx, in))
			}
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
			read(prefs, err, "notification preferences unavailable")
		case http.MethodPut:
			var in automation.NotificationPreferences
			if !input(&in) {
				return
			}
			result(autoSvc.SaveNotificationPreferences(ctx, in))
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "notifications/retry-webhook":
		if !mutate(http.MethodPost, true) {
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
		var in struct {
			ID  string `json:"id"`
			All bool   `json:"all"`
		}
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !input(&in) {
			return
		}
		updated, err := autoSvc.MarkNotificationsRead(ctx, in.ID, in.All)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]int{"updated": updated})

	case rel == "notifications/test":
		if !mutate(http.MethodPost, false) {
			return
		}
		var in automation.TestNotificationInput
		if optional(&in) {
			result(autoSvc.RecordTestNotification(ctx, in.Notification()))
		}
	case rel == "webhook":
		switch r.Method {
		case http.MethodGet:
			cfg, err := autoSvc.GetWebhookConfig(ctx)
			read(cfg, err, "webhook configuration unavailable")
		case http.MethodPut:
			var in automation.WebhookInput
			if !input(&in) {
				return
			}
			result(autoSvc.SaveWebhookConfig(ctx, in))
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "webhook/test":
		if !mutate(http.MethodPost, false) {
			return
		}
		result(autoSvc.SendWebhookTest(ctx))

	case rel == "inbound-webhook":
		switch r.Method {
		case http.MethodGet:
			cfg, err := autoSvc.GetInboundWebhookConfig(ctx)
			read(cfg, err, "inbound webhook configuration unavailable")
		case http.MethodPut:
			var in automation.InboundWebhookInput
			if !input(&in) {
				return
			}
			result(autoSvc.SaveInboundWebhookConfig(ctx, in))
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "inbound-webhook/rotate":
		if !mutate(http.MethodPost, true) {
			return
		}
		result(autoSvc.RotateInboundWebhookSecret(ctx))

	case rel == "telegram":
		switch r.Method {
		case http.MethodGet:
			cfg, err := tgSvc.GetConfig(ctx)
			read(cfg, err, "telegram configuration unavailable")
		case http.MethodPut:
			var in telegram.ConfigInput
			if !input(&in) {
				return
			}
			result(tgSvc.SaveConfig(ctx, in))
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "telegram/test":
		if !mutate(http.MethodPost, false) {
			return
		}
		result(tgSvc.SendTest(ctx))

	case rel == "telegram/simulate":
		var in struct {
			ChatID int64  `json:"chatId"`
			Text   string `json:"text"`
		}
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !input(&in) {
			return
		}
		reply, err := tgSvc.SimulateCommand(ctx, in.ChatID, in.Text)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		autoSvc.PublishTelegramCommand(reply.Command)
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
