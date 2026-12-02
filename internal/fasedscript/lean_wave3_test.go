package fasedscript

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestWave3IndicatorsWMATrueRangeATRROCNZ(t *testing.T) {
	t.Parallel()

	// WMA linearly weighted 1..period: for [10, 20, 30], period=3 -> (10*1 + 20*2 + 30*3)/6 = 140/6.
	wma := WMA([]float64{10, 20, 30, 40}, 3)
	if len(wma) != 4 || !math.IsNaN(wma[0]) || !math.IsNaN(wma[1]) {
		t.Fatalf("expected leading NaN warmup for WMA, got %v", wma)
	}
	want2 := (10.0*1 + 20.0*2 + 30.0*3) / 6.0
	if math.Abs(wma[2]-want2) > 1e-9 {
		t.Fatalf("WMA[2] = %v, want %v", wma[2], want2)
	}
	if emptyWMA := WMA([]float64{1, 2}, 0); len(emptyWMA) != 2 || !math.IsNaN(emptyWMA[0]) {
		t.Fatalf("expected all-NaN WMA for invalid period=0, got %v", emptyWMA)
	}
	if nanWMA := WMA([]float64{10, math.NaN(), 30}, 3); !math.IsNaN(nanWMA[2]) {
		t.Fatalf("expected NaN propagation in WMA window, got %v", nanWMA)
	}

	// TrueRange & ATR with gap up/down candles.
	candles := []marketdata.Candle{
		{Time: 1000, Open: 100, High: 105, Low: 98, Close: 102, Volume: 10},  // HL=7
		{Time: 2000, Open: 110, High: 112, Low: 108, Close: 111, Volume: 10}, // HC=|112-102|=10
		{Time: 3000, Open: 100, High: 101, Low: 95, Close: 96, Volume: 10},   // LC=|95-111|=16
		{Time: 4000, Open: 96, High: 100, Low: 94, Close: 99, Volume: 10},    // HL=6
	}
	tr := TrueRange(candles)
	if len(tr) != 4 || tr[0] != 7 || tr[1] != 10 || tr[2] != 16 || tr[3] != 6 {
		t.Fatalf("unexpected TrueRange: %v", tr)
	}
	if emptyTR := TrueRange(nil); len(emptyTR) != 0 {
		t.Fatalf("expected empty TrueRange for nil input, got %v", emptyTR)
	}
	atr := ATR(candles, 2)
	if len(atr) != 4 || !math.IsNaN(atr[0]) || math.IsNaN(atr[1]) || atr[1] <= 0 || math.IsNaN(atr[3]) {
		t.Fatalf("unexpected ATR(2): %v", atr)
	}

	// ROC percentage rate-of-change and zero-denominator guard.
	roc := ROC([]float64{100, 110, 0, 50}, 1)
	if len(roc) != 4 || !math.IsNaN(roc[0]) || math.Abs(roc[1]-10.0) > 1e-9 || math.Abs(roc[2]-(-100.0)) > 1e-9 || !math.IsNaN(roc[3]) {
		t.Fatalf("unexpected ROC(1): %v", roc)
	}

	// NZ replaces NaN/Inf with fallback while preserving finite values.
	nz := NZ([]float64{math.NaN(), 42.5, math.Inf(1), -3.0}, -1.0)
	if nz[0] != -1.0 || nz[1] != 42.5 || nz[2] != -1.0 || nz[3] != -3.0 {
		t.Fatalf("unexpected NZ output: %v", nz)
	}
}

func TestWave3NullableFloatJSONRoundTrip(t *testing.T) {
	t.Parallel()

	var vals []NullableFloat
	if err := json.Unmarshal([]byte(`[null, 12.5, -3.25]`), &vals); err != nil {
		t.Fatalf("Unmarshal NullableFloat slice: %v", err)
	}
	if len(vals) != 3 || !math.IsNaN(float64(vals[0])) || float64(vals[1]) != 12.5 || float64(vals[2]) != -3.25 {
		t.Fatalf("unexpected decoded NullableFloat values: %+v", vals)
	}
	raw, err := json.Marshal(vals)
	if err != nil {
		t.Fatalf("Marshal NullableFloat slice: %v", err)
	}
	if string(raw) != `[null,12.5,-3.25]` {
		t.Fatalf("unexpected marshaled NullableFloat: %s", string(raw))
	}

	var bad NullableFloat
	if err := json.Unmarshal([]byte(`"not-a-number"`), &bad); err == nil {
		t.Fatal("expected error unmarshaling non-numeric string into NullableFloat")
	}
}

func TestWave3VMScalarMathTernaryAndIndicators(t *testing.T) {
	t.Parallel()
	candles := syntheticTrendCandles(80)

	src := `
const p = input("period", 5, 2, 20, 1);
const scalarAdd = (2 + 3) * 4 - 6 / 2 + (7 % 4);
const scalarMath = abs(-scalarAdd) + sqrt(16) + round(3.6) + min(9, 4) + max(2, 5);
const scalarCond = scalarMath > 20 ? 1.5 : 0.5;
const negScalar = -scalarCond;
const w = wma(close, p);
const a = atr(p);
const r = roc(close, 3);
const cleaned = nz(r, 0);
const vecTern = close > w ? (close + a) : (close - a);
const flip = !(close > w);
plot("vec", vecTern);
plot("clean", cleaned + negScalar);
signal("flip", flip);
`
	prog, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile Wave3 script: %v", err)
	}
	res, err := prog.Eval(candles, nil)
	if err != nil {
		t.Fatalf("Eval Wave3 script: %v", err)
	}
	if len(res.Plots) != 2 || len(res.Signals) != 1 || res.BarCount != len(candles) {
		t.Fatalf("unexpected EvalResult shape: plots=%d signals=%d bars=%d", len(res.Plots), len(res.Signals), res.BarCount)
	}
	// Verify later bars after warmup are finite.
	lastIdx := len(candles) - 1
	if math.IsNaN(float64(res.Plots[0].Values[lastIdx])) || math.IsNaN(float64(res.Plots[1].Values[lastIdx])) {
		t.Fatalf("expected finite values at bar %d, got %v / %v", lastIdx, res.Plots[0].Values[lastIdx], res.Plots[1].Values[lastIdx])
	}

	// Verify scalar divide-by-zero yields NaN safely without panicking or erroring.
	divZeroProg, err := Compile(`const z = 10 / 0; plot("z", close + nz(z, 0));`)
	if err != nil {
		t.Fatalf("Compile div-by-zero script: %v", err)
	}
	if _, err := divZeroProg.Eval(candles[:20], nil); err != nil {
		t.Fatalf("expected safe handling of scalar 10/0, got %v", err)
	}

	// Verify MaxPlots cap bounds emitted plots to MaxPlots cleanly.
	var tooMany strings.Builder
	for i := 0; i <= MaxPlots+2; i++ {
		tooMany.WriteString(`plot("p`)
		tooMany.WriteString(strings.Repeat("x", i+1))
		tooMany.WriteString(`", close);` + "\n")
	}
	pOver, err := Compile(tooMany.String())
	if err != nil {
		t.Fatalf("Compile MaxPlots script: %v", err)
	}
	overRes, err := pOver.Eval(candles[:10], nil)
	if err != nil {
		t.Fatalf("Eval MaxPlots script: %v", err)
	}
	if len(overRes.Plots) != MaxPlots {
		t.Fatalf("expected plots capped at MaxPlots=%d, got %d", MaxPlots, len(overRes.Plots))
	}
}
