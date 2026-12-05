package manifests_test

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/manifests"
)

func TestEmbeddedWENLeanV1ManifestValid(t *testing.T) {
	t.Parallel()

	if len(manifests.WENLeanV1JSON) == 0 {
		t.Fatal("expected embedded WENLeanV1JSON to be non-empty")
	}
	// Deterministic timestamp inside the signed manifest's [IssuedAt, ExpiresAt] validity window.
	vm, err := onchain.VerifyWENMiningManifest(manifests.WENLeanV1JSON, onchain.WENMiningManifestVerifyOptions{
		NowUnix:     1796431000,
		MinSequence: 4,
	})
	if err != nil {
		t.Fatalf("VerifyWENMiningManifest(embedded) failed: %v", err)
	}
	if !vm.Compatible {
		t.Fatalf("expected embedded manifest compatible, got error %q", vm.CompatibilityError)
	}
	if vm.SequenceNum < 4 {
		t.Fatalf("expected embedded manifest sequence >= 4, got %d", vm.SequenceNum)
	}
	dev, ok := vm.Payload.Clusters["devnet"]
	if !ok || dev.Status != "active" {
		t.Fatalf("expected active devnet cluster in embedded manifest, got %+v (present=%v)", dev, ok)
	}
	if len(dev.OracleEndpoints) != 3 || len(dev.OraclePubkeys) != 3 {
		t.Fatalf("expected 3 devnet oracleEndpoints & oraclePubkeys, got %d / %d", len(dev.OracleEndpoints), len(dev.OraclePubkeys))
	}
	if dev.FcodStaking == nil || dev.FcodStaking.ProgramID == "" || dev.FcodStaking.Mint == "" {
		t.Fatalf("expected non-empty devnet fcodStaking pin, got %+v", dev.FcodStaking)
	}
	mn, ok := vm.Payload.Clusters["mainnet-beta"]
	if !ok || (mn.Status != "pending" && mn.Status != "active") {
		t.Fatalf("unexpected mainnet-beta cluster entry in embedded manifest: %+v (present=%v)", mn, ok)
	}
}
