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

func TestBuildOrderIntentAndCloudBuilderSign(t *testing.T) {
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

	// Verify FetchCloudBuilderHeaders transmits ONLY {method, path, bodySha256} and zero user secrets.
	var sawBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/polymarket/builder-sign" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&sawBody)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"headers": map[string]string{
				"POLY_BUILDER_API_KEY":    "b_key",
				"POLY_BUILDER_TIMESTAMP":  "1796920000",
				"POLY_BUILDER_PASSPHRASE": "p",
				"POLY_BUILDER_SIGNATURE":  "sig_hmac",
			},
		})
	}))
	defer srv.Close()

	hdrs, err := FetchCloudBuilderHeaders(t.Context(), srv.Client(), srv.URL, "POST", "/order", []byte(`{"order":{}}`))
	if err != nil {
		t.Fatalf("FetchCloudBuilderHeaders: %v", err)
	}
	if hdrs["POLY_BUILDER_SIGNATURE"] != "sig_hmac" || len(sawBody) != 3 || sawBody["bodySha256"] == "" {
		t.Fatalf("unexpected cloud builder headers=%+v body=%+v", hdrs, sawBody)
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
