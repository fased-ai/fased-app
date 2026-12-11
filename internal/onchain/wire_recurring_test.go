package onchain

import (
	"crypto/ed25519"
	"encoding/binary"
	"strings"
	"testing"
)

func TestJupiterRecurringV1WireValidationAndDrainRejection(t *testing.T) {
	t.Parallel()

	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var owner [32]byte
	copy(owner[:], pub)

	sysProg := key32(t, System)
	compProg := key32(t, Compute)
	recProg := key32(t, JupiterRecurringV1)
	attacker := key32(t, "11111111111111111111111111111112")
	ataProg := key32(t, AssociatedToken)

	// 1. Valid Recurring DCA transaction (ComputeBudget + JupiterRecurringV1 open_dca_v2) must succeed.
	openDCAData := make([]byte, 40)
	copy(openDCAData[:8], DiscJupiterRecurringOpenDCAV2[:])
	binary.LittleEndian.PutUint64(openDCAData[8:16], 1)
	binary.LittleEndian.PutUint64(openDCAData[16:24], 1_000_000_000)
	binary.LittleEndian.PutUint64(openDCAData[24:32], 250_000_000)
	binary.LittleEndian.PutUint64(openDCAData[32:40], 3600)
	validTx := buildCustomLegacyTx(t, 1, [][32]byte{owner, compProg, ataProg, recProg}, []testIxSpec{
		{progIdx: 1, accts: nil, data: []byte{2, 0x20, 0xa1, 0x07, 0}},
		{progIdx: 3, accts: []byte{0, 2}, data: openDCAData},
	}, nil)
	pkt, err := ExtractAndValidateJupiterRecurringPacket(validTx, owner)
	if err != nil {
		t.Fatalf("expected valid JupiterRecurringV1 tx to pass, got %v", err)
	}
	if len(pkt.Programs) < 2 {
		t.Fatalf("expected >= 2 programs, got %v", pkt.Programs)
	}

	// 2. Smuggled System::Transfer drain inside a Recurring tx MUST be rejected.
	transferData := make([]byte, 12)
	binary.LittleEndian.PutUint32(transferData[0:4], 2)
	binary.LittleEndian.PutUint64(transferData[4:12], 5_000_000_000)
	drainTx := buildCustomLegacyTx(t, 1, [][32]byte{owner, attacker, sysProg, recProg}, []testIxSpec{
		{progIdx: 3, accts: []byte{0}, data: []byte{1, 2}},
		{progIdx: 2, accts: []byte{0, 1}, data: transferData},
	}, nil)
	if _, err := ExtractAndValidateJupiterRecurringPacket(drainTx, owner); err == nil {
		t.Fatal("expected smuggled System::Transfer inside Recurring tx to be rejected")
	}

	// 3. Disallowed foreign program must fail closed.
	badProgTx := buildCustomLegacyTx(t, 1, [][32]byte{owner, attacker, recProg}, []testIxSpec{
		{progIdx: 2, accts: []byte{0}, data: openDCAData},
		{progIdx: 1, accts: []byte{0}, data: []byte{9}},
	}, nil)
	if _, _, err := ExtractAndValidateJupiterRecurringMessage(badProgTx, owner); err == nil || !strings.Contains(err.Error(), "disallowed program") {
		t.Fatalf("expected disallowed program rejection, got %v", err)
	}
}
