package custody

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"github.com/fased-ai/fased-app/internal/onchain"
	"testing"
)

func TestWideSignerReconstruction(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	owner := [32]byte(pub)
	blockhash := [32]byte{7}
	m := preparedMiningDetails{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetProgramID, LedgerID: onchain.WENMiningDevnetLedgerID, RoundSlot: 1}
	for i := range 5 {
		m.CommitItems = append(m.CommitItems, preparedMiningCommitItem{Selection: uint8(i), EntryIndex: uint32(i + 5), Nonce: uint64(i + 67), AmountLamports: 12000000, Salt: [32]byte{byte(i + 2)}})
	}
	compile := func(d preparedMiningDetails) []byte {
		msg, err := buildMiningReviewWire(owner, blockhash, 25000, MiningOpCommit, d, onchain.BuildWENMiningWideCandidate)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	msg := compile(m)
	signature := ed25519.Sign(priv, msg)
	if !ed25519.Verify(pub, compile(m), signature) {
		t.Fatal("reconstruction mismatch")
	}
	normal, err := buildMiningReviewMessage(owner, blockhash, 25000, MiningOpCommit, m)
	if err != nil || bytes.Equal(normal, msg) {
		t.Fatal("candidate improperly selected", err)
	}
	for _, mutate := range []func(*preparedMiningDetails){
		func(d *preparedMiningDetails) { d.RoundSlot++ },
		func(d *preparedMiningDetails) { d.ShardID++ },
		func(d *preparedMiningDetails) { d.CommitItems[4].AmountLamports++ },
		func(d *preparedMiningDetails) { d.CommitItems[4].Nonce++ },
		func(d *preparedMiningDetails) { d.CommitItems[4].Salt[1]++ },
		func(d *preparedMiningDetails) { d.CommitItems[4].Selection-- },
		func(d *preparedMiningDetails) {
			for i := range d.CommitItems {
				d.CommitItems[i].EntryIndex += 8
			}
		},
	} {
		d := m
		d.CommitItems = append([]preparedMiningCommitItem(nil), m.CommitItems...)
		mutate(&d)
		if ed25519.Verify(pub, compile(d), signature) {
			t.Fatal("changed review accepted")
		}
	}
}
