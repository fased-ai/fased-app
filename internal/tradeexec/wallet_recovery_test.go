package tradeexec

import (
	"context"
	"errors"
	"testing"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestTransferFeesAndBalance(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "x", Cluster: "devnet", Direction: "out", Status: "confirmed", BlockTime: 1700000000, SOLDeltaLamports: -1000005000, OwnerPaidFee: true, FeeLamports: 5000}
	got := accounting.WalletEffects("a", "devnet", nil, []custody.OnchainTxRecord{tx, tx})
	if len(got) != 1 || len(got[0].Postings) != 2 {
		t.Fatalf("missing fee + transfer %v", got)
	}
	if p := accounting.WalletBasis(onchain.SOL, "a", got); len(p.Movements) != 0 || p.TotalSold != 0 {
		t.Fatal("withdrawal became a sale", p)
	}
	tx.Status = "failed"
	tx.Error = "reverted"
	tx.SOLDeltaLamports = -5000
	got = accounting.WalletEffects("a", "devnet", nil, []custody.OnchainTxRecord{tx})
	if len(got) != 1 || len(got[0].Postings) != 1 || got[0].Postings[0] != (trade.Posting{Asset: onchain.SOL, From: "wallet:a", To: "fee", Units: "0.000005"}) {
		t.Fatal("missing failed transaction fee", got)
	}
}

func TestWalletOpeningInventory(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "buy", Status: "confirmed", Cluster: "devnet", BlockTime: 1700000000, Direction: "swap", TokenDeltas: []custody.OnchainTokenDelta{{Mint: "tok", DeltaHuman: "3", Opening: "0", Closing: "3"}, {Mint: onchain.USDC, DeltaHuman: "-15", Opening: "16", Closing: "1"}}}
	out := custody.OnchainTxRecord{Signature: "transfer", Status: "confirmed", Cluster: "devnet", BlockTime: 1700000001, Direction: "out", TokenDeltas: []custody.OnchainTokenDelta{{Mint: "tok", DeltaHuman: "-2", Opening: "3", Closing: "1"}}}
	effects := accounting.WalletEffects("a", "devnet", nil, []custody.OnchainTxRecord{out, tx, out})
	got := accounting.WalletBasis("tok", "a", effects)
	if got.NetPosition != 1 || got.TotalBought != 3 || got.TotalSold != 0 || got.RealizedPnLUSD != 0 || got.CostBasisUSD != 5 {
		t.Fatal("transfer inflated position", got)
	}
}

func TestWalletOpeningBalanceProofAndGap(t *testing.T) {
	a := custody.OnchainTxRecord{Signature: "sig", Cluster: "devnet", Status: "confirmed", Direction: "out", BlockTime: 1700000000, OwnerPaidFee: true, FeeLamports: 5000, SOLDeltaLamports: -1000005000, OpeningSOL: "2", ClosingSOL: "0.999995"}
	b := custody.OnchainTxRecord{Signature: "fee", Cluster: "devnet", Status: "failed", BlockTime: 1700000001, OwnerPaidFee: true, FeeLamports: 5000, SOLDeltaLamports: -5000, OpeningSOL: "0.999995", ClosingSOL: "0.999990"}
	effects := accounting.WalletEffects("alice", "devnet", nil, []custody.OnchainTxRecord{b, a, a})
	report := accounting.WalletStatement(effects)
	if len(report) != 1 || !report[0].Reconciled || report[0].Opening != "2" || report[0].Closing != "0.999990" || report[0].Fees != "0.00001" || report[0].Net != "-1.00001" || report[0].TransferOut != "1" {
		t.Fatal(report)
	}
	b.OpeningSOL = "1"
	if accounting.WalletStatement(accounting.WalletEffects("alice", "devnet", nil, []custody.OnchainTxRecord{a, b}))[0].Reconciled {
		t.Fatal("balance gap ignored")
	}
	in := custody.OnchainTxRecord{Signature: "sig", Cluster: "devnet", Status: "confirmed", Direction: "in", BlockTime: 1700000000, SOLDeltaLamports: 1000000000, OpeningSOL: "0", ClosingSOL: "1"}
	recipient := accounting.WalletEffects("bob", "devnet", nil, []custody.OnchainTxRecord{in})
	if len(recipient) != 1 || recipient[0].Postings[0].From != "transfer:devnet:sig" || recipient[0].Postings[0].To != "wallet:bob" {
		t.Fatal(recipient)
	}
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for range 2 {
		if err = svc.RecordEffects(t.Context(), append(effects, recipient...)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWalletOpeningConflictingEvidence(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "x", Cluster: "devnet", Direction: "out", Status: "confirmed", BlockTime: 1700000000, SOLDeltaLamports: -1000005000, OwnerPaidFee: true, FeeLamports: 5000, OpeningSOL: "2", ClosingSOL: "0.999995"}
	other := tx
	other.SOLDeltaLamports = -2000005000
	if got := accounting.WalletEffects("w", "devnet", nil, []custody.OnchainTxRecord{tx, other}); len(got) != 0 {
		t.Fatal("contradictory cache rows accepted", got)
	}
}

func TestLinkedSwapLedgerDelivery(t *testing.T) {
	const mint = "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN"
	ctx := t.Context()
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	tr, err := svc.CreateSolanaTrigger(ctx, trade.CreateSolanaTriggerRequest{WalletID: "w", Cluster: "devnet", Kind: trade.TriggerKindOTOCO, InputMint: onchain.USDC, OutputMint: mint, TrackMint: mint, AmountHuman: "10", Direction: "below", TargetPriceUSD: 110, TakeProfitPriceUSD: 150, StopLossPriceUSD: 70})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	prices := func(context.Context, []string) map[string]trade.SolanaPricePoint {
		return map[string]trade.SolanaPricePoint{mint: {PriceUSD: 100}}
	}
	execute := func(context.Context, trade.SolanaTrigger, string, string, string, string) (string, error) {
		calls++
		return "sig", trade.ErrExecutionUncertain
	}
	if _, err = svc.EvaluateSolanaTriggers(ctx, prices, execute); err != nil {
		t.Fatal(err)
	}
	entry := custody.LedgerEntry{ID: "entry", Cluster: "devnet", WalletID: "w", TxSignature: "sig", State: custody.LedgerConfirmed, Operation: "jupiter.swap", Mint: onchain.USDC, OutputMint: mint, QuotedOutRaw: 999, CreatedAt: tr.CreatedAt}
	other := entry
	other.Operation = "unrelated.swap"
	if err = ReconcileWalletEntry(ctx, svc, other, func(context.Context, string, int) ([]custody.OnchainTxRecord, error) {
		t.Fatal("unrelated ledger operation reached swap recovery")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	missing := func(context.Context, string, int) ([]custody.OnchainTxRecord, error) {
		return nil, errors.New("unavailable")
	}
	if err = ReconcileWalletEntry(ctx, svc, entry, missing); !errors.Is(err, trade.ErrExecutionUncertain) {
		t.Fatalf("cache failure: %v", err)
	}
	read := func(ctx context.Context, id string, n int) ([]custody.OnchainTxRecord, error) {
		if id != "w" || n != 500 {
			t.Fatal(id, n)
		}
		return []custody.OnchainTxRecord{{Cluster: "devnet", Signature: "sig", Direction: "swap", Status: "confirmed", BlockTime: tr.CreatedAt, TokenDeltas: []custody.OnchainTokenDelta{{Mint: onchain.USDC, DeltaHuman: "-10"}, {Mint: mint, DeltaHuman: "+0.099"}}}}, nil
	}
	if err = ReconcileWalletEntry(ctx, svc, entry, read); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.EvaluateSolanaTriggers(ctx, prices, execute); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetSolanaTrigger(ctx, tr.ID)
	if err != nil || got.FilledOutputAmountHuman != "0.099" || got.Status != trade.TriggerStatusPaused || calls != 1 {
		t.Fatal(got.FilledOutputAmountHuman, got.Status, calls, err)
	}
}

func TestPortfolioPostingReplayAndScope(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "in", Status: "confirmed", Cluster: "mainnet-beta", BlockTime: 1700000000, Direction: "in", SOLDeltaLamports: 1000000000}
	rows := accounting.WalletEffects("a", tx.Cluster, nil, []custody.OnchainTxRecord{tx})
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	both := append(rows, rows...)
	pos := accounting.WalletBasis(onchain.SOL, "a", both)
	if pos.NetPosition != 1 || len(pos.Inventory) != 1 {
		t.Errorf("duplicate transfer in holdings: %+v", pos)
	}
	if stm := accounting.WalletStatement(both); len(stm) != 1 || stm[0].TransferIn != "1" {
		t.Errorf("transfer in statement: %+v", stm)
	}
	tx.Cluster = "devnet"
	both = append(both, accounting.WalletEffects("a", tx.Cluster, nil, []custody.OnchainTxRecord{tx})...)
	if p := accounting.WalletBasis(onchain.SOL, "a", both); p.NetPosition != 0 {
		t.Errorf("mixed network valuation: %+v", p)
	}
}
