package trade

import (
	"context"
	"testing"
	"time"
)

func TestSolanaSovereignTriggersLimitTrailingOCOOTOCODCAAndKillSwitch(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_750_000_000, 0).UTC()
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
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
