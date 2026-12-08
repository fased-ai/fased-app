package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestWave6OSINTSleuthBubbleMapAndQuotas(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()
	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Address detection (Solana wallet vs mint vs EVM 0x)
	detMint := st.DetectOSINTAddress(ctx, onchain.USDC, "mainnet-beta")
	if detMint.Kind != "solana_mint" {
		t.Fatalf("expected solana_mint for USDC, got %+v", detMint)
	}
	detSol := st.DetectOSINTAddress(ctx, "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp", "mainnet-beta")
	if detSol.Kind != "solana_wallet" {
		t.Fatalf("expected solana_wallet, got %+v", detSol)
	}
	detEVM := st.DetectOSINTAddress(ctx, "0x1111111111111111111111111111111111111111", "")
	if detEVM.Kind != "evm_wallet" {
		t.Fatalf("expected evm_wallet, got %+v", detEVM)
	}

	// 2. Wallet Sleuth HTTP endpoint + 5m cache + Hyperliquid support
	slBody, _ := json.Marshal(WalletSleuthRequest{
		Address: "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp",
		Chain:   "solana",
		Cluster: "mainnet-beta",
	})
	resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/osint/sleuth", ts.URL, token, csrf, string(slBody), "application/json")
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("POST osint/sleuth status %d", resp.StatusCode)
	}
	var sl WalletSleuthResponse
	_ = json.NewDecoder(resp.Body).Decode(&sl)
	resp.Body.Close()
	if sl.Funder == nil || sl.Funder.Label != "Binance Hot Wallet" || len(sl.Nodes) < 5 || len(sl.Edges) < 4 || len(sl.Activities) < 3 {
		t.Fatalf("unexpected Solana sleuth result: %+v", sl)
	}

	// Second call hits cache
	respCached := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/osint/sleuth", ts.URL, token, csrf, string(slBody), "application/json")
	var slCached WalletSleuthResponse
	_ = json.NewDecoder(respCached.Body).Decode(&slCached)
	respCached.Body.Close()
	if !slCached.Cached {
		t.Fatalf("expected cached=true on repeat sleuth call")
	}

	hlSleuth, err := st.SleuthWallet(ctx, WalletSleuthRequest{
		Address: "0x2222222222222222222222222222222222222222",
		Chain:   "hyperliquid",
	})
	if err != nil || hlSleuth.BalanceSymbol != "USDC" || len(hlSleuth.Nodes) < 3 {
		t.Fatalf("Hyperliquid sleuth failed: res=%+v err=%v", hlSleuth, err)
	}

	// 3. Token Mint Holder & Cluster Bubble Map endpoint
	tmBody, _ := json.Marshal(TokenBubbleMapRequest{
		Mint:    onchain.USDC,
		Cluster: "mainnet-beta",
		Depth:   "fast",
	})
	tmResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/osint/token-map", ts.URL, token, csrf, string(tmBody), "application/json")
	if tmResp.StatusCode != http.StatusOK {
		tmResp.Body.Close()
		t.Fatalf("POST osint/token-map status %d", tmResp.StatusCode)
	}
	var tm TokenBubbleMapResponse
	_ = json.NewDecoder(tmResp.Body).Decode(&tm)
	tmResp.Body.Close()
	if tm.Symbol != "USDC" || len(tm.Clusters) < 2 || tm.Top10Pct <= 0 || tm.ConnectedPct <= 0 || len(tm.Edges) < 2 {
		t.Fatalf("unexpected token bubble map: %+v", tm)
	}

	// 4. Pause OSINT engine via ServiceQuotaRule -> blocks non-fixture osint/sleuth
	if _, qErr := st.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:     "helius",
		Category:      "data_api",
		Label:         "Helius",
		PausedEngines: []string{"osint"},
	}); qErr != nil {
		t.Fatalf("UpsertServiceQuota: %v", qErr)
	}
	stNoFix := fixtureStore(t)
	stNoFix.providerFixture = false
	if _, uErr := stNoFix.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:     "helius",
		Category:      "data_api",
		Label:         "Helius",
		PausedEngines: []string{"osint"},
	}); uErr != nil {
		t.Fatalf("UpsertServiceQuota stNoFix: %v", uErr)
	}
	// 5. Watchlist token mint + tags auto-enrich Investigate labels & tags
	tokItem, addErr := st.AddWatchedWallet(ctx, WatchedWalletInput{
		Chain:   "solana",
		Kind:    "token",
		Symbol:  "USDC",
		Address: onchain.USDC,
		Label:   "USD Coin Watch",
		Tags:    []string{"Core", "Stable"},
	})
	if addErr != nil || tokItem.Kind != "token" || tokItem.Symbol != "USDC" || len(tokItem.Tags) != 2 {
		t.Fatalf("AddWatchedWallet(token) failed: item=%+v err=%v", tokItem, addErr)
	}
	patched, pErr := st.UpdateWatchedWallet(ctx, tokItem.ID, WatchedWalletPatch{
		Tags: &[]string{"Whale", "Stable"},
	})
	if pErr != nil || len(patched.Tags) != 2 || patched.Tags[0] != "Whale" {
		t.Fatalf("UpdateWatchedWallet(tags) failed: item=%+v err=%v", patched, pErr)
	}
	if chk, cErr := st.CheckWatchedWallets(ctx, []string{tokItem.ID}); cErr != nil || chk.Checked != 1 {
		t.Fatalf("CheckWatchedWallets(token) failed: chk=%+v err=%v", chk, cErr)
	}
	_, _ = st.AddWatchedWallet(ctx, WatchedWalletInput{
		Chain:   "solana",
		Kind:    "wallet",
		Address: "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin",
		Label:   "My Sniper Buddy",
		Tags:    []string{"Smart Money", "Sniper"},
	})
	slEnriched, eErr := st.SleuthWallet(ctx, WalletSleuthRequest{
		Address: "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp",
		Chain:   "solana",
		Cluster: "mainnet-beta",
	})
	if eErr != nil {
		t.Fatalf("enriched SleuthWallet: %v", eErr)
	}
	foundTag := false
	for _, n := range slEnriched.Nodes {
		if n.Address == "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin" && n.Label == "My Sniper Buddy" && len(n.Tags) >= 2 {
			foundTag = true
		}
	}
	if !foundTag {
		t.Fatalf("expected SleuthWallet node auto-labeled from Watchlist tags, got nodes=%+v", slEnriched.Nodes)
	}

	if _, bErr := stNoFix.BuildTokenBubbleMap(ctx, TokenBubbleMapRequest{Mint: onchain.USDC}); bErr == nil {
		t.Fatalf("expected paused osint engine to block BuildTokenBubbleMap")
	}
}

type roundTripFuncCore func(*http.Request) (*http.Response, error)

func (f roundTripFuncCore) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestHeliusParsedEventsHistoryAndWatchlistTokenMeta(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = false
	ctx := context.Background()

	targetWallet := "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"
	counterpartyA := "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	var sawParsedReq bool
	var sawLegacyTransfers bool
	st.marketDataTransport = roundTripFuncCore(func(r *http.Request) (*http.Response, error) {
		u := r.URL.String()
		if strings.Contains(u, "/v1/parsed-events/transaction-history") {
			sawParsedReq = true
			rawBody, _ := io.ReadAll(r.Body)
			var reqBody map[string]any
			_ = json.Unmarshal(rawBody, &reqBody)
			if reqBody["address"] != targetWallet || reqBody["rawTransaction"] != "none" || reqBody["status"] != "succeeded" {
				t.Fatalf("unexpected Parsed Events request body: %s", rawBody)
			}
			body, _ := json.Marshal(map[string]any{
				"data": []map[string]any{
					{
						"signature":    "sigParsed1",
						"parserStatus": "OK",
						"parsed": map[string]any{
							"slot":              100,
							"blockTime":         1700000100,
							"transactionStatus": "OK",
							"nativeTransfers": []map[string]any{
								{
									"fromUserAccount": counterpartyA,
									"toUserAccount":   targetWallet,
									"amount":          uint64(2_500_000_000),
								},
							},
							"tokenTransfers": []map[string]any{
								{
									"fromUserAccount": targetWallet,
									"toUserAccount":   counterpartyA,
									"rawTokenAmount":  "15000000",
									"decimals":        6,
									"mint":            onchain.USDC,
								},
							},
						},
					},
				},
			})
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
		if strings.Contains(u, "/transfers") {
			sawLegacyTransfers = true
		}
		return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})

	items, status, err := st.callHeliusParsedHistory(ctx, "https://mainnet.helius-rpc.com/?api-key=test-helius", targetWallet, 40)
	if err != nil || status != http.StatusOK || len(items) != 1 || !sawParsedReq || sawLegacyTransfers {
		t.Fatalf("callHeliusParsedHistory failed: items=%d status=%d err=%v parsed=%v legacy=%v", len(items), status, err, sawParsedReq, sawLegacyTransfers)
	}
	if parseHeliusRawTokenAmount(items[0].Parsed.TokenTransfers[0].RawTokenAmount, items[0].Parsed.TokenTransfers[0].Decimals) != 15.0 {
		t.Fatalf("expected token transfer 15.0, got %+v", items[0].Parsed.TokenTransfers[0])
	}

	// Verify Watchlist Solana token auto-enrichment from pinned/cached Jupiter metadata (0 RPC credits)
	stFix := fixtureStore(t)
	stFix.providerFixture = true
	added, aErr := stFix.AddWatchedWallet(ctx, WatchedWalletInput{
		Chain:   "solana",
		Kind:    "token",
		Address: onchain.USDC,
	})
	if aErr != nil {
		t.Fatalf("AddWatchedWallet(USDC): %v", aErr)
	}
	if added.Symbol != "USDC" || added.Verified == nil || !*added.Verified || added.Label == shortWatchAddr(onchain.USDC) {
		t.Fatalf("expected USDC metadata auto-enriched on watchlist add, got %+v", added)
	}
	listed, lErr := stFix.ListWatchedWallets(ctx)
	if lErr != nil || len(listed) != 1 || listed[0].Symbol != "USDC" || listed[0].PriceUSD <= 0 {
		t.Fatalf("expected enriched USDC on ListWatchedWallets, got %+v err=%v", listed, lErr)
	}
}

func TestP2OSINT429AndQuotaNeverFallbackToTransfers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := fixtureStore(t)

	const targetWallet = "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"
	const targetMint = "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"
	var legacyTransfersCalls atomic.Int32

	st.syncSolanaRPCPluginFromCustody(ctx, "mainnet-beta", "https://mainnet.helius-rpc.com/?api-key=test-p2-429")
	st.marketDataTransport = roundTripFuncCore(func(r *http.Request) (*http.Response, error) {
		u := r.URL.String()
		if strings.Contains(u, "/v1/parsed-events/transaction-history") {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":"rate limited"}`))}, nil
		}
		if strings.Contains(u, "/transfers") {
			legacyTransfersCalls.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":[]}`))}, nil
		}
		if strings.Contains(u, "/funded-by") {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":"rate limited"}`))}, nil
		}
		if strings.Contains(u, "/v1/wallet/batch-identity") {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`[]`))}, nil
		}
		if strings.Contains(u, "helius-rpc.com") {
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(raw, &req)
			switch req.Method {
			case "getBalance":
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":1000000000}}`))}, nil
			case "getTokenAccounts":
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"token_accounts":[]}}`))}, nil
			case "getSignaturesForAddress":
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":[]}`))}, nil
			case "getAccountInfo":
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":null}}`))}, nil
			case "getTokenSupply":
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":{"uiAmount":1000,"decimals":6,"uiAmountString":"1000"}}}`))}, nil
			case "getTokenLargestAccounts":
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":[]}}`))}, nil
			}
		}
		return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})

	if _, err := st.SleuthWallet(ctx, WalletSleuthRequest{Address: targetWallet, Chain: "solana", Cluster: "mainnet-beta"}); err != nil {
		t.Fatalf("SleuthWallet on 429 parsed-events: %v", err)
	}
	if _, err := st.BuildTokenBubbleMap(ctx, TokenBubbleMapRequest{Mint: targetMint, Cluster: "mainnet-beta", Depth: "fast"}); err != nil {
		t.Fatalf("BuildTokenBubbleMap on 429 parsed-events: %v", err)
	}
	if got := legacyTransfersCalls.Load(); got != 0 {
		t.Fatalf("expected 0 /transfers fallback calls on HTTP 429, got %d", got)
	}
}
