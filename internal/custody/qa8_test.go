//go:build fasedqa8

package custody

import (
	"bytes"
	"context"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestQA8CompilerIsolation(t *testing.T) {
	m := preparedMiningDetails{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, RoundSlot: 1}
	for i := range 5 {
		m.CommitItems = append(m.CommitItems, preparedMiningCommitItem{Selection: uint8(i), EntryIndex: uint32(i), Nonce: uint64(i + 1), AmountLamports: 12000000, Salt: [32]byte{byte(i + 1)}})
	}
	build := func(m preparedMiningDetails) error {
		msg, err := buildMiningReviewMessage([32]byte{5}, [32]byte{4}, 1000, MiningOpCommit, m)
		if err == nil && !bytes.Contains(msg, []byte{'L', 'V', '1', 'X', onchain.WENMiningVersion, 56}) {
			t.Fatal("missing wide instruction")
		}
		return err
	}
	if build(m) == nil {
		t.Fatal("accepted the four-shard QA deployment")
	}
	m.ProgramID = "1111111QLbz7JHiBTspS962RLKV8GndWFwiEaqKM"
	m.LedgerID = "7VbniLquoBYFS6dqNP2UhjBrnzSjMrdaVW8oQuwsF3dp"
	if err := build(m); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*preparedMiningDetails){
		func(x *preparedMiningDetails) { x.ShardID = 1 }, func(x *preparedMiningDetails) { x.Cluster = "mainnet-beta" },
		func(x *preparedMiningDetails) { x.PrependOpenRound = true }, func(x *preparedMiningDetails) { x.CommitItems = x.CommitItems[:4] },
		func(x *preparedMiningDetails) { x.LedgerID = onchain.WENMiningDevnetLedgerID },
	} {
		bad := m
		mutate(&bad)
		if build(bad) == nil {
			t.Fatal("unsafe QA scope")
		}
	}
}
func TestQA8NoPublicOrFallbackRPC(t *testing.T) {
	for _, route := range [][2]string{{OfficialDevnetRPC, ""}, {OfficialMainnetRPC, ""}, {"http://127.0.0.1:27891", OfficialDevnetRPC}} {
		if _, _, _, err := VerifyAndPinRPC(context.Background(), nil, route[0], route[1], "", false); err == nil {
			t.Fatal("accepted public or fallback RPC")
		}
	}
}

func TestQA8PrivatePayoutScope(t *testing.T) {
	for _, op := range []string{MiningOpClaimSat, MiningOpClaimSatBatch, MiningOpClaimBtc, MiningOpClaimBtcBatch, MiningOpCloseNonce} {
		if !qaOperation(op) {
			t.Errorf("private mining lifecycle action denied: %s", op)
		}
	}
	for _, op := range []string{"solana.nativeTransfer", MiningOpClaimStaking, MiningOpReclaimLp, "mining.wen.open_round"} {
		if qaOperation(op) {
			t.Errorf("unexpected action: %s", op)
		}
	}
}
