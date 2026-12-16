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

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
)

var errGlobalKillSwitchActive = errors.New("global kill switch is active")

type tradeMarketVenueKey struct{}

func withTradeMarketVenue(ctx context.Context, venue string) context.Context {
	if strings.TrimSpace(venue) == "" {
		return ctx
	}
	return context.WithValue(ctx, tradeMarketVenueKey{}, strings.TrimSpace(venue))
}

func tradeMarketVenueFromCtx(ctx context.Context, fallback string) string {
	if ctx != nil {
		if v, ok := ctx.Value(tradeMarketVenueKey{}).(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return fallback
}

func init() {
	tradeGlobalKillActiveHook = func(ctx context.Context, s *Store) bool {
		return s.isGlobalKillActive(ctx)
	}
}

func (s *Store) tradeService() (*trade.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.tradeMu.Lock()
	if s.tradeSvc != nil {
		svc := s.tradeSvc
		s.tradeMu.Unlock()
		return svc, nil
	}
	svc, err := trade.NewService(trade.Config{
		DataDir:     s.dir,
		FixtureMode: s.providerFixture,
		Now:         s.now,
		MarketReader: func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error) {
			md, mErr := s.marketDataService()
			if mErr != nil {
				return nil, mErr
			}
			effVenue := venue
			if strings.EqualFold(venue, marketdata.VenueHyperliquid) || strings.EqualFold(venue, marketdata.VenueLighter) {
				effVenue = tradeMarketVenueFromCtx(ctx, venue)
			}
			series, cErr := md.GetCandles(ctx, effVenue, symbol, interval, marketdata.TransformOptions{Style: marketdata.StyleStandard}, limit)
			if cErr != nil {
				return nil, cErr
			}
			return series.Candles, nil
		},
		BookReader:     s.readTopOfBookForTrade,
		FastLaneReader: s.hyperliquidFastLaneTelemetry,
		FundingRateReader: func(ctx context.Context, venue, symbol string) (float64, bool) {
			md := s.loadedMarketDataService()
			if md == nil {
				return 0, false
			}
			effVenue := venue
			if strings.EqualFold(venue, marketdata.VenueHyperliquid) || strings.EqualFold(venue, marketdata.VenueLighter) {
				effVenue = tradeMarketVenueFromCtx(ctx, venue)
			}
			instruments, iErr := md.ListInstruments(ctx, effVenue)
			if iErr != nil || len(instruments) == 0 {
				return 0, false
			}
			want := strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(symbol), "-PERP"), "-USD"), "-USDC"))
			for _, inst := range instruments {
				cand := strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(inst.Symbol), "-PERP"), "-USD"), "-USDC"))
				base := strings.ToUpper(strings.TrimSpace(inst.Base))
				if cand == want || base == want || strings.EqualFold(inst.Symbol, symbol) {
					rate8h := inst.Funding8hRate
					if rate8h == 0 && inst.FundingRate != 0 {
						rate8h = inst.FundingRate * 8.0
					}
					if !math.IsNaN(rate8h) && !math.IsInf(rate8h, 0) && rate8h != 0 {
						return rate8h * 10000.0, true
					}
					return 0, false
				}
			}
			return 0, false
		},
		ExternalKillActive: s.isExternalKillActiveForTrade,
		ExecutionProfile: func() string {
			if rt := s.stage4Runtime(); rt != nil {
				return string(rt.profile)
			}
			return "off"
		},
		LiveExecutor:    s.executeLiveTradeRoute,
		LiveModifier:    s.modifyLiveTradeRoute,
		LiveCanceler:    s.cancelLiveTradeRoute,
		ScriptEvaluator: s.evaluateFasedScriptBot,
		AgentEvaluator:  s.evaluateAIAgentBot,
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
				payload, _ := json.Marshal(map[string]any{
					"fillId":         fill.ID,
					"planId":         fill.PlanID,
					"positionId":     fill.PositionID,
					"venue":          fill.Venue,
					"symbol":         fill.Symbol,
					"side":           fill.Side,
					"strategy":       fill.Strategy,
					"liquidity":      fill.Liquidity,
					"quantity":       fill.Quantity,
					"price":          fill.Price,
					"notionalUsd":    fill.NotionalUSD,
					"feeUsd":         fill.FeeUSD,
					"realizedPnlUsd": fill.RealizedPnLUSD,
					"reduceOnly":     fill.ReduceOnly,
					"note":           fill.Note,
					"simulated":      true,
					"executionMode":  trade.ExecutionModePaper,
					"createdAt":      fill.CreatedAt,
				})
				_ = tEng.EmitEvent(ctx, "trade.fill", string(payload))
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
			qty := pos.Quantity
			if qty <= 0 {
				qty = 0
			}
			initialRiskUSD := pos.InitialRiskUSD
			stopPx := pos.InitialStopPrice
			if stopPx <= 0 {
				stopPx = pos.StopPrice
			}
			if initialRiskUSD <= 0 && stopPx > 0 && pos.EntryPrice > 0 && qty > 0 {
				initialRiskUSD = math.Abs(pos.EntryPrice-stopPx) * qty
			}
			initialRiskUSD = math.Round(initialRiskUSD*100) / 100
			pnlR := 0.0
			if initialRiskUSD > 0 {
				pnlR = math.Round((netPnL/initialRiskUSD)*100) / 100
			}
			maeUSD, mfeUSD := trade.PaperPositionExcursionUSD(pos, qty)
			outcome := desk.OutcomeClosedFlat
			if netPnL > 0.0001 {
				outcome = desk.OutcomeClosedWin
			} else if netPnL < -0.0001 {
				outcome = desk.OutcomeClosedLoss
			}
			createdMs := pos.OpenedAt
			if createdMs > 0 && createdMs < 1_000_000_000_000 {
				createdMs *= 1000
			}
			updatedMs := pos.ClosedAt
			if updatedMs <= 0 {
				updatedMs = pos.UpdatedAt
			}
			if updatedMs > 0 && updatedMs < 1_000_000_000_000 {
				updatedMs *= 1000
			}
			venue := strings.TrimSpace(pos.Venue)
			if venue == "" || strings.EqualFold(venue, "paper") {
				venue = marketdata.VenueHyperliquid
			}
			sym := strings.TrimSpace(pos.Symbol)
			if !strings.EqualFold(venue, marketdata.VenueSolana) {
				sym = strings.ToUpper(sym)
			}
			defaultReason := "Paper position closed"
			if pos.Status == "partial" {
				defaultReason = "Paper partial close"
			} else if pos.Status == "liquidated" {
				defaultReason = "Paper position liquidated"
			}
			_, _ = ds.UpsertExternalJournalEntry(ctx, desk.JournalEntry{
				ID:             "paper_" + pos.ID,
				CycleID:        "paper_engine",
				TicketID:       pos.ID,
				Seat:           desk.SeatID("paper"),
				Source:         "paper",
				Venue:          venue,
				Symbol:         sym,
				ScriptID:       "paper",
				Side:           strings.ToUpper(pos.Side),
				Mode:           "paper",
				Outcome:        outcome,
				Score:          8.0,
				EntryPrice:     pos.EntryPrice,
				StopPrice:      stopPx,
				TargetPrice:    pos.TargetPrice,
				ExitPrice:      exitPrice,
				Quantity:       qty,
				InitialRiskUSD: initialRiskUSD,
				RiskUSD:        initialRiskUSD,
				FeeUSD:         pos.FeesUSD,
				PnLUSD:         math.Round(netPnL*100) / 100,
				PnLR:           pnlR,
				MAEUSD:         maeUSD,
				MFEUSD:         mfeUSD,
				ExpectedAvgR:   pnlR,
				SetupTag:       "paper",
				Reason:         nonEmpty(reason, defaultReason),
				CreatedAt:      createdMs,
				ClosedAt:       updatedMs,
				UpdatedAt:      updatedMs,
			})
		},
	})
	if err != nil {
		s.tradeMu.Unlock()
		return nil, err
	}
	s.tradeSvc = svc
	s.tradeMu.Unlock()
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
	s.automationMu.Lock()
	initialized := s.automationSvc != nil
	existing := s.automationSvc
	s.automationMu.Unlock()
	if initialized {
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
	s.custodyMu.Lock()
	sockPath := strings.TrimSpace(s.custodySocketPath)
	loaded := s.custodySvc != nil || s.custodyClient != nil
	s.custodyMu.Unlock()
	if !loaded && sockPath == "" {
		return false
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return false
	}
	gf, err := cs.GetGlobalFreeze(ctx)
	return err == nil && gf.Active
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

func (s *Store) syncCustodyGlobalFreeze(ctx context.Context, active bool, reason, actor string) error {
	if s == nil {
		return nil
	}
	s.custodyMu.Lock()
	sockPath := strings.TrimSpace(s.custodySocketPath)
	loaded := s.custodySvc != nil || s.custodyClient != nil
	s.custodyMu.Unlock()
	if !loaded && sockPath == "" {
		return nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		if !active {
			return errors.New("custody signer unavailable; cannot clear global freeze")
		}
		return nil
	}
	_, err = cs.SetGlobalFreeze(ctx, active, reason, actor)
	return err
}

func (s *Store) syncTradeKill(ctx context.Context, active bool, reason, actor string) {
	if s == nil {
		return
	}
	if !active && s.loadedOrExistingTradeService() == nil {
		return
	}
	ts, err := s.tradeService()
	if err != nil || ts == nil {
		return
	}
	if active {
		_ = ts.SyncExternalKill(ctx, reason, actor)
		return
	}
	_, _ = ts.SetKillSwitch(ctx, false, reason, actor)
}

func (s *Store) syncGlobalKill(ctx context.Context, active bool, reason, actor string) (trade.KillState, error) {
	ts, err := s.tradeService()
	if err != nil {
		return trade.KillState{}, err
	}
	if active {
		_ = s.syncCustodyGlobalFreeze(ctx, true, reason, actor)
		s.syncTasksKill(ctx, true, reason, actor)
		if autoSvc, aErr := s.automationService(); aErr == nil {
			_, _ = autoSvc.SetState(ctx, automation.StateActionKill, reason, actor)
		}
		return ts.SetKillSwitch(ctx, true, reason, actor)
	}
	if err := s.syncCustodyGlobalFreeze(ctx, false, reason, actor); err != nil {
		return trade.KillState{}, err
	}
	s.syncTasksKill(ctx, false, reason, actor)
	if autoSvc := s.loadedOrExistingAutomationService(); autoSvc != nil {
		_, _ = autoSvc.SetState(ctx, automation.StateActionUnkill, reason, actor)
	}
	return ts.SetKillSwitch(ctx, false, reason, actor)
}

func (h *HTTPHandler) tradeAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "trade", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.tradeService()
	if err != nil {
		writeError(w, 500, "trade engine unavailable")
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/trade/"), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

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
		h.store.custodyMu.Lock()
		custodyActive := h.store.custodySvc != nil || h.store.custodyClient != nil || strings.TrimSpace(h.store.custodySocketPath) != ""
		h.store.custodyMu.Unlock()
		if custodyActive {
			if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
				if gf, gErr := cs.GetGlobalFreeze(ctx); gErr == nil && gf.Active {
					snap.KillSwitchActive = true
				}
			}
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
		orderCtx := ctx
		if norm.ExecutionMode == trade.ExecutionModeLive {
			// Human HTTP live orders can NEVER claim bot/ai_agent mode to skip step-up confirmation.
			if norm.Mode == trade.ModeBot || norm.Mode == trade.ModeAIAgent || norm.BotID != "" || norm.AgentID != "" || norm.Source == trade.SourceBot || norm.Source == trade.SourceAIAgent {
				writeError(w, 403, "autonomous bot/agent modes cannot be invoked via manual order HTTP endpoint")
				return
			}
			req.Mode = trade.ModeManual
			if strings.EqualFold(norm.Venue, marketdata.VenueLighter) && strings.HasPrefix(strings.ToLower(strings.TrimPrefix(strings.TrimSpace(norm.AccountID), "@")), "venue:") {
				if vRec, _, ok := h.store.resolveLighterCustodyV2Account(ctx, norm.AccountID); ok && vRec != nil {
					if _, gErr := h.store.checkLighterAccountTradingGuard(ctx, vRec.ID); gErr != nil {
						writeHyperliquidExecError(w, gErr)
						return
					}
					if strings.EqualFold(vRec.Network, "testnet") {
						orderCtx = withTradeMarketVenue(orderCtx, marketdata.VenueLighterTestnet)
						req.MarketVenue = marketdata.VenueLighterTestnet
					}
					needsImmediateLive := norm.Strategy == trade.StrategyMarket ||
						norm.Strategy == trade.StrategyLimit ||
						norm.Strategy == trade.StrategyStopMarket ||
						norm.Strategy == trade.StrategyStopLimit ||
						norm.Strategy == trade.StrategyTrailingATR ||
						norm.Strategy == trade.StrategyDCA ||
						norm.Strategy == trade.StrategyTWAP ||
						norm.Strategy == trade.StrategyBracket ||
						norm.Strategy == trade.StrategyChaseLimit ||
						norm.Strategy == trade.StrategyIceberg
					if needsImmediateLive {
						hasOwner := h.hasAnyOwnerAuth(ctx)
						sessHash := tokenHash(token)
						presented := h.presentedStepUpDigest(r, token, "lighter-sign", vRec.ID)
						prepQty := norm.Quantity
						prepStrategy := norm.Strategy
						prepTIF := norm.TimeInForce
						prepTriggerPrice := norm.TriggerPrice
						prepTriggerIsMarket := norm.TriggerIsMarket
						prepTPSL := norm.TPSL
						prepPrice := norm.EntryPrice
						if norm.Strategy == trade.StrategyDCA || norm.Strategy == trade.StrategyTWAP {
							slices := norm.Slices
							if slices <= 0 {
								slices = 1
							}
							prepQty = norm.Quantity / float64(slices)
							prepStrategy = trade.StrategyMarket
						} else if norm.Strategy == trade.StrategyIceberg {
							prepQty = math.Min(norm.ClipSize, norm.Quantity)
							prepStrategy = trade.StrategyLimit
							if prepTIF == "" {
								prepTIF = "gtc"
							}
						} else if norm.Strategy == trade.StrategyChaseLimit {
							prepStrategy = trade.StrategyLimit
							prepTIF = "alo"
							bid, ask, _ := h.store.readTopOfBookForTrade(orderCtx, marketdata.VenueLighter, norm.Symbol)
							markFallback := prepPrice
							if bid <= 0 && ask <= 0 && markFallback <= 0 {
								if md, mErr := h.store.marketDataService(); mErr == nil && md != nil {
									readV := tradeMarketVenueFromCtx(orderCtx, marketdata.VenueLighter)
									if ser, cErr := md.GetCandles(orderCtx, readV, norm.Symbol, norm.Interval, marketdata.TransformOptions{Style: marketdata.StyleStandard}, 4); cErr == nil && len(ser.Candles) > 0 {
										markFallback = ser.Candles[len(ser.Candles)-1].Close
									}
								}
							}
							if chasePx := trade.ComputeChaseLimitPrice(norm.Side, bid, ask, markFallback, norm.ChaseOffsetBps, norm.ChaseMaxPrice); chasePx > 0 {
								prepPrice = chasePx
							}
						} else if norm.Strategy == trade.StrategyTrailingATR || (norm.Strategy == trade.StrategyBracket && norm.EntryPrice == 0) {
							prepStrategy = trade.StrategyMarket
						} else if norm.Strategy == trade.StrategyBracket && norm.EntryPrice > 0 {
							prepStrategy = trade.StrategyLimit
						} else if norm.Strategy == trade.StrategyStopMarket || norm.Strategy == trade.StrategyStopLimit {
							prepStrategy = "trigger"
							if prepTriggerPrice <= 0 && norm.StopPrice > 0 {
								prepTriggerPrice = norm.StopPrice
							}
							prepTriggerIsMarket = norm.Strategy == trade.StrategyStopMarket
							if strings.TrimSpace(prepTPSL) == "" {
								prepTPSL = "sl"
							}
						}
						if prepStrategy == trade.StrategyMarket && norm.Strategy != trade.StrategyMarket {
							prepPrice = 0
						}
						if prepStrategy == "trigger" && prepTriggerIsMarket {
							prepPrice = 0
						}
						hasAttachedTPSL := (norm.TargetPrice > 0 || norm.StopPrice > 0 || len(norm.TakeProfitLegs) > 0) && prepTPSL == "" && norm.Strategy != trade.StrategyStopMarket && norm.Strategy != trade.StrategyStopLimit
						if hasAttachedTPSL {
							batchReq := buildTPSLBatchRequest(norm, prepQty, prepPrice, prepStrategy, prepTIF, "")
							batchKind := ltPrepKindGrouped
							if strings.EqualFold(batchReq.Grouping, "na") {
								batchKind = ltPrepKindBatchOrder
							}
							var (
								prep *lighterPreparedAction
								pOK  bool
							)
							if strings.TrimSpace(norm.PrepareID) != "" || presented != "" {
								prep, pOK = h.store.lookupLighterPrepared(sessHash, vRec.ID, batchKind, norm.PrepareID, presented, "")
							}
							if !pOK {
								if strings.TrimSpace(norm.PrepareID) != "" {
									writeError(w, 400, "prepared action missing or expired; prepare again")
									return
								}
								var bErr error
								prep, bErr = h.store.prepareLighterBatchOrderAction(ctx, sessHash, vRec.ID, batchReq, hasOwner)
								if bErr != nil {
									writeHyperliquidExecError(w, bErr)
									return
								}
								h.store.storeLighterPrepared(prep)
							}
							if prep.RequiresStepUp || (hasOwner && presented != "") {
								if presented == "" {
									writeLighterStepUpRequired(w, vRec.ID, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
									return
								}
								var stepOK bool
								orderCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", vRec.ID, prep.BindingDigest)
								if !stepOK {
									return
								}
							}
							h.store.consumeLighterPrepared(prep.ID)
							orderCtx = withPreparedLighterOrder(orderCtx, prep)
						} else {
							prepReq := HyperliquidOrderPrepareRequest{
								Symbol:          norm.Symbol,
								Side:            norm.Side,
								Quantity:        prepQty,
								Price:           prepPrice,
								OrderType:       prepStrategy,
								Strategy:        prepStrategy,
								Leverage:        norm.Leverage,
								MarginMode:      norm.MarginMode,
								ReduceOnly:      norm.ReduceOnly,
								TimeInForce:     prepTIF,
								TriggerPrice:    prepTriggerPrice,
								TriggerIsMarket: prepTriggerIsMarket,
								TPSL:            prepTPSL,
							}
							prep, pOK := h.store.lookupLighterPrepared(sessHash, vRec.ID, ltPrepKindOrder, norm.PrepareID, presented, "")
							if !pOK {
								if strings.TrimSpace(norm.PrepareID) != "" {
									writeError(w, 400, "prepared action missing or expired; prepare again")
									return
								}
								var pErr error
								prep, pErr = h.store.prepareLighterOrderAction(ctx, sessHash, vRec.ID, prepReq, ltPrepKindOrder, hasOwner, 0, nil)
								if pErr != nil {
									writeHyperliquidExecError(w, pErr)
									return
								}
								h.store.storeLighterPrepared(prep)
							}
							if prep.RequiresStepUp || (hasOwner && presented != "") {
								if presented == "" {
									writeLighterStepUpRequired(w, vRec.ID, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
									return
								}
								var stepOK bool
								orderCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", vRec.ID, prep.BindingDigest)
								if !stepOK {
									return
								}
							}
							h.store.consumeLighterPrepared(prep.ID)
							orderCtx = withPreparedLighterOrder(orderCtx, prep)
						}
					} else {
						estPx := norm.EntryPrice
						if estPx <= 0 && norm.GridUpper > 0 && norm.GridLower > 0 {
							estPx = (norm.GridLower + norm.GridUpper) / 2
						}
						if pErr := h.store.validateVenueAccountOrderPolicy(ctx, *vRec, norm, norm.Quantity*estPx); pErr != nil {
							writeHyperliquidExecError(w, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr))
							return
						}
						var stepOK bool
						orderCtx, stepOK = h.requireStepUpCtx(w, r, token, "lighter-sign", vRec.ID)
						if !stepOK {
							return
						}
					}
				} else {
					stepTarget := "trade:" + norm.Venue
					var ok bool
					orderCtx, ok = h.requireStepUpCtx(w, r, token, "execute", stepTarget)
					if !ok {
						return
					}
				}
			} else if strings.EqualFold(norm.Venue, marketdata.VenueHyperliquid) && strings.HasPrefix(strings.ToLower(strings.TrimPrefix(strings.TrimSpace(norm.AccountID), "@")), "venue:") {
				if vRec, _, ok := h.store.resolveHyperliquidCustodyV2Account(ctx, norm.AccountID); ok && vRec != nil {
					if _, gErr := h.store.checkHyperliquidAccountTradingGuard(ctx, vRec.ID); gErr != nil {
						writeHyperliquidExecError(w, gErr)
						return
					}
					if strings.EqualFold(vRec.Network, "testnet") {
						orderCtx = withTradeMarketVenue(orderCtx, marketdata.VenueHyperliquidTestnet)
						req.MarketVenue = marketdata.VenueHyperliquidTestnet
					}
					needsImmediateLive := norm.Strategy == trade.StrategyMarket ||
						norm.Strategy == trade.StrategyLimit ||
						norm.Strategy == trade.StrategyStopMarket ||
						norm.Strategy == trade.StrategyStopLimit ||
						norm.Strategy == trade.StrategyTrailingATR ||
						norm.Strategy == trade.StrategyDCA ||
						norm.Strategy == trade.StrategyTWAP ||
						norm.Strategy == trade.StrategyBracket ||
						norm.Strategy == trade.StrategyChaseLimit ||
						norm.Strategy == trade.StrategyIceberg
					if needsImmediateLive {
						hasOwner := h.hasAnyOwnerAuth(ctx)
						sessHash := tokenHash(token)
						presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", vRec.ID)
						prepQty := norm.Quantity
						prepStrategy := norm.Strategy
						prepTIF := norm.TimeInForce
						prepTriggerPrice := norm.TriggerPrice
						prepTriggerIsMarket := norm.TriggerIsMarket
						prepTPSL := norm.TPSL
						prepPrice := norm.EntryPrice
						if norm.Strategy == trade.StrategyDCA || norm.Strategy == trade.StrategyTWAP {
							slices := norm.Slices
							if slices <= 0 {
								slices = 1
							}
							prepQty = norm.Quantity / float64(slices)
							prepStrategy = trade.StrategyMarket
						} else if norm.Strategy == trade.StrategyIceberg {
							prepQty = math.Min(norm.ClipSize, norm.Quantity)
							prepStrategy = trade.StrategyLimit
							if prepTIF == "" {
								prepTIF = "gtc"
							}
						} else if norm.Strategy == trade.StrategyChaseLimit {
							prepStrategy = trade.StrategyLimit
							prepTIF = "alo"
							bid, ask, _ := h.store.readTopOfBookForTrade(orderCtx, marketdata.VenueHyperliquid, norm.Symbol)
							markFallback := prepPrice
							if bid <= 0 && ask <= 0 && markFallback <= 0 {
								if md, mErr := h.store.marketDataService(); mErr == nil && md != nil {
									readV := tradeMarketVenueFromCtx(orderCtx, marketdata.VenueHyperliquid)
									if ser, cErr := md.GetCandles(orderCtx, readV, norm.Symbol, norm.Interval, marketdata.TransformOptions{Style: marketdata.StyleStandard}, 4); cErr == nil && len(ser.Candles) > 0 {
										markFallback = ser.Candles[len(ser.Candles)-1].Close
									}
								}
							}
							if chasePx := trade.ComputeChaseLimitPrice(norm.Side, bid, ask, markFallback, norm.ChaseOffsetBps, norm.ChaseMaxPrice); chasePx > 0 {
								prepPrice = chasePx
							}
						} else if norm.Strategy == trade.StrategyTrailingATR || (norm.Strategy == trade.StrategyBracket && norm.EntryPrice == 0) {
							prepStrategy = trade.StrategyMarket
						} else if norm.Strategy == trade.StrategyBracket && norm.EntryPrice > 0 {
							prepStrategy = trade.StrategyLimit
						} else if norm.Strategy == trade.StrategyStopMarket || norm.Strategy == trade.StrategyStopLimit {
							prepStrategy = "trigger"
							if prepTriggerPrice <= 0 && norm.StopPrice > 0 {
								prepTriggerPrice = norm.StopPrice
							}
							prepTriggerIsMarket = norm.Strategy == trade.StrategyStopMarket
							if strings.TrimSpace(prepTPSL) == "" {
								prepTPSL = "sl"
							}
						}
						if prepStrategy == trade.StrategyMarket && norm.Strategy != trade.StrategyMarket {
							prepPrice = 0
						}
						if prepStrategy == "trigger" && prepTriggerIsMarket {
							// Leave prepPrice = 0 so prepareHLOrderAction applies the ±1.5% slippage cushion
							// around prepTriggerPrice so fast-moving market triggers cross the book reliably.
							prepPrice = 0
						}
						hasAttachedTPSL := (norm.TargetPrice > 0 || norm.StopPrice > 0 || len(norm.TakeProfitLegs) > 0) && prepTPSL == "" && norm.Strategy != trade.StrategyStopMarket && norm.Strategy != trade.StrategyStopLimit
						if hasAttachedTPSL {
							batchReq := buildTPSLBatchRequest(norm, prepQty, prepPrice, prepStrategy, prepTIF, norm.VaultAddress)
							var (
								prep *hlPreparedAction
								pOK  bool
							)
							if strings.TrimSpace(norm.PrepareID) != "" || presented != "" {
								prep, pOK = h.store.lookupHLPrepared(sessHash, vRec.ID, hlPrepKindBatchOrder, norm.PrepareID, presented, "")
							}
							if !pOK {
								if strings.TrimSpace(norm.PrepareID) != "" {
									writeError(w, 400, "prepared action missing or expired; prepare again")
									return
								}
								var bErr error
								prep, _, bErr = h.store.prepareHLBatchOrderAction(ctx, sessHash, vRec.ID, batchReq, hasOwner)
								if bErr != nil {
									writeHyperliquidExecError(w, bErr)
									return
								}
								h.store.storeHLPrepared(prep)
							}
							if prep.RequiresStepUp || (hasOwner && presented != "") {
								if presented == "" {
									writeHyperliquidStepUpRequired(w, vRec.ID, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
									return
								}
								var stepOK bool
								orderCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", vRec.ID, prep.BindingDigest)
								if !stepOK {
									return
								}
							}
							h.store.consumeHLPrepared(prep.ID)
							orderCtx = withPreparedHLOrder(orderCtx, prep)
						} else {
							prepReq := HyperliquidOrderPrepareRequest{
								Symbol:          norm.Symbol,
								Side:            norm.Side,
								Quantity:        prepQty,
								Price:           prepPrice,
								OrderType:       prepStrategy,
								Strategy:        prepStrategy,
								Leverage:        norm.Leverage,
								MarginMode:      norm.MarginMode,
								ReduceOnly:      norm.ReduceOnly,
								TimeInForce:     prepTIF,
								TriggerPrice:    prepTriggerPrice,
								TriggerIsMarket: prepTriggerIsMarket,
								TPSL:            prepTPSL,
								Grouping:        norm.Grouping,
								VaultAddress:    norm.VaultAddress,
							}
							wantFP := hlOrderRequestFingerprint(vRec.ID, hlPrepKindOrder, 0, prepReq)
							prep, pOK := h.store.lookupHLPrepared(sessHash, vRec.ID, hlPrepKindOrder, norm.PrepareID, presented, wantFP)
							if !pOK {
								if strings.TrimSpace(norm.PrepareID) != "" {
									writeError(w, 400, "prepared action missing or expired; prepare again")
									return
								}
								var pErr error
								prep, _, pErr = h.store.prepareHLOrderAction(ctx, sessHash, vRec.ID, prepReq, hlPrepKindOrder, 0, hasOwner, nil)
								if pErr != nil {
									writeHyperliquidExecError(w, pErr)
									return
								}
								h.store.storeHLPrepared(prep)
							}
							if prep.RequiresStepUp || (hasOwner && presented != "") {
								if presented == "" {
									writeHyperliquidStepUpRequired(w, vRec.ID, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
									return
								}
								var stepOK bool
								orderCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", vRec.ID, prep.BindingDigest)
								if !stepOK {
									return
								}
							}
							h.store.consumeHLPrepared(prep.ID)
							orderCtx = withPreparedHLOrder(orderCtx, prep)
						}
					} else {
						estPx := norm.EntryPrice
						if estPx <= 0 && norm.GridUpper > 0 && norm.GridLower > 0 {
							estPx = (norm.GridLower + norm.GridUpper) / 2
						}
						if pErr := h.store.validateVenueAccountOrderPolicy(ctx, *vRec, norm, norm.Quantity*estPx); pErr != nil {
							writeHyperliquidExecError(w, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr))
							return
						}
						var stepOK bool
						orderCtx, stepOK = h.requireStepUpCtx(w, r, token, "hyperliquid-sign", vRec.ID)
						if !stepOK {
							return
						}
					}
				} else {
					stepTarget := "trade:" + norm.Venue
					var ok bool
					orderCtx, ok = h.requireStepUpCtx(w, r, token, "execute", stepTarget)
					if !ok {
						return
					}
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
			m, _ := orderCtx.Value(manualSwapKey{}).(*manualSwap)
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
		status, err := h.store.EvaluatePortfolioDrawdown(ctx)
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
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, ks)

	case rel == "accounts":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		accounts := h.store.tradeAccountsView(ctx)
		writeJSON(w, 200, map[string]any{"accounts": accounts, "count": len(accounts)})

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

func previewDraftTradeOrder(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	var args draftPaperTradeOrderArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return approvalDraft{}, err
	}
	norm, err := trade.NormalizeOrderRequest(args.toPaperOrderRequest())
	if err != nil {
		return approvalDraft{}, err
	}
	payload, _ := json.Marshal(norm)
	return approvalDraft{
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
