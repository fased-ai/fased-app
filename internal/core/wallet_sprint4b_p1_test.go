package core

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

type coreSprint4BRT func(*http.Request) (*http.Response, error)

func (f coreSprint4BRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func coreJSONResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestSprint4BWalletClusterUsesRealSLIP10HD(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true

	cluster, wallets, err := srv.Store.funds.CreateWalletCluster(t.Context(), walletsvc.CreateWalletClusterRequest{
		Name:   "Alpha HD",
		Count:  3,
		Role:   custody.RoleTrading,
		RPCURL: custody.OfficialDevnetRPC,
	})
	if err != nil {
		t.Fatalf("CreateWalletCluster failed: %v", err)
	}
	if cluster.HDRootID == "" {
		t.Fatal("expected cluster.HDRootID to be populated from signer HD root")
	}
	if cluster.DerivationPathBase != "m/44'/501'/i'/0'" || len(wallets) != 3 {
		t.Fatalf("unexpected cluster: %+v len=%d", cluster, len(wallets))
	}
	for i, w := range wallets {
		wantPath := fmt.Sprintf("m/44'/501'/%d'/0'", i)
		if w.HDRootID != cluster.HDRootID || w.DerivationPath != wantPath {
			t.Fatalf("wallet %d expected root=%s path=%s, got root=%s path=%s", i, cluster.HDRootID, wantPath, w.HDRootID, w.DerivationPath)
		}
	}
}

func TestSprint4BTokenIncineratorCatchesUnpricedSpamDustAndProtectsVerified(t *testing.T) {
	t.Parallel()

	spamMint := "9SpamMint11111111111111111111111111111111111"
	emptyMint := "8EmptyMint1111111111111111111111111111111111"
	verifiedUnpricedMint := "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN" // pinned verified JUP
	usdcMint := onchain.USDC

	rt := coreSprint4BRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "getGenesisHash":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"`+custody.SolanaDevnetGenesis+`"}`), nil
		case "getSlot":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":100}`), nil
		case "getTokenAccountsByOwner":
			// Return 4 accounts: empty ATA, unpriced spam dust, verified JUP (unpriced), and protected USDC.
			if strings.Contains(string(raw), custody.SolanaToken2022) {
				return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[]}}`), nil
			}
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[
				{"account":{"data":{"parsed":{"info":{"mint":"`+emptyMint+`","tokenAmount":{"amount":"0","decimals":6,"uiAmountString":"0"}}}}}},
				{"account":{"data":{"parsed":{"info":{"mint":"`+spamMint+`","tokenAmount":{"amount":"42","decimals":6,"uiAmountString":"0.000042"}}}}}},
				{"account":{"data":{"parsed":{"info":{"mint":"`+verifiedUnpricedMint+`","tokenAmount":{"amount":"1000000","decimals":6,"uiAmountString":"1"}}}}}},
				{"account":{"data":{"parsed":{"info":{"mint":"`+usdcMint+`","tokenAmount":{"amount":"100","decimals":6,"uiAmountString":"0.0001"}}}}}}
			]}}`), nil
		default:
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[]}}`), nil
		}
	})

	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	srv.Store.marketDataTransport = rt

	svc, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(t.Context(), "Incinerator Wallet", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}

	// Without ConfirmBurnMints, unpriced tokens (even unverified) must NEVER be auto-targeted as dust_token.
	resFailClosed, err := srv.Store.funds.ScanReclaimRent(t.Context(), walletsvc.RentReclaimRequest{
		WalletIDs:   []string{w.ID},
		IncludeDust: true,
		Execute:     false,
	})
	if err != nil {
		t.Fatalf("ScanReclaimRent failed: %v", err)
	}
	failClosedByMint := map[string]string{}
	for _, it := range resFailClosed.Items {
		failClosedByMint[it.Mint] = it.Kind
	}
	if failClosedByMint[emptyMint] != "empty_ata" {
		t.Fatalf("expected empty ATA to be planned, got items=%+v", resFailClosed.Items)
	}
	if _, hasSpam := failClosedByMint[spamMint]; hasSpam {
		t.Fatalf("unpriced mint %s must NOT be auto-targeted without ConfirmBurnMints: %+v", spamMint, resFailClosed.Items)
	}
	if _, hasJUP := failClosedByMint[verifiedUnpricedMint]; hasJUP {
		t.Fatalf("verified token JUP must NEVER be targeted as unpriced spam dust: %+v", resFailClosed.Items)
	}
	if _, hasUSDC := failClosedByMint[usdcMint]; hasUSDC {
		t.Fatalf("protected mint USDC must NEVER be targeted by dust incinerator: %+v", resFailClosed.Items)
	}

	// With explicit ConfirmBurnMints, the confirmed spam mint is planned while USDC and unconfirmed JUP remain protected.
	res, err := srv.Store.funds.ScanReclaimRent(t.Context(), walletsvc.RentReclaimRequest{
		WalletIDs:        []string{w.ID},
		IncludeDust:      true,
		ConfirmBurnMints: []string{spamMint, usdcMint},
		Execute:          false,
	})
	if err != nil {
		t.Fatalf("ScanReclaimRent with ConfirmBurnMints failed: %v", err)
	}
	foundByMint := map[string]string{}
	for _, it := range res.Items {
		foundByMint[it.Mint] = it.Kind
	}
	if foundByMint[emptyMint] != "empty_ata" {
		t.Fatalf("expected empty ATA to be planned, got items=%+v", res.Items)
	}
	if foundByMint[spamMint] != "dust_token" {
		t.Fatalf("expected explicitly confirmed spam mint %s to be planned as dust_token, got items=%+v", spamMint, res.Items)
	}
	if _, hasJUP := foundByMint[verifiedUnpricedMint]; hasJUP {
		t.Fatalf("verified token JUP must NEVER be targeted as dust without confirmation: %+v", res.Items)
	}
	if _, hasUSDC := foundByMint[usdcMint]; hasUSDC {
		t.Fatalf("protected mint USDC must NEVER be targeted even if listed in ConfirmBurnMints: %+v", res.Items)
	}
}

func TestSprint4BTaxCSVPaginatesPastOld20TxCap(t *testing.T) {
	t.Parallel()

	var wPubkey string
	var missing atomic.Bool
	missing.Store(true)
	rt := coreSprint4BRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "getGenesisHash":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"`+custody.SolanaDevnetGenesis+`"}`), nil
		case "getSlot":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":100}`), nil
		case "getBalance":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":1000000000}}`), nil
		case "getTokenAccountsByOwner":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[]}}`), nil
		case "getSignaturesForAddress":
			var cfg map[string]any
			if len(req.Params) > 1 {
				_ = json.Unmarshal(req.Params[1], &cfg)
			}
			before, _ := cfg["before"].(string)
			// Return 100 entries on page 1 and 25 on page 2 -> 125 total receives!
			var sigs []map[string]any
			if before == "" {
				for i := 0; i < 100; i++ {
					sigs = append(sigs, map[string]any{
						"signature": fmt.Sprintf("Page1Sig%03d", i),
						"slot":      2000 - i,
						"blockTime": 1700002000 - i,
						"err":       nil,
					})
				}
			} else if before == "Page1Sig099" {
				for i := 0; i < 25; i++ {
					sigs = append(sigs, map[string]any{
						"signature": fmt.Sprintf("Page2Sig%03d", i),
						"slot":      1900 - i,
						"blockTime": 1700001900 - i,
						"err":       nil,
					})
				}
			}
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": sigs})
			return coreJSONResp(http.StatusOK, string(b)), nil
		case "getTransaction":
			if string(req.Params[0]) == `"Page2Sig024"` && missing.Load() {
				return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
			}
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"slot":1900,"blockTime":1700001900,"meta":{"err":null,"fee":5000,"preBalances":[1000000000,500000000],"postBalances":[900000000,600000000],"preTokenBalances":[],"postTokenBalances":[]},"transaction":{"message":{"accountKeys":["11111111111111111111111111111112","%s"]}}}}`, wPubkey)
			return coreJSONResp(http.StatusOK, body), nil
		default:
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
		}
	})

	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.marketDataTransport = rt

	svc, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(t.Context(), "Tax Full Wallet", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	wPubkey = w.PublicKey

	if data, _, err := srv.Store.journalSources().BuildTaxExportCSV(t.Context(), "standard", "devnet"); err == nil || len(data) != 0 {
		t.Errorf("exported incomplete transaction history: %d bytes, %v", len(data), err)
	}
	missing.Store(false)
	rawCSV, _, err := srv.Store.journalSources().BuildTaxExportCSV(t.Context(), "standard", "devnet")
	if err != nil {
		t.Fatalf("BuildTaxExportCSV failed: %v", err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(rawCSV))).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV failed: %v", err)
	}
	// Header + 125 paginated on-chain receives (proving both >20 and multi-page >100 export).
	if len(rows) != 126 {
		t.Fatalf("expected 126 CSV rows (header + 125 paginated receives), got %d", len(rows))
	}
}

func TestSprint4BTaxCSVSeenSigsPreFilterSkipsGetTransaction(t *testing.T) {
	t.Parallel()

	var wPubkey string
	fetchedTxs := map[string]int{}
	const localSig = "LocalLedgerSig11111111111111111111111111111111111111111111111111111111111111111111"
	const unknownSig = "UnknownRecvSig2222222222222222222222222222222222222222222222222222222222222222222"

	rt := coreSprint4BRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "getGenesisHash":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"`+custody.SolanaDevnetGenesis+`"}`), nil
		case "getSlot":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":100}`), nil
		case "getBalance":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":1000000000}}`), nil
		case "getTokenAccountsByOwner":
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"value":[]}}`), nil
		case "getSignaturesForAddress":
			body, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": []map[string]any{
					{"signature": localSig, "slot": 200, "blockTime": 1700002000, "err": nil},
					{"signature": unknownSig, "slot": 199, "blockTime": 1700001990, "err": nil},
				},
			})
			return coreJSONResp(http.StatusOK, string(body)), nil
		case "getTransaction":
			var sig string
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params[0], &sig)
			}
			fetchedTxs[sig]++
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"slot":199,"blockTime":1700001990,"meta":{"err":null,"fee":5000,"preBalances":[1000000000,500000000],"postBalances":[900000000,600000000],"preTokenBalances":[],"postTokenBalances":[]},"transaction":{"message":{"accountKeys":["11111111111111111111111111111112","%s"]}}}}`, wPubkey)
			return coreJSONResp(http.StatusOK, body), nil
		default:
			return coreJSONResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":null}`), nil
		}
	})

	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.marketDataTransport = rt

	svc, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(t.Context(), "Tax PreFilter Wallet", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	wPubkey = w.PublicKey

	// Execute a real confirmed local ledger entry? Or call FetchWalletHistoryPageFiltered directly + verify BuildTaxExportCSV:
	// First verify FetchWalletHistoryPageFiltered directly skips localSig with 0 getTransaction calls.
	page, err := svc.FetchWalletHistoryPageFiltered(t.Context(), w.ID, 10, "", []string{localSig})
	if err != nil {
		t.Fatalf("FetchWalletHistoryPageFiltered: %v", err)
	}
	if len(page) != 2 || page[0].Status != "skipped" || page[1].Status != "confirmed" {
		t.Fatalf("unexpected filtered history result: %+v", page)
	}
	if fetchedTxs[localSig] != 0 || fetchedTxs[unknownSig] != 1 {
		t.Fatalf("expected 0 getTransaction calls for skipped localSig and 1 for unknownSig, got %+v", fetchedTxs)
	}
}

func TestStep6UnavailableCustodyBackend(t *testing.T) {
	if backend, err := (&Store{}).custodyBackend(); err == nil || backend != nil {
		t.Fatalf("failed custody initialization exposed a backend: present=%t err=%v", backend != nil, err)
	}
}
