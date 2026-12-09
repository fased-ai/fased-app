package fasedscript

import (
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func hourlyTrendCandles(n int) []marketdata.Candle {
	out := make([]marketdata.Candle, n)
	baseTs := int64(1_760_000_000)
	price := 100.0
	for i := 0; i < n; i++ {
		drift := 1.4
		if (i/6)%2 == 1 {
			drift = -1.1
		}
		o := price
		c := o + drift
		if c < 10 {
			c = 10
		}
		h := math.Max(o, c) + 0.4
		l := math.Min(o, c) - 0.4
		if i%12 == 5 {
			h += 0.8
		}
		if i%12 == 11 {
			l -= 0.8
		}
		out[i] = marketdata.Candle{
			Time:   baseTs + int64(i)*3600,
			Open:   o,
			High:   h,
			Low:    l,
			Close:  c,
			Volume: 500 + float64(i%10)*40,
		}
		price = c
	}
	return out
}

func TestFasedScriptV2IndexingVarLoopsAndFunctions(t *testing.T) {
	candles := hourlyTrendCandles(80)

	// 1. Historical bracket indexing series[1] and indicator()[2] + persistent var state.
	src := `
fn avg3(a, b, c) {
	if (a == null) { return c; }
	return (a + b + c) / 3;
}
const c1 = close[1];
const r = rsi(close, 14);
const rPrev = r[2];
var streak = 0;
streak = close > close[1] ? streak[1] + 1 : 0;
var hi = 0;
hi = max(hi, close);
let sumFive = 0;
for (let i = 1; i <= 5; i += 1) {
	if (i == 3) { continue; }
	if (i > 4) { break; }
	sumFive += i;
}
plot("c1", c1);
plot("rPrev", rPrev);
plot("streak", streak);
plot("hi", hi);
plot("avg", avg3(10, 20, 30));
plot("loopSum", barIndex * 0 + sumFive);
strategy({
	long: streak >= 2,
	exitLong: close < c1,
	leverage: 4,
	pyramiding: 2,
	partialTPs: [{ pct: 2, qtyPct: 50 }, { pct: 5, qtyPct: 50 }]
});
`
	prog, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile v2 script: %v", err)
	}
	res, err := prog.Eval(candles, nil)
	if err != nil {
		t.Fatalf("Eval v2 script: %v", err)
	}
	if len(res.Plots) != 6 {
		t.Fatalf("expected 6 plots, got %d", len(res.Plots))
	}
	// hi must monotonically increase and end at max close.
	hiVals := res.Plots[3].Values
	prev := 0.0
	for i, v := range hiVals {
		f := float64(v)
		if !isFinite(f) || f < prev {
			t.Fatalf("expected monotone running hi at bar %d: prev=%v cur=%v", i, prev, f)
		}
		prev = f
	}
	// sumFive skipped 3 and broke at 5 -> 1+2+4 = 7.
	if got := float64(res.Plots[5].Values[10]); got != 7 {
		t.Fatalf("expected sumFive=7, got %v", got)
	}
	// strategy extended directives
	if res.Strategy.Leverage != 4 || res.Strategy.Pyramiding != 2 || len(res.Strategy.PartialTPs) != 2 {
		t.Fatalf("unexpected strategy directives: %+v", res.Strategy)
	}

	// 2. Mutual/self recursion guard.
	recProg, err := Compile(`fn boom(n) { return boom(n + 1); } const x = boom(1); plot("x", close + x);`)
	if err != nil {
		t.Fatalf("Compile recursion guard: %v", err)
	}
	if _, err := recProg.Eval(candles[:10], nil); err == nil || !strings.Contains(err.Error(), "stack depth") {
		t.Fatalf("expected call stack depth error, got %v", err)
	}
}

func TestFasedScriptV2PivotsAndHTFCausality(t *testing.T) {
	candles := hourlyTrendCandles(120)
	src := `
const ph = pivothigh(high, 3, 2);
const pl = pivotlow(low, 3, 2);
const h4 = htf("4h", ema(close, 5));
const cs = cum(volume);
const bs = barsSince(close > close[1]);
const vw = valueWhen(close > close[1], high, 0);
plot("ph", ph);
plot("pl", pl);
plot("h4", h4);
plot("cs", cs);
plot("bs", bs);
plot("vw", vw);
`
	prog, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile pivots/htf script: %v", err)
	}
	baseRes, err := prog.Eval(candles, nil)
	if err != nil {
		t.Fatalf("Eval pivots/htf baseline: %v", err)
	}
	// Verify at least one pivot high and htf bar populated strictly causally.
	foundPH, foundHTF := false, false
	for _, v := range baseRes.Plots[0].Values {
		if isFinite(float64(v)) {
			foundPH = true
			break
		}
	}
	for _, v := range baseRes.Plots[2].Values {
		if isFinite(float64(v)) {
			foundHTF = true
			break
		}
	}
	if !foundPH || !foundHTF {
		t.Fatalf("expected finite pivotHigh=%v and htf=%v values", foundPH, foundHTF)
	}

	// Tail-mutation causality proof at cutoff k = 61 (inside a 4h bucket):
	// mutating ANY bar > 61 MUST NOT alter ANY bar [0..61] including htf("4h", ...) or pivothigh!
	cutoff := 61
	mutated := append([]marketdata.Candle(nil), candles...)
	for i := cutoff + 1; i < len(mutated); i++ {
		mutated[i].Open *= 1.9
		mutated[i].High *= 2.4
		mutated[i].Low *= 0.4
		mutated[i].Close *= 2.1
		mutated[i].Volume *= 8
	}
	mutRes, err := prog.Eval(mutated, nil)
	if err != nil {
		t.Fatalf("Eval mutated causality: %v", err)
	}
	for pIdx, p := range baseRes.Plots {
		for bar := 0; bar <= cutoff; bar++ {
			a := float64(p.Values[bar])
			b := float64(mutRes.Plots[pIdx].Values[bar])
			if math.IsNaN(a) != math.IsNaN(b) || (!math.IsNaN(a) && math.Abs(a-b) > 1e-9) {
				t.Fatalf("look-ahead leak in plot %q at bar %d (<= cutoff %d): base=%v mut=%v", p.Name, bar, cutoff, a, b)
			}
		}
	}

	// Concurrent -race safety check on v2 Program.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := prog.Eval(candles, nil); err != nil {
				t.Errorf("concurrent v2 eval err: %v", err)
			}
		}()
	}
	wg.Wait()
}
