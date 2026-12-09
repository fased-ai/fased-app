package fasedscript

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func nanSlice(n int) []float64 {
	out := make([]float64, n)
	nan := math.NaN()
	for i := range out {
		out[i] = nan
	}
	return out
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// SMA computes strictly causal Simple Moving Average (first period-1 valid bars are NaN).
func SMA(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	var sum float64
	nanCount := 0
	for i := 0; i < n; i++ {
		if isFinite(src[i]) {
			sum += src[i]
		} else {
			nanCount++
		}
		if i >= period {
			old := src[i-period]
			if isFinite(old) {
				sum -= old
			} else {
				nanCount--
			}
		}
		if i >= period-1 && nanCount == 0 {
			out[i] = sum / float64(period)
		}
	}
	return out
}

// EMA computes strictly causal Exponential Moving Average seeded by first valid SMA.
func EMA(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	k := 2.0 / float64(period+1)
	var sum float64
	validRun := 0
	seeded := false
	ema := math.NaN()

	for i := 0; i < n; i++ {
		v := src[i]
		if !isFinite(v) {
			sum = 0
			validRun = 0
			seeded = false
			continue
		}
		if !seeded {
			sum += v
			validRun++
			if validRun == period {
				ema = sum / float64(period)
				out[i] = ema
				seeded = true
			}
			continue
		}
		ema = v*k + ema*(1-k)
		out[i] = ema
	}
	return out
}

// RMA computes Wilder's Running Moving Average (alpha = 1 / period).
func RMA(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	alpha := 1.0 / float64(period)
	var sum float64
	validRun := 0
	seeded := false
	rma := math.NaN()
	for i := 0; i < n; i++ {
		v := src[i]
		if !isFinite(v) {
			sum = 0
			validRun = 0
			seeded = false
			continue
		}
		if !seeded {
			sum += v
			validRun++
			if validRun == period {
				rma = sum / float64(period)
				out[i] = rma
				seeded = true
			}
			continue
		}
		rma = alpha*v + (1-alpha)*rma
		out[i] = rma
	}
	return out
}

// WMA computes Weighted Moving Average linearly weighted from 1..period.
func WMA(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	denom := float64(period*(period+1)) / 2.0
	for i := period - 1; i < n; i++ {
		var num float64
		valid := true
		for j := 0; j < period; j++ {
			v := src[i-period+1+j]
			if !isFinite(v) {
				valid = false
				break
			}
			num += v * float64(j+1)
		}
		if valid {
			out[i] = num / denom
		}
	}
	return out
}

// RSI computes strictly causal Wilder 0..100 Relative Strength Index.
func RSI(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n <= period {
		return out
	}
	gains := make([]float64, n)
	losses := make([]float64, n)
	gains[0] = math.NaN()
	losses[0] = math.NaN()
	for i := 1; i < n; i++ {
		if !isFinite(src[i]) || !isFinite(src[i-1]) {
			gains[i] = math.NaN()
			losses[i] = math.NaN()
			continue
		}
		d := src[i] - src[i-1]
		if d >= 0 {
			gains[i] = d
		} else {
			losses[i] = -d
		}
	}
	avgG := RMA(gains[1:], period)
	avgL := RMA(losses[1:], period)
	for i := 1; i < n; i++ {
		g := avgG[i-1]
		l := avgL[i-1]
		if !isFinite(g) || !isFinite(l) {
			continue
		}
		if l == 0 {
			if g == 0 {
				out[i] = 50
			} else {
				out[i] = 100
			}
			continue
		}
		rs := g / l
		out[i] = 100 - (100 / (1 + rs))
	}
	return out
}

// TrueRange computes per-bar causal true range across OHLC candles.
func TrueRange(candles []marketdata.Candle) []float64 {
	n := len(candles)
	out := nanSlice(n)
	if n == 0 {
		return out
	}
	out[0] = candles[0].High - candles[0].Low
	for i := 1; i < n; i++ {
		hl := candles[i].High - candles[i].Low
		hc := math.Abs(candles[i].High - candles[i-1].Close)
		lc := math.Abs(candles[i].Low - candles[i-1].Close)
		out[i] = math.Max(hl, math.Max(hc, lc))
	}
	return out
}

// ATR computes strictly causal Wilder Average True Range.
func ATR(candles []marketdata.Candle, period int) []float64 {
	return RMA(TrueRange(candles), period)
}

// VWAP computes session-anchored typical-price volume-weighted average price over candles,
// resetting cumulative sums on UTC day boundaries when timestamps are available.
func VWAP(candles []marketdata.Candle) []float64 {
	n := len(candles)
	out := nanSlice(n)
	var pvSum, volSum float64
	normDay := func(ts int64) int64 {
		if ts > 1_000_000_000_000 {
			ts /= 1000
		}
		return ts / 86400
	}
	var prevDay int64
	for i, c := range candles {
		if c.Time > 0 {
			day := normDay(c.Time)
			if i > 0 && candles[i-1].Time > 0 && day != prevDay {
				pvSum = 0
				volSum = 0
			}
			prevDay = day
		}
		typ := (c.High + c.Low + c.Close) / 3.0
		v := math.Max(0, c.Volume)
		pvSum += typ * v
		volSum += v
		if volSum > 0 {
			out[i] = pvSum / volSum
		} else {
			out[i] = typ
		}
	}
	return out
}

// StdDev computes strictly causal rolling population standard deviation.
func StdDev(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	basis := SMA(src, period)
	for i := period - 1; i < n; i++ {
		mean := basis[i]
		if !isFinite(mean) {
			continue
		}
		var sumSq float64
		valid := true
		for j := i - period + 1; j <= i; j++ {
			if !isFinite(src[j]) {
				valid = false
				break
			}
			diff := src[j] - mean
			sumSq += diff * diff
		}
		if valid {
			out[i] = math.Sqrt(sumSq / float64(period))
		}
	}
	return out
}

// BBUpper computes Bollinger upper band (SMA(period) + mult*StdDev(period)).
func BBUpper(src []float64, period int, mult float64) []float64 {
	basis := SMA(src, period)
	sd := StdDev(src, period)
	out := nanSlice(len(src))
	for i := range out {
		if isFinite(basis[i]) && isFinite(sd[i]) {
			out[i] = basis[i] + mult*sd[i]
		}
	}
	return out
}

// BBLower computes Bollinger lower band (SMA(period) - mult*StdDev(period)).
func BBLower(src []float64, period int, mult float64) []float64 {
	basis := SMA(src, period)
	sd := StdDev(src, period)
	out := nanSlice(len(src))
	for i := range out {
		if isFinite(basis[i]) && isFinite(sd[i]) {
			out[i] = basis[i] - mult*sd[i]
		}
	}
	return out
}

// MACD computes strictly causal MACD line, signal line, and histogram.
func MACD(src []float64, fastPeriod, slowPeriod, signalPeriod int) (line, sig, hist []float64) {
	n := len(src)
	fast := EMA(src, fastPeriod)
	slow := EMA(src, slowPeriod)
	line = nanSlice(n)
	for i := 0; i < n; i++ {
		if isFinite(fast[i]) && isFinite(slow[i]) {
			line[i] = fast[i] - slow[i]
		}
	}
	sig = EMA(line, signalPeriod)
	hist = nanSlice(n)
	for i := 0; i < n; i++ {
		if isFinite(line[i]) && isFinite(sig[i]) {
			hist[i] = line[i] - sig[i]
		}
	}
	return line, sig, hist
}

// Highest computes rolling causal maximum over the last period bars.
func Highest(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	for i := period - 1; i < n; i++ {
		maxVal := math.Inf(-1)
		valid := true
		for j := i - period + 1; j <= i; j++ {
			if !isFinite(src[j]) {
				valid = false
				break
			}
			if src[j] > maxVal {
				maxVal = src[j]
			}
		}
		if valid {
			out[i] = maxVal
		}
	}
	return out
}

// Lowest computes rolling causal minimum over the last period bars.
func Lowest(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	for i := period - 1; i < n; i++ {
		minVal := math.Inf(1)
		valid := true
		for j := i - period + 1; j <= i; j++ {
			if !isFinite(src[j]) {
				valid = false
				break
			}
			if src[j] < minVal {
				minVal = src[j]
			}
		}
		if valid {
			out[i] = minVal
		}
	}
	return out
}

// ROC computes causal percentage Rate of Change over period bars.
func ROC(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 1 || n <= period {
		return out
	}
	for i := period; i < n; i++ {
		prev := src[i-period]
		if isFinite(src[i]) && isFinite(prev) && prev != 0 {
			out[i] = ((src[i] - prev) / prev) * 100.0
		}
	}
	return out
}

// Shift shifts src forward by lag >= 0 historical bars (e.g., lag=1 reads i-1).
// Negative lag is explicitly rejected to eliminate look-ahead bias.
func Shift(src []float64, lag int) ([]float64, error) {
	if lag < 0 {
		return nil, errors.New("negative shift lag rejected (look-ahead bias forbidden)")
	}
	n := len(src)
	out := nanSlice(n)
	if lag >= n {
		return out, nil
	}
	copy(out[lag:], src[:n-lag])
	return out, nil
}

// ZScore computes rolling causal z-score `(src - SMA) / StdDev`.
func ZScore(src []float64, period int) []float64 {
	mean := SMA(src, period)
	sd := StdDev(src, period)
	out := nanSlice(len(src))
	for i := range out {
		if isFinite(src[i]) && isFinite(mean[i]) && isFinite(sd[i]) && sd[i] > 0 {
			out[i] = (src[i] - mean[i]) / sd[i]
		}
	}
	return out
}

// Crossover returns true at bar i iff a[i-1] <= b[i-1] && a[i] > b[i].
func Crossover(a, b []float64) []bool {
	n := minInt(len(a), len(b))
	out := make([]bool, n)
	for i := 1; i < n; i++ {
		if isFinite(a[i-1]) && isFinite(b[i-1]) && isFinite(a[i]) && isFinite(b[i]) {
			out[i] = a[i-1] <= b[i-1] && a[i] > b[i]
		}
	}
	return out
}

// Crossunder returns true at bar i iff a[i-1] >= b[i-1] && a[i] < b[i].
func Crossunder(a, b []float64) []bool {
	n := minInt(len(a), len(b))
	out := make([]bool, n)
	for i := 1; i < n; i++ {
		if isFinite(a[i-1]) && isFinite(b[i-1]) && isFinite(a[i]) && isFinite(b[i]) {
			out[i] = a[i-1] >= b[i-1] && a[i] < b[i]
		}
	}
	return out
}

// Rising returns true when src strictly rises over lookback consecutive bars.
func Rising(src []float64, lookback int) []bool {
	n := len(src)
	out := make([]bool, n)
	if lookback < 1 {
		lookback = 1
	}
	for i := lookback; i < n; i++ {
		ok := true
		for j := i - lookback + 1; j <= i; j++ {
			if !isFinite(src[j]) || !isFinite(src[j-1]) || src[j] <= src[j-1] {
				ok = false
				break
			}
		}
		out[i] = ok
	}
	return out
}

// Falling returns true when src strictly falls over lookback consecutive bars.
func Falling(src []float64, lookback int) []bool {
	n := len(src)
	out := make([]bool, n)
	if lookback < 1 {
		lookback = 1
	}
	for i := lookback; i < n; i++ {
		ok := true
		for j := i - lookback + 1; j <= i; j++ {
			if !isFinite(src[j]) || !isFinite(src[j-1]) || src[j] >= src[j-1] {
				ok = false
				break
			}
		}
		out[i] = ok
	}
	return out
}

// NZ replaces non-finite values with fallback.
func NZ(src []float64, fallback float64) []float64 {
	out := make([]float64, len(src))
	for i, v := range src {
		if isFinite(v) {
			out[i] = v
		} else {
			out[i] = fallback
		}
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// DEMA computes Double Exponential Moving Average: 2*EMA(src, p) - EMA(EMA(src, p), p).
func DEMA(src []float64, period int) []float64 {
	e1 := EMA(src, period)
	e2 := EMA(e1, period)
	out := nanSlice(len(src))
	for i := range out {
		if isFinite(e1[i]) && isFinite(e2[i]) {
			out[i] = 2*e1[i] - e2[i]
		}
	}
	return out
}

// TEMA computes Triple Exponential Moving Average: 3*e1 - 3*e2 + e3.
func TEMA(src []float64, period int) []float64 {
	e1 := EMA(src, period)
	e2 := EMA(e1, period)
	e3 := EMA(e2, period)
	out := nanSlice(len(src))
	for i := range out {
		if isFinite(e1[i]) && isFinite(e2[i]) && isFinite(e3[i]) {
			out[i] = 3*e1[i] - 3*e2[i] + e3[i]
		}
	}
	return out
}

// HMA computes Hull Moving Average: WMA(2*WMA(src, p/2) - WMA(src, p), round(sqrt(p))).
func HMA(src []float64, period int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if period < 2 || n < period {
		return out
	}
	halfPeriod := period / 2
	if halfPeriod < 1 {
		halfPeriod = 1
	}
	sqrtPeriod := int(math.Round(math.Sqrt(float64(period))))
	if sqrtPeriod < 1 {
		sqrtPeriod = 1
	}
	wHalf := WMA(src, halfPeriod)
	wFull := WMA(src, period)
	raw := nanSlice(n)
	for i := 0; i < n; i++ {
		if isFinite(wHalf[i]) && isFinite(wFull[i]) {
			raw[i] = 2*wHalf[i] - wFull[i]
		}
	}
	return WMA(raw, sqrtPeriod)
}

// VWMA computes causal Volume-Weighted Moving Average over period bars.
func VWMA(src []float64, candles []marketdata.Candle, period int) []float64 {
	n := minInt(len(src), len(candles))
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	for i := period - 1; i < n; i++ {
		var pv, vSum float64
		valid := true
		for j := i - period + 1; j <= i; j++ {
			if !isFinite(src[j]) {
				valid = false
				break
			}
			v := math.Max(0, candles[j].Volume)
			pv += src[j] * v
			vSum += v
		}
		if valid && vSum > 0 {
			out[i] = pv / vSum
		} else if valid {
			// Fallback to equal weight when volume is zero across window.
			var sum float64
			for j := i - period + 1; j <= i; j++ {
				sum += src[j]
			}
			out[i] = sum / float64(period)
		}
	}
	return out
}

// Supertrend computes strictly causal ATR-based Supertrend trailing line.
func Supertrend(candles []marketdata.Candle, period int, mult float64) []float64 {
	n := len(candles)
	out := nanSlice(n)
	if period < 1 || n < period || mult <= 0 {
		return out
	}
	atr := ATR(candles, period)
	finalUpper := make([]float64, n)
	finalLower := make([]float64, n)
	dir := 1 // 1 = uptrend (lower band active), -1 = downtrend (upper band active)
	seeded := false
	for i := 0; i < n; i++ {
		if !isFinite(atr[i]) {
			continue
		}
		hl2 := (candles[i].High + candles[i].Low) / 2.0
		basicUpper := hl2 + mult*atr[i]
		basicLower := hl2 - mult*atr[i]
		if !seeded {
			finalUpper[i] = basicUpper
			finalLower[i] = basicLower
			if candles[i].Close < hl2 {
				dir = -1
			} else {
				dir = 1
			}
			seeded = true
		} else {
			prevUpper := finalUpper[i-1]
			prevLower := finalLower[i-1]
			if basicUpper < prevUpper || candles[i-1].Close > prevUpper {
				finalUpper[i] = basicUpper
			} else {
				finalUpper[i] = prevUpper
			}
			if basicLower > prevLower || candles[i-1].Close < prevLower {
				finalLower[i] = basicLower
			} else {
				finalLower[i] = prevLower
			}
			if dir == 1 && candles[i].Close < finalLower[i] {
				dir = -1
			} else if dir == -1 && candles[i].Close > finalUpper[i] {
				dir = 1
			}
		}
		if dir == 1 {
			out[i] = finalLower[i]
		} else {
			out[i] = finalUpper[i]
		}
	}
	return out
}

// ADX computes strictly causal Wilder Average Directional Index (0..100).
func ADX(candles []marketdata.Candle, period int) []float64 {
	n := len(candles)
	out := nanSlice(n)
	if period < 1 || n < period*2 {
		return out
	}
	plusDM := nanSlice(n)
	minusDM := nanSlice(n)
	tr := TrueRange(candles)
	for i := 1; i < n; i++ {
		upMove := candles[i].High - candles[i-1].High
		downMove := candles[i-1].Low - candles[i].Low
		if upMove > downMove && upMove > 0 {
			plusDM[i] = upMove
		} else {
			plusDM[i] = 0
		}
		if downMove > upMove && downMove > 0 {
			minusDM[i] = downMove
		} else {
			minusDM[i] = 0
		}
	}
	smoothTR := RMA(tr, period)
	smoothPlus := RMA(plusDM[1:], period)
	smoothMinus := RMA(minusDM[1:], period)
	dx := nanSlice(n)
	for i := 1; i < n; i++ {
		t := smoothTR[i]
		p := smoothPlus[i-1]
		m := smoothMinus[i-1]
		if !isFinite(t) || !isFinite(p) || !isFinite(m) || t <= 0 {
			continue
		}
		pDI := 100.0 * (p / t)
		mDI := 100.0 * (m / t)
		sum := pDI + mDI
		if sum == 0 {
			dx[i] = 0
		} else {
			dx[i] = 100.0 * (math.Abs(pDI-mDI) / sum)
		}
	}
	return RMA(dx, period)
}

// StochK computes causal Fast Stochastic %K (0..100).
func StochK(candles []marketdata.Candle, period int) []float64 {
	n := len(candles)
	if period < 1 || n < period {
		return nanSlice(n)
	}
	highs := make([]float64, n)
	lows := make([]float64, n)
	for i, c := range candles {
		highs[i] = c.High
		lows[i] = c.Low
	}
	hh := Highest(highs, period)
	ll := Lowest(lows, period)
	out := nanSlice(n)
	for i := 0; i < n; i++ {
		if !isFinite(hh[i]) || !isFinite(ll[i]) {
			continue
		}
		span := hh[i] - ll[i]
		if span <= 0 {
			out[i] = 50.0
		} else {
			pct := ((candles[i].Close - ll[i]) / span) * 100.0
			if pct < 0 {
				pct = 0
			} else if pct > 100 {
				pct = 100
			}
			out[i] = pct
		}
	}
	return out
}

// StochD computes smoothed Stochastic %D = SMA(StochK(kPeriod), dPeriod).
func StochD(candles []marketdata.Candle, kPeriod, dPeriod int) []float64 {
	return SMA(StochK(candles, kPeriod), dPeriod)
}

// CCI computes Commodity Channel Index using typical price (H+L+C)/3 and mean deviation.
func CCI(candles []marketdata.Candle, period int) []float64 {
	n := len(candles)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	tp := make([]float64, n)
	for i, c := range candles {
		tp[i] = (c.High + c.Low + c.Close) / 3.0
	}
	smaTP := SMA(tp, period)
	for i := period - 1; i < n; i++ {
		mean := smaTP[i]
		if !isFinite(mean) {
			continue
		}
		var devSum float64
		for j := i - period + 1; j <= i; j++ {
			devSum += math.Abs(tp[j] - mean)
		}
		meanDev := devSum / float64(period)
		if meanDev == 0 {
			out[i] = 0
		} else {
			out[i] = (tp[i] - mean) / (0.015 * meanDev)
		}
	}
	return out
}

// MFI computes Money Flow Index (volume-weighted RSI, 0..100).
func MFI(candles []marketdata.Candle, period int) []float64 {
	n := len(candles)
	out := nanSlice(n)
	if period < 1 || n <= period {
		return out
	}
	tp := make([]float64, n)
	rmf := make([]float64, n)
	for i, c := range candles {
		tp[i] = (c.High + c.Low + c.Close) / 3.0
		rmf[i] = tp[i] * math.Max(0, c.Volume)
	}
	for i := period; i < n; i++ {
		var pos, neg float64
		for j := i - period + 1; j <= i; j++ {
			if tp[j] > tp[j-1] {
				pos += rmf[j]
			} else if tp[j] < tp[j-1] {
				neg += rmf[j]
			}
		}
		if pos == 0 && neg == 0 {
			out[i] = 50.0
		} else if neg == 0 {
			out[i] = 100.0
		} else {
			mfr := pos / neg
			out[i] = 100.0 - (100.0 / (1.0 + mfr))
		}
	}
	return out
}

// OBV computes cumulative causal On-Balance Volume.
func OBV(candles []marketdata.Candle) []float64 {
	n := len(candles)
	out := nanSlice(n)
	if n == 0 {
		return out
	}
	var cur float64
	out[0] = 0
	for i := 1; i < n; i++ {
		v := math.Max(0, candles[i].Volume)
		if candles[i].Close > candles[i-1].Close {
			cur += v
		} else if candles[i].Close < candles[i-1].Close {
			cur -= v
		}
		out[i] = cur
	}
	return out
}

// KeltnerBand computes EMA(close, period) +/- mult*ATR(period).
func KeltnerBand(candles []marketdata.Candle, period int, mult float64, upper bool) []float64 {
	n := len(candles)
	closes := make([]float64, n)
	for i, c := range candles {
		closes[i] = c.Close
	}
	basis := EMA(closes, period)
	atr := ATR(candles, period)
	out := nanSlice(n)
	sign := 1.0
	if !upper {
		sign = -1.0
	}
	for i := 0; i < n; i++ {
		if isFinite(basis[i]) && isFinite(atr[i]) {
			out[i] = basis[i] + sign*mult*atr[i]
		}
	}
	return out
}

// CMF computes Chaikin Money Flow (-1..+1) over period bars.
func CMF(candles []marketdata.Candle, period int) []float64 {
	n := len(candles)
	out := nanSlice(n)
	if period < 1 || n < period {
		return out
	}
	mfv := make([]float64, n)
	vol := make([]float64, n)
	for i, c := range candles {
		v := math.Max(0, c.Volume)
		vol[i] = v
		span := c.High - c.Low
		if span > 0 {
			mult := ((c.Close - c.Low) - (c.High - c.Close)) / span
			mfv[i] = mult * v
		}
	}
	for i := period - 1; i < n; i++ {
		var num, den float64
		for j := i - period + 1; j <= i; j++ {
			num += mfv[j]
			den += vol[j]
		}
		if den > 0 {
			out[i] = num / den
		} else {
			out[i] = 0
		}
	}
	return out
}

// WilliamsR computes Williams %R (-100..0).
func WilliamsR(candles []marketdata.Candle, period int) []float64 {
	n := len(candles)
	if period < 1 || n < period {
		return nanSlice(n)
	}
	highs := make([]float64, n)
	lows := make([]float64, n)
	for i, c := range candles {
		highs[i] = c.High
		lows[i] = c.Low
	}
	hh := Highest(highs, period)
	ll := Lowest(lows, period)
	out := nanSlice(n)
	for i := 0; i < n; i++ {
		if !isFinite(hh[i]) || !isFinite(ll[i]) {
			continue
		}
		span := hh[i] - ll[i]
		if span <= 0 {
			out[i] = -50.0
		} else {
			out[i] = -100.0 * ((hh[i] - candles[i].Close) / span)
		}
	}
	return out
}

// IchimokuMid computes (Highest(high, period) + Lowest(low, period)) / 2.
func IchimokuMid(candles []marketdata.Candle, period int) []float64 {
	n := len(candles)
	if period < 1 || n < period {
		return nanSlice(n)
	}
	highs := make([]float64, n)
	lows := make([]float64, n)
	for i, c := range candles {
		highs[i] = c.High
		lows[i] = c.Low
	}
	hh := Highest(highs, period)
	ll := Lowest(lows, period)
	out := nanSlice(n)
	for i := 0; i < n; i++ {
		if isFinite(hh[i]) && isFinite(ll[i]) {
			out[i] = (hh[i] + ll[i]) / 2.0
		}
	}
	return out
}

// ShiftBool shifts boolean series forward by lag >= 0 historical bars (leading false).
// Negative lag is explicitly rejected to eliminate look-ahead bias.
func ShiftBool(src []bool, lag int) ([]bool, error) {
	if lag < 0 {
		return nil, errors.New("negative shift lag rejected (look-ahead bias forbidden)")
	}
	n := len(src)
	out := make([]bool, n)
	if lag >= n {
		return out, nil
	}
	copy(out[lag:], src[:n-lag])
	return out, nil
}

// PivotHigh emits strictly causal confirmed pivot highs at confirmation bar i = p + rightBars.
// Requires src[p] strictly greater than leftBars preceding and rightBars following finite bars.
func PivotHigh(src []float64, leftBars, rightBars int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if leftBars < 1 || rightBars < 1 || n < leftBars+rightBars+1 {
		return out
	}
	for i := leftBars + rightBars; i < n; i++ {
		p := i - rightBars
		cand := src[p]
		if !isFinite(cand) {
			continue
		}
		ok := true
		for j := p - leftBars; j <= i; j++ {
			if j == p {
				continue
			}
			if !isFinite(src[j]) || src[j] >= cand {
				ok = false
				break
			}
		}
		if ok {
			out[i] = cand
		}
	}
	return out
}

// PivotLow emits strictly causal confirmed pivot lows at confirmation bar i = p + rightBars.
// Requires src[p] strictly less than leftBars preceding and rightBars following finite bars.
func PivotLow(src []float64, leftBars, rightBars int) []float64 {
	n := len(src)
	out := nanSlice(n)
	if leftBars < 1 || rightBars < 1 || n < leftBars+rightBars+1 {
		return out
	}
	for i := leftBars + rightBars; i < n; i++ {
		p := i - rightBars
		cand := src[p]
		if !isFinite(cand) {
			continue
		}
		ok := true
		for j := p - leftBars; j <= i; j++ {
			if j == p {
				continue
			}
			if !isFinite(src[j]) || src[j] <= cand {
				ok = false
				break
			}
		}
		if ok {
			out[i] = cand
		}
	}
	return out
}

// CumSum computes running cumulative sum across finite bars.
func CumSum(src []float64) []float64 {
	n := len(src)
	out := nanSlice(n)
	sum := 0.0
	seen := false
	for i, v := range src {
		if isFinite(v) {
			sum += v
			seen = true
		}
		if seen {
			out[i] = sum
		}
	}
	return out
}

// BarsSince returns bars elapsed since cond was last true (NaN before first true bar).
func BarsSince(cond []bool) []float64 {
	n := len(cond)
	out := nanSlice(n)
	lastTrue := -1
	for i, ok := range cond {
		if ok {
			lastTrue = i
			out[i] = 0
		} else if lastTrue >= 0 {
			out[i] = float64(i - lastTrue)
		}
	}
	return out
}

// ValueWhen returns src value on the occ-th most recent bar (0 = latest) where cond was true.
func ValueWhen(cond []bool, src []float64, occ int) []float64 {
	n := minInt(len(cond), len(src))
	out := nanSlice(len(src))
	if occ < 0 {
		return out
	}
	var history []float64
	for i := 0; i < n; i++ {
		if cond[i] && isFinite(src[i]) {
			history = append(history, src[i])
			if len(history) > 64 {
				history = history[len(history)-64:]
			}
		}
		if occ < len(history) {
			out[i] = history[len(history)-1-occ]
		}
	}
	return out
}

// IntervalSeconds resolves supported FasedScript HTF/chart intervals to seconds.
func IntervalSeconds(tf string) (int64, bool) {
	switch strings.ToLower(strings.TrimSpace(tf)) {
	case "10s":
		return 10, true
	case "1m":
		return 60, true
	case "3m":
		return 180, true
	case "5m":
		return 300, true
	case "10m":
		return 600, true
	case "15m":
		return 900, true
	case "30m":
		return 1800, true
	case "1h":
		return 3600, true
	case "2h":
		return 7200, true
	case "4h":
		return 14400, true
	case "8h":
		return 28800, true
	case "12h":
		return 43200, true
	case "1d":
		return 86400, true
	case "1w":
		return 604800, true
	default:
		return 0, false
	}
}

func normalizeTimestampSec(t int64) int64 {
	if t > 1_000_000_000_000 {
		return t / 1000
	}
	return t
}

// ResampleCandlesCausal aggregates chronologically ordered base candles into UTC buckets of htfSec seconds,
// returning the resampled HTF bars and the HTF bucket index owning each base bar.
func ResampleCandlesCausal(candles []marketdata.Candle, htfSec int64) ([]marketdata.Candle, []int, error) {
	if htfSec <= 0 {
		return nil, nil, errors.New("invalid higher timeframe duration")
	}
	if len(candles) == 0 {
		return nil, nil, errors.New("no candles to resample")
	}
	bucketOfBar := make([]int, len(candles))
	var htf []marketdata.Candle
	lastBucket := int64(-1)
	for i, c := range candles {
		sec := normalizeTimestampSec(c.Time)
		if sec < 0 {
			return nil, nil, fmt.Errorf("negative candle timestamp at bar %d", i)
		}
		bStart := (sec / htfSec) * htfSec
		if len(htf) == 0 || bStart != lastBucket {
			if len(htf) > 0 && bStart < lastBucket {
				bStart = lastBucket
				bucketOfBar[i] = len(htf) - 1
				last := &htf[len(htf)-1]
				if c.High > last.High {
					last.High = c.High
				}
				if c.Low < last.Low {
					last.Low = c.Low
				}
				last.Close = c.Close
				last.Volume += c.Volume
				last.BuyVolume += c.BuyVolume
				last.SellVolume += c.SellVolume
				last.Trades += c.Trades
				continue
			}
			lastBucket = bStart
			htf = append(htf, marketdata.Candle{
				Time:       bStart,
				Open:       c.Open,
				High:       c.High,
				Low:        c.Low,
				Close:      c.Close,
				Volume:     c.Volume,
				BuyVolume:  c.BuyVolume,
				SellVolume: c.SellVolume,
				Trades:     c.Trades,
			})
		} else {
			last := &htf[len(htf)-1]
			if c.High > last.High {
				last.High = c.High
			}
			if c.Low < last.Low {
				last.Low = c.Low
			}
			last.Close = c.Close
			last.Volume += c.Volume
			last.BuyVolume += c.BuyVolume
			last.SellVolume += c.SellVolume
			last.Trades += c.Trades
		}
		bucketOfBar[i] = len(htf) - 1
	}
	return htf, bucketOfBar, nil
}
