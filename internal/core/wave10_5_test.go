package core

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestWave105CloseAccountExecutionAndRelayBridgeDepositPrepare(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Create a trading wallet & vault wallet.
	wResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Live Exec Desk","role":"trading","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=test"}`, "application/json",
	)
	rawW, _ := io.ReadAll(wResp.Body)
	wResp.Body.Close()
	var wWrap struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	if err := json.Unmarshal(rawW, &wWrap); err != nil || wWrap.Wallet.ID == "" {
		t.Fatalf("create wallet failed: %s", rawW)
	}

	vaultResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Rent Vault","role":"vault","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=test"}`, "application/json",
	)
	rawV, _ := io.ReadAll(vaultResp.Body)
	vaultResp.Body.Close()
	var vWrap struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawV, &vWrap)

	// 2. Test real SPL & Token-2022 CloseAccount wire construction, PrepareReview & ExecuteNativeReview!
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		tokProg string
		dest    string
	}{
		{"spl-self", "spl-token", ""},
		{"token2022-vault", "token-2022", vWrap.Wallet.PublicKey},
	} {
		rev, err := svc.PrepareReview(t.Context(), custody.PrepareReviewRequest{
			WalletID:     wWrap.Wallet.ID,
			Operation:    "solana.closeTokenAccount",
			Mint:         onchain.USDC,
			TokenProgram: tc.tokProg,
			Destination:  tc.dest,
		})
		if err != nil {
			t.Fatalf("%s PrepareReview closeTokenAccount failed: %v", tc.name, err)
		}
		if !rev.SimulationOK || rev.SimPreview == nil || !strings.Contains(rev.SimPreview.Summary, "reclaim") || rev.UnsignedTxBase64 == "" {
			t.Fatalf("%s unexpected closeTokenAccount review: %+v", tc.name, rev)
		}
		led, err := svc.ExecuteNativeReview(t.Context(), wWrap.Wallet.ID, rev.ID, "owner-test")
		if err != nil || led.TxSignature == "" {
			t.Fatalf("%s ExecuteNativeReview closeTokenAccount failed: led=%+v err=%v", tc.name, led, err)
		}
	}

	// Verify closing a token account to an unowned, non-allowlisted external address is denied.
	if _, err := svc.PrepareReview(t.Context(), custody.PrepareReviewRequest{
		WalletID:     wWrap.Wallet.ID,
		Operation:    "solana.closeTokenAccount",
		Mint:         onchain.USDC,
		TokenProgram: "spl-token",
		Destination:  "11111111111111111111111111111111",
	}); err == nil {
		t.Fatal("expected unapproved external CloseAccount destination to be rejected")
	}

	// 3. Test Relay Solana -> Hyperliquid quote returns depositAddress & prepare returns verified WalletReview!
	qResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/bridge/hyperliquid/quote", ts.URL, token, csrf, `{
		"sourceWalletId": "`+wWrap.Wallet.ID+`",
		"network":"mainnet","sourceAsset": "SOL",
		"amountHuman": "0.2",
		"destination": "hypercore",
		"destinationAddress": "0x2222222222222222222222222222222222222222"
	}`, "application/json")
	rawQ, _ := io.ReadAll(qResp.Body)
	qResp.Body.Close()
	if qResp.StatusCode != http.StatusOK {
		t.Fatalf("bridge quote failed: %d %s", qResp.StatusCode, rawQ)
	}
	var quote walletsvc.HyperliquidBridgeQuoteResponse
	if err := json.Unmarshal(rawQ, &quote); err != nil || !quote.DepositReady || quote.DepositAddress == "" {
		t.Fatalf("expected depositReady quote with depositAddress, got %+v (%s)", quote, rawQ)
	}

	// Allowlist the solver deposit address + SOL cap on the trading wallet, then call /bridge/hyperliquid/prepare!
	pol := wWrap.Wallet.Policy
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget}
	pol.Operations = append(pol.Operations, "solana.nativeTransfer")
	pol.Destinations = append(pol.Destinations, quote.DepositAddress)
	pol.SOLCap.MaxPerTxRaw = 1_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	if _, err := svc.UpdatePolicy(t.Context(), wWrap.Wallet.ID, pol, true, wWrap.Wallet.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	prepResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/bridge/hyperliquid/prepare", ts.URL, token, csrf, `{
		"sourceWalletId": "`+wWrap.Wallet.ID+`",
		"network":"mainnet","sourceAsset": "SOL",
		"amountHuman": "0.2",
		"destination": "hypercore",
		"destinationAddress": "0x2222222222222222222222222222222222222222",
		"depositAddress": "`+quote.DepositAddress+`"
	}`, "application/json")
	rawPrep, _ := io.ReadAll(prepResp.Body)
	prepResp.Body.Close()
	if prepResp.StatusCode != http.StatusOK {
		t.Fatalf("POST bridge/hyperliquid/prepare failed: %d %s", prepResp.StatusCode, rawPrep)
	}
	var prepOut struct {
		Review custody.WalletReview `json:"review"`
	}
	if err := json.Unmarshal(rawPrep, &prepOut); err != nil || !prepOut.Review.SimulationOK || prepOut.Review.Destination != quote.DepositAddress || prepOut.Review.SimPreview == nil {
		t.Fatalf("unexpected bridge deposit review: %+v (%s)", prepOut, rawPrep)
	}
}
