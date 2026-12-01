package custody

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

func TestSignOwnershipProofDomainSeparation(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(t.Context(), "Claim Wallet", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	proof, err := svc.SignOwnershipProof(t.Context(), w.ID, "wensat_staker", "nonce_claim_123456", "api.fased.ai")
	if err != nil {
		t.Fatalf("SignOwnershipProof: %v", err)
	}
	if !strings.HasPrefix(proof.Message, "fased-ownership-v1\naction:claim_tier\ntier:wensat_staker\nwallet:"+w.PublicKey+"\nnonce:nonce_claim_123456\n") {
		t.Fatalf("unexpected canonical message: %q", proof.Message)
	}
	_, pkBytes, err := ValidateSolanaPublicAddress(w.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sigBytes, err := hex.DecodeString(proof.SignatureHex)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		t.Fatalf("invalid signatureHex: %q err=%v", proof.SignatureHex, err)
	}
	if !ed25519.Verify(pkBytes[:], []byte(proof.Message), sigBytes) {
		t.Fatal("Ed25519 signature verification failed")
	}

	// Disallowed tier must be rejected.
	if _, err := svc.SignOwnershipProof(t.Context(), w.ID, "enterprise", "nonce_claim_123456", "api.fased.ai"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied on invalid tier, got %v", err)
	}
	// Bad nonce containing newlines must be rejected.
	if _, err := svc.SignOwnershipProof(t.Context(), w.ID, "pro", "bad\nnonce_123456", "api.fased.ai"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied on invalid nonce, got %v", err)
	}
	// Frozen wallet must be refused.
	if _, err := svc.SetFreeze(t.Context(), w.ID, true, "test", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SignOwnershipProof(t.Context(), w.ID, "pro", "", "api.fased.ai"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied on frozen wallet, got %v", err)
	}
}
