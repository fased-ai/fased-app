package manifests_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/manifests"
)

func TestEmbeddedWENLeanV1ManifestValid(t *testing.T) {
	t.Parallel()

	if len(manifests.WENLeanV1JSON) == 0 {
		t.Fatal("expected embedded WENLeanV1JSON to be non-empty")
	}
	var header struct{ Payload struct{ IssuedAt int64 } }
	if err := json.Unmarshal(manifests.WENLeanV1JSON, &header); err != nil {
		t.Fatal(err)
	}
	vm, err := onchain.VerifyWENMiningManifest(manifests.WENLeanV1JSON, onchain.WENMiningManifestVerifyOptions{
		NowUnix:     header.Payload.IssuedAt,
		MinSequence: 11,
	})
	if err != nil {
		t.Fatalf("VerifyWENMiningManifest(embedded) failed: %v", err)
	}
	if !vm.Compatible {
		t.Fatalf("expected embedded manifest compatible, got error %q", vm.CompatibilityError)
	}
	if vm.SequenceNum == 11 && fmt.Sprintf("%x", sha256.Sum256(manifests.WENLeanV1JSON)) != "de25df684ece1b3e1cac7724c7e1f67137e6471fd742c87bced340c734fc37a5" {
		t.Fatalf("unexpected signed bytes for initial sequence %d", vm.SequenceNum)
	}
	dev, ok := vm.Payload.Clusters["devnet"]
	if !ok || dev.Status != "active" {
		t.Fatalf("expected active devnet cluster in embedded manifest, got %+v (present=%v)", dev, ok)
	}
	if (len(dev.OracleEndpoints) != 0 && len(dev.OracleEndpoints) != 3) || len(dev.OraclePubkeys) != 3 {
		t.Fatalf("expected optional devnet endpoints and 3 oracle keys, got %d / %d", len(dev.OracleEndpoints), len(dev.OraclePubkeys))
	}
	if dev.FcodStaking == nil || dev.FcodStaking.ProgramID == "" || dev.FcodStaking.Mint == "" {
		t.Fatalf("expected non-empty devnet fcodStaking pin, got %+v", dev.FcodStaking)
	}
	mn, ok := vm.Payload.Clusters["mainnet-beta"]
	if !ok || mn.Status != "pending" {
		t.Fatalf("unexpected mainnet-beta cluster entry in embedded manifest: %+v (present=%v)", mn, ok)
	}
}

// The publication check uses the real clock and the PR's trusted base revision.
func TestPublicationAdvance(t *testing.T) {
	path := os.Getenv("WEN_PREVIOUS_MANIFEST")
	if path == "" {
		t.Skip("requires base revision from the publication workflow")
	}
	previous, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var header struct{ Payload struct{ IssuedAt int64 } }
	if err = json.Unmarshal(previous, &header); err != nil {
		t.Fatal(err)
	}
	base, err := onchain.VerifyWENMiningManifest(previous, onchain.WENMiningManifestVerifyOptions{NowUnix: header.Payload.IssuedAt})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	next, err := onchain.VerifyWENMiningManifest(manifests.WENLeanV1JSON, onchain.WENMiningManifestVerifyOptions{NowUnix: now, MinSequence: base.SequenceNum})
	if err != nil {
		t.Fatal(err)
	}
	if !next.Compatible || next.Payload.IssuedAt > now || next.Payload.ExpiresAt <= now+86400 {
		t.Fatal("incompatible, future or expiring manifest")
	}
	if next.SequenceNum == base.SequenceNum && !bytes.Equal(previous, manifests.WENLeanV1JSON) {
		t.Fatal("a published sequence is immutable")
	}
}
