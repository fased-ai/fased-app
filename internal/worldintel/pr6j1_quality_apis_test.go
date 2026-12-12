package worldintel

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPR6J1AntiJunkClassifiersAndLiveDrop(t *testing.T) {
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	junkCases := []struct {
		name  string
		title string
		body  string
		check func(NoiseFlags) bool
	}{
		{
			name:  "lawsuit_spam",
			title: "TCOM Investors Have Opportunity to Lead Trip.com Group Limited Securities Fraud Lawsuit",
			body:  "Rosen Law Firm encourages investors with losses to contact the firm before the lead plaintiff deadline.",
			check: func(f NoiseFlags) bool { return f.IsLawsuitSpam && f.IsJunk() },
		},
		{
			name:  "exchange_maintenance",
			title: "Announcement on Meta xStock (METAX) and Meta Platforms (METAON) Tokenized Balance Adjustment",
			body:  "Scheduled maintenance notice.",
			check: func(f NoiseFlags) bool { return f.IsMaintenanceSpam && f.IsJunk() },
		},
		{
			name:  "social_self_promo",
			title: "We can now be contacted on Instagram via direct message, for tips and breaking leads",
			body:  "Follow us on Instagram.",
			check: func(f NoiseFlags) bool { return f.IsSelfPromo && f.IsJunk() },
		},
		{
			name:  "raw_form4_stub",
			title: "4 - First Breach, Inc. (0001892704) (Issuer)",
			body:  "SEC EDGAR filing",
			check: func(f NoiseFlags) bool { return f.IsRawFilingStub && f.IsJunk() },
		},
	}

	for _, tc := range junkCases {
		flags := ClassifyNoise(tc.title, tc.body, "https://example.com/news/1", now)
		if !tc.check(flags) {
			t.Fatalf("%s: unexpected NoiseFlags %+v", tc.name, flags)
		}
		if score := ComputeImportanceScore(0.95, TierWire, 3, 0.1, tc.title, flags); score != 5 {
			t.Fatalf("%s: expected junk importance score 5, got %d", tc.name, score)
		}
	}

	cbFlags := ClassifyNoise("XRP price prediction: XRP could rise to $10, here's why", "Speculation on crypto rally", "https://example.com/xrp", now)
	if !cbFlags.IsClickbait || cbFlags.IsJunk() {
		t.Fatalf("expected IsClickbait=true IsJunk=false, got %+v", cbFlags)
	}
	cleanFlags := ClassifyNoise("Federal Reserve cuts interest rates by 25 bps to 4.25%", "FOMC policy decision", "https://www.federalreserve.gov/newsevents/pressreleases/monetary20260415a.htm", now)
	if cleanFlags.IsJunk() || cleanFlags.IsClickbait {
		t.Fatalf("expected clean breaking news flags, got %+v", cleanFlags)
	}
	cbImp := ComputeImportanceScore(0.70, TierEstablished, 1, 0.2, "XRP price prediction: XRP could rise to $10, here's why", cbFlags)
	cleanImp := ComputeImportanceScore(0.70, TierEstablished, 1, 0.2, "Federal Reserve cuts interest rates by 25 bps to 4.25%", cleanFlags)
	if cbImp >= cleanImp {
		t.Fatalf("expected clickbait importance (%d) < clean importance (%d)", cbImp, cleanImp)
	}

	// End-to-end live-mode ingestion must drop junk and let SignalOnly filter clickbait.
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	src := SourceConfig{
		ID:             "prnewswire-releases",
		Name:           "PR Newswire Releases",
		Kind:           KindRSS,
		Endpoint:       "https://www.prnewswire.com/rss/news-releases-list.rss",
		Category:       CategoryEquities,
		Region:         RegionNA,
		Lane:           LaneBroad,
		Tier:           TierEstablished,
		PropagandaRisk: RiskLow,
		BuiltIn:        true,
	}
	rawEvents := []IntelEvent{
		{
			ID:          "ev-junk-lawsuit",
			SourceID:    src.ID,
			SourceName:  src.Name,
			Category:    CategoryEquities,
			Title:       "TCOM Investors Have Opportunity to Lead Trip.com Group Limited Securities Fraud Lawsuit",
			Summary:     "Rosen Law Firm reminds investors of deadline.",
			URL:         "https://www.prnewswire.com/news-releases/lawsuit-1.html",
			Region:      RegionNA,
			PublishedAt: now.Unix(),
		},
		{
			ID:          "ev-junk-form4",
			SourceID:    "sec-form4-insiders",
			SourceName:  "SEC EDGAR Form 4 Insiders",
			Category:    CategoryPolicy,
			Title:       "4 - First Breach, Inc. (0001892704) (Issuer)",
			Summary:     "Filing",
			URL:         "https://www.sec.gov/Archives/edgar/data/1892704/form4.xml",
			Region:      RegionNA,
			PublishedAt: now.Unix(),
		},
		{
			ID:          "ev-clickbait",
			SourceID:    src.ID,
			SourceName:  src.Name,
			Category:    CategoryCrypto,
			Title:       "XRP borrowing costs could rise even if demand stops growing",
			Summary:     "Market commentary",
			URL:         "https://www.prnewswire.com/news-releases/xrp-spec.html",
			Region:      RegionGlobal,
			PublishedAt: now.Unix() - 5,
		},
		{
			ID:          "ev-signal-fed",
			SourceID:    "fed-press",
			SourceName:  "Federal Reserve Press",
			Category:    CategoryMacro,
			Title:       "Federal Reserve cuts interest rates by 25 bps after FOMC meeting",
			Summary:     "Central bank lowers target range by 25 basis points.",
			URL:         "https://www.federalreserve.gov/newsevents/pressreleases/monetary20260415a.htm",
			Region:      RegionNA,
			PublishedAt: now.Unix() - 10,
			Urgency:     0.85,
		},
	}

	ctx := context.Background()
	n, _, err := svc.scoreAndStoreEventsWithSource(ctx, src, rawEvents, true, "sha-test", now.UnixMilli())
	if err != nil {
		t.Fatalf("scoreAndStoreEventsWithSource: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 non-junk events ingested (dropping lawsuit + Form 4 stub), got %d", n)
	}

	allEvs, err := svc.ListEvents(ctx, EventFilter{Limit: 20})
	if err != nil {
		t.Fatalf("ListEvents all: %v", err)
	}
	if len(allEvs) != 2 {
		t.Fatalf("expected 2 stored events, got %d", len(allEvs))
	}

	sigEvs, err := svc.ListEvents(ctx, EventFilter{SignalOnly: true, Limit: 20})
	if err != nil {
		t.Fatalf("ListEvents signalOnly: %v", err)
	}
	if len(sigEvs) != 1 || sigEvs[0].ID != "ev-signal-fed" {
		t.Fatalf("expected SignalOnly to return only ev-signal-fed, got %+v", sigEvs)
	}
}

func TestPR6J1CanonicalTitlePromotionAndSourceGrades(t *testing.T) {
	ring := newStoryRing()
	nowMs := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC).UnixMilli()
	now := time.UnixMilli(nowMs).UTC()

	// 1. Clickbait Tier-2 headline arrives first.
	cbTitle := "NVDA could surge after Nvidia announces next generation Blackwell GPU cluster shipment"
	cbEv := IntelEvent{
		ID:          "ev-cb-1",
		SourceID:    "blog-spec",
		SourceName:  "Spec Blog",
		Category:    CategoryEquities,
		Title:       cbTitle,
		Summary:     "Short blurb.",
		URL:         "https://specblog.example.com/nvda",
		PublishedAt: now.Unix(),
		Urgency:     0.55,
		Tickers:     []string{"NVDA"},
	}
	cbSrc := SourceConfig{ID: "blog-spec", Name: "Spec Blog", Endpoint: "https://specblog.example.com/rss", Tier: TierEstablished, PropagandaRisk: RiskLow}
	cbFlags := ClassifyNoise(cbEv.Title, cbEv.Summary, cbEv.URL, now)
	st1, first1, _ := ring.clusterEvent(cbEv, cbSrc, cbFlags, nowMs)
	if !first1 {
		t.Fatalf("expected first event to be first-to-break")
	}

	// 2. Cleaner same-tier non-clickbait headline arrives on the same story -> must promote canonical title!
	cleanTitle := "Nvidia announces next generation Blackwell GPU cluster shipment to cloud partners"
	cleanEv := IntelEvent{
		ID:          "ev-clean-2",
		SourceID:    "marketwatch-top",
		SourceName:  "MarketWatch",
		Category:    CategoryEquities,
		Title:       cleanTitle,
		Summary:     "Nvidia confirmed production shipments of its next-generation Blackwell GPU racks to hyperscale data centers.",
		URL:         "https://www.marketwatch.com/story/nvda-blackwell",
		PublishedAt: now.Unix() + 10,
		Urgency:     0.72,
		Tickers:     []string{"NVDA"},
	}
	cleanSrc := SourceConfig{ID: "marketwatch-top", Name: "MarketWatch", Endpoint: "https://www.marketwatch.com/rss", Tier: TierEstablished, PropagandaRisk: RiskLow}
	cleanFlags := ClassifyNoise(cleanEv.Title, cleanEv.Summary, cleanEv.URL, now)
	st2, first2, _ := ring.clusterEvent(cleanEv, cleanSrc, cleanFlags, nowMs+10_000)
	if first2 {
		t.Fatalf("expected second event to merge into existing story")
	}
	if st2.StoryID != st1.StoryID {
		t.Fatalf("expected same storyId %s, got %s", st1.StoryID, st2.StoryID)
	}
	if st2.Title != cleanTitle {
		t.Fatalf("expected cleaner non-clickbait title promoted, got %q", st2.Title)
	}
	if st2.UniquePublishers != 2 {
		t.Fatalf("expected 2 unique publishers, got %d", st2.UniquePublishers)
	}

	// 3. Source grades A | B | C | Noise.
	if g := ComputeSourceGrade(SourceScorecard{Tier: TierWire, ItemsIngested: 20, FirstToBreakCount: 6, CorroborationRate: 0.45, FalseAlarmRate: 0.02}); g != "A" {
		t.Fatalf("expected grade A, got %q", g)
	}
	if g := ComputeSourceGrade(SourceScorecard{Tier: TierEstablished, ItemsIngested: 15, FirstToBreakCount: 1, CorroborationRate: 0.15, FalseAlarmRate: 0.10}); g != "B" {
		t.Fatalf("expected grade B, got %q", g)
	}
	if g := ComputeSourceGrade(SourceScorecard{Tier: TierSpecialty, ItemsIngested: 10, FirstToBreakCount: 0, CorroborationRate: 0.05, FalseAlarmRate: 0.10}); g != "C" {
		t.Fatalf("expected grade C, got %q", g)
	}
	if g := ComputeSourceGrade(SourceScorecard{Tier: TierEstablished, ItemsIngested: 10, FalseAlarmRate: 0.30}); g != "Noise" {
		t.Fatalf("expected grade Noise, got %q", g)
	}
}

func TestPR6J1MarketauxHonestUAProbesAndDirectoryTier(t *testing.T) {
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	// 1. ParseMarketauxNewsJSON extracts tickers, entities, and crypto category.
	mxPayload := []byte(`{
		"data": [
			{
				"uuid": "mx-1",
				"title": "Bitcoin ETF inflows surge past $1B as institutional demand returns",
				"description": "Spot BTC ETFs recorded record daily inflows.",
				"url": "https://www.reuters.com/markets/btc-etf-inflows",
				"published_at": "2026-04-15T11:55:00.000000Z",
				"source": "reuters.com",
				"entities": [{"symbol": "BTC", "type": "cryptocurrency"}]
			}
		]
	}`)
	mxSrc := SourceConfig{ID: "marketaux-news", Name: "Marketaux Global Market News", Kind: KindMarketaux, Category: CategoryEquities, Region: RegionGlobal}
	mxEvents, err := ParseMarketauxNewsJSON(mxPayload, mxSrc, now.Unix())
	if err != nil {
		t.Fatalf("ParseMarketauxNewsJSON: %v", err)
	}
	if len(mxEvents) != 1 || mxEvents[0].Category != CategoryCrypto || !containsString(mxEvents[0].Tickers, "BTC") {
		t.Fatalf("unexpected Marketaux parsed events: %+v", mxEvents)
	}

	// 2. Honest User-Agent & secret redaction on transport failure + Marketaux/FMP/TwelveData/Massive probes.
	var seenUA string
	var seenMarketauxToken string
	mockRT := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seenUA = req.Header.Get("User-Agent")
		switch req.URL.Hostname() {
		case "api.marketaux.com":
			seenMarketauxToken = req.URL.Query().Get("api_token")
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(string(mxPayload))),
			}, nil
		case "financialmodelingprep.com":
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`[{"title":"Apple Q2 beat"}]`)),
			}, nil
		case "api.twelvedata.com":
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"symbol":"AAPL","close":"212.50"}`)),
			}, nil
		case "api.massive.com":
			if req.Header.Get("Authorization") != "Bearer massive-secret-key" {
				return &http.Response{StatusCode: 401, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"results":[{"id":"m1"}]}`)),
			}, nil
		default:
			return nil, errors.New("unexpected host " + req.URL.String())
		}
	})

	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		HTTPTransport: mockRT,
		Now:           func() time.Time { return now },
		BYOKCredentials: func(provider string) (string, string, bool) {
			switch provider {
			case "marketaux":
				return "mx-secret-token", "", true
			case "fmp":
				return "fmp-secret-key", "", true
			case "twelvedata":
				return "td-secret-key", "", true
			case "massive":
				return "massive-secret-key", "", true
			default:
				return "", "", false
			}
		},
	})
	if err != nil {
		t.Fatalf("NewService mock: %v", err)
	}
	defer func() { _ = svc.Close() }()

	ctx := context.Background()
	for _, target := range []string{"marketaux", "fmp", "twelvedata", "massive"} {
		res := svc.ProbeConnector(ctx, ConnectorProbeRequest{Target: target})
		if !res.OK {
			t.Fatalf("ProbeConnector(%s) failed: %+v", target, res)
		}
	}
	if strings.Contains(seenUA, "Mozilla/5.0") || !strings.HasPrefix(seenUA, "FasedApp/") {
		t.Fatalf("expected honest FasedApp User-Agent without Mozilla/5.0, got %q", seenUA)
	}
	if seenMarketauxToken != "mx-secret-token" {
		t.Fatalf("expected Marketaux api_token query injection, got %q", seenMarketauxToken)
	}

	// 3. Curated packs reflect TechCrunch AI swap and GDELT/Form4 removal.
	packs := CuratedSourcePacks()
	packMap := make(map[string]SourcePack, len(packs))
	for _, pk := range packs {
		packMap[pk.ID] = pk
	}
	if !containsString(packMap["ai-semis-tech"].SourceIDs, "techcrunch-ai") || containsString(packMap["ai-semis-tech"].SourceIDs, "venturebeat-ai") {
		t.Fatalf("expected ai-semis-tech pack to use techcrunch-ai instead of venturebeat-ai: %+v", packMap["ai-semis-tech"].SourceIDs)
	}
	if containsString(packMap["geo-energy"].SourceIDs, "gdelt-global") {
		t.Fatalf("expected gdelt-global removed from geo-energy pack")
	}
	if containsString(packMap["sec-filings"].SourceIDs, "sec-form4-insiders") {
		t.Fatalf("expected sec-form4-insiders removed from sec-filings pack")
	}

	// 4. Directory Tier filter works accurately.
	dirRes, err := svc.ListDirectory(ctx, DirectoryFilter{Tier: TierWire, Limit: 25})
	if err != nil {
		t.Fatalf("ListDirectory tier=1: %v", err)
	}
	if dirRes.Filtered == 0 || len(dirRes.Items) == 0 || len(dirRes.Tiers) == 0 {
		t.Fatalf("expected non-empty Tier 1 directory results and tier facets, got filtered=%d tiers=%+v", dirRes.Filtered, dirRes.Tiers)
	}
	for _, item := range dirRes.Items {
		if item.Tier != TierWire {
			t.Fatalf("expected only Tier 1 items, got %+v", item)
		}
	}
}
