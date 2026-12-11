package fasedscript

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func makeSecurityTestCandles(n int) []marketdata.Candle {
	bars := make([]marketdata.Candle, n)
	for i := 0; i < n; i++ {
		base := 100.0 + float64(i%15)*0.5
		bars[i] = marketdata.Candle{
			Time:   int64(1700000000 + i*60),
			Open:   base,
			High:   base + 1.5,
			Low:    base - 1.2,
			Close:  base + 0.3,
			Volume: 1000 + float64(i*10),
		}
	}
	return bars
}

func TestPRS2RecurAtNoFutureLookahead(t *testing.T) {
	t.Parallel()
	// Regression: recurAt(-1) previously returned len-1 and asScalarBool collapsed
	// series to the final bar, leaking future bars into bar 0 via `var` recurrence.
	src := `
const cond = close > 150;
var seen = false;
seen = seen[1] || cond;
plot("Seen", seen ? 1 : 0, "accent", "overlay");
`
	prog, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	barsLowEnd := makeSecurityTestCandles(20)
	barsHighEnd := makeSecurityTestCandles(20)
	barsHighEnd[19].Close = 999.0 // Mutate ONLY the last bar.

	resLow, err := prog.Eval(barsLowEnd, nil)
	if err != nil {
		t.Fatalf("Eval barsLowEnd failed: %v", err)
	}
	resHigh, err := prog.Eval(barsHighEnd, nil)
	if err != nil {
		t.Fatalf("Eval barsHighEnd failed: %v", err)
	}
	if len(resLow.Plots) != 1 || len(resHigh.Plots) != 1 {
		t.Fatalf("expected 1 plot, got %d / %d", len(resLow.Plots), len(resHigh.Plots))
	}
	for i := 0; i < 19; i++ {
		a := resLow.Plots[0].Values[i]
		b := resHigh.Plots[0].Values[i]
		if a != b {
			t.Fatalf("lookahead leak at bar %d: lowEnd=%v highEnd=%v", i, a, b)
		}
		if a != 0 {
			t.Fatalf("expected bar %d to be 0 before spike, got %v", i, a)
		}
	}
	if resHigh.Plots[0].Values[19] != 1 {
		t.Fatalf("expected final spike bar to be 1, got %v", resHigh.Plots[0].Values[19])
	}
}

func TestPRS2RollingBuiltinRejectedInsideVarRecurrence(t *testing.T) {
	t.Parallel()
	src := `
var s = 0;
s = s[1] + rsi(close, 14);
plot("S", s, "accent", "overlay");
`
	prog, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	_, err = prog.Eval(makeSecurityTestCandles(30), nil)
	if err == nil || !strings.Contains(err.Error(), "var recurrence") {
		t.Fatalf("expected rolling builtin inside var recurrence to fail, got %v", err)
	}
}

func TestPRS2RollingBuiltinStepBudgetEnforced(t *testing.T) {
	t.Parallel()
	// Many rolling O(N*L) builtins on a large bar slice must hit MaxSteps rather than burning CPU.
	src := `
let acc = close;
for (let i = 0; i < 40; i += 1) {
  acc = stochK(200);
}
plot("X", acc, "accent", "overlay");
`
	prog, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	_, err = prog.Eval(makeSecurityTestCandles(1000), nil)
	if err == nil || !strings.Contains(err.Error(), "step budget") {
		t.Fatalf("expected rolling step budget exhaustion, got %v", err)
	}
}

func TestPRS2HTFDepthCapped(t *testing.T) {
	t.Parallel()
	src := `
const x = htf("1h", htf("4h", htf("1d", ema(close, 5))));
plot("X", x, "accent", "overlay");
`
	prog, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	_, err = prog.Eval(makeSecurityTestCandles(60), nil)
	if err == nil || !strings.Contains(err.Error(), "htf nesting depth") {
		t.Fatalf("expected htf nesting depth error, got %v", err)
	}
}

func TestPRS2EvalContextRespectsDeadline(t *testing.T) {
	t.Parallel()
	src := `
const x = ema(close, 5);
plot("X", x, "accent", "overlay");
`
	prog, err := Compile(src)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err = prog.EvalContext(ctx, makeSecurityTestCandles(40), nil)
	if err == nil {
		t.Fatal("expected expired context to fail EvalContext")
	}
}

func TestPRS2NullableFloatMarshalExtremeFiniteValues(t *testing.T) {
	t.Parallel()
	extreme := NullableFloat(1e305)
	raw, err := json.Marshal(extreme)
	if err != nil {
		t.Fatalf("Marshal extreme NullableFloat failed: %v", err)
	}
	if strings.Contains(string(raw), "Inf") || strings.Contains(string(raw), "NaN") {
		t.Fatalf("invalid JSON emitted for 1e305: %s", string(raw))
	}
	var decoded float64
	if err := json.Unmarshal(raw, &decoded); err != nil || math.IsInf(decoded, 0) || math.IsNaN(decoded) {
		t.Fatalf("unmarshaled extreme value invalid: raw=%s decoded=%v err=%v", string(raw), decoded, err)
	}

	// NaN and Inf must serialize cleanly as null.
	for _, nf := range []NullableFloat{NullableFloat(math.NaN()), NullableFloat(math.Inf(1)), NullableFloat(math.Inf(-1))} {
		b, err := json.Marshal(nf)
		if err != nil || string(b) != "null" {
			t.Fatalf("expected null for %v, got %q err=%v", nf, string(b), err)
		}
	}
}
