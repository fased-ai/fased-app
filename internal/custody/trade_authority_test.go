package custody

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestTradeGrantMustMatchReview(t *testing.T) {
	w := WalletPublic{ID: "t", Role: RoleTrading, Custody: CustodyNativeSigner}
	w.RPC.Configured = true
	w.RPC.GenesisHash = SolanaDevnetGenesis
	w.Policy.PolicyHash = "p"
	w.Policy.ApprovalMode = ApprovalBoundedAuto
	w.Policy.AutoApproveMaxUSD = 10
	w.Connections.AllowTradeBots = true
	w.Connections.AgentIDs = []string{"a"}
	w.Connections.SkillGrants = []SkillGrant{{SkillID: "b", Actions: []string{"jupiter.swap"}, ScheduledAllowed: true, MaxPerTxUSD: 5}}
	r := WalletReview{GenesisHash: w.RPC.GenesisHash, WalletID: w.ID, Role: w.Role, Custody: w.Custody, PolicyHash: "p", ConnectionsHash: ComputeConnectionsHash(w.Connections), IsBotOrAuto: true, Operation: "jupiter.swap", EstimatedUSD: 5, SkillGrantID: "b"}
	check := func(actor string, want bool) {
		t.Helper()
		if allowTradeAutoExecution(w, r, actor) != want {
			t.Fatalf("unexpected authority for %q, wanted %v", actor, want)
		}
	}
	check("skill:b", true)
	check("trade-bot", false)
	check("skill:other", false)
	r.EstimatedUSD = 6
	check("skill:b", false)
	r.EstimatedUSD = 5
	r.AgentID = "a"
	check("agent:a", false)
	r.AgentID = ""
	w.Connections.SkillGrants[0].MaxPerTxUSD = 0
	r.ConnectionsHash = ComputeConnectionsHash(w.Connections)
	check("skill:b", false)
	r.SkillGrantID = ""
	r.AgentID = "a"
	check("agent:a", true)
	check("agent:b", false)
	for _, op := range []string{"solana.nativeTransfer", "solana.splTransferChecked", "solana.batchNativeTransfer"} {
		r.Operation = op
		if allowTradeAutoExecution(w, r, "agent:a") {
			t.Errorf("trade-only grant authorized %s", op)
		}
	}
	r.Operation = "jupiter.swap"
	r.ExceedsAutoCap = true
	check("agent:a", false)
	r.ExceedsAutoCap = false
	w.Policy.Draining = true
	check("agent:a", false)
	w.Policy.Draining = false
	r.IsBotOrAuto = false
	check("agent:a", false)
	r.IsBotOrAuto = true
	w.Policy.AutoApproveMaxUSD = 0
	check("agent:a", false)
	w.Policy.AutoApproveMaxUSD = 10
	w.RPC.GenesisHash = SolanaMainnetGenesis
	check("agent:a", false)
}

func TestTradeVenueStoredIdentity(t *testing.T) {
	for _, stored := range []string{"", "legacy", "mainnet", "testnet"} {
		if venueNetworkMatches(stored, "") != (stored == "mainnet" || stored == "testnet") || venueNetworkMatches(stored, "mainnet") != (stored == "mainnet") || venueNetworkMatches(stored, "testnet") != (stored == "testnet") {
			t.Fatalf("wrong venue environment %q", stored)
		}
	}
}

func TestTradeManualNativeAndUSDLimits(t *testing.T) {
	w := WalletPublic{ID: "desk", Role: RoleTrading, Custody: CustodyNativeSigner}
	w.RPC.Configured = true
	w.RPC.GenesisHash = SolanaDevnetGenesis
	w.Policy = ReadyPolicyForRole(w.Role, "devnet", 1000, 5000)
	w.Policy.ApprovalMode = ApprovalBoundedAuto
	w.Policy.AutoConfirmManual = true
	w.Policy.AutoApproveMaxUSD = 0
	w.Policy.PolicyHash = "p"
	r := WalletReview{WalletID: w.ID, Role: w.Role, Custody: w.Custody, PolicyHash: "p", GenesisHash: w.RPC.GenesisHash, ConnectionsHash: ComputeConnectionsHash(w.Connections), Operation: "jupiter.swap", Mint: onchain.SOL, AmountRaw: 999, EstimatedUSD: 5}
	check := func(want bool) {
		t.Helper()
		if AllowInteractiveAutoExecution(w, r, "owner") != want {
			t.Fatalf("unexpected automatic owner approval for %s, want %v", r.Mint, want)
		}
	}
	check(true)
	r.Mint = onchain.USDC
	check(false)
	w.Policy.AutoApproveMaxUSD = 5
	check(true)
	r.EstimatedUSD = 6
	check(false)
	r.EstimatedUSD = 0
	check(false)
}
