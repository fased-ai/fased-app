//go:build fasedqa8

package wenmining

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

func TestQA8ReservedLane(t *testing.T) {
	for _, tc := range []struct {
		shards, requested uint8
		legs              int
		count             uint32
		busy, valid       bool
		ledger            string
	}{
		{8, 0, 5, 0, false, true, qa8.Ledger}, {8, 0, 5, 1019, false, true, qa8.Ledger},
		{8, 0, 5, 1020, false, false, qa8.Ledger}, {8, 0, 5, ^uint32(0), false, false, qa8.Ledger},
		{8, 0, 5, 0, true, false, qa8.Ledger}, {8, 1, 5, 0, false, false, qa8.Ledger},
		{8, 0, 4, 0, false, false, qa8.Ledger}, {4, 0, 5, 0, false, false, qa8.Ledger},
		{8, 0, 5, 0, false, false, onchain.WENMiningDevnetQALedgerID},
	} {
		rk := &onchain.WENMiningRoundAccount{ShardCount: tc.shards, Ledger: tc.ledger}
		sid, index, err := selectAvailableCommitShard(rk, map[uint8]*onchain.WENMiningRoundShardAccount{0: {Count: tc.count}}, tc.requested, false, tc.legs, map[uint8]bool{0: tc.busy})
		if (err == nil) != tc.valid || tc.valid && (sid != 0 || index != tc.count) {
			t.Errorf("case %+v: shard %v index %v err %v", tc, sid, index, err)
		}
	}
}

func TestQA8ReceiptDeployment(t *testing.T) {
	b := clusterBinding{Enabled: true, Cluster: "devnet", ProgramID: qa8.Program, LedgerID: qa8.Ledger, Mint: qa8.Mint, BTCMint: qa8.BTCMint}
	if !receiptProgram(b) {
		t.Fatal("missing private receipt path")
	}
	for _, mutate := range []func(*clusterBinding){
		func(x *clusterBinding) { x.ProgramID = onchain.WENMiningDevnetQAProgramID }, func(x *clusterBinding) { x.LedgerID = onchain.WENMiningDevnetQALedgerID },
		func(x *clusterBinding) { x.Mint = onchain.WENMiningDevnetQAMint }, func(x *clusterBinding) { x.BTCMint = "" }, func(x *clusterBinding) { x.Cluster = "mainnet-beta" },
	} {
		bad := b
		mutate(&bad)
		if receiptProgram(bad) {
			t.Fatal("accepted foreign receipt")
		}
	}
}

func TestQA8RevealSearchBounds(t *testing.T) {
	for _, tc := range []struct {
		first uint32
		want  int
	}{{0, 8}, {22, 8}, {122, 6}, {127, 1}, {128, 0}, {^uint32(0), 0}} {
		got := revealCandidatePages(tc.first)
		if len(got) != tc.want {
			t.Errorf("page %d got %v", tc.first, got)
		}
		for i, p := range got {
			if p != tc.first+uint32(i) || p >= 128 {
				t.Errorf("unexpected candidate %d", p)
			}
		}
	}
}
