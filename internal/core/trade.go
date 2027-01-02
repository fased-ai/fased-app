package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

var errGlobalKillSwitchActive = tradeexec.ErrGlobalKillSwitchActive

func (s *Store) checkTestnetEntry(ctx context.Context, q trade.OrderRequest) error {
	binding, err := s.tradeAccounts().Bind(ctx, q)
	if err != nil {
		return err
	}
	return tradeexec.CheckTestnetEntry(ctx, &s.hl, &s.lt, binding.Account, q)
}

func (s *Store) tradeService() (*trade.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.tradeSlot.load(s, func(in serviceInputs) (*trade.Service, error) {
		changes := s.orderChanges()
		wf := s.workflows()
		history := marketdata.HistoryReader(s.marketDataService)
		live := marketdata.LoadedFeed(s.marketData.current.Load)
		return trade.NewService(trade.Config{
			DataDir:            in.dir,
			ReviewedHistory:    s.reviewedHistory,
			PaperGeneration:    s.paperGeneration,
			FixtureMode:        s.providerFixture,
			Now:                in.now,
			MarketReader:       history.Trading,
			DepthReader:        history.Depth,
			BookReader:         live.Top,
			FastLaneReader:     s.hl.HyperliquidFastLaneTelemetry,
			PaperInstrument:    live.PaperInstrument,
			ExternalKillActive: s.isExternalKillActiveForTrade,
			PauseTrading: func(ctx context.Context, reason string) error {
				eng, err := s.existingTasksEngine()
				if err != nil || eng == nil {
					return err
				}
				return eng.PauseTrading(ctx, reason)
			},
			ExecutionProfile: func() string {
				if rt := s.stage4Runtime(); rt != nil {
					return string(rt.profile)
				}
				return "off"
			},
			BindAccount:  s.tradeAccounts().OrderScope,
			LiveExecutor: s.liveRouter().Execute,

			OnVerifiedFill:      func(ctx context.Context, e trade.Effect) bool { return e.Deliver(ctx, s.loadedTasksEngine()) },
			LiveModifier:        changes.Modify,
			LiveCanceler:        changes.Cancel,
			RefreshTimedOrder:   s.lt.RefreshTimedOrder,
			StrategyTask:        wf.StrategyTask,
			ScriptEvaluator:     wf.ScriptBot,
			AgentEvaluator:      wf.AgentBot,
			LookupPrediction:    s.predictionExecution().Lookup,
			OnTradeNotification: s.recordTradeNotification,
			SymbolAliasResolver: live.Aliases,
			OnPaperFill: func(ctx context.Context, fill trade.PaperFill) error {
				// Either service can open first. Never recursively open Tasks
				// while Trade is replaying receipts during construction.
				eng := s.loadedTasksEngine()
				if eng == nil {
					return trade.ErrExecutionUncertain
				}
				return fill.Deliver(ctx, eng)
			},
			OnPaperPositionClosed: func(ctx context.Context, pos trade.PaperPosition, exitPrice float64, reason string) error {
				return s.journalSources().RecordPaperClose(ctx, pos, exitPrice, reason, func(ctx context.Context, id string, amount int64, note string) error {
					eng := s.loadedTasksEngine()
					if eng == nil {
						return trade.ErrExecutionUncertain
					}
					return eng.RecordPaperSettlement(ctx, tasks.PaperSettlement{TaskID: id, PositionID: pos.ID, ClosedAt: pos.ClosedAt, MicroUSD: amount, Summary: note})
				})
			},
		})
	}, s.notifyReactiveBus)
}

func (s *Store) loadedOrExistingTradeService() *trade.Service {
	if s == nil {
		return nil
	}
	svc, _ := s.tradeSlot.existing(s, "trade", s.tradeService)
	return svc
}

func (s *Store) recordTradeNotification(ctx context.Context, n trade.TradeNotification) {
	if s == nil || strings.TrimSpace(n.Title) == "" {
		return
	}
	autoSvc, aErr := s.automationService()
	if aErr != nil || autoSvc == nil {
		return
	}
	_, _ = autoSvc.RecordNotification(ctx, automation.TradeNotice(automation.Notification{
		Category: n.Category, EventKey: n.EventKey, Severity: n.Severity,
		Title: n.Title, Body: n.Body, Ticker: n.Symbol,
		Tone: n.Tone, Sound: n.Sound, DedupeKey: n.DedupeKey,
	}))
}

func (s *Store) isExternalKillActiveForTrade(ctx context.Context) bool {
	svc, err := s.automationSvc.existing(s, "automation", s.automationService)
	return err != nil || svc != nil && svc.IsKillSwitchActive(ctx)
}

func (s *Store) isCustodyGlobalFrozen(ctx context.Context) bool {
	if s == nil {
		return false
	}
	_, st, err := s.stopSigner(ctx)
	return err != nil || st.Active
}

func (s *Store) isGlobalKillActive(ctx context.Context) bool {
	if s == nil {
		return false
	}
	if s.isExternalKillActiveForTrade(ctx) || s.isCustodyGlobalFrozen(ctx) {
		return true
	}
	ts, err := s.tradeSlot.existing(s, "trade", s.tradeService)
	return err != nil || ts != nil && ts.IsKillSwitchActive(ctx)
}

// A workspace with no signer has no freeze to change. An existing, cold or
// unavailable signer must be accounted for even after a process restart.
func (s *Store) stopSigner(ctx context.Context) (custody.Backend, custody.GlobalFreezeState, error) {
	s.custodyMu.Lock()
	configured := s.custodySvc != nil || s.custodyClient != nil || s.custodySocketPath != "" || s.custodyUnavailableReason != ""
	s.custodyMu.Unlock()
	if !configured {
		if _, err := os.Stat(filepath.Join(s.dir, "signer-vault", "custody.sqlite")); errors.Is(err, os.ErrNotExist) {
			return nil, custody.GlobalFreezeState{}, nil
		} else if err != nil {
			return nil, custody.GlobalFreezeState{}, err
		}
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return nil, custody.GlobalFreezeState{}, errors.New("custody signer unavailable")
	}
	st, err := cs.GetGlobalFreeze(ctx)
	return cs, st, err
}

func (s *Store) syncGlobalKill(ctx context.Context, active bool, reason, actor string) (trade.KillState, error) {
	state, _, err := s.changeGlobalStop(ctx, active, reason, actor)
	return state, err
}

func (s *Store) changeGlobalStop(ctx context.Context, active bool, reason, actor string) (trade.KillState, []string, error) {
	ts, err := s.tradeService()
	if err != nil {
		return trade.KillState{}, nil, err
	}
	var ids []string
	state, err := ts.ChangeStop(ctx, active, reason, actor, s.stopControls(ctx, actor, &ids)...)
	return state, ids, err
}

func (s *Store) recoverInterruptedResume(ctx context.Context) error {
	if !trade.StopMayNeedRecovery(ctx, s.dir) {
		return nil
	}
	ts, err := s.tradeSlot.existing(s, "trade", s.tradeService)
	if err != nil || ts == nil {
		return err
	}
	var ids []string
	return ts.RecoverResume(ctx, s.stopControls(ctx, "resume-recovery", &ids)...)
}

func (s *Store) stopControls(ctx context.Context, actor string, ids *[]string) []trade.StopControl {
	return []trade.StopControl{
		{Name: "tasks", Apply: func(ctx context.Context, active bool, reason string) error {
			var e error
			*ids, e = s.syncTasksKill(ctx, active, reason, actor)
			return e
		}},
		{Name: "automation", CheckResume: func() error {
			auto, err := s.automationService()
			if err != nil {
				return err
			}
			_, err = auto.GetState(ctx)
			return err
		}, Apply: func(ctx context.Context, active bool, reason string) error {
			auto, err := s.automationService()
			if err != nil {
				return err
			}
			// A repeated cold repair must not replay an existing kill alert.
			if active && actor == "resume-recovery" {
				if st, e := auto.GetState(ctx); e == nil && st.KillSwitchActive {
					return nil
				}
			}
			action := automation.StateActionKill
			if !active {
				action = automation.StateActionUnkill
			}
			_, err = auto.SetState(ctx, action, reason, actor)
			return err
		}},
		{Name: "signer", AfterCancel: true, Apply: func(ctx context.Context, active bool, reason string) error {
			if !active {
				return tradeexec.SyncTradeFreeze(ctx, s.stopSigner, false, reason)
			}
			freezeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			return tradeexec.SyncTradeFreeze(freezeCtx, s.stopSigner, true, reason)
		}},
	}
}

func writeStopError(w http.ResponseWriter, k trade.KillState, ids []string) {
	writeJSON(w, http.StatusConflict, map[string]any{"code": "stop_incomplete", "error": "Stop or resume incomplete. Check local controls and reconcile outstanding orders.", "killSwitch": k, "killedIds": ids})
}

// tradeHTTP holds request credentials only. Account and execution decisions
// belong to the services, including revalidation when the order is submitted.
type tradeHTTP struct {
	h     *HTTPHandler
	w     http.ResponseWriter
	r     *http.Request
	token string
}

func (h *HTTPHandler) tradeAPI(w http.ResponseWriter, r *http.Request, token string) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/trade/"), "/")
	// Keep stop available even during a burst of scoped cancellations.
	parts := strings.Split(rel, "/")
	cancelOrder := len(parts) == 3 && parts[0] == "orders" && parts[1] != "" && parts[2] == "cancel"
	bucket := "trade"
	switch {
	case r.Method == http.MethodGet && (rel == "accounts" || rel == "state"):
		bucket = "trade-snapshots"
	case r.Method == http.MethodPost && rel == "kill":
		bucket = "trade-stop"
	case r.Method == http.MethodPost && cancelOrder:
		bucket = "trade-cancel"
	}
	if !h.allowRate(r, bucket, 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	c := tradeHTTP{h: h, w: w, r: r.WithContext(ctx), token: token}
	switch rel {
	case "accounts", "state", "paper/funding", "paper/statement":
		c.read(ctx, rel)
	case "orders":
		if c.allow(http.MethodPost, true) {
			c.submit(ctx)
		}
	case "kill":
		if c.allow(http.MethodPost, true) {
			c.stop(ctx)
		}
	case "bots":
		if r.Method == http.MethodGet {
			c.read(ctx, rel)
		} else if c.allow(http.MethodPost, true) {
			c.createBot(ctx)
		}
	case "policy":
		var in trade.RiskPolicy
		if c.allow(http.MethodPut, true) && c.decode(&in) {
			if svc := c.service(); svc != nil {
				c.result(svc.UpdatePolicy(ctx, in))
			}
		}
	case "evaluate":
		if svc := c.open(http.MethodPost, false); svc != nil {
			c.report(svc.EvaluateActive(ctx))
		}
	case "drawdown", "drawdown/reset":
		method, mode := http.MethodGet, trade.DrawdownRead
		if rel == "drawdown/reset" {
			method, mode = http.MethodPost, trade.DrawdownReset
		}
		if c.allow(method, false) {
			status, err := h.store.portfolioDrawdown(ctx, mode, nil)
			if err != nil && err != trade.ErrDrawdownMembership {
				err = errors.New("portfolio drawdown unavailable")
			}
			c.report(status, err)
		}
	case "paper/account", "paper/reset", "paper/mark":
		c.paper(ctx, rel)
	case "jupiter/quote":
		h.handleJupiterQuoteAPI(w, r, token, "")
	default:
		switch {
		case len(parts) == 2 && parts[0] == "orders":
			c.modify(ctx, parts[1])
		case cancelOrder:
			c.cancel(ctx, parts[1])
		case parts[0] == "bots" && (len(parts) == 2 || len(parts) == 3) && parts[1] != "":
			c.bot(ctx, parts[1:])
		case strings.HasPrefix(rel, "paper/positions/"):
			// The position selector may be a symbol containing a slash.
			rest := strings.TrimPrefix(rel, "paper/positions/")
			if i := strings.LastIndexByte(rest, '/'); i > 0 {
				c.position(ctx, rest[:i], rest[i+1:])
				return
			}
			writeError(w, 404, "unknown paper position route")
		case rel == "solana/triggers" || strings.HasPrefix(rel, "solana/triggers/"):
			if svc := c.service(); svc != nil {
				h.handleSolanaTriggersAPI(w, r, token, rel, svc)
			}
		default:
			writeError(w, 404, "unknown trade operation")
		}
	}
}

func (c tradeHTTP) allow(method string, jsonBody bool) bool {
	if !httpapi.RequireMethod(c.w, c.r, method) {
		return false
	}
	return method == http.MethodGet || c.h.v2Mutation(c.w, c.r, c.token, jsonBody)
}

func (c tradeHTTP) service() *trade.Service {
	svc, err := c.h.store.tradeService()
	if err != nil {
		writeError(c.w, 500, "trade engine unavailable")
		return nil
	}
	return svc
}

func (c tradeHTTP) open(method string, jsonBody bool) *trade.Service {
	if !c.allow(method, jsonBody) {
		return nil
	}
	return c.service()
}

func (c tradeHTTP) decode(dst any) bool {
	return httpapi.DecodeStrictJSON(c.w, c.r, 64*1024, dst)
}

func (c tradeHTTP) result(value any, err error) {
	writeInputResult(c.w, 200, value, err)
}

func (c tradeHTTP) report(value any, err error) {
	if err != nil {
		writeError(c.w, 500, err.Error())
		return
	}
	writeJSON(c.w, 200, value)
}

// HTTP, tools and MCP must agree even when custody was frozen independently.
func (s *Store) tradeSnapshot(ctx context.Context, svc *trade.Service) (trade.Snapshot, error) {
	snap, err := svc.GetSnapshot(ctx)
	if err != nil {
		return trade.Snapshot{}, err
	}
	cs, freeze, signerErr := s.stopSigner(ctx)
	switch {
	case signerErr != nil:
		snap.SignerFreeze = "unavailable"
	case cs == nil:
		snap.SignerFreeze = "not_configured"
	case !freeze.Active:
		snap.SignerFreeze = "clear"
	case freeze.UpdatedBy == custody.TradeStopActor:
		snap.SignerFreeze = "trade_stop"
	default:
		snap.SignerFreeze = "independent"
	}
	if signerErr != nil || freeze.Active {
		snap.KillSwitchActive = true
	}
	return snap, nil
}

func (c tradeHTTP) read(ctx context.Context, rel string) {
	if !c.allow(http.MethodGet, false) {
		return
	}
	s, w := c.h.store, c.w
	if rel == "accounts" {
		accounts, incomplete := s.tradeAccounts().Discover(ctx)
		writeJSON(w, 200, map[string]any{"accounts": accounts, "count": len(accounts), "incomplete": incomplete})
		return
	}
	svc := c.service()
	if svc == nil {
		return
	}
	switch rel {
	case "state":
		snap, err := s.tradeSnapshot(ctx, svc)
		if err != nil {
			writeError(w, 500, "trade state unavailable")
			return
		}
		writeJSON(w, 200, snap)
	case "paper/statement":
		c.report(svc.PaperStatement(ctx))
	case "paper/funding":
		payments, err := svc.ListPaperFunding(ctx, 100)
		c.report(map[string]any{"funding": payments, "count": len(payments)}, err)
	case "bots":
		bots, err := svc.ListBots(ctx)
		if err != nil {
			writeError(w, 500, "trade bots unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"bots": bots, "count": len(bots)})
	}
}

func (c tradeHTTP) submit(ctx context.Context) {
	var raw trade.OrderRequest
	if !c.decode(&raw) {
		return
	}
	h, w, r, token := c.h, c.w, c.r, c.token
	req, wallet, err := tradeexec.PrepareManualOrder(ctx, h.store.tradeAccounts(), raw)
	if err != nil {
		status := http.StatusForbidden
		if _, invalid := errors.AsType[tradeexec.InvalidManualOrder](err); invalid || errors.Is(err, tradeexec.ErrManualSwapStrategy) {
			status = http.StatusBadRequest
		}
		writeError(w, status, err.Error())
		return
	}
	svc := c.service()
	if svc == nil {
		return
	}
	if req.ExecutionMode == trade.ExecutionModeLive {
		var ok bool
		if wallet != "" {
			ctx, ok = h.manualSwapContext(w, r, token, wallet, req)
		} else {
			ctx, req.MarketVenue, ok = h.reviewVenueOrder(w, r, token, req)
		}
		if !ok {
			return
		}
	}
	plan, err := svc.SubmitOrder(ctx, req)
	if errors.Is(err, trade.ErrReviewRequired) {
		h.requestSwapApproval(w, r, token, req, tradeexec.ManualSwapFrom(ctx))
		return
	}
	if err != nil {
		writeVenueError(w, err)
		return
	}
	writeJSON(w, 200, plan)
}

func (c tradeHTTP) modify(ctx context.Context, id string) {
	var upd trade.PlanPriceUpdate
	if !c.allow(http.MethodPatch, false) || !httpapi.DecodeStrictJSON(c.w, c.r, 16*1024, &upd) {
		return
	}
	if svc := c.service(); svc != nil {
		c.plan(svc.UpdatePlanPrices(ctx, id, upd))
	}
}

func (c tradeHTTP) cancel(ctx context.Context, id string) {
	svc := c.open(http.MethodPost, false)
	if svc == nil {
		return
	}
	if c.r.ContentLength != 0 {
		var in *struct {
			Revision json.RawMessage `json:"cancelRevision"`
		}
		if !c.decode(&in) {
			return
		}
		if in == nil {
			writeError(c.w, 400, "expected cancellation object")
			return
		}
		if in.Revision != nil {
			var revision string
			if json.Unmarshal(in.Revision, &revision) != nil || strings.TrimSpace(revision) == "" {
				writeError(c.w, 400, "invalid cancellation revision")
				return
			}
			c.plan(svc.CancelPlanAtRevision(ctx, id, revision))
			return
		}
	}
	c.plan(svc.CancelPlan(ctx, id))
}

func (c tradeHTTP) plan(plan trade.OrderPlan, err error) {
	if errors.Is(err, trade.ErrPlanNotFound) {
		writeError(c.w, 404, "order plan not found")
		return
	}
	c.result(plan, err)
}

func (c tradeHTTP) stop(ctx context.Context) {
	var in struct {
		Active *bool  `json:"active"`
		Reason string `json:"reason"`
	}
	if !c.decode(&in) {
		return
	}
	if in.Active == nil {
		writeError(c.w, 400, "active is required")
		return
	}
	if !*in.Active && c.h.hasAnyOwnerAuth(ctx) {
		var ok bool
		ctx, ok = c.h.requireStepUpCtx(c.w, c.r, c.token, "unfreeze", "global")
		if !ok {
			return
		}
	}
	ks, err := c.h.store.syncGlobalKill(ctx, *in.Active, in.Reason, "owner")
	if err != nil {
		writeStopError(c.w, ks, nil)
		return
	}
	writeJSON(c.w, 200, ks)
}

func (c tradeHTTP) paper(ctx context.Context, rel string) {
	switch rel {
	case "paper/account":
		var upd trade.PaperAccountUpdate
		if c.allow(http.MethodPut, true) && c.decode(&upd) {
			if svc := c.service(); svc != nil {
				c.result(svc.UpdatePaperAccount(ctx, upd))
			}
		}
	case "paper/reset":
		var in struct {
			InitialCapitalUSD float64 `json:"initialCapitalUsd"`
		}
		if !c.allow(http.MethodPost, true) || c.r.ContentLength != 0 && !c.decode(&in) {
			return
		}
		if svc := c.service(); svc != nil {
			c.result(svc.ResetPaperAccount(ctx, in.InitialCapitalUSD))
		}
	case "paper/mark":
		svc := c.open(http.MethodPost, false)
		if svc == nil {
			return
		}
		updated, err := svc.MarkPaperPositions(ctx)
		if err != nil {
			writeError(c.w, 500, err.Error())
			return
		}
		out := map[string]any{"marked": updated}
		if snap, err := svc.GetSnapshot(ctx); err == nil {
			out["paperAccount"], out["paperPositions"] = snap.PaperAccount, snap.PaperPositions
			out["paperSpotBalances"], out["paperFunding"] = snap.PaperSpotBalances, snap.PaperFunding
		}
		writeJSON(c.w, 200, out)
	}
}

func (c tradeHTTP) position(ctx context.Context, id, action string) {
	switch action {
	case "tpsl":
		var upd trade.PaperPositionTPSLUpdate
		if c.allow(http.MethodPatch, true) && c.decode(&upd) {
			if svc := c.service(); svc != nil {
				c.result(svc.UpdatePaperPositionTPSL(ctx, id, upd))
			}
		}
	case "close":
		var in struct {
			Quantity float64 `json:"quantity"`
		}
		if !c.allow(http.MethodPost, true) || c.r.ContentLength != 0 && !c.decode(&in) {
			return
		}
		if svc := c.service(); svc != nil {
			c.result(svc.ClosePaperPosition(ctx, id, in.Quantity))
		}
	case "reverse":
		if svc := c.open(http.MethodPost, true); svc != nil {
			c.result(svc.ReversePaperPosition(ctx, id))
		}
	default:
		writeError(c.w, 404, "unknown paper position route")
	}
}

func (c tradeHTTP) botAuth(ctx context.Context, account, venue string) (context.Context, bool) {
	acct := strings.TrimSpace(account)
	if acct == "" || strings.EqualFold(acct, trade.ExecutionModePaper) {
		return ctx, true
	}
	target := "bot:" + strings.TrimSpace(venue)
	if id, ok := strings.CutPrefix(strings.TrimPrefix(acct, "@"), "wallet:"); ok {
		target = id
	}
	return c.h.requireStepUpCtx(c.w, c.r, c.token, "bot", target)
}

func (c tradeHTTP) createBot(ctx context.Context) {
	var in trade.CreateBotRequest
	if !c.decode(&in) {
		return
	}
	ctx, ok := c.botAuth(ctx, in.AccountID, in.Venue)
	if !ok {
		return
	}
	if svc := c.service(); svc != nil {
		c.result(svc.CreateBot(ctx, in))
	}
}

func (c tradeHTTP) bot(ctx context.Context, parts []string) {
	id := parts[0]
	if len(parts) == 1 {
		svc := c.open(http.MethodDelete, false)
		if svc == nil {
			return
		}
		deleted, err := svc.DeleteBot(ctx, id)
		if err != nil {
			writeError(c.w, 500, err.Error())
			return
		}
		if !deleted {
			writeError(c.w, 404, "trade bot not found")
			return
		}
		writeJSON(c.w, 200, map[string]any{"deleted": true, "id": id})
		return
	}
	svc := c.open(http.MethodPost, false)
	if svc == nil {
		return
	}
	bot, err := svc.SetBotStatus(ctx, id, parts[1], c.botAuth)
	if err != nil {
		if errors.Is(err, trade.ErrBotApprovalDenied) {
			return
		}
		if errors.Is(err, trade.ErrBotNotFound) {
			writeError(c.w, 404, "trade bot not found")
			return
		}
		if errors.Is(err, trade.ErrKillSwitchActive) {
			writeError(c.w, 403, err.Error())
			return
		}
		writeError(c.w, 400, err.Error())
		return
	}
	writeJSON(c.w, 200, bot)
}

func toolGetTradeState(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	if err := decodeToolArgs(rawArgs, &struct{}{}); err != nil {
		return nil, err
	}
	svc, err := s.tradeService()
	if err != nil {
		return nil, err
	}
	return s.tradeSnapshot(ctx, svc)
}

func toolListWatchlists(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	if err := decodeToolArgs(rawArgs, &struct{}{}); err != nil {
		return nil, err
	}
	md, err := s.marketDataService()
	if err != nil {
		return nil, err
	}
	lists, err := md.ListWatchlists(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"watchlists": lists, "count": len(lists)}, nil
}

func toolGetKillSwitchStatus(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	if err := decodeToolArgs(rawArgs, &struct{}{}); err != nil {
		return nil, err
	}
	ts, err := s.tradeSlot.existing(s, "trade", s.tradeService)
	if err != nil {
		return nil, errors.New("trade stop status unavailable")
	}
	autoKill := s.isExternalKillActiveForTrade(ctx)
	var tradeKill map[string]any
	globalActive := autoKill
	if ts == nil {
		globalActive = globalActive || s.isCustodyGlobalFrozen(ctx)
	} else {
		snap, err := s.tradeSnapshot(ctx, ts)
		if err != nil {
			return nil, errors.New("trade stop status unavailable")
		}
		tradeKill = map[string]any{"stop": snap.Stop, "active": snap.KillSwitchActive, "reason": snap.KillReason}
		globalActive = globalActive || snap.KillSwitchActive
	}
	return map[string]any{
		"globalKillActive":     globalActive,
		"automationKillActive": autoKill,
		"tradeKill":            tradeKill,
	}, nil
}

type reviewedPaper struct {
	trade.OrderRequest
	Review trade.PaperReview `json:"review"`
}

func previewDraftTradeOrder(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	norm, err := tradeexec.ParsePaperOrderDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	if err := s.tradeAccounts().Check(ctx, norm); err != nil {
		return agents.Draft{}, err
	}
	proposal := reviewedPaper{OrderRequest: norm}
	if s != nil {
		svc, e := s.tradeService()
		if e != nil {
			return agents.Draft{}, e
		}
		proposal.Review, e = svc.ReviewPaper(ctx, norm)
		if e != nil {
			return agents.Draft{}, e
		}
	}
	return agents.NewDraft(fmt.Sprintf("Draft Trade Order (%s %s %.6g %s)", norm.Venue, norm.Strategy, norm.Quantity, norm.Symbol),
		fmt.Sprintf("%s %s (account=%s execution=%s mode=%s)", strings.ToUpper(norm.Side), norm.Symbol, norm.AccountID, norm.ExecutionMode, norm.Mode), proposal)
}

func executeDraftTradeOrder(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var proposal reviewedPaper
	if err := decodeToolArgs(rawArgs, &proposal); err != nil || proposal.Review.Quote <= 0 {
		return nil, errors.New("Paper review required")
	}
	svc, err := s.tradeService()
	if err != nil {
		return nil, err
	}
	return svc.SubmitReviewedPaper(ctx, proposal.OrderRequest, proposal.Review)
}

// reviewVenueOrder keeps HTTP authentication here. The selected adapter builds
// and consumes the exact order that was presented to the account owner.
func (h *HTTPHandler) reviewVenueOrder(w http.ResponseWriter, r *http.Request, token string, norm trade.OrderRequest) (context.Context, string, bool) {
	market := norm.MarketVenue
	ctx := r.Context()
	route, err := tradeexec.ResolveOrderRoute(ctx, &h.store.hl, &h.store.lt, norm)
	if err != nil {
		writeVenueError(w, err)
		return ctx, market, false
	}
	rec, action, market := route.Account, route.Action, route.Market
	ctx = marketdata.WithTradeMarketVenue(ctx, market)
	presented := h.presentedStepUpDigest(r, token, action, rec.ID)
	owner := h.hasAnyOwnerAuth(ctx)
	review, err := h.store.execution.ReviewStrategy(ctx, rec, norm, tradeexec.ManualOrder{Session: tokenHash(token), Account: rec.ID, Key: route.ReviewKey, PrepareID: norm.PrepareID, Presented: presented, Owner: owner}, route.Prepare, func() (float64, float64, bool) {
		return marketdata.HistoryReader(h.store.marketDataService).Top(ctx, norm.Venue, norm.Symbol)
	})
	if err != nil {
		writeVenueError(w, err)
		return ctx, market, false
	}
	if review == nil {
		auth, ok := h.requireStepUpCtx(w, r, token, action, rec.ID)
		return auth, market, ok
	}
	auth, ok := h.confirmVenueReview(w, r, ctx, token, action, rec.ID, presented, owner && presented != "", *review)
	return auth, market, ok
}
