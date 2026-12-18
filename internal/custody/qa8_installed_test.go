//go:build fasedqa8 && linux

package custody

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

// The outer test namespace contains only a disposable validator and QA8 pair.
// Test credentials never enter this process. Use a new store for each test.
func TestQA8InstalledCommit(t *testing.T) {
	path := os.Getenv("FASED_QA8_TEST_SOCK")
	if path == "" {
		t.Skip("requires disposable isolated QA8 launcher")
	}
	links, err := net.Interfaces()
	match, _ := filepath.Match("/tmp/qa8-*/ipc/app.sock", path)
	if !match || err != nil || len(links) != 1 || links[0].Flags&net.FlagLoopback == 0 || os.Geteuid() == 0 {
		t.Fatal("private test namespace required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	cli, err := NewSocketClient(path)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	status, err := cli.SecurityStatus(ctx)
	if err != nil || !status.ProcessIsolated || status.MiningCompatibility.Check() != nil {
		t.Fatal("signer handshake failed", err)
	}
	before, err := cli.ListWallets(ctx)
	if err != nil || len(before) != 0 {
		t.Fatal("expected empty synthetic wallet store", err)
	}
	w, err := cli.CreateNativeWalletWithOptions(ctx, NativeWalletCreateOptions{Name: "Synthetic QA8", Role: RoleMining, PrimaryRPCURL: qa8.RPC, ReadyDefaults: true})
	if err != nil {
		t.Fatal("wallet", err)
	}
	rpc := func(method string, args []any, dst any) {
		t.Helper()
		if _, e := rpcJSONCall(ctx, nil, qa8.RPC, method, args, dst); e != nil {
			t.Fatal(method, e)
		}
	}
	final := func(sig string) {
		if sig == "" {
			t.Fatal("missing signature")
		}
		for ctx.Err() == nil {
			var v struct {
				Value []*struct {
					Err                any
					ConfirmationStatus string
				}
			}
			rpc("getSignatureStatuses", []any{[]string{sig}}, &v)
			if len(v.Value) == 1 && v.Value[0] != nil {
				if v.Value[0].Err != nil {
					t.Fatal("transaction failed", v.Value[0].Err)
				}
				if v.Value[0].ConfirmationStatus == "finalized" {
					return
				}
			}
			time.Sleep(400 * time.Millisecond)
		}
		t.Fatal("finalization timeout")
	}
	var sig string
	rpc("requestAirdrop", []any{w.PublicKey, 300000000}, &sig)
	final(sig)
	m := WENMiningRequest{RoundSlot: 2, ShardID: 0, StrategyID: "wide"}
	for i := range 5 {
		m.CommitItems = append(m.CommitItems, WENMiningCommitItem{EntryIndex: uint32(i), Nonce: uint64(i + 1), AmountLamports: 12000000, Selection: uint8(i), SaltHex: fmt.Sprintf("%064x", i+1)})
	}
	rev, err := cli.PrepareReview(ctx, PrepareReviewRequest{WalletID: w.ID, Operation: MiningOpCommit, IsBotOrAuto: true, WENMining: &m})
	if err != nil {
		t.Fatal("prepare", err)
	}
	entry, err := cli.ExecuteNativeReview(ctx, w.ID, rev.ID, "task:tsk-mine-1")
	if err != nil {
		t.Fatal("execute", err)
	}
	final(entry.TxSignature)
	round, err := onchain.WENMiningRoundPDA(qa8.Program, qa8.Ledger, 2)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := onchain.WENMiningShardPagePDA(qa8.Program, round, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var a struct{ Value *qaAccount }
	rpc("getAccountInfo", []any{addr, map[string]string{"commitment": "finalized", "encoding": "base64"}}, &a)
	b, err := a.Value.unpack(qa8.Program, false)
	if err != nil {
		t.Fatal(err)
	}
	page, err := onchain.DecodeWENMiningPage(b)
	if err != nil || len(page.Rows) != 5 {
		t.Fatal("page", err, len(page.Rows))
	}
	for i, r := range page.Rows {
		if r.Owner != w.PublicKey || r.Nonce != uint64(i+1) || r.Amount != 12000000 {
			t.Fatal("finalized row mismatch", i)
		}
	}
	t.Log("finalized round 2, shard 0, five distinct nonces, 60000000 synthetic lamports")
}
