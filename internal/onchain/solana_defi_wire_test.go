package onchain

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
)

func buildUnsignedDeFiTestTx(t *testing.T, feePayer [32]byte, progIDs []string) string {
	t.Helper()
	var bh [32]byte
	bh[0] = 0x42
	bh[31] = 0x99

	msg := make([]byte, 0, 256)
	msg = append(msg, 1, 0, byte(len(progIDs)))
	msg = append(msg, short(1+len(progIDs))...)
	msg = append(msg, feePayer[:]...)
	for _, id := range progIDs {
		k, err := Key(id)
		if err != nil {
			t.Fatalf("Key(%s): %v", id, err)
		}
		msg = append(msg, k...)
	}
	msg = append(msg, bh[:]...)
	msg = append(msg, short(len(progIDs))...)
	for i := range progIDs {
		msg = append(msg, byte(i+1), 1, 0)
		data := []byte{1, 2, 3, 4}
		msg = append(msg, short(len(data))...)
		msg = append(msg, data...)
	}

	pkt := make([]byte, 0, 1+64+len(msg))
	pkt = append(pkt, 1)
	pkt = append(pkt, make([]byte, 64)...)
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt)
}

func TestExtractAndValidateSolanaDeFiMessage(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var owner [32]byte
	copy(owner[:], pub)

	// Valid Meteora DLMM + ComputeBudget tx succeeds.
	txB64 := buildUnsignedDeFiTestTx(t, owner, []string{Compute, MeteoraDLMMProgram})
	msg, progs, err := ExtractAndValidateSolanaDeFiMessage(txB64, owner, MeteoraDLMMProgram)
	if err != nil {
		t.Fatalf("expected valid Meteora DLMM tx, got err: %v", err)
	}
	if len(msg) == 0 || len(progs) != 2 {
		t.Fatalf("unexpected msg/progs: len=%d progs=%v", len(msg), progs)
	}

	// Wrong owner rejected.
	var other [32]byte
	other[0] = 7
	if _, _, err := ExtractAndValidateSolanaDeFiMessage(txB64, other, MeteoraDLMMProgram); err == nil {
		t.Fatal("expected fee payer mismatch rejection")
	}

	// Expected program mismatch rejected.
	if _, _, err := ExtractAndValidateSolanaDeFiMessage(txB64, owner, RaydiumCLMMProgram); err == nil {
		t.Fatal("expected Raydium expected program mismatch rejection")
	}

	// Arbitrary/disallowed program rejected.
	evilPub, _, _ := ed25519.GenerateKey(nil)
	evilProg := Base58(evilPub)
	evilTx := buildUnsignedDeFiTestTx(t, owner, []string{MeteoraDLMMProgram, evilProg})
	if _, _, err := ExtractAndValidateSolanaDeFiMessage(evilTx, owner, MeteoraDLMMProgram); err == nil || !strings.Contains(err.Error(), "disallowed program") {
		t.Fatalf("expected disallowed program rejection, got %v", err)
	}

	// ComputeBudget-only tx with no DeFi program rejected.
	noDefiTx := buildUnsignedDeFiTestTx(t, owner, []string{Compute, System})
	if _, _, err := ExtractAndValidateSolanaDeFiMessage(noDefiTx, owner, ""); err == nil {
		t.Fatal("expected rejection when no pinned DeFi program is invoked")
	}
}

func TestBuildSolanaDeFiRehearsalMessage(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	var owner, bh [32]byte
	copy(owner[:], pub)
	bh[0] = 11

	msg, err := BuildSolanaDeFiRehearsalMessage(owner, bh, OrcaWhirlpoolProgram, "deposit_lp", "orca-sol-usdc-whirlpool", "10", 80_000, 1_000)
	if err != nil {
		t.Fatalf("BuildSolanaDeFiRehearsalMessage: %v", err)
	}
	if !strings.Contains(string(msg), "fased-defi-rehearsal-v1|prog="+OrcaWhirlpoolProgram) {
		t.Fatalf("rehearsal memo missing expected program marker")
	}

	if _, err := BuildSolanaDeFiRehearsalMessage(owner, bh, "NotAValidProgram111111111111111111111111111", "deposit_lp", "bad", "10", 80_000, 0); err == nil {
		t.Fatal("expected non-allowlisted program rejection")
	}
}
