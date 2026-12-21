package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestNativeHTTPSharedTrade(t *testing.T) {
	s, _, ts, token, csrf, id := setupPhase1CHyperliquidHTTPTest(t, "manual_review")
	eligibilityFeed(t, s, true)
	svc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/v1/wallets/venues/" + id + "/orders/"
	confirm := func() int {
		r := doV2JSONRequest(t, http.MethodPost, url+"prepare", ts.URL, token, csrf, `{"symbol":"HYPE/USDC","side":"buy","quantity":2,"price":26.4,"orderType":"limit","leverage":1,"timeInForce":"Gtc"}`, "application/json")
		var out struct{ PrepareID, BindingDigest string }
		err := json.NewDecoder(r.Body).Decode(&out)
		r.Body.Close()
		if err != nil || out.PrepareID == "" {
			t.Fatalf("prepare %d %v", r.StatusCode, err)
		}
		proof := phase1CStepUpToken(t, ts.URL, token, csrf, "phase1c-pass", "hyperliquid-sign", id, out.BindingDigest)
		r = doV2JSONWithStepUp(t, http.MethodPost, url+"confirm", ts.URL, token, csrf, proof, `{"prepareId":"`+out.PrepareID+`"}`)
		r.Body.Close()
		return r.StatusCode
	}
	pol := trade.DefaultRiskPolicy()
	pol.MaxDailyNotionalUSD = 80
	if _, err = svc.UpdatePolicy(t.Context(), pol); err != nil {
		t.Fatal(err)
	}
	if code := confirm(); code != 200 {
		t.Fatalf("first native confirm %d", code)
	}
	used, _, err := svc.VenueUsage(t.Context(), "venue:"+id, "testnet")
	if err != nil || used < 52.79 || used > 52.81 {
		t.Errorf("native charge %v, %v", used, err)
	}
	if code := confirm(); code < 400 {
		t.Errorf("second native confirm bypassed shared daily limit: %d", code)
	}
}
func TestAsyncLighterOrderBinding(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir(), LiveExecutor: func(context.Context, trade.OrderRequest, float64) (trade.LiveExecReceipt, error) {
		return trade.LiveExecReceipt{VenueOrderID: "42", VenueAccountIndex: 5, ExecutionNetwork: "testnet", TxSignature: "tx"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.tradeMu.Lock()
	s.tradeSvc = svc
	s.tradeMu.Unlock()
	_, err = svc.SubmitOrder(ctx, trade.OrderRequest{Venue: "lighter", Symbol: "BTC", AccountID: "venue:A", Side: trade.SideBuy, Strategy: trade.StrategyLimit, EntryPrice: 100, Quantity: 1, ExecutionMode: trade.ExecutionModeLive})
	if err != nil {
		t.Fatal(err)
	}
	e := lighter.UserWSEvent{Kind: "orders", Network: "testnet", AccountIndex: 5, Orders: []lighter.ActiveOrder{{Status: "open", OrderIndex: 88, ClientOrderIndex: 42, Symbol: "BTC", InitialBaseAmount: 1, RemainingBaseAmount: .6, FilledBaseAmount: .4}}}
	check := func(id string, q float64, status string) {
		t.Helper()
		snap, err := svc.GetSnapshot(ctx)
		if err != nil || len(snap.Plans) != 1 {
			t.Fatalf("snapshot %v", err)
		}
		p := snap.Plans[0]
		if p.VenueOrderID != id || p.FilledQty != q || p.Status != status {
			t.Errorf("got id=%s qty=%g status=%s want %s %g %s", p.VenueOrderID, p.FilledQty, p.Status, id, q, status)
		}
	}
	e.IsSnapshot = true
	e.Orders[0].ReduceOnly = true
	s.lt.HandleLighterUserStreamNotifications("A", e)
	check("42", 0, trade.StatusActive)
	e.Orders[0].ReduceOnly = false
	e.Orders[0].CreatedAtMs = 1000
	s.lt.HandleLighterUserStreamNotifications("A", e)
	check("42", 0, trade.StatusActive)
	e.Orders[0].CreatedAtMs = 0
	s.lt.HandleLighterUserStreamNotifications("B", e)
	check("42", 0, trade.StatusActive)
	s.lt.HandleLighterUserStreamNotifications("A", e)
	s.lt.HandleLighterUserStreamNotifications("A", e)
	check("88", .4, trade.StatusActive)
	e.IsSnapshot = false
	e.Orders[0].Status = "filled"
	e.Orders[0].FilledBaseAmount = 1
	e.Orders[0].RemainingBaseAmount = 0
	s.lt.HandleLighterUserStreamNotifications("A", e)
	check("88", 1, trade.StatusFilled)
}

func TestAsyncPredictionWriteGap(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		ctx := t.Context()
		s := fixtureStore(t)
		rt, err := s.predictionsService()
		if err != nil {
			t.Fatal(err)
		}
		svc, err := s.tradeService()
		if err != nil {
			t.Fatal(err)
		}
		hash := strings.Repeat("ab", 32)
		r := trade.PredictionRisk{ID: "poly_" + hash, Account: "w", Network: "137", Market: "m", Story: "news", Amount: 21}
		err = svc.ExecutePrediction(ctx, r, func(ctx context.Context) (string, error) {
			wallet := "w"
			if wrong {
				wallet = "wrong"
			}
			_, e := rt.Store.SaveOrder(ctx, predictions.OrderRecord{ID: r.ID, OrderHash: "0x" + hash, WalletID: wallet, Network: "polygon", Status: "submitted_live", MarketID: r.Market, StoryID: r.Story, ExecutionMode: "live", NotionalUSD: r.Amount, VenueOrderID: "clob"})
			if e != nil {
				t.Fatal(e)
			}
			return "", trade.ErrExecutionUncertain
		})
		if !errors.Is(err, trade.ErrExecutionUncertain) {
			t.Fatal(err)
		}
		dir := s.dir
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			s = reopenFixtureStore(t, dir)
			svc, err = s.tradeService()
			if err != nil {
				t.Fatal(err)
			}
			a, e := svc.ListStoryAllocations(ctx, "news", "", 10)
			if e != nil || !wrong && len(a) != 1 || wrong && len(a) != 0 {
				t.Errorf("wrong wallet %v allocations %d %v", wrong, len(a), e)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
