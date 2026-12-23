package trade

import (
	"context"
	"errors"
	"strings"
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
			return TriggerStatusExpired, "", "verified expiry", nil
		case "ord_keep":
			return "", "", "", errors.New("rpc timeout")
		}
		return "", "", "", nil
	})
	if err == nil || !strings.Contains(err.Error(), "rpc timeout") || n != 3 {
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

func TestFinancialBoundaryTriggerIdentity(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	req := CreateSolanaTriggerRequest{WalletID: "wal_1", Kind: TriggerKindLimit, Engine: TriggerEngineOnchainJupV1, InputMint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", OutputMint: "So11111111111111111111111111111111111111112", AmountHuman: "25", TargetPriceUSD: 130, OnchainOrderPubkey: "order"}
	tr, err := s.CreateSolanaTrigger(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := s.CreateSolanaTrigger(ctx, req); e == nil {
		t.Error("one escrow created two records")
	}
	if n, e := s.ReconcileOnchainSolanaTriggers(ctx, func(context.Context, SolanaTrigger) (string, string, string, error) {
		return TriggerStatusFilled, "", "", nil
	}); n != 0 || !errors.Is(e, ErrExecutionUncertain) {
		t.Errorf("unverified fill %d %v", n, e)
	}
	if _, e := s.CancelSolanaTrigger(ctx, tr.ID); e == nil {
		t.Error("on-chain order cancelled without provider evidence")
	}
}

func TestFinancialBoundaryEscrowRestart(t *testing.T) {
	ctx, cfg := t.Context(), reservationConfig(t)
	open := func() *Service {
		svc, e := NewService(cfg)
		if e != nil {
			t.Fatal(e)
		}
		return svc
	}
	s := open()
	defer func() { s.Close() }()
	req := CreateSolanaTriggerRequest{WalletID: "wal_1", Cluster: "devnet", Kind: TriggerKindLimit, Engine: TriggerEngineOnchainJupV1, InputMint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", OutputMint: "So11111111111111111111111111111111111111112", AmountHuman: "25", TargetPriceUSD: 130, OnchainOrderPubkey: "escrow-1"}
	calls := 0
	unknown := func(context.Context) (string, bool, error) {
		calls++
		rows, e := s.ListSolanaTriggers(ctx, req.WalletID, "")
		if e != nil || len(rows) != 1 || rows[0].PendingAction != "create" || rows[0].OnchainOrderPubkey != req.OnchainOrderPubkey {
			t.Fatal("not recorded before dispatch", rows, e)
		}
		return "", false, ErrExecutionUncertain
	}
	tr, e := s.ExecuteEscrow(ctx, req, "", unknown)
	if !errors.Is(e, ErrExecutionUncertain) || tr.ID == "" {
		t.Fatal(tr, e)
	}
	s.Close()
	s = open()
	other := req
	other.OnchainOrderPubkey = "escrow-2"
	for _, q := range []CreateSolanaTriggerRequest{req, other} {
		if _, e = s.ExecuteEscrow(ctx, q, "", unknown); !errors.Is(e, ErrExecutionUncertain) || calls != 1 {
			t.Fatal(e, calls)
		}
	}
	apply := func(state, sig string, want int) {
		t.Helper()
		n, err := s.ReconcileOnchainSolanaTriggers(ctx, func(context.Context, SolanaTrigger) (string, string, string, error) { return state, sig, "", nil })
		if n != want || err != nil {
			t.Fatal(state, n, err)
		}
	}
	apply("", "", 0)
	apply(TriggerStatusActive, "", 1)
	apply(TriggerStatusActive, "", 0)
	broadcast := func(context.Context) (string, bool, error) { calls++; return "cancel-sig", false, nil }
	tr, e = s.ExecuteEscrow(ctx, req, tr.ID, broadcast)
	if e != nil || tr.PendingAction != "cancel" || tr.Status != TriggerStatusActive {
		t.Fatal(tr, e)
	}
	s.Close()
	s = open()
	if _, err := s.ExecuteEscrow(ctx, req, tr.ID, broadcast); !errors.Is(err, ErrExecutionUncertain) || calls != 2 {
		t.Fatal(err, calls)
	}
	apply(TriggerStatusActive, "", 0)
	apply(TriggerStatusFilled, "fill", 1)
	apply(TriggerStatusCancelled, "cancel-sig", 0)
	got, e := s.GetSolanaTrigger(ctx, tr.ID)
	if e != nil || got.PendingAction != "" || got.LastTxSignature != "fill" || got.Status != TriggerStatusFilled {
		t.Fatal(got, e)
	}
	if _, e := s.SetKillSwitch(ctx, true, "stop", "owner"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.ExecuteEscrow(ctx, other, "", broadcast); !errors.Is(e, ErrKillSwitchActive) || calls != 2 {
		t.Fatal(e, calls)
	}
}

func TestFinancialBoundaryEscrowCommitFailure(t *testing.T) {
	ctx, cfg := t.Context(), reservationConfig(t)
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { s.Close() }()
	req := CreateSolanaTriggerRequest{WalletID: "w", Kind: TriggerKindLimit, Engine: TriggerEngineOnchainJupV1, InputMint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", OutputMint: "So11111111111111111111111111111111111111112", AmountHuman: "25", TargetPriceUSD: 130, OnchainOrderPubkey: "order"}
	calls := 0
	send := func(context.Context) (string, bool, error) { calls++; s.Close(); return "create", true, nil }
	tr, e := s.ExecuteEscrow(ctx, req, "", send)
	if !errors.Is(e, ErrExecutionUncertain) {
		t.Fatal(e)
	}
	next, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	s = next
	if _, e = s.ExecuteEscrow(ctx, req, "", send); !errors.Is(e, ErrExecutionUncertain) || calls != 1 {
		t.Fatal(e, calls)
	}
	if n, e := s.ReconcileOnchainSolanaTriggers(ctx, func(context.Context, SolanaTrigger) (string, string, string, error) {
		return TriggerStatusFilled, "receipt", "", nil
	}); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	got, e := s.GetSolanaTrigger(ctx, tr.ID)
	if e != nil || got.LastTxSignature != "receipt" || got.PendingAction != "" {
		t.Fatal(got, e)
	}
}
