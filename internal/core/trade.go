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

func (h *HTTPHandler) tradeAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "trade", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/trade/"), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	if rel == "accounts" {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		accounts := h.store.tradeAccounts().List(ctx)
		writeJSON(w, 200, map[string]any{"accounts": accounts, "count": len(accounts)})
		return
	}
	svc, err := h.store.tradeService()
	if err != nil {
		writeError(w, 500, "trade engine unavailable")
		return
	}
	switch {
	case rel == "state":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		snap, err := svc.GetSnapshot(ctx)
		if err != nil {
			writeError(w, 500, "trade state unavailable")
			return
		}
		cs, freeze, signerErr := h.store.stopSigner(ctx)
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
		writeJSON(w, 200, snap)

	case rel == "orders":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req trade.OrderRequest
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &req) {
			return
		}
		norm, normErr := trade.NormalizeOrderRequest(req)
		if normErr != nil {
			writeError(w, 400, normErr.Error())
			return
		}
		policyID, bindErr := h.store.tradeAccounts().Review(ctx, norm)
		if bindErr != nil {
			writeError(w, 403, bindErr.Error())
			return
		}
		orderCtx := ctx
		if norm.ExecutionMode == trade.ExecutionModeLive {
			// Human HTTP live orders can NEVER claim bot/ai_agent mode to skip step-up confirmation.
			if norm.Mode == trade.ModeBot || norm.Mode == trade.ModeAIAgent || norm.BotID != "" || norm.AgentID != "" || norm.Source == trade.SourceBot || norm.Source == trade.SourceAIAgent {
				writeError(w, 403, "autonomous bot/agent modes cannot be invoked via manual order HTTP endpoint")
				return
			}
			req.Mode = trade.ModeManual
			req.ExpectedPolicy = policyID
			reviewKey, keyErr := tradeexec.ReviewKey(norm, policyID)
			if keyErr != nil {
				writeError(w, 400, "invalid order review terms")
				return
			}
			if (norm.Venue == marketdata.VenueLighter || norm.Venue == marketdata.VenueHyperliquid) && strings.HasPrefix(strings.ToLower(strings.TrimPrefix(strings.TrimSpace(norm.AccountID), "@")), "venue:") {
				var ok bool
				orderCtx, req.MarketVenue, ok = h.reviewVenueOrder(w, r, token, norm, reviewKey, req.MarketVenue)
				if !ok {
					return
				}
			} else if (norm.Venue == marketdata.VenueSolana || norm.Venue == "onchain") && (strings.HasPrefix(norm.AccountID, "@wallet:") || strings.HasPrefix(norm.AccountID, "wallet:")) {
				if norm.Strategy != trade.StrategyMarket {
					writeError(w, 400, "use a market swap or an explicitly authorized Solana trigger")
					return
				}
				wallet := strings.TrimPrefix(strings.TrimPrefix(norm.AccountID, "@"), "wallet:")
				var ok bool
				orderCtx, ok = h.manualSwapContext(w, r, token, wallet, norm)
				if !ok {
					return
				}
			} else {
				stepTarget := "trade:" + norm.Venue
				if strings.HasPrefix(norm.AccountID, "@wallet:") || strings.HasPrefix(norm.AccountID, "wallet:") {
					stepTarget = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(norm.AccountID), "@wallet:"), "wallet:")
				}
				var ok bool
				orderCtx, ok = h.requireStepUpCtx(w, r, token, "execute", stepTarget)
				if !ok {
					return
				}
			}
		}
		plan, err := svc.SubmitOrder(orderCtx, req)
		if errors.Is(err, trade.ErrReviewRequired) {
			m := tradeexec.ManualSwapFrom(orderCtx)
			h.requestSwapApproval(w, r, token, norm, m)
			return
		}
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		writeJSON(w, 200, plan)

	case strings.HasPrefix(rel, "orders/") && strings.HasSuffix(rel, "/cancel"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "orders/"), "/cancel")
		plan, err := svc.CancelPlan(ctx, id)
		if err != nil {
			if errors.Is(err, trade.ErrPlanNotFound) {
				writeError(w, 404, "order plan not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, plan)

	case strings.HasPrefix(rel, "orders/") && !strings.Contains(strings.TrimPrefix(rel, "orders/"), "/"):
		if r.Method != http.MethodPatch {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "orders/")
		var upd trade.PlanPriceUpdate
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &upd) {
			return
		}
		plan, err := svc.UpdatePlanPrices(ctx, id, upd)
		if err != nil {
			if errors.Is(err, trade.ErrPlanNotFound) {
				writeError(w, 404, "order plan not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, plan)

	case rel == "evaluate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		sum, err := svc.EvaluateActive(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, sum)

	case rel == "policy":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in trade.RiskPolicy
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		saved, err := svc.UpdatePolicy(ctx, in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, saved)

	case rel == "drawdown":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		total, unrealized, venues, err := h.store.ComputePortfolioEquitySnapshot(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		status, err := svc.ReadDrawdown(ctx, total, unrealized, venues)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, status)

	case rel == "drawdown/reset":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		status, err := h.store.ResetPortfolioDrawdownBreaker(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, status)

	case rel == "kill":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			Active bool   `json:"active"`
			Reason string `json:"reason"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		killCtx := ctx
		if !in.Active {
			// Clearing global emergency freeze/kill switch requires owner step-up when owner auth is configured.
			if h.hasAnyOwnerAuth(ctx) {
				var ok bool
				killCtx, ok = h.requireStepUpCtx(w, r, token, "unfreeze", "global")
				if !ok {
					return
				}
			}
		}
		ks, err := h.store.syncGlobalKill(killCtx, in.Active, in.Reason, "owner")
		if err != nil {
			writeStopError(w, ks, nil)
			return
		}
		writeJSON(w, 200, ks)

	case rel == "jupiter/quote":
		h.handleJupiterQuoteAPI(w, r, token, "")

	case rel == "paper/account":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var upd trade.PaperAccountUpdate
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &upd) {
			return
		}
		acc, err := svc.UpdatePaperAccount(ctx, upd)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, acc)

	case rel == "paper/reset":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			InitialCapitalUSD float64 `json:"initialCapitalUsd"`
		}
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
		}
		acc, err := svc.ResetPaperAccount(ctx, in.InitialCapitalUSD)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, acc)

	case rel == "paper/mark":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		updated, err := svc.MarkPaperPositions(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		snap, sErr := svc.GetSnapshot(ctx)
		if sErr != nil {
			writeJSON(w, 200, map[string]any{"marked": updated})
			return
		}
		writeJSON(w, 200, map[string]any{"marked": updated, "paperAccount": snap.PaperAccount, "paperPositions": snap.PaperPositions, "paperSpotBalances": snap.PaperSpotBalances, "paperFunding": snap.PaperFunding})

	case rel == "paper/funding":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		payments, err := svc.ListPaperFunding(ctx, 100)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"funding": payments, "count": len(payments)})

	case strings.HasPrefix(rel, "paper/positions/") && strings.HasSuffix(rel, "/tpsl"):
		if r.Method != http.MethodPatch {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "paper/positions/"), "/tpsl")
		var upd trade.PaperPositionTPSLUpdate
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &upd) {
			return
		}
		pos, err := svc.UpdatePaperPositionTPSL(ctx, id, upd)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, pos)

	case strings.HasPrefix(rel, "paper/positions/") && strings.HasSuffix(rel, "/close"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "paper/positions/"), "/close")
		var in struct {
			Quantity float64 `json:"quantity"`
		}
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
		}
		pos, err := svc.ClosePaperPosition(ctx, id, in.Quantity)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, pos)

	case strings.HasPrefix(rel, "paper/positions/") && strings.HasSuffix(rel, "/reverse"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "paper/positions/"), "/reverse")
		pos, err := svc.ReversePaperPosition(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, pos)

	case rel == "solana/triggers" || strings.HasPrefix(rel, "solana/triggers/"):
		h.handleSolanaTriggersAPI(w, r, token, rel, svc)

	case rel == "bots":
		switch r.Method {
		case http.MethodGet:
			bots, err := svc.ListBots(ctx)
			if err != nil {
				writeError(w, 500, "trade bots unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"bots": bots, "count": len(bots)})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in trade.CreateBotRequest
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			botCtx := ctx
			acct := strings.TrimSpace(in.AccountID)
			if acct != "" && !strings.EqualFold(acct, trade.ExecutionModePaper) {
				stepTarget := "bot:" + strings.TrimSpace(in.Venue)
				if strings.HasPrefix(acct, "@wallet:") || strings.HasPrefix(acct, "wallet:") {
					stepTarget = strings.TrimPrefix(strings.TrimPrefix(acct, "@wallet:"), "wallet:")
				}
				var ok bool
				botCtx, ok = h.requireStepUpCtx(w, r, token, "bot", stepTarget)
				if !ok {
					return
				}
			}
			bot, err := svc.CreateBot(botCtx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, bot)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "bots/"):
		rest := strings.TrimPrefix(rel, "bots/")
		if strings.Contains(rest, "/") {
			parts := strings.SplitN(rest, "/", 2)
			if len(parts) != 2 || parts[0] == "" {
				writeError(w, 404, "unknown bot route")
				return
			}
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			botCtx := ctx
			if strings.EqualFold(parts[1], "start") {
				if existing, lErr := svc.ListBots(ctx); lErr == nil {
					for _, b := range existing {
						if b.ID == parts[0] && b.AccountID != "" && !strings.EqualFold(b.AccountID, trade.ExecutionModePaper) {
							stepTarget := "bot:" + b.Venue
							if strings.HasPrefix(b.AccountID, "@wallet:") || strings.HasPrefix(b.AccountID, "wallet:") {
								stepTarget = strings.TrimPrefix(strings.TrimPrefix(b.AccountID, "@wallet:"), "wallet:")
							}
							var ok bool
							botCtx, ok = h.requireStepUpCtx(w, r, token, "bot", stepTarget)
							if !ok {
								return
							}
							break
						}
					}
				}
			}
			bot, err := svc.SetBotStatus(botCtx, parts[0], parts[1])
			if err != nil {
				if errors.Is(err, trade.ErrBotNotFound) {
					writeError(w, 404, "trade bot not found")
					return
				}
				if errors.Is(err, trade.ErrKillSwitchActive) {
					writeError(w, 403, err.Error())
					return
				}
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, bot)
			return
		}
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		deleted, err := svc.DeleteBot(ctx, rest)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "trade bot not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": rest})

	default:
		writeError(w, 404, "unknown trade operation")
	}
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
	return svc.GetSnapshot(ctx)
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
		if snap, err := ts.GetSnapshot(ctx); err == nil {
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

// draftPaperTradeOrderArgs restricts AI/MCP draft_trade_order strictly to simulated paper parameters.
// Live accountId, executionMode, agentId, botId, and source fields are rejected by DisallowUnknownFields.
type draftPaperTradeOrderArgs struct {
	Venue           string  `json:"venue,omitempty"`
	Symbol          string  `json:"symbol"`
	Interval        string  `json:"interval,omitempty"`
	Strategy        string  `json:"strategy,omitempty"`
	Side            string  `json:"side"`
	Quantity        float64 `json:"quantity"`
	EntryPrice      float64 `json:"entryPrice,omitempty"`
	StopPrice       float64 `json:"stopPrice,omitempty"`
	TargetPrice     float64 `json:"targetPrice,omitempty"`
	ATRMultiplier   float64 `json:"atrMultiplier,omitempty"`
	GridLower       float64 `json:"gridLower,omitempty"`
	GridUpper       float64 `json:"gridUpper,omitempty"`
	GridLevels      int     `json:"gridLevels,omitempty"`
	Slices          int     `json:"slices,omitempty"`
	IntervalSeconds int     `json:"intervalSeconds,omitempty"`
	AgentNote       string  `json:"agentNote,omitempty"`
}

func (a draftPaperTradeOrderArgs) toPaperOrderRequest() trade.OrderRequest {
	return trade.OrderRequest{
		Venue:           a.Venue,
		Symbol:          a.Symbol,
		Interval:        a.Interval,
		Mode:            trade.ModeAIAgent,
		Strategy:        a.Strategy,
		Side:            a.Side,
		Quantity:        a.Quantity,
		AccountID:       trade.ExecutionModePaper,
		ExecutionMode:   trade.ExecutionModePaper,
		Source:          trade.SourceAIAgent,
		EntryPrice:      a.EntryPrice,
		StopPrice:       a.StopPrice,
		TargetPrice:     a.TargetPrice,
		ATRMultiplier:   a.ATRMultiplier,
		GridLower:       a.GridLower,
		GridUpper:       a.GridUpper,
		GridLevels:      a.GridLevels,
		Slices:          a.Slices,
		IntervalSeconds: a.IntervalSeconds,
		AgentNote:       a.AgentNote,
	}
}

func previewDraftTradeOrder(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	var args draftPaperTradeOrderArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return agents.Draft{}, err
	}
	norm, err := trade.NormalizeOrderRequest(args.toPaperOrderRequest())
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
	var args draftPaperTradeOrderArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	req := args.toPaperOrderRequest()
	svc, err := s.tradeService()
	if err != nil {
		return nil, err
	}
	return svc.SubmitOrder(ctx, req)
}

// reviewVenueOrder keeps HTTP authentication here. The selected adapter builds
// and consumes the exact order that was presented to the account owner.
func (h *HTTPHandler) reviewVenueOrder(w http.ResponseWriter, r *http.Request, token string, norm trade.OrderRequest, key, market string) (context.Context, string, bool) {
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
