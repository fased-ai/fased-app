package core

import (
	"context"
	"encoding/json"
	"github.com/fased-ai/fased-app/internal/feeproof"
	"github.com/fased-ai/fased-app/internal/onchain"
	"os"
	"path/filepath"
	"time"
)

// ActiveFeeTier honors existing signed discounts without starting a billing or runner service.
func (s *Store) ActiveFeeTier(_ context.Context) string {
	if s == nil || s.dir == "" {
		return onchain.FeeTierStandard
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, "cloud-state.json"))
	if err != nil {
		return onchain.FeeTierStandard
	}
	var state struct {
		Entitlement *feeproof.EntitlementClaims `json:"entitlement"`
	}
	if json.Unmarshal(raw, &state) != nil || state.Entitlement == nil {
		return onchain.FeeTierStandard
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	if feeproof.VerifyEntitlement(state.Entitlement, feeproof.ResolveVerifierPubKeyHex(""), now) != nil {
		return onchain.FeeTierStandard
	}
	return feeproof.ResolveFeeTier(*state.Entitlement)
}
