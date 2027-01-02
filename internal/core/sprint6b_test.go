package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

// Preserve network identity checks without relying on public RPC availability.
func custodyNetworkFixture() http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			ID     json.RawMessage
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		var result any
		switch {
		case r.URL.Hostname() == "api.devnet.solana.com":
			switch req.Method {
			case "getGenesisHash":
				result = custody.SolanaDevnetGenesis
			case "getSlot":
				result = 12345
			case "getLatestBlockhash":
				result = map[string]any{"context": map[string]int{"slot": 12345}, "value": map[string]any{"blockhash": onchain.WENMiningDevnetLedgerID, "lastValidBlockHeight": 12345}}
			case "simulateTransaction":
				result = map[string]any{"value": map[string]any{"err": nil}}
			case "sendTransaction":
				var wire string
				if len(req.Params) == 0 || json.Unmarshal(req.Params[0], &wire) != nil {
					return nil, errors.New("missing fixture transaction")
				}
				raw, err := base64.StdEncoding.DecodeString(wire)
				if err != nil || len(raw) < 65 || raw[0] != 1 {
					return nil, errors.New("unexpected fixture signature count")
				}
				result = onchain.Base58(raw[1:65])
			case "getSignatureStatuses":
				result = map[string]any{"value": []any{map[string]any{"err": nil, "confirmationStatus": "finalized", "slot": 12346}}}
			default:
				return nil, errors.New("unexpected Devnet fixture RPC: " + req.Method)
			}

		case r.URL.Hostname() == "api.mainnet-beta.solana.com" && req.Method == "getGenesisHash":
			result = custody.SolanaMainnetGenesis
		case r.URL.Hostname() == "mainnet.base.org" && req.Method == "eth_chainId":
			result = "0x2105"
		default:
			return nil, errors.New("unexpected custody fixture RPC: " + req.Method)
		}
		b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		if err != nil {
			return nil, err
		}
		return coreJSONResp(http.StatusOK, string(b)), nil
	})
}

func TestSprint6BCustodyV2HyperliquidMigrationClustersAndGuards(t *testing.T) {
	ctx := context.Background()
	dir := fixtureDir(t)
	srv, err := Start(ctx, dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close(context.Background())

	st := srv.Store
	st.marketDataTransport = custodyNetworkFixture()
	token := claimFixture(t, st)
	h := srv.HTTP.Handler.(*HTTPHandler)
	csrf := csrfToken(token)

	// 1. Hyperliquid CreateVenueAccount seals AgentPrivateKey inside fased-signer (ZERO key in venue-accounts.json).
	hlPrivHex := "0x2222222222222222222222222222222222222222222222222222222222222222"
	created, err := tradeexec.EnrollAccount(ctx, &st.hl, &st.lt, tradeexec.CreateVenueAccountRequest{
		Name:        "HL Custody V2 Testnet",
		AccountType: "hyperliquid_api",
		Venue:       "hyperliquid",
		Network:     "testnet",
		MainAddress: "0x1111111111111111111111111111111111111111", AgentPrivateKey: hlPrivHex,
		Policy: VenueAccountPolicy{
			ApprovalMode: "manual_review",
			MaxOrderUSD:  250,
			MaxLeverage:  5,
		},
	})
	if err != nil {
		t.Fatalf("CreateVenueAccount(hyperliquid): %v", err)
	}
	if !created.CustodyV2Managed || !created.HasCredentials || !strings.HasPrefix(created.AgentAddress, "0x") {
		t.Fatalf("expected CustodyV2Managed Hyperliquid account, got %+v", created)
	}
	rawJSON, err := os.ReadFile(st.venueFixturePath())
	if err != nil {
		t.Fatalf("read venue-accounts.json: %v", err)
	}
	if bytes.Contains(rawJSON, []byte("sealedAgentKey")) || bytes.Contains(rawJSON, []byte("2222222222222222")) {
		t.Fatalf("venue-accounts.json leaked Hyperliquid agent key material: %s", string(rawJSON))
	}
	cs, err := st.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	hlKeys, err := cs.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(hlKeys) != 1 || hlKeys[0].AccountID != created.ID {
		t.Fatalf("expected 1 sealed Hyperliquid key in fased-signer, got %+v err=%v", hlKeys, err)
	}

	// Legacy SealedAgentKey migration helper moves sealed key into fased-signer and scrubs venue-accounts.json.
	legacyPriv := "0x3333333333333333333333333333333333333333333333333333333333333333"
	sealedLegacy, err := st.sealPluginValue("venue:ven_legacy_hl", "agentPrivateKey", legacyPriv)
	if err != nil {
		t.Fatalf("sealPluginValue: %v", err)
	}

	list, _ := st.readVenueFixture()
	list = append(list, venueAccountRecord{
		VenueAccountPublic: VenueAccountPublic{
			ID: "ven_legacy_hl", Name: "Legacy HL", AccountType: "hyperliquid_api", Venue: "hyperliquid", Network: "testnet",
			Policy: VenueAccountPolicy{ApprovalMode: "manual_review", MaxOrderUSD: 100, MaxLeverage: 3},
		},
		SealedAgentKey: sealedLegacy,
	})
	_ = st.writeVenueFixture(list)

	migrated, err := st.hl.MigrateLegacyHyperliquidAgentKeys(ctx)
	if err != nil || migrated != 1 {
		t.Fatalf("MigrateLegacyHyperliquidAgentKeys: migrated=%d err=%v", migrated, err)
	}
	rawAfterMig, _ := os.ReadFile(st.venueFixturePath())
	if bytes.Contains(rawAfterMig, []byte("sealedAgentKey")) {
		t.Fatalf("expected sealedAgentKey scrubbed after migration, got %s", string(rawAfterMig))
	}

	// Delete removes the Hyperliquid key from fased-signer too.
	target, lookupErr := st.accounts.Lookup(created.ID)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if err := st.deleteVenueAccount(ctx, target); err != nil {
		t.Fatalf("DeleteVenueAccount: %v", err)
	}
	hlKeysAfterDel, _ := cs.ListHyperliquidAgentKeys(ctx)
	if len(hlKeysAfterDel) != 1 || hlKeysAfterDel[0].AccountID != "ven_legacy_hl" {
		t.Fatalf("expected deleted key removed from fased-signer, got %+v", hlKeysAfterDel)
	}

	// 2. Cluster derive + export-recovery + import-recovery over Core HTTP routes (with step-up verification).
	getStepUp := func(action, walletID string) string {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"password": testPassword, "action": action, "walletId": walletID})
		sRec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/auth/step-up", string(b), token, srv.URL, csrf)
		if sRec.Code != 200 {
			t.Fatalf("step-up(%s,%s) failed (%d): %s", action, walletID, sRec.Code, sRec.Body.String())
		}
		var out struct {
			StepUpToken string `json:"stepUpToken"`
		}
		_ = json.Unmarshal(sRec.Body.Bytes(), &out)
		return out.StepUpToken
	}
	postWithStep := func(path, body, stepTok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-CSRF-Token", csrf)
		if stepTok != "" {
			req.Header.Set("X-Fased-Step-Up", stepTok)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	cluster, wallets, err := st.funds.CreateWalletCluster(ctx, walletsvc.CreateWalletClusterRequest{
		Name: "Sprint6B", Count: 2, Role: custody.RoleTrading, RPCURL: "https://api.devnet.solana.com",
	})
	if err != nil || len(wallets) != 2 {
		t.Fatalf("CreateWalletCluster: %v", err)
	}
	// Without step-up MUST fail closed with 403.
	if noStep := postWithStep("/api/v1/wallets/clusters/"+cluster.ID+"/derive", `{"name":"Sprint6B #3","rpcUrl":"https://api.devnet.solana.com"}`, ""); noStep.Code != 403 {
		t.Fatalf("expected 403 without step-up on cluster derive, got %d", noStep.Code)
	}
	rec := postWithStep("/api/v1/wallets/clusters/"+cluster.ID+"/derive", `{"name":"Sprint6B #3","rpcUrl":"https://api.devnet.solana.com"}`, getStepUp("wallet-create", "*"))
	if rec.Code != 201 {
		t.Fatalf("cluster derive status=%d body=%s", rec.Code, rec.Body.String())
	}
	var deriveOut struct {
		Cluster walletsvc.WalletCluster `json:"cluster"`
		Wallet  custody.WalletPublic    `json:"wallet"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &deriveOut)
	if len(deriveOut.Cluster.WalletIDs) != 3 || deriveOut.Wallet.DerivationPath != "m/44'/501'/2'/0'" {
		t.Fatalf("unexpected cluster derive result: %+v", deriveOut)
	}

	expRec := postWithStep("/api/v1/wallets/clusters/"+cluster.ID+"/export-recovery", `{"passphrase":"sprint6b-hd-backup-passphrase"}`, getStepUp("backup", cluster.HDRootID))
	if expRec.Code != 200 {
		t.Fatalf("cluster export-recovery status=%d body=%s", expRec.Code, expRec.Body.String())
	}
	var expOut struct {
		Archive     json.RawMessage `json:"archive"`
		Fingerprint string          `json:"fingerprint"`
	}
	_ = json.Unmarshal(expRec.Body.Bytes(), &expOut)
	if len(expOut.Archive) == 0 || len(expOut.Fingerprint) != 64 {
		t.Fatalf("unexpected export-recovery output: fp=%s", expOut.Fingerprint)
	}

	// 3. whale_copy trigger HTTP POST MUST fail closed with HTTP 400.
	whBody, _ := json.Marshal(trade.CreateSolanaTriggerRequest{
		WalletID:         wallets[0].ID,
		Kind:             trade.TriggerKindWhaleCopy,
		InputMint:        onchain.SOL,
		OutputMint:       onchain.USDC,
		AmountHuman:      "0.1",
		WhaleAddress:     wallets[1].PublicKey,
		MinWhaleTradeUSD: 500,
	})
	whRec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/trade/solana/triggers", string(whBody), token, srv.URL, csrf)
	if whRec.Code != 400 || !strings.Contains(whRec.Body.String(), "whale_copy") {
		t.Fatalf("expected HTTP 400 rejecting whale_copy trigger, got (%d): %s", whRec.Code, whRec.Body.String())
	}

	// 4. submit-signed on a Mainnet hardware wallet MUST fail closed when --execution-profile=off / --allow-live-custody=false.
	hwPub, _, _ := ed25519.GenerateKey(rand.Reader)
	hw, err := cs.AttachExternalWallet(ctx, custody.CustodyHardware, "Ledger Mainnet", custody.RoleVault, onchain.Base58(hwPub), "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("AttachExternalWallet: %v", err)
	}
	subRec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/"+hw.ID+"/reviews/rev_fake/submit-signed", `{"signedTxBase64":"AAAA"}`, token, srv.URL, csrf)
	if subRec.Code != 403 {
		t.Fatalf("expected HTTP 403 mainnet custody lock on submit-signed, got (%d): %s", subRec.Code, subRec.Body.String())
	}
}
