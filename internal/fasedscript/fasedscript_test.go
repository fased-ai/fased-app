package fasedscript

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func syntheticTrendCandles(n int) []marketdata.Candle {
	out := make([]marketdata.Candle, n)
	price := 100.0
	baseTs := int64(1795400000)
	for i := 0; i < n; i++ {
		cycle := float64((i%16)-7) * 0.65
		drift := 0.25 + cycle
		open := price
		closePrice := price + drift
		high := mathMax(open, closePrice) + 1.2
		low := mathMin(open, closePrice) - 1.1
		vol := 100.0 + float64(i%7)*25.0
		out[i] = marketdata.Candle{
			Time:   baseTs + int64(i)*3600,
			Open:   open,
			High:   high,
			Low:    low,
			Close:  closePrice,
			Volume: vol,
		}
		price = closePrice
	}
	return out
}

func mathMax(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func mathMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func TestTemplatesCompileEvalAndJSONSafe(t *testing.T) {
	candles := syntheticTrendCandles(160)
	for _, tpl := range Templates() {
		prog, err := Compile(tpl.Source)
		if err != nil {
			t.Fatalf("Compile(%s): %v", tpl.ID, err)
		}
		res, err := prog.Eval(candles, nil)
		if err != nil {
			t.Fatalf("Eval(%s): %v", tpl.ID, err)
		}
		if res.BarCount != len(candles) || len(res.Plots) == 0 {
			t.Fatalf("unexpected EvalResult for %s: bars=%d plots=%d", tpl.ID, res.BarCount, len(res.Plots))
		}
		// Must marshal cleanly without NaN errors.
		encoded, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("json.Marshal(%s): %v", tpl.ID, err)
		}
		if !strings.Contains(string(encoded), "null") {
			t.Logf("template %s produced no leading null warmup values", tpl.ID)
		}
	}
}

func TestSandboxAndLookAheadGuards(t *testing.T) {
	candles := syntheticTrendCandles(50)

	// Reject forbidden keywords at compile time.
	for _, bad := range []string{
		`import fs from "fs";`,
		`while (true) {}`,
		`const x = eval("1+1");`,
		`const x = fetch("https://evil.example");`,
	} {
		if _, err := Compile(bad); err == nil {
			t.Fatalf("expected sandbox compile rejection for %q", bad)
		}
	}

	// Reject runaway bounded for-loop at runtime.
	loopProg, err := Compile(`var acc = 0; for (let i = 0; i < 1000000; i += 1) { acc += i; }`)
	if err != nil {
		t.Fatalf("Compile bounded loop guard: %v", err)
	}
	if _, err := loopProg.Eval(candles, nil); err == nil {
		t.Fatal("expected runaway for loop to fail step/iteration guard")
	}

	// Reject negative series index & negative shift lag (look-ahead bias).
	idxProg, err := Compile(`const future = close[-1]; plot("f", future);`)
	if err != nil {
		t.Fatalf("Compile index test: %v", err)
	}
	if _, err := idxProg.Eval(candles, nil); err == nil || !strings.Contains(err.Error(), "look-ahead") {
		t.Fatalf("expected look-ahead rejection on close[-1], got %v", err)
	}

	// Reject negative shift lag (look-ahead bias).
	prog, err := Compile(`const future = shift(close, -1); plot("f", future);`)
	if err != nil {
		t.Fatalf("Compile shift test: %v", err)
	}
	if _, err := prog.Eval(candles, nil); err == nil || !strings.Contains(err.Error(), "look-ahead") {
		t.Fatalf("expected look-ahead rejection on shift(close, -1), got %v", err)
	}

	// Reject oversized script.
	huge := strings.Repeat("const a = 1;\n", 4096)
	if _, err := Compile(huge); err == nil {
		t.Fatal("expected size/AST bound rejection on huge script")
	}

	// Reject deeply nested expression.
	nested := strings.Repeat("(", 64) + "1" + strings.Repeat(")", 64)
	if _, err := Compile(nested); err == nil {
		t.Fatal("expected nesting depth rejection")
	}
}

func TestConcurrentProgramEvalAndOverrides(t *testing.T) {
	candles := syntheticTrendCandles(120)
	tpl := Templates()[0]
	prog, err := Compile(tpl.Source)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(fastVal float64) {
			defer wg.Done()
			res, err := prog.Eval(candles, map[string]float64{"fast": fastVal})
			if err != nil {
				t.Errorf("concurrent Eval error: %v", err)
				return
			}
			if res.Params["fast"] != fastVal {
				t.Errorf("expected param fast=%v, got %v", fastVal, res.Params["fast"])
			}
		}(float64(5 + g*2))
	}
	wg.Wait()
}

func TestVMEdgeCasesSeriesIfNullUnaryAndUTCVWAP(t *testing.T) {
	candles := syntheticTrendCandles(40)

	// 1. Reject bar series inside `if (...)` (causes look-ahead bias), while scalar `if` works.
	ifProg, err := Compile(`const m = ema(close, 5); var a = close; if (close > m) { a = m; } plot("a", a);`)
	if err != nil {
		t.Fatalf("Compile series if test: %v", err)
	}
	if _, err := ifProg.Eval(candles, nil); err == nil || !strings.Contains(err.Error(), "look-ahead") {
		t.Fatalf("expected look-ahead error on series `if`, got %v", err)
	}

	scalarIfProg, err := Compile(`const f = input("fast", 8, 2, 20, 1); var p = ema(close, 5); if (f > 5) { p = ema(close, 9); } plot("p", p);`)
	if err != nil {
		t.Fatalf("Compile scalar if test: %v", err)
	}
	if res, err := scalarIfProg.Eval(candles, nil); err != nil || len(res.Plots) != 1 {
		t.Fatalf("expected scalar if to evaluate cleanly, got err=%v", err)
	}

	// 2. Null equality works cleanly without crashing.
	nullProg, err := Compile(`const a = null; if (!(a == null) || (a != null) || (a == 1)) { plot("fail", close); } plot("ok", close);`)
	if err != nil {
		t.Fatalf("Compile null equality test: %v", err)
	}
	if res, err := nullProg.Eval(candles, nil); err != nil || len(res.Plots) != 1 || res.Plots[0].Name != "ok" {
		t.Fatalf("unexpected null equality behavior: %+v err=%v", res.Plots, err)
	}

	// 3. Deep unary chain respects MaxRecursionDepth.
	deepUnary := strings.Repeat("!", 64) + "true"
	if _, err := Compile(deepUnary); err == nil || !strings.Contains(err.Error(), "nesting depth") {
		t.Fatalf("expected nesting depth error on deep unary chain, got %v", err)
	}

	// 4. VWAP resets cumulative session sums at UTC midnight boundaries.
	day1Midnight := int64(86400 * 20000)
	sessionCandles := []marketdata.Candle{
		{Time: day1Midnight + 3600, Open: 100, High: 100, Low: 100, Close: 100, Volume: 1000},
		{Time: day1Midnight + 7200, Open: 100, High: 100, Low: 100, Close: 100, Volume: 1000},
		{Time: day1Midnight + 86400 + 3600, Open: 200, High: 200, Low: 200, Close: 200, Volume: 10},
	}
	vw := VWAP(sessionCandles)
	if len(vw) != 3 || vw[2] != 200 {
		t.Fatalf("expected VWAP to reset on UTC midnight boundary to 200.0, got %+v", vw)
	}
}

func TestBuiltIn20IndicatorsOrderflowAndCausality(t *testing.T) {
	indicatorCount := 0
	for _, tpl := range Templates() {
		if tpl.Category == "indicator" {
			indicatorCount++
		}
	}
	if indicatorCount != 20 {
		t.Fatalf("expected exactly 20 built-in indicator templates, got %d", indicatorCount)
	}

	// Build candles with explicit BuyVolume/SellVolume and OHLC variation.
	candles := syntheticTrendCandles(120)
	for i := range candles {
		candles[i].BuyVolume = candles[i].Volume * 0.65
		candles[i].SellVolume = candles[i].Volume * 0.35
		candles[i].Trades = int64(42 + i)
	}

	prog1, err := Compile(`
const d = delta;
const c = cvd;
const tr = trades;
const st = supertrend(10, 2.5);
const a = adx(14);
const sk = stochK(14);
const sd = stochD(14, 3);
const cc = cci(20);
plot("d", d);
plot("cvd", c);
plot("tr", tr);
plot("st", st);
plot("adx", a);
plot("sk", sk);
plot("sd", sd);
plot("cci", cc);
`)
	if err != nil {
		t.Fatalf("Compile extended builtins 1: %v", err)
	}
	res1, err := prog1.Eval(candles, nil)
	if err != nil {
		t.Fatalf("Eval extended builtins 1: %v", err)
	}
	if len(res1.Plots) != 8 {
		t.Fatalf("expected 8 plots in batch 1, got %d", len(res1.Plots))
	}
	dPlot := res1.Plots[0].Values
	cvdPlot := res1.Plots[1].Values
	if dPlot[0] <= 0 || float64(cvdPlot[119]) <= float64(cvdPlot[0]) {
		t.Fatalf("expected positive delta and growing cvd: d[0]=%v cvd[0]=%v cvd[119]=%v", dPlot[0], cvdPlot[0], cvdPlot[119])
	}

	prog2, err := Compile(`
const mf = mfi(14);
const ob = obv();
const ku = keltnerUpper(20, 2.0);
const kl = keltnerLower(20, 2.0);
const hm = hma(close, 16);
const vw = vwma(close, 20);
const cm = cmf(20);
const wr = williamsR(14);
plot("mfi", mf);
plot("obv", ob);
plot("ku", ku);
plot("kl", kl);
plot("hma", hm);
plot("vwma", vw);
plot("cmf", cm);
plot("wr", wr);
`)
	if err != nil {
		t.Fatalf("Compile extended builtins 2: %v", err)
	}
	res2a, err := prog2.Eval(candles, nil)
	if err != nil || len(res2a.Plots) != 8 {
		t.Fatalf("Eval extended builtins 2: plots=%d err=%v", len(res2a.Plots), err)
	}

	prog3, err := Compile(`
plot("bv", buyVolume);
plot("sv", sellVolume);
plot("dema", dema(close, 12));
plot("tema", tema(close, 12));
plot("tenkan", ichimokuTenkan(9));
plot("kijun", ichimokuKijun(26));
`)
	if err != nil {
		t.Fatalf("Compile extended builtins 3: %v", err)
	}
	res3a, err := prog3.Eval(candles, nil)
	if err != nil || len(res3a.Plots) != 6 {
		t.Fatalf("Eval extended builtins 3: plots=%d err=%v", len(res3a.Plots), err)
	}

	// Strictly causal check: mutating tail bars 100..119 must not alter any plot value at bar 60.
	candlesMut := append([]marketdata.Candle(nil), candles...)
	for i := 100; i < len(candlesMut); i++ {
		candlesMut[i].Close *= 3.0
		candlesMut[i].High *= 3.1
		candlesMut[i].Low *= 2.9
		candlesMut[i].BuyVolume *= 10.0
	}
	res1Mut, err := prog1.Eval(candlesMut, nil)
	if err != nil {
		t.Fatalf("Eval mutated tail 1: %v", err)
	}
	for pIdx := range res1.Plots {
		if res1.Plots[pIdx].Values[60] != res1Mut.Plots[pIdx].Values[60] {
			t.Fatalf("causality violation on plot %s bar 60: %v vs %v", res1.Plots[pIdx].Name, res1.Plots[pIdx].Values[60], res1Mut.Plots[pIdx].Values[60])
		}
	}
	res2Mut, err := prog2.Eval(candlesMut, nil)
	if err != nil {
		t.Fatalf("Eval mutated tail 2: %v", err)
	}
	for pIdx := range res2a.Plots {
		if res2a.Plots[pIdx].Values[60] != res2Mut.Plots[pIdx].Values[60] {
			t.Fatalf("causality violation on plot %s bar 60: %v vs %v", res2a.Plots[pIdx].Name, res2a.Plots[pIdx].Values[60], res2Mut.Plots[pIdx].Values[60])
		}
	}
}
