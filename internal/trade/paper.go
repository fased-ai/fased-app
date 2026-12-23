package trade

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func roundUSD6(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*1_000_000) / 1_000_000
}

func newRandomHexID(prefix string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

func isSpotPaperMarket(venue, symbol string) bool {
	v := strings.ToLower(strings.TrimSpace(venue))
	switch v {
	case marketdata.VenueSolana, marketdata.VenueDEX, "yahoo", "alpaca", "sec", "fred", "onchain",
		"coinbase", "kraken", "bitstamp", "gemini", "custom":
		return true
	}
	sym := strings.TrimSpace(symbol)
	upper := strings.ToUpper(sym)
	return strings.HasPrefix(sym, "@") ||
		strings.Contains(sym, "/") ||
		strings.HasSuffix(upper, "-SPOT") ||
		strings.HasSuffix(upper, "_SPOT")
}

func spotBaseAsset(symbol string) string {
	sym := strings.TrimSpace(symbol)
	if idx := strings.Index(sym, "/"); idx > 0 {
		return strings.ToUpper(strings.TrimSpace(sym[:idx]))
	}
	upper := strings.ToUpper(sym)
	for _, suf := range []string{"-SPOT", "_SPOT", "-USDC", "-USDT", "-USD"} {
		if strings.HasSuffix(upper, suf) && len(upper) > len(suf) {
			return upper[:len(upper)-len(suf)]
		}
	}
	return upper
}

func maintenanceMarginRate(leverage uint32) float64 {
	if leverage <= 1 {
		return 0
	}
	mm := 0.5 / float64(leverage)
	if mm > 0.05 {
		mm = 0.05
	}
	if mm < 0.005 {
		mm = 0.005
	}
	return mm
}

func positionMaintenanceMarginRate(venue, symbol, side string, leverage uint32) float64 {
	if isSpotPaperMarket(venue, symbol) {
		return 0
	}
	if leverage <= 1 {
		if strings.EqualFold(strings.TrimSpace(side), SideSell) {
			return 0.05
		}
		return 0
	}
	return maintenanceMarginRate(leverage)
}

func positionCanLiquidate(p PaperPosition) bool {
	if p.Status != "open" || p.Quantity <= 0 || isSpotPaperMarket(p.Venue, p.Symbol) {
		return false
	}
	return p.Leverage > 1 || strings.EqualFold(strings.TrimSpace(p.Side), SideSell)
}

func paperVenueMatches(planVenue, marketVenue, tickVenue string) bool {
	tv := strings.ToLower(strings.TrimSpace(tickVenue))
	pv := strings.ToLower(strings.TrimSpace(planVenue))
	mv := strings.ToLower(strings.TrimSpace(marketVenue))
	if tv == "" {
		return false
	}
	if mv != "" {
		return mv == tv
	}
	if pv == tv {
		return true
	}
	if (pv == marketdata.VenueHyperliquid || pv == marketdata.VenueHyperliquidTestnet) &&
		(tv == marketdata.VenueHyperliquid || tv == marketdata.VenueHyperliquidTestnet) {
		return true
	}
	if (pv == marketdata.VenueLighter || pv == marketdata.VenueLighterTestnet) &&
		(tv == marketdata.VenueLighter || tv == marketdata.VenueLighterTestnet) {
		return true
	}
	return false
}

func canonicalPaperPerpSymbol(symbol string) string {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	if s == "" || strings.HasPrefix(s, "@") || strings.Contains(s, "/") {
		return s
	}
	if idx := strings.Index(s, ":"); idx >= 0 {
		prefix := s[:idx+1]
		rest := s[idx+1:]
		for _, suf := range []string{"-PERP", "-USDC", "-USDT", "-USD"} {
			if strings.HasSuffix(rest, suf) && len(rest) > len(suf) {
				rest = rest[:len(rest)-len(suf)]
				break
			}
		}
		return prefix + rest
	}
	for _, suf := range []string{"-PERP", "_PERP", "-USDC", "-USDT", "-USD"} {
		if strings.HasSuffix(s, suf) && len(s) > len(suf) {
			return s[:len(s)-len(suf)]
		}
	}
	for _, suf := range []string{"USDT", "USDC", "USD"} {
		if strings.HasSuffix(s, suf) && len(s) > len(suf)+1 {
			return s[:len(s)-len(suf)]
		}
	}
	return s
}

func (s *Service) paperSymbolMatches(venue, targetSym, tickSym string) bool {
	a := strings.TrimSpace(targetSym)
	b := strings.TrimSpace(tickSym)
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(a, b) {
		return true
	}
	if !strings.HasPrefix(a, "@") && !strings.HasPrefix(b, "@") &&
		!strings.Contains(a, "/") && !strings.Contains(b, "/") {
		if canonicalPaperPerpSymbol(a) == canonicalPaperPerpSymbol(b) {
			return true
		}
	}
	if s != nil && s.cfg.SymbolAliasResolver != nil {
		for _, alias := range s.cfg.SymbolAliasResolver(venue, a) {
			if strings.EqualFold(alias, b) {
				return true
			}
		}
		for _, alias := range s.cfg.SymbolAliasResolver(venue, b) {
			if strings.EqualFold(alias, a) {
				return true
			}
		}
	}
	return false
}

func (s *Service) syncSpotBalanceLocked(ctx context.Context, pos PaperPosition) error {
	if !isSpotPaperMarket(pos.Venue, pos.Symbol) {
		return nil
	}
	if pos.Status != "open" || pos.Quantity <= 1e-12 || !strings.EqualFold(pos.Side, SideBuy) {
		return s.store.deletePaperSpotBalance(ctx, pos.Venue, pos.Symbol)
	}
	mark := pos.MarkPrice
	if mark <= 0 {
		mark = pos.EntryPrice
	}
	costBasis := roundUSD(pos.Quantity * pos.EntryPrice)
	marketValue := roundUSD(pos.Quantity * mark)
	return s.store.savePaperSpotBalance(ctx, PaperSpotBalance{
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

func computePaperAccountSummary(acc *PaperAccount, openPos []PaperPosition) {
	if acc == nil {
		return
	}
	var totalUPnL, usedMargin, totalMM float64
	openCount := 0
	for _, p := range openPos {
		if p.Status != "open" || p.Quantity <= 0 {
			continue
		}
		openCount++
		totalUPnL += p.UnrealizedPnLUSD
		usedMargin += p.IsolatedMarginUSD
		totalMM += p.MaintenanceMarginUSD
	}
	acc.UnrealizedPnLUSD = roundUSD(totalUPnL)
	acc.UsedMarginUSD = roundUSD(usedMargin)
	acc.EquityUSD = roundUSD(acc.CashUSD + totalUPnL)
	acc.FreeMarginUSD = roundUSD(acc.EquityUSD - usedMargin)
	acc.OpenPositionsCount = openCount
	if acc.EquityUSD > 0 {
		acc.MarginRatioPct = roundUSD((totalMM / acc.EquityUSD) * 100)
	} else if usedMargin > 0 {
		acc.MarginRatioPct = 100
	} else {
		acc.MarginRatioPct = 0
	}
}

type paperCloseEvent struct {
	fillID    string
	Pos       PaperPosition
	ExitPrice float64
	Reason    string
}

type paperFillSpec struct {
	DepthPriced       bool
	PlanID            string
	TaskID            string
	Venue             string
	Symbol            string
	Side              string
	Strategy          string
	Quantity          float64
	RefPrice          float64
	LimitPrice        float64
	IsMaker           bool
	ReduceOnly        bool
	Leverage          uint32
	MarginMode        string
	StopPrice         float64
	TargetPrice       float64
	TakeProfitLegs    []TakeProfitLeg
	BreakevenOnTP1    bool
	TrailPercent      float64
	InitialStopPrice  float64
	Note              string
	LiquidityOverride string
	NowSec            int64
}

type paperFillResult struct {
	FillPrice       float64
	FeeUSD          float64
	RealizedPnLUSD  float64
	FilledQty       float64
	PositionID      string
	LossDelta       float64
	ClosedPositions []paperCloseEvent
	Alerts          []tradeAlert
	Fills           []PaperFill
}

type paperMarkTick struct {
	venue  string
	symbol string
	price  float64
}

func recomputeLiquidationsLocked(acc PaperAccount, openPos []PaperPosition) {
	var sumIsoMargin, crossMM, totalCrossUPnL float64
	for _, p := range openPos {
		if p.Status != "open" || p.Quantity <= 0 {
			continue
		}
		if p.MarginMode == "isolated" {
			sumIsoMargin += p.IsolatedMarginUSD
		} else {
			crossMM += p.MaintenanceMarginUSD
			totalCrossUPnL += p.UnrealizedPnLUSD
		}
	}
	crossCash := acc.CashUSD - sumIsoMargin
	for i := range openPos {
		p := &openPos[i]
		if !positionCanLiquidate(*p) {
			p.LiquidationPrice = 0
			continue
		}
		var buffer float64
		if p.MarginMode == "isolated" {
			buffer = p.IsolatedMarginUSD - p.MaintenanceMarginUSD
		} else {
			otherCrossUPnL := totalCrossUPnL - p.UnrealizedPnLUSD
			buffer = crossCash + otherCrossUPnL - crossMM
		}
		if buffer < 0 {
			buffer = 0
		}
		deltaPx := buffer / p.Quantity
		if p.Side == SideBuy {
			liq := p.EntryPrice - deltaPx
			if liq < 0 {
				liq = 0
			}
			p.LiquidationPrice = liq
		} else {
			p.LiquidationPrice = p.EntryPrice + deltaPx
		}
	}
}

func (s *Service) applyPaperFillLocked(ctx context.Context, spec paperFillSpec) (paperFillResult, error) {
	s.flushDirtyPaperMarksLocked(ctx)
	var res paperFillResult
	if !isFinitePositive(spec.Quantity) || !isFinitePositive(spec.RefPrice) {
		return res, errors.New("paper fill requires positive finite quantity and reference price")
	}
	nowSec := spec.NowSec
	if nowSec <= 0 {
		nowSec = s.now().UTC().Unix()
	}

	acc, err := s.store.getPaperAccount(ctx)
	if err != nil {
		return res, err
	}
	openPos, err := s.store.openPaperPositions(ctx)
	if err != nil {
		return res, err
	}
	computePaperAccountSummary(&acc, openPos)

	execPrice := spec.RefPrice
	liquidity := "maker"
	feeRate := acc.MakerFeeBps / 10_000.0
	if !spec.IsMaker {
		slip := acc.SlippageBps / 10_000.0
		if spec.DepthPriced {
			slip = 0
		}
		if spec.Side == SideBuy {
			execPrice = spec.RefPrice * (1 + slip)
		} else {
			execPrice = math.Max(1e-12, spec.RefPrice*(1-slip))
		}
		// Price improvement is allowed, but simulated slippage must never
		// execute a marketable limit beyond its reviewed price.
		if spec.LimitPrice > 0 {
			if spec.Side == SideBuy {
				execPrice = min(execPrice, spec.LimitPrice)
			} else {
				execPrice = max(execPrice, spec.LimitPrice)
			}
		}
		liquidity = "taker"
		if spec.LiquidityOverride != "" {
			liquidity = spec.LiquidityOverride
		}
		feeRate = acc.TakerFeeBps / 10_000.0
	}

	lev := spec.Leverage
	if lev == 0 {
		lev = acc.DefaultLeverage
	}
	if lev < 1 {
		lev = 1
	}
	if lev > 100 {
		lev = 100
	}
	marginMode := strings.ToLower(strings.TrimSpace(spec.MarginMode))
	if marginMode == "" {
		marginMode = acc.DefaultMarginMode
	}
	if marginMode != "isolated" {
		marginMode = "cross"
	}
	isSpot := isSpotPaperMarket(spec.Venue, spec.Symbol)
	if isSpot {
		lev = 1
		marginMode = "isolated"
	}

	existingIdx := -1
	for i := range openPos {
		if strings.EqualFold(openPos[i].Venue, spec.Venue) && s.paperSymbolMatches(spec.Venue, openPos[i].Symbol, spec.Symbol) {
			existingIdx = i
			break
		}
	}

	execQty := spec.Quantity
	if isSpot && spec.Side == SideSell {
		availQty := 0.0
		if existingIdx >= 0 && openPos[existingIdx].Side == SideBuy {
			availQty = openPos[existingIdx].Quantity
		}
		if availQty <= 1e-12 {
			return res, fmt.Errorf("%w: cannot short spot market %s (available spot balance 0)", ErrRiskRejected, spec.Symbol)
		}
		if execQty > availQty+1e-9 {
			if spec.ReduceOnly {
				execQty = availQty
			} else {
				return res, fmt.Errorf("%w: insufficient paper spot balance for %s (have %.6g < sell %.6g)", ErrRiskRejected, spec.Symbol, availQty, execQty)
			}
		} else if execQty > availQty {
			execQty = availQty
		}
	}
	if spec.ReduceOnly {
		if existingIdx < 0 || openPos[existingIdx].Side == spec.Side {
			return res, fmt.Errorf("%w: reduceOnly order rejected (no opposing open paper position)", ErrRiskRejected)
		}
		if execQty > openPos[existingIdx].Quantity {
			execQty = openPos[existingIdx].Quantity
		}
	}

	res.FillPrice = execPrice
	res.FilledQty = execQty

	persistFill := func(posID string, qty, realized float64, closeEvent *paperCloseEvent) error {
		notional := roundUSD(qty * execPrice)
		fee := roundUSD6(qty * execPrice * feeRate)
		fillID, idErr := newRandomHexID("pf-")
		if idErr != nil {
			return idErr
		}
		pf := PaperFill{
			ID:             fillID,
			PlanID:         spec.PlanID,
			PositionID:     posID,
			Venue:          spec.Venue,
			Symbol:         spec.Symbol,
			Side:           spec.Side,
			Strategy:       spec.Strategy,
			Liquidity:      liquidity,
			Quantity:       qty,
			Price:          execPrice,
			NotionalUSD:    notional,
			FeeUSD:         fee,
			RealizedPnLUSD: roundUSD6(realized),
			ReduceOnly:     spec.ReduceOnly,
			Note:           spec.Note,
			CreatedAt:      nowSec,
		}
		if closeEvent != nil {
			closeEvent.fillID = pf.ID
			if closeEvent.Pos.Status == "partial" {
				closeEvent.Pos.ID = posID + "-p-" + pf.ID
			}
		}
		pendingClose := closeEvent
		if s.cfg.OnPaperPositionClosed == nil {
			pendingClose = nil
		}
		if err := s.store.appendPaperFill(ctx, pf, s.cfg.OnPaperFill != nil, pendingClose); err != nil {
			return err
		}
		if closeEvent != nil {
			res.ClosedPositions = append(res.ClosedPositions, *closeEvent)
		}
		res.Fills = append(res.Fills, pf)
		return nil
	}

	if existingIdx < 0 {
		fee := roundUSD6(execQty * execPrice * feeRate)
		reqMargin := roundUSD((execQty * execPrice) / float64(lev))
		if acc.FreeMarginUSD+1e-6 < reqMargin+fee {
			return res, fmt.Errorf("%w: insufficient paper free margin ($%.2f < required $%.2f)", ErrRiskRejected, acc.FreeMarginUSD, reqMargin+fee)
		}
		posID, idErr := newRandomHexID("pp-")
		if idErr != nil {
			return res, idErr
		}
		mm := roundUSD((execQty * execPrice) * positionMaintenanceMarginRate(spec.Venue, spec.Symbol, spec.Side, lev))
		uPnL := calcUnrealizedPnL(spec.Side, execQty, execPrice, spec.RefPrice)
		initStop := spec.InitialStopPrice
		if initStop <= 0 {
			initStop = spec.StopPrice
		}
		effStop := spec.StopPrice
		trailPeak := 0.0
		if spec.TrailPercent > 0 {
			trailPeak = execPrice
			if effStop <= 0 {
				effStop = computeTrailPctStop(oppositeSide(spec.Side), execPrice, spec.TrailPercent)
				if initStop <= 0 {
					initStop = effStop
				}
			}
		}
		initRisk := 0.0
		if initStop > 0 && execPrice > 0 {
			initRisk = roundUSD(math.Abs(execPrice-initStop) * execQty)
		}
		var tpLegsCopy []TakeProfitLeg
		if len(spec.TakeProfitLegs) > 0 {
			tpLegsCopy = make([]TakeProfitLeg, len(spec.TakeProfitLegs))
			copy(tpLegsCopy, spec.TakeProfitLegs)
		}
		newPos := PaperPosition{
			ID:                   posID,
			TaskID:               spec.TaskID,
			Venue:                spec.Venue,
			Symbol:               spec.Symbol,
			Side:                 spec.Side,
			Status:               "open",
			MarginMode:           marginMode,
			Leverage:             lev,
			Quantity:             execQty,
			EntryPrice:           execPrice,
			MarkPrice:            spec.RefPrice,
			IsolatedMarginUSD:    reqMargin,
			MaintenanceMarginUSD: mm,
			UnrealizedPnLUSD:     uPnL,
			FeesUSD:              fee,
			LastFundingAt:        nowSec,
			StopPrice:            effStop,
			TargetPrice:          spec.TargetPrice,
			TakeProfitLegs:       tpLegsCopy,
			BreakevenOnTP1:       spec.BreakevenOnTP1,
			TrailPercent:         spec.TrailPercent,
			TrailPeakPrice:       trailPeak,
			InitialStopPrice:     initStop,
			InitialRiskUSD:       initRisk,
			InitialQuantity:      execQty,
			MaxFavorablePrice:    execPrice,
			MaxAdversePrice:      execPrice,
			OpenedAt:             nowSec,
			UpdatedAt:            nowSec,
		}
		UpdatePaperPositionExcursion(&newPos, spec.RefPrice)
		acc.CashUSD = roundUSD6(acc.CashUSD - fee)
		acc.TotalFeesUSD = roundUSD6(acc.TotalFeesUSD + fee)
		openPos = append(openPos, newPos)
		if err := persistFill(posID, execQty, 0, nil); err != nil {
			return res, err
		}
		res.FeeUSD = fee
		res.PositionID = posID
	} else {
		existing := openPos[existingIdx]
		if existing.Side == spec.Side {
			fee := roundUSD6(execQty * execPrice * feeRate)
			effLev := existing.Leverage
			if spec.Leverage > 0 {
				effLev = lev
			}
			if isSpot {
				effLev = 1
			}
			addedMargin := roundUSD((execQty * execPrice) / float64(effLev))
			if acc.FreeMarginUSD+1e-6 < addedMargin+fee {
				return res, fmt.Errorf("%w: insufficient paper free margin ($%.2f < required $%.2f)", ErrRiskRejected, acc.FreeMarginUSD, addedMargin+fee)
			}
			totalQty := existing.Quantity + execQty
			avgEntry := (existing.Quantity*existing.EntryPrice + execQty*execPrice) / totalQty
			existing.Leverage = effLev
			if spec.MarginMode != "" && !isSpot {
				existing.MarginMode = marginMode
			}
			existing.Quantity = totalQty
			existing.EntryPrice = avgEntry
			existing.MarkPrice = spec.RefPrice
			existing.IsolatedMarginUSD = roundUSD(existing.IsolatedMarginUSD + addedMargin)
			existing.MaintenanceMarginUSD = roundUSD((totalQty * avgEntry) * positionMaintenanceMarginRate(existing.Venue, existing.Symbol, existing.Side, effLev))
			existing.UnrealizedPnLUSD = calcUnrealizedPnL(existing.Side, existing.Quantity, existing.EntryPrice, spec.RefPrice)
			existing.FeesUSD = roundUSD6(existing.FeesUSD + fee)
			if existing.InitialQuantity <= 0 {
				existing.InitialQuantity = existing.Quantity
			} else {
				existing.InitialQuantity += execQty
			}
			UpdatePaperPositionExcursion(&existing, execPrice)
			UpdatePaperPositionExcursion(&existing, spec.RefPrice)
			if existing.TaskID == "" && spec.TaskID != "" {
				existing.TaskID = spec.TaskID
			}
			if spec.StopPrice > 0 {
				existing.StopPrice = spec.StopPrice
				if existing.InitialStopPrice <= 0 {
					existing.InitialStopPrice = spec.StopPrice
				}
			}
			if existing.InitialStopPrice > 0 {
				existing.InitialRiskUSD = roundUSD(math.Abs(existing.EntryPrice-existing.InitialStopPrice) * existing.Quantity)
			}
			if spec.TargetPrice > 0 {
				existing.TargetPrice = spec.TargetPrice
			}
			if len(spec.TakeProfitLegs) > 0 {
				tpLegsCopy := make([]TakeProfitLeg, len(spec.TakeProfitLegs))
				copy(tpLegsCopy, spec.TakeProfitLegs)
				existing.TakeProfitLegs = tpLegsCopy
				existing.BreakevenMoved = false
			}
			if spec.BreakevenOnTP1 {
				existing.BreakevenOnTP1 = true
			}
			if spec.TrailPercent > 0 {
				existing.TrailPercent = spec.TrailPercent
				if existing.TrailPeakPrice <= 0 {
					existing.TrailPeakPrice = execPrice
				}
				if existing.StopPrice <= 0 {
					existing.StopPrice = computeTrailPctStop(oppositeSide(existing.Side), existing.TrailPeakPrice, existing.TrailPercent)
				}
			}
			existing.UpdatedAt = nowSec
			acc.CashUSD = roundUSD6(acc.CashUSD - fee)
			acc.TotalFeesUSD = roundUSD6(acc.TotalFeesUSD + fee)
			openPos[existingIdx] = existing
			if err := persistFill(existing.ID, execQty, 0, nil); err != nil {
				return res, err
			}
			res.FeeUSD = fee
			res.PositionID = existing.ID
		} else {
			closeQty := math.Min(execQty, existing.Quantity)
			remOpenQty := execQty - closeQty
			closeFee := roundUSD6(closeQty * execPrice * feeRate)
			realized := calcRealizedPnL(existing.Side, closeQty, existing.EntryPrice, execPrice)
			netClose := realized - closeFee
			if spec.LiquidityOverride == "liquidation" && existing.MarginMode == "isolated" && existing.IsolatedMarginUSD >= 0 {
				// Cap isolated liquidation loss at allocated isolated margin so cross cash is never bled.
				maxLoss := -existing.IsolatedMarginUSD
				if netClose < maxLoss {
					netClose = maxLoss
					realized = roundUSD6(maxLoss + closeFee)
				}
			}

			acc.CashUSD = roundUSD6(acc.CashUSD + netClose)
			acc.RealizedPnLUSD = roundUSD6(acc.RealizedPnLUSD + realized)
			acc.TotalFeesUSD = roundUSD6(acc.TotalFeesUSD + closeFee)
			if netClose < 0 {
				res.LossDelta += roundUSD(-netClose)
			}
			res.FeeUSD = closeFee
			res.RealizedPnLUSD = roundUSD(realized)
			res.PositionID = existing.ID

			UpdatePaperPositionExcursion(&existing, execPrice)

			if closeQty >= existing.Quantity-1e-12 {
				closedStatus := "closed"
				reason := spec.Note
				if spec.LiquidityOverride == "liquidation" {
					closedStatus = "liquidated"
					if reason == "" {
						reason = "liquidated"
					}
				} else if reason == "" {
					reason = "closed"
				}
				hadPriorPartials := existing.InitialQuantity > existing.Quantity+1e-9 || existing.RealizedPnLUSD != 0
				closedPos := existing
				closedPos.Status = closedStatus
				closedPos.Quantity = closeQty
				closedPos.MarkPrice = execPrice
				closedPos.IsolatedMarginUSD = 0
				closedPos.MaintenanceMarginUSD = 0
				closedPos.LiquidationPrice = 0
				closedPos.UnrealizedPnLUSD = 0
				closedPos.RealizedPnLUSD = roundUSD(existing.RealizedPnLUSD + realized)
				closedPos.FeesUSD = roundUSD6(existing.FeesUSD + closeFee)
				closedPos.ClosedAt = nowSec
				closedPos.UpdatedAt = nowSec
				eventPos := closedPos
				if hadPriorPartials {
					// Emit only this final slice's PnL/fee/risk so partial closes + final close sum cleanly.
					eventPos.RealizedPnLUSD = roundUSD(realized)
					eventPos.FeesUSD = closeFee
					if existing.InitialStopPrice > 0 && existing.EntryPrice > 0 {
						eventPos.InitialRiskUSD = roundUSD(math.Abs(existing.EntryPrice-existing.InitialStopPrice) * closeQty)
					} else if existing.InitialQuantity > 0 && existing.InitialRiskUSD > 0 {
						eventPos.InitialRiskUSD = roundUSD(existing.InitialRiskUSD * (closeQty / existing.InitialQuantity))
					}
				}
				if err := persistFill(existing.ID, closeQty, realized, &paperCloseEvent{Pos: eventPos, ExitPrice: execPrice, Reason: reason}); err != nil {
					return res, err
				}
				if err := s.store.savePaperPosition(ctx, closedPos); err != nil {
					return res, err
				}
				_ = s.syncSpotBalanceLocked(ctx, closedPos)
				openPos = append(openPos[:existingIdx], openPos[existingIdx+1:]...)
				if remOpenQty > 1e-9 && !spec.ReduceOnly && !isSpot {
					computePaperAccountSummary(&acc, openPos)
					openFee := roundUSD6(remOpenQty * execPrice * feeRate)
					reqMargin := roundUSD((remOpenQty * execPrice) / float64(lev))
					if acc.FreeMarginUSD+1e-6 < reqMargin+openFee {
						// Persist the completed close before rejecting the unaffordable residual leg.
						recomputeLiquidationsLocked(acc, openPos)
						for _, p := range openPos {
							_ = s.store.savePaperPosition(ctx, p)
						}
						acc.UpdatedAt = nowSec
						_ = s.store.savePaperAccount(ctx, acc)
						return res, fmt.Errorf("%w: closed existing position, but insufficient free margin ($%.2f) for reverse residual ($%.2f)", ErrRiskRejected, acc.FreeMarginUSD, reqMargin+openFee)
					}
					newPosID, idErr := newRandomHexID("pp-")
					if idErr != nil {
						return res, idErr
					}
					mm := roundUSD((remOpenQty * execPrice) * positionMaintenanceMarginRate(spec.Venue, spec.Symbol, spec.Side, lev))
					revStop := spec.InitialStopPrice
					if revStop <= 0 {
						revStop = spec.StopPrice
					}
					revRisk := 0.0
					if revStop > 0 && execPrice > 0 {
						revRisk = roundUSD(math.Abs(execPrice-revStop) * remOpenQty)
					}
					newPos := PaperPosition{
						ID:                   newPosID,
						TaskID:               spec.TaskID,
						Venue:                spec.Venue,
						Symbol:               spec.Symbol,
						Side:                 spec.Side,
						Status:               "open",
						MarginMode:           marginMode,
						Leverage:             lev,
						Quantity:             remOpenQty,
						EntryPrice:           execPrice,
						MarkPrice:            spec.RefPrice,
						IsolatedMarginUSD:    reqMargin,
						MaintenanceMarginUSD: mm,
						UnrealizedPnLUSD:     calcUnrealizedPnL(spec.Side, remOpenQty, execPrice, spec.RefPrice),
						FeesUSD:              openFee,
						LastFundingAt:        nowSec,
						StopPrice:            spec.StopPrice,
						TargetPrice:          spec.TargetPrice,
						InitialStopPrice:     revStop,
						InitialRiskUSD:       revRisk,
						InitialQuantity:      remOpenQty,
						MaxFavorablePrice:    execPrice,
						MaxAdversePrice:      execPrice,
						OpenedAt:             nowSec,
						UpdatedAt:            nowSec,
					}
					UpdatePaperPositionExcursion(&newPos, spec.RefPrice)
					acc.CashUSD = roundUSD6(acc.CashUSD - openFee)
					acc.TotalFeesUSD = roundUSD6(acc.TotalFeesUSD + openFee)
					openPos = append(openPos, newPos)
					if err := persistFill(newPosID, remOpenQty, 0, nil); err != nil {
						return res, err
					}
					res.FeeUSD = roundUSD6(res.FeeUSD + openFee)
					res.PositionID = newPosID
				}
			} else {
				remQty := existing.Quantity - closeQty
				ratio := remQty / existing.Quantity
				if existing.InitialQuantity <= 0 {
					existing.InitialQuantity = existing.Quantity
				}
				partialPos := existing
				partialPos.Status = "partial"
				partialPos.Quantity = closeQty
				partialPos.MarkPrice = execPrice
				partialPos.RealizedPnLUSD = roundUSD(realized)
				partialPos.FeesUSD = closeFee
				if existing.InitialStopPrice > 0 && existing.EntryPrice > 0 {
					partialPos.InitialRiskUSD = roundUSD(math.Abs(existing.EntryPrice-existing.InitialStopPrice) * closeQty)
				} else if existing.InitialQuantity > 0 && existing.InitialRiskUSD > 0 {
					partialPos.InitialRiskUSD = roundUSD(existing.InitialRiskUSD * (closeQty / existing.InitialQuantity))
				}
				partialPos.ClosedAt = nowSec
				partialPos.UpdatedAt = nowSec
				partialReason := spec.Note
				if partialReason == "" {
					partialReason = "partial_close"
				}
				if err := persistFill(existing.ID, closeQty, realized, &paperCloseEvent{Pos: partialPos, ExitPrice: execPrice, Reason: partialReason}); err != nil {
					return res, err
				}

				existing.Quantity = remQty
				existing.IsolatedMarginUSD = roundUSD(existing.IsolatedMarginUSD * ratio)
				existing.MaintenanceMarginUSD = roundUSD((remQty * existing.EntryPrice) * positionMaintenanceMarginRate(existing.Venue, existing.Symbol, existing.Side, existing.Leverage))
				existing.MarkPrice = spec.RefPrice
				existing.UnrealizedPnLUSD = calcUnrealizedPnL(existing.Side, existing.Quantity, existing.EntryPrice, spec.RefPrice)
				existing.RealizedPnLUSD = roundUSD(existing.RealizedPnLUSD + realized)
				existing.FeesUSD = roundUSD6(existing.FeesUSD + closeFee)
				existing.UpdatedAt = nowSec
				openPos[existingIdx] = existing
			}
		}
	}

	recomputeLiquidationsLocked(acc, openPos)
	for _, p := range openPos {
		if err := s.store.savePaperPosition(ctx, p); err != nil {
			return res, err
		}
		_ = s.syncSpotBalanceLocked(ctx, p)
	}
	acc.UpdatedAt = nowSec
	if err := s.store.savePaperAccount(ctx, acc); err != nil {
		return res, err
	}
	return res, nil
}

func (s *Service) accruePaperFundingLocked(ctx context.Context, nowSec int64, rateOverrides map[string]float64) error {
	acc, err := s.store.getPaperAccount(ctx)
	if err != nil {
		return err
	}
	if acc.LastFundingAt <= 0 {
		acc.LastFundingAt = nowSec
		acc.UpdatedAt = nowSec
		return s.store.savePaperAccount(ctx, acc)
	}
	openPos, err := s.store.openPaperPositions(ctx)
	if err != nil {
		return err
	}
	changedAcc := false
	for i := range openPos {
		p := &openPos[i]
		if p.Status != "open" || p.Quantity <= 0 || isSpotPaperMarket(p.Venue, p.Symbol) {
			continue
		}
		since := p.LastFundingAt
		if since <= 0 {
			since = p.OpenedAt
		}
		if since <= 0 {
			since = acc.LastFundingAt
		}
		elapsed := nowSec - since
		if elapsed < 60 {
			continue
		}
		if elapsed > 86400 {
			elapsed = 86400
		}
		rateBps := acc.FundingRate8hBps
		if override, ok := rateOverrides[strings.ToLower(p.Venue)+":"+strings.ToUpper(p.Symbol)]; ok {
			rateBps = override
		}
		p.LastFundingAt = nowSec
		if rateBps == 0 {
			p.UpdatedAt = nowSec
			_ = s.store.savePaperPosition(ctx, *p)
			continue
		}
		mark := p.MarkPrice
		if mark <= 0 {
			mark = p.EntryPrice
		}
		notional := p.Quantity * mark
		rate := rateBps / 10_000.0
		frac := float64(elapsed) / (8.0 * 3600.0)
		// Long pays positive funding; short receives positive funding.
		var fundingDelta float64
		if p.Side == SideBuy {
			fundingDelta = -notional * rate * frac
		} else {
			fundingDelta = notional * rate * frac
		}
		fundingDelta = roundUSD6(fundingDelta)
		if fundingDelta == 0 {
			p.UpdatedAt = nowSec
			_ = s.store.savePaperPosition(ctx, *p)
			continue
		}
		if p.MarginMode == "isolated" {
			// Isolated funding debits/credits isolated margin and never drains cross cash beyond isolated margin.
			if fundingDelta < 0 && -fundingDelta > p.IsolatedMarginUSD {
				fundingDelta = -roundUSD6(p.IsolatedMarginUSD)
			}
			p.IsolatedMarginUSD = math.Max(0, roundUSD6(p.IsolatedMarginUSD+fundingDelta))
		}
		acc.CashUSD = roundUSD6(acc.CashUSD + fundingDelta)
		acc.TotalFundingUSD = roundUSD6(acc.TotalFundingUSD + fundingDelta)
		p.FundingUSD = roundUSD6(p.FundingUSD + fundingDelta)
		p.UpdatedAt = nowSec
		if err := s.store.savePaperPosition(ctx, *p); err != nil {
			return err
		}
		if fID, idErr := newRandomHexID("pfd-"); idErr == nil {
			_ = s.store.appendPaperFunding(ctx, PaperFundingPayment{
				ID:          fID,
				PositionID:  p.ID,
				Venue:       p.Venue,
				Symbol:      p.Symbol,
				Side:        p.Side,
				Rate8hBps:   rateBps,
				NotionalUSD: roundUSD(notional),
				PaymentUSD:  fundingDelta,
				ElapsedSec:  elapsed,
				CreatedAt:   nowSec,
			})
		}
		changedAcc = true
	}
	if changedAcc || nowSec-acc.LastFundingAt >= 60 {
		acc.LastFundingAt = nowSec
		acc.UpdatedAt = nowSec
		recomputeLiquidationsLocked(acc, openPos)
		for _, p := range openPos {
			_ = s.store.savePaperPosition(ctx, p)
		}
		return s.store.savePaperAccount(ctx, acc)
	}
	return nil
}

func (s *Service) checkAttachedTPSLAndLiquidationsLocked(ctx context.Context, nowSec int64, ticks []paperMarkTick) ([]paperCloseEvent, []tradeAlert, []PaperFill, float64) {
	var closes []paperCloseEvent
	var alerts []tradeAlert
	var fills []PaperFill
	var lossDelta float64

	openPos, err := s.store.openPaperPositions(ctx)
	if err != nil {
		return nil, nil, nil, 0
	}
	acc, err := s.store.getPaperAccount(ctx)
	if err != nil {
		return nil, nil, nil, 0
	}

	// 1. Mark matching open positions (normalized across aliases & venue variants)
	// and ratchet attached percentage trailing stops favorably.
	for i := range openPos {
		p := &openPos[i]
		if nowSec < max(p.OpenedAt, p.UpdatedAt) {
			continue
		}
		for _, tk := range ticks {
			if !isFinitePositive(tk.price) {
				continue
			}
			if !paperVenueMatches(p.Venue, "", tk.venue) || !s.paperSymbolMatches(p.Venue, p.Symbol, tk.symbol) {
				continue
			}
			p.MarkPrice = tk.price
			p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.Quantity, p.EntryPrice, tk.price)
			UpdatePaperPositionExcursion(p, tk.price)
			if p.TrailPercent > 0 {
				if p.TrailPeakPrice <= 0 {
					p.TrailPeakPrice = p.EntryPrice
					if p.TrailPeakPrice <= 0 {
						p.TrailPeakPrice = tk.price
					}
				}
				if p.Side == SideBuy {
					if tk.price > p.TrailPeakPrice {
						p.TrailPeakPrice = tk.price
						cand := computeTrailPctStop(SideSell, p.TrailPeakPrice, p.TrailPercent)
						if cand > p.StopPrice {
							p.StopPrice = cand
						}
					}
				} else {
					if tk.price < p.TrailPeakPrice {
						p.TrailPeakPrice = tk.price
						cand := computeTrailPctStop(SideBuy, p.TrailPeakPrice, p.TrailPercent)
						if p.StopPrice == 0 || cand < p.StopPrice {
							p.StopPrice = cand
						}
					}
				}
			}
			p.UpdatedAt = nowSec
			_ = s.store.savePaperPosition(ctx, *p)
			_ = s.syncSpotBalanceLocked(ctx, *p)
			break
		}
	}

	// 2. Check attached stop, multi-TP (+ auto-breakeven), and single-TP triggers on positions.
	for _, p := range openPos {
		mark := p.MarkPrice
		if mark <= 0 {
			continue
		}
		stopHit := false
		if p.Side == SideBuy {
			stopHit = p.StopPrice > 0 && mark <= p.StopPrice
		} else {
			stopHit = p.StopPrice > 0 && mark >= p.StopPrice
		}
		if stopHit {
			hitReason := "Stop loss"
			if p.TrailPercent > 0 {
				hitReason = "Trailing stop"
			} else if p.BreakevenMoved && math.Abs(p.StopPrice-p.EntryPrice) <= math.Max(1e-9, p.EntryPrice*0.0001) {
				hitReason = "Breakeven stop"
			}
			res, fErr := s.applyPaperFillLocked(ctx, paperFillSpec{
				Venue:      p.Venue,
				Symbol:     p.Symbol,
				Side:       oppositeSide(p.Side),
				Strategy:   StrategyBracket,
				Quantity:   p.Quantity,
				RefPrice:   p.StopPrice,
				IsMaker:    false,
				ReduceOnly: true,
				Note:       hitReason,
				NowSec:     nowSec,
			})
			if fErr != nil {
				continue
			}
			lossDelta += res.LossDelta
			closes = append(closes, res.ClosedPositions...)
			fills = append(fills, res.Fills...)
			alerts = append(alerts, tradeAlert{
				severity: "warn",
				tone:     "warn",
				category: "stop",
				eventKey: "stops",
				sound:    "fill",
				venue:    p.Venue,
				symbol:   p.Symbol,
				title:    fmt.Sprintf("%s: %s", hitReason, p.Symbol),
				body:     fmt.Sprintf("Closed @ %.4f (PnL $%.2f)", res.FillPrice, res.RealizedPnLUSD),
			})
			continue
		}

		if len(p.TakeProfitLegs) > 0 {
			baseQty := p.InitialQuantity
			if baseQty <= 0 {
				baseQty = p.Quantity
			}
			var totalLegPct float64
			for _, leg := range p.TakeProfitLegs {
				totalLegPct += leg.SizePct
			}
			for legIdx := range p.TakeProfitLegs {
				curPos, ok, gErr := s.store.getPaperPosition(ctx, p.ID)
				if gErr != nil || !ok || curPos.Status != "open" || curPos.Quantity <= 1e-12 || legIdx >= len(curPos.TakeProfitLegs) {
					break
				}
				leg := curPos.TakeProfitLegs[legIdx]
				if leg.Triggered || leg.Price <= 0 || leg.SizePct <= 0 {
					continue
				}
				crossed := (curPos.Side == SideBuy && mark >= leg.Price) || (curPos.Side == SideSell && mark <= leg.Price)
				if !crossed {
					continue
				}
				untriggeredAfter := 0
				for k := legIdx + 1; k < len(curPos.TakeProfitLegs); k++ {
					if !curPos.TakeProfitLegs[k].Triggered {
						untriggeredAfter++
					}
				}
				closeQty := math.Min(curPos.Quantity, baseQty*(leg.SizePct/100.0))
				if untriggeredAfter == 0 && totalLegPct >= 99.9 {
					closeQty = curPos.Quantity
				}
				if closeQty <= 1e-12 {
					continue
				}
				curPos.TakeProfitLegs[legIdx].Triggered = true
				curPos.UpdatedAt = nowSec
				_ = s.store.savePaperPosition(ctx, curPos)

				tpNote := fmt.Sprintf("Take profit TP%d", legIdx+1)
				res, fErr := s.applyPaperFillLocked(ctx, paperFillSpec{
					Venue:      curPos.Venue,
					Symbol:     curPos.Symbol,
					Side:       oppositeSide(curPos.Side),
					Strategy:   StrategyBracket,
					Quantity:   closeQty,
					RefPrice:   leg.Price,
					IsMaker:    true,
					ReduceOnly: true,
					Note:       tpNote,
					NowSec:     nowSec,
				})
				if fErr != nil {
					continue
				}
				lossDelta += res.LossDelta
				closes = append(closes, res.ClosedPositions...)
				fills = append(fills, res.Fills...)
				alerts = append(alerts, tradeAlert{
					severity: "info",
					tone:     "success",
					category: "stop",
					eventKey: "stops",
					sound:    "win",
					venue:    curPos.Venue,
					symbol:   curPos.Symbol,
					title:    fmt.Sprintf("%s: %s", tpNote, curPos.Symbol),
					body:     fmt.Sprintf("Filled %.6g @ %.4f (PnL $%.2f)", res.FilledQty, res.FillPrice, res.RealizedPnLUSD),
				})
				if curPos.BreakevenOnTP1 && !curPos.BreakevenMoved {
					if afterPos, aOK, aErr := s.store.getPaperPosition(ctx, p.ID); aErr == nil && aOK && afterPos.Status == "open" && afterPos.Quantity > 1e-12 {
						afterPos.StopPrice = afterPos.EntryPrice
						afterPos.BreakevenMoved = true
						afterPos.UpdatedAt = nowSec
						_ = s.store.savePaperPosition(ctx, afterPos)
						alerts = append(alerts, tradeAlert{
							severity: "info",
							tone:     "info",
							category: "stop",
							eventKey: "stops",
							sound:    "fill",
							venue:    afterPos.Venue,
							symbol:   afterPos.Symbol,
							title:    fmt.Sprintf("Auto-breakeven moved: %s", afterPos.Symbol),
							body:     fmt.Sprintf("TP1 filled @ %.4f · SL moved to entry %.4f", leg.Price, afterPos.EntryPrice),
						})
					}
				}
			}
			continue
		}

		tpHit := (p.Side == SideBuy && p.TargetPrice > 0 && mark >= p.TargetPrice) ||
			(p.Side == SideSell && p.TargetPrice > 0 && mark <= p.TargetPrice)
		if !tpHit {
			continue
		}
		res, fErr := s.applyPaperFillLocked(ctx, paperFillSpec{
			Venue:      p.Venue,
			Symbol:     p.Symbol,
			Side:       oppositeSide(p.Side),
			Strategy:   StrategyBracket,
			Quantity:   p.Quantity,
			RefPrice:   p.TargetPrice,
			IsMaker:    true,
			ReduceOnly: true,
			Note:       "Take profit",
			NowSec:     nowSec,
		})
		if fErr != nil {
			continue
		}
		lossDelta += res.LossDelta
		closes = append(closes, res.ClosedPositions...)
		fills = append(fills, res.Fills...)
		alerts = append(alerts, tradeAlert{
			severity: "info",
			tone:     "success",
			category: "stop",
			eventKey: "stops",
			sound:    "win",
			venue:    p.Venue,
			symbol:   p.Symbol,
			title:    fmt.Sprintf("Take profit: %s", p.Symbol),
			body:     fmt.Sprintf("Closed @ %.4f (PnL $%.2f)", res.FillPrice, res.RealizedPnLUSD),
		})
	}

	// Reload after TP/SL closures and evaluate isolated & cross liquidations.
	openPos, err = s.store.openPaperPositions(ctx)
	if err != nil || len(openPos) == 0 {
		return closes, alerts, fills, lossDelta
	}
	acc, err = s.store.getPaperAccount(ctx)
	if err != nil {
		return closes, alerts, fills, lossDelta
	}

	var toLiquidate []PaperPosition
	for _, p := range openPos {
		if !positionCanLiquidate(p) || p.MarginMode != "isolated" {
			continue
		}
		if p.IsolatedMarginUSD+p.UnrealizedPnLUSD <= p.MaintenanceMarginUSD {
			toLiquidate = append(toLiquidate, p)
		}
	}
	for _, p := range toLiquidate {
		mark := p.MarkPrice
		if mark <= 0 {
			mark = p.EntryPrice
		}
		res, fErr := s.applyPaperFillLocked(ctx, paperFillSpec{
			Venue:             p.Venue,
			Symbol:            p.Symbol,
			Side:              oppositeSide(p.Side),
			Strategy:          StrategyMarket,
			Quantity:          p.Quantity,
			RefPrice:          mark,
			IsMaker:           false,
			ReduceOnly:        true,
			LiquidityOverride: "liquidation",
			Note:              "isolated_liquidation",
			NowSec:            nowSec,
		})
		if fErr != nil {
			continue
		}
		lossDelta += res.LossDelta
		closes = append(closes, res.ClosedPositions...)
		fills = append(fills, res.Fills...)
		alerts = append(alerts, tradeAlert{
			severity: "critical",
			tone:     "error",
			category: "liquidation",
			eventKey: "liquidations",
			sound:    "error",
			venue:    p.Venue,
			symbol:   p.Symbol,
			title:    fmt.Sprintf("Liquidation: %s", p.Symbol),
			body:     fmt.Sprintf("Isolated %dx %s liquidated @ %.4f", p.Leverage, p.Symbol, res.FillPrice),
		})
	}

	// Re-check cross margin across remaining open cross positions.
	openPos, err = s.store.openPaperPositions(ctx)
	if err != nil || len(openPos) == 0 {
		return closes, alerts, fills, lossDelta
	}
	acc, err = s.store.getPaperAccount(ctx)
	if err != nil {
		return closes, alerts, fills, lossDelta
	}
	var sumIsoMargin, crossMM, crossUPnL float64
	var crossPos []PaperPosition
	for _, p := range openPos {
		if p.MarginMode == "isolated" {
			sumIsoMargin += p.IsolatedMarginUSD
			continue
		}
		canLiq := positionCanLiquidate(p)
		if canLiq {
			crossMM += p.MaintenanceMarginUSD
		}
		crossUPnL += p.UnrealizedPnLUSD
		if canLiq {
			crossPos = append(crossPos, p)
		}
	}
	crossEquity := (acc.CashUSD - sumIsoMargin) + crossUPnL
	if crossMM > 0 && crossEquity <= crossMM && len(crossPos) > 0 {
		for _, p := range crossPos {
			mark := p.MarkPrice
			if mark <= 0 {
				mark = p.EntryPrice
			}
			res, fErr := s.applyPaperFillLocked(ctx, paperFillSpec{
				Venue:             p.Venue,
				Symbol:            p.Symbol,
				Side:              oppositeSide(p.Side),
				Strategy:          StrategyMarket,
				Quantity:          p.Quantity,
				RefPrice:          mark,
				IsMaker:           false,
				ReduceOnly:        true,
				LiquidityOverride: "liquidation",
				Note:              "cross_liquidation",
				NowSec:            nowSec,
			})
			if fErr != nil {
				continue
			}
			lossDelta += res.LossDelta
			closes = append(closes, res.ClosedPositions...)
			fills = append(fills, res.Fills...)
			alerts = append(alerts, tradeAlert{
				severity: "critical",
				tone:     "error",
				category: "liquidation",
				eventKey: "liquidations",
				sound:    "error",
				venue:    p.Venue,
				symbol:   p.Symbol,
				title:    fmt.Sprintf("Cross liquidation: %s", p.Symbol),
				body:     fmt.Sprintf("Cross account liquidated %s @ %.4f", p.Symbol, res.FillPrice),
			})
		}
	} else {
		recomputeLiquidationsLocked(acc, openPos)
		for _, p := range openPos {
			_ = s.store.savePaperPosition(ctx, p)
		}
	}
	return closes, alerts, fills, lossDelta
}

func (s *Service) dispatchPaperSideEffects(ctx context.Context, closes []paperCloseEvent, alerts []tradeAlert, fills []PaperFill, lossDelta float64) {
	if lossDelta > 0 {
		s.opMu.Lock()
		if pol, pErr := s.refreshPolicyDay(ctx); pErr == nil {
			pol.Simulation.Paper.DailyLossUSD = roundUSD(pol.Simulation.Paper.DailyLossUSD + lossDelta)
			_ = s.store.savePolicy(ctx, pol)
		}
		s.opMu.Unlock()
	}
	for _, a := range alerts {
		s.emitTradeAlert(ctx, a)
	}
	// Closing fills and their projections share one durable acknowledgement.
	for _, f := range fills {
		var leg *paperCloseEvent
		if len(closes) > 0 && closes[0].fillID == f.ID {
			leg = &closes[0]
			closes = closes[1:]
		}
		if s.cfg.OnPaperPositionClosed == nil {
			leg = nil
		}
		if s.cfg.OnPaperFill != nil || leg != nil {
			// A failed handoff leaves the committed receipt pending for review.
			_ = s.deliverPaperFill(ctx, f, leg)
		}
	}
}

// ProcessTick marks matching open paper positions and evaluates active paper orders on real-time ticks/candles.
func (s *Service) ProcessTick(ctx context.Context, venue, symbol string, price float64, tsSec int64) (int, error) {
	if s == nil || s.store == nil || !isFinitePositive(price) {
		return 0, nil
	}
	normVenue, err := marketdata.NormalizeVenue(venue)
	if err != nil {
		return 0, nil
	}
	normSym, err := marketdata.NormalizeSymbol(symbol)
	if err != nil {
		return 0, nil
	}
	now := s.now().UTC().Unix()
	if tsSec <= 0 {
		tsSec = now
	}
	if tsSec > now {
		return 0, errors.New("paper tick after decision time")
	}
	if handled, fErr := s.fastProcessTick(ctx, normVenue, normSym, price, tsSec); fErr != nil || handled {
		return 0, fErr
	}
	candle := marketdata.Candle{
		Time:  tsSec,
		Open:  price,
		High:  price,
		Low:   price,
		Close: price,
	}

	s.paperTickSlowPath.Add(1)
	s.opMu.Lock()
	s.flushDirtyPaperMarksLocked(ctx)
	if halted, _, kErr := s.isKillHalted(ctx); kErr != nil || halted {
		s.opMu.Unlock()
		return 0, kErr
	}

	updates := 0
	var totalLoss float64
	var pendingAlerts []tradeAlert
	var pendingCloses []paperCloseEvent
	var pendingFills []PaperFill

	if active, lErr := s.store.listPlans(ctx, StatusActive, 200); lErr == nil {
		for _, cur := range active {
			if !cur.Simulated || !paperVenueMatches(cur.Venue, cur.MarketVenue, normVenue) || !s.paperSymbolMatches(normVenue, cur.Symbol, normSym) {
				continue
			}
			// DCA/TWAP/TrailingATR rely on bar intervals & ATR history in EvaluateActive,
			// while price-triggered paper orders execute on ticks immediately.
			if cur.Strategy == StrategyTrailingATR || cur.Strategy == StrategyDCA || cur.Strategy == StrategyTWAP {
				continue
			}
			next, changed, lossDelta, _, _, alert, closes, fills := s.stepPaperPlanLocked(ctx, cur, []marketdata.Candle{candle}, tsSec)
			if !changed {
				continue
			}
			next.UpdatedAt = tsSec
			if next.LastEvaluatedAt == 0 {
				next.LastEvaluatedAt = tsSec
			}
			if s.store.savePlan(ctx, next) == nil {
				updates++
				totalLoss += lossDelta
				if alert != nil {
					pendingAlerts = append(pendingAlerts, *alert)
				}
				pendingCloses = append(pendingCloses, closes...)
				pendingFills = append(pendingFills, fills...)
			}
		}
	}

	markCloses, markAlerts, markFills, markLoss := s.checkAttachedTPSLAndLiquidationsLocked(ctx, tsSec, []paperMarkTick{{venue: normVenue, symbol: normSym, price: price}})
	pendingCloses = append(pendingCloses, markCloses...)
	pendingAlerts = append(pendingAlerts, markAlerts...)
	pendingFills = append(pendingFills, markFills...)
	totalLoss += markLoss
	if len(markCloses) > 0 || len(markAlerts) > 0 {
		updates++
	}
	_, _ = s.rebuildPaperWatchLocked(ctx)
	s.opMu.Unlock()

	s.dispatchPaperSideEffects(ctx, pendingCloses, pendingAlerts, pendingFills, totalLoss)
	if len(pendingCloses) > 0 || updates > 0 {
		s.notifyPaperStateChanged()
	}
	return updates, nil
}

// ProcessAllMids batch-evaluates open paper positions and active simulated plans against
// an allMids price map in O(open_positions + active_plans) time.
func (s *Service) ProcessAllMids(ctx context.Context, venue string, mids map[string]float64, tsSec int64) (int, error) {
	if s == nil || s.store == nil || len(mids) == 0 {
		return 0, nil
	}
	normVenue, err := marketdata.NormalizeVenue(venue)
	if err != nil {
		return 0, nil
	}
	now := s.now().UTC().Unix()
	if tsSec <= 0 {
		tsSec = now
	}
	if tsSec > now {
		return 0, errors.New("paper tick after decision time")
	}
	if handled, fErr := s.fastProcessAllMids(ctx, normVenue, mids, tsSec); fErr != nil || handled {
		return 0, fErr
	}

	upperMids := make(map[string]float64, len(mids))
	for k, v := range mids {
		if isFinitePositive(v) {
			upperMids[strings.ToUpper(strings.TrimSpace(k))] = v
		}
	}
	if len(upperMids) == 0 {
		return 0, nil
	}
	lookupMid := func(sym string) (float64, bool) {
		clean := strings.TrimSpace(sym)
		if px, ok := upperMids[strings.ToUpper(clean)]; ok {
			return px, true
		}
		if s.cfg.SymbolAliasResolver != nil {
			for _, alias := range s.cfg.SymbolAliasResolver(normVenue, clean) {
				if px, ok := upperMids[strings.ToUpper(strings.TrimSpace(alias))]; ok {
					return px, true
				}
			}
		}
		if !strings.HasPrefix(clean, "@") && !strings.Contains(clean, "/") {
			if px, ok := upperMids[canonicalPaperPerpSymbol(clean)]; ok {
				return px, true
			}
		}
		return 0, false
	}

	s.paperTickSlowPath.Add(1)
	s.opMu.Lock()
	s.flushDirtyPaperMarksLocked(ctx)
	if halted, _, kErr := s.isKillHalted(ctx); kErr != nil || halted {
		s.opMu.Unlock()
		return 0, kErr
	}

	updates := 0
	var totalLoss float64
	var pendingAlerts []tradeAlert
	var pendingCloses []paperCloseEvent
	var pendingFills []PaperFill

	if active, lErr := s.store.listPlans(ctx, StatusActive, 200); lErr == nil {
		for _, cur := range active {
			if !cur.Simulated || !paperVenueMatches(cur.Venue, cur.MarketVenue, normVenue) {
				continue
			}
			if cur.Strategy == StrategyTrailingATR || cur.Strategy == StrategyDCA || cur.Strategy == StrategyTWAP {
				continue
			}
			px, ok := lookupMid(cur.Symbol)
			if !ok {
				continue
			}
			candle := marketdata.Candle{Time: tsSec, Open: px, High: px, Low: px, Close: px}
			next, changed, lossDelta, _, _, alert, closes, fills := s.stepPaperPlanLocked(ctx, cur, []marketdata.Candle{candle}, tsSec)
			if !changed {
				continue
			}
			next.UpdatedAt = tsSec
			if next.LastEvaluatedAt == 0 {
				next.LastEvaluatedAt = tsSec
			}
			if s.store.savePlan(ctx, next) == nil {
				updates++
				totalLoss += lossDelta
				if alert != nil {
					pendingAlerts = append(pendingAlerts, *alert)
				}
				pendingCloses = append(pendingCloses, closes...)
				pendingFills = append(pendingFills, fills...)
			}
		}
	}

	var markTicks []paperMarkTick
	if openPos, pErr := s.store.openPaperPositions(ctx); pErr == nil {
		for _, pos := range openPos {
			if !paperVenueMatches(pos.Venue, "", normVenue) {
				continue
			}
			if px, ok := lookupMid(pos.Symbol); ok {
				markTicks = append(markTicks, paperMarkTick{venue: pos.Venue, symbol: pos.Symbol, price: px})
			}
		}
	}
	if len(markTicks) > 0 {
		markCloses, markAlerts, markFills, markLoss := s.checkAttachedTPSLAndLiquidationsLocked(ctx, tsSec, markTicks)
		pendingCloses = append(pendingCloses, markCloses...)
		pendingAlerts = append(pendingAlerts, markAlerts...)
		pendingFills = append(pendingFills, markFills...)
		totalLoss += markLoss
		if len(markCloses) > 0 || len(markAlerts) > 0 {
			updates++
		}
	}
	_, _ = s.rebuildPaperWatchLocked(ctx)
	s.opMu.Unlock()

	s.dispatchPaperSideEffects(ctx, pendingCloses, pendingAlerts, pendingFills, totalLoss)
	if len(pendingCloses) > 0 || updates > 0 {
		s.notifyPaperStateChanged()
	}
	return updates, nil
}

// MarkPaperPositions updates mark-to-market prices, accrues funding, and evaluates SL/TP & liquidations for all open paper positions.
func (s *Service) MarkPaperPositions(ctx context.Context) (int, error) {
	if s == nil || s.store == nil {
		return 0, errors.New("trade service unavailable")
	}
	s.opMu.Lock()
	s.flushDirtyPaperMarksLocked(ctx)
	openPos, err := s.store.openPaperPositions(ctx)
	s.opMu.Unlock()
	if err != nil {
		return 0, err
	}

	var markTicks []paperMarkTick
	rates := make(map[string]float64)
	if len(openPos) > 0 {
		seen := make(map[string]bool)
		for _, p := range openPos {
			key := strings.ToLower(p.Venue) + ":" + strings.ToUpper(p.Symbol)
			if seen[key] {
				continue
			}
			seen[key] = true
			if s.cfg.MarketReader != nil {
				for _, iv := range []string{"1m", "15m", "1h"} {
					if c, cErr := s.readCandles(ctx, p.Venue, p.Symbol, iv, 4); cErr == nil && len(c) > 0 {
						if isFinitePositive(c[len(c)-1].Close) {
							markTicks = append(markTicks, paperMarkTick{venue: p.Venue, symbol: p.Symbol, price: c[len(c)-1].Close})
							break
						}
					}
				}
			}
			if s.cfg.FundingRateReader != nil && !isSpotPaperMarket(p.Venue, p.Symbol) {
				if rBps, ok := s.cfg.FundingRateReader(ctx, p.Venue, p.Symbol); ok {
					rates[key] = rBps
				}
			}
		}
	}

	nowSec := s.now().UTC().Unix()
	s.opMu.Lock()
	_ = s.accruePaperFundingLocked(ctx, nowSec, rates)
	closes, alerts, fills, lossDelta := s.checkAttachedTPSLAndLiquidationsLocked(ctx, nowSec, markTicks)
	s.opMu.Unlock()

	s.dispatchPaperSideEffects(ctx, closes, alerts, fills, lossDelta)
	if len(closes) > 0 {
		s.notifyPaperStateChanged()
	}
	return len(markTicks), nil
}

func (s *Service) findOpenPaperPositionLocked(ctx context.Context, idOrSymbol string) (PaperPosition, bool, error) {
	clean := strings.TrimSpace(idOrSymbol)
	if clean == "" {
		return PaperPosition{}, false, errors.New("position id or symbol is required")
	}
	if pos, ok, err := s.store.getPaperPosition(ctx, clean); err != nil {
		return PaperPosition{}, false, err
	} else if ok {
		return pos, true, nil
	}
	openPos, err := s.store.openPaperPositions(ctx)
	if err != nil {
		return PaperPosition{}, false, err
	}
	for _, p := range openPos {
		if strings.EqualFold(p.Symbol, clean) {
			return p, true, nil
		}
	}
	return PaperPosition{}, false, nil
}

// ClosePaperPosition closes all or part of an open paper position at current mark price.
func (s *Service) ClosePaperPosition(ctx context.Context, idOrSymbol string, partialQty float64) (PaperPosition, error) {
	if s == nil || s.store == nil {
		return PaperPosition{}, errors.New("trade service unavailable")
	}
	s.opMu.Lock()
	s.flushDirtyPaperMarksLocked(ctx)
	pos, ok, err := s.findOpenPaperPositionLocked(ctx, idOrSymbol)
	s.opMu.Unlock()
	if err != nil {
		return PaperPosition{}, err
	}
	if !ok || pos.Status != "open" || pos.Quantity <= 0 {
		return PaperPosition{}, fmt.Errorf("open paper position %q not found", idOrSymbol)
	}

	mark := pos.MarkPrice
	if s.cfg.MarketReader != nil {
		for _, iv := range []string{"1m", "15m", "1h"} {
			if c, cErr := s.readCandles(ctx, pos.Venue, pos.Symbol, iv, 4); cErr == nil && len(c) > 0 && isFinitePositive(c[len(c)-1].Close) {
				mark = c[len(c)-1].Close
				break
			}
		}
	}
	if mark <= 0 {
		mark = pos.EntryPrice
	}

	nowSec := s.now().UTC().Unix()
	s.opMu.Lock()
	s.flushDirtyPaperMarksLocked(ctx)
	pos, ok, err = s.findOpenPaperPositionLocked(ctx, pos.ID)
	if err != nil {
		s.opMu.Unlock()
		return PaperPosition{}, err
	}
	if !ok || pos.Status != "open" || pos.Quantity <= 0 {
		s.opMu.Unlock()
		return PaperPosition{}, fmt.Errorf("open paper position %q not found", idOrSymbol)
	}
	qty := pos.Quantity
	if partialQty > 0 && partialQty < qty {
		qty = partialQty
	}
	res, fErr := s.applyPaperFillLocked(ctx, paperFillSpec{
		Venue:      pos.Venue,
		Symbol:     pos.Symbol,
		Side:       oppositeSide(pos.Side),
		Strategy:   StrategyMarket,
		Quantity:   qty,
		RefPrice:   mark,
		IsMaker:    false,
		ReduceOnly: true,
		Note:       "manual_close",
		NowSec:     nowSec,
	})
	if fErr != nil {
		s.opMu.Unlock()
		return PaperPosition{}, fErr
	}
	updatedPos, found, _ := s.store.getPaperPosition(ctx, pos.ID)
	s.opMu.Unlock()

	closeAlert := []tradeAlert{{
		severity: "info",
		tone:     "success",
		category: "fill",
		eventKey: "fills",
		sound:    "fill",
		venue:    pos.Venue,
		symbol:   pos.Symbol,
		title:    fmt.Sprintf("Position closed: %s", pos.Symbol),
		body:     fmt.Sprintf("%.6g @ %.4f (PnL $%.2f)", res.FilledQty, res.FillPrice, res.RealizedPnLUSD),
	}}
	s.dispatchPaperSideEffects(ctx, res.ClosedPositions, closeAlert, res.Fills, res.LossDelta)
	s.notifyPaperStateChanged()
	if found {
		return updatedPos, nil
	}
	if len(res.ClosedPositions) > 0 {
		return res.ClosedPositions[0].Pos, nil
	}
	return pos, nil
}

// ReversePaperPosition atomically closes an open paper position and opens equal size on the opposite side.
func (s *Service) ReversePaperPosition(ctx context.Context, idOrSymbol string) (PaperPosition, error) {
	if s == nil || s.store == nil {
		return PaperPosition{}, errors.New("trade service unavailable")
	}
	s.opMu.Lock()
	s.flushDirtyPaperMarksLocked(ctx)
	pos, ok, err := s.findOpenPaperPositionLocked(ctx, idOrSymbol)
	s.opMu.Unlock()
	if err != nil {
		return PaperPosition{}, err
	}
	if !ok || pos.Status != "open" || pos.Quantity <= 0 {
		return PaperPosition{}, fmt.Errorf("open paper position %q not found", idOrSymbol)
	}
	if isSpotPaperMarket(pos.Venue, pos.Symbol) {
		return PaperPosition{}, fmt.Errorf("%w: cannot reverse spot holding %s into a short position", ErrRiskRejected, pos.Symbol)
	}

	mark := pos.MarkPrice
	if s.cfg.MarketReader != nil {
		for _, iv := range []string{"1m", "15m", "1h"} {
			if c, cErr := s.readCandles(ctx, pos.Venue, pos.Symbol, iv, 4); cErr == nil && len(c) > 0 && isFinitePositive(c[len(c)-1].Close) {
				mark = c[len(c)-1].Close
				break
			}
		}
	}
	if mark <= 0 {
		mark = pos.EntryPrice
	}

	nowSec := s.now().UTC().Unix()
	s.opMu.Lock()
	if halted, ks, kErr := s.isKillHalted(ctx); kErr != nil {
		s.opMu.Unlock()
		return PaperPosition{}, kErr
	} else if halted {
		s.opMu.Unlock()
		return PaperPosition{}, fmt.Errorf("%w: %s", ErrKillSwitchActive, ks.Reason)
	}
	pos, ok, err = s.findOpenPaperPositionLocked(ctx, pos.ID)
	if err != nil {
		s.opMu.Unlock()
		return PaperPosition{}, err
	}
	if !ok || pos.Status != "open" || pos.Quantity <= 0 {
		s.opMu.Unlock()
		return PaperPosition{}, fmt.Errorf("open paper position %q not found", idOrSymbol)
	}
	res, fErr := s.applyPaperFillLocked(ctx, paperFillSpec{
		Venue:      pos.Venue,
		Symbol:     pos.Symbol,
		Side:       oppositeSide(pos.Side),
		Strategy:   StrategyMarket,
		Quantity:   pos.Quantity * 2,
		RefPrice:   mark,
		IsMaker:    false,
		ReduceOnly: false,
		Leverage:   pos.Leverage,
		MarginMode: pos.MarginMode,
		Note:       "manual_reverse",
		NowSec:     nowSec,
	})
	if fErr != nil {
		s.opMu.Unlock()
		return PaperPosition{}, fErr
	}
	newPos, found, _ := s.store.getPaperPosition(ctx, res.PositionID)
	s.opMu.Unlock()

	revAlert := []tradeAlert{{
		severity: "info",
		tone:     "success",
		category: "fill",
		eventKey: "fills",
		sound:    "fill",
		venue:    pos.Venue,
		symbol:   pos.Symbol,
		title:    fmt.Sprintf("Position reversed: %s → %s", pos.Symbol, strings.ToUpper(oppositeSide(pos.Side))),
		body:     fmt.Sprintf("@ %.4f (PnL $%.2f)", res.FillPrice, res.RealizedPnLUSD),
	}}
	s.dispatchPaperSideEffects(ctx, res.ClosedPositions, revAlert, res.Fills, res.LossDelta)
	s.notifyPaperStateChanged()
	if found {
		return newPos, nil
	}
	return PaperPosition{}, nil
}

// UpdatePaperPositionTPSL updates OCO-linked stop-loss / take-profit levels directly on an open paper position.
func (s *Service) UpdatePaperPositionTPSL(ctx context.Context, idOrSymbol string, upd PaperPositionTPSLUpdate) (PaperPosition, error) {
	if s == nil || s.store == nil {
		return PaperPosition{}, errors.New("trade service unavailable")
	}
	if upd.StopPrice == nil && upd.TargetPrice == nil && len(upd.TakeProfitLegs) == 0 && upd.BreakevenOnTP1 == nil && upd.TrailPercent == nil {
		return PaperPosition{}, errors.New("stopPrice, targetPrice, takeProfitLegs, breakevenOnTp1, or trailPercent is required")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.flushDirtyPaperMarksLocked(ctx)

	pos, ok, err := s.findOpenPaperPositionLocked(ctx, idOrSymbol)
	if err != nil {
		return PaperPosition{}, err
	}
	if !ok || pos.Status != "open" || pos.Quantity <= 0 {
		return PaperPosition{}, fmt.Errorf("open paper position %q not found", idOrSymbol)
	}
	ref := pos.MarkPrice
	if ref <= 0 {
		ref = pos.EntryPrice
	}
	nextStop := pos.StopPrice
	if upd.StopPrice != nil {
		v := *upd.StopPrice
		if !isFiniteNonNeg(v) {
			return PaperPosition{}, errors.New("stopPrice must be a finite non-negative number")
		}
		nextStop = v
	}
	nextTarget := pos.TargetPrice
	if upd.TargetPrice != nil {
		v := *upd.TargetPrice
		if !isFiniteNonNeg(v) {
			return PaperPosition{}, errors.New("targetPrice must be a finite non-negative number")
		}
		nextTarget = v
	}
	if ref > 0 {
		if pos.Side == SideBuy {
			if nextStop > 0 && nextStop >= ref {
				return PaperPosition{}, fmt.Errorf("%w: long stopPrice (%.4f) must be below current mark (%.4f)", ErrRiskRejected, nextStop, ref)
			}
			if nextTarget > 0 && nextTarget <= ref {
				return PaperPosition{}, fmt.Errorf("%w: long targetPrice (%.4f) must be above current mark (%.4f)", ErrRiskRejected, nextTarget, ref)
			}
		} else {
			if nextStop > 0 && nextStop <= ref {
				return PaperPosition{}, fmt.Errorf("%w: short stopPrice (%.4f) must be above current mark (%.4f)", ErrRiskRejected, nextStop, ref)
			}
			if nextTarget > 0 && nextTarget >= ref {
				return PaperPosition{}, fmt.Errorf("%w: short targetPrice (%.4f) must be below current mark (%.4f)", ErrRiskRejected, nextTarget, ref)
			}
		}
	}
	pos.StopPrice = nextStop
	pos.TargetPrice = nextTarget
	if len(upd.TakeProfitLegs) > 0 {
		if len(upd.TakeProfitLegs) > 4 {
			return PaperPosition{}, errors.New("takeProfitLegs supports at most 4 targets")
		}
		var sumPct float64
		legs := make([]TakeProfitLeg, 0, len(upd.TakeProfitLegs))
		for i, leg := range upd.TakeProfitLegs {
			if !isFinitePositive(leg.Price) || !isFinitePositive(leg.SizePct) || leg.SizePct > 100 {
				return PaperPosition{}, fmt.Errorf("takeProfitLegs[%d] must have positive price and sizePct in (0,100]", i)
			}
			if ref > 0 {
				if pos.Side == SideBuy && leg.Price <= ref {
					return PaperPosition{}, fmt.Errorf("%w: long TP%d (%.4f) must be above current mark (%.4f)", ErrRiskRejected, i+1, leg.Price, ref)
				}
				if pos.Side == SideSell && leg.Price >= ref {
					return PaperPosition{}, fmt.Errorf("%w: short TP%d (%.4f) must be below current mark (%.4f)", ErrRiskRejected, i+1, leg.Price, ref)
				}
			}
			sumPct += leg.SizePct
			legs = append(legs, TakeProfitLeg{Price: leg.Price, SizePct: math.Round(leg.SizePct*100) / 100})
		}
		if sumPct > 100.05 {
			return PaperPosition{}, fmt.Errorf("takeProfitLegs total sizePct (%.2f%%) cannot exceed 100%%", sumPct)
		}
		pos.TakeProfitLegs = legs
		pos.BreakevenMoved = false
	}
	if upd.BreakevenOnTP1 != nil {
		pos.BreakevenOnTP1 = *upd.BreakevenOnTP1
	}
	if upd.TrailPercent != nil {
		tp := *upd.TrailPercent
		if tp != 0 && (!isFinitePositive(tp) || tp < 0.1 || tp > 50.0) {
			return PaperPosition{}, errors.New("trailPercent must be 0 or between 0.1 and 50.0")
		}
		pos.TrailPercent = tp
		if tp > 0 && ref > 0 {
			pos.TrailPeakPrice = ref
			if pos.StopPrice <= 0 {
				pos.StopPrice = computeTrailPctStop(oppositeSide(pos.Side), ref, tp)
			}
		}
	}
	if pos.InitialStopPrice <= 0 && nextStop > 0 && pos.EntryPrice > 0 {
		pos.InitialStopPrice = nextStop
		pos.InitialRiskUSD = roundUSD(math.Abs(pos.EntryPrice-nextStop) * pos.Quantity)
	}
	pos.UpdatedAt = s.now().UTC().Unix()
	if err := s.store.savePaperPosition(ctx, pos); err != nil {
		return PaperPosition{}, err
	}
	return pos, nil
}

// UpdatePaperAccount validates and persists updated paper account configuration settings.
func (s *Service) UpdatePaperAccount(ctx context.Context, upd PaperAccountUpdate) (PaperAccount, error) {
	if s == nil || s.store == nil {
		return PaperAccount{}, errors.New("trade service unavailable")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	acc, err := s.store.getPaperAccount(ctx)
	if err != nil {
		return PaperAccount{}, err
	}
	if upd.InitialCapitalUSD != nil {
		v := *upd.InitialCapitalUSD
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 100 || v > 100_000_000 {
			return PaperAccount{}, fmt.Errorf("%w: initialCapitalUsd must be between 100 and 100,000,000", ErrRiskRejected)
		}
		delta := v - acc.InitialCapitalUSD
		acc.InitialCapitalUSD = v
		acc.CashUSD = math.Max(0, roundUSD6(acc.CashUSD+delta))
	}
	if upd.MakerFeeBps != nil {
		v := *upd.MakerFeeBps
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 500 {
			return PaperAccount{}, fmt.Errorf("%w: makerFeeBps must be between 0 and 500", ErrRiskRejected)
		}
		acc.MakerFeeBps = v
	}
	if upd.TakerFeeBps != nil {
		v := *upd.TakerFeeBps
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 500 {
			return PaperAccount{}, fmt.Errorf("%w: takerFeeBps must be between 0 and 500", ErrRiskRejected)
		}
		acc.TakerFeeBps = v
	}
	if upd.SlippageBps != nil {
		v := *upd.SlippageBps
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 500 {
			return PaperAccount{}, fmt.Errorf("%w: slippageBps must be between 0 and 500", ErrRiskRejected)
		}
		acc.SlippageBps = v
	}
	if upd.DefaultLeverage != nil {
		lv := *upd.DefaultLeverage
		if lv < 1 || lv > 100 {
			return PaperAccount{}, fmt.Errorf("%w: defaultLeverage must be between 1 and 100", ErrRiskRejected)
		}
		acc.DefaultLeverage = lv
	}
	if upd.DefaultMarginMode != nil {
		mm := strings.ToLower(strings.TrimSpace(*upd.DefaultMarginMode))
		if mm != "cross" && mm != "isolated" {
			return PaperAccount{}, fmt.Errorf("%w: defaultMarginMode must be cross or isolated", ErrRiskRejected)
		}
		acc.DefaultMarginMode = mm
	}
	if upd.FundingRate8hBps != nil {
		v := *upd.FundingRate8hBps
		if math.IsNaN(v) || math.IsInf(v, 0) || v < -500 || v > 500 {
			return PaperAccount{}, fmt.Errorf("%w: fundingRate8hBps must be between -500 and 500", ErrRiskRejected)
		}
		acc.FundingRate8hBps = v
	}

	nowSec := s.now().UTC().Unix()
	acc.UpdatedAt = nowSec
	if err := s.store.savePaperAccount(ctx, acc); err != nil {
		return PaperAccount{}, err
	}
	openPos, _ := s.store.openPaperPositions(ctx)
	recomputeLiquidationsLocked(acc, openPos)
	for _, p := range openPos {
		_ = s.store.savePaperPosition(ctx, p)
	}
	computePaperAccountSummary(&acc, openPos)
	return acc, nil
}

// ResetPaperAccount closes all open simulated state and resets paper collateral back to starting capital.
func (s *Service) ResetPaperAccount(ctx context.Context, initialCapital float64) (PaperAccount, error) {
	if s == nil || s.store == nil {
		return PaperAccount{}, errors.New("trade service unavailable")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	acc, err := s.store.getPaperAccount(ctx)
	if err != nil {
		return PaperAccount{}, err
	}
	capUSD := acc.InitialCapitalUSD
	if initialCapital > 0 {
		if math.IsNaN(initialCapital) || math.IsInf(initialCapital, 0) || initialCapital < 100 || initialCapital > 100_000_000 {
			return PaperAccount{}, fmt.Errorf("%w: initialCapitalUsd must be between 100 and 100,000,000", ErrRiskRejected)
		}
		capUSD = initialCapital
	}
	if capUSD <= 0 {
		capUSD = 100000
	}
	nowSec := s.now().UTC().Unix()
	var cancelledPlans []OrderPlan
	if activePlans, lErr := s.store.listPlans(ctx, StatusActive, 200); lErr == nil {
		for _, p := range activePlans {
			if p.Simulated {
				p.Status = StatusCancelled
				p.LastError = "Paper account reset"
				p.UpdatedAt = nowSec
				cancelledPlans = append(cancelledPlans, p)
			}
		}
	}
	acc.InitialCapitalUSD = capUSD
	acc.CashUSD = capUSD
	acc.RealizedPnLUSD = 0
	acc.TotalFeesUSD = 0
	acc.TotalFundingUSD = 0
	acc.LastFundingAt = nowSec
	acc.ResetAt = nowSec
	acc.UpdatedAt = nowSec
	if err := s.store.resetPaperStateTx(ctx, acc, cancelledPlans); err != nil {
		return PaperAccount{}, err
	}
	s.invalidatePaperWatch()
	computePaperAccountSummary(&acc, nil)
	s.notifyPaperStateChanged()
	return acc, nil
}

func initScaledLevels(plan *OrderPlan) {
	n := plan.GridLevels
	if n < 2 {
		n = 4
	}
	prices := make([]float64, n)
	sides := make([]string, n)
	filled := make([]bool, n)
	step := (plan.GridUpper - plan.GridLower) / float64(n-1)
	for i := 0; i < n; i++ {
		prices[i] = plan.GridLower + float64(i)*step
		sides[i] = plan.Side
		filled[i] = false
	}
	plan.GridLevels = n
	plan.GridLevelPrices = prices
	plan.GridLevelSides = sides
	plan.GridLevelFilled = filled
}

func computeTrailPctStop(side string, watermarkPx, pct float64) float64 {
	if watermarkPx <= 0 || pct <= 0 {
		return 0
	}
	frac := pct / 100.0
	if side == SideSell {
		// Trailing sell (e.g. closing long or breakdown): tracks peak high and triggers on drop below peak*(1-frac).
		return math.Max(1e-12, watermarkPx*(1-frac))
	}
	// Trailing buy (e.g. closing short or bounce entry): tracks trough low and triggers on rise above trough*(1+frac).
	return watermarkPx * (1 + frac)
}

// ComputeChaseLimitPrice computes the resting post-only maker price offset from BBO (or mark)
// bounded by optional maxPrice (ceiling for buys, floor for sells).
func ComputeChaseLimitPrice(side string, bestBid, bestAsk, fallbackMark, offsetBps, maxPrice float64) float64 {
	return computeChaseLimitPrice(side, bestBid, bestAsk, fallbackMark, offsetBps, maxPrice)
}

func computeChaseLimitPrice(side string, bestBid, bestAsk, fallbackMark, offsetBps, maxPrice float64) float64 {
	if offsetBps < 0 || math.IsNaN(offsetBps) || math.IsInf(offsetBps, 0) {
		offsetBps = 0
	}
	frac := offsetBps / 10_000.0
	var px float64
	if strings.EqualFold(strings.TrimSpace(side), SideSell) {
		base := bestAsk
		if base <= 0 {
			base = fallbackMark
		}
		if base <= 0 {
			return 0
		}
		px = base * (1.0 + frac)
		if maxPrice > 0 && px < maxPrice {
			px = maxPrice
		}
	} else {
		base := bestBid
		if base <= 0 {
			base = fallbackMark
		}
		if base <= 0 {
			return 0
		}
		px = math.Max(1e-12, base*(1.0-frac))
		if maxPrice > 0 && px > maxPrice {
			px = maxPrice
		}
	}
	return px
}

func (s *Service) commitPaperPlanOnSubmitLocked(ctx context.Context, plan *OrderPlan, candles []marketdata.Candle, markPrice, refPrice float64, atr float64, nowSec int64) (paperFillResult, error) {
	var totalRes paperFillResult
	if plan == nil {
		return totalRes, errors.New("nil plan")
	}
	applyAndTrack := func(side string, qty, px float64, isMaker, reduceOnly bool, attachStop, attachTarget float64, attachLegs []TakeProfitLeg, attachBE bool, attachTrail float64, note string) (paperFillResult, error) {
		var limit float64
		if plan.Strategy == StrategyLimit || plan.Strategy == StrategyIceberg {
			limit = plan.EntryPrice
		}
		res, err := s.applyPaperFillLocked(ctx, paperFillSpec{
			DepthPriced:      plan.Depth != nil,
			LimitPrice:       limit,
			PlanID:           plan.ID,
			TaskID:           plan.BotID,
			Venue:            plan.Venue,
			Symbol:           plan.Symbol,
			Side:             side,
			Strategy:         plan.Strategy,
			Quantity:         qty,
			RefPrice:         px,
			IsMaker:          isMaker,
			ReduceOnly:       reduceOnly,
			Leverage:         plan.Leverage,
			MarginMode:       plan.MarginMode,
			StopPrice:        attachStop,
			TargetPrice:      attachTarget,
			TakeProfitLegs:   attachLegs,
			BreakevenOnTP1:   attachBE,
			TrailPercent:     attachTrail,
			InitialStopPrice: plan.StopPrice,
			Note:             note,
			NowSec:           nowSec,
		})
		if err != nil {
			return res, err
		}
		totalRes.FeeUSD = roundUSD6(totalRes.FeeUSD + res.FeeUSD)
		totalRes.RealizedPnLUSD = roundUSD(totalRes.RealizedPnLUSD + res.RealizedPnLUSD)
		totalRes.LossDelta += res.LossDelta
		totalRes.ClosedPositions = append(totalRes.ClosedPositions, res.ClosedPositions...)
		totalRes.Alerts = append(totalRes.Alerts, res.Alerts...)
		totalRes.Fills = append(totalRes.Fills, res.Fills...)
		fillBody := fmt.Sprintf("%.6g @ %.4f", res.FilledQty, res.FillPrice)
		if math.Abs(res.RealizedPnLUSD) >= 0.01 {
			fillBody = fmt.Sprintf("%s (PnL $%.2f)", fillBody, res.RealizedPnLUSD)
		}
		totalRes.Alerts = append(totalRes.Alerts, tradeAlert{
			severity: "info",
			tone:     "success",
			category: "fill",
			eventKey: "fills",
			sound:    "fill",
			venue:    plan.Venue,
			symbol:   plan.Symbol,
			title:    fmt.Sprintf("%s filled: %s", strings.ToUpper(side), plan.Symbol),
			body:     fillBody,
		})
		return res, nil
	}

	if d := plan.Depth; d != nil {
		plan.Status = StatusCancelled
		if d.ExecutableQty == 0 {
			plan.LastError = "Insufficient matching depth. No fill."
			return totalRes, nil
		}
		res, err := applyAndTrack(plan.Side, d.ExecutableQty, d.VWAP, false, plan.ReduceOnly, plan.StopPrice, plan.TargetPrice, plan.TakeProfitLegs, plan.BreakevenOnTP1, plan.TrailPercent, "depth_"+plan.TimeInForce)
		if err != nil {
			return totalRes, err
		}
		plan.FilledQty, plan.AvgFillPrice = res.FilledQty, res.FillPrice
		plan.FeeUSD, plan.RealizedPnLUSD = res.FeeUSD, res.RealizedPnLUSD
		if plan.Strategy == StrategyMarket {
			plan.EntryPrice = res.FillPrice
		}
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(plan.Side, res.FilledQty, res.FillPrice, markPrice)
		if res.FilledQty >= plan.Quantity {
			plan.Status = StatusFilled
		} else {
			plan.LastError = "Partial fill. Unfilled remainder cancelled."
		}
		return totalRes, nil
	}
	switch plan.Strategy {
	case StrategyMarket:
		res, err := applyAndTrack(plan.Side, plan.Quantity, markPrice, false, plan.ReduceOnly, plan.StopPrice, plan.TargetPrice, plan.TakeProfitLegs, plan.BreakevenOnTP1, plan.TrailPercent, "market")
		if err != nil {
			return totalRes, err
		}
		plan.Status = StatusFilled
		plan.EntryPrice = res.FillPrice
		plan.FilledQty = res.FilledQty
		plan.AvgFillPrice = res.FillPrice
		plan.FeeUSD = res.FeeUSD
		plan.RealizedPnLUSD = res.RealizedPnLUSD
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(plan.Side, res.FilledQty, res.FillPrice, markPrice)

	case StrategyLimit:
		tif := strings.ToLower(strings.TrimSpace(plan.TimeInForce))
		if tif == "" {
			tif = "gtc"
		}
		crossing := (plan.Side == SideBuy && markPrice <= plan.EntryPrice) || (plan.Side == SideSell && markPrice >= plan.EntryPrice)
		if tif == "alo" && crossing {
			return totalRes, fmt.Errorf("%w: post-only (Alo) limit order would cross market price %.4f", ErrRiskRejected, markPrice)
		}
		if crossing {
			res, err := applyAndTrack(plan.Side, plan.Quantity, markPrice, false, plan.ReduceOnly, plan.StopPrice, plan.TargetPrice, plan.TakeProfitLegs, plan.BreakevenOnTP1, plan.TrailPercent, "limit_"+tif)
			if err != nil {
				return totalRes, err
			}
			plan.Status = StatusFilled
			plan.FilledQty = res.FilledQty
			plan.AvgFillPrice = res.FillPrice
			plan.FeeUSD = res.FeeUSD
			plan.RealizedPnLUSD = res.RealizedPnLUSD
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(plan.Side, res.FilledQty, res.FillPrice, markPrice)
		} else if tif == "ioc" || tif == "fok" {
			plan.Status = StatusCancelled
			plan.LastError = fmt.Sprintf("Paper %s limit order did not cross market price %.4f", strings.ToUpper(tif), markPrice)
			totalRes.Alerts = append(totalRes.Alerts, tradeAlert{
				severity: "info",
				tone:     "info",
				category: "cancel",
				eventKey: "cancels",
				sound:    "fill",
				venue:    plan.Venue,
				symbol:   plan.Symbol,
				title:    fmt.Sprintf("Order cancelled (%s): %s", strings.ToUpper(tif), plan.Symbol),
				body:     plan.LastError,
			})
		} else {
			plan.Status = StatusActive
		}

	case StrategyChaseLimit:
		var bid, ask float64
		if s.cfg.BookReader != nil {
			readVenue := strings.TrimSpace(plan.MarketVenue)
			if readVenue == "" {
				readVenue = plan.Venue
			}
			if b, a, ok := s.cfg.BookReader(ctx, readVenue, plan.Symbol); ok {
				bid, ask = b, a
			}
		}
		plan.EntryPrice = computeChaseLimitPrice(plan.Side, bid, ask, markPrice, plan.ChaseOffsetBps, plan.ChaseMaxPrice)
		plan.TimeInForce = "alo"
		plan.Status = StatusActive

	case StrategyIceberg:
		if plan.ClipSize <= 0 {
			sl := plan.Slices
			if sl < 2 {
				sl = 5
			}
			plan.ClipSize = plan.Quantity / float64(sl)
		}
		plan.ActiveClipQty = math.Min(plan.ClipSize, plan.Quantity)
		tif := strings.ToLower(strings.TrimSpace(plan.TimeInForce))
		crossing := (plan.Side == SideBuy && markPrice <= plan.EntryPrice) || (plan.Side == SideSell && markPrice >= plan.EntryPrice)
		if tif == "alo" && crossing {
			return totalRes, fmt.Errorf("%w: post-only (Alo) iceberg order would cross market price %.4f", ErrRiskRejected, markPrice)
		}
		if crossing {
			res, err := applyAndTrack(plan.Side, plan.ActiveClipQty, markPrice, false, plan.ReduceOnly, plan.StopPrice, plan.TargetPrice, plan.TakeProfitLegs, plan.BreakevenOnTP1, plan.TrailPercent, "iceberg_clip_1")
			if err != nil {
				return totalRes, err
			}
			plan.ClipsFilled = 1
			plan.FilledQty = res.FilledQty
			plan.AvgFillPrice = res.FillPrice
			plan.FeeUSD = res.FeeUSD
			plan.RealizedPnLUSD = res.RealizedPnLUSD
			rem := math.Max(0, plan.Quantity-plan.FilledQty)
			plan.ActiveClipQty = math.Min(plan.ClipSize, rem)
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(plan.Side, res.FilledQty, res.FillPrice, markPrice)
			if rem <= 1e-9 {
				plan.Status = StatusCompleted
			} else {
				plan.Status = StatusActive
			}
		} else {
			plan.Status = StatusActive
		}

	case StrategyBracket:
		if plan.EntryPrice == 0 {
			res, err := applyAndTrack(plan.Side, plan.Quantity, markPrice, false, plan.ReduceOnly, 0, 0, nil, false, 0, "bracket_entry")
			if err != nil {
				return totalRes, err
			}
			plan.EntryPrice = res.FillPrice
			plan.FilledQty = res.FilledQty
			plan.AvgFillPrice = res.FillPrice
			plan.FeeUSD = res.FeeUSD
			plan.RealizedPnLUSD = res.RealizedPnLUSD
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(plan.Side, res.FilledQty, res.FillPrice, markPrice)
		}
		plan.Status = StatusActive

	case StrategyTrailingATR:
		res, err := applyAndTrack(plan.Side, plan.Quantity, markPrice, false, plan.ReduceOnly, 0, 0, nil, false, 0, "trailing_atr_entry")
		if err != nil {
			return totalRes, err
		}
		plan.EntryPrice = res.FillPrice
		plan.FilledQty = res.FilledQty
		plan.AvgFillPrice = res.FillPrice
		plan.FeeUSD = res.FeeUSD
		plan.RealizedPnLUSD = res.RealizedPnLUSD
		offset := atr * plan.ATRMultiplier
		if plan.Side == SideBuy {
			plan.TrailingStopPrice = math.Max(res.FillPrice*0.1, res.FillPrice-offset)
		} else {
			plan.TrailingStopPrice = res.FillPrice + offset
		}
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(plan.Side, res.FilledQty, res.FillPrice, markPrice)
		plan.Status = StatusActive

	case StrategyGrid:
		if plan.EntryPrice == 0 {
			plan.EntryPrice = refPrice
		}
		initGridLevels(plan, refPrice)
		plan.Status = StatusActive

	case StrategyDCA, StrategyTWAP:
		sliceQty := plan.Quantity / float64(plan.Slices)
		res, err := applyAndTrack(plan.Side, sliceQty, markPrice, false, plan.ReduceOnly, 0, 0, nil, false, 0, plan.Strategy+"_slice_1")
		if err != nil {
			return totalRes, err
		}
		plan.EntryPrice = res.FillPrice
		plan.SlicesFilled = 1
		plan.FilledQty = res.FilledQty
		plan.AvgFillPrice = res.FillPrice
		plan.FeeUSD = res.FeeUSD
		plan.RealizedPnLUSD = res.RealizedPnLUSD
		plan.LastEvaluatedAt = nowSec
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(plan.Side, res.FilledQty, res.FillPrice, markPrice)
		if plan.Slices <= 1 {
			plan.Status = StatusCompleted
		} else {
			plan.Status = StatusActive
		}

	case StrategyStopMarket:
		triggeredNow := false
		if plan.TPSL == "tp" {
			triggeredNow = (plan.Side == SideBuy && markPrice <= plan.TriggerPrice) || (plan.Side == SideSell && markPrice >= plan.TriggerPrice)
		} else {
			triggeredNow = (plan.Side == SideBuy && markPrice >= plan.TriggerPrice) || (plan.Side == SideSell && markPrice <= plan.TriggerPrice)
		}
		if triggeredNow {
			res, err := applyAndTrack(plan.Side, plan.Quantity, markPrice, false, plan.ReduceOnly, 0, 0, nil, false, 0, "stop_market")
			if err != nil {
				return totalRes, err
			}
			plan.Status = StatusTriggered
			plan.EntryPrice = res.FillPrice
			plan.FilledQty = res.FilledQty
			plan.AvgFillPrice = res.FillPrice
			plan.FeeUSD = res.FeeUSD
			plan.RealizedPnLUSD = res.RealizedPnLUSD
		} else {
			plan.Status = StatusActive
		}

	case StrategyStopLimit, StrategyOCO:
		plan.Status = StatusActive

	case StrategyScaled:
		initScaledLevels(plan)
		n := len(plan.GridLevelPrices)
		sliceQty := plan.Quantity / float64(n)
		for i, lvl := range plan.GridLevelPrices {
			crossed := (plan.Side == SideBuy && markPrice <= lvl) || (plan.Side == SideSell && markPrice >= lvl)
			if !crossed {
				continue
			}
			res, err := applyAndTrack(plan.Side, sliceQty, lvl, true, plan.ReduceOnly, 0, 0, nil, false, 0, "scaled_init")
			if err != nil {
				plan.LastError = err.Error()
				break
			}
			plan.GridLevelFilled[i] = true
			plan.GridFills++
			prevNotional := plan.FilledQty * plan.AvgFillPrice
			plan.FilledQty += res.FilledQty
			if plan.FilledQty > 0 {
				plan.AvgFillPrice = (prevNotional + res.FilledQty*res.FillPrice) / plan.FilledQty
			}
			plan.FeeUSD = roundUSD6(plan.FeeUSD + res.FeeUSD)
			plan.RealizedPnLUSD = roundUSD(plan.RealizedPnLUSD + res.RealizedPnLUSD)
		}
		if plan.GridFills >= n {
			plan.Status = StatusCompleted
		} else {
			plan.Status = StatusActive
		}

	case StrategyTrailingPct:
		if plan.TriggerPrice == 0 || (plan.Side == SideSell && markPrice >= plan.TriggerPrice) || (plan.Side == SideBuy && markPrice <= plan.TriggerPrice) {
			plan.StopTriggered = true
			plan.TrailPeakPrice = markPrice
			plan.TrailingStopPrice = computeTrailPctStop(plan.Side, markPrice, plan.TrailPercent)
		}
		plan.Status = StatusActive
	}
	return totalRes, nil
}

func (s *Service) stepPaperPlanLocked(ctx context.Context, p OrderPlan, candles []marketdata.Candle, nowSec int64) (OrderPlan, bool, float64, bool, bool, *tradeAlert, []paperCloseEvent, []PaperFill) {
	if nowSec < max(p.CreatedAt, p.UpdatedAt) {
		return p, false, 0, false, false, nil, nil, nil
	}
	latest := candles[len(candles)-1]
	// A partial bar may contain extremes from before the order existed.
	// Use only the current quote until a full post-order bar is available.
	if latest.Time < p.CreatedAt {
		step, err := marketdata.IntervalSeconds(p.Interval)
		if err != nil || latest.Time+step <= p.CreatedAt || latest.AvailableAt > 0 && latest.AvailableAt < p.CreatedAt {
			return p, false, 0, false, false, nil, nil, nil
		}
		latest.Open, latest.High, latest.Low = latest.Close, latest.Close, latest.Close
	}
	p.MarkPrice = latest.Close
	changed := false
	var lossDelta float64
	var completed, triggered bool
	var alert *tradeAlert
	var closes []paperCloseEvent
	var fills []PaperFill

	fillPaperWithExtras := func(side string, qty, px float64, isMaker, reduceOnly bool, stopPx, targetPx float64, tpLegs []TakeProfitLeg, beOnTP1 bool, trailPct float64, note string) (paperFillResult, bool) {
		res, err := s.applyPaperFillLocked(ctx, paperFillSpec{
			PlanID:           p.ID,
			TaskID:           p.BotID,
			Venue:            p.Venue,
			Symbol:           p.Symbol,
			Side:             side,
			Strategy:         p.Strategy,
			Quantity:         qty,
			RefPrice:         px,
			IsMaker:          isMaker,
			ReduceOnly:       reduceOnly,
			Leverage:         p.Leverage,
			MarginMode:       p.MarginMode,
			StopPrice:        stopPx,
			TargetPrice:      targetPx,
			TakeProfitLegs:   tpLegs,
			BreakevenOnTP1:   beOnTP1,
			TrailPercent:     trailPct,
			InitialStopPrice: p.StopPrice,
			Note:             note,
			NowSec:           nowSec,
		})
		if err != nil {
			p.LastError = err.Error()
			changed = true
			return res, false
		}
		p.LastError = ""
		p.FeeUSD = roundUSD6(p.FeeUSD + res.FeeUSD)
		lossDelta += res.LossDelta
		closes = append(closes, res.ClosedPositions...)
		fills = append(fills, res.Fills...)
		return res, true
	}
	fillPaper := func(side string, qty, px float64, isMaker, reduceOnly bool, stopPx, targetPx float64, note string) (paperFillResult, bool) {
		return fillPaperWithExtras(side, qty, px, isMaker, reduceOnly, stopPx, targetPx, nil, false, 0, note)
	}

	switch p.Strategy {
	case StrategyLimit:
		if (p.Side == SideBuy && latest.Low <= p.EntryPrice) || (p.Side == SideSell && latest.High >= p.EntryPrice) {
			res, ok := fillPaperWithExtras(p.Side, p.Quantity, p.EntryPrice, true, p.ReduceOnly, p.StopPrice, p.TargetPrice, p.TakeProfitLegs, p.BreakevenOnTP1, p.TrailPercent, "limit")
			if !ok {
				p.Status = StatusCancelled
				alert = &tradeAlert{
					severity: "warn",
					tone:     "error",
					category: "reject",
					eventKey: "rejections",
					sound:    "error",
					venue:    p.Venue,
					symbol:   p.Symbol,
					title:    fmt.Sprintf("Limit rejected: %s", p.Symbol),
					body:     p.LastError,
				}
				break
			}
			p.FilledQty = res.FilledQty
			p.AvgFillPrice = res.FillPrice
			p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
			p.Status = StatusFilled
			p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
			completed = true
			changed = true
			alert = &tradeAlert{
				severity: "info",
				tone:     "success",
				category: "fill",
				eventKey: "fills",
				sound:    "fill",
				venue:    p.Venue,
				symbol:   p.Symbol,
				title:    fmt.Sprintf("Limit %s filled: %s", strings.ToUpper(p.Side), p.Symbol),
				body:     fmt.Sprintf("%.6g @ %.4f", res.FilledQty, res.FillPrice),
			}
		}

	case StrategyChaseLimit:
		if (p.Side == SideBuy && latest.Low <= p.EntryPrice) || (p.Side == SideSell && latest.High >= p.EntryPrice) {
			res, ok := fillPaperWithExtras(p.Side, p.Quantity, p.EntryPrice, true, p.ReduceOnly, p.StopPrice, p.TargetPrice, p.TakeProfitLegs, p.BreakevenOnTP1, p.TrailPercent, "chase_limit")
			if !ok {
				p.Status = StatusCancelled
				alert = &tradeAlert{
					severity: "warn",
					tone:     "error",
					category: "reject",
					eventKey: "rejections",
					sound:    "error",
					venue:    p.Venue,
					symbol:   p.Symbol,
					title:    fmt.Sprintf("Chase limit rejected: %s", p.Symbol),
					body:     p.LastError,
				}
				break
			}
			p.FilledQty = res.FilledQty
			p.AvgFillPrice = res.FillPrice
			p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
			p.Status = StatusFilled
			p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
			completed = true
			changed = true
			alert = &tradeAlert{
				severity: "info",
				tone:     "success",
				category: "fill",
				eventKey: "fills",
				sound:    "fill",
				venue:    p.Venue,
				symbol:   p.Symbol,
				title:    fmt.Sprintf("Chase limit %s filled: %s", strings.ToUpper(p.Side), p.Symbol),
				body:     fmt.Sprintf("%.6g @ %.4f (maker, %d reprices)", res.FilledQty, res.FillPrice, p.ChaseReprices),
			}
		} else {
			nextPx := computeChaseLimitPrice(p.Side, 0, 0, latest.Close, p.ChaseOffsetBps, p.ChaseMaxPrice)
			if nextPx > 0 && (p.EntryPrice <= 0 || math.Abs(nextPx-p.EntryPrice)/p.EntryPrice >= 0.0001) {
				p.EntryPrice = nextPx
				p.ChaseReprices++
				changed = true
			}
		}

	case StrategyIceberg:
		if p.ClipSize <= 0 {
			sl := p.Slices
			if sl < 2 {
				sl = 5
			}
			p.ClipSize = p.Quantity / float64(sl)
		}
		if (p.Side == SideBuy && latest.Low <= p.EntryPrice) || (p.Side == SideSell && latest.High >= p.EntryPrice) {
			rem := math.Max(0, p.Quantity-p.FilledQty)
			if rem <= 1e-9 {
				p.Status = StatusCompleted
				completed = true
				changed = true
				break
			}
			clipQty := math.Min(p.ClipSize, rem)
			var attachStop, attachTarget, attachTrail float64
			var attachLegs []TakeProfitLeg
			var attachBE bool
			if p.ClipsFilled == 0 {
				attachStop = p.StopPrice
				attachTarget = p.TargetPrice
				attachLegs = p.TakeProfitLegs
				attachBE = p.BreakevenOnTP1
				attachTrail = p.TrailPercent
			}
			res, ok := fillPaperWithExtras(p.Side, clipQty, p.EntryPrice, true, p.ReduceOnly, attachStop, attachTarget, attachLegs, attachBE, attachTrail, fmt.Sprintf("iceberg_clip_%d", p.ClipsFilled+1))
			if !ok {
				p.Status = StatusCancelled
				break
			}
			prevNotional := p.FilledQty * p.AvgFillPrice
			p.ClipsFilled++
			p.FilledQty += res.FilledQty
			if p.FilledQty > 0 {
				p.AvgFillPrice = (prevNotional + res.FilledQty*res.FillPrice) / p.FilledQty
			}
			p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
			remAfter := math.Max(0, p.Quantity-p.FilledQty)
			p.ActiveClipQty = math.Min(p.ClipSize, remAfter)
			p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
			if remAfter <= 1e-9 {
				p.FilledQty = p.Quantity
				p.Status = StatusCompleted
				completed = true
			}
			changed = true
			alert = &tradeAlert{
				severity: "info",
				tone:     "success",
				category: "fill",
				eventKey: "fills",
				sound:    "fill",
				venue:    p.Venue,
				symbol:   p.Symbol,
				title:    fmt.Sprintf("Iceberg clip %d/%d filled: %s", p.ClipsFilled, p.Slices, p.Symbol),
				body:     fmt.Sprintf("%s %.6g @ %.4f", strings.ToUpper(p.Side), res.FilledQty, res.FillPrice),
			}
		}

	case StrategyStopMarket:
		hit := false
		if p.TPSL == "tp" {
			hit = (p.Side == SideBuy && latest.Low <= p.TriggerPrice) || (p.Side == SideSell && latest.High >= p.TriggerPrice)
		} else {
			hit = (p.Side == SideBuy && latest.High >= p.TriggerPrice) || (p.Side == SideSell && latest.Low <= p.TriggerPrice)
		}
		if hit {
			res, ok := fillPaper(p.Side, p.Quantity, p.TriggerPrice, false, p.ReduceOnly, 0, 0, "stop_market")
			if !ok {
				p.Status = StatusCancelled
				break
			}
			p.FilledQty = res.FilledQty
			p.AvgFillPrice = res.FillPrice
			p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
			p.Status = StatusTriggered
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
				title:    fmt.Sprintf("Stop market triggered: %s %s", strings.ToUpper(p.Side), p.Symbol),
				body:     fmt.Sprintf("Filled @ %.4f", res.FillPrice),
			}
		}

	case StrategyStopLimit:
		if !p.StopTriggered {
			hitTrigger := (p.Side == SideBuy && latest.High >= p.TriggerPrice) || (p.Side == SideSell && latest.Low <= p.TriggerPrice)
			if hitTrigger {
				p.StopTriggered = true
				changed = true
			}
		}
		if p.StopTriggered {
			if (p.Side == SideBuy && latest.Low <= p.EntryPrice) || (p.Side == SideSell && latest.High >= p.EntryPrice) {
				res, ok := fillPaper(p.Side, p.Quantity, p.EntryPrice, true, p.ReduceOnly, 0, 0, "stop_limit")
				if !ok {
					p.Status = StatusCancelled
					break
				}
				p.FilledQty = res.FilledQty
				p.AvgFillPrice = res.FillPrice
				p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
				p.Status = StatusFilled
				triggered = true
				completed = true
				changed = true
				alert = &tradeAlert{
					severity: "info",
					tone:     "success",
					category: "stop",
					eventKey: "stops",
					sound:    "fill",
					venue:    p.Venue,
					symbol:   p.Symbol,
					title:    fmt.Sprintf("Stop limit filled: %s %s", strings.ToUpper(p.Side), p.Symbol),
					body:     fmt.Sprintf("Filled @ %.4f", res.FillPrice),
				}
			}
		}

	case StrategyOCO:
		targetIsHigh := p.TargetPrice > p.StopPrice
		var hitTarget, hitStop bool
		if targetIsHigh {
			hitTarget = latest.High >= p.TargetPrice
			hitStop = latest.Low <= p.StopPrice
		} else {
			hitTarget = latest.Low <= p.TargetPrice
			hitStop = latest.High >= p.StopPrice
		}
		if hitStop || hitTarget {
			execPx := p.TargetPrice
			isMaker := true
			note := "oco_target"
			if hitStop {
				execPx = p.StopPrice
				isMaker = false
				note = "oco_stop"
			}
			res, ok := fillPaper(p.Side, p.Quantity, execPx, isMaker, p.ReduceOnly, 0, 0, note)
			if !ok {
				p.Status = StatusCancelled
				break
			}
			p.FilledQty = res.FilledQty
			p.AvgFillPrice = res.FillPrice
			p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
			p.Status = StatusTriggered
			triggered = true
			completed = true
			changed = true
			ocoSev := "info"
			ocoTone := "success"
			ocoSound := "win"
			if hitStop {
				ocoSev = "warn"
				ocoTone = "warn"
				ocoSound = "fill"
			}
			alert = &tradeAlert{
				severity: ocoSev,
				tone:     ocoTone,
				category: "stop",
				eventKey: "stops",
				sound:    ocoSound,
				venue:    p.Venue,
				symbol:   p.Symbol,
				title:    fmt.Sprintf("OCO (%s): %s", note, p.Symbol),
				body:     fmt.Sprintf("Filled @ %.4f", res.FillPrice),
			}
		}

	case StrategyScaled:
		if len(p.GridLevelPrices) == 0 || len(p.GridLevelFilled) != len(p.GridLevelPrices) {
			initScaledLevels(&p)
		}
		n := len(p.GridLevelPrices)
		sliceQty := p.Quantity / float64(n)
		for i, lvl := range p.GridLevelPrices {
			if p.GridLevelFilled[i] {
				continue
			}
			crossed := (p.Side == SideBuy && latest.Low <= lvl) || (p.Side == SideSell && latest.High >= lvl)
			if !crossed {
				continue
			}
			res, ok := fillPaper(p.Side, sliceQty, lvl, true, p.ReduceOnly, 0, 0, "scaled")
			if !ok {
				break
			}
			p.GridLevelFilled[i] = true
			p.GridFills++
			prevNotional := p.FilledQty * p.AvgFillPrice
			p.FilledQty += res.FilledQty
			if p.FilledQty > 0 {
				p.AvgFillPrice = (prevNotional + res.FilledQty*res.FillPrice) / p.FilledQty
			}
			p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
			changed = true
			alert = &tradeAlert{
				severity: "info",
				tone:     "success",
				category: "fill",
				eventKey: "fills",
				sound:    "fill",
				venue:    p.Venue,
				symbol:   p.Symbol,
				title:    fmt.Sprintf("Scaled fill (%d/%d): %s", p.GridFills, n, p.Symbol),
				body:     fmt.Sprintf("%s %.6g @ %.4f", strings.ToUpper(p.Side), res.FilledQty, res.FillPrice),
			}
		}
		if p.GridFills >= n {
			p.Status = StatusCompleted
			completed = true
		}

	case StrategyTrailingPct:
		if p.TriggerPrice > 0 && !p.StopTriggered {
			act := (p.Side == SideSell && latest.High >= p.TriggerPrice) || (p.Side == SideBuy && latest.Low <= p.TriggerPrice)
			if !act {
				break
			}
			p.StopTriggered = true
			p.TrailPeakPrice = p.TriggerPrice
			p.TrailingStopPrice = computeTrailPctStop(p.Side, p.TrailPeakPrice, p.TrailPercent)
			changed = true
		}
		if p.TrailPeakPrice <= 0 {
			p.TrailPeakPrice = latest.Close
			p.TrailingStopPrice = computeTrailPctStop(p.Side, p.TrailPeakPrice, p.TrailPercent)
			changed = true
		}
		if p.Side == SideSell {
			if latest.High > p.TrailPeakPrice {
				p.TrailPeakPrice = latest.High
				p.TrailingStopPrice = computeTrailPctStop(p.Side, p.TrailPeakPrice, p.TrailPercent)
				changed = true
			}
			if p.TrailingStopPrice > 0 && latest.Low <= p.TrailingStopPrice {
				res, ok := fillPaper(p.Side, p.Quantity, p.TrailingStopPrice, false, p.ReduceOnly, 0, 0, "trailing_pct")
				if !ok {
					p.Status = StatusCancelled
					break
				}
				p.FilledQty = res.FilledQty
				p.AvgFillPrice = res.FillPrice
				p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
				p.Status = StatusTriggered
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
					title:    fmt.Sprintf("Trailing %% triggered: %s", p.Symbol),
					body:     fmt.Sprintf("Sell filled @ %.4f", res.FillPrice),
				}
			}
		} else {
			if latest.Low < p.TrailPeakPrice {
				p.TrailPeakPrice = latest.Low
				p.TrailingStopPrice = computeTrailPctStop(p.Side, p.TrailPeakPrice, p.TrailPercent)
				changed = true
			}
			if p.TrailingStopPrice > 0 && latest.High >= p.TrailingStopPrice {
				res, ok := fillPaper(p.Side, p.Quantity, p.TrailingStopPrice, false, p.ReduceOnly, 0, 0, "trailing_pct")
				if !ok {
					p.Status = StatusCancelled
					break
				}
				p.FilledQty = res.FilledQty
				p.AvgFillPrice = res.FillPrice
				p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
				p.Status = StatusTriggered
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
					title:    fmt.Sprintf("Trailing %% triggered: %s", p.Symbol),
					body:     fmt.Sprintf("Buy filled @ %.4f", res.FillPrice),
				}
			}
		}

	case StrategyBracket:
		if p.FilledQty == 0 {
			if (p.Side == SideBuy && latest.Low <= p.EntryPrice) || (p.Side == SideSell && latest.High >= p.EntryPrice) {
				res, ok := fillPaper(p.Side, p.Quantity, p.EntryPrice, true, p.ReduceOnly, 0, 0, "bracket_entry")
				if !ok {
					p.Status = StatusCancelled
					break
				}
				p.FilledQty = res.FilledQty
				p.AvgFillPrice = res.FillPrice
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
					body:     fmt.Sprintf("%.6g @ %.4f", res.FilledQty, res.FillPrice),
				}
			}
		}
		if p.FilledQty > 0 {
			var exitPrice float64
			hitReason := ""
			if p.Side == SideBuy {
				if p.StopPrice > 0 && latest.Low <= p.StopPrice {
					exitPrice = p.StopPrice
					hitReason = "Stop loss"
				} else if len(p.TakeProfitLegs) == 0 && p.TargetPrice > 0 && latest.High >= p.TargetPrice {
					exitPrice = p.TargetPrice
					hitReason = "Take profit"
				}
			} else {
				if p.StopPrice > 0 && latest.High >= p.StopPrice {
					exitPrice = p.StopPrice
					hitReason = "Stop loss"
				} else if len(p.TakeProfitLegs) == 0 && p.TargetPrice > 0 && latest.Low <= p.TargetPrice {
					exitPrice = p.TargetPrice
					hitReason = "Take profit"
				}
			}
			if hitReason == "" && len(p.TakeProfitLegs) > 0 {
				var totalPct float64
				for _, leg := range p.TakeProfitLegs {
					totalPct += leg.SizePct
				}
				for i := range p.TakeProfitLegs {
					leg := &p.TakeProfitLegs[i]
					if leg.Triggered || leg.Price <= 0 {
						continue
					}
					crossed := (p.Side == SideBuy && latest.High >= leg.Price) || (p.Side == SideSell && latest.Low <= leg.Price)
					if !crossed {
						continue
					}
					remAfterLegs := 0
					for k := i + 1; k < len(p.TakeProfitLegs); k++ {
						if !p.TakeProfitLegs[k].Triggered {
							remAfterLegs++
						}
					}
					closeQty := math.Min(p.FilledQty, p.Quantity*(leg.SizePct/100.0))
					if remAfterLegs == 0 && totalPct >= 99.9 {
						closeQty = p.FilledQty
					}
					if closeQty <= 1e-12 {
						continue
					}
					res, ok := fillPaper(oppositeSide(p.Side), closeQty, leg.Price, true, true, 0, 0, fmt.Sprintf("Take profit TP%d", i+1))
					if !ok {
						break
					}
					leg.Triggered = true
					p.FilledQty = math.Max(0, p.FilledQty-res.FilledQty)
					p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
					changed = true
					beSuffix := ""
					if p.BreakevenOnTP1 && !p.BreakevenMoved && p.FilledQty > 1e-9 && p.AvgFillPrice > 0 {
						p.StopPrice = p.AvgFillPrice
						p.BreakevenMoved = true
						beSuffix = fmt.Sprintf(" · SL → breakeven %.4f", p.AvgFillPrice)
					}
					if p.FilledQty <= 1e-9 {
						p.UnrealizedPnLUSD = 0
						p.Status = StatusTriggered
						triggered = true
					} else {
						p.UnrealizedPnLUSD = calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
					}
					alert = &tradeAlert{
						severity: "info",
						tone:     "success",
						category: "stop",
						eventKey: "stops",
						sound:    "win",
						venue:    p.Venue,
						symbol:   p.Symbol,
						title:    fmt.Sprintf("Take profit TP%d %s", i+1, p.Symbol),
						body:     fmt.Sprintf("Filled %.6g @ %.4f (PnL $%.2f)%s", res.FilledQty, res.FillPrice, res.RealizedPnLUSD, beSuffix),
					}
				}
			}
			if hitReason != "" {
				res, ok := fillPaper(oppositeSide(p.Side), p.FilledQty, exitPrice, hitReason == "Take profit", true, 0, 0, hitReason)
				if !ok {
					break
				}
				p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
				p.UnrealizedPnLUSD = 0
				p.Status = StatusTriggered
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
					body:     fmt.Sprintf("Closed @ %.4f (PnL $%.2f)", res.FillPrice, res.RealizedPnLUSD),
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
					res, fillOK := fillPaper(oppositeSide(p.Side), p.FilledQty, p.TrailingStopPrice, false, true, 0, 0, "trailing_atr_exit")
					if !fillOK {
						break
					}
					p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
					p.UnrealizedPnLUSD = 0
					p.Status = StatusTriggered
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
						body:     fmt.Sprintf("Exited @ %.4f (PnL $%.2f)", res.FillPrice, res.RealizedPnLUSD),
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
					res, fillOK := fillPaper(oppositeSide(p.Side), p.FilledQty, p.TrailingStopPrice, false, true, 0, 0, "trailing_atr_exit")
					if !fillOK {
						break
					}
					p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
					p.UnrealizedPnLUSD = 0
					p.Status = StatusTriggered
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
						body:     fmt.Sprintf("Short exited @ %.4f (PnL $%.2f)", res.FillPrice, res.RealizedPnLUSD),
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
			// Check buy rungs top-down (closest crossed rung first) and sell rungs bottom-up
			// so both point ticks (Low==High==price) and candle bars trigger crossed rungs cleanly.
			for i := n - 1; i >= 0; i-- {
				if p.GridLevelSides[i] != SideBuy || p.GridLevelFilled[i] {
					continue
				}
				lvl := p.GridLevelPrices[i]
				if latest.Low <= lvl {
					filledIdx = i
					fillSide = SideBuy
					fillPx = lvl
					break
				}
			}
			if filledIdx < 0 {
				for i := 0; i < n; i++ {
					if p.GridLevelSides[i] != SideSell || p.GridLevelFilled[i] {
						continue
					}
					lvl := p.GridLevelPrices[i]
					if latest.High >= lvl {
						filledIdx = i
						fillSide = SideSell
						fillPx = lvl
						break
					}
				}
			}
			if filledIdx >= 0 {
				reduceOnly := false
				if p.Side == SideBuy && fillSide == SideSell && p.FilledQty > 0 {
					reduceOnly = true
				} else if p.Side == SideSell && fillSide == SideBuy && p.FilledQty > 0 {
					reduceOnly = true
				}
				res, ok := fillPaper(fillSide, sliceQty, fillPx, true, reduceOnly, 0, 0, "grid_level")
				if ok {
					p.GridLevelFilled[filledIdx] = true
					p.GridFills++
					if reduceOnly {
						closeQty := math.Min(res.FilledQty, p.FilledQty)
						p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
						p.FilledQty = math.Max(0, p.FilledQty-closeQty)
						if p.FilledQty == 0 {
							p.AvgFillPrice = 0
						}
					} else {
						prevNotional := p.FilledQty * p.AvgFillPrice
						p.FilledQty = math.Min(p.Quantity, p.FilledQty+res.FilledQty)
						if p.FilledQty > 0 {
							p.AvgFillPrice = (prevNotional + res.FilledQty*res.FillPrice) / p.FilledQty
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
						body:     fmt.Sprintf("%.6g @ %.4f", res.FilledQty, res.FillPrice),
					}
					changed = true
					break
				}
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
			if execQty > 0 {
				res, ok := fillPaper(p.Side, execQty, latest.Close, false, p.ReduceOnly, 0, 0, p.Strategy+"_slice")
				if !ok {
					break
				}
				prevNotional := p.FilledQty * p.AvgFillPrice
				p.SlicesFilled++
				if p.SlicesFilled >= p.Slices {
					p.FilledQty = p.Quantity
					p.AvgFillPrice = (prevNotional + res.FilledQty*res.FillPrice) / p.Quantity
					p.Status = StatusCompleted
					completed = true
				} else {
					p.FilledQty += res.FilledQty
					p.AvgFillPrice = (prevNotional + res.FilledQty*res.FillPrice) / p.FilledQty
				}
				p.RealizedPnLUSD = roundUSD(p.RealizedPnLUSD + res.RealizedPnLUSD)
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
					title:    fmt.Sprintf("%s slice %d/%d: %s", strings.ToUpper(p.Strategy), p.SlicesFilled, p.Slices, p.Symbol),
					body:     fmt.Sprintf("%s %.6g @ %.4f", strings.ToUpper(p.Side), res.FilledQty, res.FillPrice),
				}
				changed = true
			}
		} else if p.FilledQty > 0 {
			uPnL := calcUnrealizedPnL(p.Side, p.FilledQty, p.AvgFillPrice, latest.Close)
			if uPnL != p.UnrealizedPnLUSD {
				p.UnrealizedPnLUSD = uPnL
				changed = true
			}
		}
	}

	return p, changed, lossDelta, completed, triggered, alert, closes, fills
}
