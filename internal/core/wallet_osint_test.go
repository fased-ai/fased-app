package core

import (
	"context"
	"encoding/json"
	"net/http"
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
