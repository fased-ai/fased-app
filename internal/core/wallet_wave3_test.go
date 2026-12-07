package core

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
)

func TestWave3SolanaBridgeAndPrivateSendFixtureAndGuards(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()

	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	trader, err := svc.CreateNativeWallet(ctx, "Wave3 Trader", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet trader: %v", err)
	}
	vault, err := svc.CreateNativeWallet(ctx, "Wave3 Vault", custody.RoleVault, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet vault: %v", err)
	}

	bQuote, err := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "base",
		DestinationAddress: "0x1111111111111111111111111111111111111111",
		Provider:           "relay",
	})
	if err != nil {
		t.Fatalf("QuoteSolanaBridge: %v", err)
	}
	if !bQuote.DepositReady || bQuote.DestinationChain != "base" || bQuote.DepositAddress == "" {
		t.Fatalf("unexpected bridge quote: %+v", bQuote)
	}

	if _, err := st.PrepareSolanaBridge(ctx, SolanaBridgePrepareRequest{
		SourceWalletID:     vault.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "base",
		DestinationAddress: bQuote.DestinationAddress,
		DepositAddress:     bQuote.DepositAddress,
	}); err == nil {
		t.Fatalf("expected vault wallet to be denied for bridge deposit")
	}

	if _, err := st.QuoteSolanaBridge(ctx, SolanaBridgeQuoteRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "unknown-chain",
		DestinationAddress: "0x1111111111111111111111111111111111111111",
	}); err == nil {
		t.Fatalf("expected invalid destinationChain to fail")
	}

	pQuote, err := st.QuotePrivateSend(ctx, PrivateSendQuoteRequest{
		SourceWalletID:   trader.ID,
		Asset:            "SOL",
		AmountHuman:      "0.5",
		RecipientAddress: trader.PublicKey,
		Provider:         "rocketx",
	})
	if err != nil {
		t.Fatalf("QuotePrivateSend: %v", err)
	}
	if pQuote.Layer != "PAL" || !pQuote.DepositReady || pQuote.DepositAddress == "" || pQuote.PlatformFeeBps != 0 {
		t.Fatalf("unexpected private send quote: %+v", pQuote)
	}

	if _, err := st.PreparePrivateSend(ctx, PrivateSendPrepareRequest{
		SourceWalletID:   vault.ID,
		Asset:            "SOL",
		AmountHuman:      "0.5",
		RecipientAddress: trader.PublicKey,
		DepositAddress:   pQuote.DepositAddress,
	}); err == nil {
		t.Fatalf("expected vault wallet to be denied for Private Send")
	}

	quotas, err := st.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatalf("ListServiceQuotas: %v", err)
	}
	foundRocketx := false
	for _, q := range quotas {
		if q.ServiceID == "rocketx" {
			foundRocketx = true
			if q.CreditsToday < 1 || q.BySource["private-send"] < 1 {
				t.Fatalf("expected rocketx private-send usage >= 1, got %+v", q)
			}
		}
	}
	if !foundRocketx {
		t.Fatalf("rocketx rule missing from service quotas")
	}

	// Verify non-fixture deposit binding enforcement rejects unverified deposit address.
	st.providerFixture = false
	if _, err := st.PrepareSolanaBridge(ctx, SolanaBridgePrepareRequest{
		SourceWalletID:     trader.ID,
		SourceAsset:        "SOL",
		AmountHuman:        "0.5",
		DestinationChain:   "base",
		DestinationAddress: "0x1111111111111111111111111111111111111111",
		DepositAddress:     "11111111111111111111111111111111",
	}); err == nil {
		t.Fatalf("expected unverified bridge depositAddress to be rejected in non-fixture mode")
	}
	if _, err := st.PreparePrivateSend(ctx, PrivateSendPrepareRequest{
		SourceWalletID:   trader.ID,
		Asset:            "SOL",
		AmountHuman:      "0.5",
		RecipientAddress: trader.PublicKey,
		DepositAddress:   "11111111111111111111111111111111",
	}); err == nil {
		t.Fatalf("expected unverified PAL depositAddress to be rejected in non-fixture mode")
	}
}

func TestWave3WatchlistBatchImportAndCheckAlerts(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()

	autoSvc, err := st.automationService()
	if err != nil {
		t.Fatalf("automationService: %v", err)
	}

	batchRaw := `
# comment line should be ignored
7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp, Alpha Miner
0x1111111111111111111111111111111111111111 # Main EVM Treasury
evm,0x1111111111111111111111111111111111111111,Duplicate EVM
bad-address-line
`
	res, err := st.BatchImportWatchedWallets(ctx, WatchedWalletBatchRequest{RawText: batchRaw})
	if err != nil {
		t.Fatalf("BatchImportWatchedWallets: %v", err)
	}
	if res.Added != 2 || res.Skipped != 1 || len(res.Errors) != 1 || len(res.Items) != 2 {
		t.Fatalf("unexpected batch result: added=%d skipped=%d errs=%v len=%d", res.Added, res.Skipped, res.Errors, len(res.Items))
	}

	chk, err := st.CheckWatchedWallets(ctx, nil)
	if err != nil {
		t.Fatalf("CheckWatchedWallets: %v", err)
	}
	if chk.Checked != 2 || len(chk.Events) != 2 {
		t.Fatalf("expected 2 checked & 2 fixture watch events, got %+v", chk)
	}

	ntfPage, err := autoSvc.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceWallets, Limit: 20})
	if err != nil {
		t.Fatalf("ListNotifications: %v", err)
	}
	watchAlerts := 0
	for _, n := range ntfPage.Notifications {
		if n.Source == automation.SourceWallets && n.EventKey == "watch" {
			watchAlerts++
		}
	}
	if watchAlerts < 2 {
		t.Fatalf("expected >= 2 wallet watch notifications, got %d", watchAlerts)
	}

	ts, token, csrf := startV2HTTPTestServer(t, st)
	targetID := res.Items[0].ID

	patchBody, _ := json.Marshal(map[string]any{"alertsEnabled": false, "label": "Renamed Watch"})
	patchResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/watch/"+targetID, ts.URL, token, csrf, string(patchBody), "application/json")
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH watch status %d", patchResp.StatusCode)
	}

	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/wallets/watch/"+targetID, ts.URL, token, csrf, "", "application/json")
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE watch status %d", delResp.StatusCode)
	}

	rem, err := st.ListWatchedWallets(ctx)
	if err != nil || len(rem) != 1 {
		t.Fatalf("expected 1 watched wallet remaining, got len=%d err=%v", len(rem), err)
	}
}
