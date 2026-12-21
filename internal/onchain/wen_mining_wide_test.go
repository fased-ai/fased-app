package onchain

import (
	"bytes"
	"testing"
)

func TestWideCandidateBounds(t *testing.T) {
	p := WENMiningCommitBatchParams{ProgramID: WENMiningDevnetProgramID, LedgerID: WENMiningDevnetLedgerID, Slot: 1, Owner: [32]byte{1}}
	for i := range 5 {
		p.Legs = append(p.Legs, WENMiningCommitLeg{EntryIndex: 1019 + uint32(i), Amount: 12000000, Nonce: uint64(i + 1), Commitment: [32]byte{byte(i + 1)}})
	}
	wire, err := BuildWENMiningWideCandidate(p)
	if err != nil || len(wire)+65 > 1232 || !bytes.Contains(wire, []byte{'L', 'V', '1', 'X', 1, 56}) {
		t.Fatal(len(wire), err)
	}
	for _, change := range []func(*WENMiningCommitBatchParams){
		func(x *WENMiningCommitBatchParams) { x.Legs[4].Nonce = x.Legs[2].Nonce },
		func(x *WENMiningCommitBatchParams) { x.Legs = x.Legs[:4] },
		func(x *WENMiningCommitBatchParams) { x.Legs[2].Amount = 0 },
		func(x *WENMiningCommitBatchParams) { x.ShardID = 255 },
		func(x *WENMiningCommitBatchParams) { x.PrependOpenRound = true },
		func(x *WENMiningCommitBatchParams) {
			for i := range x.Legs {
				x.Legs[i].EntryIndex++
			}
		},
	} {
		q := p
		q.Legs = append([]WENMiningCommitLeg{}, p.Legs...)
		change(&q)
		if _, err := BuildWENMiningWideCandidate(q); err == nil {
			t.Fatal("invalid scope accepted")
		}
	}
}
