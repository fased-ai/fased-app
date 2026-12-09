package trade

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPR5A2TriggerSlippageCeilingAndOnchainReconcile(t *testing.T) {
	t.Parallel()
	nowSec := int64(1_700_000_000)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(nowSec, 0) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// 1. Slippage up to 2500 bps accepted; 2501 bps rejected.
	okTrig, err := svc.CreateSolanaTrigger(t.Context(), CreateSolanaTriggerRequest{
		WalletID:       "wal_1",
		Kind:           TriggerKindLimit,
		Engine:         TriggerEngineLocal,
		InputMint:      "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
		OutputMint:     "So11111111111111111111111111111111111111112",
		AmountHuman:    "10",
		SlippageBps:    2500,
		TargetPriceUSD: 140,
	})
	if err != nil || okTrig.SlippageBps != 2500 {
		t.Fatalf("expected 2500 bps trigger accepted, got %+v err=%v", okTrig, err)
	}
	if _, err := svc.CreateSolanaTrigger(t.Context(), CreateSolanaTriggerRequest{
		WalletID:       "wal_1",
		Kind:           TriggerKindLimit,
		Engine:         TriggerEngineLocal,
		InputMint:      "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
		OutputMint:     "So11111111111111111111111111111111111111112",
		AmountHuman:    "10",
		SlippageBps:    2501,
		TargetPriceUSD: 140,
	}); err == nil {
		t.Fatal("expected 2501 bps slippage to be rejected")
	}

	// 2. ReconcileOnchainSolanaTriggers transitions filled, cancelled, expired, and leaves transient errors active.
	makeOnchain := func(orderKey string, exp int64) SolanaTrigger {
		tr, cErr := svc.CreateSolanaTrigger(t.Context(), CreateSolanaTriggerRequest{
			WalletID:           "wal_1",
			Kind:               TriggerKindLimit,
			Engine:             TriggerEngineOnchainJupV1,
			InputMint:          "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
			OutputMint:         "So11111111111111111111111111111111111111112",
			AmountHuman:        "25",
			TargetPriceUSD:     130,
			OnchainOrderPubkey: orderKey,
			ExpiresAt:          exp,
		})
		if cErr != nil {
			t.Fatal(cErr)
		}
		return tr
	}
	trFill := makeOnchain("ord_fill", 0)
	trCancel := makeOnchain("ord_cancel", 0)
	trExp := makeOnchain("ord_exp", nowSec-10)
	trKeep := makeOnchain("ord_keep", 0)

	n, err := svc.ReconcileOnchainSolanaTriggers(t.Context(), func(_ context.Context, tr SolanaTrigger) (string, string, string, error) {
		switch tr.OnchainOrderPubkey {
		case "ord_fill":
			return TriggerStatusFilled, "sig_fill_1", "", nil
		case "ord_cancel":
			return TriggerStatusCancelled, "sig_cancel_1", "cancelled on-chain", nil
		case "ord_exp":
			return "", "", "", nil // Should auto-expire via ExpiresAt <= nowSec
		case "ord_keep":
			return "", "", "", errors.New("rpc timeout")
		}
		return "", "", "", nil
	})
	if err != nil || n != 3 {
		t.Fatalf("expected 3 reconciled onchain triggers, got n=%d err=%v", n, err)
	}

	list, err := svc.ListSolanaTriggers(t.Context(), "wal_1", "")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]SolanaTrigger{}
	for _, tr := range list {
		byID[tr.ID] = tr
	}
	if byID[trFill.ID].Status != TriggerStatusFilled || byID[trFill.ID].LastTxSignature != "sig_fill_1" {
		t.Fatalf("expected trFill filled with sig_fill_1, got %+v", byID[trFill.ID])
	}
	if byID[trCancel.ID].Status != TriggerStatusCancelled {
		t.Fatalf("expected trCancel cancelled, got %+v", byID[trCancel.ID])
	}
	if byID[trExp.ID].Status != TriggerStatusExpired {
		t.Fatalf("expected trExp expired, got %+v", byID[trExp.ID])
	}
	if byID[trKeep.ID].Status != TriggerStatusActive {
		t.Fatalf("expected transient error trigger to stay active, got %+v", byID[trKeep.ID])
	}
}
