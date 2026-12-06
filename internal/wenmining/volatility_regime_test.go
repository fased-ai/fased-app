package wenmining

import "testing"

func TestSelectVolatilityRegimeColdStartHysteresisAndCooldown(t *testing.T) {
	t.Parallel()
	t0 := int64(1_700_000_000)

	// Cold start (< 6 samples) -> standard (5/20).
	dCold := SelectVolatilityRegime(VolatilityRegimeState{}, 3.0, 5, t0)
	if dCold.Params.Tier != VolatilityStandard || dCold.Params.InnerBps != 5 || dCold.Params.OuterBps != 20 {
		t.Fatalf("unexpected cold start: %+v", dCold)
	}

	// Initial >= 6 samples in calm band -> calm (4/15).
	dCalm := SelectVolatilityRegime(VolatilityRegimeState{}, 4.2, 6, t0)
	if !dCalm.Changed || dCalm.Params.Tier != VolatilityCalm || dCalm.Params.InnerBps != 4 || dCalm.Params.OuterBps != 15 {
		t.Fatalf("expected calm on initial low vol, got %+v", dCalm)
	}

	// Cooldown (< 21600s) prevents shifting even when vol spikes to high_vol band.
	dCooldown := SelectVolatilityRegime(dCalm.NextState, 30.0, 12, t0+3600)
	if dCooldown.Changed || dCooldown.Params.Tier != VolatilityCalm {
		t.Fatalf("expected cooldown hold, got %+v", dCooldown)
	}

	// Deadband after cooldown: 6.5 bps does not yet cross 6.8 enter threshold from calm -> holds calm.
	t1 := t0 + volatilityCooldownSec + 10
	dHold := SelectVolatilityRegime(dCalm.NextState, 6.5, 12, t1)
	if dHold.Changed || dHold.Params.Tier != VolatilityCalm {
		t.Fatalf("expected hysteresis hold at 6.5 bps from calm, got %+v", dHold)
	}

	// Crossing 6.8 enters standard (5/20).
	dStd := SelectVolatilityRegime(dHold.NextState, 7.0, 12, t1)
	if !dStd.Changed || dStd.Params.Tier != VolatilityStandard || dStd.Params.InnerBps != 5 || dStd.Params.OuterBps != 20 {
		t.Fatalf("expected calm -> standard at 7.0 bps, got %+v", dStd)
	}

	// Crossing 13.2 enters elevated (8/30) after cooldown.
	t2 := t1 + volatilityCooldownSec + 10
	dElev := SelectVolatilityRegime(dStd.NextState, 14.0, 12, t2)
	if !dElev.Changed || dElev.Params.Tier != VolatilityElevated || dElev.Params.InnerBps != 8 || dElev.Params.OuterBps != 30 {
		t.Fatalf("expected elevated (8/30), got %+v", dElev)
	}

	// Crossing 24.0 enters high_vol (12/45) after cooldown.
	t3 := t2 + volatilityCooldownSec + 10
	dHigh := SelectVolatilityRegime(dElev.NextState, 25.5, 12, t3)
	if !dHigh.Changed || dHigh.Params.Tier != VolatilityHighVol || dHigh.Params.InnerBps != 12 || dHigh.Params.OuterBps != 45 {
		t.Fatalf("expected high_vol (12/45), got %+v", dHigh)
	}

	// Exiting high_vol allows <= 20.0 bps: 20.5 holds high_vol; 20.0 drops to elevated.
	t4 := t3 + volatilityCooldownSec + 10
	dHoldHigh := SelectVolatilityRegime(dHigh.NextState, 20.5, 12, t4)
	if dHoldHigh.Changed || dHoldHigh.Params.Tier != VolatilityHighVol {
		t.Fatalf("expected high_vol hold at 20.5 bps, got %+v", dHoldHigh)
	}
	dDropElev := SelectVolatilityRegime(dHoldHigh.NextState, 20.0, 12, t4)
	if !dDropElev.Changed || dDropElev.Params.Tier != VolatilityElevated {
		t.Fatalf("expected drop to elevated at 20.0 bps, got %+v", dDropElev)
	}
}

func TestComputeRealizedVolBpsUsesMedianAbsReturn(t *testing.T) {
	t.Parallel()
	bars := []CandleBar{
		{Open: 10000, Close: 10004}, // 4 bps
		{Open: 10000, Close: 9995},  // 5 bps
		{Open: 10000, Close: 10006}, // 6 bps
		{Open: 10000, Close: 10008}, // 8 bps
		{Open: 10000, Close: 10150}, // 150 bps outlier
	}
	vol, n := ComputeRealizedVolBps(bars)
	if n != 5 {
		t.Fatalf("expected 5 samples, got %d", n)
	}
	if vol < 5.99 || vol > 6.01 {
		t.Fatalf("expected median(|ret|) = 6.0 bps (ignoring outlier spike), got %.4f", vol)
	}
}
