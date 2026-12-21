package core

import (
	"context"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestSolanaDeFiPolicyCannotEnablePublicPreparation(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	token := claimFixture(t, srv.Store)
	csrf := csrfToken(token)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// Create a trading native wallet with SOL + swap/DeFi policy.
	cs, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	w, err := cs.CreateNativeWallet(t.Context(), "DeFi LP Trader", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	w, err = cs.UpdatePolicy(t.Context(), w.ID, custody.WalletPolicy{
		Role:         custody.RoleTrading,
		ApprovalMode: custody.ApprovalManualReview,
		Operations:   []string{"solana.nativeTransfer", "jupiter.swap", custody.DeFiOpDeposit, custody.DeFiOpWithdraw, custody.DeFiOpClaim, custody.DeFiOpStake, custody.DeFiOpSupply},
		Programs:     []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, custody.SolanaJupiterV6Program, "LBUZKhRxPF3XUpBCjp4YzTKgLccjZhTSDM9YuVaPwxo"},
		SOLCap: custody.AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 5_000_000_000,
			MaxDailyRaw: 20_000_000_000,
		},
		MaxDailyUSD:       50_000,
		AllowAnySwapToken: true,
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	prepBody := `{"walletId":"` + w.ID + `","poolId":"meteora-sol-usdc-dlmm","action":"deposit_lp","amountHuman":"1.5","rangeWidthPct":10}`
	prepResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/solana/defi/action/prepare", prepBody, token, srv.URL, csrf)
	if prepResp.Code != 404 {
		t.Fatalf("wallet policy enabled unsupported review %d", prepResp.Code)
	}
}
