package trade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

// TradeNotification describes a structured trading lifecycle alert emitted by Service.
type TradeNotification struct {
	Severity  string
	Tone      string
	Category  string
	EventKey  string
	Sound     string
	Venue     string
	Symbol    string
	Title     string
	Body      string
	DedupeKey string
}

// Config wires injected market data, external kill check, live execution router, and alert callback for Service.
type Config struct {
	PaperGeneration    uint64
	ReviewedHistory    PaperHistory
	DataDir            string
	FixtureMode        bool
	Now                func() time.Time
	DepthReader        func(context.Context, string, string) (marketdata.Instrument, marketdata.OrderBookSnapshot, error)
	MarketReader       func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error)
	BookReader         func(ctx context.Context, venue, symbol string) (bestBid, bestAsk float64, ok bool)
	PaperInstrument    func(context.Context, string, string) marketdata.Instrument
	FastLaneReader     func() *FastLaneTelemetry
	ExternalKillActive func(ctx context.Context) bool
	PauseTrading       func(context.Context, string) error
	ExecutionProfile   func() string
	BindAccount        func(context.Context, OrderRequest) (AccountScope, error)
	OnVerifiedFill     func(context.Context, Effect) bool

	LiveExecutor          func(ctx context.Context, req OrderRequest, refPrice float64) (LiveExecReceipt, error)
	LiveModifier          func(ctx context.Context, plan OrderPlan, newPrice, newQty float64) (LiveExecReceipt, error)
	RefreshTimedOrder     func(context.Context, OrderPlan) error
	LiveCanceler          func(ctx context.Context, plan OrderPlan) error
	StrategyTask          func(context.Context, TradeBot, string, string) (TradeBot, error)
	ScriptEvaluator       func(ctx context.Context, bot TradeBot, candles []marketdata.Candle) (signal string, side string, note string, err error)
	AgentEvaluator        func(ctx context.Context, bot TradeBot, candles []marketdata.Candle) (signal string, side string, note string, err error)
	LookupPrediction      func(context.Context, string) (PredictionRisk, string, bool, error)
	OnTradeNotification   func(ctx context.Context, n TradeNotification)
	OnPaperPositionClosed func(ctx context.Context, pos PaperPosition, exitPrice float64, reason string) error
	OnPaperFill           func(ctx context.Context, fill PaperFill) error
	SymbolAliasResolver   func(venue, symbol string) []string
}

// Service coordinates unified order routing, deterministic risk enforcement,
// global kill switch, and Go-managed advanced order strategies cleanly.
type Service struct {
	fencedPaper               bool
	cfg                       Config
	store                     *store
	now                       func() time.Time
	stopMu                    sync.Mutex
	valuationAt               atomic.Int64
	liveInFlight              atomic.Int64
	opMu                      sync.Mutex
	watchMu                   sync.RWMutex
	watch                     *paperWatchIndex
	paperMTMFlushInterval     time.Duration
	paperTickFastShortCircuit atomic.Int64
	paperTickSlowPath         atomic.Int64
	paperMTMBatchFlushes      atomic.Int64
	hookMu                    sync.RWMutex
	onPaperStateChanged       func()
}

// SetPaperStateChangedHook registers a non-blocking callback fired whenever open paper
// positions or active simulated plans change so Core can reconcile live FeedHub leases.
func (s *Service) SetPaperStateChangedHook(fn func()) {
	if s == nil {
		return
	}
	s.hookMu.Lock()
	s.onPaperStateChanged = fn
	s.hookMu.Unlock()
}

func (s *Service) notifyPaperStateChanged() {
	if s == nil {
		return
	}
	s.hookMu.RLock()
	fn := s.onPaperStateChanged
	s.hookMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// NewService opens isolated <dataDir>/trade/trade.sqlite storage.
func NewService(cfg Config) (*Service, error) {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	st, err := openStore(cfg.DataDir, nowFn)
	if err != nil {
		return nil, err
	}
	svc := &Service{
		cfg:                   cfg,
		store:                 st,
		now:                   nowFn,
		paperMTMFlushInterval: defaultPaperMTMFlushInterval,
	}
	st.onMutate = svc.invalidatePaperWatch
	if err := svc.recoverReservations(context.Background()); err != nil {
		_ = st.close()
		return nil, err
	}
	if err := svc.RecoverPendingFills(context.Background()); err != nil && !errors.Is(err, ErrExecutionUncertain) {
		_ = st.close()
		return nil, err
	}
	// Only consult the local projection for outstanding reservation digests.
	if cfg.LookupPrediction != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := svc.RecoverPredictions(ctx, cfg.LookupPrediction)
		cancel()
		if err != nil {
			_ = svc.Close()
			return nil, err
		}
	}
	return svc, nil
}

// Close flushes any pending batched paper mark updates and closes trade.sqlite cleanly.
func (s *Service) Close() error {
	if s == nil || s.store == nil {
		return nil
	}
	cCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	s.flushDirtyPaperMarks(cCtx)
	cancel()
	return s.store.close()
}

// IsKillSwitchActive checks the persisted trade kill state without locking opMu
// or cascading into external services.
func (s *Service) IsKillSwitchActive(ctx context.Context) bool {
	if s == nil || s.store == nil {
		return false
	}
	ks, err := s.store.getKill(ctx)
	return err != nil || ks.Active
}

func (s *Service) isKillHalted(ctx context.Context) (bool, KillState, error) {
	ks, err := s.store.getKill(ctx)
	if err != nil {
		return false, KillState{}, err
	}
	if ks.Active {
		return true, ks, nil
	}
	if s.cfg.ExternalKillActive != nil && s.cfg.ExternalKillActive(ctx) {
		return true, KillState{Active: true, Reason: "external kill switch active", UpdatedBy: "external", UpdatedAt: s.now().UTC().Unix()}, nil
	}
	return false, ks, nil
}

func (s *Service) refreshPolicyDay(ctx context.Context) (RiskPolicy, error) {
	pol, err := s.store.getPolicy(ctx)
	if err != nil {
		return RiskPolicy{}, err
	}
	if rollPolicyDay(&pol, s.now().UTC().Format(time.DateOnly)) {
		if err := s.store.savePolicy(ctx, pol); err != nil {
			return RiskPolicy{}, err
		}
	}
	return pol, nil
}

func (p *RiskPolicy) clearDrawdownTrip() {
	p.DrawdownTripped = false
	p.DrawdownTrippedAt = 0
	p.DrawdownTrippedReason = ""
	p.DrawdownSizingScale = 1
}

// rollPolicyDay is shared by the ordinary refresh and the loss transaction.
func rollPolicyDay(pol *RiskPolicy, today string) bool {
	if strings.TrimSpace(pol.DrawdownAction) == "" {
		pol.DrawdownAction = DrawdownActionPauseAll
	}
	if !pol.DrawdownTripped && pol.DrawdownSizingScale <= 0 {
		pol.DrawdownSizingScale = 1
	}
	// A clock correction across midnight must never mint a second budget.
	if pol.DailyLossDay >= today {
		return false
	}
	pol.DailyLossDay = today
	pol.Simulation = SimulationUsage{}
	pol.DailyLossUSD = 0
	pol.DailyNotionalUSD = 0
	pol.DailyPeakEquityUSD = 0
	pol.DrawdownMembership = ""
	pol.CapitalCheckpoint = CapitalCheckpoint{}
	pol.clearDrawdownTrip()
	return true
}

func (s *Service) readCandles(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error) {
	if s.cfg.MarketReader == nil {
		return nil, errors.New("market reader unavailable")
	}
	asOf := s.now().Unix()
	rows, err := s.cfg.MarketReader(ctx, venue, symbol, interval, limit)
	if err != nil {
		return nil, err
	}
	bars, err := marketdata.ForwardCandles(rows, interval, asOf, s.now().Unix(), limit)
	if err == nil && len(bars) == 0 {
		return nil, errors.New("no observation available at decision time")
	}
	return bars, err
}

func roundUSD(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func pricePnL(side string, qty, entry, mark float64) float64 {
	if qty <= 0 || entry <= 0 || mark <= 0 {
		return 0
	}
	if side == SideSell {
		return roundUSD6((entry - mark) * qty)
	}
	return roundUSD6((mark - entry) * qty)
}

func calcUnrealizedPnL(side string, qty, entry, mark float64) float64 {
	return roundUSD(pricePnL(side, qty, entry, mark))
}

func oppositeSide(side string) string {
	if strings.EqualFold(strings.TrimSpace(side), SideSell) {
		return SideBuy
	}
	return SideSell
}

func (s *Service) execLiveLeg(ctx context.Context, p OrderPlan, side string, qty, refPrice float64, reduceOnly bool) (LiveExecReceipt, error) {
	if s.cfg.LiveExecutor == nil {
		return LiveExecReceipt{}, errors.New("live execution router is not configured")
	}
	return s.cfg.LiveExecutor(ctx, OrderRequest{
		Venue:           p.Venue,
		MarketVenue:     p.MarketVenue,
		Symbol:          p.Symbol,
		Interval:        p.Interval,
		Mode:            p.Mode,
		Strategy:        StrategyMarket,
		Side:            side,
		Quantity:        qty,
		AccountID:       p.AccountID,
		ExpectedNetwork: p.ExecutionNetwork,
		ExpectedPolicy:  p.WalletPolicy,
		TaskMaxUSD:      p.TaskMaxUSD,
		TaskLossUSD:     p.TaskLossUSD,
		ExecutionMode:   ExecutionModeLive,
		Source:          p.Source,
		BotID:           p.BotID,
		AgentID:         p.AgentID,
		EntryPrice:      refPrice,
		Leverage:        p.Leverage,
		MarginMode:      p.MarginMode,
		TimeInForce:     p.TimeInForce,
		ReduceOnly:      reduceOnly,
		TriggerPrice:    p.TriggerPrice,
		TriggerIsMarket: p.TriggerIsMarket,
		TPSL:            p.TPSL,
		Grouping:        p.Grouping,
		VaultAddress:    p.VaultAddress,
	}, refPrice)
}

func recordVenueOrderID(plan *OrderPlan, oid string) {
	clean := strings.TrimSpace(oid)
	if plan == nil || clean == "" {
		return
	}
	plan.VenueOrderID = clean
	rememberOrderID(plan, clean)
}

func rememberOrderID(plan *OrderPlan, clean string) {
	if clean != "" && !slices.Contains(plan.VenueOrderIDs, clean) {
		plan.VenueOrderIDs = append(plan.VenueOrderIDs, clean)
	}
}

func uniquePlanVenueOrderIDs(plan OrderPlan) []string {
	seen := make(map[string]struct{}, len(plan.VenueOrderIDs)+1)
	out := make([]string, 0, len(plan.VenueOrderIDs)+1)
	primary := strings.TrimSpace(plan.VenueOrderID)
	for i := 0; i <= len(plan.VenueOrderIDs); i++ {
		clean := primary
		if i < len(plan.VenueOrderIDs) {
			clean = strings.TrimSpace(plan.VenueOrderIDs[i])
		}
		if clean == "" {
			continue
		}
		if (plan.Strategy == StrategyIceberg || plan.Strategy == StrategyTWAP || plan.Strategy == StrategyDCA || plan.Strategy == StrategyGrid) && clean != primary {
			continue
		}
		if _, replaced := plan.ReplacedOrderIDs[clean]; replaced {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

// A working entry may fill during cancellation. Never target its protection,
// even if the last fill snapshot was empty. A reduce-only order can itself
// be the explicit target of a manual cancellation.
func (p OrderPlan) protectiveLeg(id string) bool {
	if id == p.StopOrderID {
		return true
	}
	for _, leg := range p.TakeProfitLegs {
		if id == leg.VenueOrderID {
			return true
		}
	}
	return false
}

func (s *Service) cancelWorkingLegs(ctx context.Context, p OrderPlan) error {
	if p.Simulated {
		return nil
	}
	oids := uniquePlanVenueOrderIDs(p)
	if len(oids) == 0 && p.ExchangeManaged {
		return errors.New("managed order has no verified order ID")
	}
	if len(oids) > 0 && s.cfg.LiveCanceler == nil {
		return errors.New("live canceler unavailable")
	}
	if len(oids) == 0 {
		return nil
	}
	var errs []error
	for _, oid := range oids {
		if !p.ReduceOnly && p.protectiveLeg(oid) {
			continue
		}
		leg := p
		leg.VenueOrderID = oid
		if cErr := s.cfg.LiveCanceler(ctx, leg); cErr != nil {
			errs = append(errs, cErr)
		}
	}
	return errors.Join(errs...)
}

// Only the rung transition is shared with deferred receipts. Price selection,
// partial quantities and realized P&L belong to their respective fill paths.
func (p *OrderPlan) advanceGrid(idx int, side string) {
	p.GridLevelFilled[idx] = true
	p.GridFills++
	next, other := idx+1, SideSell
	if side == SideSell {
		next, other = idx-1, SideBuy
	}
	if next >= 0 && next < len(p.GridLevelSides) {
		p.GridLevelSides[next] = other
		p.GridLevelFilled[next] = false
	}
	if p.GridFills >= p.GridLevels {
		p.Status = StatusCompleted
	}
}

func (p *OrderPlan) gridReady(mark float64) bool {
	if len(p.GridLevelPrices) != p.GridLevels || len(p.GridLevelSides) != p.GridLevels || len(p.GridLevelFilled) != p.GridLevels {
		ref := p.EntryPrice
		if ref <= 0 {
			ref = mark
		}
		initGridLevels(p, ref)
	}
	return p.GridFills < p.GridLevels && p.GridLevels > 0 && len(p.GridLevelPrices) == p.GridLevels && len(p.GridLevelSides) == p.GridLevels && len(p.GridLevelFilled) == p.GridLevels
}

func (p *OrderPlan) gridFill(idx int, side string, qty, price, mark, realized float64, reduce bool) *TradeNotification {
	if reduce {
		p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + realized)
		p.FilledQty = math.Max(0, p.FilledQty-qty)
		if p.FilledQty == 0 {
			p.AvgFillPrice = 0
		}
	} else {
		prev := p.FilledQty * p.AvgFillPrice
		p.FilledQty = math.Min(p.Quantity, p.FilledQty+qty)
		if p.FilledQty > 0 {
			p.AvgFillPrice = (prev + qty*price) / p.FilledQty
		}
	}
	p.advanceGrid(idx, side)
	p.UnrealizedPnLUSD = 0
	if p.FilledQty > 0 && p.AvgFillPrice > 0 {
		p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, mark)
	}
	return &TradeNotification{Severity: "info", Tone: "success", Category: "fill", EventKey: "fills", Sound: "fill", Venue: p.Venue, Symbol: p.Symbol,
		Title: fmt.Sprintf("Grid %s filled: %s (%d/%d)", strings.ToUpper(side), p.Symbol, p.GridFills, p.GridLevels),
		Body:  fmt.Sprintf("%.6g @ %.4f", qty, price)}
}

func initGridLevels(plan *OrderPlan, refPrice float64) {
	if plan == nil || plan.GridLevels <= 0 || plan.GridUpper <= plan.GridLower {
		return
	}
	n := plan.GridLevels
	prices := make([]float64, n)
	sides := make([]string, n)
	filled := make([]bool, n)
	if n == 1 {
		prices[0] = (plan.GridLower + plan.GridUpper) / 2
	} else {
		step := (plan.GridUpper - plan.GridLower) / float64(n-1)
		for i := 0; i < n; i++ {
			prices[i] = plan.GridLower + float64(i)*step
		}
	}
	armedAny := false
	for i, lvl := range prices {
		if plan.Side == SideSell {
			if lvl >= refPrice {
				sides[i] = SideSell
				armedAny = true
			}
		} else {
			if lvl <= refPrice {
				sides[i] = SideBuy
				armedAny = true
			}
		}
	}
	if !armedAny {
		if plan.Side == SideSell {
			sides[n-1] = SideSell
		} else {
			sides[0] = SideBuy
		}
	}
	plan.GridLevelPrices = prices
	plan.GridLevelSides = sides
	plan.GridLevelFilled = filled
}

type submitOrderPreflight struct {
	reviewed   *PaperReview
	depth      *paperDepth
	batchSlots int
	batchUSD   float64
	scope      AccountScope
	req        OrderRequest
	candles    []marketdata.Candle
	markPrice  float64
	refPrice   float64
	riskPrice  float64
	notional   float64
	atr        float64
	hasATR     bool
}

// Reject obsolete selectors before reading prices or creating deferred plans.
// Core supplies the current venue, signer and permission checks.
func (s *Service) bindAccount(ctx context.Context, req OrderRequest) (AccountScope, error) {
	if strings.HasPrefix(req.AccountID, "plugin:") || (req.ExecutionMode == ExecutionModePaper && req.AccountID != ExecutionModePaper) {
		return AccountScope{}, errors.New("execution account unavailable; select an account again")
	}
	if s.cfg.BindAccount == nil {
		return AccountScope{}, nil
	}
	scope, err := s.cfg.BindAccount(ctx, req)
	if err != nil {
		return AccountScope{}, err
	}
	if req.ExecutionMode == ExecutionModeLive && (scope.Network == "" || scope.PolicyID == "" || req.ExpectedNetwork != "" && scope.Network != req.ExpectedNetwork) {
		return AccountScope{}, errors.New("unverified account environment")
	}
	return scope, nil
}

// SubmitOrder validates risk limits and kill switch, initializes the strategy plan,
// and stores it in trade.sqlite. Execution remains strictly paper/simulated unless explicitly gated.
func (s *Service) SubmitOrder(ctx context.Context, rawReq OrderRequest) (OrderPlan, error) {
	return s.submitOrder(ctx, rawReq, nil)
}
func (s *Service) submitOrder(ctx context.Context, rawReq OrderRequest, reviewed *PaperReview) (OrderPlan, error) {
	req, err := NormalizeOrderRequest(rawReq)
	var scope AccountScope
	if err == nil {
		scope, err = s.bindAccount(ctx, req)
		if err == nil && s.cfg.BindAccount != nil && req.ExecutionMode == ExecutionModeLive {
			req.ExpectedNetwork, req.ExpectedPolicy = scope.Network, scope.PolicyID
			market := marketdata.EffectiveVenue(req.Venue, scope.Network)
			if req.MarketVenue != "" && req.MarketVenue != market {
				return OrderPlan{}, errors.New("market and execution network mismatch")
			}
			req.MarketVenue = market
		}
	}
	if err != nil {
		return OrderPlan{}, err
	}

	var candles []marketdata.Candle
	var markPrice float64
	var depth *paperDepth
	venue := firstNonEmpty(req.MarketVenue, req.Venue)
	dataFailure := func(err error) error {
		return fmt.Errorf("%s · %s · %w. Order blocked. Check Data Health in Exchanges.", req.Symbol, venue, err)
	}
	if req.PaperModel == "depth" {
		depth, err = s.paperBook(ctx, req)
		if err != nil {
			return OrderPlan{}, dataFailure(err)
		}
		markPrice = (depth.book.Bids[0].Price + depth.book.Asks[0].Price) / 2
	} else if s.cfg.MarketReader != nil {
		candles, err = s.readCandles(ctx, venue, req.Symbol, req.Interval, 64)
		if err != nil && !(req.ReduceOnly && req.ExecutionMode == ExecutionModeLive && req.EntryPrice > 0 && req.Strategy == StrategyLimit) {
			return OrderPlan{}, dataFailure(err)
		}
		if len(candles) > 0 {
			markPrice = candles[len(candles)-1].Close
		}
	} else if req.Strategy == StrategyTrailingATR {
		return OrderPlan{}, errors.New("market reader required for trailing_atr strategy")
	}

	if req.Strategy == StrategyChaseLimit {
		req.EntryPrice = s.chasePrice(ctx, firstNonEmpty(req.MarketVenue, req.Venue), req.Symbol, req.Side, req.ChaseOffsetBps, req.ChaseMaxPrice)
		if !isFinitePositive(req.EntryPrice) {
			return OrderPlan{}, errors.New("Chase Limit requires a current, valid order book")
		}
	}
	refPrice := req.EntryPrice
	if refPrice <= 0 {
		refPrice = markPrice
	}
	if !isFinitePositive(refPrice) {
		return OrderPlan{}, errors.New("unable to determine reference price; specify entryPrice")
	}
	if markPrice <= 0 {
		markPrice = refPrice
	}
	// Never allow a caller-supplied low entryPrice to understate live order notional relative to markPrice.
	riskPrice := refPrice
	if req.ExecutionMode == ExecutionModeLive {
		riskPrice = ExecutionRiskPrice(req, max(markPrice, riskPrice))
	}
	if req.Strategy == StrategyMarket && isFinitePositive(markPrice) {
		refPrice = markPrice
	}

	if req.ExecutionMode == ExecutionModePaper && req.Strategy == StrategyScaled {
		riskPrice = scaledPrice(req.GridLower, req.GridUpper)
	}
	if depth != nil {
		riskPrice = depth.riskPrice(req)
	}
	pre := submitOrderPreflight{reviewed: reviewed, depth: depth, scope: scope,
		req:       req,
		candles:   candles,
		markPrice: markPrice,
		refPrice:  refPrice,
		riskPrice: riskPrice,
		notional:  req.Quantity * riskPrice,
	}
	if req.Strategy == StrategyTrailingATR {
		pre.atr, pre.hasATR = ComputeATR14(candles)
		if !pre.hasATR {
			return OrderPlan{}, errors.New("insufficient candle history to compute ATR(14)")
		}
	}

	reject := func(cause error) (OrderPlan, error) {
		if !errors.Is(cause, ErrReviewRequired) {
			title := "Order rejected"
			if errors.Is(cause, ErrExecutionUncertain) {
				title = "Order awaiting reconciliation"
			}
			s.emitTradeAlert(ctx, TradeNotification{Severity: "warn", Tone: "error", Category: "reject", EventKey: "rejections", Sound: "error", Venue: req.Venue, Symbol: req.Symbol, Title: fmt.Sprintf("%s: %s %s", title, strings.ToUpper(req.Side), req.Symbol), Body: cause.Error()})
		}
		return OrderPlan{}, cause
	}
	plan, execReq, execRef, needsLiveExec, err := s.prepareSubmitOrder(ctx, pre)
	if err != nil {
		return reject(err)
	}
	if plan.Reused {
		return plan, nil
	}
	if needsLiveExec {
		ctx = s.dispatchContext(ctx, plan, plan.ID, execReq.Side, execReq.Quantity, execReq.ReduceOnly)
		defer s.liveInFlight.Add(-1)
		receipt, liveErr := s.cfg.LiveExecutor(ctx, execReq, execRef)
		commitCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer finish()
		if liveErr != nil {
			return reject(s.store.failedDispatch(commitCtx, plan.ID, liveErr, receipt.hasEffect()))
		}
		if err := validateReceipt(plan, receipt); err != nil {
			return OrderPlan{}, err
		}
		pre.req.Quantity = plan.Quantity
		plan.UpdatedAt = s.now().Unix()
		applyLiveSubmitReceipt(&plan, pre, receipt)
		savedPlan, cErr := s.commitSubmittedOrder(commitCtx, plan)
		if cErr != nil {
			return OrderPlan{}, cErr
		}

		statusWord := "submitted"
		if receipt.Immediate {
			statusWord = "filled"
		}
		px := savedPlan.AvgFillPrice
		if px <= 0 {
			px = savedPlan.EntryPrice
		}
		if !strings.EqualFold(savedPlan.Venue, "hyperliquid") && !strings.EqualFold(savedPlan.Venue, "lighter") {
			s.emitTradeAlert(ctx, TradeNotification{
				Severity:  "info",
				Tone:      "success",
				Category:  "fill",
				EventKey:  "fills",
				Sound:     "fill",
				Venue:     savedPlan.Venue,
				Symbol:    savedPlan.Symbol,
				Title:     fmt.Sprintf("%s %s: %s", strings.ToUpper(savedPlan.Side), statusWord, savedPlan.Symbol),
				Body:      fmt.Sprintf("%.6g @ %.4f (%s)", savedPlan.Quantity, px, savedPlan.Strategy),
				DedupeKey: "live-plan:" + savedPlan.ID + ":" + savedPlan.VenueOrderID,
			})
		}
		return savedPlan, nil
	}

	savedPlan, cErr := s.commitPreparedOrder(ctx, plan, pre)
	if cErr != nil {
		return reject(cErr)
	}
	return savedPlan, nil
}

func (s *Service) prepareSubmitOrderLocked(ctx context.Context, pre submitOrderPreflight) (OrderPlan, OrderRequest, float64, bool, error) {
	_, req, err := s.orderRiskLocked(ctx, pre, true)
	if err != nil {
		return OrderPlan{}, OrderRequest{}, 0, false, err
	}
	if req.Strategy == StrategyBracket {
		if err := validateBracketPrices(req.Side, pre.refPrice, req.StopPrice, req.TargetPrice); err != nil {
			return OrderPlan{}, OrderRequest{}, 0, false, err
		}
	}

	id, err := newPlanID()
	if err != nil {
		return OrderPlan{}, OrderRequest{}, 0, false, err
	}
	nowSec := s.now().UTC().Unix()
	plan := OrderPlan{PaperModel: req.PaperModel,
		ID:                id,
		Venue:             req.Venue,
		MarketVenue:       strings.TrimSpace(req.MarketVenue),
		Symbol:            req.Symbol,
		Interval:          req.Interval,
		Mode:              req.Mode,
		Strategy:          req.Strategy,
		Side:              req.Side,
		Status:            StatusActive,
		Simulated:         req.ExecutionMode != ExecutionModeLive,
		AccountID:         req.AccountID,
		ExecutionNetwork:  req.ExpectedNetwork,
		CancelAfterMinute: req.CancelAfterMinute,
		WalletPolicy:      req.ExpectedPolicy,
		TaskMaxUSD:        req.TaskMaxUSD,
		TaskLossUSD:       req.TaskLossUSD,
		ExecutionMode:     req.ExecutionMode,
		Source:            req.Source,
		BotID:             req.BotID,
		AgentID:           req.AgentID,
		Leverage:          req.Leverage,
		MarginMode:        req.MarginMode,
		TimeInForce:       req.TimeInForce,
		ReduceOnly:        req.ReduceOnly,
		TriggerPrice:      req.TriggerPrice,
		TriggerIsMarket:   req.TriggerIsMarket,
		TPSL:              req.TPSL,
		Grouping:          req.Grouping,
		VaultAddress:      req.VaultAddress,
		Quantity:          req.Quantity,
		EntryPrice:        req.EntryPrice,
		StopPrice:         req.StopPrice,
		TargetPrice:       req.TargetPrice,
		TakeProfitLegs:    append([]TakeProfitLeg(nil), req.TakeProfitLegs...),
		BreakevenOnTP1:    req.BreakevenOnTP1,
		ChaseOffsetBps:    req.ChaseOffsetBps,
		ChaseMaxPrice:     req.ChaseMaxPrice,
		ClipSize:          req.ClipSize,
		TrailPercent:      req.TrailPercent,
		ATRMultiplier:     req.ATRMultiplier,
		GridLower:         req.GridLower,
		GridUpper:         req.GridUpper,
		GridLevels:        req.GridLevels,
		Slices:            req.Slices,
		IntervalSeconds:   req.IntervalSeconds,
		MarkPrice:         pre.markPrice,
		StoryID:           req.StoryID,
		ClusterKey:        req.ClusterKey,
		AgentNote:         req.AgentNote,
		CreatedAt:         nowSec,
		UpdatedAt:         nowSec,
	}

	if req.ExecutionMode == ExecutionModeLive {
		if s.cfg.LiveExecutor == nil {
			return OrderPlan{}, OrderRequest{}, 0, false, errors.New("live execution router is not configured; switch account to Paper or enable an execution profile")
		}
		if strings.EqualFold(req.TimeInForce, "fok") {
			return OrderPlan{}, OrderRequest{}, 0, false, fmt.Errorf("timeInForce %q is currently available in Paper mode; live venue support lands in PR 5B.2/5B.3", req.TimeInForce)
		}
		plan.Simulated = false
		switch req.Strategy {
		case StrategyStopMarket, StrategyStopLimit:
			if !strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(req.Venue, marketdata.VenueLighter) {
				return OrderPlan{}, OrderRequest{}, 0, false, fmt.Errorf("strategy %q is currently available in Paper mode and live Hyperliquid/Lighter only", req.Strategy)
			}
			execReq := req
			if execReq.TriggerPrice <= 0 && execReq.StopPrice > 0 {
				execReq.TriggerPrice = execReq.StopPrice
			}
			execReq.TriggerIsMarket = req.Strategy == StrategyStopMarket
			if strings.TrimSpace(execReq.TPSL) == "" {
				execReq.TPSL = "sl"
			}
			plan.TriggerPrice = execReq.TriggerPrice
			plan.TriggerIsMarket = execReq.TriggerIsMarket
			plan.TPSL = execReq.TPSL
			return plan, execReq, pre.refPrice, true, nil
		case StrategyOCO, StrategyScaled, StrategyTrailingPct:
			return OrderPlan{}, OrderRequest{}, 0, false, fmt.Errorf("strategy %q is currently available in Paper mode; live venue support is not enabled", req.Strategy)
		case StrategyMarket, StrategyLimit:
			return plan, req, pre.refPrice, true, nil
		case StrategyBracket:
			if req.EntryPrice == 0 {
				entryReq := req
				entryReq.Strategy = StrategyMarket
				return plan, entryReq, pre.refPrice, true, nil
			}
			if strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) || strings.EqualFold(req.Venue, marketdata.VenueLighter) {
				entryReq := req
				entryReq.Strategy = StrategyLimit
				return plan, entryReq, pre.refPrice, true, nil
			}
			plan.Status = StatusActive
			return plan, OrderRequest{}, 0, false, nil
		case StrategyTrailingATR:
			entryReq := req
			entryReq.Strategy = StrategyMarket
			return plan, entryReq, pre.refPrice, true, nil
		case StrategyGrid:
			if req.EntryPrice == 0 {
				plan.EntryPrice = pre.refPrice
			}
			initGridLevels(&plan, pre.refPrice)
			plan.Status = StatusActive
			return plan, OrderRequest{}, 0, false, nil
		case StrategyDCA, StrategyTWAP:
			sliceReq := req
			sliceReq.Quantity = req.Quantity / float64(req.Slices)
			sliceReq.Strategy = StrategyMarket
			return plan, sliceReq, pre.refPrice, true, nil
		case StrategyChaseLimit:
			if !strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(req.Venue, marketdata.VenueLighter) {
				return OrderPlan{}, OrderRequest{}, 0, false, fmt.Errorf("strategy %q is currently available in Paper mode and live Hyperliquid/Lighter only", req.Strategy)
			}
			chasePx := pre.refPrice
			plan.EntryPrice = chasePx
			plan.TimeInForce = "alo"
			execReq := req
			execReq.Strategy = StrategyLimit
			execReq.EntryPrice = chasePx
			execReq.TimeInForce = "alo"
			return plan, execReq, chasePx, true, nil
		case StrategyIceberg:
			if !strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(req.Venue, marketdata.VenueLighter) {
				return OrderPlan{}, OrderRequest{}, 0, false, fmt.Errorf("strategy %q is currently available in Paper mode and live Hyperliquid/Lighter only", req.Strategy)
			}
			clipQty := math.Min(req.ClipSize, req.Quantity)
			plan.ActiveClipQty = clipQty
			execReq := req
			execReq.Strategy = StrategyLimit
			execReq.Quantity = clipQty
			if execReq.TimeInForce == "" {
				execReq.TimeInForce = "gtc"
			}
			return plan, execReq, pre.refPrice, true, nil
		}
	}

	return plan, OrderRequest{}, 0, false, nil
}

func (s *Service) commitPreparedOrder(ctx context.Context, plan OrderPlan, pre submitOrderPreflight) (OrderPlan, error) {
	notional := plan.Quantity * pre.riskPrice
	var paperRes paperFillResult
	if plan.Simulated {
		inst := s.paperInstrument(marketdata.WithTradeMarketVenue(ctx, plan.MarketVenue), plan.Venue, plan.Symbol, pre.depth)
		plan.Maintenance = inst.Maintenance
		if plan.Strategy == StrategyScaled {
			if err := initScaledLevels(&plan, inst); err != nil {
				return OrderPlan{}, err
			}
		}
	}
	s.opMu.Lock()
	// Paper pricing runs outside the lock. A competing submit may have won.
	if current, err := s.activeStrategy(ctx, pre.req, plan.StrategyTerms); err != nil || current.ID != "" {
		s.opMu.Unlock()
		return current, err
	}
	if pre.reviewed != nil {
		current, e := s.paperSnapshot(ctx, pre.req, pre.candles)
		if e != nil || current != *pre.reviewed || pre.req.Quantity != plan.Quantity {
			s.opMu.Unlock()
			return OrderPlan{}, errors.New("Paper simulation changed, request fresh approval")
		}
	}
	_, checked, err := s.orderRiskLocked(ctx, pre, plan.Status == StatusActive)
	if err != nil || checked.Quantity != plan.Quantity {
		s.opMu.Unlock()
		if err == nil {
			err = ErrRiskRejected
		}
		return OrderPlan{}, err
	}
	if plan.Simulated {
		if plan.PaperModel == "depth" {
			receipt, e := pre.depth.quote(plan, s.now().UnixMilli())
			if e != nil {
				s.opMu.Unlock()
				return OrderPlan{}, e
			}
			plan.Depth = &receipt
		}
		s.flushDirtyPaperMarksLocked(ctx)
	}
	// Allocate and post every leg in one transaction, including scaled
	// submissions. Nothing is published until the policy and plan commit.
	err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		if plan.Simulated {
			var err error
			paperRes, err = s.commitPaperPlanOnSubmitLocked(ctx, tx, &plan, pre.candles, pre.markPrice, pre.refPrice, pre.atr, plan.UpdatedAt)
			if err != nil {
				return err
			}
		}
		if plan.Depth != nil {
			notional = plan.FilledQty * plan.AvgFillPrice
		}
		story, cluster := plan.StoryID, plan.ClusterKey
		if plan.ReduceOnly || notional <= 0 {
			story, cluster = "", ""
		}
		raw, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		if err := s.store.commitRiskTx(ctx, tx, plan, raw, plan.ID, "plan", story, cluster, notional); err != nil {
			return err
		}
		if s.fencedPaper {
			return fencePaperCommit(ctx, tx, plan)
		}
		return nil
	})
	s.opMu.Unlock()
	if err != nil {
		return OrderPlan{}, err
	}
	s.store.notifyMutated()
	if len(paperRes.ClosedPositions) > 0 || len(paperRes.Alerts) > 0 || len(paperRes.Fills) > 0 {
		s.dispatchPaperSideEffects(ctx, paperRes.ClosedPositions, paperRes.Alerts, paperRes.Fills)
	}
	if plan.Simulated {
		s.notifyPaperStateChanged()
	}
	return plan, nil
}

// ExternalLoss identifies one verified execution, independent of local
// connection aliases, delivery time, order ID and notification deduplication.
// Account is the executing address or venue subaccount index. LossE8 is a
// positive realized loss in hundred-millionths of a dollar.
type ExternalLoss struct {
	Venue, Network, Account, Market string
	LocalAccount                    string // local venue binding for per-account limits, never part of fill identity
	FillID, OccurredMS, LossE8      int64
	GrossLossE8                     int64 // before fees, for replaying legacy receipts
	PendingEntry                    bool  // closing fee verified, opening history still missing
}

var ErrLossReconciliation = errors.New("external loss requires venue reconciliation")

// ReconcileDailyLoss accepts overlapping authenticated history pages. Prior
// UTC days have no bearing on today's limits. Future days still fail closed.
func (s *Service) ReconcileDailyLoss(ctx context.Context, event ExternalLoss) error {
	complete := !event.PendingEntry && strings.TrimSpace(event.LocalAccount) != ""
	if event.OccurredMS > 0 && event.OccurredMS < s.now().UTC().Truncate(24*time.Hour).UnixMilli() {
		if complete && event.Network == "testnet" && event.LossE8 > 0 {
			return s.store.applyExternalLoss(ctx, event, s.now(), true)
		}
		return nil
	}
	return s.recordExternalDailyLoss(ctx, event, complete)
}

func (s *Service) RecordExternalDailyLoss(ctx context.Context, event ExternalLoss) error {
	return s.recordExternalDailyLoss(ctx, event, false)
}

func (s *Service) recordExternalDailyLoss(ctx context.Context, event ExternalLoss, allowCorrection bool) error {
	event.Venue = strings.ToLower(strings.TrimSpace(event.Venue))
	event.Network = strings.ToLower(strings.TrimSpace(event.Network))
	event.Account = strings.ToLower(strings.TrimSpace(event.Account))
	event.Market = strings.ToUpper(strings.TrimSpace(event.Market))
	if (event.Venue != marketdata.VenueHyperliquid && event.Venue != marketdata.VenueLighter) ||
		(event.Network != "mainnet" && event.Network != "testnet") || event.Account == "" || event.Market == "" ||
		event.FillID <= 0 || event.OccurredMS <= 0 || event.LossE8 < 0 || (event.LossE8 == 0 && !allowCorrection) {
		return ErrLossReconciliation
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.store.applyExternalLoss(ctx, event, s.now(), false)
}

type tradeFeedKey struct{ v, sym, iv string }

func (s *Service) emitTradeAlert(ctx context.Context, n TradeNotification) {
	if s == nil || s.cfg.OnTradeNotification == nil || strings.TrimSpace(n.Title) == "" {
		return
	}
	n.Severity = strings.TrimSpace(n.Severity)
	if n.Severity == "" {
		n.Severity = "info"
	}
	s.cfg.OnTradeNotification(ctx, n)
}

func (s *Service) fetchCandlesMap(ctx context.Context, plans []OrderPlan) map[tradeFeedKey][]marketdata.Candle {
	cache := make(map[tradeFeedKey][]marketdata.Candle)
	if s.cfg.MarketReader == nil {
		return cache
	}
	for _, p := range plans {
		if p.ExchangeManaged {
			continue
		}
		feedVenue := firstNonEmpty(p.MarketVenue, p.Venue)
		k := tradeFeedKey{feedVenue, p.Symbol, p.Interval}
		if _, ok := cache[k]; ok {
			continue
		}
		if c, err := s.readCandles(ctx, feedVenue, p.Symbol, p.Interval, 64); err == nil {
			cache[k] = c
		} else {
			cache[k] = nil
		}
	}
	return cache
}

func (s *Service) readEvalSnapshot(ctx context.Context) (bool, KillState, []OrderPlan, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	halted, ks, err := s.isKillHalted(ctx)
	if err != nil {
		return false, KillState{}, nil, err
	}
	active, err := s.store.activePlans(ctx)
	if err != nil {
		return false, KillState{}, nil, err
	}
	return halted, ks, active, nil
}

// EvaluateActive evaluates all active multi-strategy plans against fresh market candles
// and enforces global kill-switch flattening without holding opMu across network I/O.
func (s *Service) EvaluateActive(ctx context.Context) (EvaluateSummary, error) {
	halted, ks, active, err := s.readEvalSnapshot(ctx)
	if err != nil {
		return EvaluateSummary{}, err
	}

	var sum EvaluateSummary
	nowSec := s.now().UTC().Unix()
	if halted {
		sum.Halted = true
		if len(active) == 0 {
			return sum, nil
		}
		state, err := s.SetKillSwitch(ctx, true, ks.Reason, ks.UpdatedBy)
		sum.Killed = len(state.PlanIDs)
		return sum, err
	}

	// Process due cancellations even if market history is unavailable.
	var held error
	for _, p := range active {
		if !p.timedLimit() {
			continue
		}
		// Lighter initially acknowledges a client index. Resolve it before
		// claiming a cancellation, then reconcile the asynchronous acknowledgement.
		if p.Venue == "lighter" && s.cfg.RefreshTimedOrder != nil && (p.CancelRequestedAt > 0 || p.VenueOrderID == p.ClientOrderID) {
			if err := s.cfg.RefreshTimedOrder(ctx, p); err != nil {
				held = errors.Join(held, err)
				continue
			}
		}
		if p.CancelRequestedAt == 0 && nowSec-p.SubmittedAt >= 60 {
			_, err := s.cancelPlan(ctx, p.ID, true, "")
			held = errors.Join(held, err)
		}
	}
	candleCache := s.fetchCandlesMap(ctx, active)
	var pendingAlerts []TradeNotification
	var pendingCloses []paperCloseEvent
	var pendingFills []PaperFill
	for _, orig := range active {
		if orig.CancelAfterMinute {
			continue
		}
		if orig.ExchangeManaged {
			continue
		}
		sum.Evaluated++
		feedVenue := firstNonEmpty(orig.MarketVenue, orig.Venue)
		candles := candleCache[tradeFeedKey{feedVenue, orig.Symbol, orig.Interval}]
		if len(candles) == 0 {
			continue
		}

		if orig.Simulated {
			chasePx := s.planChasePrice(ctx, orig)
			s.opMu.Lock()
			cur, gErr := s.store.getPlan(ctx, orig.ID)
			killedNow := s.IsKillSwitchActive(ctx)
			if gErr != nil || cur.Status != StatusActive || cur.ExchangeManaged || killedNow {
				s.opMu.Unlock()
				continue
			}
			step, err := s.stepPaperPlanLocked(ctx, cur, candles, nowSec, chasePx)
			s.opMu.Unlock()
			if err != nil {
				held = errors.Join(held, err)
				continue
			}
			if !step.changed {
				continue
			}
			sum.Updated++
			if step.completed {
				sum.Completed++
			}
			if step.triggered {
				sum.Triggered++
			}
			if step.alert != nil {
				pendingAlerts = append(pendingAlerts, *step.alert)
			}
			pendingCloses = append(pendingCloses, step.closes...)
			pendingFills = append(pendingFills, step.fills...)
			continue
		}

		// Re-check latest persisted state + kill switch briefly under opMu before deciding live execution.
		s.opMu.Lock()
		cur, gErr := s.store.getPlan(ctx, orig.ID)
		killedNow := s.IsKillSwitchActive(ctx)
		if gErr != nil || cur.Status != StatusActive || cur.ExchangeManaged || killedNow {
			s.opMu.Unlock()
			continue
		}
		s.liveInFlight.Add(1)
		s.opMu.Unlock()

		// Recovered plans can predate account checks. Leave unverified legs intact
		// for reconciliation and keep evaluating independent plans.
		if _, err := s.bindAccount(ctx, OrderRequest{AccountID: cur.AccountID, ExecutionMode: cur.ExecutionMode, Venue: cur.Venue, Symbol: cur.Symbol, Mode: cur.Mode, BotID: cur.BotID, AgentID: cur.AgentID, ReduceOnly: cur.ReduceOnly,
			ExpectedNetwork: cur.ExecutionNetwork,
			ExpectedPolicy:  cur.WalletPolicy}); err != nil || (s.cfg.BindAccount != nil && cur.ExecutionNetwork == "") {
			if err == nil {
				err = errors.New("missing recorded execution network")
			}
			s.liveInFlight.Add(-1)
			held = errors.Join(held, fmt.Errorf("plan %s held for reconciliation: %w", cur.ID, err))
			continue
		}
		var attempt legAttempt
		// Live risk is accounted from venue receipts, never in the Paper ledger.
		p, changed, _, completed, triggered, alert := s.stepPlanUnlocked(ctx, cur, candles, nowSec, &attempt)
		if attempt.unresolved != nil {
			s.liveInFlight.Add(-1)
			held = errors.Join(held, attempt.unresolved)
			continue
		}
		if !changed {
			s.liveInFlight.Add(-1)
			continue
		}

		p.UpdatedAt = nowSec
		if p.LastEvaluatedAt == 0 {
			p.LastEvaluatedAt = nowSec
		}

		s.opMu.Lock()
		s.liveInFlight.Add(-1)
		latestCur, lErr := s.store.getPlan(ctx, p.ID)
		if lErr != nil {
			s.opMu.Unlock()
			return sum, lErr
		}
		if latestCur.StopOpen && p.VenueOrderID != "" && p.VenueOrderID != cur.VenueOrderID {
			// A clip or replacement reached the venue after the stop snapshot.
			// Merge just its binding and new ID. Never restore a stale active plan.
			if newID := p.ReplacedOrderIDs[cur.VenueOrderID]; newID == p.VenueOrderID {
				latestCur.replaceOrderID(cur.VenueOrderID, newID)
				if latestCur.stopPending(cur.VenueOrderID) {
					latestCur.StopLegs[cur.VenueOrderID] = "replaced"
				}
			} else {
				recordVenueOrderID(&latestCur, p.VenueOrderID)
			}
			latestCur.ExecutionNetwork, latestCur.VaultAddress, latestCur.VenueAccountIndex = p.ExecutionNetwork, p.VaultAddress, p.VenueAccountIndex
			ids := latestCur.prepareStop(KillState{Reason: latestCur.LastError, UpdatedAt: nowSec})
			saveErr := attempt.save(ctx, s.store, latestCur)
			s.opMu.Unlock()
			if saveErr != nil {
				return sum, saveErr
			}
			if err := s.cancelStopped(ctx, stopWork{p.ID, ids}); err != nil {
				return sum, err
			}
			s.opMu.Lock()
			_, stopErr := s.checkStop(ctx)
			s.opMu.Unlock()
			if stopErr != nil {
				return sum, stopErr
			}
			continue
		}
		// A terminal event or another replacement may have arrived during venue I/O.
		sameOrder := latestCur.VenueOrderID == cur.VenueOrderID || latestCur.VenueOrderID == p.VenueOrderID
		saved := false
		if latestCur.Status == StatusActive && sameOrder && latestCur.FilledQty == cur.FilledQty && latestCur.PendingFilled == cur.PendingFilled && latestCur.SlicesFilled == cur.SlicesFilled && latestCur.ClipsFilled == cur.ClipsFilled && latestCur.GridFills == cur.GridFills {
			if err := attempt.save(ctx, s.store, p); err != nil {
				held = errors.Join(held, err)
			} else {
				saved = true
			}
		} else if attempt.id != "" {
			held = errors.Join(held, ErrExecutionUncertain)
		}
		s.opMu.Unlock()
		if saved && attempt.id != "" && attempt.receipt.VenueOrderID != "" {
			if _, e := s.replayBoundFills(ctx, p.VenueOrderRef(attempt.receipt.VenueOrderID)); e != nil {
				held = errors.Join(held, ErrExecutionUncertain, e)
			}
		}

		if saved {
			sum.Updated++
			if completed {
				sum.Completed++
			}
			if triggered {
				sum.Triggered++
			}
			if alert != nil {
				pendingAlerts = append(pendingAlerts, *alert)
			}
		}
	}

	s.dispatchPaperSideEffects(ctx, pendingCloses, pendingAlerts, pendingFills)
	_, _ = s.MarkPaperPositions(ctx)
	if sum.Completed > 0 || len(pendingCloses) > 0 {
		s.notifyPaperStateChanged()
	}
	return sum, held
}

func (p *OrderPlan) fillNotice(title, body string) *TradeNotification {
	return &TradeNotification{Venue: p.Venue, Symbol: p.Symbol, Title: title, Body: body, Severity: "info", Tone: "success", Sound: "fill", Category: "fill", EventKey: "fills"}
}
func (p *OrderPlan) rejectNotice(title, body string) *TradeNotification {
	return &TradeNotification{Venue: p.Venue, Symbol: p.Symbol, Title: title, Body: body, Severity: "warn", Tone: "error", Sound: "error", Category: "reject", EventKey: "rejections"}
}
func (p *OrderPlan) stopLimitNotice(title, body string) *TradeNotification {
	n := p.fillNotice(title, body)
	n.Category, n.EventKey = "stop", "stops"
	return n
}
func (p *OrderPlan) stopNotice(profit bool, title, body string) *TradeNotification {
	n := p.stopLimitNotice(title, body)
	if profit {
		n.Sound = "win"
	} else {
		n.Severity, n.Tone = "warn", "warn"
	}
	return n
}

func (s *Service) stepPlanUnlocked(ctx context.Context, p OrderPlan, candles []marketdata.Candle, nowSec int64, attempt *legAttempt) (OrderPlan, bool, float64, bool, bool, *TradeNotification) {
	liveLeg := func(side string, qty, price float64, reduce bool) (LiveExecReceipt, error) {

		reduce = reduce || p.ReduceOnly
		r, err := attempt.dispatch(ctx, s, p, reduce, func() (LiveExecReceipt, error) {
			return s.execLiveLeg(s.dispatchContext(ctx, p, "leg:"+p.ID, side, qty, reduce), p, side, qty, price, reduce)
		})
		if err == nil && r.Immediate {
			bindExecution(&p, r)
			p.settleLeg(r.VenueOrderID, side, qty)
		}
		if err == nil && !r.Immediate {
			bindExecution(&p, r)
			recordVenueOrderID(&p, r.VenueOrderID)
			p.TxSignature = r.TxSignature
			p.beginPending(r, qty, side, reduce)
			p.ExchangeManaged = true
			return r, ErrExecutionUncertain
		}
		return r, err
	}
	latest := candles[len(candles)-1]
	p.MarkPrice = latest.Close
	changed := false
	var lossDelta float64
	var completed, triggered bool
	var alert *TradeNotification
	touches := func(px float64) bool {
		return p.Side == SideBuy && latest.Low <= px || p.Side == SideSell && latest.High >= px
	}
	mark := func() {
		u := calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
		if u != p.UnrealizedPnLUSD {
			p.UnrealizedPnLUSD, changed = u, true
		}
	}
	exit := func(px float64, reason string) {
		changed = true
		if !p.Simulated {
			receipt, err := liveLeg(oppositeSide(p.Side), p.FilledQty, px, true)
			if err != nil {
				p.LastError = fmt.Sprintf("%s live exit failed: %v", reason, err)
				return
			}
			if receipt.FilledPrice > 0 {
				px = receipt.FilledPrice
			}
			if receipt.VenueOrderID != "" {
				recordVenueOrderID(&p, receipt.VenueOrderID)
			}
			if receipt.TxSignature != "" {
				p.TxSignature = receipt.TxSignature
			}
			p.LastError = ""
		}
		p.RealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, px)
		p.UnrealizedPnLUSD, p.Status, triggered = 0, StatusTriggered, true
		lossDelta = max(0, -p.RealizedPnLUSD)
		title := fmt.Sprintf("%s %s bracket %s", reason, p.Symbol, p.Side)
		if p.Strategy == StrategyTrailingATR {
			title = "Trailing ATR triggered: " + p.Symbol
		}
		alert = p.stopNotice(reason == "Take profit", title, fmt.Sprintf("Closed @ %.4f (PnL $%.2f)", px, p.RealizedPnLUSD))
	}

	switch p.Strategy {
	case StrategyLimit:
		if !p.Simulated {
			break
		}
		if (p.Side == SideBuy && latest.Low <= p.EntryPrice) || (p.Side == SideSell && latest.High >= p.EntryPrice) {
			p.FilledQty = p.Quantity
			p.AvgFillPrice = p.EntryPrice
			p.Status = StatusFilled
			p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
			completed = true
			changed = true
		}

	case StrategyChaseLimit:
		if p.Simulated || s.cfg.LiveModifier == nil || strings.TrimSpace(p.VenueOrderID) == "" {
			break
		}
		if nowSec-p.LastEvaluatedAt < 3 {
			break
		}
		targetPx := s.planChasePrice(ctx, p)
		if !isFinitePositive(targetPx) {
			break
		}
		if p.EntryPrice > 0 && math.Abs(targetPx-p.EntryPrice)/p.EntryPrice < 0.0005 {
			break
		}
		remQty := math.Max(0, p.Quantity-p.FilledQty)
		if remQty <= 1e-12 {
			break
		}
		// Do not reprice an ambiguous or superseded live leg.
		s.opMu.Lock()
		bound, bindErr := s.store.activeVenuePlan(ctx, p.VenueOrderRef(p.VenueOrderID))
		s.opMu.Unlock()
		if bindErr != nil || bound.ID != p.ID || bound.VenueOrderID != p.VenueOrderID {
			break
		}
		receipt, mErr := attempt.dispatch(ctx, s, p, p.ReduceOnly, func() (LiveExecReceipt, error) { return s.cfg.LiveModifier(ctx, p, targetPx, remQty) })
		if mErr != nil {
			p.LastError = fmt.Sprintf("chase reprice failed: %v", mErr)
			p.LastEvaluatedAt = nowSec
			changed = true
			break
		}
		if receipt.VenueOrderID != "" {
			p.replaceOrderID(p.VenueOrderID, strings.TrimSpace(receipt.VenueOrderID))
		}
		if receipt.ExecTransport != "" {
			p.ExecTransport = receipt.ExecTransport
			p.ExecLatencyMs = receipt.ExecLatencyMs
		}
		// A provider-backed modifier may already have committed a replacement
		// or received fills. Preserve its risk and progress during the chase save.
		if updated, e := s.store.getPlan(ctx, p.ID); e == nil && updated.VenueOrderID == receipt.VenueOrderID && updated.EntryPrice == targetPx {
			p = updated
		}
		p.EntryPrice = targetPx
		p.ReservedPrice = math.Max(p.ReservedPrice, targetPx)
		p.ChaseReprices++
		p.LastError = ""
		p.LastEvaluatedAt = nowSec
		if receipt.Immediate {
			p.Status = StatusFilled
			p.FilledQty = p.Quantity
			p.AvgFillPrice = receipt.FilledPrice
			if p.AvgFillPrice <= 0 {
				p.AvgFillPrice = targetPx
			}
			completed = true
		}
		changed = true

	case StrategyIceberg:
		if p.Simulated || s.cfg.LiveExecutor == nil {
			break
		}
		// Only submit next clip once the previous clip is filled (VenueOrderID cleared by MarkVenueOrderTerminal / OnVenueOrderFilled).
		if strings.TrimSpace(p.VenueOrderID) != "" {
			break
		}
		remQty := math.Max(0, p.Quantity-p.FilledQty)
		if remQty <= 1e-9 {
			p.Status = StatusCompleted
			completed = true
			changed = true
			break
		}
		clipQty := math.Min(p.ClipSize, remQty)
		if clipQty <= 0 {
			clipQty = remQty
		}
		clipReq := OrderRequest{
			Venue:           p.Venue,
			MarketVenue:     p.MarketVenue,
			Symbol:          p.Symbol,
			Interval:        p.Interval,
			Mode:            p.Mode,
			Strategy:        StrategyLimit,
			Side:            p.Side,
			Quantity:        clipQty,
			AccountID:       p.AccountID,
			ExpectedNetwork: p.ExecutionNetwork,
			ExpectedPolicy:  p.WalletPolicy,
			TaskMaxUSD:      p.TaskMaxUSD,
			TaskLossUSD:     p.TaskLossUSD,
			ExecutionMode:   ExecutionModeLive,
			Source:          p.Source,
			BotID:           p.BotID,
			AgentID:         p.AgentID,
			EntryPrice:      p.EntryPrice,
			Leverage:        p.Leverage,
			MarginMode:      p.MarginMode,
			TimeInForce:     p.TimeInForce,
			ReduceOnly:      p.ReduceOnly,
			VaultAddress:    p.VaultAddress,
		}
		receipt, lErr := attempt.dispatch(ctx, s, p, p.ReduceOnly, func() (LiveExecReceipt, error) {

			return s.cfg.LiveExecutor(s.dispatchContext(ctx, p, "leg:"+p.ID, clipReq.Side, clipReq.Quantity, clipReq.ReduceOnly), clipReq, p.EntryPrice)
		})
		if lErr != nil {
			p.LastError = fmt.Sprintf("iceberg next clip failed: %v", lErr)
			changed = true
			break
		}
		p.LastError = ""
		p.ActiveClipQty = clipQty
		if receipt.ExecTransport != "" {
			p.ExecTransport = receipt.ExecTransport
			p.ExecLatencyMs = receipt.ExecLatencyMs
		}
		if receipt.Immediate {
			fillPx := receipt.FilledPrice
			if fillPx <= 0 {
				fillPx = p.EntryPrice
			}
			bindExecution(&p, receipt)
			p.settleLeg(receipt.VenueOrderID, p.Side, clipQty)
			prevNotional := p.FilledQty * p.AvgFillPrice
			p.ClipsFilled++
			p.FilledQty += clipQty
			if p.FilledQty > 0 {
				p.AvgFillPrice = (prevNotional + clipQty*fillPx) / p.FilledQty
			}
			p.VenueOrderID = ""
			if p.Quantity-p.FilledQty <= 1e-9 {
				p.Status = StatusCompleted
				completed = true
			}
		} else if receipt.VenueOrderID != "" {
			bindExecution(&p, receipt)
			recordVenueOrderID(&p, receipt.VenueOrderID)
			p.TxSignature = receipt.TxSignature
			p.beginPending(receipt, clipQty, p.Side, false)
		}
		p.LastEvaluatedAt = nowSec
		changed = true

	case StrategyBracket:
		if p.FilledQty == 0 {
			if (p.Side == SideBuy && latest.Low <= p.EntryPrice) || (p.Side == SideSell && latest.High >= p.EntryPrice) {
				fillPx := p.EntryPrice
				if !p.Simulated {
					receipt, lErr := liveLeg(p.Side, p.Quantity, p.EntryPrice, false)
					if lErr != nil {
						p.LastError = lErr.Error()
						changed = true
						alert = p.rejectNotice(fmt.Sprintf("Bracket entry failed: %s", p.Symbol), lErr.Error())
						break
					}
					if receipt.FilledPrice > 0 {
						fillPx = receipt.FilledPrice
					}
					if receipt.VenueOrderID != "" {
						bindExecution(&p, receipt)
						recordVenueOrderID(&p, receipt.VenueOrderID)
					}
					if receipt.TxSignature != "" {
						p.TxSignature = receipt.TxSignature
					}
					p.LastError = ""
				}
				p.FilledQty = p.Quantity
				p.AvgFillPrice = fillPx
				changed = true
				alert = p.fillNotice(fmt.Sprintf("Bracket entry filled: %s %s", strings.ToUpper(p.Side), p.Symbol), fmt.Sprintf("%.6g @ %.4f", p.FilledQty, fillPx))
			}
		}
		if p.FilledQty == 0 {
			break
		}
		switch {
		case touches(p.StopPrice):
			exit(p.StopPrice, "Stop loss")
		case p.Side == SideBuy && latest.High >= p.TargetPrice || p.Side == SideSell && latest.Low <= p.TargetPrice:
			exit(p.TargetPrice, "Take profit")
		default:
			mark()
		}
	case StrategyTrailingATR:
		atr, ok := ComputeATR14(candles)
		if !ok {
			break
		}
		if touches(p.TrailingStopPrice) {
			exit(p.TrailingStopPrice, "trailing stop")
			break
		}
		offset := atr * p.ATRMultiplier
		next := latest.Close + offset
		if p.Side == SideBuy {
			next = math.Max(p.EntryPrice*0.1, latest.Close-offset)
		}
		if p.Side == SideBuy && next > p.TrailingStopPrice || p.Side == SideSell && (p.TrailingStopPrice == 0 || next < p.TrailingStopPrice) {
			p.TrailingStopPrice, changed = next, true
		}
		mark()

	case StrategyGrid:
		if p.gridReady(latest.Close) {
			sliceQty := p.Quantity / float64(p.GridLevels)
			n := len(p.GridLevelPrices)
			filledIdx := -1
			fillSide := ""
			var fillPx float64
			for i := 0; i < n; i++ {
				side := p.GridLevelSides[i]
				if side == "" || p.GridLevelFilled[i] {
					continue
				}
				lvl := p.GridLevelPrices[i]
				if latest.Low <= lvl && latest.High >= lvl {
					filledIdx = i
					fillSide = side
					fillPx = lvl
					break
				}
			}
			if filledIdx >= 0 {
				reduceOnly := p.FilledQty > 0 && ((p.Side == SideBuy && fillSide == SideSell) || (p.Side == SideSell && fillSide == SideBuy))
				if !p.Simulated {
					p.PendingGrid = filledIdx + 1
					receipt, lErr := liveLeg(fillSide, sliceQty, fillPx, reduceOnly)
					if !p.ExchangeManaged {
						p.PendingGrid = 0
					}
					if lErr != nil {
						p.LastError = fmt.Sprintf("grid live fill failed: %v", lErr)
						changed = true
						break
					}
					if receipt.FilledPrice > 0 {
						fillPx = receipt.FilledPrice
					}
					if receipt.VenueOrderID != "" {
						bindExecution(&p, receipt)
						recordVenueOrderID(&p, receipt.VenueOrderID)
					}
					if receipt.TxSignature != "" {
						p.TxSignature = receipt.TxSignature
					}
					p.LastError = ""
				}
				var realized float64
				if reduceOnly {
					realized = calcUnrealizedPnL(p.Side, math.Min(sliceQty, p.FilledQty), p.AvgFillPrice, fillPx)
					if realized < 0 {
						lossDelta = -realized
					}
				}
				alert = p.gridFill(filledIdx, fillSide, sliceQty, fillPx, latest.Close, realized, reduceOnly)
				completed = p.Status == StatusCompleted
				changed = true
				break
			}
		}
		if p.FilledQty > 0 && p.AvgFillPrice > 0 {
			uPnL := calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
			if uPnL != p.UnrealizedPnLUSD {
				p.UnrealizedPnLUSD = uPnL
				changed = true
			}
		}

	case StrategyDCA, StrategyTWAP:
		if p.SlicesFilled < p.Slices && (p.LastEvaluatedAt == 0 || nowSec-p.LastEvaluatedAt >= int64(p.IntervalSeconds)) {
			sliceQty := p.Quantity / float64(p.Slices)
			execQty := sliceQty
			if p.SlicesFilled+1 >= p.Slices {
				execQty = math.Max(0, p.Quantity-p.FilledQty)
			}
			fillPx := latest.Close
			if !p.Simulated && execQty > 0 {
				receipt, lErr := liveLeg(p.Side, execQty, latest.Close, false)
				if lErr != nil {
					p.LastError = fmt.Sprintf("%s live slice failed: %v", p.Strategy, lErr)
					changed = true
					break
				}
				if receipt.FilledPrice > 0 {
					fillPx = receipt.FilledPrice
				}
				if receipt.VenueOrderID != "" {
					bindExecution(&p, receipt)
					recordVenueOrderID(&p, receipt.VenueOrderID)
				}
				if receipt.TxSignature != "" {
					p.TxSignature = receipt.TxSignature
				}
				p.LastError = ""
			}
			prevNotional := p.FilledQty * p.AvgFillPrice
			p.SlicesFilled++
			if p.SlicesFilled >= p.Slices {
				p.FilledQty = p.Quantity
				p.AvgFillPrice = (prevNotional + execQty*fillPx) / p.Quantity
				p.Status = StatusCompleted
				completed = true
			} else {
				p.FilledQty += execQty
				p.AvgFillPrice = (prevNotional + execQty*fillPx) / p.FilledQty
			}
			p.LastEvaluatedAt = nowSec
			p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
			alert = p.fillNotice(fmt.Sprintf("%s slice %d/%d filled: %s", strings.ToUpper(p.Strategy), p.SlicesFilled, p.Slices, p.Symbol), fmt.Sprintf("%s %.6g @ %.4f", strings.ToUpper(p.Side), execQty, fillPx))
			changed = true
		} else if p.FilledQty > 0 {
			p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
			changed = true
		}
	}

	return p, changed, lossDelta, completed, triggered, alert
}

// CancelPlan cancels an active trade plan without holding opMu across venue cancel I/O.
func (s *Service) CancelPlan(ctx context.Context, id string) (OrderPlan, error) {
	return s.cancelPlan(ctx, id, false, "")
}

// Bind bulk cancellation to the exact working order. Passive marks do not
// change the reviewed terms, but edits, fills and replacement legs do.
func (p OrderPlan) cancelRevision() string {
	p.CancelRevision = ""
	p.UpdatedAt, p.MarkPrice, p.UnrealizedPnLUSD = 0, 0, 0
	raw, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (p OrderPlan) restingPaperEntry() bool {
	return p.Simulated && (p.ExecutionMode == "" || p.ExecutionMode == ExecutionModePaper) &&
		(p.AccountID == "" || p.AccountID == ExecutionModePaper) && p.Status == StatusActive && p.Strategy == StrategyLimit &&
		!p.ReduceOnly && p.TriggerPrice == 0 && p.TPSL == "" && p.StopOrderID == "" && len(p.TakeProfitLegs) == 0 && p.FilledQty == 0
}

func (s *Service) CancelPlanAtRevision(ctx context.Context, id, revision string) (OrderPlan, error) {
	if strings.TrimSpace(revision) == "" {
		return OrderPlan{}, errors.New("missing order revision")
	}
	return s.cancelPlan(ctx, id, false, revision)
}

func (p OrderPlan) timedLimit() bool {
	// A client-to-order binding is not an amendment.
	bound := p.Venue == "lighter" && p.ClientOrderID != "" && len(p.ReplacedOrderIDs) == 1 && p.ReplacedOrderIDs[p.ClientOrderID] == p.VenueOrderID
	return p.CancelAfterMinute && p.SubmittedAt > 0 &&
		p.Status == StatusActive && !p.Simulated && p.Mode == ModeBot && p.BotID != "" && p.ExecutionMode == ExecutionModeLive &&
		p.ExecutionNetwork == "testnet" && (p.Venue == "hyperliquid" || p.Venue == "lighter") && p.Strategy == StrategyLimit &&
		p.VenueOrderID != "" && (len(p.ReplacedOrderIDs) == 0 || bound) && len(uniquePlanVenueOrderIDs(p)) == 1
}

func (s *Service) cancelPlan(ctx context.Context, id string, timed bool, revision string) (OrderPlan, error) {
	s.opMu.Lock()
	p, err := s.store.getPlan(ctx, id)
	if err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	if revision != "" && (!p.restingPaperEntry() || revision != p.cancelRevision()) {
		s.opMu.Unlock()
		return OrderPlan{}, errors.New("order changed or protected; refresh before cancelling")
	}
	if timed {
		now := s.now().Unix()
		if !p.timedLimit() || p.CancelRequestedAt != 0 || now-p.SubmittedAt < 60 || p.Venue == "lighter" && p.ClientOrderID == p.VenueOrderID {
			s.opMu.Unlock()
			return p, nil
		}
		// Claim once across sweeps and restarts. An ambiguous reply must be reconciled.
		p.CancelRequestedAt = now
		if err := s.store.savePlan(ctx, p); err != nil {
			s.opMu.Unlock()
			return OrderPlan{}, err
		}
	}
	if p.Status != StatusActive {
		s.opMu.Unlock()
		return OrderPlan{}, fmt.Errorf("plan %s cannot be cancelled in status %q", p.ID, p.Status)
	}
	s.opMu.Unlock()

	if !p.Simulated {
		if cErr := s.cancelWorkingLegs(ctx, p); cErr != nil {
			return OrderPlan{}, fmt.Errorf("live venue cancel failed: %w", cErr)
		}
	}

	s.opMu.Lock()
	cur, err := s.store.getPlan(ctx, id)
	if err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	if cur.Status != StatusActive || cur.cancelRevision() != p.cancelRevision() {
		s.opMu.Unlock()
		return OrderPlan{}, fmt.Errorf("plan %s cannot be cancelled in status %q", cur.ID, cur.Status)
	}
	cur.Status = StatusCancelled
	cur.UpdatedAt = s.now().UTC().Unix()
	if err := s.store.savePlan(ctx, cur); err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	cancelledPlan := cur
	s.opMu.Unlock()
	s.emitTradeAlert(ctx, TradeNotification{
		Severity:  "info",
		Tone:      "info",
		Category:  "cancel",
		EventKey:  "cancels",
		Sound:     "fill",
		Venue:     cancelledPlan.Venue,
		Symbol:    cancelledPlan.Symbol,
		Title:     fmt.Sprintf("Order cancelled: %s %s", strings.ToUpper(cancelledPlan.Side), cancelledPlan.Symbol),
		Body:      fmt.Sprintf("%s order cancelled", cancelledPlan.Strategy),
		DedupeKey: "cancel:" + cancelledPlan.ID,
	})
	if cancelledPlan.Simulated {
		s.notifyPaperStateChanged()
	}
	return cancelledPlan, nil
}

// PlanPriceUpdate describes an in-place price update for an active simulated
// order plan (used when dragging order/TP/SL/trigger/grid/trailing lines on chart).
type PlanPriceUpdate struct {
	EntryPrice        *float64 `json:"entryPrice,omitempty"`
	TriggerPrice      *float64 `json:"triggerPrice,omitempty"`
	StopPrice         *float64 `json:"stopPrice,omitempty"`
	TargetPrice       *float64 `json:"targetPrice,omitempty"`
	TrailingStopPrice *float64 `json:"trailingStopPrice,omitempty"`
	GridLower         *float64 `json:"gridLower,omitempty"`
	GridUpper         *float64 `json:"gridUpper,omitempty"`
}

// UpdatePlanPrices modifies price bounds of an active simulated order plan
// atomically in place without cancelling or re-firing initial fills.
func (s *Service) UpdatePlanPrices(ctx context.Context, id string, upd PlanPriceUpdate) (OrderPlan, error) {
	if upd.EntryPrice == nil &&
		upd.TriggerPrice == nil &&
		upd.StopPrice == nil &&
		upd.TargetPrice == nil &&
		upd.TrailingStopPrice == nil &&
		upd.GridLower == nil &&
		upd.GridUpper == nil {
		return OrderPlan{}, errors.New("at least one price field is required")
	}
	for _, ptr := range []*float64{
		upd.EntryPrice,
		upd.TriggerPrice,
		upd.StopPrice,
		upd.TargetPrice,
		upd.TrailingStopPrice,
		upd.GridLower,
		upd.GridUpper,
	} {
		if ptr != nil && !isFinitePositive(*ptr) {
			return OrderPlan{}, errors.New("updated price must be finite and positive")
		}
	}

	// Read instrument metadata before locking, then validate the current
	// persisted fills and prices under the same lock as execution.
	var inst marketdata.Instrument
	if upd.GridLower != nil || upd.GridUpper != nil {
		original, err := s.store.getPlan(ctx, id)
		if err != nil {
			return OrderPlan{}, err
		}
		if original.Simulated && original.Strategy == StrategyScaled {
			inst = s.paperInstrument(marketdata.WithTradeMarketVenue(ctx, original.MarketVenue), original.Venue, original.Symbol, nil)
		}
	}
	s.opMu.Lock()
	cur, err := s.store.getPlan(ctx, id)
	if err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	if cur.Status != StatusActive {
		s.opMu.Unlock()
		return OrderPlan{}, fmt.Errorf("plan %s cannot be modified in status %q", cur.ID, cur.Status)
	}
	if !cur.Simulated {
		s.opMu.Unlock()
		return OrderPlan{}, errors.New("live venue orders must be modified through the venue modify endpoint")
	}

	if upd.EntryPrice != nil {
		if cur.FilledQty > 0 && (cur.Strategy == StrategyBracket || cur.Strategy == StrategyDCA || cur.Strategy == StrategyTWAP || cur.Strategy == StrategyTrailingATR) {
			s.opMu.Unlock()
			return OrderPlan{}, errors.New("cannot move entry price after order has already filled")
		}
		cur.EntryPrice = *upd.EntryPrice
		if cur.Strategy == StrategyChaseLimit {
			cur.ChaseMaxPrice = *upd.EntryPrice
		}
	}
	if upd.TriggerPrice != nil {
		cur.TriggerPrice = *upd.TriggerPrice
	}
	if upd.StopPrice != nil {
		cur.StopPrice = *upd.StopPrice
	}
	if upd.TargetPrice != nil {
		cur.TargetPrice = *upd.TargetPrice
		if len(cur.TakeProfitLegs) == 1 {
			cur.TakeProfitLegs[0].Price = *upd.TargetPrice
		}
	}
	if upd.TrailingStopPrice != nil {
		cur.TrailingStopPrice = *upd.TrailingStopPrice
		if cur.Strategy == StrategyTrailingPct {
			ref := cur.TrailPeakPrice
			if ref <= 0 {
				ref = cur.MarkPrice
			}
			if ref > 0 {
				pct := math.Abs(ref-*upd.TrailingStopPrice) / ref * 100
				if pct < 0.1 {
					pct = 0.1
				} else if pct > 50.0 {
					pct = 50.0
				}
				cur.TrailPercent = math.Round(pct*100) / 100
			}
		}
	}
	originalPrice := scaledPrice(cur.GridLower, cur.GridUpper)
	if upd.GridLower != nil {
		cur.GridLower = *upd.GridLower
	}
	if upd.GridUpper != nil {
		cur.GridUpper = *upd.GridUpper
	}

	switch cur.Strategy {
	case StrategyBracket:
		if cur.EntryPrice > 0 && cur.StopPrice > 0 && cur.TargetPrice > 0 {
			if err := validateBracketPrices(cur.Side, cur.EntryPrice, cur.StopPrice, cur.TargetPrice); err != nil {
				s.opMu.Unlock()
				return OrderPlan{}, err
			}
		}
	case StrategyOCO:
		if cur.StopPrice <= 0 || cur.TargetPrice <= 0 || cur.StopPrice == cur.TargetPrice {
			s.opMu.Unlock()
			return OrderPlan{}, errors.New("oco strategy requires distinct positive stopPrice and targetPrice")
		}
	case StrategyGrid:
		if cur.GridLower <= 0 || cur.GridUpper <= 0 || cur.GridUpper <= cur.GridLower {
			s.opMu.Unlock()
			return OrderPlan{}, errors.New("grid strategy requires gridLower < gridUpper")
		}
		if upd.GridLower != nil || upd.GridUpper != nil {
			ref := cur.MarkPrice
			if ref <= 0 {
				ref = (cur.GridLower + cur.GridUpper) / 2
			}
			initGridLevels(&cur, ref)
		}
	case StrategyScaled:
		if cur.GridLower <= 0 || cur.GridUpper <= 0 || cur.GridUpper <= cur.GridLower {
			s.opMu.Unlock()
			return OrderPlan{}, errors.New("scaled strategy requires gridLower < gridUpper")
		}
		if upd.GridLower != nil || upd.GridUpper != nil {
			if !cur.scaledHistoryComplete() || cur.GridFills > 0 || scaledPrice(cur.GridLower, cur.GridUpper) > originalPrice {
				s.opMu.Unlock()
				return OrderPlan{}, fmt.Errorf("%w: review a new order to increase a scaled budget or replace filled levels", ErrRiskRejected)
			}
			if err := initScaledLevels(&cur, inst); err != nil {
				s.opMu.Unlock()
				return OrderPlan{}, err
			}
		}
	}

	cur.UpdatedAt = s.now().UTC().Unix()
	if err := s.store.savePlan(ctx, cur); err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	updatedPlan := cur
	s.opMu.Unlock()
	s.notifyPaperStateChanged()
	return updatedPlan, nil
}

func isSingleLegVenueStrategy(strategy string) bool {
	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case StrategyMarket, StrategyLimit, StrategyStopMarket, StrategyStopLimit, StrategyBracket, StrategyOCO, StrategyChaseLimit:
		return true
	default:
		return false
	}
}

// MarkVenueOrderTerminal updates at most one currently bound leg.
func (s *Service) MarkVenueOrderTerminal(ctx context.Context, ref VenueOrderRef, status string) int {
	if s == nil || (status != StatusCancelled && status != StatusFilled) {
		return 0
	}
	return s.ReconcileVenueReceipt(ctx, VenueReceipt{Ref: ref, Status: status})
}

func (p OrderPlan) watchesTargets() bool {
	return len(p.TakeProfitLegs) > 1 || len(p.TakeProfitLegs) == 1 && (p.BreakevenOnTP1 || p.TakeProfitLegs[0].SizePct != 100)
}

func applyTerminalLeg(p *OrderPlan, oid, status string) (moveStop, changed bool) {
	for i, leg := range p.TakeProfitLegs {
		if leg.VenueOrderID != oid {
			continue
		}
		if status == StatusCancelled {
			// A cancelled take-profit is not a fill and cannot move the stop.
			p.TakeProfitLegs[i].VenueOrderID = ""
			if p.VenueOrderID == oid {
				p.VenueOrderID = ""
			}
			return false, true
		}
		p.TakeProfitLegs[i].Triggered = true
		for _, other := range p.TakeProfitLegs {
			if !other.Triggered {
				return i == 0 && p.BreakevenOnTP1 && !p.BreakevenMoved && p.StopOrderID != "" && p.EntryPrice > 0, true
			}
		}
		p.Status = StatusTriggered
		return false, true
	}
	// A parent fill cannot close the watch on still-open protective legs.
	if p.StopOrderID != oid && p.Strategy != StrategyIceberg && (!isSingleLegVenueStrategy(p.Strategy) || (p.watchesTargets() && status == StatusFilled)) {
		return false, false
	}
	p.Status = status
	return false, true
}

// Never perform venue I/O under opMu. Recheck both the plan and stop binding
// before dispatch and reconcile only the same stop when the receipt returns.
func (s *Service) moveBreakevenStop(ctx context.Context, p OrderPlan) {
	ref := p.VenueOrderRef(p.StopOrderID)
	s.opMu.Lock()
	current, err := s.store.activeVenuePlan(ctx, ref)
	s.opMu.Unlock()
	if err != nil || current.ID != p.ID || current.StopOrderID != p.StopOrderID || current.BreakevenMoved || s.IsKillSwitchActive(ctx) {
		return
	}
	p = current
	slPlan := p
	slPlan.VenueOrderID = p.StopOrderID
	slPlan.Side = oppositeSide(p.Side)
	slPlan.ReduceOnly = true
	slPlan.TriggerPrice = p.EntryPrice
	slPlan.TriggerIsMarket = true
	slPlan.TPSL = "sl"
	remPct := 100.0
	for _, leg := range p.TakeProfitLegs {
		if leg.Triggered {
			remPct -= leg.SizePct
		}
	}
	if remPct <= 0 {
		return
	}
	remQty := p.Quantity * (remPct / 100.0)

	receipt, err := s.cfg.LiveModifier(ctx, slPlan, p.EntryPrice, remQty)
	if err != nil {
		return
	}
	s.opMu.Lock()
	cur, err := s.store.getPlan(ctx, p.ID)
	if err == nil && cur.Status == StatusActive && cur.VenueOrderRef("") == p.VenueOrderRef("") && (cur.StopOrderID == p.StopOrderID || cur.StopOrderID == receipt.VenueOrderID) {
		if cur.StopOrderID == p.StopOrderID && receipt.VenueOrderID != "" {
			cur.replaceOrderID(p.StopOrderID, receipt.VenueOrderID)
		}
		cur.BreakevenMoved = true
		cur.StopPrice = cur.EntryPrice
		cur.UpdatedAt = s.now().UTC().Unix()
		err = s.store.savePlan(ctx, cur)
	} else {
		s.opMu.Unlock()
		return
	}
	s.opMu.Unlock()
	if err != nil {
		return
	}
	s.emitTradeAlert(ctx, TradeNotification{
		Severity: "info",
		Tone:     "info",
		Category: "stop",
		EventKey: "stops",
		Sound:    "fill",
		Venue:    p.Venue,
		Symbol:   p.Symbol,
		Title:    fmt.Sprintf("Auto-breakeven moved: %s", p.Symbol),
		Body:     fmt.Sprintf("TP1 filled · SL moved to entry %.4f", p.EntryPrice),
	})
}

func (p *OrderPlan) replaceOrderID(oldID, newID string) {
	if oldID == newID || newID == "" {
		return
	}
	if p.ReplacedOrderIDs == nil {
		p.ReplacedOrderIDs = make(map[string]string)
	}
	p.ReplacedOrderIDs[oldID] = newID
	rememberOrderID(p, oldID)
	rememberOrderID(p, newID)
	if p.VenueOrderID == oldID {
		p.VenueOrderID = newID
	}
	if p.StopOrderID == oldID {
		p.StopOrderID = newID
	}
	for i := range p.TakeProfitLegs {
		if p.TakeProfitLegs[i].VenueOrderID == oldID {
			p.TakeProfitLegs[i].VenueOrderID = newID
		}
	}
}

// SyncVenueOrderModified preserves replacement history without treating it as active.
func (s *Service) SyncVenueOrderModified(ctx context.Context, ref VenueOrderRef, newID string, price, qty float64) int {
	ref = ref.normalized()
	newID = strings.TrimSpace(newID)
	if s == nil || newID == "" || newID == "0" {
		return 0
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	p, err := s.store.activeVenuePlan(ctx, ref)
	if err != nil {
		return 0
	}
	if newID != ref.OrderID {
		for _, old := range p.VenueOrderIDs {
			if old == newID {
				return 0
			}
		}
		next := ref
		next.OrderID = newID
		if _, err := s.store.activeVenuePlan(ctx, next); !errors.Is(err, ErrPlanNotFound) {
			return 0
		}
	}
	applyAmendment(&p, ref, newID, price, qty)
	p.UpdatedAt = s.now().UTC().Unix()
	if s.store.savePlan(ctx, p) != nil {
		return 0
	}
	return 1
}

// A stop cancels working entries, never flattens positions or removes their protection.
func (p *OrderPlan) prepareStop(k KillState) []string {
	p.Status, p.StopOpen, p.LastError, p.UpdatedAt = StatusKilled, true, k.Reason, k.UpdatedAt
	if p.Simulated || p.ReduceOnly {
		return nil
	}
	ids := uniquePlanVenueOrderIDs(*p)
	if p.ExchangeManaged && len(ids) == 0 && p.StopOrderID == "" && len(p.TakeProfitLegs) == 0 {
		// Do not dispatch an unbound cancellation or silently close this plan.
		p.StopLegs = map[string]string{"": "missing_order_id"}
		return nil
	}
	var targets []string
	for _, oid := range ids {
		if p.protectiveLeg(oid) || p.StopLegs[oid] != "" {
			continue
		}
		if p.StopLegs == nil {
			p.StopLegs = make(map[string]string)
		}
		if p.CancelRequestedAt > 0 {
			p.StopLegs[oid] = "pending"
			continue
		}
		p.StopLegs[oid] = "queued"
		targets = append(targets, oid)
	}
	return targets
}

func (p OrderPlan) stopPending(oid string) bool {
	state, ok := p.StopLegs[oid]
	return ok && state != StatusFilled && state != StatusCancelled && state != "replaced"
}

type stopWork struct {
	planID   string
	orderIDs []string
}

// Called under opMu. Commit the local latch before taking the complete ID snapshot.
// A failed write leaves a survivor that blocks resume and can be stopped again.
func (s *Service) stopLocal(ctx context.Context, k KillState) ([]stopWork, error) {
	if err := s.store.setKill(ctx, k); err != nil {
		return nil, err
	}
	plans, bots, stopped, err := s.store.stopIDs(ctx)
	if err != nil {
		return nil, err
	}
	var work []stopWork
	var errs []error
	// On recovery only queued legs are known to have never reached the venue.
	// Older pending records are deliberately treated as uncertain.
	for _, id := range stopped {
		p, e := s.store.getPlan(ctx, id)
		if e != nil {
			errs = append(errs, e)
			continue
		}
		var ids []string
		for _, oid := range uniquePlanVenueOrderIDs(p) {
			if p.StopLegs[oid] == "queued" {
				ids = append(ids, oid)
			}
		}
		if len(ids) > 0 {
			work = append(work, stopWork{id, ids})
		}
	}
	// The latch was committed separately. A failed or ineligible batch rolls
	// back before the existing best-effort path handles each surviving row.
	if len(plans)+len(bots) > 1 && s.store.stopPaperBatch(ctx, k, plans, bots) {
		s.store.notifyMutated()
		return work, errors.Join(errs...)
	}
	for _, id := range plans {
		p, e := s.store.getPlan(ctx, id)
		if e == nil {
			ids := p.prepareStop(k)
			e = s.store.savePlan(ctx, p)
			if e == nil && len(ids) > 0 {
				work = append(work, stopWork{id, ids})
			}
		}
		if e != nil {
			errs = append(errs, fmt.Errorf("halt plan %s: %w", id, e))
		}
	}
	for _, id := range bots {
		b, e := s.store.getBot(ctx, id)
		if e == nil {
			b.Status, b.LastError, b.UpdatedAt = BotStatusPaused, k.Reason, k.UpdatedAt
			e = s.store.saveBot(ctx, b)
		}
		if e != nil {
			errs = append(errs, fmt.Errorf("pause bot %s: %w", id, e))
		}
	}
	return work, errors.Join(errs...)
}

// Read the durable work list under opMu. Never replay an uncertain cancellation.
func (s *Service) stopState(ctx context.Context) (KillState, error) {
	k, err := s.store.getKill(ctx)
	if err != nil || !k.Active {
		return k, err
	}
	plans, bots, ids, err := s.store.stopIDs(ctx)
	if err != nil {
		return k, err
	}
	k.PlanIDs = ids
	slots, err := s.store.outstanding(ctx)
	if err != nil {
		return k, err
	}
	k.InFlight = max(s.liveInFlight.Load(), slots)
	for _, id := range ids {
		p, err := s.store.getPlan(ctx, id)
		if err != nil {
			return k, err
		}
		for _, oid := range slices.Sorted(maps.Keys(p.StopLegs)) {
			if p.stopPending(oid) {
				k.Pending = append(k.Pending, PendingCancel{id, oid, p.StopLegs[oid]})
			}
		}
	}
	if len(plans)+len(bots) > 0 {
		return k, errors.New("local stop incomplete")
	}
	return k, nil
}

func (s *Service) checkStop(ctx context.Context) (KillState, error) {
	k, err := s.stopState(ctx)
	if err == nil && k.InFlight > 0 {
		return k, errors.New("venue dispatch still in flight")
	}
	if err == nil && len(k.Pending) > 0 {
		err = fmt.Errorf("%d venue cancellations unresolved", len(k.Pending))
	}
	return k, err
}

// No service lock crosses venue I/O. A concurrent terminal receipt wins over
// a timeout or acknowledgement. Context expiry leaves durable pending evidence.
func (s *Service) cancelStopped(ctx context.Context, work stopWork) error {
	for _, oid := range work.orderIDs {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.opMu.Lock()
		p, err := s.store.getPlan(ctx, work.planID)
		if err == nil {
			if !p.StopOpen || p.StopLegs[oid] != "queued" || p.ReduceOnly || p.Simulated || p.protectiveLeg(oid) || !slices.Contains(uniquePlanVenueOrderIDs(p), oid) {
				s.opMu.Unlock()
				continue
			}
			// Claim durably before I/O. Even a crash after send must not replay.
			p.StopLegs[oid] = "pending"
			err = s.store.savePlan(ctx, p)
		}
		s.opMu.Unlock()
		if err != nil {
			return err
		}
		p.VenueOrderID = oid
		state := "unverified"
		if s.cfg.LiveCanceler != nil {
			legCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err = s.cfg.LiveCanceler(legCtx, p)
			cancel()
			switch {
			case err == nil:
				state = StatusCancelled
			case errors.Is(err, context.DeadlineExceeded):
				state = "timeout"
			case errors.Is(err, context.Canceled):
				state = "pending"
			}
		}
		s.opMu.Lock()
		cur, e := s.store.getPlan(ctx, work.planID)
		if e == nil && cur.StopOpen && cur.stopPending(oid) {
			cur.StopLegs[oid] = state
			cur.UpdatedAt = s.now().UTC().Unix()
			e = s.store.savePlan(ctx, cur)
		}
		s.opMu.Unlock()
		if e != nil {
			return e
		}
	}
	return nil
}

// SetKillSwitch is the trade-only entry point.
func (s *Service) SetKillSwitch(ctx context.Context, active bool, reason, actor string) (KillState, error) {
	return s.ChangeStop(ctx, active, reason, actor)
}

// StopControl binds a peer to the same stop transition. A stop attempts all
// peers. A resume short-circuits while the durable Trade latch is still set.
type StopControl struct {
	AfterCancel bool
	CheckResume func() error
	Name        string
	Apply       func(ctx context.Context, active bool, reason string) error
}

// Include the failing peer in the attempted prefix. A lost reply does not
// tell us whether that peer changed state.
func applyStopControls(ctx context.Context, active bool, reason string, controls []StopControl) (int, []string, error) {
	var failed []string
	var result error
	if !active {
		for _, c := range controls {
			if c.CheckResume != nil {
				if err := c.CheckResume(); err != nil {
					return 0, []string{c.Name}, err
				}
			}
		}
	}
	for i, c := range controls {
		if !active && ctx.Err() != nil {
			return i, nil, ctx.Err()
		}
		if err := c.Apply(ctx, active, reason); err != nil {
			failed = append(failed, c.Name)
			result = errors.Join(result, err)
			if !active {
				return i + 1, failed, result
			}
		}
	}
	return len(controls), failed, result
}

// Keep stopMu until all attempted releases are accounted for. Never wait for
// peers while holding opMu, and do not use a disconnected caller's deadline.
func (s *Service) relatchPeers(ctx context.Context, prior KillState, controls []StopControl, cause error) (KillState, error) {
	if !prior.Active || len(controls) == 0 {
		return prior, cause
	}
	var recoveryErr error
	for i := len(controls) - 1; i >= 0; i-- {
		c := controls[i]
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err := c.Apply(recovery, true, prior.Reason)
		cancel()
		if err != nil {
			recoveryErr = errors.Join(recoveryErr, err)
			if !slices.Contains(prior.FailedControls, c.Name) {
				prior.FailedControls = append(prior.FailedControls, c.Name)
			}
		}
	}
	if recoveryErr == nil {
		ack, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		recoveryErr = s.store.markResume(ack, false)
	}
	cause = errors.Join(cause, recoveryErr)
	return prior, cause
}

// RecoverResume only reasserts local controls. It cannot submit or cancel
// venue orders, or interpret an incomplete resume as permission to trade.
func (s *Service) RecoverResume(ctx context.Context, controls ...StopControl) error {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()
	cur, err := s.store.getKill(ctx)
	if err != nil || !cur.Active {
		return err
	}
	pending, err := s.store.resumePending(ctx)
	if err != nil || !pending {
		return err
	}
	_, err = s.relatchPeers(ctx, cur, controls, nil)
	return err
}

// ChangeStop latches before network I/O. Only the coordinated signer freeze
// waits for bounded cancellation. An existing independent freeze stays active.
func (s *Service) ChangeStop(ctx context.Context, active bool, reason, actor string, controls ...StopControl) (KillState, error) {
	k := KillState{Active: active, Reason: strings.TrimSpace(reason), UpdatedBy: strings.TrimSpace(actor), UpdatedAt: s.now().UTC().Unix()}
	if k.UpdatedBy == "" {
		k.UpdatedBy = "owner"
	}
	if active && k.Reason == "" {
		k.Reason = "Owner emergency kill switch"
	}
	if active {
		s.stopMu.Lock()
	} else if !s.stopMu.TryLock() {
		return KillState{Active: true}, errors.New("stop transition in progress")
	}
	s.opMu.Lock()
	if !active {
		defer s.stopMu.Unlock()
		cur, err := s.checkStop(ctx)
		s.opMu.Unlock()
		if err != nil {
			return cur, err
		}
		if cur.Active && len(controls) == 0 {
			pending, readErr := s.store.resumePending(ctx)
			if readErr != nil {
				return cur, readErr
			}
			if pending {
				return cur, errors.New("coordinated resume recovery required")
			}
		}
		if cur.Active && len(controls) > 0 {
			if err := s.store.markResume(ctx, true); err != nil {
				return cur, err
			}
		}
		n, failed, err := applyStopControls(ctx, false, reason, controls)
		if err != nil {
			cur.FailedControls = failed
			return s.relatchPeers(ctx, cur, controls[:n], err)
		}
		s.opMu.Lock()
		latest, err := s.checkStop(ctx)
		if err == nil {
			err = s.store.setKill(ctx, k)
		}
		s.opMu.Unlock()
		if err != nil {
			if latest.Active {
				cur = latest
			}
			return s.relatchPeers(ctx, cur, controls, err)
		}
		return k, nil
	}
	localCtx, endLocal := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	work, localErr := s.stopLocal(localCtx, k)
	endLocal()
	s.opMu.Unlock()
	var before, after []StopControl
	for _, control := range controls {
		if control.AfterCancel {
			after = append(after, control)
		} else {
			before = append(before, control)
		}
	}
	_, failed, controlErr := applyStopControls(ctx, true, reason, before)
	var errs []error
	cancelCtx, finish := context.WithTimeout(ctx, 15*time.Second)
	for _, item := range work {
		if err := s.cancelStopped(cancelCtx, item); err != nil {
			errs = append(errs, err)
			if cancelCtx.Err() != nil {
				break
			}
		}
	}
	finish()
	_, late, freezeErr := applyStopControls(ctx, true, reason, after)
	failed = append(failed, late...)
	controlErr = errors.Join(controlErr, freezeErr)
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	s.opMu.Lock()
	state, err := s.checkStop(readCtx)
	s.opMu.Unlock()
	s.stopMu.Unlock()
	if state.Active {
		s.notifyPaperStateChanged()
		s.emitTradeAlert(ctx, TradeNotification{Severity: "critical", Tone: "error", Category: "kill_switch", EventKey: "kill_switch", Sound: "error", Title: "Trading kill switch activated", Body: fmt.Sprintf("Halted by %s: %s", k.UpdatedBy, k.Reason), DedupeKey: fmt.Sprintf("trade-kill:%d", k.UpdatedAt/60)})
	}
	state.FailedControls = failed
	return state, errors.Join(localErr, controlErr, errors.Join(errs...), err)
}

// SyncExternalKill halts all active trade plans when an external kill switch fires.
func (s *Service) SyncExternalKill(ctx context.Context, reason, actor string) error {
	_, err := s.SetKillSwitch(ctx, true, reason, actor)
	return err
}

// UpdatePolicy updates hard Go risk caps and Portfolio Drawdown Circuit Breaker configuration cleanly.
func (s *Service) UpdatePolicy(ctx context.Context, in RiskPolicy) (RiskPolicy, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	cur, err := s.refreshPolicyDay(ctx)
	if err != nil {
		return RiskPolicy{}, err
	}
	in.Simulation = cur.Simulation
	in.DailyLossUSD = cur.DailyLossUSD
	in.DailyNotionalUSD = cur.DailyNotionalUSD
	in.DailyLossDay = cur.DailyLossDay
	in.DailyPeakEquityUSD = cur.DailyPeakEquityUSD
	in.DrawdownMembership = cur.DrawdownMembership
	in.CapitalCheckpoint = cur.CapitalCheckpoint
	if strings.TrimSpace(in.DrawdownAction) == "" {
		in.DrawdownAction = cur.DrawdownAction
	} else {
		in.DrawdownAction = strings.ToLower(strings.TrimSpace(in.DrawdownAction))
	}
	if !in.DrawdownBreakerEnabled {
		in.clearDrawdownTrip()
	} else {
		in.DrawdownTripped = cur.DrawdownTripped
		in.DrawdownTrippedAt = cur.DrawdownTrippedAt
		in.DrawdownTrippedReason = cur.DrawdownTrippedReason
		in.DrawdownSizingScale = cur.DrawdownSizingScale
	}
	if err := ValidateRiskPolicy(in); err != nil {
		return RiskPolicy{}, err
	}
	if err := s.store.savePolicy(ctx, in); err != nil {
		return RiskPolicy{}, err
	}
	s.InvalidateValuation()
	return in, nil
}

// Core provides sorted canonical identities. A change in membership cannot
// establish a gain or loss against the previous set of accounts.
func drawdownMembership(rows []DrawdownVenueBreakdown) string {
	if len(rows) == 0 {
		return ""
	}
	h := sha256.New()
	for _, r := range rows {
		fmt.Fprintln(h, r.Identity)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// EvaluateDrawdown updates the daily equity high-water mark, computes portfolio drawdown,
// and trips the Portfolio Drawdown Circuit Breaker when enabled thresholds are breached.
// Returns (status, newlyTripped, error).
func (s *Service) EvaluateDrawdown(ctx context.Context, totalEquityUSD, unrealizedPnLUSD float64, venues []DrawdownVenueBreakdown) (PortfolioDrawdownStatus, bool, error) {
	status, trip, err := s.drawdown(ctx, totalEquityUSD, unrealizedPnLUSD, venues, DrawdownEvaluate)
	if err != nil || !status.Enabled || !status.Tripped {
		return status, trip, err
	}
	// The alert is edge-triggered. Recheck remaining active work while the
	// breaker is latched, including after a partial write or process restart.
	action := strings.ToLower(strings.TrimSpace(status.Action))
	if action == DrawdownActionHalveSizing {
		return status, trip, nil
	}
	reason := strings.TrimSpace(status.TrippedReason)
	if reason == "" {
		reason = "Portfolio daily drawdown circuit breaker tripped"
	}
	if s.cfg.PauseTrading != nil {
		err = s.cfg.PauseTrading(ctx, reason)
	}
	if action == DrawdownActionFlattenPaperAndPause || action == DrawdownActionFlattenAllReduceOnly {
		_, closeErr := s.FlattenAllPaperPositions(ctx, reason)
		err = errors.Join(err, closeErr)
	}
	return status, trip, err
}

// DrawdownEnabled reads only the stored switch, without refreshing the policy day.
func (s *Service) DrawdownEnabled(ctx context.Context) (bool, error) {
	pol, err := s.store.getPolicy(ctx)
	return pol.DrawdownBreakerEnabled, err
}

// ReadDrawdown projects a snapshot without rolling persisted policy or invoking any breaker.
func (s *Service) ReadDrawdown(ctx context.Context, total, unrealized float64, venues []DrawdownVenueBreakdown) (PortfolioDrawdownStatus, error) {
	status, _, err := s.drawdown(ctx, total, unrealized, venues, DrawdownRead)
	return status, err
}

// Freshness is process-local. Restart, missed coverage and a policy edit
// require a new observation before adding live margin exposure.
func (s *Service) InvalidateValuation() { s.valuationAt.Store(0) }

func (s *Service) staleMargin(pol RiskPolicy, venue, network string) bool {
	if !pol.DrawdownBreakerEnabled || network != "mainnet" || (venue != "hyperliquid" && venue != "lighter") {
		return false
	}
	return staleMarginObservation(s.valuationAt.Load(), s.now().UnixMilli())
}

func staleMarginObservation(at, now int64) bool {
	return at <= 0 || at > now || now-at > time.Minute.Milliseconds() || at/86400000 != now/86400000
}

// ResetDrawdownBreaker re-anchors the peak without enforcing or forgiving daily losses.
func (s *Service) ResetDrawdownBreaker(ctx context.Context, total, unrealized float64, venues []DrawdownVenueBreakdown) (PortfolioDrawdownStatus, error) {
	status, _, err := s.drawdown(ctx, total, unrealized, venues, DrawdownReset)
	return status, err
}

var ErrDrawdownMembership = errors.New("portfolio membership changed, review and reset the daily peak")

type DrawdownMode uint8

const (
	DrawdownRead DrawdownMode = iota
	DrawdownEvaluate
	DrawdownReset
)

func (s *Service) drawdown(ctx context.Context, totalEquityUSD, unrealizedPnLUSD float64, venues []DrawdownVenueBreakdown, mode DrawdownMode) (PortfolioDrawdownStatus, bool, error) {
	s.opMu.Lock()
	pol, err := s.store.getPolicy(ctx)
	if err != nil {
		s.opMu.Unlock()
		return PortfolioDrawdownStatus{}, false, err
	}
	now := s.now().UTC()
	status, newlyTripped, dirty, err := pol.projectDrawdown(now, totalEquityUSD, unrealizedPnLUSD, venues, mode)
	if err == nil && mode != DrawdownRead && dirty {
		err = s.store.savePolicy(ctx, pol)
	}
	if mode != DrawdownRead {
		at := int64(0)
		if err == nil && len(venues) > 0 {
			at = now.UnixMilli()
			for _, v := range venues {
				if v.Mode != "live" || v.AsOfMS > now.UnixMilli() {
					at = 0
					break
				}
				at = min(at, v.AsOfMS)
			}
		}
		s.valuationAt.Store(at)
	}
	s.opMu.Unlock()
	if err != nil {
		return PortfolioDrawdownStatus{}, false, err
	}

	if newlyTripped {
		s.emitTradeAlert(ctx, TradeNotification{
			Severity:  "critical",
			Tone:      "error",
			Category:  "drawdown",
			EventKey:  "drawdown",
			Sound:     "error",
			Title:     "Portfolio Drawdown Circuit Breaker Tripped",
			Body:      fmt.Sprintf("%s · Action: %s", status.TrippedReason, status.Action),
			DedupeKey: fmt.Sprintf("drawdown-breaker:%s", status.Day),
		})
	}
	return status, newlyTripped, nil
}

func (pol *RiskPolicy) projectDrawdown(now time.Time, totalEquityUSD, unrealizedPnLUSD float64, venues []DrawdownVenueBreakdown, mode DrawdownMode) (PortfolioDrawdownStatus, bool, bool, error) {
	dirty := rollPolicyDay(pol, now.Format(time.DateOnly))
	effectiveEquity := totalEquityUSD
	if !pol.DrawdownIncludeUnrealized {
		effectiveEquity -= unrealizedPnLUSD
	}
	for _, amount := range []float64{totalEquityUSD, unrealizedPnLUSD, effectiveEquity} {
		if math.IsNaN(amount) || math.IsInf(amount*100, 0) {
			return PortfolioDrawdownStatus{}, false, false, errors.New("invalid portfolio valuation")
		}
	}
	membership := drawdownMembership(venues)
	if mode == DrawdownReset {
		if totalEquityUSD < 0 || effectiveEquity < 0 {
			return PortfolioDrawdownStatus{}, false, false, errors.New("cannot reset breaker without non-negative equity")
		}
		pol.clearDrawdownTrip()
	} else if (pol.DailyPeakEquityUSD > 0 || pol.CapitalCheckpoint.Digest != "") && pol.DrawdownMembership != membership {
		return PortfolioDrawdownStatus{}, false, false, ErrDrawdownMembership
	}
	adjustment, changed, err := pol.capitalAdjustment(now, venues, totalEquityUSD, unrealizedPnLUSD, mode)
	if err != nil {
		return PortfolioDrawdownStatus{}, false, false, err
	}
	dirty = dirty || changed
	if changed {
		pol.DrawdownMembership = membership
	}
	if effectiveEquity >= 0 || adjustment > 0 {
		effectiveEquity -= adjustment
	}
	if mode == DrawdownReset || effectiveEquity > pol.DailyPeakEquityUSD {
		pol.DrawdownMembership = membership
		pol.DailyPeakEquityUSD = roundUSD(effectiveEquity)
		dirty = true
	}

	ddUSD := max(0, roundUSD(pol.DailyPeakEquityUSD-effectiveEquity), roundUSD(pol.DailyLossUSD))
	ddPct := 0.0
	if pol.DailyPeakEquityUSD > 1e-6 {
		ddPct = math.Round((ddUSD/pol.DailyPeakEquityUSD)*10000) / 100
	}

	newlyTripped := false
	if mode == DrawdownEvaluate && pol.DrawdownBreakerEnabled && !pol.DrawdownTripped {
		var reason string
		if pol.MaxDailyDrawdownPct > 0 && ddPct >= pol.MaxDailyDrawdownPct {
			reason = fmt.Sprintf("Portfolio daily drawdown %.2f%% breached %.2f%% cap ($%.2f off $%.2f peak)", ddPct, pol.MaxDailyDrawdownPct, ddUSD, pol.DailyPeakEquityUSD)
		} else if pol.MaxDailyDrawdownUSD > 0 && ddUSD >= pol.MaxDailyDrawdownUSD {
			reason = fmt.Sprintf("Portfolio daily drawdown $%.2f breached $%.2f cap", ddUSD, pol.MaxDailyDrawdownUSD)
		}
		if reason != "" {
			pol.DrawdownTripped = true
			pol.DrawdownTrippedAt = now.Unix()
			pol.DrawdownTrippedReason = reason
			if strings.EqualFold(pol.DrawdownAction, DrawdownActionHalveSizing) {
				pol.DrawdownSizingScale = 0.5
			} else {
				pol.DrawdownSizingScale = 0
			}
			newlyTripped = true
			dirty = true
		}
	}

	status := PortfolioDrawdownStatus{
		FlowAdjusted: pol.CapitalCheckpoint.Digest != "", NetCapitalUSD: adjustment,
		Enabled:             pol.DrawdownBreakerEnabled,
		Tripped:             pol.DrawdownTripped,
		TrippedAt:           pol.DrawdownTrippedAt,
		TrippedReason:       pol.DrawdownTrippedReason,
		Action:              pol.DrawdownAction,
		IncludeUnrealized:   pol.DrawdownIncludeUnrealized,
		MaxDailyDrawdownPct: pol.MaxDailyDrawdownPct,
		MaxDailyDrawdownUSD: pol.MaxDailyDrawdownUSD,
		TotalEquityUSD:      roundUSD(totalEquityUSD),
		DailyPeakEquityUSD:  roundUSD(pol.DailyPeakEquityUSD),
		DrawdownUSD:         ddUSD,
		DrawdownPct:         ddPct,
		DailyRealizedLoss:   roundUSD(pol.DailyLossUSD),
		UnrealizedPnLUSD:    roundUSD(unrealizedPnLUSD),
		SizingScale:         pol.DrawdownSizingScale,
		Day:                 pol.DailyLossDay,
		UpdatedAt:           now.Unix(),
		Venues:              venues,
	}
	return status, newlyTripped, dirty, nil
}

// FlattenAllPaperPositions closes every open paper position at its current mark price (used by drawdown breaker).
func (s *Service) FlattenAllPaperPositions(ctx context.Context, reason string) (int, error) {
	s.flushDirtyPaperMarks(ctx)
	positions, err := s.store.openPaperPositions(ctx)
	if err != nil {
		return 0, err
	}
	closed := 0
	var first error
	for _, pos := range positions {
		if err := ctx.Err(); err != nil {
			return closed, err
		}
		if pos.Quantity <= 0 {
			continue
		}
		_, sErr := marketdata.NormalizeVenue(pos.Venue)
		if sErr == nil {
			_, sErr = s.closePaperPosition(ctx, pos.ID, 0, reason)
		}
		if sErr == nil {
			closed++
		} else if first == nil {
			first = sErr
		}
	}
	return closed, first
}

// ListPaperPositions returns paper positions up to limit (max 2500) without snapshot truncation.
func (s *Service) ListPaperPositions(ctx context.Context, status string, limit int) ([]PaperPosition, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("trade service unavailable")
	}
	s.flushDirtyPaperMarks(ctx)
	return s.store.listPaperPositions(ctx, status, limit)
}

// ClosedPaperPnL returns only realized results for the same 100-position
// window as GetSnapshot. Proofs need no account, symbols or live state.
func (s *Service) ClosedPaperPnL(ctx context.Context, taskID string, cutoff int64) ([]float64, error) {
	positions, err := s.ListPaperPositions(ctx, "", 100)
	if err != nil {
		return nil, err
	}
	var results []float64
	for _, pos := range positions {
		if taskID != "" && strings.TrimSpace(pos.TaskID) != strings.TrimSpace(taskID) || strings.EqualFold(strings.TrimSpace(pos.Status), "open") {
			continue
		}
		at := pos.ClosedAt
		if at <= 0 {
			at = pos.UpdatedAt
		}
		if at <= 0 || at >= cutoff {
			results = append(results, pos.RealizedPnLUSD)
		}
	}
	return results, nil
}

// GetSnapshot returns unified trade engine state, policy, kill status, and recent plans.
func (s *Service) GetSnapshot(ctx context.Context) (Snapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.flushDirtyPaperMarksLocked(ctx)

	halted, ks, err := s.isKillHalted(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	pol, err := s.refreshPolicyDay(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	var stop *KillState
	if halted {
		state, e := s.stopState(ctx)
		if e != nil {
			return Snapshot{}, e
		}
		stop = &state
	}
	plans, err := s.store.listPlans(ctx, "", 100)
	if err != nil {
		return Snapshot{}, err
	}
	activeCount := 0
	for i, p := range plans {
		if p.Status == StatusActive {
			if p.restingPaperEntry() {
				plans[i].CancelRevision = p.cancelRevision()
			}
			activeCount++
		}
	}
	profile := "off"
	if s.cfg.ExecutionProfile != nil {
		if p := strings.TrimSpace(s.cfg.ExecutionProfile()); p != "" {
			profile = p
		}
	}
	acc, err := s.store.getPaperAccount(ctx)
	var accPtr *PaperAccount
	var paperPositions []PaperPosition
	var paperFills []PaperFill
	var paperSpotBalances []PaperSpotBalance
	var paperFunding []PaperFundingPayment
	if err == nil {
		paperPositions, _ = s.store.listPaperPositions(ctx, "", 100)
		var openPos []PaperPosition
		for _, pos := range paperPositions {
			if pos.Status == "open" {
				openPos = append(openPos, pos)
			}
		}
		computePaperAccountSummary(&acc, openPos)
		accPtr = &acc
		paperFills, _ = s.store.listPaperFills(ctx, 100)
		paperSpotBalances, _ = s.store.listPaperSpotBalances(ctx, 100)
		paperFunding, _ = s.store.listPaperFunding(ctx, 100)
	}
	var fastLane *FastLaneTelemetry
	if s.cfg.FastLaneReader != nil {
		fastLane = s.cfg.FastLaneReader()
	}
	return Snapshot{
		ExecutionProfile:  profile,
		Simulated:         profile == "off",
		Stop:              stop,
		KillSwitchActive:  halted,
		KillReason:        ks.Reason,
		Policy:            pol,
		ActiveCount:       activeCount,
		Plans:             plans,
		PaperAccount:      accPtr,
		PaperPositions:    paperPositions,
		PaperFills:        paperFills,
		PaperSpotBalances: paperSpotBalances,
		PaperFunding:      paperFunding,
		FastLane:          fastLane,
	}, nil
}

// ListPaperFunding returns recent paper perp funding payments from trade.sqlite.
func (s *Service) ListPaperFunding(ctx context.Context, limit int) ([]PaperFundingPayment, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("trade service unavailable")
	}
	return s.store.listPaperFunding(ctx, limit)
}

// ActivePaperFeedTargets returns unique (venue, symbol) pairs needed to keep all open
// paper positions and active simulated plans streaming live ticks.
func (s *Service) ActivePaperFeedTargets(ctx context.Context) ([][2]string, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("paper feed unavailable")
	}
	s.opMu.Lock()
	openPos, err := s.store.openPaperPositions(ctx)
	if err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	activePlans, err := s.store.activePlans(ctx)
	s.opMu.Unlock()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	out := make([][2]string, 0, len(openPos)+len(activePlans))
	add := func(venue, symbol string) {
		v := strings.ToLower(strings.TrimSpace(venue))
		sym := strings.TrimSpace(symbol)
		if v == "" || sym == "" {
			return
		}
		k := v + "|" + strings.ToUpper(sym)
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		out = append(out, [2]string{v, sym})
	}
	for _, p := range openPos {
		add(p.Venue, p.Symbol)
	}
	for _, pl := range activePlans {
		if !pl.Simulated {
			continue
		}
		add(firstNonEmpty(pl.MarketVenue, pl.Venue), pl.Symbol)
	}
	return out, nil
}

func applyAmendment(p *OrderPlan, ref VenueOrderRef, newID string, price, qty float64) {
	switch {
	case p.StopOrderID == ref.OrderID:
		if price > 0 {
			p.StopPrice = price
		}
	default:
		child := false
		for i := range p.TakeProfitLegs {
			leg := &p.TakeProfitLegs[i]
			if leg.VenueOrderID == ref.OrderID {
				child = true
				if price > 0 {
					leg.Price = price
				}
				if qty > 0 && p.Quantity > 0 {
					leg.SizePct = 100 * qty / p.Quantity
				}
			}
		}
		if !child {
			if price > 0 {
				p.EntryPrice = price
			}
			if qty > 0 {
				if p.Strategy == StrategyIceberg {
					p.ActiveClipQty = qty
					p.PendingQty = qty
				} else {
					p.PendingQty = qty
					p.Quantity = qty
				}
			}
		}
	}
	p.replaceOrderID(ref.OrderID, newID)
}
