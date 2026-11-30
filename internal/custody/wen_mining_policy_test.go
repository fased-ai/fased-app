package custody

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestValidateMiningPolicyHonorsDevnetEnvOverrideWithActiveManifest(t *testing.T) {
	const qaProg = "2p7AcpX49n6rMxqj2T9iDk4ANUF5w3eDC8LAdmSv6WpG"
	const qaLedger = "HpQ6rcRaCX1d6Top4wwqARHa6uDyuwT2tfuMDTDa1ZeR"
	t.Setenv("FASED_WEN_DEVNET_PROGRAM_ID", qaProg)
	t.Setenv("FASED_WEN_DEVNET_LEDGER_ID", qaLedger)

	manifest := &onchain.WENMiningVerifiedManifest{
		Compatible: true,
		Payload: onchain.WENMiningManifestPayload{
			Clusters: map[string]onchain.WENMiningManifestCluster{
				"devnet": {
					Status:    "active",
					ProgramID: onchain.WENMiningDevnetProgramID,
					LedgerID:  onchain.WENMiningDevnetLedgerID,
				},
			},
		},
	}

	// Normalized policy picks up the env override and MUST be accepted even when a verified
	// manifest pins the release Devnet program ID.
	pol := &MiningPolicy{
		Cluster:               "devnet",
		MaxSOLPerRoundLamport: 500_000_000,
		MaxDailySOLLamports:   5_000_000_000,
		AutoClaim:             true,
	}
	if err := ValidateMiningPolicyWithManifest(pol, manifest); err != nil {
		t.Fatalf("expected explicit devnet env override to pass with active manifest, got: %v", err)
	}

	// Unrelated arbitrary program ID must still be rejected.
	bad := *pol
	bad.ProgramID = "11111111111111111111111111111111"
	if err := ValidateMiningPolicyWithManifest(&bad, manifest); err == nil {
		t.Fatal("expected arbitrary program ID to be denied")
	}
}

func TestReplaceSolanaMessageBlockhashLegacyAndV0(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var owner [32]byte
	copy(owner[:], pub)
	oldBH := [32]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32}
	newBH := [32]byte{99, 98, 97, 96, 95, 94, 93, 92, 91, 90, 89, 88, 87, 86, 85, 84, 83, 82, 81, 80, 79, 78, 77, 76, 75, 74, 73, 72, 71, 70, 69, 68}

	// 1. Legacy 5-leg atomic WEN mining commit message
	legs := make([]onchain.WENMiningCommitLeg, 5)
	for i := range 5 {
		legs[i] = onchain.WENMiningCommitLeg{
			EntryIndex: uint32(i),
			Amount:     10_000_000,
			Nonce:      uint64(i + 1),
			Commitment: [32]byte{byte(i + 10)},
		}
	}
	legacyMsg, err := onchain.BuildWENMiningCommitBatchMessage(onchain.WENMiningCommitBatchParams{
		ProgramID: onchain.WENMiningDevnetProgramID,
		LedgerID:  onchain.WENMiningDevnetLedgerID,
		Owner:     owner,
		Blockhash: oldBH,
		Slot:      454,
		ShardID:   0,
		Legs:      legs,
		MicroLam:  1000,
	})
	if err != nil {
		t.Fatalf("BuildWENMiningCommitBatchMessage: %v", err)
	}
	updatedLegacy, err := ReplaceSolanaMessageBlockhash(legacyMsg, newBH)
	if err != nil {
		t.Fatalf("ReplaceSolanaMessageBlockhash legacy: %v", err)
	}
	if !bytes.Contains(updatedLegacy, newBH[:]) || bytes.Contains(updatedLegacy, oldBH[:]) {
		t.Fatal("legacy blockhash was not replaced cleanly")
	}
	// Replacing back with oldBH must yield byte-for-byte identical message.
	roundTripLegacy, err := ReplaceSolanaMessageBlockhash(updatedLegacy, oldBH)
	if err != nil || !bytes.Equal(roundTripLegacy, legacyMsg) {
		t.Fatal("legacy message bytes outside blockhash were altered")
	}

	// 2. Versioned v0 message (0x80 prefix + header + 2 static keys + 32B blockhash + tail)
	var v0Msg []byte
	v0Msg = append(v0Msg, 0x80, 1, 0, 1, 2) // version 0, header(1,0,1), 2 static keys
	v0Msg = append(v0Msg, owner[:]...)
	v0Msg = append(v0Msg, make([]byte, 32)...) // system program
	v0Msg = append(v0Msg, oldBH[:]...)
	v0Msg = append(v0Msg, 0, 0) // 0 ixs, 0 ALTs
	updatedV0, err := ReplaceSolanaMessageBlockhash(v0Msg, newBH)
	if err != nil {
		t.Fatalf("ReplaceSolanaMessageBlockhash v0: %v", err)
	}
	if !bytes.Equal(updatedV0[1+3+1+64:1+3+1+64+32], newBH[:]) {
		t.Fatal("v0 blockhash not placed at exact offset")
	}
	roundTripV0, err := ReplaceSolanaMessageBlockhash(updatedV0, oldBH)
	if err != nil || !bytes.Equal(roundTripV0, v0Msg) {
		t.Fatal("v0 message bytes outside blockhash were altered")
	}
}
