package quantlab

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR5D1SimulatorRealismMakerTakerFundingLeveragePyramidingPartialTPAndMAEMFE(t *testing.T) {
	// Bar 0: idle
	// Bar 1: long signal -> enters Bar 2 Open=100 (entry 1)
	// Bar 2: long signal again -> scales in Bar 3 Open=105 (pyramiding=2)
	// Bar 3: low=102, high=110 (partial TP 5% at ~107.625 fills 50% at maker fee!)
	// Bar 4: close signal exits remaining on Bar 5 Open
	candles := []marketdata.Candle{
		{Time: 1_760_000_000, Open: 98, High: 100, Low: 97, Close: 99, Volume: 100},
		{Time: 1_760_028_800, Open: 99, High: 101, Low: 98, Close: 100, Volume: 100},  // +8h
		{Time: 1_760_057_600, Open: 100, High: 106, Low: 99, Close: 104, Volume: 100}, // +8h, entry 1
		{Time: 1_760_086_400, Open: 105, High: 112, Low: 102, Close: 110, Volume: 100},
		{Time: 1_760_115_200, Open: 110, High: 113, Low: 108, Close: 111, Volume: 100},
		{Time: 1_760_144_000, Open: 111, High: 112, Low: 109, Close: 110, Volume: 100},
	}

	strat := fasedscript.StrategySpec{
		Long:       []bool{false, true, true, false, false, false},
		ExitLong:   []bool{false, false, false, false, true, false},
		Leverage:   2,
		Pyramiding: 2,
		PartialTPs: []fasedscript.PartialTPSpec{{Pct: 5, QtyPct: 50}},
	}
	var cfg BacktestConfig
	rawCfg := `{"venue":"hyperliquid","symbol":"BTC","interval":"8h","initialCapital":10000,"makerFeeBps":0,"takerFeeBps":10,"slippageBps":0,"fundingBps8h":5}`
	if err := json.Unmarshal([]byte(rawCfg), &cfg); err != nil {
		t.Fatal(err)
	}
	norm, err := NormalizeBacktestConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}

	metrics, trades, _ := Simulate(candles, strat, norm)
	if len(trades) != 2 {
		t.Fatalf("expected 2 fills (partial_tp_1 + signal exit), got %+v", trades)
	}
	if trades[0].ExitReason != "partial_tp_1" || trades[0].LegIndex != 1 {
		t.Fatalf("expected partial_tp_1 leg 1 first, got %+v", trades[0])
	}
	if trades[1].ExitReason != "signal" || trades[1].BarsHeld < 2 {
		t.Fatalf("expected signal exit on remaining leg with BarsHeld>=2, got %+v", trades[1])
	}
	if metrics.TotalFundingUSD <= 0 {
		t.Fatalf("expected positive long funding cost deducted, got %v", metrics.TotalFundingUSD)
	}
	if metrics.AvgMFEPct <= 0 || metrics.LongTrades != 2 {
		t.Fatalf("expected positive AvgMFEPct and LongTrades=2, got %+v", metrics)
	}

	// Verify leveraged liquidation before SL/TP when price drops sharply.
	liqCandles := []marketdata.Candle{
		{Time: 1_760_000_000, Open: 100, High: 101, Low: 99, Close: 100},
		{Time: 1_760_003_600, Open: 100, High: 101, Low: 99, Close: 100},
		{Time: 1_760_007_200, Open: 100, High: 102, Low: 80, Close: 85}, // -20% intrabar crash exceeds 10x leverage margin
		{Time: 1_760_010_800, Open: 85, High: 86, Low: 84, Close: 85},
	}
	liqStrat := fasedscript.StrategySpec{
		Long:        []bool{false, true, false, false},
		Leverage:    10,
		StopLossPct: 15, // beyond liq threshold so liq fires first
	}
	liqMetrics, liqTrades, _ := Simulate(liqCandles, liqStrat, BacktestConfig{
		Venue:          "hyperliquid",
		Symbol:         "BTC",
		Interval:       "1h",
		InitialCapital: 10000,
	})
	if len(liqTrades) != 1 || liqTrades[0].ExitReason != "liquidation" || liqMetrics.Liquidations != 1 {
		t.Fatalf("expected leveraged liquidation before SL, metrics=%+v trades=%+v", liqMetrics, liqTrades)
	}
}

func TestPR5D1FullRangeGate1HeatmapFromToDatasetAndScriptVersions(t *testing.T) {
	// 1. 2D full-range Gate 1 populates axes and stays <= 49 cells.
	inputs := []fasedscript.InputSpec{
		{Name: "fast", Default: 9, Min: 5, Max: 25, Step: 2},
		{Name: "slow", Default: 21, Min: 15, Max: 55, Step: 5},
	}
	spec := buildParamGridWithAxes(inputs, nil)
	if spec.axisX != "fast" || spec.axisY != "slow" {
		t.Fatalf("expected axisX=fast axisY=slow, got %+v", spec)
	}
	if len(spec.grid) > 49 || len(spec.xValues) < 2 || len(spec.yValues) < 2 {
		t.Fatalf("expected bounded 2D grid <=49 cells, got grid=%d x=%v y=%v", len(spec.grid), spec.xValues, spec.yValues)
	}
	if spec.xValues[0] != 5 || spec.xValues[len(spec.xValues)-1] != 25 {
		t.Fatalf("expected full min..max X range [5..25], got %v", spec.xValues)
	}
	if spec.yValues[0] != 15 || spec.yValues[len(spec.yValues)-1] != 55 {
		t.Fatalf("expected full min..max Y range [15..55], got %v", spec.yValues)
	}

	// 2. CandleReader passes FromSec/ToSec/Limit/custom venue + script version history save/list/restore.
	var seenQuery marketdata.CandleQuery
	svc, err := NewService(Config{
		Now:     func() time.Time { return time.Unix(1795832000, 0) },
		DataDir: t.TempDir(),
		CandleReader: func(_ context.Context, q marketdata.CandleQuery) ([]marketdata.Candle, error) {
			seenQuery = q
			return syntheticCandles(120), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	_, err = svc.SaveScript(context.Background(), ScriptInput{
		ID:       "v-test",
		Name:     "Versioned V1",
		Category: "custom",
		Source:   `const n = input("n", 5, 2, 20, 1); plot("c", ema(close, n));`,
		Note:     "initial draft",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.SaveScript(context.Background(), ScriptInput{
		ID:       "v-test",
		Name:     "Versioned V2",
		Category: "custom",
		Source:   `const n = input("n", 12, 2, 20, 1); plot("c", ema(close, n));`,
		Note:     "tuned period",
	})
	if err != nil {
		t.Fatal(err)
	}

	versions, err := svc.ListScriptVersions(context.Background(), "v-test", 20)
	if err != nil || len(versions) != 2 || versions[0].Version != 2 || versions[1].Version != 1 {
		t.Fatalf("expected 2 versions desc [2,1], got err=%v versions=%+v", err, versions)
	}
	restored, err := svc.RestoreScriptVersion(context.Background(), "v-test", 1)
	if err != nil || restored.Name != "Versioned V1" {
		t.Fatalf("expected restore to Versioned V1, got err=%v rec=%+v", err, restored)
	}
	versionsAfter, err := svc.ListScriptVersions(context.Background(), "v-test", 20)
	if err != nil || len(versionsAfter) != 3 || versionsAfter[0].Version != 3 {
		t.Fatalf("expected lossless restore appending v3, got err=%v versions=%+v", err, versionsAfter)
	}

	_, err = svc.RunBacktest(context.Background(), BacktestRequest{
		Source: `const f = close[1]; strategy({ long: close > f, leverage: 2 });`,
		Config: BacktestConfig{
			Venue:   marketdata.VenueCustom,
			Symbol:  "CUSTOM_BTC",
			Limit:   500,
			FromSec: 1795400000,
			ToSec:   1795832000,
		},
	})
	if err != nil {
		t.Fatalf("RunBacktest with custom venue & FromSec/ToSec: %v", err)
	}
	if seenQuery.Venue != marketdata.VenueCustom || seenQuery.Limit != 500 || seenQuery.FromSec != 1795400000 || seenQuery.ToSec != 1795832000 {
		t.Fatalf("unexpected CandleQuery passed through: %+v", seenQuery)
	}
}
