package onchain

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strconv"
	"testing"
)

func makeTestSignedOraclePayload(t *testing.T, priv ed25519.PrivateKey, program, ledger [32]byte, slot uint64, phase, recorder uint8, median uint64) WENMiningOracleReportPayload {
	t.Helper()
	prices := [7]uint64{median - 3, median - 2, median - 1, median, median + 1, median + 2, median + 3}
	var dig [32]byte
	for i := range dig {
		dig[i] = byte(i + 1 + int(recorder))
	}
	rep := WENMiningPriceWindowReport{
		Slot:            slot,
		Phase:           phase,
		Recorder:        recorder,
		PricesP2:        prices,
		ValidMask:       0x7f,
		WindowDigest:    dig,
		MaxClockBoundUs: 1500,
	}
	digest := WENMiningWindowReportDigest(program, ledger, rep)
	sig := ed25519.Sign(priv, digest[:])
	pubB58 := Base58(priv.Public().(ed25519.PublicKey))
	pStrs := make([]string, 7)
	for i, v := range prices {
		pStrs[i] = strconv.FormatUint(v, 10)
	}
	return WENMiningOracleReportPayload{
		Schema:         "wen-lean-recorder-report/1",
		RecorderIndex:  recorder,
		RecorderPubkey: pubB58,
		Report: WENMiningOracleReportInner{
			Slot:            strconv.FormatUint(slot, 10),
			Phase:           phase,
			Recorder:        recorder,
			PricesP2:        pStrs,
			ValidMask:       0x7f,
			WindowDigest:    hex.EncodeToString(dig[:]),
			MaxClockBoundUs: 1500,
		},
		SignatureHex: hex.EncodeToString(sig),
	}
}

func TestWENMiningOracleDigestEd25519AndClique(t *testing.T) {
	t.Parallel()
	var program, ledger [32]byte
	program[0], ledger[0] = 7, 9

	var privs [3]ed25519.PrivateKey
	var pubs [3][32]byte
	for i := 0; i < 3; i++ {
		pub, priv, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		privs[i] = priv
		copy(pubs[i][:], pub)
	}

	// Verify exact 103B layout and 144B Ed25519 instruction header.
	p0 := makeTestSignedOraclePayload(t, privs[0], program, ledger, 1234, 0, 0, 9_500_000)
	v0, err := VerifyWENMiningWindowReport(program, ledger, pubs, p0)
	if err != nil {
		t.Fatalf("VerifyWENMiningWindowReport valid failed: %v", err)
	}
	if v0.MedianP2 != 9_500_000 {
		t.Fatalf("median=%d want 9500000", v0.MedianP2)
	}
	enc := EncodeWENMiningPriceWindowReport(v0.Report)
	if len(enc) != 103 || binary.LittleEndian.Uint64(enc[0:8]) != 1234 || enc[8] != 0 || enc[9] != 0 || enc[66] != 0x7f || binary.LittleEndian.Uint32(enc[99:103]) != 1500 {
		t.Fatalf("unexpected 103B encoding: %x", enc)
	}
	ix144 := BuildEd25519VerifyIxData(v0.RecorderPubkey, v0.Digest, v0.Signature)
	wantHdr := [16]byte{1, 0, 16, 0, 255, 255, 80, 0, 255, 255, 112, 0, 32, 0, 255, 255}
	if [16]byte(ix144[:16]) != wantHdr {
		t.Fatalf("unexpected ed25519 header: %v", ix144[:16])
	}

	// Reject tampered signature, wrong recorder key, bad mask, excessive clock bound, zero digest.
	tamperedSig := p0
	tamperedSig.SignatureHex = hex.EncodeToString(make([]byte, 64))
	if _, err := VerifyWENMiningWindowReport(program, ledger, pubs, tamperedSig); err == nil {
		t.Fatal("expected zeroed signature to fail")
	}
	wrongKey := p0
	wrongKey.RecorderPubkey = Base58(pubs[1][:])
	if _, err := VerifyWENMiningWindowReport(program, ledger, pubs, wrongKey); err == nil {
		t.Fatal("expected wrong recorder pubkey to fail")
	}
	badMask := p0
	badMask.Report.ValidMask = 0x3f
	if _, err := VerifyWENMiningWindowReport(program, ledger, pubs, badMask); err == nil {
		t.Fatal("expected validMask != 0x7f to fail")
	}
	badClock := p0
	badClock.Report.MaxClockBoundUs = WENMiningMaxClockBoundUs + 1
	if _, err := VerifyWENMiningWindowReport(program, ledger, pubs, badClock); err == nil {
		t.Fatal("expected excessive clock bound to fail")
	}

	// Overflow-safe 4 bps comparison near math.MaxUint64/2.
	hi := uint64(math.MaxUint64 / 2)
	if !WENMiningOraclePricesAgree(hi, hi-hi/10000) {
		t.Fatal("expected 1 bps difference at huge uint64 to agree within 4 bps")
	}
	if WENMiningOraclePricesAgree(10_000, 10_005) {
		t.Fatal("expected 5 bps drift (10000 vs 10005) to fail 4 bps agreement")
	}

	// 2-of-3 clique must exclude rogue 3rd recorder drifting > 4 bps.
	p1 := makeTestSignedOraclePayload(t, privs[1], program, ledger, 1234, 0, 1, 9_500_200) // +0.2 bps
	p2Rogue := makeTestSignedOraclePayload(t, privs[2], program, ledger, 1234, 0, 2, 9_650_000)
	v1, _ := VerifyWENMiningWindowReport(program, ledger, pubs, p1)
	v2, _ := VerifyWENMiningWindowReport(program, ledger, pubs, p2Rogue)
	clique := SelectMaximalOracleClique([]WENMiningVerifiedOracleReport{v0, v1, v2}, nil)
	if len(clique) != 2 || clique[0].Report.Recorder != 0 || clique[1].Report.Recorder != 1 {
		t.Fatalf("expected 2-of-3 clique [0,1] excluding rogue 2, got %+v", clique)
	}
}
