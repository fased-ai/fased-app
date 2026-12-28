package predictions

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuditResolutionRulesVetoesAndPasses(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	clean := fixtureMarketBook("poly_fed_cut", "fed-cut-25bps-q3", now)
	res := AuditResolutionRules(clean, RuleAuditOptions{}, now)
	if !res.Passed || res.Verdict != "pass" {
		t.Fatalf("expected clean market to pass audit, got %+v", res)
	}

	// 1. Disputed / ambiguous market veto.
	bad := fixtureMarketBook("poly_disputed_fixture", "disputed-fixture", now)
	resBad := AuditResolutionRules(bad, RuleAuditOptions{}, now)
	if resBad.Passed || resBad.Verdict != "veto" || resBad.Code != "uma_dispute" {
		t.Fatalf("expected uma_dispute veto, got %+v", resBad)
	}

	// 2. Closed market veto.
	closed := clean
	closed.Closed = true
	if r := AuditResolutionRules(closed, RuleAuditOptions{}, now); r.Passed || r.Code != "market_closed" {
		t.Fatalf("expected market_closed veto, got %+v", r)
	}

	// 3. Imminent expiry veto.
	exp := clean
	exp.EndDateISO = now.Add(30 * time.Minute).Format(time.RFC3339)
	if r := AuditResolutionRules(exp, RuleAuditOptions{MinHoursToExpiry: 2}, now); r.Passed || r.Code != "expiry_imminent" {
		t.Fatalf("expected expiry_imminent veto, got %+v", r)
	}

	// 4. Subjective clause veto.
	subj := clean
	subj.RulesPrimary = "Resolves to YES at the sole discretion of the market creator if news seems positive."
	if r := AuditResolutionRules(subj, RuleAuditOptions{}, now); r.Passed || r.Code != "ambiguous_rules" {
		t.Fatalf("expected ambiguous_rules veto, got %+v", r)
	}
}

func TestBuildOrderIntent(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	book := fixtureMarketBook("poly_btc_150k", "bitcoin-above-150k", now)

	intent, domain, structHash, shares, err := BuildOrderIntent(OrderRequest{
		MarketID:    book.MarketID,
		Outcome:     "YES",
		Side:        "buy",
		NotionalUSD: 100,
		LimitPrice:  0.50,
		Network:     "polygon",
	}, book, "0x1111111111111111111111111111111111111111", now)
	if err != nil {
		t.Fatalf("BuildOrderIntent: %v", err)
	}
	if domain.ChainID.Uint64() != PolygonMainnetChainID || !strings.EqualFold(domain.VerifyingContract, MainnetCTFExchange) {
		t.Fatalf("unexpected polygon mainnet domain: %+v", domain)
	}
	if intent.MakerAmount != "100000000" || intent.TakerAmount != "200000000" || shares != 200 {
		t.Fatalf("unexpected 6-dec atoms: maker=%s taker=%s shares=%v", intent.MakerAmount, intent.TakerAmount, shares)
	}
	if structHash == ([32]byte{}) {
		t.Fatalf("expected non-zero EIP-712 structHash")
	}

}

func TestPolymarketClientGammaCLOBAndSQLiteStore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/markets/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "m_live_1",
				"slug":             "eth-etf-staking",
				"question":         "Will SEC approve ETH ETF staking?",
				"description":      "Resolves to YES if the official SEC filing approves staking for any spot ETH ETF.",
				"resolutionSource": "https://www.sec.gov/edgar",
				"endDateIso":       time.Now().UTC().Add(72 * time.Hour).Format(time.RFC3339),
				"active":           true,
				"closed":           false,
				"outcomes":         `["Yes","No"]`,
				"clobTokenIds":     `["11111","22222"]`,
				"outcomePrices":    `["0.55","0.45"]`,
				"liquidityNum":     250000,
				"volume24hr":       900000,
			})
		case r.URL.Path == "/book":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"bids": []map[string]string{{"price": "0.54"}},
				"asks": []map[string]string{{"price": "0.56"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli := NewPolymarketClient(ClientConfig{
		GammaBase:  srv.URL,
		CLOBBase:   srv.URL,
		HTTPClient: srv.Client(),
	})
	book, err := cli.FetchMarketBook(t.Context(), "m_live_1", "")
	if err != nil {
		t.Fatalf("FetchMarketBook: %v", err)
	}
	if book.YesBestBid != 0.54 || book.YesBestAsk != 0.56 || book.YesTokenID != "11111" {
		t.Fatalf("unexpected hydrated CLOB book: %+v", book)
	}

	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	saved, err := st.SaveOrder(t.Context(), OrderRecord{
		MarketID:      book.MarketID,
		Question:      book.Question,
		Outcome:       "YES",
		Side:          "buy",
		ExecutionMode: "paper",
		Network:       "polygon",
		Status:        "filled_paper",
		LimitPrice:    0.56,
		Shares:        178.57,
		NotionalUSD:   100,
		RuleAudit:     AuditResolutionRules(book, RuleAuditOptions{}, time.Now().UTC()),
	})
	if err != nil || saved.ID == "" {
		t.Fatalf("SaveOrder: %+v err=%v", saved, err)
	}
	list, err := st.ListOrders(t.Context(), book.MarketID, 10)
	if err != nil || len(list) != 1 || list[0].ID != saved.ID {
		t.Fatalf("ListOrders unexpected: %+v err=%v", list, err)
	}
}

func TestFetchGammaMarketStripsPolyHyphenAndFallsBackToSlug(t *testing.T) {
	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.RequestURI())
		switch r.URL.RequestURI() {
		case "/markets/3215012":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "3215012",
				"slug":             "fed-no-change-jan-2027",
				"question":         "Will there be no change in Fed interest rates?",
				"description":      "Resolves to YES if the Federal Reserve FOMC holds rates unchanged.",
				"resolutionSource": "https://www.federalreserve.gov",
				"endDate":          time.Now().UTC().Add(72 * time.Hour).Format(time.RFC3339),
				"active":           true,
				"closed":           false,
				"liquidity":        "326062.64",
				"outcomes":         `["Yes","No"]`,
				"clobTokenIds":     `["101","102"]`,
				"outcomePrices":    `["0.32","0.68"]`,
			})
		case "/markets?slug=fed-fallback-slug":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id":               "999001",
				"slug":             "fed-fallback-slug",
				"question":         "Fallback slug market?",
				"description":      "Resolves via official SEC filing.",
				"resolutionSource": "https://www.sec.gov",
				"endDate":          time.Now().UTC().Add(72 * time.Hour).Format(time.RFC3339),
				"active":           true,
				"closed":           false,
				"outcomePrices":    `["0.40","0.60"]`,
			}})
		default:
			w.WriteHeader(422)
		}
	}))
	defer srv.Close()

	cli := NewPolymarketClient(ClientConfig{
		GammaBase:  srv.URL,
		CLOBBase:   srv.URL,
		HTTPClient: srv.Client(),
	})

	book1, err := cli.FetchMarketBook(t.Context(), "poly-3215012", "fed-no-change-jan-2027")
	if err != nil {
		t.Fatalf("FetchMarketBook(poly-3215012): %v (paths=%v)", err, seenPaths)
	}
	if book1.MarketID != "3215012" || book1.LiquidityUSD < 326000 {
		t.Fatalf("unexpected book1: %+v", book1)
	}

	book2, err := cli.FetchMarketBook(t.Context(), "poly-9999999", "fed-fallback-slug")
	if err != nil {
		t.Fatalf("FetchMarketBook(slug fallback): %v (paths=%v)", err, seenPaths)
	}
	if book2.MarketID != "999001" {
		t.Fatalf("unexpected fallback book2: %+v", book2)
	}
}

func TestPredictionOutcomeBinding(t *testing.T) {
	var market gammaMarketPayload
	if err := json.Unmarshal([]byte(`{"id":"123","outcomes":["No","Yes"],"clobTokenIds":["111","222"],"outcomePrices":["0.3","0.7"]}`), &market); err != nil {
		t.Fatal(err)
	}
	book := normalizeGammaMarket(market, time.Now())
	if book.YesTokenID != "222" || book.NoTokenID != "111" || book.YesMid != 0.7 {
		t.Errorf("wrong outcome binding %s %s %v", book.YesTokenID, book.NoTokenID, book.YesMid)
	}
	req := OrderRequest{MarketID: "456", LimitPrice: 0.7, NotionalUSD: 10, Outcome: "YES", Network: "polygon"}
	if _, _, _, _, err := BuildOrderIntent(req, book, "0x1111111111111111111111111111111111111111", time.Now()); err == nil {
		t.Error("retargeted market accepted")
	}
	book.NoTokenID = book.YesTokenID
	req.MarketID = book.MarketID
	if _, _, err := orderPrice(req, book, "YES", "buy"); err == nil {
		t.Error("ambiguous outcome accepted")
	}
}

func TestPredictionPendingBeyondDisplayPage(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	ctx := t.Context()
	pending, err := s.SaveOrder(ctx, OrderRecord{WalletID: "target", ExecutionMode: "live", Status: "submitted_live", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	for range 201 {
		if _, err = s.SaveOrder(ctx, OrderRecord{WalletID: "other", ExecutionMode: "live", Status: "submitted_live", CreatedAt: 2}); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.PendingOrders(ctx, "target")
	if err != nil || len(rows) != 1 || rows[0].ID != pending.ID {
		t.Fatalf("pending order lost or mixed wallets: %d %v", len(rows), err)
	}
	if _, err = s.TransitionOrder(ctx, rows[0], "filled_live", ""); err != nil {
		t.Fatal(err)
	}
	if rows, err = s.PendingOrders(ctx, "target"); err != nil || len(rows) != 0 {
		t.Fatalf("settled order included: %d %v", len(rows), err)
	}
}

func TestProtocolMarketRouting(t *testing.T) {
	for _, tc := range []struct{ version, want, domain, exchange string }{
		{"v1", "111", "2", "0xE111180000d2663C0091e4f400237545B87B996B"},
		{"v2", "333", "3", "0xe3333700cA9d93003F00f0F71f8515005F6c00Aa"},
		{"v9", "", "", ""},
	} {
		var m gammaMarketPayload
		err := json.Unmarshal([]byte(`{"version":"`+tc.version+`","id":"123","clobTokenIds":"[\"111\",\"222\"]","positionIds":["333","444"],"outcomes":["Yes","No"],"orderPriceMinTickSize":0.01}`), &m)
		if err != nil {
			t.Fatal(err)
		}
		now := time.UnixMilli(1770000000123)
		b := normalizeGammaMarket(m, now)
		if b.YesTokenID != tc.want {
			t.Errorf("%s asset %s", tc.version, b.YesTokenID)
		}
		_, d, _, _, err := BuildOrderIntent(OrderRequest{MarketID: b.MarketID, Outcome: "YES", Side: "buy", NotionalUSD: 10, LimitPrice: 0.5, Network: "polygon"}, b, "0x1111111111111111111111111111111111111111", now)
		if tc.want == "" {
			if err == nil {
				t.Error("unknown version admitted")
			}
			continue
		}
		if err != nil || d.Version != tc.domain || !strings.EqualFold(d.VerifyingContract, tc.exchange) {
			t.Errorf("%s: %+v %v", tc.version, d, err)
		}
	}
}

func TestPolymarketMissingFeeCurve(t *testing.T) {
	for _, tc := range []struct {
		name, flags string
		free        bool
	}{
		{"no fee flags", "", true},
		{"explicit zero", `,"mbf":0,"tbf":0`, true},
		{"maker flag", `,"mbf":1000,"tbf":0`, false},
		{"taker flag", `,"tbf":1000`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(`{"t":[{"o":"Yes","t":"333"},{"o":"No","t":"444"}]` + tc.flags + `}`))
			}))
			defer s.Close()
			c := NewPolymarketClient(ClientConfig{CLOBBase: s.URL, HTTPClient: s.Client()})
			f := c.marketFees(t.Context(), MarketBook{ConditionID: "test", YesTokenID: "333", NoTokenID: "444"})
			if (f != nil) != tc.free || f != nil && f.Rate != 0 {
				t.Fatalf("unexpected fee evidence: %+v", f)
			}
		})
	}
}

func TestPolymarketProtocolQuote(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/book" {
			w.Write([]byte(`{"asset_id":"333","version":"v2","tick_size":"0.01","min_order_size":"5"}`))
			return
		}
		w.Write([]byte(`{"t":[{"o":"Yes","t":"333"},{"o":"No","t":"444"}],"fd":{"r":0.05,"e":1,"to":true}}`))
	}))
	defer s.Close()
	c := NewPolymarketClient(ClientConfig{CLOBBase: s.URL, HTTPClient: s.Client()})
	b := MarketBook{Version: "v2", ConditionID: "test", YesTokenID: "333", NoTokenID: "444", TickSize: 0.01, MinOrderSize: 5}
	f := c.marketFees(t.Context(), b)
	if f == nil || f.Estimate(100, .5) != 1.25 {
		t.Fatalf("fees %+v", f)
	}
	if c.VerifyOrderBook(t.Context(), b, "333") != nil || c.VerifyOrderBook(t.Context(), b, "444") == nil {
		t.Fatal("asset match")
	}
	cash, shares, err := polygonAmounts(25.123456, .5, b)
	if err != nil || cash != 25120000 || shares != 50240000 {
		t.Fatal(cash, shares, err)
	}
	r := PolygonReadiness{WalletID: "a", ChainID: 137, CollateralBalance: 100, AllowanceCTF: 100, PositionAllowance: 50}
	o := OrderRecord{WalletID: "a", Side: "buy", NotionalUSD: 50, FeeEstimateUSD: 1.25}
	if r.CheckOrder(b, o) == nil {
		t.Fatal("fee omitted")
	}
	r.PositionAllowance = 51.25
	if err := r.CheckOrder(b, o); err != nil {
		t.Fatal(err)
	}
	o.Side = "sell"
	if r.CheckOrder(b, o) == nil {
		t.Fatal("collateral granted sell")
	}
}

func TestPredictionRecordedQuantityMatchesSubmittedAtoms(t *testing.T) {
	now := time.Now().UTC()
	book := fixtureMarketBook("poly_fed_cut", "fed-cut-25bps-q3", now)
	intent, _, _, shares, err := BuildOrderIntent(OrderRequest{MarketID: book.MarketID, Outcome: "YES", Side: "buy", NotionalUSD: 40, LimitPrice: 0.53, Network: "amoy"}, book, fixtureIntent().Signer, now)
	if err != nil || shares != 75.471698 || intent.TakerAmount != "75471698" {
		t.Fatalf("recorded shares %v, signed units %s: %v", shares, intent.TakerAmount, err)
	}
}
