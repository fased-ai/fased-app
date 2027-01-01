package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestA5MatchPrice(t *testing.T) {
	rec := predictions.OrderRecord{ConditionID: "market", Status: "submitted_live", VenueOrderID: "a", Side: "buy", TokenID: "1", LimitPrice: .42, Shares: 2}
	o := predictions.LiveOpenOrder{ID: "a", Side: "buy", AssetID: "1", Status: "MATCHED", OrigSize: "2", SizeMatched: "2"}
	o.Market = "market"
	for _, price := range []string{"", "0.41", "0.4200000001", "0.4200"} {
		o.Price = price
		s, _ := predictionProgress(rec, o)
		if (s != "") != (price == "0.4200") {
			t.Error(price, s)
		}
	}
	for _, o.Market = range []string{"", "other"} {
		if status, _ := predictionProgress(rec, o); status != "" {
			t.Error("unverified market", status)
		}
	}

}

type a5Backend struct{ custody.Backend }

func TestA5AccountFailure(t *testing.T) {
	const addr = "0x86c100000000000000000000000000000000fa50"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.URL.Query().Get("user"), addr) {
			w.WriteHeader(503)
			return
		}
		fmt.Fprintf(w, `{"data":[{"token_id":"10","proxy_wallet":%q,"current_size":1,"current_value":0.8}]}`, addr)
	}))
	defer srv.Close()
	c := predictions.NewPolymarketClient(predictions.ClientConfig{HTTPClient: srv.Client(), DataBase: srv.URL})
	s := PredictionExecution{VenueServices: &VenueServices{Now: time.Now, ProviderFixture: func() bool { return false }, CustodyBackend: func() (custody.Backend, error) { return nil, errors.New("locked") }}, Runtime: func() (*PredictionRuntime, error) { return &PredictionRuntime{Client: c}, nil }, Targets: func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error) {
		return []tradeaccounts.PredictionTarget{{ID: "a", QueryAddress: addr}, {ID: "b", QueryAddress: "0x1111111111111111111111111111111111111111"}}, nil
	}}
	if _, err := s.ListPolymarketPositions(t.Context(), "", true); err == nil {
		t.Error("unavailable custody reported empty")
	}
	s.CustodyBackend = func() (custody.Backend, error) { return a5Backend{}, nil }
	if got, err := s.ListPolymarketPositions(t.Context(), "", true); err == nil || len(got.Positions) > 0 {
		t.Error("partial portfolio")
	}
}

func (a5Backend) GetEVMWallet(_ context.Context, id string) (custody.EVMWalletPublic, error) {
	return custody.EVMWalletPublic{ID: id, Address: "0x1111111111111111111111111111111111111111", Role: custody.EVMRoleTrading, Custody: custody.EVMCustodyNativeSigner}, nil
}
func TestA5RedemptionScope(t *testing.T) {
	ctx := t.Context()
	v := &VenueServices{ProviderFixture: func() bool { return true }, Closing: func() bool { return false }, IsGlobalKillActive: func(context.Context) bool { return false }, CustodyBackend: func() (custody.Backend, error) { return a5Backend{}, nil }}
	rt := &PredictionRuntime{Client: predictions.NewPolymarketClient(predictions.ClientConfig{FixtureMode: true})}
	s := PredictionExecution{VenueServices: v, Runtime: func() (*PredictionRuntime, error) { return rt, nil }, Funding: func(string) (tradeaccounts.PredictionFunding, error) { return tradeaccounts.PredictionFunding{}, nil }}
	fail := false
	v.Now = time.Now
	s.Targets = func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error) {
		if fail {
			return nil, errors.New("lost refresh")
		}
		return []tradeaccounts.PredictionTarget{{ID: "w", QueryAddress: "0x1111111111111111111111111111111111111111"}}, nil
	}
	cond := "0x" + strings.Repeat("2", 64)
	run := func(net string, dry bool) error {
		_, _, err := s.RedeemPolymarketPosition(ctx, "w", net, cond, false, "", "", dry)
		return err
	}
	if e := run("amoy", true); e != nil {
		t.Fatal(e)
	}
	if e := run("amoy", false); e != nil {
		t.Fatal(e)
	}
	if e := run("testnet", false); e == nil {
		t.Error("duplicate claim")
	}
	got, e := s.ListPolymarketPositions(ctx, "w", true)
	if e != nil || got.RedeemableCount != 1 {
		t.Error("Amoy changed Polygon inventory", e)
	}
	fail = true
	if e := run("polygon", false); e == nil {
		t.Error("ignored failed verification")
	}
	fail = false
	if e := run("mainnet", false); e == nil {
		t.Error("repeated after lost refresh")
	}
}

type a5Settlement struct {
	a5Backend
	sends int
	mode  string
}

const a5Addr = "0x1111111111111111111111111111111111111111"

func (b *a5Settlement) RedeemPolymarketPosition(_ context.Context, id string, r custody.PolymarketRedeemRequest, _ string) (custody.PolymarketRedeemResult, error) {
	b.sends++
	if b.mode == "lost" {
		return custody.PolymarketRedeemResult{}, errors.New("lost reply")
	}
	return custody.PolymarketRedeemResult{WalletID: id, Address: a5Addr, ChainID: 137, Network: "polygon", ConditionID: r.ConditionID, Contract: custody.PolygonCTFAdapter, State: "confirmed", TxHash: "0x" + strings.Repeat("1", 64)}, nil
}

// Intercept every request, including RPC. No network transport.
func (b *a5Settlement) RoundTrip(r *http.Request) (*http.Response, error) {
	body := ""
	if r.URL.Path == "/v2/positions" {
		body = fmt.Sprintf(`{"data":[{"proxy_wallet":%q,"condition_id":%q,"token_id":"123","outcome":"YES","current_size":2,"current_price":1,"current_value":2,"first_entry_at":123,"redeemable":true}],"pagination":{"next_cursor":null}}`, a5Addr, "0x"+strings.Repeat("2", 64))
		if b.sends > 0 && b.mode != "still-open" {
			body = `{"data":[],"pagination":{"next_cursor":null}}`
		}
	} else {
		var responses []string
		for i := 1; i <= 12; i++ {
			v := "0x" + strings.Repeat("0", 64)
			if i == 10 {
				v = "0x89"
			} else if i == 1 {
				v = "0x1"
			} else if i == 2 {
				bal := 1000000
				if b.sends > 0 && b.mode != "zero" {
					bal += 2000000
				}
				v = fmt.Sprintf("0x%064x", bal)
			}
			responses = append(responses, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%q}`, i, v))
		}
		body = "[" + strings.Join(responses, ",") + "]"
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}
func TestA5VerifyPayout(t *testing.T) {
	for _, mode := range []string{"zero", "lost", "still-open", "paid"} {
		t.Run(mode, func(t *testing.T) {
			b := &a5Settlement{mode: mode}
			dir := t.TempDir()
			rt := &PredictionRuntime{Client: predictions.NewPolymarketClient(predictions.ClientConfig{HTTPClient: &http.Client{Transport: b}})}
			svc := PredictionExecution{VenueServices: &VenueServices{Now: time.Now, ProviderFixture: func() bool { return false }, Closing: func() bool { return false }, IsGlobalKillActive: func(context.Context) bool { return false }, CustodyBackend: func() (custody.Backend, error) { return b, nil }}, Runtime: func() (*PredictionRuntime, error) { return rt, nil }, Funding: func(string) (tradeaccounts.PredictionFunding, error) { return tradeaccounts.PredictionFunding{}, nil }, Targets: func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error) {
				return []tradeaccounts.PredictionTarget{{ID: "w", Address: a5Addr, QueryAddress: a5Addr}}, nil
			}}
			for i := 0; i < 2; i++ {
				db, err := predictions.OpenStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				rt.Store = db
				_, _, err = svc.RedeemPolymarketPosition(t.Context(), "w", "polygon", "0x"+strings.Repeat("2", 64), false, "", "", false)
				db.Close()
				if (err == nil) != (mode == "paid" && i == 0) || b.sends != 1 {
					t.Errorf("attempt %d sends %d result %v", i, b.sends, err)
				}
			}
		})
	}
}

func TestA5ProjectionRecovery(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	ts, err := trade.NewService(trade.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	db, err := predictions.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	rt := &PredictionRuntime{Client: predictions.NewPolymarketClient(predictions.ClientConfig{FixtureMode: true}), Store: db}
	s := PredictionExecution{VenueServices: &VenueServices{Now: time.Now, IsGlobalKillActive: func(context.Context) bool { return false }, TradeService: func() (*trade.Service, error) { return ts, nil }}, Runtime: func() (*PredictionRuntime, error) { return rt, nil }}
	req := predictions.OrderRequest{PaperIntentID: "request-1", MarketID: "poly_fed_cut", Slug: "fed-cut-25bps-q3", Outcome: "YES", Side: "buy", ExecutionMode: "paper", NotionalUSD: 25}
	if _, err := s.Execute(ctx, req); err == nil {
		t.Fatal("projection fault hidden")
	}
	before, err := ts.PaperStatement(ctx)
	if err != nil || len(before.Rows) != 1 {
		t.Fatal(before, err)
	}
	ts.Close()
	ts, err = trade.NewService(trade.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	rt.Store, err = predictions.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Store.Close()
	req.Outcome = " yes "
	for range 2 {
		rec, err := s.Execute(ctx, req)
		if err != nil || rec.ID != before.Rows[0].ID {
			t.Fatal(rec.ID, err)
		}
	}
	req.NotionalUSD++
	if _, err = s.Execute(ctx, req); err == nil {
		t.Fatal("changed amount")
	}
	after, e := ts.PaperStatement(ctx)
	if e != nil || after.Closing != before.Closing || len(after.Rows) != 1 || len(after.Issues) != 0 {
		t.Fatal(after, e)
	}
}

func TestA5PartialSettlementPrecision(t *testing.T) {
	r := predictions.OrderRecord{Status: "cancel_pending", MatchedShares: "1", Shares: 2, Side: "buy", TokenID: "42", VenueOrderID: "venue"}
	o := predictions.LiveOpenOrder{ID: "venue", OrigSize: "2", Side: "buy", AssetID: "42", SizeMatched: "1.0000001"}
	for _, o.Status = range []string{"LIVE", "CANCELLED"} {
		if status, _ := predictionProgress(r, o); status != "" {
			t.Errorf("unsettleable progress %s", status)
		}
	}
	o.SizeMatched = "1.0000010"
	if status, _ := predictionProgress(r, o); status != "partially_filled_cancelled" {
		t.Fatal(status)
	}
}
