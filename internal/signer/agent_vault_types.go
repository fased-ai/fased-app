package signer

import (
	"encoding/hex"
	"slices"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type AgentVaultPolicy = venuecrypto.AgentVaultPolicy
type AgentVaultSpendRecord = venuecrypto.AgentVaultSpendRecord
type AgentVaultUsage = venuecrypto.AgentVaultUsage
type HyperliquidStatus = venuecrypto.HyperliquidStatus

func isHex32ID(s string) bool {
	if len(s) != 32 {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == s
}

func AllowedAgentVaultVenue(venue string) bool {
	return venuecrypto.AllowedAgentVaultVenue(venue)
}

func ValidateAgentVaultPolicy(p AgentVaultPolicy, now int64) error {
	return venuecrypto.ValidateAgentVaultPolicy(p, now)
}

func ValidateAgentVaultSpendRecord(rec AgentVaultSpendRecord) error {
	return venuecrypto.ValidateAgentVaultSpendRecord(rec)
}

func cloneAgentVaultPolicySlice(src []string) []string {
	return slices.Clone(src)
}
