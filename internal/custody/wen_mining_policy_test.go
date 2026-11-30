package custody

import (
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
