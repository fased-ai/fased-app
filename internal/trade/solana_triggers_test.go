package trade

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSolanaSovereignTriggersLimitTrailingOCOOTOCODCAAndKillSwitch(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_750_000_000, 0).UTC()
	var alerts []TradeNotification
	svc, err := NewService(Config{
		OnTradeNotification: func(_ context.Context, n TradeNotification) { alerts = append(alerts, n) },
		DataDir:             t.TempDir(),
		Now:                 func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	ctx := context.Background()

	const (
		solMint  = "So11111111111111111111111111111111111111112"
		usdcMint = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
		jupMint  = "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN"
	)

	// 1. On-chain Jupiter Trigger V1 rejects non-limit kinds (e.g. trailing_stop).
	if _, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID: "w1", Kind: TriggerKindTrailingStop, Engine: TriggerEngineOnchainJupV1,
		InputMint: solMint, OutputMint: usdcMint, AmountHuman: "1", TrailBps: 500,
	}); err == nil {
		t.Fatalf("expected on-chain Trigger V1 to reject trailing_stop")
	}

	// 2. Market Cap Limit Trigger + $0 live edit.
	lim, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID: "w1", Kind: TriggerKindLimit, InputMint: usdcMint, OutputMint: jupMint,
		TrackMint: jupMint, AmountHuman: "50", Direction: "below",
		TargetMode: TriggerTargetMarketCapUSD, TargetMarketCapUSD: 1_000_000_000,
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(limit mcap): %v", err)
	}
	newMcap := 950_000_000.0
	lim, err = svc.UpdateSolanaTrigger(ctx, lim.ID, UpdateSolanaTriggerRequest{TargetMarketCapUSD: &newMcap})
	if err != nil || lim.TargetMarketCapUSD != 950_000_000 {
		t.Fatalf("UpdateSolanaTrigger(mcap) failed: %+v err=%v", lim, err)
	}

	// 3. Trailing Stop (5% trail = 500 bps): rises to $200 peak, then drops to $189 -> fires!
	trail, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID: "w1", Kind: TriggerKindTrailingStop, InputMint: solMint, OutputMint: usdcMint,
		TrackMint: solMint, AmountHuman: "2", TrailBps: 500, PeakPriceUSD: 150,
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(trailing): %v", err)
	}

	// 4. OCO (TP $220 / SL $170) + OTOCO (Entry <= $160 -> TP $210 / SL $145) + DCA (2 slices / 60s).
	oco, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID: "w1", Kind: TriggerKindOCO, InputMint: solMint, OutputMint: usdcMint,
		TrackMint: solMint, AmountHuman: "1", TakeProfitPriceUSD: 220, StopLossPriceUSD: 170,
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(oco): %v", err)
	}
	otoco, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID: "w1", Kind: TriggerKindOTOCO, InputMint: usdcMint, OutputMint: solMint,
		TrackMint: solMint, AmountHuman: "100", Direction: "below", TargetPriceUSD: 160,
		TakeProfitPriceUSD: 210, StopLossPriceUSD: 145,
	})
	if err != nil || otoco.Status != TriggerStatusWaitingEntry {
		t.Fatalf("CreateSolanaTrigger(otoco): %+v err=%v", otoco, err)
	}
	dca, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID: "w1", Kind: TriggerKindDCA, InputMint: usdcMint, OutputMint: solMint,
		TrackMint: solMint, AmountHuman: "25", TotalSlices: 2, IntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(dca): %v", err)
	}

	var fired []string
	execFn := func(_ context.Context, trig SolanaTrigger, leg, inMint, outMint, amt string) (string, error) {
		fired = append(fired, trig.Kind+":"+leg+":"+inMint+"->"+outMint)
		if trig.Kind == TriggerKindOTOCO && leg == "entry" {
			return "sig_" + trig.ID + "_" + leg + "|out=0.625", nil
		}
		return "sig_" + trig.ID + "_" + leg, nil
	}

	// Pass 1: SOL rallies to $200 (updates trailing peak -> $200), JUP MCap=$900M (fires limit!).
	sum1, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{
			solMint: {PriceUSD: 200},
			jupMint: {PriceUSD: 0.9, MarketCapUSD: 900_000_000},
		}
	}, execFn)
	if err != nil || sum1.Triggered != 1 {
		t.Fatalf("Pass 1 expected 1 trigger (limit mcap), got sum=%+v fired=%v err=%v", sum1, fired, err)
	}
	if len(alerts) != 1 || alerts[0].Title != "Solana trigger executed" || !strings.Contains(alerts[0].Body, "tx=sig_") {
		t.Errorf("expected exactly one structured trigger receipt, got %d", len(alerts))
	}
	trailGot, _ := svc.GetSolanaTrigger(ctx, trail.ID)
	if trailGot.PeakPriceUSD != 200 || trailGot.Status != TriggerStatusActive {
		t.Fatalf("expected trailing peak raised to 200, got %+v", trailGot)
	}

	// Pass 2: +65s later, SOL drops to $158 -> fires Trailing Stop (<=190), OCO SL (<=170), OTOCO Entry (<=160 -> armed_exit!), and DCA slice 1!
	now = now.Add(65 * time.Second)
	sum2, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{solMint: {PriceUSD: 158}}
	}, execFn)
	if err != nil || sum2.Triggered != 4 {
		t.Fatalf("Pass 2 expected 4 triggers (trailing, oco_sl, otoco_entry, dca_1), got sum=%+v fired=%v err=%v", sum2, fired, err)
	}
	ocoGot, _ := svc.GetSolanaTrigger(ctx, oco.ID)
	if ocoGot.Status != TriggerStatusFilled || ocoGot.TriggeredLeg != "stop_loss" {
		t.Fatalf("expected OCO filled on stop_loss, got %+v", ocoGot)
	}
	otocoGot, _ := svc.GetSolanaTrigger(ctx, otoco.ID)
	if otocoGot.Status != TriggerStatusArmedExit || otocoGot.TriggeredLeg != "entry" {
		t.Fatalf("expected OTOCO transitioned to armed_exit, got %+v", otocoGot)
	}

	// Pass 3: +65s later, SOL rallies to $215 -> fires OTOCO take_profit (swapping SOL -> USDC!) + DCA slice 2 (filled!).
	now = now.Add(65 * time.Second)
	sum3, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{solMint: {PriceUSD: 215}}
	}, execFn)
	if err != nil || sum3.Triggered != 2 {
		t.Fatalf("Pass 3 expected 2 triggers (otoco_tp, dca_2), got sum=%+v fired=%v err=%v", sum3, fired, err)
	}
	dcaGot, _ := svc.GetSolanaTrigger(ctx, dca.ID)
	if dcaGot.Status != TriggerStatusFilled || dcaGot.ExecutedSlices != 2 {
		t.Fatalf("expected DCA filled after 2 slices, got %+v", dcaGot)
	}

	// Pass 4: Global kill switch halts evaluation immediately.
	if _, err := svc.SetKillSwitch(ctx, true, "emergency", "owner"); err != nil {
		t.Fatalf("SetKillSwitch: %v", err)
	}
	sumKill, err := svc.EvaluateSolanaTriggers(ctx, nil, execFn)
	if err != nil || !sumKill.Halted {
		t.Fatalf("expected kill switch to halt trigger evaluation, got %+v err=%v", sumKill, err)
	}
}

func TestWave6ProSolanaOrderTypesLadderTWAPGridRatioGateAndEjector(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := int64(1_750_000_000)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(now, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	const (
		usdcMint = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
		tokMint  = "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN"
	)

	var execs []string
	execFn := func(_ context.Context, tr SolanaTrigger, leg, inMint, outMint, amt string) (string, error) {
		execs = append(execs, tr.Kind+":"+leg+":"+amt)
		if tr.Kind == TriggerKindGrid && strings.HasPrefix(leg, "grid_buy_") {
			return "sig-" + tr.Kind + "-" + leg + "|out=0.4", nil
		}
		return "sig-" + tr.Kind + "-" + leg, nil
	}

	// 1. Ladder + Auto-Breakeven SL: Rung 1 fills 40% @ $2.00 -> SL raises to $1.00 entry -> drop to $0.98 fires remaining 60%!
	lad, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID:            "wal-1",
		Kind:                TriggerKindLadder,
		InputMint:           tokMint,
		OutputMint:          usdcMint,
		TrackMint:           tokMint,
		AmountHuman:         "100",
		Direction:           "above",
		EntryPriceUSD:       1.00,
		StopLossPriceUSD:    0.80,
		MoveStopToBreakeven: true,
		LadderRungs: []TriggerRung{
			{TargetPriceUSD: 2.00, AllocationPct: 40},
			{TargetPriceUSD: 4.00, AllocationPct: 60},
		},
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(ladder): %v", err)
	}
	if _, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{tokMint: {PriceUSD: 2.10}}
	}, execFn); err != nil {
		t.Fatalf("Eval(ladder rung 1): %v", err)
	}
	gotLad, _ := svc.GetSolanaTrigger(ctx, lad.ID)
	if !gotLad.LadderRungs[0].Filled || gotLad.LadderRungs[1].Filled || gotLad.StopLossPriceUSD != 1.00 {
		t.Fatalf("expected rung 1 filled and SL raised to breakeven $1.00, got %+v", gotLad)
	}
	if _, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{tokMint: {PriceUSD: 0.98}}
	}, execFn); err != nil {
		t.Fatalf("Eval(ladder breakeven SL): %v", err)
	}
	gotLad, _ = svc.GetSolanaTrigger(ctx, lad.ID)
	if gotLad.Status != TriggerStatusFilled || gotLad.TriggeredLeg != "ladder_stop_loss" {
		t.Fatalf("expected ladder breakeven stop_loss fill, got %+v", gotLad)
	}

	// 2. TWAP / Randomized Iceberg (2 slices with 20% jitter).
	twap, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID:          "wal-1",
		Kind:              TriggerKindTWAP,
		InputMint:         usdcMint,
		OutputMint:        tokMint,
		TrackMint:         tokMint,
		AmountHuman:       "200",
		TotalSlices:       2,
		IntervalSeconds:   60,
		JitterPct:         20,
		MaxPriceImpactBps: 50,
		MevProtectMode:    "jito_turbo",
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(twap): %v", err)
	}
	now += 65
	if _, err := svc.EvaluateSolanaTriggers(ctx, nil, execFn); err != nil {
		t.Fatalf("Eval(twap 1): %v", err)
	}
	now += 75
	if _, err := svc.EvaluateSolanaTriggers(ctx, nil, execFn); err != nil {
		t.Fatalf("Eval(twap 2): %v", err)
	}
	gotTwap, _ := svc.GetSolanaTrigger(ctx, twap.ID)
	if gotTwap.Status != TriggerStatusFilled || gotTwap.ExecutedSlices != 2 {
		t.Fatalf("expected TWAP filled after 2 slices, got %+v", gotTwap)
	}

	// 3. Spot Range Grid Bot (100..200 across 5 levels => step $25).
	grid, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID:     "wal-1",
		Kind:         TriggerKindGrid,
		InputMint:    usdcMint,
		OutputMint:   tokMint,
		TrackMint:    tokMint,
		AmountHuman:  "50",
		GridLowerUSD: 100,
		GridUpperUSD: 200,
		GridLevels:   5,
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(grid): %v", err)
	}
	// Initialize at $150 (level 2), drop to $125 (buy L1), rally to $175 (sell L3).
	for _, px := range []float64{150, 125, 175} {
		p := px
		if _, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
			return map[string]SolanaPricePoint{tokMint: {PriceUSD: p}}
		}, execFn); err != nil {
			t.Fatalf("Eval(grid px=%v): %v", p, err)
		}
	}
	gotGrid, _ := svc.GetSolanaTrigger(ctx, grid.ID)
	if gotGrid.ExecutedSlices != 2 || gotGrid.LastGridIndex != 3 || gotGrid.Status != TriggerStatusActive {
		t.Fatalf("expected grid 2 crossings at idx 3 still active, got %+v", gotGrid)
	}

	// 4. Cross-Asset / BTC-Gated Conditional Order.
	gate, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID:       "wal-1",
		Kind:           TriggerKindRatioGate,
		InputMint:      usdcMint,
		OutputMint:     tokMint,
		TrackMint:      tokMint,
		AmountHuman:    "100",
		Direction:      "below",
		TargetPriceUSD: 1.00,
		GateMint:       "BTC",
		GateSymbol:     "BTC",
		GateDirection:  "above",
		GatePriceUSD:   95_000,
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(ratio_gate): %v", err)
	}
	// Token dips to $0.90 but BTC is only $90,000 -> MUST WAIT!
	_, _ = svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{tokMint: {PriceUSD: 0.90}, "BTC": {PriceUSD: 90_000}}
	}, execFn)
	gotGate, _ := svc.GetSolanaTrigger(ctx, gate.ID)
	if gotGate.Status != TriggerStatusActive {
		t.Fatalf("expected ratio_gate to wait while BTC < $95k, got %+v", gotGate)
	}
	// BTC breaks $96,000 while token <= $1.00 -> FIRES!
	_, _ = svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{tokMint: {PriceUSD: 0.95}, "BTC": {PriceUSD: 96_000}}
	}, execFn)
	gotGate, _ = svc.GetSolanaTrigger(ctx, gate.ID)
	if gotGate.Status != TriggerStatusFilled {
		t.Fatalf("expected ratio_gate to fill once BTC >= $95k, got %+v", gotGate)
	}

	// 5. Rug / Liquidity-Drop Ejector Seat.
	ej, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID:               "wal-1",
		Kind:                   TriggerKindEjector,
		InputMint:              tokMint,
		OutputMint:             usdcMint,
		TrackMint:              tokMint,
		AmountHuman:            "500",
		LiquidityDropPct:       25,
		EjectOnFreezeAuthority: true,
		MevProtectMode:         "helius_sender",
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(ejector): %v", err)
	}
	// First tick records $200k baseline liquidity.
	_, _ = svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{tokMint: {PriceUSD: 1.00, LiquidityUSD: 200_000}}
	}, execFn)
	// LP drops to $120k (-40% > 25% threshold) -> instant emergency exit!
	_, _ = svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{tokMint: {PriceUSD: 0.85, LiquidityUSD: 120_000}}
	}, execFn)
	gotEj, _ := svc.GetSolanaTrigger(ctx, ej.ID)
	if gotEj.Status != TriggerStatusFilled || gotEj.TriggeredLeg != "ejector_liquidity_drop" {
		t.Fatalf("expected ejector_liquidity_drop fill, got %+v", gotEj)
	}
}

func TestOTOCOAndGridSellLegUsesFilledOutputAmountNotQuoteUnits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Unix(1_750_000_000, 0).UTC()
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	const (
		usdcMint = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
		solMint  = "So11111111111111111111111111111111111111112"
	)

	// 1. OTOCO: spend 100 USDC to buy SOL at <= $160, acquiring 0.625 SOL;
	// exit leg MUST sell 0.625 SOL, NOT 100 SOL!
	otoco, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID:           "w1",
		Kind:               TriggerKindOTOCO,
		InputMint:          usdcMint,
		OutputMint:         solMint,
		TrackMint:          solMint,
		AmountHuman:        "100",
		Direction:          "below",
		TargetPriceUSD:     160,
		TakeProfitPriceUSD: 210,
		StopLossPriceUSD:   145,
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(otoco): %v", err)
	}

	// 2. Grid: 50 USDC per grid level buying SOL; sell leg MUST use acquired SOL (~0.4 SOL), NOT 50 SOL!
	grid, err := svc.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{
		WalletID:     "w1",
		Kind:         TriggerKindGrid,
		InputMint:    usdcMint,
		OutputMint:   solMint,
		TrackMint:    solMint,
		AmountHuman:  "50",
		GridLowerUSD: 100,
		GridUpperUSD: 200,
		GridLevels:   5,
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger(grid): %v", err)
	}

	type call struct {
		kind, leg, inMint, outMint, amt string
	}
	var calls []call
	execFn := func(_ context.Context, trig SolanaTrigger, leg, inMint, outMint, amt string) (string, error) {
		calls = append(calls, call{kind: trig.Kind, leg: leg, inMint: inMint, outMint: outMint, amt: amt})
		switch {
		case trig.Kind == "otoco" && leg == "entry":
			return "sig-otoco-entry|out=0.625", nil
		case trig.Kind == "grid" && strings.HasPrefix(leg, "grid_buy"):
			return "sig-grid-buy|out=0.4125", nil
		default:
			return "sig-" + trig.Kind + "-" + leg, nil
		}
	}

	// Tick 1: initialize grid at $150 (L2), trigger OTOCO entry at $150 (<= $160).
	if _, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{
			usdcMint: {PriceUSD: 1},
			solMint:  {PriceUSD: 150},
		}
	}, execFn); err != nil {
		t.Fatalf("eval tick 1: %v", err)
	}
	gotOtoco, _ := svc.GetSolanaTrigger(ctx, otoco.ID)
	if gotOtoco.Status != TriggerStatusArmedExit || gotOtoco.FilledOutputAmountHuman != "0.625" {
		t.Fatalf("expected otoco armed_exit with filledOutputAmountHuman=0.625, got %+v", gotOtoco)
	}

	// Tick 2: drop to $125 -> fires grid_buy (50 USDC -> 0.4 SOL), NOT otoco SL ($145)? Wait: $125 <= $145 fires otoco SL too!
	// Use $125 to test both otoco SL (using 0.625 SOL!) and grid_buy (acquiring 0.4 SOL).
	if _, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{
			usdcMint: {PriceUSD: 1},
			solMint:  {PriceUSD: 125},
		}
	}, execFn); err != nil {
		t.Fatalf("eval tick 2: %v", err)
	}

	// Tick 3: rally to $175 -> fires grid_sell (MUST use 0.4 SOL, not 50 SOL).
	if _, err := svc.EvaluateSolanaTriggers(ctx, func(_ context.Context, _ []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{
			usdcMint: {PriceUSD: 1},
			solMint:  {PriceUSD: 175},
		}
	}, execFn); err != nil {
		t.Fatalf("eval tick 3: %v", err)
	}

	gotGrid, _ := svc.GetSolanaTrigger(ctx, grid.ID)
	if gotGrid.ExecutedSlices != 2 {
		t.Fatalf("expected grid 2 slices, got %+v", gotGrid)
	}

	var sawOtocoExit, sawGridSell bool
	for _, c := range calls {
		if c.kind == "otoco" && c.leg == "stop_loss" {
			sawOtocoExit = true
			if c.inMint != solMint || c.outMint != usdcMint || c.amt != "0.625" {
				t.Fatalf("expected otoco exit to swap 0.625 SOL->USDC, got %+v", c)
			}
		}
		if c.kind == "grid" && strings.HasPrefix(c.leg, "grid_sell") {
			sawGridSell = true
			if c.inMint != solMint || c.outMint != usdcMint || c.amt != "0.4125" {
				t.Fatalf("expected grid_sell to swap 0.4125 SOL->USDC, got %+v", c)
			}
		}
	}
	if !sawOtocoExit || !sawGridSell {
		t.Fatalf("expected both otoco exit and grid_sell to fire, calls=%+v", calls)
	}
}
