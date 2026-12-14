package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type pr5g5MockHLTransport struct {
	fn func(*http.Request) (*http.Response, error)
}

func (m *pr5g5MockHLTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return m.fn(r)
}

func (m *pr5g5MockHLTransport) ControlledFixture() bool { return true }

func TestPR5G5_PaperPartialCloseExcursionAndTrueRisk(t *testing.T) {
	store := fixtureStore(t)

	ts, err := store.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	ds, err := store.deskService()
	if err != nil {
		t.Fatal(err)
	}

	// Open 0.1 BTC Long with real Stop (strictly below fixture market range ~88.8k–100.2k).
	plan, err := ts.SubmitOrder(t.Context(), trade.OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "BTC",
		Strategy:      trade.StrategyMarket,
		Side:          trade.SideBuy,
		Quantity:      0.1,
		StopPrice:     80000,
		Leverage:      5,
		ExecutionMode: trade.ExecutionModePaper,
		MarginMode:    "cross",
	})
	if err != nil {
		t.Fatalf("open paper long failed: %v", err)
	}
	entryPx := plan.AvgFillPrice
	if entryPx <= 0 {
		t.Fatalf("expected positive AvgFillPrice, got %+v", plan)
	}
	expectedTotalRisk := math.Abs(entryPx-80000) * 0.1

	nowSec := time.Now().Unix()
	// Simulate adverse excursion (-1.5%) then favorable excursion (+3%).
	_, _ = ts.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "BTC", entryPx*0.985, nowSec+1)
	_, _ = ts.ProcessTick(t.Context(), marketdata.VenueHyperliquid, "BTC", entryPx*1.03, nowSec+2)

	// Partial close 0.04 BTC and final close 0.06 BTC via ClosePaperPosition (marks at live excursion price).
	if _, err := ts.SubmitOrder(t.Context(), trade.OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "BTC",
		Strategy:      trade.StrategyMarket,
		Side:          trade.SideSell,
		Quantity:      0.04,
		ReduceOnly:    true,
		ExecutionMode: trade.ExecutionModePaper,
	}); err != nil {
		t.Fatalf("partial close failed: %v", err)
	}
	if _, err := ts.SubmitOrder(t.Context(), trade.OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "BTC",
		Strategy:      trade.StrategyMarket,
		Side:          trade.SideSell,
		Quantity:      0.06,
		ReduceOnly:    true,
		ExecutionMode: trade.ExecutionModePaper,
	}); err != nil {
		t.Fatalf("final close failed: %v", err)
	}

	entries, err := ds.ListJournalFiltered(t.Context(), desk.JournalFilter{Source: "paper", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 journal rows (partial + final close), got %d: %+v", len(entries), entries)
	}
	var sumQty, sumRisk float64
	for _, e := range entries {
		sumQty += e.Quantity
		sumRisk += e.InitialRiskUSD
		if e.MAEUSD <= 0 || e.MFEUSD <= 0 {
			t.Fatalf("expected real intratrade MAE/MFE on paper leg, got mae=%v mfe=%v (%+v)", e.MAEUSD, e.MFEUSD, e)
		}
		if e.Venue != marketdata.VenueHyperliquid {
			t.Fatalf("expected real venue %q, got %q", marketdata.VenueHyperliquid, e.Venue)
		}
		if e.InitialRiskUSD <= 0 {
			t.Fatalf("expected real stop-based InitialRiskUSD on stopped paper trade, got %+v", e)
		}
	}
	if math.Abs(sumQty-0.1) > 1e-6 {
		t.Fatalf("expected leg quantities summing to 0.1 (no double count), got %v", sumQty)
	}
	if math.Abs(sumRisk-expectedTotalRisk) > 2.0 {
		t.Fatalf("expected proportional initialRisk summing to ~%.2f, got %.2f", expectedTotalRisk, sumRisk)
	}
}

func TestPR5G5_HyperliquidSpotFIFOTidUniquenessAndAutoSync(t *testing.T) {
	nowMs := int64(1765000000000)
	spotNames := map[string]string{"@107": "HYPE/USDC"}
	fills := []hyperliquid.UserFill{
		// Spot Buy 10 HYPE @ $20 with 0.01 HYPE base-token fee ($0.20 USD).
		{Coin: "@107", Side: "B", Dir: "Buy", Px: "20", Sz: "10", Fee: "0.01", FeeToken: "HYPE", ClosedPnl: "0", Time: nowMs - 600_000, Oid: 500, Tid: 9001},
		// Two partial Spot Sells in the exact same millisecond with distinct Tid.
		{Coin: "@107", Side: "A", Dir: "Sell", Px: "25", Sz: "4", Fee: "0.10", FeeToken: "USDC", ClosedPnl: "0", Time: nowMs - 60_000, Oid: 501, Tid: 9002},
		{Coin: "@107", Side: "A", Dir: "Sell", Px: "25", Sz: "6", Fee: "0.15", FeeToken: "USDC", ClosedPnl: "0", Time: nowMs - 60_000, Oid: 501, Tid: 9003},
	}

	entries := matchHyperliquidRoundTrips("venue_hl_spot", "mainnet", fills, spotNames, nowMs)
	if len(entries) != 2 {
		t.Fatalf("expected 2 distinct Spot FIFO legs, got %d: %+v", len(entries), entries)
	}
	if entries[0].ID == entries[1].ID {
		t.Fatalf("expected Tid-disambiguated unique IDs for same-ms partial fills, got duplicate %q", entries[0].ID)
	}
	if entries[0].Symbol != "HYPE/USDC" || entries[1].Symbol != "HYPE/USDC" {
		t.Fatalf("expected @107 resolved to HYPE/USDC, got %q / %q", entries[0].Symbol, entries[1].Symbol)
	}
	// Leg 1: 4 * (25 - 20) = 20 gross; entry fee alloc = 0.20 * 0.4 = 0.08 + 0.10 exit fee = 0.18 -> net 19.82.
	if math.Abs(entries[0].FeeUSD-0.18) > 1e-4 || math.Abs(entries[0].PnLUSD-19.82) > 1e-2 {
		t.Fatalf("unexpected Spot leg 1 fee/pnl: fee=%v pnl=%v", entries[0].FeeUSD, entries[0].PnLUSD)
	}
	// Zero fake 2% risk on HL fills.
	if entries[0].InitialRiskUSD != 0 || entries[0].RiskUSD != 0 || entries[0].PnLR != 0 {
		t.Fatalf("expected zero fake risk/R on HL spot fill, got %+v", entries[0])
	}

	// Verify debounced hl_user auto-sync persists fills from mock HL /info userFillsByTime.
	origDelay := hlJournalAutoSyncDelay
	hlJournalAutoSyncDelay = 25 * time.Millisecond
	t.Cleanup(func() { hlJournalAutoSyncDelay = origDelay })

	userAddr := "0x1111111111111111111111111111111111111111"
	rt := &pr5g5MockHLTransport{
		fn: func(r *http.Request) (*http.Response, error) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			typ, _ := body["type"].(string)
			var out []byte
			switch typ {
			case "userFillsByTime", "userFills":
				out, _ = json.Marshal([]hyperliquid.UserFill{
					{Coin: "BTC", Side: "B", Dir: "Open Long", Px: "50000", Sz: "0.1", Fee: "1.0", FeeToken: "USDC", ClosedPnl: "0", Time: nowMs - 120_000, Oid: 1, Tid: 11},
					{Coin: "BTC", Side: "A", Dir: "Close Long", Px: "51000", Sz: "0.1", Fee: "1.0", FeeToken: "USDC", ClosedPnl: "100.0", Time: nowMs - 10_000, Oid: 2, Tid: 12},
				})
			case "metaAndAssetCtxs":
				out = []byte(`[{"universe":[{"name":"BTC","szDecimals":4,"maxLeverage":40}]},[{"markPx":"51000","midPx":"51000"}]]`)
			case "spotMetaAndAssetCtxs":
				out = []byte(`[{"tokens":[],"universe":[]},[]]`)
			case "perpDexs":
				out = []byte(`[null]`)
			default:
				out = []byte(`[]`)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(out)),
			}, nil
		},
	}

	store := fixtureStore(t)
	store.providerFixture = false
	cli, err := hyperliquid.NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatal(err)
	}
	stage4RuntimeMu.Lock()
	stage4Runtimes[store] = &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileOff,
		hyperliquidClient: cli,
	}
	stage4RuntimeMu.Unlock()
	t.Cleanup(func() {
		stage4RuntimeMu.Lock()
		delete(stage4Runtimes, store)
		stage4RuntimeMu.Unlock()
	})

	// Feed a non-snapshot userEvents fill on testnet -> debounced auto-sync must persist the BTC round-trip.
	store.handleHyperliquidUserStreamNotifications(hyperliquid.UserStreamEvent{
		Channel: "userEvents",
		Network: "testnet",
		User:    userAddr,
		Data:    json.RawMessage(`{"isSnapshot":false,"fills":[{"coin":"BTC","px":"51000","sz":"0.1","side":"A","closedPnl":"100","dir":"Close Long","oid":2,"tid":12}]}`),
	})

	ds, err := store.deskService()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var synced []desk.JournalEntry
	for time.Now().Before(deadline) {
		synced, _ = ds.ListJournalFiltered(context.Background(), desk.JournalFilter{Source: "hyperliquid", Limit: 50})
		if len(synced) > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(synced) != 1 || synced[0].Symbol != "BTC" || !strings.EqualFold(synced[0].Mode, "testnet") || math.Abs(synced[0].PnLUSD-98.0) > 1e-2 {
		t.Fatalf("expected auto-synced testnet BTC trade with netPnL=98.0, got %+v", synced)
	}
}
