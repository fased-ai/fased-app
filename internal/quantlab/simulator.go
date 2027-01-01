package quantlab

import (
	"fmt"
	"math"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
)

type simPosition struct {
	side           string // "long" | "short"
	qty            float64
	initialQty     float64
	entryPrice     float64
	entryTime      int64
	entryBar       int
	entryFee       float64
	fundingPaid    float64
	marginUSD      float64
	stopPrice      float64
	takePrice      float64
	trailingStop   float64
	trailingActive bool
	entries        int
	takenPartial   []bool
	maePct         float64
	mfePct         float64
}

func normalizeSimTimestampSec(t int64) int64 {
	if t > 1_000_000_000_000 {
		return t / 1000
	}
	return t
}

// Simulate runs a strictly causal next-bar-open simulation over candles.
// Signals triggered at bar i enter or exit at bar i+1 Open with adverse slippage, maker/taker fees,
// leverage, pyramiding, partial TPs, funding carry, and conservative liquidation/StopLoss before TakeProfit.
func Simulate(candles []marketdata.Candle, strat fasedscript.StrategySpec, cfg BacktestConfig) (BacktestMetrics, []TradeFill, []EquityPoint) {
	metrics, trades, equityCurve, _ := simulateRaw(candles, strat, cfg)
	if len(trades) > maxSerializedTrades {
		trades = trades[len(trades)-maxSerializedTrades:]
	}
	equityCurve = downsampleEquity(equityCurve, maxSerializedPoints)
	return metrics, trades, equityCurve
}

// simulateRaw runs the identical causal simulation without serial truncation, also returning
// exact per-trade equity return fractions (netPnL / equityBefore) for Monte Carlo resampling.
func simulateRaw(candles []marketdata.Candle, strat fasedscript.StrategySpec, cfg BacktestConfig) (BacktestMetrics, []TradeFill, []EquityPoint, []float64) {
	n := len(candles)
	if n < 2 {
		return BacktestMetrics{FinalEquity: cfg.InitialCapital}, nil, nil, nil
	}

	slipRate := cfg.SlippageBps / 10000.0
	takerBps := cfg.FeeBps
	if cfg.TakerFeeBps > 0 || cfg.takerFeeBpsSet {
		takerBps = cfg.TakerFeeBps
	}
	makerBps := cfg.FeeBps
	if cfg.MakerFeeBps > 0 || cfg.makerFeeBpsSet {
		makerBps = cfg.MakerFeeBps
	}
	takerRate := takerBps / 10000.0
	makerRate := makerBps / 10000.0
	fundingRate8h := cfg.FundingBps8h / 10000.0
	if marketdata.IsPaperSpot(cfg.Venue, cfg.Symbol) {
		fundingRate8h = 0
	}
	hourlyFunding := marketdata.HourlyPaperFunding(cfg.Venue)

	leverage := strat.Leverage
	if cfg.Leverage > 0 {
		leverage = cfg.Leverage
	}
	if leverage < 1 {
		leverage = 1
	} else if leverage > 50 {
		leverage = 50
	}

	pyramiding := strat.Pyramiding
	if cfg.Pyramiding > 0 {
		pyramiding = cfg.Pyramiding
	}
	if pyramiding < 1 {
		pyramiding = 1
	} else if pyramiding > 10 {
		pyramiding = 10
	}

	sizeFrac := strat.SizePct / 100.0
	if sizeFrac <= 0 || sizeFrac > 1 {
		sizeFrac = 1.0
	}

	var atrSeries []float64
	if strat.TrailingAtrMult > 0 {
		atrSeries = fasedscript.ATR(candles, 14)
	}

	equity := cfg.InitialCapital
	peakEquity := equity
	maxDD := 0.0
	totalFees := 0.0
	totalFunding := 0.0

	var pos *simPosition
	var trades []TradeFill
	var tradeEqReturns []float64
	equityCurve := make([]EquityPoint, 0, n)
	barReturns := make([]float64, 0, n)
	prevEq := equity

	updateExcursion := func(p *simPosition, lowPx, highPx float64) {
		if p == nil || p.entryPrice <= 0 {
			return
		}
		var adv, fav float64
		if p.side == "long" {
			adv = ((lowPx - p.entryPrice) / p.entryPrice) * 100.0
			fav = ((highPx - p.entryPrice) / p.entryPrice) * 100.0
		} else {
			adv = ((p.entryPrice - highPx) / p.entryPrice) * 100.0
			fav = ((p.entryPrice - lowPx) / p.entryPrice) * 100.0
		}
		if adv < p.maePct {
			p.maePct = adv
		}
		if fav > p.mfePct {
			p.mfePct = fav
		}
	}

	configureTargets := func(p *simPosition, causalATR float64) {
		if strat.StopLossPct > 0 {
			if p.side == "long" {
				p.stopPrice = p.entryPrice * (1.0 - strat.StopLossPct/100.0)
			} else {
				p.stopPrice = p.entryPrice * (1.0 + strat.StopLossPct/100.0)
			}
		}
		if strat.TakeProfitPct > 0 {
			if p.side == "long" {
				p.takePrice = p.entryPrice * (1.0 + strat.TakeProfitPct/100.0)
			} else {
				p.takePrice = p.entryPrice * (1.0 - strat.TakeProfitPct/100.0)
			}
		}
		if strat.TrailingAtrMult > 0 && !math.IsNaN(causalATR) && causalATR > 0 {
			p.trailingActive = true
			if p.side == "long" {
				p.trailingStop = p.entryPrice - strat.TrailingAtrMult*causalATR
			} else {
				p.trailingStop = p.entryPrice + strat.TrailingAtrMult*causalATR
			}
		}
	}

	closePortion := func(closeQty float64, exitPx float64, exitTime int64, barIdx int, reason string, isMaker bool, legIdx int) {
		if pos == nil || exitPx <= 0 || closeQty <= 0 {
			return
		}
		if closeQty > pos.qty {
			closeQty = pos.qty
		}
		frac := closeQty / pos.qty
		adjExit := exitPx
		if !isMaker {
			if pos.side == "long" {
				adjExit = exitPx * (1.0 - slipRate)
			} else {
				adjExit = exitPx * (1.0 + slipRate)
			}
		}
		if adjExit <= 0 {
			adjExit = exitPx
		}
		exitFeeRate := takerRate
		if isMaker {
			exitFeeRate = makerRate
		}
		exitNotional := closeQty * adjExit
		exitFee := exitNotional * exitFeeRate
		var grossPnL float64
		if pos.side == "long" {
			grossPnL = (adjExit - pos.entryPrice) * closeQty
		} else {
			grossPnL = (pos.entryPrice - adjExit) * closeQty
		}
		allocEntryFee := pos.entryFee * frac
		allocFunding := pos.fundingPaid * frac
		netPnL := grossPnL - allocEntryFee - exitFee - allocFunding
		equityBeforeTrade := equity + allocEntryFee + allocFunding
		if equityBeforeTrade > 1e-6 {
			eqRet := netPnL / equityBeforeTrade
			if eqRet < -0.9999 {
				eqRet = -0.9999
			}
			tradeEqReturns = append(tradeEqReturns, eqRet)
		}
		equity += grossPnL - exitFee
		if equity < 0 {
			equity = 0
		}
		totalFees += exitFee

		entryNotional := closeQty * pos.entryPrice
		pnlPct := 0.0
		if entryNotional > 0 {
			pnlPct = (netPnL / entryNotional) * 100.0
		}
		held := barIdx - pos.entryBar + 1
		if held < 1 {
			held = 1
		}
		trades = append(trades, TradeFill{
			Side:        pos.side,
			EntryTime:   pos.entryTime,
			ExitTime:    exitTime,
			EntryPrice:  roundPrice(pos.entryPrice),
			ExitPrice:   roundPrice(adjExit),
			Qty:         round6(closeQty),
			NotionalUSD: round4(entryNotional),
			PnLPct:      round4(pnlPct),
			PnLUSD:      round4(netPnL),
			FeeUSD:      round4(allocEntryFee + exitFee),
			FundingUSD:  round4(allocFunding),
			MAEPct:      round4(pos.maePct),
			MFEPct:      round4(pos.mfePct),
			BarsHeld:    held,
			LegIndex:    legIdx,
			ExitReason:  reason,
		})

		pos.qty -= closeQty
		pos.entryFee -= allocEntryFee
		pos.fundingPaid -= allocFunding
		pos.marginUSD *= (1.0 - frac)
		if pos.qty <= 1e-12 || frac >= 0.999999 {
			pos = nil
		}
	}

	openOrScalePos := func(side string, openPx float64, entryTime int64, barIdx int, causalATR float64) {
		if openPx <= 0 || equity <= 1.0 {
			return
		}
		adjEntry := openPx * (1.0 + slipRate)
		if side == "short" {
			adjEntry = openPx * (1.0 - slipRate)
		}
		if adjEntry <= 0 {
			return
		}
		maxBuyingPower := equity * sizeFrac * leverage
		sliceNotional := maxBuyingPower / float64(pyramiding)
		if pos != nil {
			if pos.side != side || pos.entries >= pyramiding {
				return
			}
			curNotional := pos.qty * adjEntry
			if curNotional >= maxBuyingPower*0.999 {
				return
			}
			if curNotional+sliceNotional > maxBuyingPower {
				sliceNotional = maxBuyingPower - curNotional
			}
			if sliceNotional <= 1.0 {
				return
			}
		}
		entryFee := sliceNotional * takerRate
		if equity <= entryFee {
			return
		}
		equity -= entryFee
		totalFees += entryFee
		addQty := sliceNotional / adjEntry
		addMargin := sliceNotional / leverage

		if pos == nil {
			p := &simPosition{
				side:         side,
				qty:          addQty,
				initialQty:   addQty,
				entryPrice:   adjEntry,
				entryTime:    entryTime,
				entryBar:     barIdx,
				entryFee:     entryFee,
				marginUSD:    addMargin,
				entries:      1,
				takenPartial: make([]bool, len(strat.PartialTPs)),
			}
			configureTargets(p, causalATR)
			pos = p
			return
		}

		// Pyramid scale-in: weighted average entry price + refreshed stops/TPs.
		totalQty := pos.qty + addQty
		pos.entryPrice = (pos.entryPrice*pos.qty + adjEntry*addQty) / totalQty
		pos.qty = totalQty
		pos.initialQty += addQty
		pos.entryFee += entryFee
		pos.marginUSD += addMargin
		pos.entries++
		configureTargets(pos, causalATR)
	}

	flagAt := func(arr []bool, idx int) bool {
		return idx >= 0 && idx < len(arr) && arr[idx]
	}

	for i := 0; i < n; i++ {
		c := candles[i]

		// Apply 8h-scaled perpetual funding carry while position stays open across bar transitions.
		if i > 0 && pos != nil && fundingRate8h != 0 {
			prev, next := normalizeSimTimestampSec(candles[i-1].Time), normalizeSimTimestampSec(c.Time)
			dtSec := next - prev
			// Match Paper: a position opened at the boundary participates only
			// in later settlements. Exit signals execute after settlement.
			if hourlyFunding {
				dtSec = (next/3600 - prev/3600) * 3600
			}
			if dtSec > 0 && pos.entryBar < i {
				// Carry settles before the next open. Its close is still unknown.
				barNotional := pos.qty * candles[i-1].Close
				signedFunding := barNotional * fundingRate8h * (float64(dtSec) / 28800.0)
				if pos.side == "short" {
					signedFunding = -signedFunding
				}
				equity -= signedFunding
				pos.fundingPaid += signedFunding
				totalFunding += signedFunding
				if equity < 0 {
					equity = 0
				}
			}
		}

		// 1. Apply signal scheduled at bar i-1 on bar i Open (strict next-bar open).
		if i > 0 {
			sigIdx := i - 1
			causalATR := math.NaN()
			if len(atrSeries) == n && !math.IsNaN(atrSeries[sigIdx]) {
				causalATR = atrSeries[sigIdx]
			}

			wantLong := flagAt(strat.Long, sigIdx)
			wantExitLong := flagAt(strat.ExitLong, sigIdx)
			wantShort := flagAt(strat.Short, sigIdx)
			wantExitShort := flagAt(strat.ExitShort, sigIdx)

			if pos != nil && pos.side == "long" && (wantExitLong || wantShort) {
				closePortion(pos.qty, c.Open, c.Time, i, "signal", false, 0)
			} else if pos != nil && pos.side == "short" && (wantExitShort || wantLong) {
				closePortion(pos.qty, c.Open, c.Time, i, "signal", false, 0)
			}

			if c.Open > 0 {
				if wantLong && !wantShort {
					openOrScalePos("long", c.Open, c.Time, i, causalATR)
				} else if wantShort && !wantLong {
					openOrScalePos("short", c.Open, c.Time, i, causalATR)
				}
			}
		}

		// 2. Conservative intrabar risk check: Liquidation -> SL / Trailing Stop -> Partial TPs -> Take Profit.
		if pos != nil {
			updateExcursion(pos, c.Low, c.High)

			// 2a. Leveraged maintenance liquidation check before SL/TP.
			if leverage > 1 && pos.marginUSD > 0 {
				var worstPnL float64
				if pos.side == "long" {
					worstPnL = (c.Low - pos.entryPrice) * pos.qty
				} else {
					worstPnL = (pos.entryPrice - c.High) * pos.qty
				}
				if worstPnL <= -pos.marginUSD*0.95 {
					liqDrop := (pos.marginUSD * 0.95) / pos.qty
					liqPx := c.Low
					if pos.side == "long" {
						liqPx = math.Max(c.Low, math.Min(c.Open, pos.entryPrice-liqDrop))
					} else {
						liqPx = math.Min(c.High, math.Max(c.Open, pos.entryPrice+liqDrop))
					}
					closePortion(pos.qty, liqPx, c.Time, i, "liquidation", false, 0)
				}
			}
		}

		if pos != nil {
			if pos.side == "long" {
				effectiveStop := pos.stopPrice
				if pos.trailingActive && pos.trailingStop > effectiveStop {
					effectiveStop = pos.trailingStop
				}
				if effectiveStop > 0 && c.Low <= effectiveStop {
					reason := "stop_loss"
					if pos.trailingActive && effectiveStop == pos.trailingStop && pos.trailingStop > pos.stopPrice {
						reason = "trailing_stop"
					}
					closePortion(pos.qty, math.Min(c.Open, effectiveStop), c.Time, i, reason, false, 0)
				} else {
					for k, ptp := range strat.PartialTPs {
						if pos == nil || k >= len(pos.takenPartial) || pos.takenPartial[k] {
							continue
						}
						targetPx := pos.entryPrice * (1.0 + ptp.Pct/100.0)
						if c.High >= targetPx {
							pos.takenPartial[k] = true
							legQty := pos.initialQty * (ptp.QtyPct / 100.0)
							if legQty > pos.qty {
								legQty = pos.qty
							}
							closePortion(legQty, math.Max(c.Open, targetPx), c.Time, i, fmt.Sprintf("partial_tp_%d", k+1), true, k+1)
						}
					}
					if pos != nil && pos.takePrice > 0 && c.High >= pos.takePrice {
						closePortion(pos.qty, math.Max(c.Open, pos.takePrice), c.Time, i, "take_profit", true, 0)
					} else if pos != nil && pos.trailingActive && len(atrSeries) == n && !math.IsNaN(atrSeries[i]) && atrSeries[i] > 0 {
						candStop := c.Close - strat.TrailingAtrMult*atrSeries[i]
						if candStop > pos.trailingStop {
							pos.trailingStop = candStop
						}
					}
				}
			} else {
				effectiveStop := pos.stopPrice
				if pos.trailingActive && (effectiveStop == 0 || pos.trailingStop < effectiveStop) {
					effectiveStop = pos.trailingStop
				}
				if effectiveStop > 0 && c.High >= effectiveStop {
					reason := "stop_loss"
					if pos.trailingActive && (pos.stopPrice == 0 || effectiveStop == pos.trailingStop && pos.trailingStop < pos.stopPrice) {
						reason = "trailing_stop"
					}
					closePortion(pos.qty, math.Max(c.Open, effectiveStop), c.Time, i, reason, false, 0)
				} else {
					for k, ptp := range strat.PartialTPs {
						if pos == nil || k >= len(pos.takenPartial) || pos.takenPartial[k] {
							continue
						}
						targetPx := pos.entryPrice * (1.0 - ptp.Pct/100.0)
						if targetPx > 0 && c.Low <= targetPx {
							pos.takenPartial[k] = true
							legQty := pos.initialQty * (ptp.QtyPct / 100.0)
							if legQty > pos.qty {
								legQty = pos.qty
							}
							closePortion(legQty, math.Min(c.Open, targetPx), c.Time, i, fmt.Sprintf("partial_tp_%d", k+1), true, k+1)
						}
					}
					if pos != nil && pos.takePrice > 0 && c.Low <= pos.takePrice {
						closePortion(pos.qty, math.Min(c.Open, pos.takePrice), c.Time, i, "take_profit", true, 0)
					} else if pos != nil && pos.trailingActive && len(atrSeries) == n && !math.IsNaN(atrSeries[i]) && atrSeries[i] > 0 {
						candStop := c.Close + strat.TrailingAtrMult*atrSeries[i]
						if pos.trailingStop == 0 || candStop < pos.trailingStop {
							pos.trailingStop = candStop
						}
					}
				}
			}
		}

		// Close any open position on final bar close so total equity is realized cleanly.
		if i == n-1 && pos != nil {
			closePortion(pos.qty, c.Close, c.Time, i, "eod", false, 0)
		}

		// Mark-to-market equity.
		markEq := equity
		if pos != nil {
			if pos.side == "long" {
				markEq += (c.Close - pos.entryPrice) * pos.qty
			} else {
				markEq += (pos.entryPrice - c.Close) * pos.qty
			}
			if markEq < 0 {
				markEq = 0
			}
		}
		if markEq > peakEquity {
			peakEquity = markEq
		}
		dd := 0.0
		if peakEquity > 0 {
			dd = ((peakEquity - markEq) / peakEquity) * 100.0
		}
		if dd > maxDD {
			maxDD = dd
		}
		if i > 0 && prevEq > 0 {
			barReturns = append(barReturns, (markEq-prevEq)/prevEq)
		}
		prevEq = markEq
		equityCurve = append(equityCurve, EquityPoint{
			Time:        c.Time,
			Equity:      round4(markEq),
			DrawdownPct: round4(dd),
		})
	}

	metrics := computeMetrics(cfg, equity, totalFees, totalFunding, maxDD, trades, barReturns)
	return metrics, trades, equityCurve, tradeEqReturns
}

func computeMetrics(cfg BacktestConfig, finalEq, totalFees, totalFunding, maxDD float64, trades []TradeFill, barReturns []float64) BacktestMetrics {
	totalRet := 0.0
	if cfg.InitialCapital > 0 {
		totalRet = ((finalEq - cfg.InitialCapital) / cfg.InitialCapital) * 100.0
	}

	var grossProfit, grossLoss, sumTradePct, sumNetUSD, sumMAE, sumMFE float64
	wins := 0
	longs := 0
	shorts := 0
	liqs := 0
	curLossStreak := 0
	maxLossStreak := 0
	for _, tr := range trades {
		sumTradePct += tr.PnLPct
		sumNetUSD += tr.PnLUSD
		sumMAE += tr.MAEPct
		sumMFE += tr.MFEPct
		if tr.Side == "long" {
			longs++
		} else if tr.Side == "short" {
			shorts++
		}
		if tr.ExitReason == "liquidation" {
			liqs++
		}
		if tr.PnLUSD > 0 {
			wins++
			grossProfit += tr.PnLUSD
			curLossStreak = 0
		} else {
			grossLoss += -tr.PnLUSD
			curLossStreak++
			if curLossStreak > maxLossStreak {
				maxLossStreak = curLossStreak
			}
		}
	}

	winRate := 0.0
	avgTrade := 0.0
	expectancy := 0.0
	avgMAE := 0.0
	avgMFE := 0.0
	if len(trades) > 0 {
		winRate = (float64(wins) / float64(len(trades))) * 100.0
		avgTrade = sumTradePct / float64(len(trades))
		expectancy = sumNetUSD / float64(len(trades))
		avgMAE = sumMAE / float64(len(trades))
		avgMFE = sumMFE / float64(len(trades))
	}

	pf := 0.0
	if grossLoss > 0 {
		pf = grossProfit / grossLoss
	} else if grossProfit > 0 {
		pf = 99.0
	}

	sharpe := computeSharpe(barReturns, cfg.Interval)
	return BacktestMetrics{
		TotalReturnPct:       round4(totalRet),
		AnnualizedSharpe:     round4(sharpe),
		ProfitFactor:         round4(pf),
		WinRatePct:           round4(winRate),
		MaxDrawdownPct:       round4(maxDD),
		TradeCount:           len(trades),
		AvgTradePct:          round4(avgTrade),
		TotalFeesUSD:         round4(totalFees),
		TotalFundingUSD:      round4(totalFunding),
		FinalEquity:          round4(finalEq),
		ExpectancyUSD:        round4(expectancy),
		AvgMAEPct:            round4(avgMAE),
		AvgMFEPct:            round4(avgMFE),
		MaxConsecutiveLosses: maxLossStreak,
		LongTrades:           longs,
		ShortTrades:          shorts,
		Liquidations:         liqs,
	}
}

func computeSharpe(rets []float64, interval string) float64 {
	if len(rets) < 4 {
		return 0
	}
	var sum float64
	for _, r := range rets {
		sum += r
	}
	mean := sum / float64(len(rets))
	var sq float64
	for _, r := range rets {
		d := r - mean
		sq += d * d
	}
	std := math.Sqrt(sq / float64(len(rets)-1))
	if std <= 1e-12 {
		return 0
	}
	barsPerYear := 8760.0
	if sec, ok := fasedscript.IntervalSeconds(interval); ok && sec > 0 {
		barsPerYear = 31536000.0 / float64(sec)
	}
	return (mean / std) * math.Sqrt(barsPerYear)
}

func downsampleEquity(curve []EquityPoint, maxPts int) []EquityPoint {
	if len(curve) <= maxPts || maxPts < 2 {
		return curve
	}
	out := make([]EquityPoint, 0, maxPts)
	step := float64(len(curve)-1) / float64(maxPts-1)
	for i := 0; i < maxPts; i++ {
		idx := int(math.Round(float64(i) * step))
		if idx >= len(curve) {
			idx = len(curve) - 1
		}
		out = append(out, curve[idx])
	}
	return out
}

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}

func round6(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*1000000) / 1000000
}

func roundPrice(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v == 0 {
		return 0
	}
	av := math.Abs(v)
	if av >= 1 {
		return round6(v)
	}
	exp := int(math.Floor(math.Log10(av)))
	scale := math.Pow10(5 - exp)
	return math.Round(v*scale) / scale
}
