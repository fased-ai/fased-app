package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

var errGlobalKillSwitchActive = tradeexec.ErrGlobalKillSwitchActive

func (s *Store) tradeService() (*trade.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.tradeMu.Lock()
	if s.closing.Load() {
		s.tradeMu.Unlock()
		return nil, errors.New("workspace store closed")
	}
	if s.tradeSvc != nil {
		svc := s.tradeSvc
		s.tradeMu.Unlock()
		return svc, nil
	}
	changes := s.orderChanges()
	wf := s.workflows()
	history := marketdata.HistoryReader(s.marketDataService)
	live := marketdata.LoadedFeed(s.loadedMarketDataService)
	svc, err := trade.NewService(trade.Config{
		DataDir:            s.dir,
		FixtureMode:        s.providerFixture,
		Now:                s.now,
		MarketReader:       history.Standard,
		DepthReader:        history.Depth,
		BookReader:         live.Top,
		FastLaneReader:     s.hl.HyperliquidFastLaneTelemetry,
		FundingRateReader:  live.FundingBPS,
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

		OnVerifiedFill:  func(ctx context.Context, e trade.Effect) bool { return e.Deliver(ctx, s.loadedTasksEngine()) },
		LiveModifier:    changes.Modify,
		LiveCanceler:    changes.Cancel,
		ScriptRevision:  wf.BotRevision,
		ScriptEvaluator: wf.ScriptBot,
		AgentEvaluator:  wf.AgentBot,
		OnAlert: func(ctx context.Context, severity, title, body string) {
			s.recordTradeNotification(ctx, trade.TradeNotification{
				Severity: severity,
				Category: "order",
				EventKey: "fills",
				Title:    title,
				Body:     body,
			})
		},
		OnTradeNotification: s.recordTradeNotification,
		SymbolAliasResolver: func(venue, symbol string) []string {
			md := s.loadedMarketDataService()
			if md == nil {
				return nil
			}
			return md.ResolveSymbolAliases(venue, symbol)
		},
		OnPaperFill: func(ctx context.Context, fill trade.PaperFill) {
			if tEng, tErr := s.tasksEngine(); tErr == nil && tEng != nil {
				if err := fill.Deliver(ctx, tEng); err != nil {
					coreLogger.Warn("paper fill requires review", "fill", fill.ID)
				}
			}
		},
		OnPaperPositionClosed: func(ctx context.Context, pos trade.PaperPosition, exitPrice float64, reason string) {
			netPnL := pos.RealizedPnLUSD - pos.FeesUSD + pos.FundingUSD
			if pos.TaskID != "" {
				if tEng, tErr := s.tasksEngine(); tErr == nil && tEng != nil {
					_ = tEng.Store().RecordTaskRunPnL(ctx, pos.TaskID, int64(math.Round(netPnL*1_000_000)), fmt.Sprintf("%s %s %s closed @ %.4f ($%.2f)", pos.Venue, pos.Symbol, strings.ToUpper(pos.Side), exitPrice, netPnL))
				}
			}
			ds, dErr := s.deskService()
			if dErr != nil || ds == nil {
				return
			}
			_, _ = ds.UpsertExternalJournalEntry(ctx, desk.PaperEntry(pos, exitPrice, reason, s.now().UnixMilli()))
		},
	})
	if err != nil {
		s.tradeMu.Unlock()
		return nil, err
	}
	// Only open Predictions for an outstanding digest. No signer or venue I/O.
	recoverCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = svc.RecoverPredictions(recoverCtx, s.predictionExecution().Lookup)
	if err != nil {
		svc.Close()
		s.tradeMu.Unlock()
		return nil, err
	}
	s.tradeSvc = svc
	s.tradeMu.Unlock()
	if s.closing.Load() {
		return nil, errors.New("workspace store closed")
	}
	s.notifyReactiveBus()
	return svc, nil
}

func (s *Store) loadedOrExistingTradeService() *trade.Service {
	if s == nil {
		return nil
	}
	s.tradeMu.Lock()
	initialized := s.tradeSvc != nil
	existing := s.tradeSvc
	s.tradeMu.Unlock()
	if initialized {
		return existing
	}
	if s.dir == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(s.dir, "trade", "trade.sqlite")); err != nil {
		return nil
	}
	svc, err := s.tradeService()
	if err != nil {
		return nil
	}
	return svc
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

func (s *Store) recordTradeNotification(ctx context.Context, n trade.TradeNotification) {
	if s == nil || strings.TrimSpace(n.Title) == "" {
		return
	}
	autoSvc, aErr := s.automationService()
	if aErr != nil || autoSvc == nil {
		return
	}
	sev := strings.ToLower(strings.TrimSpace(n.Severity))
	if sev == "" {
		sev = automation.SeverityInfo
	}
	urgency := 0.60
	switch sev {
	case automation.SeverityCritical:
		urgency = 0.98
	case automation.SeverityWarn:
		urgency = 0.80
	}
	category := strings.TrimSpace(n.Category)
	if category == "" {
		category = "order"
	}
	eventKey := strings.TrimSpace(n.EventKey)
	if eventKey == "" {
		eventKey = "fills"
	}
	kind := "trade"
	if category == "kill_switch" {
		kind = "kill_switch"
	}
	title := strings.TrimSpace(n.Title)
	body := strings.TrimSpace(n.Body)
	if category != "kill_switch" && category != "drawdown" {
		if cleanTitle := sanitizeOrderToastText(title); cleanTitle != "" {
			title = cleanTitle
		}
		body = sanitizeOrderToastText(body)
	}
	_, _ = autoSvc.RecordNotification(ctx, automation.Notification{
		Source:    automation.SourceTrade,
		Category:  category,
		EventKey:  eventKey,
		Kind:      kind,
		Severity:  sev,
		Tone:      strings.TrimSpace(n.Tone),
		Sound:     strings.TrimSpace(n.Sound),
		Title:     title,
		Body:      body,
		Ticker:    strings.TrimSpace(n.Symbol),
		Venue:     "",
		DedupeKey: strings.TrimSpace(n.DedupeKey),
		Urgency:   urgency,
		Untrusted: false,
	})
}

func (s *Store) loadedOrExistingAutomationService() *automation.Service {
	if s == nil {
		return nil
	}

	if existing := s.automationSvc.current.Load(); existing != nil {
		return existing
	}
	if s.dir == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(s.dir, "automation", "automation.sqlite")); err != nil {
		return nil
	}
	svc, err := s.automationService()
	if err != nil {
		return nil
	}
	return svc
}

func (s *Store) isExternalKillActiveForTrade(ctx context.Context) bool {
	if s == nil {
		return false
	}
	if autoSvc := s.loadedOrExistingAutomationService(); autoSvc != nil {
		if st, err := autoSvc.GetState(ctx); err == nil && st.KillSwitchActive {
			return true
		}
	}
	return false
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
	if s.isExternalKillActiveForTrade(ctx) {
		return true
	}
	if s.isCustodyGlobalFrozen(ctx) {
		return true
	}
	if ts := s.loadedOrExistingTradeService(); ts != nil {
		if ts.IsKillSwitchActive(ctx) {
			return true
		}
	}
	return false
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
	var ids, failed []string
	state, err := ts.ChangeStop(ctx, active, reason, actor, func() error {
		if active {
			var taskErr error
			ids, taskErr = s.syncTasksKill(ctx, true, reason, actor)
			signerErr := tradeexec.SyncTradeFreeze(ctx, s.stopSigner, true, reason)
			auto, autoErr := s.automationService()
			if autoErr == nil {
				_, autoErr = auto.SetState(ctx, automation.StateActionKill, reason, actor)
			}
			if taskErr != nil {
				failed = append(failed, "tasks")
			}
			if signerErr != nil {
				failed = append(failed, "signer")
			}
			if autoErr != nil {
				failed = append(failed, "automation")
			}
			return errors.Join(taskErr, signerErr, autoErr)
		}
		// Do not release any control until the trade service has checked each leg.
		auto, err := s.automationService()
		if err != nil {
			return err
		}
		// The persisted trade latch still blocks task scheduling throughout resume.
		if _, err = s.syncTasksKill(ctx, false, reason, actor); err != nil {
			return err
		}
		if err = tradeexec.SyncTradeFreeze(ctx, s.stopSigner, false, reason); err != nil {
			return err
		}
		_, err = auto.SetState(ctx, automation.StateActionUnkill, reason, actor)
		return err
	})
	state.FailedControls = failed
	return state, ids, err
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
	if !h.allowRate(r, "trade", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/trade/"), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	c := tradeHTTP{h: h, w: w, r: r.WithContext(ctx), token: token}
	switch rel {
	case "accounts", "state", "drawdown", "paper/funding":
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
	case "drawdown/reset":
		if c.allow(http.MethodPost, false) {
			c.report(h.store.ResetPortfolioDrawdownBreaker(ctx))
		}
	case "paper/account", "paper/reset", "paper/mark":
		c.paper(ctx, rel)
	case "jupiter/quote":
		h.handleJupiterQuoteAPI(w, r, token, "")
	default:
		parts := strings.Split(rel, "/")
		switch {
		case len(parts) == 2 && parts[0] == "orders":
			c.modify(ctx, parts[1])
		case len(parts) == 3 && parts[0] == "orders" && parts[1] != "" && parts[2] == "cancel":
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
	if c.r.Method != method {
		writeError(c.w, 405, "method not allowed")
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
	if err != nil {
		writeError(c.w, 400, err.Error())
		return
	}
	writeJSON(c.w, 200, value)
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
		accounts := s.tradeAccounts().List(ctx)
		writeJSON(w, 200, map[string]any{"accounts": accounts, "count": len(accounts)})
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
	case "drawdown":
		total, unrealized, venues, err := s.ComputePortfolioEquitySnapshot(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		c.report(svc.ReadDrawdown(ctx, total, unrealized, venues))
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
	norm, err := trade.NormalizeOrderRequest(raw)
	if err != nil {
		writeError(c.w, 400, err.Error())
		return
	}
	h, w, r, token := c.h, c.w, c.r, c.token
	req, wallet, err := tradeexec.PrepareManualOrder(ctx, h.store.tradeAccounts(), norm)
	if err != nil {
		status := http.StatusForbidden
		if errors.Is(err, tradeexec.ErrManualSwapStrategy) {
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
		writeHyperliquidExecError(w, err)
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
	if svc := c.open(http.MethodPost, false); svc != nil {
		c.plan(svc.CancelPlan(ctx, id))
	}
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
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	svc, err := s.tradeService()
	if err != nil {
		return nil, err
	}
	return s.tradeSnapshot(ctx, svc)
}

func toolListWatchlists(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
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
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	globalActive := s.isGlobalKillActive(ctx)
	var tradeKill map[string]any
	if ts := s.loadedOrExistingTradeService(); ts != nil {
		if snap, err := s.tradeSnapshot(ctx, ts); err == nil {
			tradeKill = map[string]any{
				"stop":   snap.Stop,
				"active": snap.KillSwitchActive,
				"reason": snap.KillReason,
			}
		}
	}
	var autoKill bool
	if autoSvc := s.loadedOrExistingAutomationService(); autoSvc != nil {
		if st, err := autoSvc.GetState(ctx); err == nil {
			autoKill = st.KillSwitchActive
		}
	}
	return map[string]any{
		"globalKillActive":     globalActive,
		"automationKillActive": autoKill,
		"tradeKill":            tradeKill,
	}, nil
}

func previewDraftTradeOrder(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	req, err := tradeexec.ParsePaperOrderDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return agents.Draft{}, err
	}
	norm, err := trade.NormalizeOrderRequest(req)
	if err != nil {
		return agents.Draft{}, err
	}
	if err := s.tradeAccounts().Check(ctx, norm); err != nil {
		return agents.Draft{}, err
	}
	payload, _ := json.Marshal(norm)
	return agents.Draft{
		Title:       fmt.Sprintf("Draft Trade Order (%s %s %.6g %s)", norm.Venue, norm.Strategy, norm.Quantity, norm.Symbol),
		Summary:     fmt.Sprintf("%s %s (account=%s execution=%s mode=%s)", strings.ToUpper(norm.Side), norm.Symbol, norm.AccountID, norm.ExecutionMode, norm.Mode),
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftTradeOrder(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	req, err := tradeexec.ParsePaperOrderDraft(rawArgs, decodeToolArgs)
	if err != nil {
		return nil, err
	}
	svc, err := s.tradeService()
	if err != nil {
		return nil, err
	}
	return svc.SubmitOrder(ctx, req)
}

// reviewVenueOrder keeps HTTP authentication here. The selected adapter builds
// and consumes the exact order that was presented to the account owner.
func (h *HTTPHandler) reviewVenueOrder(w http.ResponseWriter, r *http.Request, token string, norm trade.OrderRequest) (context.Context, string, bool) {
	market := norm.MarketVenue
	key, err := tradeexec.ReviewKey(norm, norm.ExpectedPolicy)
	if err != nil {
		writeError(w, 400, "invalid order review terms")
		return r.Context(), market, false
	}
	ctx := r.Context()
	route, err := tradeexec.ResolveOrderRoute(ctx, &h.store.hl, &h.store.lt, norm)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return ctx, market, false
	}
	rec, action, market := route.Account, route.Action, route.Market
	ctx = marketdata.WithTradeMarketVenue(ctx, market)
	presented := h.presentedStepUpDigest(r, token, action, rec.ID)
	owner := h.hasAnyOwnerAuth(ctx)
	review, err := h.store.execution.ReviewStrategy(ctx, rec, norm, tradeexec.ManualOrder{Session: tokenHash(token), Account: rec.ID, Key: key, PrepareID: norm.PrepareID, Presented: presented, Owner: owner}, route.Prepare, func() (float64, float64, float64) {
		return marketdata.LoadedFeed(h.store.loadedMarketDataService).ReviewQuote(ctx, marketdata.HistoryReader(h.store.marketDataService), norm.Venue, norm.Symbol, norm.Interval, norm.EntryPrice)
	})
	if err != nil {
		writeHyperliquidExecError(w, err)
		return ctx, market, false
	}
	if review == nil {
		auth, ok := h.requireStepUpCtx(w, r, token, action, rec.ID)
		return auth, market, ok
	}
	auth, ok := h.confirmVenueReview(w, r, ctx, token, action, rec.ID, presented, owner && presented != "", *review)
	return auth, market, ok
}
