package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestHyperliquidEIP712ApproveBuilderFeeLiveBalanceAndTradeAccounts(t *testing.T) {
	t.Setenv("FASED_HL_BUILDER_ADDRESS", "0x1111111111111111111111111111111111111111")
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Generate an ephemeral secp256k1 L1 wallet key strictly in-memory for EIP-712 signing test.
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		t.Fatal(err)
	}
	privHex := "0x" + hex.EncodeToString(priv[:])
	uncomp, _, err := venuecrypto.Secp256k1PublicKey(priv[:])
	if err != nil {
		t.Fatal(err)
	}
	mainAddr, err := venuecrypto.EthereumAddressFromPublicKey(uncomp)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create a Hyperliquid API account via HTTP API.
	createBody, _ := json.Marshal(CreateVenueAccountRequest{
		Name:        "HL Main Perps",
		AccountType: "hyperliquid_api",
		Venue:       "hyperliquid",
		Network:     "mainnet",
		MainAddress: mainAddr,
		Policy: VenueAccountPolicy{
			ApprovalMode:      "semi_auto",
			MaxOrderUSD:       1000,
			MaxDailyVolumeUSD: 5000,
			MaxDailyLossUSD:   500,
			MaxLeverage:       10,
			AllowTasks:        true,
		},
	})
	resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, string(createBody), "application/json")
	if resp.StatusCode != 201 {
		t.Fatalf("create venue account status=%d", resp.StatusCode)
	}
	var created struct {
		Account VenueAccountPublic `json:"account"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	_ = resp.Body.Close()

	// 2. Verify the connected Hyperliquid account immediately surfaces in GET /api/v1/trade/accounts!
	accResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/accounts", ts.URL, token, csrf, "", "application/json")
	if accResp.StatusCode != 200 {
		t.Fatalf("GET /api/v1/trade/accounts status=%d", accResp.StatusCode)
	}
	var accList struct {
		Accounts []TradeAccountOption `json:"accounts"`
	}
	_ = json.NewDecoder(accResp.Body).Decode(&accList)
	_ = accResp.Body.Close()
	foundInTrade := false
	for _, a := range accList.Accounts {
		if a.ID == "venue:"+created.Account.ID && a.Venue == "hyperliquid" {
			foundInTrade = true
			break
		}
	}
	if !foundInTrade {
		t.Fatalf("expected connected Hyperliquid venue account in /api/v1/trade/accounts, got %+v", accList.Accounts)
	}

	// 3. Fetch live/fixture Hyperliquid balance for the venue account.
	balResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/balance", ts.URL, token, csrf, "", "application/json")
	if balResp.StatusCode != 200 {
		t.Fatalf("GET venue balance status=%d", balResp.StatusCode)
	}
	var balOut struct {
		Account VenueAccountPublic `json:"account"`
	}
	_ = json.NewDecoder(balResp.Body).Decode(&balOut)
	_ = balResp.Body.Close()
	if balOut.Account.AccountValueUSD <= 0 || balOut.Account.BalanceFetchedAt == 0 {
		t.Fatalf("expected populated Hyperliquid equity & timestamp, got %+v", balOut.Account)
	}

	// 4. Prepare EIP-712 typed-data -> reject bad signature -> verify & submit real EIP-712 signature!
	prepResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/approve-builder-fee", ts.URL, token, csrf, `{}`, "application/json")
	if prepResp.StatusCode != 200 {
		t.Fatalf("prepare approve-builder-fee status=%d", prepResp.StatusCode)
	}
	var prepOut VenueBuilderFeeApproveResponse
	_ = json.NewDecoder(prepResp.Body).Decode(&prepOut)
	_ = prepResp.Body.Close()
	if prepOut.Nonce == 0 || prepOut.BuilderAddress == "" || prepOut.TypedData == nil {
		t.Fatalf("expected EIP-712 typedData + nonce + builderAddress, got %+v", prepOut)
	}

	// Tampered signature must fail cryptographic verification.
	badBody, _ := json.Marshal(VenueBuilderFeeApproveRequest{
		Nonce:      prepOut.Nonce,
		SignatureR: "0x" + strings.Repeat("11", 32),
		SignatureS: "0x" + strings.Repeat("22", 32),
		SignatureV: 27,
	})
	badResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/approve-builder-fee", ts.URL, token, csrf, string(badBody), "application/json")
	_ = badResp.Body.Close()
	if badResp.StatusCode == 200 {
		t.Fatal("expected invalid EIP-712 approveBuilderFee signature to be rejected")
	}

	// Real EIP-712 signature from mainAddr succeeds!
	rHex, sHex, vByte, recovered, err := venuecrypto.SignHyperliquidApproveBuilderFeeWithKey(privHex, "mainnet", prepOut.BuilderAddress, prepOut.MaxFeeRatePct, prepOut.Nonce)
	if err != nil || recovered != mainAddr {
		t.Fatalf("SignHyperliquidApproveBuilderFeeWithKey failed: addr=%s want=%s err=%v", recovered, mainAddr, err)
	}
	goodBody, _ := json.Marshal(VenueBuilderFeeApproveRequest{
		Nonce:      prepOut.Nonce,
		SignatureR: rHex,
		SignatureS: sHex,
		SignatureV: vByte,
	})
	goodResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+created.Account.ID+"/approve-builder-fee", ts.URL, token, csrf, string(goodBody), "application/json")
	if goodResp.StatusCode != 200 {
		t.Fatalf("expected verified EIP-712 signature to succeed, status=%d", goodResp.StatusCode)
	}
	var goodOut VenueBuilderFeeApproveResponse
	_ = json.NewDecoder(goodResp.Body).Decode(&goodOut)
	_ = goodResp.Body.Close()
	if !goodOut.Approved || !goodOut.Submitted || !goodOut.Account.BuilderFeeApproved {
		t.Fatalf("expected BuilderFeeApproved=true after verified EIP-712 submit, got %+v", goodOut)
	}
}

func TestTaxCSVAccuracyAndServiceQuotasRuntimeEnforcement(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()

	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	w1, err := svc.CreateNativeWallet(ctx, "Tax Miner", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := svc.CreateNativeWallet(ctx, "Tax Vault", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	// Execute a rent-reclaim tx (receive) and a native send (send).
	closeRev, err := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    w1.ID,
		Operation:   "solana.closeTokenAccount",
		Mint:        onchain.USDC,
		Destination: w2.PublicKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, w1.ID, closeRev.ID, "owner"); err != nil {
		t.Fatal(err)
	}

	rawStd, _, err := s.BuildTaxExportCSV(ctx, "standard")
	if err != nil {
		t.Fatal(err)
	}
	stdStr := string(rawStd)
	if !strings.Contains(stdStr, "TimestampUTC,Source,WalletOrAccount,Operation,Asset,Amount,Destination,Status,TxSignature,Direction,ReceivedAsset,ReceivedAmount,FeeSOL,SpotUSD") {
		t.Fatalf("unexpected standard CSV header:\n%s", stdStr)
	}
	if !strings.Contains(stdStr, "solana.closeTokenAccount,SOL,0.00203928") || !strings.Contains(stdStr, ",receive,SOL,0.00203928,") {
		t.Fatalf("expected rent reclaim classified as receive in standard CSV:\n%s", stdStr)
	}

	rawKoinly, _, err := s.BuildTaxExportCSV(ctx, "koinly")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawKoinly), ",0.00203928,SOL,") {
		t.Fatalf("expected rent reclaim received amount in Koinly CSV:\n%s", string(rawKoinly))
	}

	// Verify runtime ServiceQuota pause blocks Helius balance calls when FailClosed=true!
	if _, err := s.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:  "helius",
		Category:   "data_api",
		Label:      "Helius",
		Paused:     true,
		FailClosed: true,
	}); err != nil {
		t.Fatal(err)
	}
	dec, err := s.CheckServiceQuota(ctx, "helius")
	if err != nil || dec.Allowed || !dec.FailClosed {
		t.Fatalf("expected paused FailClosed helius quota decision, got %+v err=%v", dec, err)
	}
}

func TestTaxCSVNeverFabricatesHistoricalVolatileSpotUSD(t *testing.T) {
	t.Parallel()
	signerDir := t.TempDir()
	signerSvc, err := custody.NewService(custody.Config{
		DataDir:     signerDir,
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })
	sockSrv, err := custody.StartSocketServerAt(signerSvc, filepath.Join(signerDir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = sockSrv.Close(context.Background()) })

	s := fixtureStore(t)
	s.providerFixture = true
	s.ConfigureCustodySocket(sockSrv.SocketPath())

	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(t.Context(), "TaxSpot", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	// In FixtureMode, FetchBalance returns solPriceUSD=150 while FetchWalletHistoryPage
	// returns a historical 0.5 SOL incoming transfer (5FixtureReceiveTx...).
	// SpotUSD for historical volatile SOL MUST stay blank ("") rather than multiplying by live $150!
	rawCSV, _, err := s.BuildTaxExportCSV(t.Context(), "standard")
	if err != nil {
		t.Fatalf("BuildTaxExportCSV: %v", err)
	}
	csvStr := string(rawCSV)
	if !strings.Contains(csvStr, "5FixtureReceiveTx") {
		t.Fatalf("expected fixture historical SOL receive row in CSV:\n%s", csvStr)
	}
	for _, line := range strings.Split(csvStr, "\n") {
		if strings.Contains(line, "5FixtureReceiveTx") {
			cols := strings.Split(strings.TrimRight(line, "\r"), ",")
			if len(cols) < 14 {
				t.Fatalf("expected 14 columns in standard CSV row %q", line)
			}
			if cols[13] != "" {
				t.Fatalf("expected empty SpotUSD for historical volatile SOL receive, got %q in row %q", cols[13], line)
			}
		}
	}

	// Orca deposit_lp MUST fail closed cleanly instead of silently building a rehearsal placeholder.
	_, err = s.PrepareSolanaDeFiAction(t.Context(), SolanaDeFiActionPrepareRequest{
		WalletID:    w.ID,
		PoolID:      "orca-sol-usdc-whirlpool",
		Action:      "deposit_lp",
		AmountHuman: "1",
	})
	if err == nil || !strings.Contains(err.Error(), "Orca Whirlpool deposit_lp is not yet supported") {
		t.Fatalf("expected Orca deposit_lp rejection, got %v", err)
	}
}
