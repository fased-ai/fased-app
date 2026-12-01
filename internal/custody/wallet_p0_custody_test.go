package custody

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestFetchClosableTokenAccountsAndPrivacyRecordsOnMockRPC(t *testing.T) {
	t.Parallel()
	var sawShowZeroTrue bool
	var sawPrivacyAPIKey bool

	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		var respBody string
		switch req.Method {
		case "getGenesisHash":
			respBody = `{"jsonrpc":"2.0","id":1,"result":"EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG"}`
		case "getSlot":
			respBody = `{"jsonrpc":"2.0","id":1,"result":12345}`
		case "getAssetsByOwner":
			if strings.Contains(string(req.Params), `"showZeroBalance":true`) {
				sawShowZeroTrue = true
			}
			respBody = `{"jsonrpc":"2.0","id":1,"result":{
				"nativeBalance":{"lamports":500000000,"price_per_sol":150,"total_price":75},
				"items":[
					{"id":"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v","interface":"FungibleToken","token_info":{"symbol":"USDC","balance":1000000,"decimals":6,"token_program":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"}},
					{"id":"DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263","interface":"FungibleToken","token_info":{"symbol":"BONK","balance":0,"decimals":5,"token_program":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"}},
					{"id":"XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp","interface":"FungibleToken","token_info":{"symbol":"AAPLx","balance":0,"decimals":8,"token_program":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb"}}
				]
			}}`
		case "getUserRecords":
			if strings.Contains(r.URL.String(), "https://devnet.helius-rpc.com/?api-key=secret-test-key") {
				sawPrivacyAPIKey = true
			}
			respBody = `{"jsonrpc":"2.0","id":1,"result":{"records":[{"commitment":"cm_abc123","mint":"So11111111111111111111111111111111111111112","amount":"250000000","decimals":9}]}}`
		default:
			respBody = `{"jsonrpc":"2.0","id":1,"result":{}}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(respBody)),
		}, nil
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FixtureMode:  true,
		RPCTransport: transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(t.Context(), "Live RPC Desk", RoleTrading, "https://devnet.helius-rpc.com/?api-key=secret-test-key")
	if err != nil {
		t.Fatal(err)
	}

	// Normal FetchBalance must still strip zero-balance ATAs.
	bal, err := svc.FetchBalance(t.Context(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bal.Tokens) != 1 || bal.Tokens[0].Symbol != "USDC" {
		t.Fatalf("expected FetchBalance to return only non-zero USDC, got %+v", bal.Tokens)
	}

	// FetchClosableTokenAccounts must set showZeroBalance:true and return both empty SPL & Token-2022 ATAs!
	closable, err := svc.FetchClosableTokenAccounts(t.Context(), w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !sawShowZeroTrue {
		t.Fatal("expected FetchClosableTokenAccounts to query DAS with showZeroBalance:true")
	}
	zeroCount := 0
	for _, tok := range closable {
		if tok.AmountRaw == 0 {
			zeroCount++
		}
	}
	if zeroCount != 2 {
		t.Fatalf("expected 2 empty ATAs (SPL + Token-2022), got %d (%+v)", zeroCount, closable)
	}

	// FetchWalletPrivacyRecords must use the full unsealed Helius URL + API key inside fased-signer!
	recs, err := svc.FetchWalletPrivacyRecords(t.Context(), w.ID, HeliusPrivacyProgramID, HeliusPermissionlessRingID)
	if err != nil {
		t.Fatal(err)
	}
	if !sawPrivacyAPIKey || len(recs) != 1 || recs[0].Commitment != "cm_abc123" {
		t.Fatalf("expected signer-proxied privacy records via full Helius URL, sawKey=%v recs=%+v", sawPrivacyAPIKey, recs)
	}
}

func TestToken2022ManualSendBatchOpsAndPanicEvacuateToVault(t *testing.T) {
	t.Parallel()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	trader, err := svc.CreateNativeWallet(t.Context(), "Hot Trader", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	vault, err := svc.CreateNativeWallet(t.Context(), "Cold Vault", RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	peer1, _ := svc.CreateNativeWallet(t.Context(), "Cluster 1", RoleTrading, "https://api.devnet.solana.com")
	peer2, _ := svc.CreateNativeWallet(t.Context(), "Cluster 2", RoleTrading, "https://api.devnet.solana.com")

	pol := trader.Policy
	pol.ApprovalMode = ApprovalBoundedAuto
	pol.AllowAnySwapToken = true
	pol.MaxDailyUSD = 1000
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	pol.SOLCap.MaxPerTxRaw = 2_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	if _, err := svc.UpdatePolicy(t.Context(), trader.ID, pol, true, trader.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	// 1. Token-2022 manual send to an owned wallet succeeds WITHOUT manual TokenCaps or Destinations entry!
	t22Rev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.splTransferChecked",
		Destination:   vault.PublicKey,
		Mint:          "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp", // AAPLx Token-2022
		TokenProgram:  "token-2022",
		Decimals:      8,
		AmountHuman:   "1.5",
		CreateDestATA: true,
	})
	if err != nil || !t22Rev.SimulationOK {
		t.Fatalf("Token-2022 manual send failed: rev=%+v err=%v", t22Rev, err)
	}
	if _, err := svc.ExecuteNativeReview(t.Context(), trader.ID, t22Rev.ID, "owner"); err != nil {
		t.Fatalf("Token-2022 execute failed: %v", err)
	}

	// 2. Multi-target batchNativeTransfer packs 2 targets in 1 tx cleanly!
	batchRev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:  trader.ID,
		Operation: "solana.batchNativeTransfer",
		BatchTransfers: []BatchTransferInput{
			{Destination: peer1.PublicKey, AmountRaw: 100_000_000},
			{Destination: peer2.PublicKey, AmountRaw: 200_000_000},
		},
	})
	if err != nil || batchRev.AmountRaw != 300_000_000 {
		t.Fatalf("batchNativeTransfer failed: rev=%+v err=%v", batchRev, err)
	}
	if _, err := svc.ExecuteNativeReview(t.Context(), trader.ID, batchRev.ID, "owner"); err != nil {
		t.Fatalf("batchNativeTransfer execute failed: %v", err)
	}

	// 3. Multi-ATA batchCloseTokenAccount closes SPL + Token-2022 in 1 tx with 0 SOL debit!
	closeRev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:    trader.ID,
		Operation:   "solana.batchCloseTokenAccount",
		Destination: vault.PublicKey,
		BatchCloseAccounts: []BatchCloseInput{
			{Mint: onchain.USDC, TokenProgram: "spl-token"},
			{Mint: "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp", TokenProgram: "token-2022"},
		},
	})
	if err != nil {
		t.Fatalf("batchCloseTokenAccount failed: %v", err)
	}
	if _, err := svc.ExecuteNativeReview(t.Context(), trader.ID, closeRev.ID, "owner"); err != nil {
		t.Fatalf("batchCloseTokenAccount execute failed: %v", err)
	}

	// 4. PanicEvacuate succeeds even when GlobalFreeze is active ONLY for owned RoleVault destinations!
	if _, err := svc.SetGlobalFreeze(t.Context(), true, "test panic freeze", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.nativeTransfer",
		Destination:   peer1.PublicKey, // NOT a Vault!
		AmountRaw:     100_000_000,
		PanicEvacuate: true,
	}); err == nil {
		t.Fatal("expected PanicEvacuate to non-Vault wallet under global freeze to be denied")
	}
	panicRev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.nativeTransfer",
		Destination:   vault.PublicKey, // Owned RoleVault!
		AmountRaw:     10_000_000_000,  // Exceeds normal hot cap, allowed for panic-to-vault!
		PanicEvacuate: true,
	})
	if err != nil || !panicRev.PanicEvacuate {
		t.Fatalf("expected PanicEvacuate to owned Vault under global freeze to succeed: rev=%+v err=%v", panicRev, err)
	}
	if _, err := svc.ExecuteNativeReview(t.Context(), trader.ID, panicRev.ID, "owner-panic"); err != nil {
		t.Fatalf("expected PanicEvacuate execution to owned Vault to succeed: %v", err)
	}
}
