//go:build fasedqa8

package wenmining

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/fased-ai/fased-app/internal/qa8"
)

func TestQA8PrivateFinalizedReceipt(t *testing.T) {
	path := os.Getenv("FASED_QA8_FINALIZED_COMMIT")
	if path == "" {
		t.Skip("requires a private finalized Wide commit fixture")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var x pageTransaction
	if err = json.Unmarshal(raw, &x); err != nil {
		t.Fatal(err)
	}
	b := clusterBinding{Enabled: true, Cluster: "devnet", ProgramID: qa8.Program, LedgerID: qa8.Ledger, Mint: qa8.Mint, BTCMint: qa8.BTCMint}
	r := ExecutionReceipt{Cluster: b.Cluster, RoundSlot: 1, Signature: x.Transaction.Signatures[0], Kind: "commit", Status: "confirmed"}
	pub := x.Transaction.Message.AccountKeys[0]
	got, ok := proveExecution(raw, b, pub, r)
	if !ok || got.Fee != 5000 || got.Committed != 60000000 || got.Deposit != 17594880 {
		t.Fatalf("wrong private receipt: %v, fee %d, committed %d, rent %d", ok, got.Fee, got.Committed, got.Deposit)
	}
	ix := x.Transaction.Message.Instructions[1]
	ix.Accounts[7], ix.Accounts[12] = ix.Accounts[12], ix.Accounts[7]
	bad, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok = proveExecution(bad, b, pub, r); ok {
		t.Fatal("accepted a substituted nonce account")
	}
}

// Opt in with synthetic public transaction references collected from the
// installed pair. The RPC endpoint is immutable. Use a new scratch database.
func TestQA8InstalledTransactionRead(t *testing.T) {
	path := os.Getenv("FASED_QA8_RECEIPT_REFERENCES")
	if path == "" {
		t.Skip("requires the isolated validator and its synthetic signer references")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var refs []struct{ Owner, Signature, Kind string }
	if err := json.Unmarshal(raw, &refs); err != nil || len(refs) == 0 {
		t.Fatal("missing references")
	}
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), RequireActivation: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	b := clusterBinding{Enabled: true, Cluster: "devnet", ProgramID: qa8.Program, LedgerID: qa8.Ledger, Mint: qa8.Mint, BTCMint: qa8.BTCMint}
	wallets := map[string]int{}
	for _, r := range refs {
		if r.Owner == "" || r.Signature == "" || (r.Kind != "commit" && r.Kind != "reveal" && r.Kind != "close_nonce") {
			t.Fatal("unexpected reference")
		}
		e.recordEntry(ctx, r.Owner, b.Cluster, 1, 0, 0, 0, 1, false, false, r.Kind, nil, "", 0, 0, 0, "", r.Signature, "confirmed")
		wallets[r.Owner]++
	}
	var fees, deposit, refund uint64
	for pub, n := range wallets {
		w := historyWallet{id: pub, pub: pub}
		for left := n; left > 0; left -= 2 {
			if got := e.recoverExecutionReceipts(ctx, b, w, 100, 2, e.callSolanaRPCForCluster); got != min(2, left) {
				t.Fatalf("invalid read count %d", got)
			}
		}
		for _, r := range e.executionReceipts(ctx, b, w) {
			if r.Fee == 0 || r.Slot == 0 {
				t.Fatalf("missing finalized %s receipt", r.Kind)
			}
			fees += r.Fee
			deposit += r.Deposit
			refund += r.Refund
		}
		if got := e.recoverExecutionReceipts(ctx, b, w, 2000, 2, e.callSolanaRPCForCluster); got != 0 {
			t.Fatal("repeated a verified read")
		}
	}
	t.Logf("transactions=%d wallets=%d fees=%d rent=%d refunded=%d", len(refs), len(wallets), fees, deposit, refund)
}
