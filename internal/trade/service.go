package trade

import (
	"context"
	"crypto/sha256"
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
	DataDir            string
	FixtureMode        bool
	Now                func() time.Time
	DepthReader        func(context.Context, string, string) (marketdata.Instrument, marketdata.OrderBookSnapshot, error)
	MarketReader       func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error)
	BookReader         func(ctx context.Context, venue, symbol string) (bestBid, bestAsk float64, ok bool)
	FundingRateReader  func(ctx context.Context, venue, symbol string) (rate8hBps float64, ok bool)
	FastLaneReader     func() *FastLaneTelemetry
	ExternalKillActive func(ctx context.Context) bool
	PauseTrading       func(context.Context, string) error
	ExecutionProfile   func() string
	BindAccount        func(context.Context, OrderRequest) (AccountScope, error)
	OnVerifiedFill     func(context.Context, Effect) bool

	LiveExecutor          func(ctx context.Context, req OrderRequest, refPrice float64) (LiveExecReceipt, error)
	LiveModifier          func(ctx context.Context, plan OrderPlan, newPrice, newQty float64) (LiveExecReceipt, error)
	LiveCanceler          func(ctx context.Context, plan OrderPlan) error
	ScriptRevision        func(context.Context, string) (string, error)
	ScriptEvaluator       func(ctx context.Context, bot TradeBot, candles []marketdata.Candle) (signal string, side string, note string, err error)
	AgentEvaluator        func(ctx context.Context, bot TradeBot, candles []marketdata.Candle) (signal string, side string, note string, err error)
	OnAlert               func(ctx context.Context, severity, title, body string)
	OnTradeNotification   func(ctx context.Context, n TradeNotification)
	OnPaperPositionClosed func(ctx context.Context, pos PaperPosition, exitPrice float64, reason string)
	OnPaperFill           func(ctx context.Context, fill PaperFill)
	SymbolAliasResolver   func(venue, symbol string) []string
}

// Service coordinates unified order routing, deterministic risk enforcement,
// global kill switch, and Go-managed advanced order strategies cleanly.
type Service struct {
	cfg                       Config
	store                     *store
	now                       func() time.Time
	stopMu                    sync.Mutex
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
	return err == nil && ks.Active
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

// rollPolicyDay is shared by the ordinary refresh and the loss transaction.
func rollPolicyDay(pol *RiskPolicy, today string) bool {
	if strings.TrimSpace(pol.DrawdownAction) == "" {
		pol.DrawdownAction = DrawdownActionPauseAll
	}
	if pol.DrawdownSizingScale <= 0 {
		pol.DrawdownSizingScale = 1
	}
	if pol.DailyLossDay == today {
		return false
	}
	pol.DailyLossDay = today
	pol.Simulation = SimulationUsage{}
	pol.DailyLossUSD = 0
	pol.DailyNotionalUSD = 0
	pol.DailyPeakEquityUSD = 0
	pol.DrawdownMembership = ""
	pol.DrawdownTripped = false
	pol.DrawdownTrippedAt = 0
	pol.DrawdownTrippedReason = ""
	pol.DrawdownSizingScale = 1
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
	if err == nil && len(rows) > 0 && len(bars) == 0 {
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

func calcUnrealizedPnL(side string, qty, entry, mark float64) float64 {
	if qty <= 0 || entry <= 0 || mark <= 0 {
		return 0
	}
	if side == SideSell {
		return roundUSD((entry - mark) * qty)
	}
	return roundUSD((mark - entry) * qty)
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
		ExecutionMode:   ExecutionModeLive,
		Source:          p.Source,
		BotID:           p.BotID,
		AgentID:         p.AgentID,
		EntryPrice:      refPrice,
		Leverage:        p.Leverage,
		MarginMode:      p.MarginMode,
		TimeInForce:     p.TimeInForce,
		ReduceOnly:      reduceOnly || p.ReduceOnly,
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
	if clean == "" {
		return
	}
	for _, existing := range plan.VenueOrderIDs {
		if existing == clean {
			return
		}
	}
	plan.VenueOrderIDs = append(plan.VenueOrderIDs, clean)
}

func uniquePlanVenueOrderIDs(plan OrderPlan) []string {
	seen := make(map[string]struct{}, len(plan.VenueOrderIDs)+1)
	out := make([]string, 0, len(plan.VenueOrderIDs)+1)
	for _, id := range plan.VenueOrderIDs {
		clean := strings.TrimSpace(id)
		if clean == "" {
			continue
		}
		if (plan.Strategy == StrategyIceberg || plan.Strategy == StrategyTWAP || plan.Strategy == StrategyDCA || plan.Strategy == StrategyGrid) && clean != plan.VenueOrderID {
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
	if clean := strings.TrimSpace(plan.VenueOrderID); clean != "" {
		if _, ok := seen[clean]; !ok {
			out = append(out, clean)
		}
	}
	return out
}

func (s *Service) cancelAllLiveLegs(ctx context.Context, p OrderPlan) error {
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
		leg := p
		leg.VenueOrderID = oid
		if cErr := s.cfg.LiveCanceler(ctx, leg); cErr != nil {
			errs = append(errs, cErr)
		}
	}
	return errors.Join(errs...)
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

func calcRealizedPnL(side string, qty, entry, exitPrice float64) float64 {
	if side == SideSell {
		return roundUSD((entry - exitPrice) * qty)
	}
	return roundUSD((exitPrice - entry) * qty)
}

type submitOrderPreflight struct {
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
	req, err := NormalizeOrderRequest(rawReq)
	var scope AccountScope
	if err == nil {
		scope, err = s.bindAccount(ctx, req)
		if err == nil && s.cfg.BindAccount != nil && req.ExecutionMode == ExecutionModeLive {
			req.ExpectedNetwork, req.ExpectedPolicy = scope.Network, scope.PolicyID
		}
	}
	if err != nil {
		return OrderPlan{}, err
	}

	var candles []marketdata.Candle
	var markPrice float64
	var depth *paperDepth
	if req.PaperModel == "depth" {
		depth, err = s.paperBook(ctx, req)
		if err != nil {
			return OrderPlan{}, err
		}
		markPrice = (depth.book.Bids[0].Price + depth.book.Asks[0].Price) / 2
	} else if s.cfg.MarketReader != nil {
		readVenue := strings.TrimSpace(req.MarketVenue)
		if readVenue == "" {
			readVenue = req.Venue
		}
		c, cErr := s.readCandles(ctx, readVenue, req.Symbol, req.Interval, 64)
		if cErr != nil && (req.EntryPrice == 0 || req.Strategy == StrategyTrailingATR || req.Strategy == StrategyMarket || req.ExecutionMode == ExecutionModeLive) {
			return OrderPlan{}, cErr
		}
		if cErr == nil && len(c) > 0 {
			candles = c
			markPrice = c[len(c)-1].Close
		}
	} else if req.Strategy == StrategyTrailingATR {
		return OrderPlan{}, errors.New("market reader required for trailing_atr strategy")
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
	if req.ExecutionMode == ExecutionModeLive && markPrice > riskPrice {
		riskPrice = markPrice
	}
	if req.Strategy == StrategyMarket && isFinitePositive(markPrice) {
		refPrice = markPrice
	}

	if depth != nil {
		riskPrice = depth.riskPrice(req)
	}
	pre := submitOrderPreflight{depth: depth, scope: scope,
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

	plan, pol, execReq, execRef, needsLiveExec, err := s.prepareSubmitOrder(ctx, pre)
	if err != nil {
		s.emitTradeAlert(ctx, tradeAlert{
			severity: "warn",
			tone:     "error",
			category: "reject",
			eventKey: "rejections",
			sound:    "error",
			venue:    req.Venue,
			symbol:   req.Symbol,
			title:    fmt.Sprintf("Order rejected: %s %s", strings.ToUpper(req.Side), req.Symbol),
			body:     err.Error(),
		})
		return OrderPlan{}, err
	}
	if needsLiveExec {
		ctx = s.dispatchContext(ctx, plan, plan.ID)
		defer s.liveInFlight.Add(-1)
		receipt, liveErr := s.cfg.LiveExecutor(ctx, execReq, execRef)
		commitCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer finish()
		if liveErr != nil && !errors.Is(liveErr, ErrExecutionUncertain) {
			if err := s.store.release(commitCtx, plan.ID); err != nil {
				return OrderPlan{}, errors.Join(liveErr, err)
			}
		}
		if errors.Is(liveErr, ErrReviewRequired) {
			return OrderPlan{}, liveErr
		}
		if liveErr != nil {
			s.emitTradeAlert(ctx, tradeAlert{
				severity: "warn",
				tone:     "error",
				category: "reject",
				eventKey: "rejections",
				sound:    "error",
				venue:    req.Venue,
				symbol:   req.Symbol,
				title:    fmt.Sprintf("Order rejected: %s %s", strings.ToUpper(req.Side), req.Symbol),
				body:     liveErr.Error(),
			})
			return OrderPlan{}, liveErr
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
			s.emitTradeAlert(ctx, tradeAlert{
				severity:  "info",
				tone:      "success",
				category:  "fill",
				eventKey:  "fills",
				sound:     "fill",
				venue:     savedPlan.Venue,
				symbol:    savedPlan.Symbol,
				title:     fmt.Sprintf("%s %s: %s", strings.ToUpper(savedPlan.Side), statusWord, savedPlan.Symbol),
				body:      fmt.Sprintf("%.6g @ %.4f (%s)", savedPlan.Quantity, px, savedPlan.Strategy),
				dedupeKey: "live-plan:" + savedPlan.ID + ":" + savedPlan.VenueOrderID,
			})
		}
		return savedPlan, nil
	}

	savedPlan, cErr := s.commitPreparedOrder(ctx, plan, pol, pre)
	if cErr != nil {
		s.emitTradeAlert(ctx, tradeAlert{
			severity: "warn",
			tone:     "error",
			category: "reject",
			eventKey: "rejections",
			sound:    "error",
			venue:    req.Venue,
			symbol:   req.Symbol,
			title:    fmt.Sprintf("Order rejected: %s %s", strings.ToUpper(req.Side), req.Symbol),
			body:     cErr.Error(),
		})
		return OrderPlan{}, cErr
	}
	return savedPlan, nil
}

func (s *Service) prepareSubmitOrderLocked(ctx context.Context, pre submitOrderPreflight) (OrderPlan, RiskPolicy, OrderRequest, float64, bool, error) {

	halted, ks, err := s.isKillHalted(ctx)
	if err != nil {
		return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, err
	}
	if halted {
		return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("%w: %s", ErrKillSwitchActive, ks.Reason)
	}

	req := pre.req
	pol, err := s.refreshPolicyDay(ctx)
	if err != nil {
		return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, err
	}
	usage := pol.usage(req.Venue, pre.scope.Network, req.ExecutionMode == ExecutionModePaper)
	if !req.ReduceOnly {
		if pol.DrawdownBreakerEnabled && pol.DrawdownTripped {
			if strings.EqualFold(pol.DrawdownAction, DrawdownActionHalveSizing) {
				scale := pol.DrawdownSizingScale
				if scale <= 0 || scale >= 1 {
					scale = 0.5
				}
				req.Quantity = math.Round(req.Quantity*scale*1e8) / 1e8
				pre.notional = req.Quantity * pre.riskPrice
			} else {
				reason := strings.TrimSpace(pol.DrawdownTrippedReason)
				if reason == "" {
					reason = "portfolio daily drawdown circuit breaker tripped"
				}
				return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("%w: %s (reduceOnly closes still allowed)", ErrRiskRejected, reason)
			}
		}
		if usage.DailyLossUSD >= pol.MaxDailyLossUSD {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("%w: daily loss limit ($%.2f / $%.2f) reached", ErrRiskRejected, usage.DailyLossUSD, pol.MaxDailyLossUSD)
		}
		slots, pending, err := s.store.scopedCapacity(ctx, req.Venue, pre.scope.Network, req.ExecutionMode == ExecutionModePaper)
		if err != nil {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, err
		}
		activePlans, err := s.store.activeCount(ctx, riskEnvironment(req.Venue, pre.scope.Network, req.ExecutionMode == ExecutionModePaper))
		if err != nil {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, err
		}
		if activePlans+slots+pre.batchSlots >= pol.MaxOpenPlans {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("%w: max open plans (%d) reached", ErrRiskRejected, pol.MaxOpenPlans)
		}
		if pre.notional > pol.MaxOrderNotionalUSD {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("%w: order notional $%.2f exceeds max $%.2f", ErrRiskRejected, pre.notional, pol.MaxOrderNotionalUSD)
		}
		if pol.MaxDailyNotionalUSD > 0 && usage.DailyNotionalUSD+pending+pre.batchUSD+pre.notional > pol.MaxDailyNotionalUSD {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("%w: cumulative daily notional $%.2f + $%.2f exceeds max $%.2f", ErrRiskRejected, usage.DailyNotionalUSD, pre.notional, pol.MaxDailyNotionalUSD)
		}
	}
	if err := s.checkStoryRiskLocked(ctx, pol, riskEnvironment(req.Venue, pre.scope.Network, req.ExecutionMode == ExecutionModePaper), req.StoryID, req.ClusterKey, req.ReduceOnly, pre.notional); err != nil {
		return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, err
	}
	if req.Strategy == StrategyBracket {
		if err := validateBracketPrices(req.Side, pre.refPrice, req.StopPrice, req.TargetPrice); err != nil {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, err
		}
	}

	id, err := newPlanID()
	if err != nil {
		return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, err
	}
	nowSec := s.now().UTC().Unix()
	plan := OrderPlan{PaperModel: req.PaperModel,
		ID:               id,
		Venue:            req.Venue,
		MarketVenue:      strings.TrimSpace(req.MarketVenue),
		Symbol:           req.Symbol,
		Interval:         req.Interval,
		Mode:             req.Mode,
		Strategy:         req.Strategy,
		Side:             req.Side,
		Status:           StatusActive,
		Simulated:        req.ExecutionMode != ExecutionModeLive,
		AccountID:        req.AccountID,
		ExecutionNetwork: req.ExpectedNetwork,
		ExecutionMode:    req.ExecutionMode,
		Source:           req.Source,
		BotID:            req.BotID,
		AgentID:          req.AgentID,
		Leverage:         req.Leverage,
		MarginMode:       req.MarginMode,
		TimeInForce:      req.TimeInForce,
		ReduceOnly:       req.ReduceOnly,
		TriggerPrice:     req.TriggerPrice,
		TriggerIsMarket:  req.TriggerIsMarket,
		TPSL:             req.TPSL,
		Grouping:         req.Grouping,
		VaultAddress:     req.VaultAddress,
		Quantity:         req.Quantity,
		EntryPrice:       req.EntryPrice,
		StopPrice:        req.StopPrice,
		TargetPrice:      req.TargetPrice,
		TakeProfitLegs:   append([]TakeProfitLeg(nil), req.TakeProfitLegs...),
		BreakevenOnTP1:   req.BreakevenOnTP1,
		ChaseOffsetBps:   req.ChaseOffsetBps,
		ChaseMaxPrice:    req.ChaseMaxPrice,
		ClipSize:         req.ClipSize,
		TrailPercent:     req.TrailPercent,
		ATRMultiplier:    req.ATRMultiplier,
		GridLower:        req.GridLower,
		GridUpper:        req.GridUpper,
		GridLevels:       req.GridLevels,
		Slices:           req.Slices,
		IntervalSeconds:  req.IntervalSeconds,
		MarkPrice:        pre.markPrice,
		StoryID:          req.StoryID,
		ClusterKey:       req.ClusterKey,
		AgentNote:        req.AgentNote,
		CreatedAt:        nowSec,
		UpdatedAt:        nowSec,
	}

	if req.ExecutionMode == ExecutionModeLive {
		if s.cfg.LiveExecutor == nil {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, errors.New("live execution router is not configured; switch account to Paper or enable an execution profile")
		}
		if strings.EqualFold(req.TimeInForce, "fok") {
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("timeInForce %q is currently available in Paper mode; live venue support lands in PR 5B.2/5B.3", req.TimeInForce)
		}
		plan.Simulated = false
		switch req.Strategy {
		case StrategyStopMarket, StrategyStopLimit:
			if !strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(req.Venue, marketdata.VenueLighter) {
				return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("strategy %q is currently available in Paper mode and live Hyperliquid/Lighter only", req.Strategy)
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
			return plan, pol, execReq, pre.refPrice, true, nil
		case StrategyOCO, StrategyScaled, StrategyTrailingPct:
			return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("strategy %q is currently available in Paper mode; live venue support is not enabled", req.Strategy)
		case StrategyMarket, StrategyLimit:
			return plan, pol, req, pre.refPrice, true, nil
		case StrategyBracket:
			if req.EntryPrice == 0 {
				entryReq := req
				entryReq.Strategy = StrategyMarket
				return plan, pol, entryReq, pre.refPrice, true, nil
			}
			if strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) || strings.EqualFold(req.Venue, marketdata.VenueLighter) {
				entryReq := req
				entryReq.Strategy = StrategyLimit
				return plan, pol, entryReq, pre.refPrice, true, nil
			}
			plan.Status = StatusActive
			return plan, pol, OrderRequest{}, 0, false, nil
		case StrategyTrailingATR:
			entryReq := req
			entryReq.Strategy = StrategyMarket
			return plan, pol, entryReq, pre.refPrice, true, nil
		case StrategyGrid:
			if req.EntryPrice == 0 {
				plan.EntryPrice = pre.refPrice
			}
			initGridLevels(&plan, pre.refPrice)
			plan.Status = StatusActive
			return plan, pol, OrderRequest{}, 0, false, nil
		case StrategyDCA, StrategyTWAP:
			sliceReq := req
			sliceReq.Quantity = req.Quantity / float64(req.Slices)
			sliceReq.Strategy = StrategyMarket
			return plan, pol, sliceReq, pre.refPrice, true, nil
		case StrategyChaseLimit:
			if !strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(req.Venue, marketdata.VenueLighter) {
				return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("strategy %q is currently available in Paper mode and live Hyperliquid/Lighter only", req.Strategy)
			}
			var bid, ask float64
			if s.cfg.BookReader != nil {
				readVenue := strings.TrimSpace(req.MarketVenue)
				if readVenue == "" {
					readVenue = req.Venue
				}
				if b, a, ok := s.cfg.BookReader(ctx, readVenue, req.Symbol); ok {
					bid, ask = b, a
				}
			}
			chasePx := computeChaseLimitPrice(req.Side, bid, ask, pre.markPrice, req.ChaseOffsetBps, req.ChaseMaxPrice)
			if !isFinitePositive(chasePx) {
				chasePx = pre.refPrice
			}
			plan.EntryPrice = chasePx
			plan.TimeInForce = "alo"
			execReq := req
			execReq.Strategy = StrategyLimit
			execReq.EntryPrice = chasePx
			execReq.TimeInForce = "alo"
			return plan, pol, execReq, chasePx, true, nil
		case StrategyIceberg:
			if !strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(req.Venue, marketdata.VenueLighter) {
				return OrderPlan{}, RiskPolicy{}, OrderRequest{}, 0, false, fmt.Errorf("strategy %q is currently available in Paper mode and live Hyperliquid/Lighter only", req.Strategy)
			}
			clipQty := math.Min(req.ClipSize, req.Quantity)
			plan.ActiveClipQty = clipQty
			execReq := req
			execReq.Strategy = StrategyLimit
			execReq.Quantity = clipQty
			if execReq.TimeInForce == "" {
				execReq.TimeInForce = "gtc"
			}
			return plan, pol, execReq, pre.refPrice, true, nil
		}
	}

	return plan, pol, OrderRequest{}, 0, false, nil
}

func bindExecution(plan *OrderPlan, receipt LiveExecReceipt) {
	if receipt.ExecutionNetwork != "" {
		plan.ExecutionNetwork = receipt.ExecutionNetwork
		plan.VaultAddress = receipt.VaultAddress
		plan.VenueAccountIndex = receipt.VenueAccountIndex
	}
}

// Single orders retain the provider order ID after an immediate response.
// Use individual executions as their one event source when available.
func (p OrderPlan) tracksIndividualFills() bool {
	if !p.VenueOrderRef(p.VenueOrderID).normalized().valid() {
		return false
	}
	switch p.Strategy {
	case StrategyMarket, StrategyLimit, StrategyChaseLimit:
		return true
	}
	return false
}

func applyLiveSubmitReceipt(plan *OrderPlan, pre submitOrderPreflight, receipt LiveExecReceipt) {
	req := pre.req
	plan.SubmittedAt = plan.UpdatedAt
	refPrice := pre.refPrice
	bindExecution(plan, receipt)
	recordVenueOrderID(plan, receipt.VenueOrderID)
	for _, extraID := range receipt.ExtraOrderIDs {
		rememberOrderID(plan, strings.TrimSpace(extraID))
	}
	if strings.TrimSpace(receipt.StopOrderID) != "" {
		plan.StopOrderID = strings.TrimSpace(receipt.StopOrderID)
		rememberOrderID(plan, plan.StopOrderID)
	}
	for i, tpOID := range receipt.TPOrderIDs {
		if i < len(plan.TakeProfitLegs) && strings.TrimSpace(tpOID) != "" {
			plan.TakeProfitLegs[i].VenueOrderID = strings.TrimSpace(tpOID)
			rememberOrderID(plan, plan.TakeProfitLegs[i].VenueOrderID)
		}
	}
	if strings.TrimSpace(receipt.ExecTransport) != "" {
		plan.ExecTransport = strings.TrimSpace(receipt.ExecTransport)
		plan.ExecLatencyMs = receipt.ExecLatencyMs
	}
	plan.TxSignature = receipt.TxSignature
	plan.Swap = receipt.Swap
	qty := plan.Quantity
	switch plan.Strategy {
	case StrategyTWAP, StrategyDCA:
		qty /= float64(plan.Slices)
	case StrategyIceberg:
		qty = plan.ActiveClipQty
	}
	switch {
	case !receipt.Immediate:
		plan.beginPending(receipt, qty, plan.Side, false)
	case plan.tracksIndividualFills():
		plan.PendingQty, plan.PendingFilled, plan.PendingSide = qty, qty, plan.Side
	default:
		plan.settleLeg(receipt.VenueOrderID, plan.Side, qty)
	}
	if receipt.FilledPrice > 0 {
		refPrice = receipt.FilledPrice
	}
	if receipt.PartialQty > 0 {
		plan.FilledQty = receipt.PartialQty
		plan.AvgFillPrice = refPrice
		plan.Status = StatusActive
		plan.ExchangeManaged = true
		return
	}
	if !receipt.Immediate && req.Strategy != StrategyLimit && req.Strategy != StrategyIceberg && req.Strategy != StrategyChaseLimit {
		plan.Status = StatusActive
		plan.EntryPrice = refPrice
		plan.ExchangeManaged = true
		return
	}
	nowSec := plan.UpdatedAt
	hasLiveBreakevenWatch := plan.BreakevenOnTP1 && plan.StopOrderID != "" && len(plan.TakeProfitLegs) > 0 && plan.TakeProfitLegs[0].VenueOrderID != ""
	switch req.Strategy {
	case StrategyMarket:
		plan.EntryPrice = refPrice
		plan.FilledQty = req.Quantity
		plan.AvgFillPrice = refPrice
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
		if hasLiveBreakevenWatch {
			plan.ExchangeManaged = true
			plan.Status = StatusActive
		} else {
			plan.Status = StatusFilled
		}
	case StrategyLimit:
		plan.EntryPrice = refPrice
		if receipt.Immediate {
			plan.FilledQty = req.Quantity
			plan.AvgFillPrice = refPrice
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
			if hasLiveBreakevenWatch {
				plan.ExchangeManaged = true
				plan.Status = StatusActive
			} else {
				plan.Status = StatusFilled
			}
		} else {
			plan.Status = StatusActive
		}
	case StrategyChaseLimit:
		if receipt.Immediate {
			plan.Status = StatusFilled
			plan.FilledQty = req.Quantity
			plan.AvgFillPrice = refPrice
			plan.EntryPrice = refPrice
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
		} else {
			plan.Status = StatusActive
			plan.LastEvaluatedAt = nowSec
		}
	case StrategyIceberg:
		clipQty := plan.ActiveClipQty
		if clipQty <= 0 {
			clipQty = math.Min(req.ClipSize, req.Quantity)
		}
		if receipt.Immediate {
			plan.ClipsFilled = 1
			plan.FilledQty = clipQty
			plan.AvgFillPrice = refPrice
			plan.VenueOrderID = ""
			rem := math.Max(0, req.Quantity-plan.FilledQty)
			plan.ActiveClipQty = math.Min(req.ClipSize, rem)
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, clipQty, refPrice, pre.markPrice)
			if rem <= 1e-9 {
				plan.Status = StatusCompleted
			} else {
				plan.Status = StatusActive
			}
		} else {
			plan.ActiveClipQty = clipQty
			plan.Status = StatusActive
		}
	case StrategyBracket:
		plan.EntryPrice = refPrice
		if receipt.ExchangeManaged {
			// Native exchange TP/SL batch (e.g. Hyperliquid normalTpsl) manages exit legs on L1;
			// mark ExchangeManaged so local EvaluateActive never fires a duplicate close order.
			plan.ExchangeManaged = true
			if receipt.Immediate {
				plan.FilledQty = req.Quantity
				plan.AvgFillPrice = refPrice
				plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
				if hasLiveBreakevenWatch {
					plan.Status = StatusActive
				} else {
					plan.Status = StatusFilled
				}
			} else {
				plan.Status = StatusActive
			}
		} else {
			plan.FilledQty = req.Quantity
			plan.AvgFillPrice = refPrice
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
			plan.Status = StatusActive
		}
	case StrategyTrailingATR:
		plan.EntryPrice = refPrice
		plan.FilledQty = req.Quantity
		plan.AvgFillPrice = refPrice
		offset := pre.atr * req.ATRMultiplier
		if req.Side == SideBuy {
			plan.TrailingStopPrice = math.Max(refPrice*0.1, refPrice-offset)
		} else {
			plan.TrailingStopPrice = refPrice + offset
		}
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
		plan.Status = StatusActive
	case StrategyDCA, StrategyTWAP:
		sliceQty := req.Quantity / float64(req.Slices)
		plan.EntryPrice = refPrice
		plan.SlicesFilled = 1
		plan.FilledQty = sliceQty
		plan.AvgFillPrice = refPrice
		plan.LastEvaluatedAt = nowSec
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, sliceQty, refPrice, pre.markPrice)
		if req.Slices <= 1 {
			plan.Status = StatusCompleted
		} else {
			plan.Status = StatusActive
		}
	}
}

func (s *Service) commitPreparedOrder(ctx context.Context, plan OrderPlan, pol RiskPolicy, pre submitOrderPreflight) (OrderPlan, error) {
	notional := plan.Quantity * pre.riskPrice
	var paperRes paperFillResult

	s.opMu.Lock()
	if halted, ks, kErr := s.isKillHalted(ctx); kErr != nil {
		s.opMu.Unlock()
		return OrderPlan{}, kErr
	} else if halted {
		s.opMu.Unlock()
		return OrderPlan{}, fmt.Errorf("%w: %s", ErrKillSwitchActive, ks.Reason)
	}
	freshPol, err := s.refreshPolicyDay(ctx)
	if err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	usage := freshPol.usage(plan.Venue, plan.ExecutionNetwork, plan.Simulated)
	if !plan.ReduceOnly {
		if freshPol.DrawdownBreakerEnabled && freshPol.DrawdownTripped && !strings.EqualFold(freshPol.DrawdownAction, DrawdownActionHalveSizing) {
			s.opMu.Unlock()
			reason := strings.TrimSpace(freshPol.DrawdownTrippedReason)
			if reason == "" {
				reason = "portfolio daily drawdown circuit breaker tripped"
			}
			return OrderPlan{}, fmt.Errorf("%w: %s (reduceOnly closes still allowed)", ErrRiskRejected, reason)
		}
		if usage.DailyLossUSD >= freshPol.MaxDailyLossUSD {
			s.opMu.Unlock()
			return OrderPlan{}, fmt.Errorf("%w: daily loss limit ($%.2f / $%.2f) reached", ErrRiskRejected, usage.DailyLossUSD, freshPol.MaxDailyLossUSD)
		}
		slots, pending, err := s.store.scopedCapacity(ctx, plan.Venue, plan.ExecutionNetwork, plan.Simulated)
		if err != nil {
			s.opMu.Unlock()
			return OrderPlan{}, err
		}
		if plan.Status == StatusActive {
			if activePlans, lErr := s.store.activeCount(ctx, riskEnvironment(plan.Venue, plan.ExecutionNetwork, plan.Simulated)); lErr != nil {
				s.opMu.Unlock()
				return OrderPlan{}, lErr
			} else if activePlans+slots+pre.batchSlots >= freshPol.MaxOpenPlans {
				s.opMu.Unlock()
				return OrderPlan{}, fmt.Errorf("%w: max open plans (%d) reached", ErrRiskRejected, freshPol.MaxOpenPlans)
			}
		}
		if freshPol.MaxDailyNotionalUSD > 0 && usage.DailyNotionalUSD+pending+notional > freshPol.MaxDailyNotionalUSD {
			s.opMu.Unlock()
			return OrderPlan{}, fmt.Errorf("%w: cumulative daily notional $%.2f + $%.2f exceeds max $%.2f", ErrRiskRejected, usage.DailyNotionalUSD, notional, freshPol.MaxDailyNotionalUSD)
		}
	}
	if err := s.checkStoryRiskLocked(ctx, freshPol, riskEnvironment(plan.Venue, plan.ExecutionNetwork, plan.Simulated), plan.StoryID, plan.ClusterKey, plan.ReduceOnly, notional); err != nil {
		s.opMu.Unlock()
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
		var pErr error
		paperRes, pErr = s.commitPaperPlanOnSubmitLocked(ctx, &plan, pre.candles, pre.markPrice, pre.refPrice, pre.atr, plan.UpdatedAt)
		if pErr != nil {
			s.opMu.Unlock()
			return OrderPlan{}, pErr
		}
	}
	if err := s.store.savePlan(ctx, plan); err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	if plan.Depth != nil {
		notional = plan.FilledQty * plan.AvgFillPrice
	}
	if !plan.ReduceOnly && notional > 0 && (plan.StoryID != "" || plan.ClusterKey != "") {
		_ = s.store.recordStoryAllocation(ctx, StoryRiskAllocation{
			Environment: riskEnvironment(plan.Venue, plan.ExecutionNetwork, plan.Simulated),
			StoryID:     plan.StoryID,
			ClusterKey:  plan.ClusterKey,
			TaskID:      plan.BotID,
			PlanID:      plan.ID,
			Venue:       plan.Venue,
			Symbol:      plan.Symbol,
			Side:        plan.Side,
			NotionalUSD: notional,
		}, plan.UpdatedAt)
	}
	if u := freshPol.sandbox(plan.Venue, plan.ExecutionNetwork, plan.Simulated); u != nil {
		u.DailyNotionalUSD = roundUSD(u.DailyNotionalUSD + notional)
		u.DailyLossUSD = roundUSD(u.DailyLossUSD + paperRes.LossDelta)
	} else {
		freshPol.DailyNotionalUSD = roundUSD(freshPol.DailyNotionalUSD + notional)
	}
	if err := s.store.savePolicy(ctx, freshPol); err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	s.opMu.Unlock()

	if len(paperRes.ClosedPositions) > 0 || len(paperRes.Alerts) > 0 || len(paperRes.Fills) > 0 {
		s.dispatchPaperSideEffects(ctx, paperRes.ClosedPositions, paperRes.Alerts, paperRes.Fills, 0)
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
	FillID, OccurredMS, LossE8      int64
}

var ErrLossReconciliation = errors.New("external loss requires venue reconciliation")

func (s *Service) RecordExternalDailyLoss(ctx context.Context, event ExternalLoss) error {
	event.Venue = strings.ToLower(strings.TrimSpace(event.Venue))
	event.Network = strings.ToLower(strings.TrimSpace(event.Network))
	event.Account = strings.ToLower(strings.TrimSpace(event.Account))
	event.Market = strings.ToUpper(strings.TrimSpace(event.Market))
	if (event.Venue != marketdata.VenueHyperliquid && event.Venue != marketdata.VenueLighter) ||
		(event.Network != "mainnet" && event.Network != "testnet") || event.Account == "" || event.Market == "" ||
		event.FillID <= 0 || event.OccurredMS <= 0 || event.LossE8 <= 0 {
		return ErrLossReconciliation
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.store.applyExternalLoss(ctx, event, s.now())
}

func (s *Service) commitSubmittedOrder(ctx context.Context, plan OrderPlan) (OrderPlan, error) {
	s.opMu.Lock()
	var targets []string
	if halted, ks, e := s.isKillHalted(ctx); e != nil {
		s.opMu.Unlock()
		return OrderPlan{}, e
	} else if halted && (plan.Status == StatusActive || plan.Status == StatusFilled) {
		targets = plan.prepareStop(ks)
	}
	err := s.store.commitReceipt(ctx, plan)
	s.opMu.Unlock()
	if err != nil {
		return OrderPlan{}, errors.Join(ErrExecutionUncertain, err)
	}
	s.store.notifyMutated()

	if len(targets) > 0 {
		if err := s.cancelStopped(ctx, stopWork{plan.ID, targets}); err != nil {
			return plan, err
		}
		cur, e := s.store.getPlan(ctx, plan.ID)
		if e != nil {
			return plan, e
		}
		for _, oid := range targets {
			if cur.stopPending(oid) {
				return cur, errors.New("mid-flight cancellation unresolved")
			}
		}
		return cur, nil
	}
	if (plan.Status == StatusActive || plan.Status == StatusFilled && plan.tracksIndividualFills()) && plan.VenueOrderID != "" {
		if changed, e := s.replayBoundFills(ctx, plan.VenueOrderRef(plan.VenueOrderID)); e != nil {
			return plan, errors.Join(ErrExecutionUncertain, e)
		} else if changed {
			return s.store.getPlan(ctx, plan.ID)
		}
	}
	return plan, nil
}

type tradeFeedKey struct{ v, sym, iv string }

type tradeAlert struct {
	severity  string
	tone      string
	category  string
	eventKey  string
	sound     string
	venue     string
	symbol    string
	title     string
	body      string
	dedupeKey string
}

func (s *Service) emitTradeAlert(ctx context.Context, a tradeAlert) {
	if s == nil || strings.TrimSpace(a.title) == "" {
		return
	}
	sev := strings.TrimSpace(a.severity)
	if sev == "" {
		sev = "info"
	}
	if s.cfg.OnTradeNotification != nil {
		s.cfg.OnTradeNotification(ctx, TradeNotification{
			Severity:  sev,
			Tone:      a.tone,
			Category:  a.category,
			EventKey:  a.eventKey,
			Sound:     a.sound,
			Venue:     a.venue,
			Symbol:    a.symbol,
			Title:     a.title,
			Body:      a.body,
			DedupeKey: a.dedupeKey,
		})
		return
	}
	if s.cfg.OnAlert != nil {
		s.cfg.OnAlert(ctx, sev, a.title, a.body)
	}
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
		feedVenue := strings.TrimSpace(p.MarketVenue)
		if feedVenue == "" {
			feedVenue = p.Venue
		}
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
	active, err := s.store.listPlans(ctx, StatusActive, 200)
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

	candleCache := s.fetchCandlesMap(ctx, active)
	var totalLossDelta float64
	var pendingAlerts []tradeAlert
	var pendingCloses []paperCloseEvent
	var pendingFills []PaperFill
	var held error

	for _, orig := range active {
		if orig.ExchangeManaged {
			continue
		}
		sum.Evaluated++
		feedVenue := strings.TrimSpace(orig.MarketVenue)
		if feedVenue == "" {
			feedVenue = orig.Venue
		}
		candles := candleCache[tradeFeedKey{feedVenue, orig.Symbol, orig.Interval}]
		if len(candles) == 0 {
			continue
		}

		if orig.Simulated {
			s.opMu.Lock()
			cur, gErr := s.store.getPlan(ctx, orig.ID)
			killedNow := s.IsKillSwitchActive(ctx)
			if gErr != nil || cur.Status != StatusActive || cur.ExchangeManaged || killedNow {
				s.opMu.Unlock()
				continue
			}
			p, changed, lossDelta, completed, triggered, alert, closes, fills := s.stepPaperPlanLocked(ctx, cur, candles, nowSec)
			if !changed {
				s.opMu.Unlock()
				continue
			}
			p.UpdatedAt = nowSec
			if p.LastEvaluatedAt == 0 {
				p.LastEvaluatedAt = nowSec
			}
			saved := s.store.savePlan(ctx, p) == nil
			s.opMu.Unlock()
			if saved {
				sum.Updated++
				if completed {
					sum.Completed++
				}
				if triggered {
					sum.Triggered++
				}
				totalLossDelta += lossDelta
				if alert != nil {
					pendingAlerts = append(pendingAlerts, *alert)
				}
				pendingCloses = append(pendingCloses, closes...)
				pendingFills = append(pendingFills, fills...)
			}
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
		if _, err := s.bindAccount(ctx, OrderRequest{AccountID: cur.AccountID, ExecutionMode: cur.ExecutionMode, Venue: cur.Venue, Symbol: cur.Symbol, Mode: cur.Mode, AgentID: cur.AgentID, ReduceOnly: cur.ReduceOnly, ExpectedNetwork: cur.ExecutionNetwork}); err != nil || (s.cfg.BindAccount != nil && cur.ExecutionNetwork == "") {
			if err == nil {
				err = errors.New("missing recorded execution network")
			}
			s.liveInFlight.Add(-1)
			held = errors.Join(held, fmt.Errorf("plan %s held for reconciliation: %w", cur.ID, err))
			continue
		}
		var attempt legAttempt
		p, changed, lossDelta, completed, triggered, alert := s.stepPlanUnlocked(ctx, cur, candles, nowSec, &attempt)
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
			totalLossDelta += lossDelta
			if alert != nil {
				pendingAlerts = append(pendingAlerts, *alert)
			}
		}
	}

	s.dispatchPaperSideEffects(ctx, pendingCloses, pendingAlerts, pendingFills, totalLossDelta)
	_, _ = s.MarkPaperPositions(ctx)
	if sum.Completed > 0 || len(pendingCloses) > 0 {
		s.notifyPaperStateChanged()
	}
	return sum, held
}

func (s *Service) stepPlanUnlocked(ctx context.Context, p OrderPlan, candles []marketdata.Candle, nowSec int64, attempt *legAttempt) (OrderPlan, bool, float64, bool, bool, *tradeAlert) {
	liveLeg := func(side string, qty, price float64, reduce bool) (LiveExecReceipt, error) {

		r, err := attempt.dispatch(ctx, s, p, func() (LiveExecReceipt, error) {
			return s.execLiveLeg(s.dispatchContext(ctx, p, "leg:"+p.ID), p, side, qty, price, reduce)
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
	var alert *tradeAlert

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
		var bid, ask float64
		if s.cfg.BookReader != nil {
			readVenue := strings.TrimSpace(p.MarketVenue)
			if readVenue == "" {
				readVenue = p.Venue
			}
			if b, a, ok := s.cfg.BookReader(ctx, readVenue, p.Symbol); ok {
				bid, ask = b, a
			}
		}
		targetPx := computeChaseLimitPrice(p.Side, bid, ask, latest.Close, p.ChaseOffsetBps, p.ChaseMaxPrice)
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
		receipt, mErr := attempt.dispatch(ctx, s, p, func() (LiveExecReceipt, error) { return s.cfg.LiveModifier(ctx, p, targetPx, remQty) })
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
		receipt, lErr := attempt.dispatch(ctx, s, p, func() (LiveExecReceipt, error) {

			return s.cfg.LiveExecutor(s.dispatchContext(ctx, p, "leg:"+p.ID), clipReq, p.EntryPrice)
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
						alert = &tradeAlert{
							severity: "warn",
							tone:     "error",
							category: "reject",
							eventKey: "rejections",
							sound:    "error",
							venue:    p.Venue,
							symbol:   p.Symbol,
							title:    fmt.Sprintf("Bracket entry failed: %s", p.Symbol),
							body:     lErr.Error(),
						}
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
				alert = &tradeAlert{
					severity: "info",
					tone:     "success",
					category: "fill",
					eventKey: "fills",
					sound:    "fill",
					venue:    p.Venue,
					symbol:   p.Symbol,
					title:    fmt.Sprintf("Bracket entry filled: %s %s", strings.ToUpper(p.Side), p.Symbol),
					body:     fmt.Sprintf("%.6g @ %.4f", p.FilledQty, fillPx),
				}
			}
		}
		if p.FilledQty > 0 {
			var exitPrice float64
			hitReason := ""
			if p.Side == SideBuy {
				if latest.Low <= p.StopPrice {
					exitPrice = p.StopPrice
					hitReason = "Stop loss"
				} else if latest.High >= p.TargetPrice {
					exitPrice = p.TargetPrice
					hitReason = "Take profit"
				}
			} else {
				if latest.High >= p.StopPrice {
					exitPrice = p.StopPrice
					hitReason = "Stop loss"
				} else if latest.Low <= p.TargetPrice {
					exitPrice = p.TargetPrice
					hitReason = "Take profit"
				}
			}
			if hitReason != "" {
				if !p.Simulated {
					receipt, lErr := liveLeg(oppositeSide(p.Side), p.FilledQty, exitPrice, true)
					if lErr != nil {
						p.LastError = fmt.Sprintf("%s live exit failed: %v", hitReason, lErr)
						changed = true
						break
					}
					if receipt.FilledPrice > 0 {
						exitPrice = receipt.FilledPrice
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
				realized := calcRealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, exitPrice)
				p.RealizedPnLUSD = realized
				p.UnrealizedPnLUSD = 0
				p.Status = StatusTriggered
				if realized < 0 {
					lossDelta = -realized
				}
				triggered = true
				changed = true
				stopSev := "warn"
				stopTone := "warn"
				stopSound := "fill"
				if hitReason == "Take profit" {
					stopSev = "info"
					stopTone = "success"
					stopSound = "win"
				}
				alert = &tradeAlert{
					severity: stopSev,
					tone:     stopTone,
					category: "stop",
					eventKey: "stops",
					sound:    stopSound,
					venue:    p.Venue,
					symbol:   p.Symbol,
					title:    fmt.Sprintf("%s %s bracket %s", hitReason, p.Symbol, p.Side),
					body:     fmt.Sprintf("Closed @ %.4f (PnL $%.2f)", exitPrice, realized),
				}
			} else {
				uPnL := calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
				if uPnL != p.UnrealizedPnLUSD {
					p.UnrealizedPnLUSD = uPnL
					changed = true
				}
			}
		}

	case StrategyTrailingATR:
		if atr, ok := ComputeATR14(candles); ok {
			offset := atr * p.ATRMultiplier
			if p.Side == SideBuy {
				if latest.Low <= p.TrailingStopPrice {
					exitPrice := p.TrailingStopPrice
					if !p.Simulated {
						receipt, lErr := liveLeg(oppositeSide(p.Side), p.FilledQty, exitPrice, true)
						if lErr != nil {
							p.LastError = fmt.Sprintf("trailing stop live exit failed: %v", lErr)
							changed = true
							break
						}
						if receipt.FilledPrice > 0 {
							exitPrice = receipt.FilledPrice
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
					realized := calcRealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, exitPrice)
					p.RealizedPnLUSD = realized
					p.UnrealizedPnLUSD = 0
					p.Status = StatusTriggered
					if realized < 0 {
						lossDelta = -realized
					}
					triggered = true
					changed = true
					alert = &tradeAlert{
						severity: "warn",
						tone:     "warn",
						category: "stop",
						eventKey: "stops",
						sound:    "fill",
						venue:    p.Venue,
						symbol:   p.Symbol,
						title:    fmt.Sprintf("Trailing ATR triggered: %s", p.Symbol),
						body:     fmt.Sprintf("Exited @ %.4f (PnL $%.2f)", exitPrice, realized),
					}
				} else {
					cand := math.Max(p.EntryPrice*0.1, latest.Close-offset)
					if cand > p.TrailingStopPrice {
						p.TrailingStopPrice = cand
						changed = true
					}
					uPnL := calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
					if uPnL != p.UnrealizedPnLUSD {
						p.UnrealizedPnLUSD = uPnL
						changed = true
					}
				}
			} else {
				if latest.High >= p.TrailingStopPrice {
					exitPrice := p.TrailingStopPrice
					if !p.Simulated {
						receipt, lErr := liveLeg(oppositeSide(p.Side), p.FilledQty, exitPrice, true)
						if lErr != nil {
							p.LastError = fmt.Sprintf("trailing stop live exit failed: %v", lErr)
							changed = true
							break
						}
						if receipt.FilledPrice > 0 {
							exitPrice = receipt.FilledPrice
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
					realized := calcRealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, exitPrice)
					p.RealizedPnLUSD = realized
					p.UnrealizedPnLUSD = 0
					p.Status = StatusTriggered
					if realized < 0 {
						lossDelta = -realized
					}
					triggered = true
					changed = true
					alert = &tradeAlert{
						severity: "warn",
						tone:     "warn",
						category: "stop",
						eventKey: "stops",
						sound:    "fill",
						venue:    p.Venue,
						symbol:   p.Symbol,
						title:    fmt.Sprintf("Trailing ATR triggered: %s", p.Symbol),
						body:     fmt.Sprintf("Short exited @ %.4f (PnL $%.2f)", exitPrice, realized),
					}
				} else {
					cand := latest.Close + offset
					if p.TrailingStopPrice == 0 || cand < p.TrailingStopPrice {
						p.TrailingStopPrice = cand
						changed = true
					}
					uPnL := calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
					if uPnL != p.UnrealizedPnLUSD {
						p.UnrealizedPnLUSD = uPnL
						changed = true
					}
				}
			}
		}

	case StrategyGrid:
		if len(p.GridLevelPrices) != p.GridLevels || len(p.GridLevelSides) != p.GridLevels || len(p.GridLevelFilled) != p.GridLevels {
			refPx := p.EntryPrice
			if refPx <= 0 {
				refPx = latest.Close
			}
			initGridLevels(&p, refPx)
		}
		if p.GridFills < p.GridLevels && len(p.GridLevelPrices) > 0 {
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
				reduceOnly := false
				if p.Side == SideBuy && fillSide == SideSell && p.FilledQty > 0 {
					reduceOnly = true
				} else if p.Side == SideSell && fillSide == SideBuy && p.FilledQty > 0 {
					reduceOnly = true
				}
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
				p.GridLevelFilled[filledIdx] = true
				p.GridFills++
				if reduceOnly {
					closeQty := math.Min(sliceQty, p.FilledQty)
					realized := calcRealizedPnL(p.Side, closeQty, p.AvgFillPrice, fillPx)
					p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + realized)
					if realized < 0 {
						lossDelta = -realized
					}
					p.FilledQty = math.Max(0, p.FilledQty-closeQty)
					if p.FilledQty == 0 {
						p.AvgFillPrice = 0
					}
				} else {
					prevNotional := p.FilledQty * p.AvgFillPrice
					p.FilledQty = math.Min(p.Quantity, p.FilledQty+sliceQty)
					if p.FilledQty > 0 {
						p.AvgFillPrice = (prevNotional + sliceQty*fillPx) / p.FilledQty
					}
				}
				if fillSide == SideBuy && filledIdx+1 < n {
					p.GridLevelSides[filledIdx+1] = SideSell
					p.GridLevelFilled[filledIdx+1] = false
				} else if fillSide == SideSell && filledIdx-1 >= 0 {
					p.GridLevelSides[filledIdx-1] = SideBuy
					p.GridLevelFilled[filledIdx-1] = false
				}
				if p.GridFills >= p.GridLevels {
					p.Status = StatusCompleted
					completed = true
				}
				if p.FilledQty > 0 && p.AvgFillPrice > 0 {
					p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
				} else {
					p.UnrealizedPnLUSD = 0
				}
				alert = &tradeAlert{
					severity: "info",
					tone:     "success",
					category: "fill",
					eventKey: "fills",
					sound:    "fill",
					venue:    p.Venue,
					symbol:   p.Symbol,
					title:    fmt.Sprintf("Grid %s filled: %s (%d/%d)", strings.ToUpper(fillSide), p.Symbol, p.GridFills, p.GridLevels),
					body:     fmt.Sprintf("%.6g @ %.4f", sliceQty, fillPx),
				}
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
			alert = &tradeAlert{
				severity: "info",
				tone:     "success",
				category: "fill",
				eventKey: "fills",
				sound:    "fill",
				venue:    p.Venue,
				symbol:   p.Symbol,
				title:    fmt.Sprintf("%s slice %d/%d filled: %s", strings.ToUpper(p.Strategy), p.SlicesFilled, p.Slices, p.Symbol),
				body:     fmt.Sprintf("%s %.6g @ %.4f", strings.ToUpper(p.Side), execQty, fillPx),
			}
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
	s.opMu.Lock()
	p, err := s.store.getPlan(ctx, id)
	if err != nil {
		s.opMu.Unlock()
		return OrderPlan{}, err
	}
	if p.Status != StatusActive {
		s.opMu.Unlock()
		return OrderPlan{}, fmt.Errorf("plan %s cannot be cancelled in status %q", p.ID, p.Status)
	}
	s.opMu.Unlock()

	if !p.Simulated {
		if cErr := s.cancelAllLiveLegs(ctx, p); cErr != nil {
			return OrderPlan{}, fmt.Errorf("live venue cancel failed: %w", cErr)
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
	s.emitTradeAlert(ctx, tradeAlert{
		severity:  "info",
		tone:      "info",
		category:  "cancel",
		eventKey:  "cancels",
		sound:     "fill",
		venue:     cancelledPlan.Venue,
		symbol:    cancelledPlan.Symbol,
		title:     fmt.Sprintf("Order cancelled: %s %s", strings.ToUpper(cancelledPlan.Side), cancelledPlan.Symbol),
		body:      fmt.Sprintf("%s order cancelled", cancelledPlan.Strategy),
		dedupeKey: "cancel:" + cancelledPlan.ID,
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
			initScaledLevels(&cur)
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
	if p.StopOrderID != oid && p.Strategy != StrategyIceberg && (!isSingleLegVenueStrategy(p.Strategy) || (len(p.TakeProfitLegs) > 0 && status == StatusFilled)) {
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
	s.emitTradeAlert(ctx, tradeAlert{
		severity: "info",
		tone:     "info",
		category: "stop",
		eventKey: "stops",
		sound:    "fill",
		venue:    p.Venue,
		symbol:   p.Symbol,
		title:    fmt.Sprintf("Auto-breakeven moved: %s", p.Symbol),
		body:     fmt.Sprintf("TP1 filled · SL moved to entry %.4f", p.EntryPrice),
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
	protected := map[string]bool{strings.TrimSpace(p.StopOrderID): true}
	for _, leg := range p.TakeProfitLegs {
		protected[strings.TrimSpace(leg.VenueOrderID)] = true
	}
	ids := uniquePlanVenueOrderIDs(*p)
	if p.ExchangeManaged && len(ids) == 0 && p.StopOrderID == "" && len(p.TakeProfitLegs) == 0 {
		// Do not dispatch an unbound cancellation or silently close this plan.
		p.StopLegs = map[string]string{"": "missing_order_id"}
		return nil
	}
	var targets []string
	for _, oid := range ids {
		if _, retired := p.ReplacedOrderIDs[oid]; retired || protected[oid] || p.StopLegs[oid] != "" {
			continue
		}
		if p.Strategy == StrategyIceberg && oid != p.VenueOrderID {
			continue
		}
		if p.StopLegs == nil {
			p.StopLegs = make(map[string]string)
		}
		p.StopLegs[oid] = "pending"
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
	plans, bots, _, err := s.store.stopIDs(ctx)
	if err != nil {
		return nil, err
	}
	var work []stopWork
	var errs []error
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
		s.opMu.Unlock()
		if err != nil {
			return err
		}
		if !p.StopOpen || !p.stopPending(oid) {
			continue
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
	return s.ChangeStop(ctx, active, reason, actor, nil)
}

// ChangeStop coordinates the other local controls after latching and before
// dispatch. On resume verify reconciliation before releasing any controls.
func (s *Service) ChangeStop(ctx context.Context, active bool, reason, actor string, controls func() error) (KillState, error) {
	k := KillState{Active: active, Reason: strings.TrimSpace(reason), UpdatedBy: strings.TrimSpace(actor), UpdatedAt: s.now().UTC().Unix()}
	if k.UpdatedBy == "" {
		k.UpdatedBy = "owner"
	}
	if active && k.Reason == "" {
		k.Reason = "Owner emergency kill switch"
	}
	s.stopMu.Lock()
	s.opMu.Lock()
	if !active {
		defer s.stopMu.Unlock()
		cur, err := s.checkStop(ctx)
		s.opMu.Unlock()
		if err != nil {
			return cur, err
		}
		if controls != nil {
			if err = controls(); err != nil {
				return cur, err
			}
		}
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if cur, err = s.checkStop(ctx); err != nil {
			return cur, err
		}
		if err = s.store.setKill(ctx, k); err != nil {
			return cur, err
		}
		return k, nil
	}
	work, localErr := s.stopLocal(ctx, k)
	s.opMu.Unlock()
	var controlErr error
	if controls != nil {
		controlErr = controls()
	}
	s.stopMu.Unlock()
	var errs []error
	for _, item := range work {
		if err := s.cancelStopped(ctx, item); err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				break
			}
		}
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	s.opMu.Lock()
	state, err := s.checkStop(readCtx)
	s.opMu.Unlock()
	if state.Active {
		s.notifyPaperStateChanged()
		s.emitTradeAlert(ctx, tradeAlert{severity: "critical", tone: "error", category: "kill_switch", eventKey: "kill_switch", sound: "error", title: "Trading kill switch activated", body: fmt.Sprintf("Halted by %s: %s", k.UpdatedBy, k.Reason), dedupeKey: fmt.Sprintf("trade-kill:%d", k.UpdatedAt/60)})
	}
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
	if strings.TrimSpace(in.DrawdownAction) == "" {
		in.DrawdownAction = cur.DrawdownAction
		if strings.TrimSpace(in.DrawdownAction) == "" {
			in.DrawdownAction = DrawdownActionPauseAll
		}
	} else {
		in.DrawdownAction = strings.ToLower(strings.TrimSpace(in.DrawdownAction))
	}
	if !in.DrawdownBreakerEnabled {
		in.DrawdownTripped = false
		in.DrawdownTrippedAt = 0
		in.DrawdownTrippedReason = ""
		in.DrawdownSizingScale = 1.0
	} else {
		in.DrawdownTripped = cur.DrawdownTripped
		in.DrawdownTrippedAt = cur.DrawdownTrippedAt
		in.DrawdownTrippedReason = cur.DrawdownTrippedReason
		in.DrawdownSizingScale = cur.DrawdownSizingScale
		if in.DrawdownSizingScale <= 0 {
			in.DrawdownSizingScale = 1.0
		}
	}
	if err := ValidateRiskPolicy(in); err != nil {
		return RiskPolicy{}, err
	}
	if err := s.store.savePolicy(ctx, in); err != nil {
		return RiskPolicy{}, err
	}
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
	status, trip, err := s.drawdown(ctx, totalEquityUSD, unrealizedPnLUSD, venues, true)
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

// ReadDrawdown projects a snapshot without rolling persisted policy or invoking any breaker.
func (s *Service) ReadDrawdown(ctx context.Context, total, unrealized float64, venues []DrawdownVenueBreakdown) (PortfolioDrawdownStatus, error) {
	status, _, err := s.drawdown(ctx, total, unrealized, venues, false)
	return status, err
}

func (s *Service) drawdown(ctx context.Context, totalEquityUSD, unrealizedPnLUSD float64, venues []DrawdownVenueBreakdown, apply bool) (PortfolioDrawdownStatus, bool, error) {
	s.opMu.Lock()
	var pol RiskPolicy
	var err error
	if apply {
		pol, err = s.refreshPolicyDay(ctx)
	} else {
		pol, err = s.store.getPolicy(ctx)
		rollPolicyDay(&pol, s.now().UTC().Format(time.DateOnly))
	}
	if err != nil {
		s.opMu.Unlock()
		return PortfolioDrawdownStatus{}, false, err
	}

	if math.IsNaN(totalEquityUSD) || math.IsInf(totalEquityUSD, 0) || math.IsNaN(unrealizedPnLUSD) || math.IsInf(unrealizedPnLUSD, 0) {
		s.opMu.Unlock()
		return PortfolioDrawdownStatus{}, false, errors.New("invalid portfolio valuation")
	}
	membership := drawdownMembership(venues)
	if pol.DailyPeakEquityUSD > 0 && pol.DrawdownMembership != membership {
		s.opMu.Unlock()
		return PortfolioDrawdownStatus{}, false, errors.New("portfolio membership changed, review and reset the daily peak")
	}
	effectiveEquity := totalEquityUSD
	if !pol.DrawdownIncludeUnrealized {
		effectiveEquity = totalEquityUSD - unrealizedPnLUSD
	}

	dirty := false
	if effectiveEquity > pol.DailyPeakEquityUSD {
		pol.DrawdownMembership = membership
		pol.DailyPeakEquityUSD = roundUSD(effectiveEquity)
		dirty = true
	}

	ddUSD := 0.0
	if pol.DailyPeakEquityUSD > effectiveEquity {
		ddUSD = roundUSD(pol.DailyPeakEquityUSD - effectiveEquity)
	}
	if pol.DailyLossUSD > ddUSD {
		ddUSD = roundUSD(pol.DailyLossUSD)
	}
	ddPct := 0.0
	if pol.DailyPeakEquityUSD > 1e-6 {
		ddPct = math.Round((ddUSD/pol.DailyPeakEquityUSD)*10000) / 100
	}

	newlyTripped := false
	if apply && pol.DrawdownBreakerEnabled && !pol.DrawdownTripped {
		var reason string
		if pol.MaxDailyDrawdownPct > 0 && ddPct >= pol.MaxDailyDrawdownPct {
			reason = fmt.Sprintf("Portfolio daily drawdown %.2f%% breached %.2f%% cap ($%.2f off $%.2f peak)", ddPct, pol.MaxDailyDrawdownPct, ddUSD, pol.DailyPeakEquityUSD)
		} else if pol.MaxDailyDrawdownUSD > 0 && ddUSD >= pol.MaxDailyDrawdownUSD {
			reason = fmt.Sprintf("Portfolio daily drawdown $%.2f breached $%.2f cap", ddUSD, pol.MaxDailyDrawdownUSD)
		}
		if reason != "" {
			pol.DrawdownTripped = true
			pol.DrawdownTrippedAt = s.now().UTC().Unix()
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

	if apply && dirty {
		if err := s.store.savePolicy(ctx, pol); err != nil {
			s.opMu.Unlock()
			return PortfolioDrawdownStatus{}, false, err
		}
	}
	nowSec := s.now().UTC().Unix()
	status := PortfolioDrawdownStatus{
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
		UpdatedAt:           nowSec,
		Venues:              venues,
	}
	s.opMu.Unlock()

	if newlyTripped {
		s.emitTradeAlert(ctx, tradeAlert{
			severity:  "critical",
			tone:      "error",
			category:  "drawdown",
			eventKey:  "drawdown",
			sound:     "error",
			title:     "Portfolio Drawdown Circuit Breaker Tripped",
			body:      fmt.Sprintf("%s · Action: %s", status.TrippedReason, status.Action),
			dedupeKey: fmt.Sprintf("drawdown-breaker:%s", status.Day),
		})
	}
	return status, newlyTripped, nil
}

// ResetDrawdownBreaker clears a tripped Portfolio Drawdown Circuit Breaker and re-anchors
// the daily peak watermark to currentEquityUSD.
func (s *Service) ResetDrawdownBreaker(ctx context.Context, currentEquityUSD float64, venues ...DrawdownVenueBreakdown) (PortfolioDrawdownStatus, error) {
	s.opMu.Lock()
	pol, err := s.refreshPolicyDay(ctx)
	if err != nil {
		s.opMu.Unlock()
		return PortfolioDrawdownStatus{}, err
	}
	if math.IsNaN(currentEquityUSD) || math.IsInf(currentEquityUSD, 0) || currentEquityUSD < 0 {
		s.opMu.Unlock()
		return PortfolioDrawdownStatus{}, errors.New("cannot reset breaker without non-negative equity")
	}
	pol.DrawdownTripped = false
	pol.DrawdownTrippedAt = 0
	pol.DrawdownTrippedReason = ""
	pol.DrawdownSizingScale = 1.0
	pol.DailyPeakEquityUSD = roundUSD(currentEquityUSD)
	pol.DrawdownMembership = drawdownMembership(venues)
	if err := s.store.savePolicy(ctx, pol); err != nil {
		s.opMu.Unlock()
		return PortfolioDrawdownStatus{}, err
	}
	nowSec := s.now().UTC().Unix()
	status := PortfolioDrawdownStatus{
		Enabled:             pol.DrawdownBreakerEnabled,
		Tripped:             false,
		Action:              pol.DrawdownAction,
		IncludeUnrealized:   pol.DrawdownIncludeUnrealized,
		MaxDailyDrawdownPct: pol.MaxDailyDrawdownPct,
		MaxDailyDrawdownUSD: pol.MaxDailyDrawdownUSD,
		TotalEquityUSD:      roundUSD(currentEquityUSD),
		DailyPeakEquityUSD:  roundUSD(currentEquityUSD),
		DrawdownUSD:         0,
		DrawdownPct:         0,
		DailyRealizedLoss:   roundUSD(pol.DailyLossUSD),
		SizingScale:         1.0,
		Day:                 pol.DailyLossDay,
		UpdatedAt:           nowSec,
	}
	s.opMu.Unlock()
	return status, nil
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
		closeSide := "sell"
		if strings.EqualFold(pos.Side, "sell") || strings.EqualFold(pos.Side, "short") {
			closeSide = "buy"
		}
		_, sErr := s.SubmitOrder(ctx, OrderRequest{
			Venue:         pos.Venue,
			Symbol:        pos.Symbol,
			Interval:      "1m",
			ExecutionMode: ExecutionModePaper,
			Strategy:      StrategyMarket,
			Side:          closeSide,
			Quantity:      pos.Quantity,
			ReduceOnly:    true,
			Mode:          ModeBot,
			Source:        SourceBot,
			AgentNote:     reason,
		})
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
	for _, p := range plans {
		if p.Status == StatusActive {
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
func (s *Service) ActivePaperFeedTargets(ctx context.Context) [][2]string {
	if s == nil || s.store == nil {
		return nil
	}
	s.opMu.Lock()
	openPos, _ := s.store.openPaperPositions(ctx)
	activePlans, _ := s.store.listPlans(ctx, StatusActive, 200)
	s.opMu.Unlock()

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
		v := strings.TrimSpace(pl.MarketVenue)
		if v == "" {
			v = pl.Venue
		}
		add(v, pl.Symbol)
	}
	return out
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
