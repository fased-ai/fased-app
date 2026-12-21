package custody

import (
	"slices"
	"strings"
)

// The actor identifies the caller of an already authorized review. It cannot
// turn an owner review into a bot action or pick a different wallet grant.
func allowTradeAutoExecution(w WalletPublic, rev WalletReview, actor string) bool {
	p := w.Policy
	if !rev.IsBotOrAuto || !rev.matchesWallet(w) || w.Custody != CustodyNativeSigner ||
		(w.Role != RoleAgent && w.Role != RoleTrading) || p.Frozen || p.Archived || p.Draining ||
		!w.Connections.AllowTradeBots || p.ApprovalMode != ApprovalBoundedAuto ||
		rev.IsExternalTransfer || rev.ExceedsAutoCap || rev.AllowBridgeDeposit || rev.PanicEvacuate ||
		isMiningOperation(rev.Operation) || !(rev.EstimatedUSD > 0 && rev.EstimatedUSD <= p.AutoApproveMaxUSD) ||
		(p.DailyLossCapUSD > 0 && rev.EstimatedUSD > p.DailyLossCapUSD) {
		return false
	}
	// A trade grant cannot debit funds, even to another owned address.
	switch rev.Operation {
	case "solana.nativeTransfer", "solana.batchNativeTransfer", "solana.splTransferChecked":
		if rev.AgentID != "" || rev.SkillGrantID == "" {
			return false
		}
	}
	if rev.AgentID != "" {
		return rev.SkillGrantID == "" && actor == "agent:"+rev.AgentID && slices.Contains(w.Connections.AgentIDs, rev.AgentID)
	}
	if rev.SkillGrantID == "" {
		return false
	}
	for _, g := range w.Connections.SkillGrants {
		if g.SkillID != rev.SkillGrantID {
			continue
		}
		trigger, ok := strings.CutPrefix(actor, "sovereign-trigger:")
		return g.ScheduledAllowed && slices.Contains(g.Actions, rev.Operation) && rev.EstimatedUSD <= g.MaxPerTxUSD &&
			(actor == "skill:"+g.SkillID || (ok && strings.TrimSpace(trigger) != "" && rev.Operation == "jupiter.swap"))
	}
	return false
}

// An omitted intent network may inherit only a known registered environment.
func venueNetworkMatches(stored, requested string) bool {
	return (stored == "mainnet" || stored == "testnet") && (requested == "" || requested == stored)
}
