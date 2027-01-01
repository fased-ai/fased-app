package predictions

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	GammaAPIBase = "https://gamma-api.polymarket.com"
	CLOBAPIBase  = "https://clob.polymarket.com"
	DataAPIBase  = "https://data-api.polymarket.com"

	PolygonMainnetChainID uint64 = 137
	PolygonAmoyChainID    uint64 = 80002

	// Canonical Polymarket CTF Exchange verifying contracts on Polygon Mainnet & Amoy Testnet.
	MainnetCTFExchange        = venuecrypto.CTFExchange
	MainnetNegRiskCTFExchange = venuecrypto.NegativeCTFExchange
	AmoyCTFExchange           = "0xdFE02Eb6733538f8Ea35D585af8DE5958AD99E40"
	AmoyNegRiskCTFExchange    = "0xC5d563A36AE78145C45a50134d48A1215220f80a"

	ZeroAddress = "0x0000000000000000000000000000000000000000"

	bookCacheTTL = 30 * time.Second
)

// BookLevel represents a single aggregated price level in a Polymarket CLOB orderbook.
type BookLevel struct {
	Price float64 `json:"price"`
	Size  float64 `json:"size"`
}

// MarketBook holds hydrated Polymarket CLOB V2 book pricing and verbatim resolution metadata.
type MarketBook struct {
	Version string      `json:"version,omitempty"`
	Fees    *MarketFees `json:"fees,omitempty"`

	MarketID         string      `json:"marketId"`
	ConditionID      string      `json:"conditionId,omitempty"`
	Slug             string      `json:"slug,omitempty"`
	Question         string      `json:"question"`
	RulesPrimary     string      `json:"rulesPrimary"`
	ResolutionSource string      `json:"resolutionSource,omitempty"`
	EndDateISO       string      `json:"endDateIso,omitempty"`
	AcceptingOrders  bool        `json:"acceptingOrders"`
	Closed           bool        `json:"closed"`
	NegRisk          bool        `json:"negRisk"`
	UMAStatus        string      `json:"umaStatus,omitempty"`
	TickSize         float64     `json:"tickSize"`
	MinOrderSize     float64     `json:"minOrderSize"`
	YesTokenID       string      `json:"yesTokenId,omitempty"`
	NoTokenID        string      `json:"noTokenId,omitempty"`
	YesBestBid       float64     `json:"yesBestBid"`
	YesBestAsk       float64     `json:"yesBestAsk"`
	YesMid           float64     `json:"yesMid"`
	NoBestBid        float64     `json:"noBestBid"`
	NoBestAsk        float64     `json:"noBestAsk"`
	NoMid            float64     `json:"noMid"`
	YesBids          []BookLevel `json:"yesBids,omitempty"`
	YesAsks          []BookLevel `json:"yesAsks,omitempty"`
	NoBids           []BookLevel `json:"noBids,omitempty"`
	NoAsks           []BookLevel `json:"noAsks,omitempty"`
	SpreadPct        float64     `json:"spreadPct"`
	LiquidityUSD     float64     `json:"liquidityUsd"`
	Volume24hUSD     float64     `json:"volume24hUsd"`
	URL              string      `json:"url,omitempty"`
	Fixture          bool        `json:"fixture,omitempty"`
	FetchedAt        int64       `json:"fetchedAt"`
}

// RuleAuditOptions configures the mandatory skeptic resolution-rule auditor.
type RuleAuditOptions struct {
	MaxSpreadPct     float64 `json:"maxSpreadPct,omitempty"`
	MinLiquidityUSD  float64 `json:"minLiquidityUsd,omitempty"`
	MinHoursToExpiry float64 `json:"minHoursToExpiry,omitempty"`
	AllowSubjective  bool    `json:"allowSubjective,omitempty"`
}

// RuleAuditResult reports deterministic skeptic resolution-rule audit findings.
type RuleAuditResult struct {
	Passed    bool     `json:"passed"`
	Verdict   string   `json:"verdict"` // pass | veto
	Code      string   `json:"code,omitempty"`
	Reasons   []string `json:"reasons,omitempty"`
	Summary   string   `json:"summary"`
	RiskLevel string   `json:"riskLevel"` // low | medium | high
	AuditedAt int64    `json:"auditedAt"`
}

// OrderRequest describes a Paper or Custody V2 Live Polymarket CLOB V2 order.
type OrderRequest struct {
	PaperIntentID   string `json:"paperIntentId,omitempty"`
	ExpectedAsset   string `json:"expectedAsset,omitempty"`
	ExpectedVersion string `json:"expectedVersion,omitempty"`
	ExpectedSpend   string `json:"expectedSpend,omitempty"`

	Builder          string  `json:"-"`
	MarketID         string  `json:"marketId"`
	Slug             string  `json:"slug,omitempty"`
	Question         string  `json:"question,omitempty"`
	Outcome          string  `json:"outcome"` // YES | NO
	Side             string  `json:"side"`    // buy | sell
	NotionalUSD      float64 `json:"notionalUsd"`
	LimitPrice       float64 `json:"limitPrice,omitempty"`    // 0.01..0.99; defaults to live ask/bid
	ExecutionMode    string  `json:"executionMode"`           // paper | live
	WalletID         string  `json:"walletId,omitempty"`      // EVM Custody V2 wallet ID for live mode
	Network          string  `json:"network,omitempty"`       // polygon | amoy
	SignatureType    int     `json:"signatureType,omitempty"` // 0=EOA | 1=Poly/Magic Proxy | 2=Gnosis Safe
	FunderAddress    string  `json:"funderAddress,omitempty"` // optional proxy/Safe maker address when signatureType in {1,2}
	StoryID          string  `json:"storyId,omitempty"`
	ClusterKey       string  `json:"clusterKey,omitempty"`
	TaskID           string  `json:"taskId,omitempty"`
	RequireRuleAudit *bool   `json:"requireRuleAudit,omitempty"`
	MaxSpreadPct     float64 `json:"maxSpreadPct,omitempty"`
	AllowSubjective  bool    `json:"allowSubjective,omitempty"`
}

// OrderRecord persists an executed Paper or Custody V2 Live Polymarket order.
type OrderRecord struct {
	ConditionID       string          `json:"conditionId,omitempty"`
	ID                string          `json:"id"`
	MarketID          string          `json:"marketId"`
	Slug              string          `json:"slug,omitempty"`
	Question          string          `json:"question"`
	Outcome           string          `json:"outcome"`
	TokenID           string          `json:"tokenId,omitempty"`
	Side              string          `json:"side"`
	ExecutionMode     string          `json:"executionMode"`
	Network           string          `json:"network"`
	Status            string          `json:"status"`
	MatchedShares     string          `json:"matchedShares,omitempty"` // cumulative live venue quantity, never a settlement receipt
	LimitPrice        float64         `json:"limitPrice"`
	FillPrice         float64         `json:"fillPrice,omitempty"`
	Shares            float64         `json:"shares"`
	NotionalUSD       float64         `json:"notionalUsd"`
	FeeEstimateUSD    float64         `json:"feeEstimateUsd,omitempty"`
	FeeUSD            float64         `json:"feeUsd"`
	BuilderCode       string          `json:"builderCode,omitempty"`
	BuilderHeaderMode string          `json:"builderHeaderMode,omitempty"` // public_code | none
	WalletID          string          `json:"walletId,omitempty"`
	SignerAddress     string          `json:"signerAddress,omitempty"`
	SignatureHex      string          `json:"signatureHex,omitempty"`
	OrderHash         string          `json:"orderHash,omitempty"`
	VenueOrderID      string          `json:"venueOrderId,omitempty"`
	StoryID           string          `json:"storyId,omitempty"`
	ClusterKey        string          `json:"clusterKey,omitempty"`
	TaskID            string          `json:"taskId,omitempty"`
	RuleAudit         RuleAuditResult `json:"ruleAudit"`
	CreatedAt         int64           `json:"createdAt"`
}

type cachedBook struct {
	book      MarketBook
	expiresAt time.Time
}

// PolymarketClient fetches live Gamma/CLOB V2 orderbooks & verbatim rules and submits signed orders.
type PolymarketClient struct {
	gammaBase   string
	clobBase    string
	dataBase    string
	httpClient  *http.Client
	fixtureMode bool
	now         func() time.Time

	mu             sync.RWMutex
	cache          map[string]cachedBook
	readinessCache map[string]cachedReadiness
	positionsCache map[string]cachedPositions
}

// ClientConfig configures PolymarketClient.
type ClientConfig struct {
	GammaBase   string
	CLOBBase    string
	DataBase    string
	HTTPClient  *http.Client
	FixtureMode bool
	Now         func() time.Time
}

// NewPolymarketClient creates an SSRF-guarded Polymarket Gamma + CLOB V2 client.
func NewPolymarketClient(cfg ClientConfig) *PolymarketClient {
	gamma := strings.TrimRight(strings.TrimSpace(cfg.GammaBase), "/")
	if gamma == "" {
		gamma = GammaAPIBase
	}
	clob := strings.TrimRight(strings.TrimSpace(cfg.CLOBBase), "/")
	if clob == "" {
		clob = CLOBAPIBase
	}
	data := strings.TrimRight(strings.TrimSpace(cfg.DataBase), "/")
	if data == "" {
		data = DataAPIBase
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = netguard.NewSafeClient(12*time.Second, netguard.Options{})
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &PolymarketClient{
		gammaBase:   gamma,
		clobBase:    clob,
		dataBase:    data,
		httpClient:  hc,
		fixtureMode: cfg.FixtureMode,
		now:         nowFn,
		cache:       make(map[string]cachedBook),
	}
}

// AuditResolutionRules runs the mandatory deterministic skeptic auditor over verbatim Polymarket rules.
func AuditResolutionRules(book MarketBook, opts RuleAuditOptions, now time.Time) RuleAuditResult {
	if opts.MaxSpreadPct <= 0 {
		opts.MaxSpreadPct = 8.0
	}
	if opts.MinLiquidityUSD <= 0 {
		opts.MinLiquidityUSD = 1000
	}
	if opts.MinHoursToExpiry <= 0 {
		opts.MinHoursToExpiry = 2.0
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	reasons := make([]string, 0, 4)
	primaryCode := ""
	addVeto := func(code, msg string) {
		if primaryCode == "" {
			primaryCode = code
		}
		reasons = append(reasons, msg)
	}

	if book.Closed || !book.AcceptingOrders {
		addVeto("market_closed", "market is closed or not accepting CLOB orders")
	}

	uma := strings.ToLower(strings.TrimSpace(book.UMAStatus))
	if uma != "" && (strings.Contains(uma, "disput") || strings.Contains(uma, "pause") || strings.Contains(uma, "flag")) {
		addVeto("uma_dispute", fmt.Sprintf("UMA resolution status flagged (%s)", book.UMAStatus))
	}

	rules := strings.TrimSpace(book.RulesPrimary)
	if len(rules) < 24 {
		addVeto("missing_rules", "verbatim resolution rules are missing or too short to verify")
	}

	source := strings.TrimSpace(book.ResolutionSource)
	lowRules := strings.ToLower(rules)
	if source == "" && !strings.Contains(lowRules, "http") && !strings.Contains(lowRules, "federal reserve") &&
		!strings.Contains(lowRules, "official") && !strings.Contains(lowRules, "binance") && !strings.Contains(lowRules, "sec") &&
		!strings.Contains(lowRules, "bureau of labor") && !strings.Contains(lowRules, "coingecko") && !strings.Contains(lowRules, "polymarket") {
		addVeto("missing_resolution_source", "no authoritative resolution source declared")
	}

	if endRaw := strings.TrimSpace(book.EndDateISO); endRaw != "" {
		if endT, ok := parseISO8601(endRaw); ok {
			hrsLeft := endT.Sub(now).Hours()
			if hrsLeft <= 0 {
				addVeto("market_expired", fmt.Sprintf("market end date expired (%s)", endRaw))
			} else if hrsLeft < opts.MinHoursToExpiry {
				addVeto("expiry_imminent", fmt.Sprintf("only %.1fh left before resolution (< %.1fh safety floor)", hrsLeft, opts.MinHoursToExpiry))
			}
		}
	}

	if book.SpreadPct > opts.MaxSpreadPct {
		addVeto("wide_spread", fmt.Sprintf("CLOB spread %.1f%% exceeds %.1f%% cap", book.SpreadPct, opts.MaxSpreadPct))
	}
	if book.LiquidityUSD > 0 && book.LiquidityUSD < opts.MinLiquidityUSD {
		addVeto("thin_liquidity", fmt.Sprintf("liquidity $%.0f below $%.0f floor", book.LiquidityUSD, opts.MinLiquidityUSD))
	}

	if !opts.AllowSubjective && rules != "" {
		subjectivePhrases := []string{
			"sole discretion",
			"subjective judgment",
			"unspecified date",
			"at the discretion of the market creator",
		}
		for _, phrase := range subjectivePhrases {
			if strings.Contains(lowRules, phrase) {
				addVeto("ambiguous_rules", fmt.Sprintf("rules contain ambiguous clause %q", phrase))
				break
			}
		}
	}

	if len(reasons) > 0 {
		return RuleAuditResult{
			Passed:    false,
			Verdict:   "veto",
			Code:      primaryCode,
			Reasons:   reasons,
			Summary:   fmt.Sprintf("Skeptic veto [%s]: %s", primaryCode, strings.Join(reasons, "; ")),
			RiskLevel: "high",
			AuditedAt: now.Unix(),
		}
	}

	risk := "low"
	if book.SpreadPct >= 4.0 || (book.LiquidityUSD > 0 && book.LiquidityUSD < 10000) {
		risk = "medium"
	}
	return RuleAuditResult{
		Passed:    true,
		Verdict:   "pass",
		Summary:   fmt.Sprintf("Skeptic audit passed (source=%s, spread=%.1f%%, liq=$%.0f)", nonEmptyStr(source, "rules-defined"), book.SpreadPct, book.LiquidityUSD),
		RiskLevel: risk,
		AuditedAt: now.Unix(),
	}
}

func parseISO8601(raw string) (time.Time, bool) {
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05Z",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func nonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

// FetchMarketBook fetches verbatim Polymarket Gamma metadata & CLOB V2 top-of-book pricing.
func (c *PolymarketClient) FetchMarketBook(ctx context.Context, marketID, slug string) (MarketBook, error) {
	return c.fetchMarketBook(ctx, marketID, slug, "")
}

// Order preparation bypasses the display cache. The selected outcome must have
// its own book, even when a complementary price can be displayed.
func (c *PolymarketClient) fetchMarketBook(ctx context.Context, marketID, slug, paperOutcome string) (MarketBook, error) {
	id := strings.TrimSpace(marketID)
	sl := strings.TrimSpace(slug)
	if id == "" && sl == "" {
		return MarketBook{}, errors.New("marketId or slug required")
	}
	cacheKey := id + "|" + sl
	now := c.now().UTC()
	c.mu.RLock()
	if entry, ok := c.cache[cacheKey]; paperOutcome == "" && ok && now.Before(entry.expiresAt) {
		c.mu.RUnlock()
		return entry.book, nil
	}
	c.mu.RUnlock()

	if c.fixtureMode {
		book := fixtureMarketBook(id, sl, now)
		c.putCache(cacheKey, book, now)
		return book, nil
	}

	gammaMarket, err := c.fetchGammaMarket(ctx, id, sl)
	if err != nil {
		return MarketBook{}, err
	}
	book := normalizeGammaMarket(gammaMarket, now)
	if book.Version == "v1" || book.Version == "v2" {
		book.Fees = c.marketFees(ctx, book)
	}
	if paperOutcome != "" {
		if book.Fees == nil {
			return MarketBook{}, errors.New("missing Polymarket protocol or fee evidence")
		}
		id := book.YesTokenID
		if paperOutcome == "NO" {
			id = book.NoTokenID
		}
		depth, err := c.verifiedBook(ctx, book, id)
		if err != nil {
			return MarketBook{}, err
		}
		bid, ask, bids, asks, err := depth.levels(book.TickSize)
		if err != nil {
			return MarketBook{}, err
		}
		if err := ctx.Err(); err != nil {
			return MarketBook{}, err
		}
		checked := c.now()
		if depth.Timestamp != "" {
			ms, err := strconv.ParseInt(depth.Timestamp, 10, 64)
			if age := checked.Sub(time.UnixMilli(ms)); err != nil || age >= bookCacheTTL || age < -bookCacheTTL {
				return MarketBook{}, errors.New("invalid or expired Polymarket book timestamp")
			}
		}
		if bid <= 0 || ask <= bid || !checked.Before(now.Add(bookCacheTTL)) {
			return MarketBook{}, errors.New("invalid or expired Polymarket quote")
		}
		book.SpreadPct = round2(200 * (ask - bid) / (ask + bid))
		if paperOutcome == "NO" {
			book.NoBestBid, book.NoBestAsk, book.NoBids, book.NoAsks = bid, ask, bids, asks
		} else {
			book.YesBestBid, book.YesBestAsk, book.YesBids, book.YesAsks = bid, ask, bids, asks
		}
		return book, nil
	}
	if book.YesTokenID != "" {
		if bid, ask, bids, asks, bErr := c.fetchCLOBBookDepth(ctx, book.YesTokenID); bErr == nil {
			book.YesBestBid = bid
			book.YesBestAsk = ask
			book.YesBids = bids
			book.YesAsks = asks
			book.NoBids, book.NoAsks = complementBookDepth(bids, asks)
			if bid > 0 && ask > 0 {
				book.YesMid = round4((bid + ask) / 2)
				book.SpreadPct = round2(((ask - bid) / book.YesMid) * 100)
			} else if ask > 0 {
				book.YesMid = ask
			} else if bid > 0 {
				book.YesMid = bid
			}
			book.NoMid = round4(math.Max(0.01, math.Min(0.99, 1.0-book.YesMid)))
			if book.NoBestBid == 0 && book.YesBestAsk > 0 {
				book.NoBestBid = round4(math.Max(0.01, 1.0-book.YesBestAsk))
			}
			if book.NoBestAsk == 0 && book.YesBestBid > 0 {
				book.NoBestAsk = round4(math.Min(0.99, 1.0-book.YesBestBid))
			}
		}
	}
	c.putCache(cacheKey, book, now)
	return book, nil
}

func (c *PolymarketClient) putCache(key string, book MarketBook, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) > 256 {
		for k, v := range c.cache {
			if now.After(v.expiresAt) {
				delete(c.cache, k)
			}
		}
	}
	c.cache[key] = cachedBook{book: book, expiresAt: now.Add(bookCacheTTL)}
}

type gammaMarketPayload struct {
	Version          string   `json:"version"`
	PositionIDs      []string `json:"positionIds"`
	ID               string   `json:"id"`
	ConditionID      string   `json:"conditionId"`
	Slug             string   `json:"slug"`
	Question         string   `json:"question"`
	Description      string   `json:"description"`
	ResolutionSource string   `json:"resolutionSource"`
	EndDate          string   `json:"endDate"`
	EndDateISO       string   `json:"endDateIso"`
	Closed           bool     `json:"closed"`
	Active           bool     `json:"active"`
	AcceptingOrders  *bool    `json:"acceptingOrders"`
	NegRisk          bool     `json:"negRisk"`
	UMAStatus        string   `json:"umaResolutionStatus"`
	OrderPriceMin    any      `json:"orderPriceMinTickSize"`
	OrderMinSize     any      `json:"orderMinSize"`
	Outcomes         any      `json:"outcomes"`
	ClobTokenIDs     any      `json:"clobTokenIds"`
	OutcomePrices    any      `json:"outcomePrices"`
	Liquidity        any      `json:"liquidity"`
	LiquidityNum     any      `json:"liquidityNum"`
	Volume24hr       any      `json:"volume24hr"`
	BestBid          any      `json:"bestBid"`
	BestAsk          any      `json:"bestAsk"`
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (c *PolymarketClient) fetchGammaEndpoint(ctx context.Context, endpoint string) (gammaMarketPayload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return gammaMarketPayload{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return gammaMarketPayload{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return gammaMarketPayload{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return gammaMarketPayload{}, fmt.Errorf("polymarket gamma HTTP %d", resp.StatusCode)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var arr []gammaMarketPayload
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return gammaMarketPayload{}, err
		}
		if len(arr) == 0 {
			return gammaMarketPayload{}, errors.New("polymarket market not found")
		}
		return arr[0], nil
	}
	var one gammaMarketPayload
	if err := json.Unmarshal(trimmed, &one); err != nil {
		return gammaMarketPayload{}, err
	}
	if one.ID == "" && one.Question == "" {
		return gammaMarketPayload{}, errors.New("polymarket market payload empty")
	}
	return one, nil
}

func (c *PolymarketClient) fetchGammaMarket(ctx context.Context, marketID, slug string) (gammaMarketPayload, error) {
	cleanID := strings.TrimSpace(marketID)
	wasPrefixed := false
	switch {
	case strings.HasPrefix(cleanID, "poly-"):
		cleanID = strings.TrimPrefix(cleanID, "poly-")
		wasPrefixed = true
	case strings.HasPrefix(cleanID, "poly_"):
		cleanID = strings.TrimPrefix(cleanID, "poly_")
		wasPrefixed = true
	}
	cleanSlug := strings.TrimSpace(slug)

	var primary, fallback string
	switch {
	case cleanID != "" && (isAllDigits(cleanID) || (!wasPrefixed && cleanSlug == "")):
		primary = c.gammaBase + "/markets/" + url.PathEscape(cleanID)
		if cleanSlug != "" {
			fallback = c.gammaBase + "/markets?slug=" + url.QueryEscape(cleanSlug)
		}
	case cleanSlug != "":
		primary = c.gammaBase + "/markets?slug=" + url.QueryEscape(cleanSlug)
		if cleanID != "" {
			fallback = c.gammaBase + "/markets/" + url.PathEscape(cleanID)
		}
	default:
		primary = c.gammaBase + "/markets?slug=" + url.QueryEscape(cleanID)
	}

	m, err := c.fetchGammaEndpoint(ctx, primary)
	if err != nil && fallback != "" {
		if m2, err2 := c.fetchGammaEndpoint(ctx, fallback); err2 == nil {
			return m2, nil
		}
	}
	return m, err
}

func (c *PolymarketClient) fetchCLOBBookDepth(ctx context.Context, tokenID string) (bestBid, bestAsk float64, bids, asks []BookLevel, err error) {
	var payload clobBook
	if err := c.protocolRead(ctx, "/book?token_id="+url.QueryEscape(strings.TrimSpace(tokenID)), &payload); err != nil {
		return 0, 0, nil, nil, err
	}
	return payload.levels(0)
}

func (payload clobBook) levels(tick float64) (float64, float64, []BookLevel, []BookLevel, error) {
	parse := func(raw []clobLevel, descending bool) ([]BookLevel, error) {
		levels := make([]BookLevel, 0, len(raw))
		for _, level := range raw {
			px, pErr := strconv.ParseFloat(strings.TrimSpace(level.Price), 64)
			size, sErr := strconv.ParseFloat(strings.TrimSpace(level.Size), 64)
			if pErr != nil || !(px > 0 && px < 1) || math.IsNaN(size) || math.IsInf(size, 0) || size < 0 || sErr != nil && level.Size != "" {
				return nil, errors.New("invalid Polymarket depth level")
			}
			if tick > 0 && (size == 0 || round4(px) != px || math.Mod(math.Round(px*1e4), math.Round(tick*1e4)) != 0) {
				return nil, errors.New("invalid Polymarket depth level")
			}
			levels = append(levels, BookLevel{Price: round4(px), Size: size})
		}
		sort.Slice(levels, func(i, j int) bool {
			if descending {
				return levels[i].Price > levels[j].Price
			}
			return levels[i].Price < levels[j].Price
		})
		if tick == 0 && len(levels) > 8 {
			levels = levels[:8]
		}
		for i := 1; i < len(levels); i++ {
			if levels[i].Price == levels[i-1].Price {
				return nil, errors.New("duplicate Polymarket price level")
			}
		}
		return levels, nil
	}
	bids, err := parse(payload.Bids, true)
	if err != nil {
		return 0, 0, nil, nil, err
	}
	asks, err := parse(payload.Asks, false)
	if err != nil {
		return 0, 0, nil, nil, err
	}
	var bid, ask float64
	if len(bids) > 0 {
		bid = bids[0].Price
	}
	if len(asks) > 0 {
		ask = asks[0].Price
	}
	return bid, ask, bids, asks, nil
}

func complementBookDepth(yesBids, yesAsks []BookLevel) (noBids, noAsks []BookLevel) {
	for _, a := range yesAsks {
		px := round4(math.Max(0.01, math.Min(0.99, 1.0-a.Price)))
		noBids = append(noBids, BookLevel{Price: px, Size: a.Size})
	}
	for _, b := range yesBids {
		px := round4(math.Max(0.01, math.Min(0.99, 1.0-b.Price)))
		noAsks = append(noAsks, BookLevel{Price: px, Size: b.Size})
	}
	sort.Slice(noBids, func(i, j int) bool { return noBids[i].Price > noBids[j].Price })
	sort.Slice(noAsks, func(i, j int) bool { return noAsks[i].Price < noAsks[j].Price })
	return noBids, noAsks
}

func normalizeGammaMarket(m gammaMarketPayload, now time.Time) MarketBook {
	tokens := parseStringSliceAny(m.ClobTokenIDs)
	switch m.Version {
	case "v2":
		tokens = append([]string(nil), m.PositionIDs...)
	case "v1", "":
	default:
		tokens = nil
	}
	prices := parseFloatSliceAny(m.OutcomePrices)
	labels := parseStringSliceAny(m.Outcomes)
	// Gamma arrays are aligned by index. Never infer a binary order from
	// position alone, including markets with non-binary outcome labels.
	reversed := len(labels) == 2 && strings.EqualFold(labels[0], "no") && strings.EqualFold(labels[1], "yes")
	if len(tokens) != 2 || len(labels) != 2 || !reversed && !(strings.EqualFold(labels[0], "yes") && strings.EqualFold(labels[1], "no")) {
		tokens = nil
		prices = nil
	} else if reversed {
		tokens[0], tokens[1] = tokens[1], tokens[0]
		if len(prices) == 2 {
			prices[0], prices[1] = prices[1], prices[0]
		} else {
			prices = nil
		}
	}
	yesMid := 0.50
	if len(prices) > 0 && prices[0] > 0 && prices[0] < 1 {
		yesMid = round4(prices[0])
	}
	noMid := round4(math.Max(0.01, math.Min(0.99, 1.0-yesMid)))
	if len(prices) > 1 && prices[1] > 0 && prices[1] < 1 {
		noMid = round4(prices[1])
	}
	bestBid := parseFloatAny(m.BestBid)
	bestAsk := parseFloatAny(m.BestAsk)
	if reversed {
		// The first outcome's quote is for NO. Use the YES book when fetched.
		bestBid, bestAsk = 0, 0
	}
	if bestBid <= 0 {
		bestBid = round4(math.Max(0.01, yesMid-0.01))
	}
	if bestAsk <= 0 {
		bestAsk = round4(math.Min(0.99, yesMid+0.01))
	}
	spreadPct := 0.0
	if bestAsk >= bestBid && yesMid > 0 {
		spreadPct = round2(((bestAsk - bestBid) / yesMid) * 100)
	}
	accepting := !m.Closed && m.Active
	if m.AcceptingOrders != nil {
		accepting = *m.AcceptingOrders
	}
	tick := parseFloatAny(m.OrderPriceMin)
	if tick <= 0 {
		tick = 0.01
	}
	minSz := parseFloatAny(m.OrderMinSize)
	if minSz <= 0 {
		minSz = 5
	}
	yesTok, noTok := "", ""
	if len(tokens) > 0 {
		yesTok = tokens[0]
	}
	if len(tokens) > 1 {
		noTok = tokens[1]
	}
	endISO := nonEmptyStr(m.EndDateISO, m.EndDate)
	mktURL := ""
	if strings.TrimSpace(m.Slug) != "" {
		mktURL = "https://polymarket.com/event/" + strings.TrimSpace(m.Slug)
	}
	liqUSD := parseFloatAny(m.LiquidityNum)
	if liqUSD <= 0 {
		liqUSD = parseFloatAny(m.Liquidity)
	}
	return MarketBook{
		Version:          m.Version,
		MarketID:         nonEmptyStr(m.ID, m.Slug),
		ConditionID:      strings.TrimSpace(m.ConditionID),
		Slug:             strings.TrimSpace(m.Slug),
		Question:         strings.TrimSpace(m.Question),
		RulesPrimary:     strings.TrimSpace(m.Description),
		ResolutionSource: strings.TrimSpace(m.ResolutionSource),
		EndDateISO:       endISO,
		AcceptingOrders:  accepting,
		Closed:           m.Closed,
		NegRisk:          m.NegRisk,
		UMAStatus:        strings.TrimSpace(m.UMAStatus),
		TickSize:         tick,
		MinOrderSize:     minSz,
		YesTokenID:       yesTok,
		NoTokenID:        noTok,
		YesBestBid:       bestBid,
		YesBestAsk:       bestAsk,
		YesMid:           yesMid,
		NoBestBid:        round4(math.Max(0.01, 1.0-bestAsk)),
		NoBestAsk:        round4(math.Min(0.99, 1.0-bestBid)),
		NoMid:            noMid,
		SpreadPct:        spreadPct,
		LiquidityUSD:     round2(liqUSD),
		Volume24hUSD:     round2(parseFloatAny(m.Volume24hr)),
		URL:              mktURL,
		FetchedAt:        now.Unix(),
	}
}

func fixtureMarketBook(marketID, slug string, now time.Time) MarketBook {
	key := strings.ToLower(nonEmptyStr(marketID, slug))
	endISO := now.Add(30 * 24 * time.Hour).Format(time.RFC3339)
	if strings.Contains(key, "dispute") || strings.Contains(key, "ambig") {
		return MarketBook{
			MarketID:         nonEmptyStr(marketID, "poly_disputed_fixture"),
			Slug:             nonEmptyStr(slug, "disputed-fixture"),
			Question:         "Will disputed fixture event occur at sole discretion?",
			RulesPrimary:     "This market resolves at the sole discretion of the market creator with an unspecified date.",
			ResolutionSource: "",
			EndDateISO:       endISO,
			AcceptingOrders:  true,
			Closed:           false,
			UMAStatus:        "disputed",
			TickSize:         0.01,
			MinOrderSize:     5,
			YesTokenID:       "1000000000000000000000000000000000000000000000000000000000000099",
			NoTokenID:        "1000000000000000000000000000000000000000000000000000000000000100",
			YesBestBid:       0.40,
			YesBestAsk:       0.52,
			YesMid:           0.46,
			NoBestBid:        0.48,
			NoBestAsk:        0.60,
			NoMid:            0.54,
			SpreadPct:        26.09,
			LiquidityUSD:     500,
			Volume24hUSD:     250,
			Fixture:          true,
			FetchedAt:        now.Unix(),
		}
	}
	if strings.Contains(key, "btc") || strings.Contains(key, "bitcoin") {
		return MarketBook{
			MarketID:         nonEmptyStr(marketID, "poly_btc_150k"),
			Slug:             nonEmptyStr(slug, "bitcoin-above-150k"),
			Question:         "Will Bitcoin trade above $150,000 before year end?",
			RulesPrimary:     "Resolves to YES if the Binance BTC/USDT 1-minute candle high equals or exceeds $150,000.00 prior to 23:59 UTC on the stated resolution date. Otherwise resolves to NO.",
			ResolutionSource: "https://www.binance.com/en/trade/BTC_USDT",
			EndDateISO:       endISO,
			AcceptingOrders:  true,
			Closed:           false,
			NegRisk:          false,
			TickSize:         0.01,
			MinOrderSize:     5,
			YesTokenID:       "21742633143463906290569050155826241533067272736897614950488156847949938836455",
			NoTokenID:        "48331043336612883890938759509493159234755048973500640148014422747788308965732",
			YesBestBid:       0.41,
			YesBestAsk:       0.43,
			YesMid:           0.42,
			NoBestBid:        0.57,
			NoBestAsk:        0.59,
			NoMid:            0.58,
			SpreadPct:        4.76,
			LiquidityUSD:     420000,
			Volume24hUSD:     1850000,
			URL:              "https://polymarket.com/event/bitcoin-above-150k",
			Fixture:          true,
			FetchedAt:        now.Unix(),
		}
	}
	return MarketBook{
		MarketID:         nonEmptyStr(marketID, "poly_fed_cut"),
		Slug:             nonEmptyStr(slug, "fed-cut-25bps-q3"),
		Question:         "Will the Federal Reserve cut interest rates by 25 bps at the next FOMC meeting?",
		RulesPrimary:     "Resolves to YES if the official Federal Reserve FOMC statement announces a 25 basis point reduction in the federal funds target range. Otherwise resolves to NO.",
		ResolutionSource: "https://www.federalreserve.gov/monetarypolicy/fomccalendars.htm",
		EndDateISO:       endISO,
		AcceptingOrders:  true,
		Closed:           false,
		NegRisk:          false,
		TickSize:         0.01,
		MinOrderSize:     5,
		YesTokenID:       "71321045679252212594626385532706912750332728571942532289631379312455583992563",
		NoTokenID:        "52114319501245915516055106046884209969926127482827954674443846427813813222426",
		YesBestBid:       0.61,
		YesBestAsk:       0.63,
		YesMid:           0.62,
		NoBestBid:        0.37,
		NoBestAsk:        0.39,
		NoMid:            0.38,
		YesBids: []BookLevel{
			{Price: 0.61, Size: 1850},
			{Price: 0.60, Size: 4200},
			{Price: 0.59, Size: 6400},
		},
		YesAsks: []BookLevel{
			{Price: 0.63, Size: 1620},
			{Price: 0.64, Size: 3900},
			{Price: 0.65, Size: 5100},
		},
		NoBids: []BookLevel{
			{Price: 0.37, Size: 1620},
			{Price: 0.36, Size: 3900},
			{Price: 0.35, Size: 5100},
		},
		NoAsks: []BookLevel{
			{Price: 0.39, Size: 1850},
			{Price: 0.40, Size: 4200},
			{Price: 0.41, Size: 6400},
		},
		SpreadPct:    3.23,
		LiquidityUSD: 610000,
		Volume24hUSD: 2400000,
		URL:          "https://polymarket.com/event/fed-cut-25bps-q3",
		Fixture:      true,
		FetchedAt:    now.Unix(),
	}
}

// ExchangeContractForNetwork returns the pinned Polygon Mainnet or Amoy CTF Exchange contract.
func ExchangeContractForNetwork(network string, negRisk bool) (uint64, string, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "", "polygon", "mainnet":
		if negRisk {
			return PolygonMainnetChainID, MainnetNegRiskCTFExchange, nil
		}
		return PolygonMainnetChainID, MainnetCTFExchange, nil
	case "amoy", "testnet":
		if negRisk {
			return PolygonAmoyChainID, AmoyNegRiskCTFExchange, nil
		}
		return PolygonAmoyChainID, AmoyCTFExchange, nil
	default:
		return 0, "", fmt.Errorf("unsupported polymarket network %q (want polygon or amoy)", network)
	}
}

// BuildOrderIntent constructs a canonical Polymarket CTF Exchange EIP-712 order intent, domain, and structHash.
func BuildOrderIntent(req OrderRequest, book MarketBook, makerAddr string, now time.Time) (venuecrypto.PolymarketOrderIntent, venuecrypto.EIP712Domain, [32]byte, float64, error) {
	outcome, side, err := orderSide(req)
	if err != nil {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, err
	}
	limitPx, tokenID, err := orderPrice(req, book, outcome, side)
	if err != nil {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, err
	}
	if strings.TrimSpace(tokenID) == "" {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, fmt.Errorf("missing CLOB tokenId for %s outcome", outcome)
	}

	chainID, contract, err := ExchangeContractForNetwork(req.Network, book.NegRisk)
	if err != nil {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, err
	}
	version := "1"
	if chainID == 137 {
		switch book.Version {
		case "v1":
			version = "2"
		case "v2":
			version = "3"
			contract = venuecrypto.PositionExchange
		default:
			if !book.Fixture {
				return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, errors.New("unsupported market protocol")
			}
			version = "2"
		}
	}
	canonContract, err := venuecrypto.ValidateEthereumAddress(contract)
	if err != nil {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, err
	}
	canonSigner, err := venuecrypto.ValidateEthereumAddress(makerAddr)
	if err != nil {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, err
	}
	sigType := req.SignatureType
	if sigType < 0 || sigType > 2 {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, fmt.Errorf("unsupported signatureType %d (want 0=EOA, 1=Proxy, 2=Safe)", sigType)
	}
	canonMaker := canonSigner
	if sigType == 1 || sigType == 2 {
		if strings.TrimSpace(req.FunderAddress) == "" {
			return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, errors.New("funderAddress is required for Polymarket Proxy/Safe signatureType 1 or 2")
		}
		canonMaker, err = venuecrypto.ValidateEthereumAddress(req.FunderAddress)
		if err != nil {
			return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, fmt.Errorf("invalid funderAddress: %w", err)
		}
	}

	// Polymarket USDC collateral and conditional outcome tokens both use 6 decimals.
	usdcAtoms := uint64(math.Round(req.NotionalUSD * 1e6))
	shareAtoms := uint64(math.Round(req.NotionalUSD / limitPx * 1e6))
	if chainID == 137 {
		usdcAtoms, shareAtoms, err = polygonAmounts(req.NotionalUSD, limitPx, book)
		if err != nil {
			return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, err
		}
	}
	if usdcAtoms == 0 || shareAtoms == 0 {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, errors.New("order size too small for 6-decimal precision")
	}
	var makerAmt, takerAmt uint64
	var sideInt uint8
	if side == "buy" {
		sideInt = 0
		makerAmt = usdcAtoms
		takerAmt = shareAtoms
	} else {
		sideInt = 1
		makerAmt = shareAtoms
		takerAmt = usdcAtoms
	}

	salt := randomUint64Salt()
	intent := venuecrypto.PolymarketOrderIntent{
		Network:       nonEmptyStr(strings.ToLower(req.Network), "polygon"),
		ChainID:       chainID,
		NegRisk:       book.NegRisk,
		Salt:          strconv.FormatUint(salt, 10),
		Maker:         canonMaker,
		Signer:        canonSigner,
		Taker:         ZeroAddress,
		TokenID:       tokenID,
		MakerAmount:   strconv.FormatUint(makerAmt, 10),
		TakerAmount:   strconv.FormatUint(takerAmt, 10),
		Expiration:    uint64(now.Add(15 * time.Minute).Unix()),
		Nonce:         0,
		FeeRateBps:    0,
		Side:          sideInt,
		SignatureType: uint8(sigType),
	}
	if chainID == 137 {
		intent.Expiration = 0
		intent.Timestamp = uint64(now.UnixMilli())
		if req.Builder != "" {
			if _, err := decodeBuilder(req.Builder, &intent.Builder); err != nil {
				return intent, venuecrypto.EIP712Domain{}, [32]byte{}, 0, err
			}
		}
	}
	domain := venuecrypto.EIP712Domain{
		Name: "Polymarket CTF Exchange", Version: version,
		ChainID:           big.NewInt(int64(chainID)),
		VerifyingContract: canonContract,
	}
	structHash, err := venuecrypto.PolymarketOrderStructHash(intent)
	if err != nil {
		return venuecrypto.PolymarketOrderIntent{}, venuecrypto.EIP712Domain{}, [32]byte{}, 0, err
	}
	return intent, domain, structHash, float64(shareAtoms) / 1e6, nil
}

// SubmitSignedOrder submits a locally EIP-712 signed order to Polymarket CLOB V2.
func (c *PolymarketClient) SubmitSignedOrder(ctx context.Context, intent venuecrypto.PolymarketOrderIntent, sigHex, builderCode string, l2Creds *L2Credentials) (string, error) {
	if c.fixtureMode {
		return "poly_ord_fixture_" + intent.Salt, nil
	}
	if l2Creds == nil {
		return "", ErrL2CredentialsRequired
	}
	sideStr := "BUY"
	if intent.Side == 1 {
		sideStr = "SELL"
	}
	orderBody := map[string]any{
		"order": map[string]any{
			"salt":          intent.Salt,
			"maker":         intent.Maker,
			"signer":        intent.Signer,
			"taker":         intent.Taker,
			"tokenId":       intent.TokenID,
			"makerAmount":   intent.MakerAmount,
			"takerAmount":   intent.TakerAmount,
			"expiration":    strconv.FormatUint(intent.Expiration, 10),
			"nonce":         strconv.FormatUint(intent.Nonce, 10),
			"feeRateBps":    strconv.FormatUint(intent.FeeRateBps, 10),
			"side":          sideStr,
			"signatureType": intent.SignatureType,
			"signature":     sigHex,
		},
		"owner":     strings.TrimSpace(l2Creds.APIKey),
		"orderType": "GTC",
	}
	if intent.ChainID == 137 {
		if _, err := venuecrypto.PolymarketOrderStructHash(intent); err != nil {
			return "", err
		}
		orderBody["order"] = map[string]any{"salt": json.Number(intent.Salt), "maker": intent.Maker, "signer": intent.Signer, "tokenId": intent.TokenID, "makerAmount": intent.MakerAmount, "takerAmount": intent.TakerAmount, "expiration": "0", "side": sideStr, "signatureType": intent.SignatureType, "timestamp": strconv.FormatUint(intent.Timestamp, 10), "metadata": fmt.Sprintf("0x%x", intent.Metadata), "builder": fmt.Sprintf("0x%x", intent.Builder), "signature": sigHex}
		orderBody["deferExec"] = false
	} else if strings.TrimSpace(builderCode) != "" {
		orderBody["builderCode"] = strings.TrimSpace(builderCode)
	}
	raw, _ := json.Marshal(orderBody)
	l2Headers, err := BuildL2AuthHeaders(*l2Creds, c.now().UTC().Unix(), http.MethodPost, "/order", raw)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.clobBase+"/order", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range l2Headers {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respRaw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("polymarket clob submit HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respRaw)))
	}
	var out struct {
		Success  *bool  `json:"success"`
		ErrorMsg string `json:"errorMsg"`
		OrderID  string `json:"orderID"`
		ID       string `json:"id"`
	}
	if json.Unmarshal(respRaw, &out) != nil || out.Success != nil && !*out.Success || out.ErrorMsg != "" || nonEmptyStr(out.OrderID, out.ID) == "" {
		return "", errors.New("CLOB did not acknowledge order")
	}
	return nonEmptyStr(out.OrderID, out.ID), nil
}

func randomUint64Salt() uint64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return uint64(time.Now().UnixNano())
	}
	// Keep within safe JS integer / positive int64 range while preserving high entropy.
	return binary.BigEndian.Uint64(b[:]) & ((1 << 52) - 1)
}

func parseStringSliceAny(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		raw := strings.TrimSpace(x)
		if raw == "" {
			return nil
		}
		var arr []string
		if json.Unmarshal([]byte(raw), &arr) == nil {
			return arr
		}
		return nil
	default:
		return nil
	}
}

func parseFloatSliceAny(v any) []float64 {
	strs := parseStringSliceAny(v)
	out := make([]float64, 0, len(strs))
	for _, s := range strs {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			out = append(out, f)
		}
	}
	return out
}

func parseFloatAny(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
