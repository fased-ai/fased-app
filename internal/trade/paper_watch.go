package trade

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
)

const defaultPaperMTMFlushInterval = 1500 * time.Millisecond

type cachedPaperPos struct {
	pos   PaperPosition
	dirty bool
}

type cachedPaperPlan struct {
	plan OrderPlan
}

type paperWatchIndex struct {
	loaded         bool
	killActive     bool
	cashUSD        float64
	sumIsoMargin   float64
	crossMM        float64
	positions      []cachedPaperPos
	plans          []cachedPaperPlan
	posBySym       map[string][]int
	planBySym      map[string][]int
	dirtyCount     int
	lastFlushAt    time.Time
	hasActivePlans bool
	hasOpenPos     bool
}

func (s *Service) mtmFlushInterval() time.Duration {
	if s != nil && s.paperMTMFlushInterval > 0 {
		return s.paperMTMFlushInterval
	}
	return defaultPaperMTMFlushInterval
}

// TaskExposure reads every open position for one task. Overlay unflushed
// marks without mutating the watch, rolling policy or loading display history.
// A non-nil error invalidates both amounts, including a partial scan.
func (s *Service) TaskExposure(ctx context.Context, taskID string) (lossUSD, capitalUSD float64, err error) {
	if taskID == "" {
		return 0, 0, errors.New("missing task identity")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	account, err := s.store.getPaperAccount(ctx)
	if err != nil {
		return 0, 0, err
	}
	var marks map[string]float64
	s.watchMu.Lock()
	if idx := s.watch; idx != nil && idx.loaded && idx.dirtyCount > 0 {
		marks = make(map[string]float64)
		for _, p := range idx.positions {
			if p.dirty && p.pos.TaskID == taskID {
				marks[p.pos.ID] = p.pos.UnrealizedPnLUSD
			}
		}
	}
	s.watchMu.Unlock()
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return 0, 0, errors.New("trade store closed")
	}
	rows, err := st.readerDB().QueryContext(ctx, `SELECT id,unrealized_pnl_usd FROM paper_positions WHERE status='open' AND task_id=?`, taskID)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var pnl float64
		if err := rows.Scan(&id, &pnl); err != nil {
			return 0, 0, err
		}
		if v, ok := marks[id]; ok {
			pnl = v
			delete(marks, id)
		}
		if math.IsNaN(pnl) || math.IsInf(pnl, 0) {
			return 0, 0, errors.New("invalid task mark")
		}
		if pnl < 0 {
			lossUSD -= pnl
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if len(marks) > 0 {
		return 0, 0, errors.New("unmatched task marks")
	}
	return lossUSD, account.InitialCapitalUSD, nil
}

// PaperHotPathStats exposes lightweight counters for diagnostics and regression tests.
func (s *Service) PaperHotPathStats() (fastShortCircuits, slowEvals, batchFlushes int64) {
	if s == nil {
		return 0, 0, 0
	}
	return s.paperTickFastShortCircuit.Load(), s.paperTickSlowPath.Load(), s.paperMTMBatchFlushes.Load()
}

func (s *Service) invalidatePaperWatch() {
	if s == nil {
		return
	}
	s.watchMu.Lock()
	s.watch = nil
	s.watchMu.Unlock()
}

func (s *Service) paperSymbolIndexKeys(venue, sym string) []string {
	clean := strings.TrimSpace(sym)
	if clean == "" {
		return nil
	}
	upper := strings.ToUpper(clean)
	keys := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	add := func(k string) {
		k = strings.ToUpper(strings.TrimSpace(k))
		if k == "" {
			return
		}
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	add(upper)
	if !strings.HasPrefix(clean, "@") && !strings.Contains(clean, "/") {
		add(canonicalPaperPerpSymbol(clean))
	}
	if s != nil && s.cfg.SymbolAliasResolver != nil {
		for _, alias := range s.cfg.SymbolAliasResolver(venue, clean) {
			add(alias)
			if !strings.HasPrefix(alias, "@") && !strings.Contains(alias, "/") {
				add(canonicalPaperPerpSymbol(alias))
			}
		}
	}
	return keys
}

func paperPlanNeedsTickEval(p OrderPlan, price float64) bool {
	if !isFinitePositive(price) {
		return false
	}
	switch p.Strategy {
	case StrategyLimit:
		return (p.Side == SideBuy && price <= p.EntryPrice) || (p.Side == SideSell && price >= p.EntryPrice)
	case StrategyChaseLimit:
		if (p.Side == SideBuy && price <= p.EntryPrice) || (p.Side == SideSell && price >= p.EntryPrice) {
			return true
		}
		target := computeChaseLimitPrice(p.Side, 0, 0, price, p.ChaseOffsetBps, p.ChaseMaxPrice)
		if p.EntryPrice <= 0 {
			return true
		}
		return math.Abs(target-p.EntryPrice)/p.EntryPrice >= 0.0001
	case StrategyIceberg:
		return (p.Side == SideBuy && price <= p.EntryPrice) || (p.Side == SideSell && price >= p.EntryPrice)
	case StrategyStopMarket:
		if p.TPSL == "tp" {
			return (p.Side == SideBuy && price <= p.TriggerPrice) || (p.Side == SideSell && price >= p.TriggerPrice)
		}
		return (p.Side == SideBuy && price >= p.TriggerPrice) || (p.Side == SideSell && price <= p.TriggerPrice)
	case StrategyStopLimit:
		if !p.StopTriggered {
			return (p.Side == SideBuy && price >= p.TriggerPrice) || (p.Side == SideSell && price <= p.TriggerPrice)
		}
		return (p.Side == SideBuy && price <= p.EntryPrice) || (p.Side == SideSell && price >= p.EntryPrice)
	case StrategyOCO:
		if p.TargetPrice > p.StopPrice {
			return price >= p.TargetPrice || price <= p.StopPrice
		}
		return price <= p.TargetPrice || price >= p.StopPrice
	case StrategyScaled:
		if len(p.GridLevelPrices) == 0 || len(p.GridLevelFilled) != len(p.GridLevelPrices) {
			return true
		}
		for i, lvl := range p.GridLevelPrices {
			if p.GridLevelFilled[i] {
				continue
			}
			if (p.Side == SideBuy && price <= lvl) || (p.Side == SideSell && price >= lvl) {
				return true
			}
		}
		return false
	case StrategyTrailingPct:
		if p.TriggerPrice > 0 && !p.StopTriggered {
			return (p.Side == SideSell && price >= p.TriggerPrice) || (p.Side == SideBuy && price <= p.TriggerPrice)
		}
		if p.TrailPeakPrice <= 0 {
			return true
		}
		if p.Side == SideSell {
			return price > p.TrailPeakPrice || (p.TrailingStopPrice > 0 && price <= p.TrailingStopPrice)
		}
		return price < p.TrailPeakPrice || (p.TrailingStopPrice > 0 && price >= p.TrailingStopPrice)
	case StrategyBracket:
		if p.FilledQty == 0 {
			return (p.Side == SideBuy && price <= p.EntryPrice) || (p.Side == SideSell && price >= p.EntryPrice)
		}
		if p.Side == SideBuy {
			if p.StopPrice > 0 && price <= p.StopPrice {
				return true
			}
			for _, leg := range p.TakeProfitLegs {
				if !leg.Triggered && leg.Price > 0 && price >= leg.Price {
					return true
				}
			}
			return p.TargetPrice > 0 && price >= p.TargetPrice
		}
		if p.StopPrice > 0 && price >= p.StopPrice {
			return true
		}
		for _, leg := range p.TakeProfitLegs {
			if !leg.Triggered && leg.Price > 0 && price <= leg.Price {
				return true
			}
		}
		return p.TargetPrice > 0 && price <= p.TargetPrice
	case StrategyGrid:
		if len(p.GridLevelPrices) != p.GridLevels || len(p.GridLevelSides) != p.GridLevels || len(p.GridLevelFilled) != p.GridLevels {
			return true
		}
		if p.GridFills >= p.GridLevels {
			return false
		}
		for i, lvl := range p.GridLevelPrices {
			if p.GridLevelFilled[i] {
				continue
			}
			if p.GridLevelSides[i] == SideBuy && price <= lvl {
				return true
			}
			if p.GridLevelSides[i] == SideSell && price >= lvl {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func paperPosThresholdCrossed(p PaperPosition, price float64) bool {
	if p.Status != "open" || p.Quantity <= 0 || !isFinitePositive(price) {
		return false
	}
	if p.TrailPercent > 0 {
		if p.TrailPeakPrice <= 0 {
			return true
		}
		if p.Side == SideBuy && price > p.TrailPeakPrice {
			return true
		}
		if p.Side == SideSell && price < p.TrailPeakPrice {
			return true
		}
	}
	if p.Side == SideBuy {
		if p.StopPrice > 0 && price <= p.StopPrice {
			return true
		}
		for _, leg := range p.TakeProfitLegs {
			if !leg.Triggered && leg.Price > 0 && price >= leg.Price {
				return true
			}
		}
		if p.TargetPrice > 0 && price >= p.TargetPrice {
			return true
		}
	} else {
		if p.StopPrice > 0 && price >= p.StopPrice {
			return true
		}
		for _, leg := range p.TakeProfitLegs {
			if !leg.Triggered && leg.Price > 0 && price <= leg.Price {
				return true
			}
		}
		if p.TargetPrice > 0 && price <= p.TargetPrice {
			return true
		}
	}
	if positionCanLiquidate(p) && p.MarginMode == "isolated" {
		uPnL := calcUnrealizedPnL(p.Side, p.Quantity, p.EntryPrice, price)
		if p.IsolatedMarginUSD+uPnL <= p.MaintenanceMarginUSD*1.005 {
			return true
		}
	}
	return false
}

func (idx *paperWatchIndex) crossMarginAtRisk(overrideIdx int, overridePrice float64) bool {
	if idx == nil || idx.crossMM <= 0 {
		return false
	}
	var crossUPnL float64
	for i := range idx.positions {
		p := idx.positions[i].pos
		if p.Status != "open" || p.Quantity <= 0 || p.MarginMode == "isolated" {
			continue
		}
		if i == overrideIdx && isFinitePositive(overridePrice) {
			crossUPnL += calcUnrealizedPnL(p.Side, p.Quantity, p.EntryPrice, overridePrice)
		} else {
			crossUPnL += p.UnrealizedPnLUSD
		}
	}
	crossEquity := (idx.cashUSD - idx.sumIsoMargin) + crossUPnL
	return crossEquity <= idx.crossMM*1.005
}

func (idx *paperWatchIndex) crossMarginAtRiskMulti(overrides map[int]float64) bool {
	if idx == nil || idx.crossMM <= 0 {
		return false
	}
	var crossUPnL float64
	for i := range idx.positions {
		p := idx.positions[i].pos
		if p.Status != "open" || p.Quantity <= 0 || p.MarginMode == "isolated" {
			continue
		}
		if px, ok := overrides[i]; ok && isFinitePositive(px) {
			crossUPnL += calcUnrealizedPnL(p.Side, p.Quantity, p.EntryPrice, px)
		} else {
			crossUPnL += p.UnrealizedPnLUSD
		}
	}
	crossEquity := (idx.cashUSD - idx.sumIsoMargin) + crossUPnL
	return crossEquity <= idx.crossMM*1.005
}

func (s *Service) rebuildPaperWatchLocked(ctx context.Context) (*paperWatchIndex, error) {
	ks, kErr := s.store.getKill(ctx)
	if kErr != nil {
		return nil, kErr
	}
	acc, aErr := s.store.getPaperAccount(ctx)
	if aErr != nil {
		return nil, aErr
	}
	openPos, pErr := s.store.listPaperPositions(ctx, "open", 500)
	if pErr != nil {
		return nil, pErr
	}
	activePlans, lErr := s.store.listPlans(ctx, StatusActive, 200)
	if lErr != nil {
		return nil, lErr
	}

	idx := &paperWatchIndex{
		loaded:      true,
		killActive:  ks.Active,
		cashUSD:     acc.CashUSD,
		posBySym:    make(map[string][]int, len(openPos)*2),
		planBySym:   make(map[string][]int, len(activePlans)*2),
		lastFlushAt: s.now(),
	}
	for _, p := range openPos {
		if p.Status != "open" || p.Quantity <= 0 {
			continue
		}
		posIdx := len(idx.positions)
		idx.positions = append(idx.positions, cachedPaperPos{pos: p})
		idx.hasOpenPos = true
		if p.MarginMode == "isolated" {
			idx.sumIsoMargin += p.IsolatedMarginUSD
		} else if positionCanLiquidate(p) {
			idx.crossMM += p.MaintenanceMarginUSD
		}
		for _, k := range s.paperSymbolIndexKeys(p.Venue, p.Symbol) {
			idx.posBySym[k] = append(idx.posBySym[k], posIdx)
		}
	}
	for _, pl := range activePlans {
		if !pl.Simulated {
			continue
		}
		if pl.Strategy == StrategyTrailingATR || pl.Strategy == StrategyDCA || pl.Strategy == StrategyTWAP {
			continue
		}
		plIdx := len(idx.plans)
		idx.plans = append(idx.plans, cachedPaperPlan{plan: pl})
		idx.hasActivePlans = true
		v := pl.MarketVenue
		if strings.TrimSpace(v) == "" {
			v = pl.Venue
		}
		for _, k := range s.paperSymbolIndexKeys(v, pl.Symbol) {
			idx.planBySym[k] = append(idx.planBySym[k], plIdx)
		}
	}

	s.watchMu.Lock()
	s.watch = idx
	s.watchMu.Unlock()
	return idx, nil
}

func (s *Service) ensurePaperWatchLoaded(ctx context.Context) (*paperWatchIndex, error) {
	s.watchMu.RLock()
	idx := s.watch
	s.watchMu.RUnlock()
	if idx != nil && idx.loaded {
		return idx, nil
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.watchMu.RLock()
	idx = s.watch
	s.watchMu.RUnlock()
	if idx != nil && idx.loaded {
		return idx, nil
	}
	return s.rebuildPaperWatchLocked(ctx)
}

func (s *Service) collectDirtyMarksForFlush() ([]PaperPosition, float64, bool) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	idx := s.watch
	if idx == nil || !idx.loaded || idx.dirtyCount == 0 {
		return nil, 0, false
	}
	allOpen := make([]PaperPosition, len(idx.positions))
	for i := range idx.positions {
		allOpen[i] = idx.positions[i].pos
		idx.positions[i].dirty = false
	}
	idx.dirtyCount = 0
	idx.lastFlushAt = s.now()
	return allOpen, idx.cashUSD, true
}

func (s *Service) flushDirtyPaperMarksLocked(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	allOpen, cashUSD, ok := s.collectDirtyMarksForFlush()
	if !ok || len(allOpen) == 0 {
		return
	}
	recomputeLiquidationsLocked(PaperAccount{CashUSD: cashUSD}, allOpen)
	var spotUpdates []PaperSpotBalance
	for _, pos := range allOpen {
		if !isSpotPaperMarket(pos.Venue, pos.Symbol) {
			continue
		}
		if pos.Status != "open" || pos.Quantity <= 1e-12 || !strings.EqualFold(pos.Side, SideBuy) {
			continue
		}
		mark := pos.MarkPrice
		if mark <= 0 {
			mark = pos.EntryPrice
		}
		costBasis := roundUSD(pos.Quantity * pos.EntryPrice)
		marketValue := roundUSD(pos.Quantity * mark)
		spotUpdates = append(spotUpdates, PaperSpotBalance{
			Venue:            pos.Venue,
			Symbol:           pos.Symbol,
			Asset:            spotBaseAsset(pos.Symbol),
			Quantity:         pos.Quantity,
			AvgEntryPrice:    pos.EntryPrice,
			MarkPrice:        mark,
			CostBasisUSD:     costBasis,
			MarketValueUSD:   marketValue,
			UnrealizedPnLUSD: roundUSD(marketValue - costBasis),
			RealizedPnLUSD:   pos.RealizedPnLUSD,
			FeesUSD:          pos.FeesUSD,
			UpdatedAt:        pos.UpdatedAt,
		})
	}
	if err := s.store.savePaperMarksBatchTx(ctx, allOpen, spotUpdates); err == nil {
		s.paperMTMBatchFlushes.Add(1)
	}
}

func (s *Service) flushDirtyPaperMarks(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	s.watchMu.RLock()
	dirty := s.watch != nil && s.watch.dirtyCount > 0
	s.watchMu.RUnlock()
	if !dirty {
		return
	}
	s.opMu.Lock()
	s.flushDirtyPaperMarksLocked(ctx)
	s.opMu.Unlock()
}

func (s *Service) matchWatchCandidates(idx *paperWatchIndex, normVenue, normSym string) (posIdxList []int, planIdxList []int) {
	keys := s.paperSymbolIndexKeys(normVenue, normSym)
	var seenPos map[int]struct{}
	var seenPlan map[int]struct{}
	for _, k := range keys {
		if list := idx.posBySym[k]; len(list) > 0 {
			for _, pi := range list {
				if seenPos != nil {
					if _, dup := seenPos[pi]; dup {
						continue
					}
				}
				p := idx.positions[pi].pos
				if !paperVenueMatches(p.Venue, "", normVenue) || !s.paperSymbolMatches(p.Venue, p.Symbol, normSym) {
					continue
				}
				if seenPos == nil {
					seenPos = make(map[int]struct{}, len(list))
				}
				seenPos[pi] = struct{}{}
				posIdxList = append(posIdxList, pi)
			}
		}
		if list := idx.planBySym[k]; len(list) > 0 {
			for _, pli := range list {
				if seenPlan != nil {
					if _, dup := seenPlan[pli]; dup {
						continue
					}
				}
				pl := idx.plans[pli].plan
				if !paperVenueMatches(pl.Venue, pl.MarketVenue, normVenue) || !s.paperSymbolMatches(normVenue, pl.Symbol, normSym) {
					continue
				}
				if seenPlan == nil {
					seenPlan = make(map[int]struct{}, len(list))
				}
				seenPlan[pli] = struct{}{}
				planIdxList = append(planIdxList, pli)
			}
		}
	}
	return posIdxList, planIdxList
}

// fastProcessTick handles unwatched symbols and non-crossing MTM updates in O(1) RAM
// without acquiring opMu or hitting SQLite. Returns handled=false when a trigger/TP/SL/liq
// threshold crosses and the full execution slow path must run.
func (s *Service) fastProcessTick(ctx context.Context, normVenue, normSym string, price float64, tsSec int64) (bool, error) {
	idx, err := s.ensurePaperWatchLoaded(ctx)
	if err != nil {
		return false, err
	}

	s.watchMu.RLock()
	if s.watch != idx || !idx.loaded {
		s.watchMu.RUnlock()
		return false, nil
	}
	if idx.killActive {
		s.watchMu.RUnlock()
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}
	if !idx.hasOpenPos && !idx.hasActivePlans {
		s.watchMu.RUnlock()
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}
	posMatches, planMatches := s.matchWatchCandidates(idx, normVenue, normSym)
	if len(posMatches) == 0 && len(planMatches) == 0 {
		s.watchMu.RUnlock()
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}
	for _, pli := range planMatches {
		if paperPlanNeedsTickEval(idx.plans[pli].plan, price) {
			s.watchMu.RUnlock()
			return false, nil
		}
	}
	for _, pi := range posMatches {
		p := idx.positions[pi].pos
		if paperPosThresholdCrossed(p, price) {
			s.watchMu.RUnlock()
			return false, nil
		}
		if p.MarginMode != "isolated" && idx.crossMarginAtRisk(pi, price) {
			s.watchMu.RUnlock()
			return false, nil
		}
	}
	s.watchMu.RUnlock()

	if s.cfg.ExternalKillActive != nil && s.cfg.ExternalKillActive(ctx) {
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}

	if len(posMatches) == 0 {
		// Matched only active plans, none triggered.
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}

	// Update matching open positions' mark price & MAE/MFE in RAM and batch-flush every ~1.5s.
	flushDue := false
	s.watchMu.Lock()
	if s.watch != idx || !idx.loaded {
		s.watchMu.Unlock()
		return false, nil
	}
	for _, pi := range posMatches {
		if pi >= len(idx.positions) {
			s.watchMu.Unlock()
			return false, nil
		}
		p := &idx.positions[pi].pos
		if tsSec < max(p.OpenedAt, p.UpdatedAt) {
			continue
		}
		if paperPosThresholdCrossed(*p, price) {
			s.watchMu.Unlock()
			return false, nil
		}
		if p.MarginMode != "isolated" && idx.crossMarginAtRisk(pi, price) {
			s.watchMu.Unlock()
			return false, nil
		}
		p.MarkPrice = price
		p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.Quantity, p.EntryPrice, price)
		UpdatePaperPositionExcursion(p, price)
		p.UpdatedAt = tsSec
		if !idx.positions[pi].dirty {
			idx.positions[pi].dirty = true
			idx.dirtyCount++
		}
	}
	if idx.dirtyCount > 0 && s.now().Sub(idx.lastFlushAt) >= s.mtmFlushInterval() {
		flushDue = true
	}
	s.watchMu.Unlock()

	s.paperTickFastShortCircuit.Add(1)
	if flushDue {
		s.flushDirtyPaperMarks(ctx)
	}
	return true, nil
}

// fastProcessAllMids short-circuits allMids batches in O(active_positions + active_plans) RAM
// when no paper state exists or no trigger/TP/SL/liq threshold is crossed.
func (s *Service) fastProcessAllMids(ctx context.Context, normVenue string, mids map[string]float64, tsSec int64) (bool, error) {
	idx, err := s.ensurePaperWatchLoaded(ctx)
	if err != nil {
		return false, err
	}

	s.watchMu.RLock()
	if s.watch != idx || !idx.loaded {
		s.watchMu.RUnlock()
		return false, nil
	}
	if idx.killActive || (!idx.hasOpenPos && !idx.hasActivePlans) {
		s.watchMu.RUnlock()
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}
	// Build normalized lookup only when we actually have active paper positions or plans.
	upperMids := make(map[string]float64, len(mids))
	for k, v := range mids {
		if isFinitePositive(v) {
			upperMids[strings.ToUpper(strings.TrimSpace(k))] = v
		}
	}
	if len(upperMids) == 0 {
		s.watchMu.RUnlock()
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}
	lookup := func(venue, sym string) (float64, bool) {
		for _, k := range s.paperSymbolIndexKeys(venue, sym) {
			if px, ok := upperMids[k]; ok {
				return px, true
			}
		}
		return 0, false
	}

	for _, cpl := range idx.plans {
		pl := cpl.plan
		if !paperVenueMatches(pl.Venue, pl.MarketVenue, normVenue) {
			continue
		}
		px, ok := lookup(normVenue, pl.Symbol)
		if !ok {
			continue
		}
		if paperPlanNeedsTickEval(pl, px) {
			s.watchMu.RUnlock()
			return false, nil
		}
	}

	var posUpdates map[int]float64
	hasCrossUpdate := false
	for i := range idx.positions {
		p := idx.positions[i].pos
		if !paperVenueMatches(p.Venue, "", normVenue) {
			continue
		}
		px, ok := lookup(p.Venue, p.Symbol)
		if !ok {
			continue
		}
		if paperPosThresholdCrossed(p, px) {
			s.watchMu.RUnlock()
			return false, nil
		}
		if posUpdates == nil {
			posUpdates = make(map[int]float64, 4)
		}
		posUpdates[i] = px
		if p.MarginMode != "isolated" {
			hasCrossUpdate = true
		}
	}
	if hasCrossUpdate && idx.crossMarginAtRiskMulti(posUpdates) {
		s.watchMu.RUnlock()
		return false, nil
	}
	s.watchMu.RUnlock()

	if s.cfg.ExternalKillActive != nil && s.cfg.ExternalKillActive(ctx) {
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}
	if len(posUpdates) == 0 {
		s.paperTickFastShortCircuit.Add(1)
		return true, nil
	}

	flushDue := false
	s.watchMu.Lock()
	if s.watch != idx || !idx.loaded {
		s.watchMu.Unlock()
		return false, nil
	}
	if hasCrossUpdate && idx.crossMarginAtRiskMulti(posUpdates) {
		s.watchMu.Unlock()
		return false, nil
	}
	for pi, px := range posUpdates {
		if pi >= len(idx.positions) {
			s.watchMu.Unlock()
			return false, nil
		}
		p := &idx.positions[pi].pos
		if tsSec < max(p.OpenedAt, p.UpdatedAt) {
			continue
		}
		if paperPosThresholdCrossed(*p, px) {
			s.watchMu.Unlock()
			return false, nil
		}
		p.MarkPrice = px
		p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.Quantity, p.EntryPrice, px)
		UpdatePaperPositionExcursion(p, px)
		p.UpdatedAt = tsSec
		if !idx.positions[pi].dirty {
			idx.positions[pi].dirty = true
			idx.dirtyCount++
		}
	}
	if idx.dirtyCount > 0 && s.now().Sub(idx.lastFlushAt) >= s.mtmFlushInterval() {
		flushDue = true
	}
	s.watchMu.Unlock()

	s.paperTickFastShortCircuit.Add(1)
	if flushDue {
		s.flushDirtyPaperMarks(ctx)
	}
	return true, nil
}
