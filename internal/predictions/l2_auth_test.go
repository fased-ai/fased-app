package predictions

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func fixtureIntent() venuecrypto.PolymarketOrderIntent {
	return venuecrypto.PolymarketOrderIntent{
		Network:       "polygon",
		ChainID:       PolygonMainnetChainID,
		Salt:          "123456",
		Maker:         "0x2222222222222222222222222222222222222222",
		Signer:        "0x2222222222222222222222222222222222222222",
		Taker:         ZeroAddress,
		TokenID:       "21742633143463906290569050155826241533067272736897614950488156847949938836455",
		MakerAmount:   "50000000",
		TakerAmount:   "100000000",
		Timestamp:     1796900900000,
		Nonce:         0,
		FeeRateBps:    0,
		Side:          0,
		SignatureType: 0,
	}
}

func TestBuildClobAuthTypedDataAndL2HMACHeaders(t *testing.T) {
	addr := "0x1111111111111111111111111111111111111111"
	dom, structHash, err := BuildClobAuthTypedData(addr, 1796900000, 0, PolygonMainnetChainID)
	if err != nil {
		t.Fatalf("BuildClobAuthTypedData: %v", err)
	}
	if dom.Name != "ClobAuthDomain" || dom.Version != "1" || dom.ChainID.Uint64() != 137 || dom.VerifyingContract != "" {
		t.Fatalf("unexpected ClobAuth domain: %+v", dom)
	}
	if structHash == ([32]byte{}) {
		t.Fatal("expected non-zero ClobAuth structHash")
	}

	creds := L2Credentials{
		APIKey:     "k-123",
		Secret:     base64.URLEncoding.EncodeToString([]byte("super-secret-polymarket-key-32by")),
		Passphrase: "p-456",
		Address:    addr,
		ChainID:    137,
	}
	hdrs, err := BuildL2AuthHeaders(creds, 1796900000, "POST", "/order", []byte(`{"orderType":"GTC"}`))
	if err != nil {
		t.Fatalf("BuildL2AuthHeaders: %v", err)
	}
	if hdrs["POLY_API_KEY"] != "k-123" || hdrs["POLY_PASSPHRASE"] != "p-456" || hdrs["POLY_ADDRESS"] != addr || hdrs["POLY_SIGNATURE"] == "" {
		t.Fatalf("unexpected L2 headers: %+v", hdrs)
	}
	// Deterministic check
	hdrs2, _ := BuildL2AuthHeaders(creds, 1796900000, "POST", "/order", []byte(`{"orderType":"GTC"}`))
	if hdrs["POLY_SIGNATURE"] != hdrs2["POLY_SIGNATURE"] {
		t.Fatal("expected deterministic L2 HMAC signature")
	}
}

func TestDeriveCancelAndSyncL2LiveHTTP(t *testing.T) {
	var sawDerive, sawCreate, sawCancel, sawOpen, sawSubmitL2 bool
	secretB64 := base64.URLEncoding.EncodeToString([]byte("test-secret-bytes-for-poly-hmac!"))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/auth/derive-api-key":
			sawDerive = true
			if r.Header.Get("POLY_SIGNATURE") == "" {
				w.WriteHeader(401)
				return
			}
			// Simulate first-time user -> 400 so client falls back to POST /auth/api-key.
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"key not derived yet"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/auth/api-key":
			sawCreate = true
			_ = json.NewEncoder(w).Encode(map[string]string{
				"apiKey":     "live-key-1",
				"secret":     secretB64,
				"passphrase": "live-pass-1",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/order":
			raw, _ := io.ReadAll(r.Body)
			var msg struct {
				Order map[string]any `json:"order"`
			}
			if json.Unmarshal(raw, &msg) != nil || msg.Order["timestamp"] != "1796900900000" || msg.Order["salt"] != float64(123456) || msg.Order["expiration"] != "0" || msg.Order["builder"] != "0x"+strings.Repeat("0", 64) || msg.Order["metadata"] == nil || msg.Order["taker"] != nil || msg.Order["feeRateBps"] != nil || msg.Order["nonce"] != nil {
				t.Error("wrong Polygon wire order")
			}
			if r.Header.Get("POLY_API_KEY") == "live-key-1" && r.Header.Get("POLY_SIGNATURE") != "" && strings.Contains(string(raw), `"owner":"live-key-1"`) {
				sawSubmitL2 = true
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"orderID": "clob_ord_99"})
		case r.Method == http.MethodDelete && r.URL.Path == "/order":
			raw, _ := io.ReadAll(r.Body)
			if r.Header.Get("POLY_API_KEY") == "live-key-1" && strings.Contains(string(raw), "clob_ord_99") {
				sawCancel = true
			}
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"canceled":["clob_ord_99"]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/data/orders":
			if r.Header.Get("POLY_API_KEY") == "live-key-1" {
				sawOpen = true
			}
			_ = json.NewEncoder(w).Encode([]LiveOpenOrder{{ID: "clob_ord_99", Status: "LIVE"}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer ts.Close()

	cli := NewPolymarketClient(ClientConfig{
		FixtureMode: false,
		CLOBBase:    ts.URL,
		HTTPClient:  ts.Client(),
		Now:         func() time.Time { return time.Unix(1796900000, 0).UTC() },
	})

	addr := "0x2222222222222222222222222222222222222222"
	creds, err := cli.DeriveOrCreateL2Credentials(t.Context(), addr, "0xdeadbeef", 1796900000, 0, 137)
	if err != nil {
		t.Fatalf("DeriveOrCreateL2Credentials: %v", err)
	}
	if !sawDerive || !sawCreate || creds.APIKey != "live-key-1" {
		t.Fatalf("expected derive->create fallback, got derive=%v create=%v creds=%+v", sawDerive, sawCreate, creds)
	}

	// Missing L2 creds must fail closed on live SubmitSignedOrder.
	if _, err := cli.SubmitSignedOrder(t.Context(), fixtureIntent(), "0xsig", "", nil); err == nil {
		t.Fatal("expected fail-closed error when L2 creds missing on live submit")
	}

	ordID, err := cli.SubmitSignedOrder(t.Context(), fixtureIntent(), "0xsig", "", &creds)
	if err != nil || ordID != "clob_ord_99" || !sawSubmitL2 {
		t.Fatalf("SubmitSignedOrder with L2 failed: ordID=%q sawSubmitL2=%v err=%v", ordID, sawSubmitL2, err)
	}

	openOrds, err := cli.FetchOpenOrders(t.Context(), creds)
	if err != nil || !sawOpen || len(openOrds) != 1 {
		t.Fatalf("FetchOpenOrders failed: sawOpen=%v open=%+v err=%v", sawOpen, openOrds, err)
	}

	if err := cli.CancelOrder(t.Context(), creds, "clob_ord_99"); err != nil || !sawCancel {
		t.Fatalf("CancelOrder failed: sawCancel=%v err=%v", sawCancel, err)
	}

	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	saved, err := st.SaveOrder(t.Context(), OrderRecord{
		MarketID:      "m1",
		Outcome:       "YES",
		Side:          "buy",
		ExecutionMode: "live",
		Network:       "polygon",
		Status:        "submitted_live",
		WalletID:      "wallet",
		VenueOrderID:  "clob_ord_99",
		LimitPrice:    0.5,
		NotionalUSD:   50,
	})
	if err != nil {
		t.Fatalf("SaveOrder: %v", err)
	}
	got, ok, err := st.GetOrder(t.Context(), saved.ID)
	if err != nil || !ok || got.VenueOrderID != "clob_ord_99" {
		t.Fatalf("GetOrder: ok=%v got=%+v err=%v", ok, got, err)
	}
	upd, err := st.TransitionOrder(t.Context(), saved, "cancelled", "")
	if err != nil || upd.Status != "cancelled" {
		t.Fatalf("UpdateOrderStatus: upd=%+v err=%v", upd, err)
	}
	got2, ok2, err := st.GetOrder(t.Context(), saved.ID)
	if err != nil || !ok2 || got2.Status != "cancelled" {
		t.Fatalf("GetOrder after update: ok=%v got=%+v err=%v", ok2, got2, err)
	}
	byPrefixed, err := st.ListOrders(t.Context(), "poly-m1", 10)
	if err != nil || len(byPrefixed) != 1 || byPrefixed[0].ID != saved.ID {
		t.Fatalf("ListOrders(poly-m1) should match m1: %+v err=%v", byPrefixed, err)
	}
}

func TestOrderBoundaryCancelReceipt(t *testing.T) {
	creds := L2Credentials{APIKey: "key", Secret: base64.URLEncoding.EncodeToString([]byte("fixture-secret")), Passphrase: "pass", Address: fixtureIntent().Signer, ChainID: 137}
	for _, body := range []string{`{}`, `{"not_canceled":{"ord":"already matched"}}`, `{"canceled":["other"]}`, `{"canceled":["ord"],"not_canceled":{"ord":"rejected"}}`, `{"canceled":["ord"]} junk`} {
		t.Run(body, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }))
			defer ts.Close()
			c := NewPolymarketClient(ClientConfig{CLOBBase: ts.URL, HTTPClient: ts.Client()})
			if err := c.CancelOrder(t.Context(), creds, "ord"); err == nil {
				t.Fatal("unconfirmed cancellation accepted")
			}
		})
	}
}

func TestOrderBoundaryConcurrentFill(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	rec, err := st.SaveOrder(ctx, OrderRecord{Status: "submitted_live", Network: "polygon", ExecutionMode: "live", VenueOrderID: "order", WalletID: "wallet", SignerAddress: fixtureIntent().Signer})
	if err != nil {
		t.Fatal(err)
	}
	cli := NewPolymarketClient(ClientConfig{FixtureMode: true})
	load := func(wallet string, chain uint64) (*L2Credentials, error) {
		if chain != 137 || wallet != "wallet" {
			t.Fatal("lost binding")
		}
		_, err := st.TransitionOrder(ctx, rec, "filled_live", "")
		return nil, err
	}
	if _, err := st.CancelOrder(ctx, rec.ID, cli, func(string) (context.Context, error) { return ctx, nil }, load); err == nil {
		t.Fatal("overwrote fill")
	}
	got, ok, err := st.GetOrder(ctx, rec.ID)
	if err != nil || !ok || got.Status != "filled_live" {
		t.Fatal(got.Status, err)
	}
}

func TestOrderBoundaryCredentialMatch(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	rec, err := st.SaveOrder(ctx, OrderRecord{Status: "submitted_live", Network: "polygon", ExecutionMode: "live", VenueOrderID: "order", WalletID: "wallet", SignerAddress: fixtureIntent().Signer})
	if err != nil {
		t.Fatal(err)
	}
	cli := NewPolymarketClient(ClientConfig{FixtureMode: true})
	denied := errors.New("denied")
	if _, err := st.CancelOrder(ctx, rec.ID, cli, func(wallet string) (context.Context, error) {
		if wallet != rec.WalletID {
			t.Fatal("incorrect authorization scope")
		}
		return nil, denied
	}, func(string, uint64) (*L2Credentials, error) {
		t.Fatal("loaded credentials before approval")
		return nil, nil
	}); !errors.Is(err, denied) {
		t.Fatalf("denied cancellation: %v", err)
	}
	for _, cred := range []L2Credentials{{ChainID: 137, Address: "other"}, {ChainID: 80002, Address: rec.SignerAddress}} {
		if _, err := st.CancelOrder(ctx, rec.ID, cli, func(string) (context.Context, error) { return ctx, nil }, func(string, uint64) (*L2Credentials, error) { return &cred, nil }); err == nil {
			t.Fatal("mismatched credentials")
		}
	}
	calls := 0
	for range 2 {
		got, err := st.CancelOrder(ctx, rec.ID, cli, func(string) (context.Context, error) { return ctx, nil }, func(string, uint64) (*L2Credentials, error) {
			calls++
			return &L2Credentials{ChainID: 137, Address: rec.SignerAddress}, nil
		})
		if err != nil || got.Status != "cancel_pending" {
			t.Fatal(got.Status, err)
		}
	}
	if calls != 1 {
		t.Fatal("duplicated cancellation")
	}
}

func TestE3PredictionReviewReplacement(t *testing.T) {
	now := time.Now().UTC()
	client := NewPolymarketClient(ClientConfig{FixtureMode: true, Now: func() time.Time { return now }})
	req := OrderRequest{MarketID: "poly_btc_150k", Slug: "bitcoin-above-150k", ExecutionMode: "live", Outcome: "YES", Side: "buy", NotionalUSD: 75, LimitPrice: 0.45}
	_, book, err := client.PrepareOrder(t.Context(), req, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.RecheckLive(req, book, now); err != nil {
		t.Fatal(err)
	}
	changed := book
	changed.ConditionID = "replacement"
	client.putCache(req.MarketID+"|"+req.Slug, changed, now)
	if audit, err := client.RecheckLive(req, book, now); !errors.Is(err, ErrRuleVeto) || audit.Code != "stale_review" {
		t.Fatalf("replaced snapshot: %+v %v", audit, err)
	}
}

func TestPredictionMissingAndIncompleteObservations(t *testing.T) {
	creds := L2Credentials{APIKey: "key", Secret: base64.URLEncoding.EncodeToString([]byte("fixture-secret")), Passphrase: "pass", Address: fixtureIntent().Signer, ChainID: 137}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/data/orders":
			io.WriteString(w, `{"message":"not an order list"}`)
		case "/data/order/missing":
			w.WriteHeader(404)
		case "/data/order/throttled":
			w.WriteHeader(429)
		case "/data/order/wrong":
			io.WriteString(w, `{"id":"another"}`)
		default:
			t.Errorf("unexpected order read %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	client := NewPolymarketClient(ClientConfig{CLOBBase: srv.URL, HTTPClient: srv.Client()})
	if _, err := client.FetchOpenOrders(t.Context(), creds); err == nil {
		t.Error("accepted a missing list")
	}
	if got, err := client.FetchOrder(t.Context(), creds, "missing"); err != nil || got.ID != "" {
		t.Error("missing order has no terminal proof")
	}
	for _, id := range []string{"throttled", "wrong", "a/b"} {
		if _, err := client.FetchOrder(t.Context(), creds, id); err == nil {
			t.Errorf("accepted %s", id)
		}
	}
}

func TestPredictionPartialRestart(t *testing.T) {
	dir, ctx := t.TempDir(), t.Context()
	s, e := OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.SaveOrder(ctx, OrderRecord{ExecutionMode: "live", Status: "submitted_live", WalletID: "w", Network: "polygon", VenueOrderID: "v", Shares: 5})
	if e != nil {
		t.Fatal(e)
	}
	partial, e := s.TransitionOrder(ctx, r, "submitted_live", "1.5")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.TransitionOrder(ctx, r, "cancelled", "0"); e == nil {
		t.Fatal("stale no-fill overwrote partial")
	}
	if _, e = s.TransitionOrder(ctx, partial, "cancel_pending", partial.MatchedShares); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	rows, e := s.PendingOrders(ctx, "w")
	if e != nil || len(rows) != 1 || rows[0].Status != "cancel_pending" || rows[0].MatchedShares != "1.5" || rows[0].Shares != 5 {
		t.Fatal("partial cancellation lost on reopen", e)
	}
}
