package lighter

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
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
	maxResponseBytes       = 4 << 20 // 4 MiB
	defaultMarketsFreshTTL = 5 * time.Minute
	defaultMarketsStaleTTL = 15 * time.Minute
	minForceRefreshAge     = 10 * time.Second
	maxSendTxBatchSize     = 50
)

// ControlledTransport is a Go-test-only HTTP RoundTripper for isolated Lighter simulation.
// Production clients always construct strict netguard-pinned HTTP clients via NewClient.
type ControlledTransport interface {
	http.RoundTripper
	ControlledFixture() bool
}

type marketRefreshCall struct {
	done chan struct{}
	snap MarketSnapshot
	err  error
}

// Client is a strict SSRF-safe Lighter L2 REST client with singleflight market catalog caching
// and monotonic per-(account, apiKey) nonce tracking.
type Client struct {
	network    string
	baseURL    string
	wsURL      string
	http       *http.Client
	controlled bool

	cacheMu    sync.RWMutex
	cachedSnap MarketSnapshot
	hasCache   bool
	cachedAt   time.Time
	freshTTL   time.Duration
	staleTTL   time.Duration
	swrRunning bool
	nowFn      func() time.Time

	sfMu   sync.Mutex
	sfCall *marketRefreshCall

	nonceMu sync.Mutex
	nonces  map[string]int64
}

func venueClient(timeout time.Duration, opts netguard.Options) *http.Client {
	return &http.Client{Timeout: timeout, Transport: netguard.NewSafeTransport(opts), CheckRedirect: netguard.RefuseRedirects}
}

// StreamClient uses the REST transport policy, with the handshake deadline
// owned by the WebSocket dial context rather than a lifetime request timeout.
func StreamClient() *http.Client {
	return venueClient(0, netguard.Options{DialTimeout: 8 * time.Second, TLSHandshakeTimeout: 8 * time.Second, MaxIdleConns: 4})
}

// NewClient creates a production SSRF-safe Lighter REST client pinned to Mainnet (304) or Testnet (300).
func NewClient(network string) (*Client, error) {
	netNorm := strings.ToLower(strings.TrimSpace(network))
	baseURL, err := venuecrypto.LighterBaseURL(netNorm)
	if err != nil {
		return nil, err
	}
	wsURL, err := venuecrypto.LighterWSURL(netNorm)
	if err != nil {
		return nil, err
	}
	return &Client{
		network:  netNorm,
		baseURL:  baseURL,
		wsURL:    wsURL,
		freshTTL: defaultMarketsFreshTTL,
		staleTTL: defaultMarketsStaleTTL,
		nowFn:    time.Now,
		nonces:   make(map[string]int64),
		http: venueClient(12*time.Second, netguard.Options{
			DialTimeout:           3 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 8 * time.Second,
			MaxIdleConns:          16,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       60 * time.Second,
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384},
			},
		}),
	}, nil
}

// NewControlledClient builds an isolated offline test client using a ControlledTransport.
func NewControlledClient(network string, rt ControlledTransport) (*Client, error) {
	if rt == nil || !rt.ControlledFixture() {
		return nil, errors.New("controlled Lighter client requires ControlledTransport fixture")
	}
	netNorm := strings.ToLower(strings.TrimSpace(network))
	baseURL, err := venuecrypto.LighterBaseURL(netNorm)
	if err != nil {
		return nil, err
	}
	wsURL, err := venuecrypto.LighterWSURL(netNorm)
	if err != nil {
		return nil, err
	}
	return &Client{
		network:    netNorm,
		baseURL:    baseURL,
		wsURL:      wsURL,
		controlled: true,
		freshTTL:   defaultMarketsFreshTTL,
		staleTTL:   defaultMarketsStaleTTL,
		nowFn:      time.Now,
		nonces:     make(map[string]int64),
		http: &http.Client{
			Transport:     rt,
			Timeout:       10 * time.Second,
			CheckRedirect: netguard.RefuseRedirects,
		},
	}, nil
}

func (c *Client) Network() string { return c.network }
func (c *Client) WSURL() string   { return c.wsURL }

func (c *Client) now() time.Time {
	if c != nil && c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *Client) getJSON(ctx context.Context, path string, params url.Values, authToken string, out any) error {
	endpoint := c.baseURL + path
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("Authorization", tok)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("lighter GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("lighter GET %s read: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("lighter %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var status struct {
		Code    int32  `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &status); err == nil && status.Code != 0 && status.Code != 200 {
		msg := strings.TrimSpace(status.Message)
		if msg == "" {
			msg = fmt.Sprintf("code %d", status.Code)
		}
		return fmt.Errorf("lighter %s error (%d): %s", path, status.Code, msg)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode lighter %s: %w", path, err)
	}
	return nil
}

func (c *Client) postFormJSON(ctx context.Context, path string, form url.Values, authToken string, out any) error {
	endpoint := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("Authorization", tok)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("lighter POST %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("lighter POST %s read: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("lighter %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var status struct {
		Code    int32  `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &status); err == nil && status.Code != 0 && status.Code != 200 {
		msg := strings.TrimSpace(status.Message)
		if msg == "" {
			msg = fmt.Sprintf("code %d", status.Code)
		}
		return fmt.Errorf("lighter %s error (%d): %s", path, status.Code, msg)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode lighter %s: %w", path, err)
		}
	}
	return nil
}

// FetchAccountLimits queries GET /api/v1/accountLimits for the account's live tier and fee ticks.
func (c *Client) FetchAccountLimits(ctx context.Context, accountIndex int64, authToken string) (AccountLimits, error) {
	if accountIndex <= 0 {
		return AccountLimits{}, errors.New("lighter account_index must be > 0")
	}
	params := url.Values{}
	params.Set("account_index", strconv.FormatInt(accountIndex, 10))
	var raw struct {
		UserTier            string `json:"user_tier"`
		UserTierName        string `json:"user_tier_name"`
		CurrentMakerFeeTick int32  `json:"current_maker_fee_tick"`
		CurrentTakerFeeTick int32  `json:"current_taker_fee_tick"`
		UserTierLastUpdate  int64  `json:"user_tier_last_update"`
	}
	if err := c.getJSON(ctx, "/api/v1/accountLimits", params, authToken, &raw); err != nil {
		return AccountLimits{}, err
	}
	tier := NormalizeLighterUserTier(raw.UserTier)
	if tier == "" {
		tier = NormalizeLighterUserTier(raw.UserTierName)
	}
	tierName := strings.TrimSpace(raw.UserTierName)
	if tierName == "" {
		tierName = tier
	}
	return AccountLimits{
		UserTier:            tier,
		UserTierName:        tierName,
		CurrentMakerFeeTick: raw.CurrentMakerFeeTick,
		CurrentTakerFeeTick: raw.CurrentTakerFeeTick,
		UserTierLastUpdate:  raw.UserTierLastUpdate,
	}, nil
}

// ChangeAccountTier calls POST /api/v1/changeAccountTier to switch between standard, plus, and advanced tiers.
func (c *Client) ChangeAccountTier(ctx context.Context, accountIndex int64, newTier string, authToken string) error {
	if accountIndex <= 0 {
		return errors.New("lighter account_index must be > 0")
	}
	norm := NormalizeLighterUserTier(newTier)
	if norm != "standard" && norm != "plus" && norm != "advanced" {
		return fmt.Errorf("unsupported Lighter account tier %q (expected standard, plus, or advanced)", newTier)
	}
	form := url.Values{}
	form.Set("account_index", strconv.FormatInt(accountIndex, 10))
	form.Set("new_tier", norm)
	return c.postFormJSON(ctx, "/api/v1/changeAccountTier", form, authToken, nil)
}

// FetchMarkets queries GET /api/v1/orderBookDetails (Perps + Spot) and indexes all active markets.
func (c *Client) FetchMarkets(ctx context.Context) (MarketSnapshot, error) {
	type rawDetail struct {
		Symbol                       string `json:"symbol"`
		MarketID                     int64  `json:"market_id"`
		MarketType                   string `json:"market_type"`
		Status                       string `json:"status"`
		TakerFee                     string `json:"taker_fee"`
		MakerFee                     string `json:"maker_fee"`
		MinBaseAmount                any    `json:"min_base_amount"`
		MinQuoteAmount               any    `json:"min_quote_amount"`
		SizeDecimals                 int    `json:"size_decimals"`
		PriceDecimals                int    `json:"price_decimals"`
		SupportedSizeDecimals        int    `json:"supported_size_decimals"`
		SupportedPriceDecimals       int    `json:"supported_price_decimals"`
		SupportedQuoteDecimals       int    `json:"supported_quote_decimals"`
		DefaultInitialMarginFraction uint16 `json:"default_initial_margin_fraction"`
		MinInitialMarginFraction     uint16 `json:"min_initial_margin_fraction"`
		MaintenanceMarginFraction    uint16 `json:"maintenance_margin_fraction"`
		MarkPrice                    any    `json:"mark_price"`
		IndexPrice                   any    `json:"index_price"`
		LastTradePrice               any    `json:"last_trade_price"`
		OpenInterestUSD              any    `json:"open_interest_usd"`
		DailyQuoteVolume             any    `json:"daily_quote_token_volume"`
		DailyPriceChange             any    `json:"daily_price_change"`
	}
	var resp struct {
		OrderBookDetails     []rawDetail `json:"order_book_details"`
		SpotOrderBookDetails []rawDetail `json:"spot_order_book_details"`
	}
	if err := c.getJSON(ctx, "/api/v1/orderBookDetails", nil, "", &resp); err != nil {
		return MarketSnapshot{}, err
	}
	allRaw := make([]rawDetail, 0, len(resp.OrderBookDetails)+len(resp.SpotOrderBookDetails))
	allRaw = append(allRaw, resp.OrderBookDetails...)
	for _, s := range resp.SpotOrderBookDetails {
		if strings.TrimSpace(s.MarketType) == "" {
			s.MarketType = "spot"
		}
		allRaw = append(allRaw, s)
	}
	snap := MarketSnapshot{
		Network:  c.network,
		Markets:  make([]MarketMeta, 0, len(allRaw)),
		bySymbol: make(map[string]MarketMeta, len(allRaw)*2),
		byID:     make(map[int64]MarketMeta, len(allRaw)),
	}
	for _, d := range allRaw {
		sym := strings.ToUpper(strings.TrimSpace(d.Symbol))
		if sym == "" {
			continue
		}
		sizeDec := d.SizeDecimals
		if sizeDec == 0 && d.SupportedSizeDecimals > 0 {
			sizeDec = d.SupportedSizeDecimals
		}
		priceDec := d.PriceDecimals
		if priceDec == 0 && d.SupportedPriceDecimals > 0 {
			priceDec = d.SupportedPriceDecimals
		}
		quoteDec := d.SupportedQuoteDecimals
		if quoteDec <= 0 {
			quoteDec = 6
		}
		mType := strings.ToLower(strings.TrimSpace(d.MarketType))
		if mType == "" {
			if strings.Contains(sym, "/") {
				mType = "spot"
			} else {
				mType = "perp"
			}
		}
		maxLev := uint32(1)
		if mType != "spot" {
			minIMF := d.MinInitialMarginFraction
			if minIMF == 0 {
				minIMF = d.DefaultInitialMarginFraction
			}
			if minIMF > 0 {
				lev := 10000 / uint32(minIMF)
				if lev < 1 {
					lev = 1
				}
				if lev > 50 {
					lev = 50
				}
				maxLev = lev
			} else {
				maxLev = 20
			}
		}
		mark := parseFlexibleFloat(d.MarkPrice)
		idxPx := parseFlexibleFloat(d.IndexPrice)
		lastPx := parseFlexibleFloat(d.LastTradePrice)
		if mark <= 0 {
			mark = lastPx
		}
		if mark <= 0 {
			mark = idxPx
		}
		m := MarketMeta{
			MarketID:                     d.MarketID,
			Symbol:                       sym,
			MarketType:                   mType,
			Status:                       strings.ToLower(strings.TrimSpace(d.Status)),
			SizeDecimals:                 sizeDec,
			PriceDecimals:                priceDec,
			QuoteDecimals:                quoteDec,
			MinBaseAmount:                parseFlexibleFloat(d.MinBaseAmount),
			MinQuoteAmount:               parseFlexibleFloat(d.MinQuoteAmount),
			DefaultInitialMarginFraction: d.DefaultInitialMarginFraction,
			MinInitialMarginFraction:     d.MinInitialMarginFraction,
			MaintenanceMarginFraction:    d.MaintenanceMarginFraction,
			MaxLeverage:                  maxLev,
			MarkPrice:                    mark,
			IndexPrice:                   idxPx,
			LastTradePrice:               lastPx,
			TakerFee:                     strings.TrimSpace(d.TakerFee),
			MakerFee:                     strings.TrimSpace(d.MakerFee),
			OpenInterestUSD:              parseFlexibleFloat(d.OpenInterestUSD),
			DailyQuoteVolume:             parseFlexibleFloat(d.DailyQuoteVolume),
			DailyPriceChangePct:          parseFlexibleFloat(d.DailyPriceChange),
		}
		snap.Markets = append(snap.Markets, m)
		snap.byID[m.MarketID] = m
		snap.bySymbol[sym] = m
		if !m.IsSpot() {
			snap.bySymbol[sym+"-USDC"] = m
			snap.bySymbol[sym+"-USD"] = m
		}
	}
	c.cacheMu.Lock()
	c.cachedSnap = snap
	c.hasCache = true
	c.cachedAt = c.now()
	c.cacheMu.Unlock()
	return snap, nil
}

// GetMarketsCached returns the RAM-cached MarketSnapshot (5m fresh, 15m SWR, singleflight cold fetch).
func (c *Client) GetMarketsCached(ctx context.Context) (MarketSnapshot, error) {
	now := c.now()
	c.cacheMu.RLock()
	if c.hasCache {
		age := now.Sub(c.cachedAt)
		if age < c.freshTTL {
			snap := c.cachedSnap
			c.cacheMu.RUnlock()
			return snap, nil
		}
		if age < c.staleTTL {
			snap := c.cachedSnap
			needSWR := !c.swrRunning
			c.cacheMu.RUnlock()
			if needSWR {
				c.triggerBackgroundRefresh()
			}
			return snap, nil
		}
	}
	c.cacheMu.RUnlock()
	return c.refreshMarketsSingleflight(ctx)
}

func (c *Client) triggerBackgroundRefresh() {
	c.cacheMu.Lock()
	if c.swrRunning {
		c.cacheMu.Unlock()
		return
	}
	c.swrRunning = true
	c.cacheMu.Unlock()
	go func() {
		defer func() {
			c.cacheMu.Lock()
			c.swrRunning = false
			c.cacheMu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = c.refreshMarketsSingleflight(bgCtx)
	}()
}

func (c *Client) refreshMarketsSingleflight(ctx context.Context) (MarketSnapshot, error) {
	c.sfMu.Lock()
	if c.sfCall != nil {
		call := c.sfCall
		c.sfMu.Unlock()
		select {
		case <-call.done:
			return call.snap, call.err
		case <-ctx.Done():
			return MarketSnapshot{}, ctx.Err()
		}
	}
	call := &marketRefreshCall{done: make(chan struct{})}
	c.sfCall = call
	c.sfMu.Unlock()

	go func() {
		fetchCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		snap, err := c.FetchMarkets(fetchCtx)
		call.snap = snap
		call.err = err
		close(call.done)
		c.sfMu.Lock()
		if c.sfCall == call {
			c.sfCall = nil
		}
		c.sfMu.Unlock()
	}()

	select {
	case <-call.done:
		return call.snap, call.err
	case <-ctx.Done():
		return MarketSnapshot{}, ctx.Err()
	}
}

// ResolveMarket resolves a symbol to its Lighter MarketMeta, self-healing on a single cache miss.
func (c *Client) ResolveMarket(ctx context.Context, symbol string) (MarketMeta, error) {
	snap, err := c.GetMarketsCached(ctx)
	if err != nil {
		return MarketMeta{}, err
	}
	if m, ok := snap.FindBySymbol(symbol); ok {
		return m, nil
	}
	// Self-heal once if cache is older than minForceRefreshAge (e.g., new listing).
	c.cacheMu.RLock()
	tooRecent := c.hasCache && c.now().Sub(c.cachedAt) < minForceRefreshAge
	c.cacheMu.RUnlock()
	if !tooRecent {
		if fresh, fErr := c.refreshMarketsSingleflight(ctx); fErr == nil {
			if m, ok := fresh.FindBySymbol(symbol); ok {
				return m, nil
			}
		}
	}
	return MarketMeta{}, fmt.Errorf("Lighter market %q not found on %s", strings.TrimSpace(symbol), c.network)
}

// ResolveMarketByID resolves a numeric Lighter market_id to its MarketMeta.
func (c *Client) ResolveMarketByID(ctx context.Context, marketID int64) (MarketMeta, error) {
	snap, err := c.GetMarketsCached(ctx)
	if err != nil {
		return MarketMeta{}, err
	}
	if m, ok := snap.FindByID(marketID); ok {
		return m, nil
	}
	c.cacheMu.RLock()
	tooRecent := c.hasCache && c.now().Sub(c.cachedAt) < minForceRefreshAge
	c.cacheMu.RUnlock()
	if !tooRecent {
		if fresh, fErr := c.refreshMarketsSingleflight(ctx); fErr == nil {
			if m, ok := fresh.FindByID(marketID); ok {
				return m, nil
			}
		}
	}
	return MarketMeta{}, fmt.Errorf("Lighter market_id %d not found on %s", marketID, c.network)
}

// FetchNextNonce queries GET /api/v1/nextNonce for (accountIndex, apiKeyIndex).
func (c *Client) FetchNextNonce(ctx context.Context, accountIndex int64, apiKeyIndex uint8) (int64, error) {
	q := url.Values{}
	q.Set("account_index", strconv.FormatInt(accountIndex, 10))
	q.Set("api_key_index", strconv.Itoa(int(apiKeyIndex)))
	var resp struct {
		Nonce int64 `json:"nonce"`
	}
	if err := c.getJSON(ctx, "/api/v1/nextNonce", q, "", &resp); err != nil {
		return 0, err
	}
	return resp.Nonce, nil
}

func nonceKey(accountIndex int64, apiKeyIndex uint8) string {
	return strconv.FormatInt(accountIndex, 10) + ":" + strconv.Itoa(int(apiKeyIndex))
}

// AllocateNonce returns the next monotonic nonce for (accountIndex, apiKeyIndex), fetching from
// /api/v1/nextNonce on first use or after ResetNonce.
func (c *Client) AllocateNonce(ctx context.Context, accountIndex int64, apiKeyIndex uint8) (int64, error) {
	key := nonceKey(accountIndex, apiKeyIndex)
	c.nonceMu.Lock()
	cur, ok := c.nonces[key]
	if ok && cur >= 0 {
		c.nonces[key] = cur + 1
		c.nonceMu.Unlock()
		return cur, nil
	}
	c.nonceMu.Unlock()

	fresh, err := c.FetchNextNonce(ctx, accountIndex, apiKeyIndex)
	if err != nil {
		return 0, err
	}
	c.nonceMu.Lock()
	if existing, exists := c.nonces[key]; exists && existing > fresh {
		fresh = existing
	}
	c.nonces[key] = fresh + 1
	c.nonceMu.Unlock()
	return fresh, nil
}

// AllocateNonceRange reserves count consecutive nonces for atomic batch or multi-leg submission.
func (c *Client) AllocateNonceRange(ctx context.Context, accountIndex int64, apiKeyIndex uint8, count int) (int64, error) {
	if count <= 0 {
		return 0, errors.New("nonce range count must be positive")
	}
	key := nonceKey(accountIndex, apiKeyIndex)
	c.nonceMu.Lock()
	cur, ok := c.nonces[key]
	if ok && cur >= 0 {
		c.nonces[key] = cur + int64(count)
		c.nonceMu.Unlock()
		return cur, nil
	}
	c.nonceMu.Unlock()

	fresh, err := c.FetchNextNonce(ctx, accountIndex, apiKeyIndex)
	if err != nil {
		return 0, err
	}
	c.nonceMu.Lock()
	if existing, exists := c.nonces[key]; exists && existing > fresh {
		fresh = existing
	}
	c.nonces[key] = fresh + int64(count)
	c.nonceMu.Unlock()
	return fresh, nil
}

// PeekSyncedNonce refreshes from /api/v1/nextNonce and returns the current server nonce without advancing.
func (c *Client) PeekSyncedNonce(ctx context.Context, accountIndex int64, apiKeyIndex uint8) (int64, error) {
	fresh, err := c.FetchNextNonce(ctx, accountIndex, apiKeyIndex)
	if err != nil {
		return 0, err
	}
	key := nonceKey(accountIndex, apiKeyIndex)
	c.nonceMu.Lock()
	c.nonces[key] = fresh
	c.nonceMu.Unlock()
	return fresh, nil
}

// RecordSubmittedNonce advances the cached local nonce past submittedNonce after a confirmed sendTx.
func (c *Client) RecordSubmittedNonce(accountIndex int64, apiKeyIndex uint8, submittedNonce int64) {
	key := nonceKey(accountIndex, apiKeyIndex)
	c.nonceMu.Lock()
	if cur, ok := c.nonces[key]; !ok || cur <= submittedNonce {
		c.nonces[key] = submittedNonce + 1
	}
	c.nonceMu.Unlock()
}

// ResetNonce forces the next AllocateNonce call to re-sync from Lighter's /api/v1/nextNonce.
func (c *Client) ResetNonce(accountIndex int64, apiKeyIndex uint8) {
	key := nonceKey(accountIndex, apiKeyIndex)
	c.nonceMu.Lock()
	delete(c.nonces, key)
	c.nonceMu.Unlock()
}

// FetchAccountState queries GET /api/v1/account?by=index&value=<accountIndex>.
func (c *Client) FetchAccountState(ctx context.Context, accountIndex int64) (AccountState, error) {
	if accountIndex <= 0 {
		return AccountState{}, errors.New("lighter accountIndex must be positive")
	}
	q := url.Values{}
	q.Set("by", "index")
	q.Set("value", strconv.FormatInt(accountIndex, 10))
	var resp struct {
		Accounts []struct {
			Index                  int64  `json:"index"`
			AccountIndex           int64  `json:"account_index"`
			L1Address              string `json:"l1_address"`
			Collateral             any    `json:"collateral"`
			AvailableBalance       any    `json:"available_balance"`
			TotalAssetValue        any    `json:"total_asset_value"`
			CrossAssetValue        any    `json:"cross_asset_value"`
			CrossInitialMarginReq  any    `json:"cross_initial_margin_requirement"`
			CrossMaintenanceMargin any    `json:"cross_maintenance_margin_requirement"`
			TotalOrderCount        int    `json:"total_order_count"`
			PendingOrderCount      int    `json:"pending_order_count"`
			CancelAllTime          int64  `json:"cancel_all_time"`
			Positions              []struct {
				MarketID               int64  `json:"market_id"`
				Symbol                 string `json:"symbol"`
				Sign                   int    `json:"sign"`
				Position               any    `json:"position"`
				AvgEntryPrice          any    `json:"avg_entry_price"`
				PositionValue          any    `json:"position_value"`
				UnrealizedPnL          any    `json:"unrealized_pnl"`
				RealizedPnL            any    `json:"realized_pnl"`
				LiquidationPrice       any    `json:"liquidation_price"`
				InitialMarginFraction  any    `json:"initial_margin_fraction"`
				MarginMode             int    `json:"margin_mode"`
				AllocatedMargin        any    `json:"allocated_margin"`
				TotalFundingPaidOut    any    `json:"total_funding_paid_out"`
				OpenOrderCount         int    `json:"open_order_count"`
				PendingOrderCount      int    `json:"pending_order_count"`
				PositionTiedOrderCount int    `json:"position_tied_order_count"`
			} `json:"positions"`
			Assets []struct {
				Symbol        string `json:"symbol"`
				AssetID       int    `json:"asset_id"`
				Balance       any    `json:"balance"`
				LockedBalance any    `json:"locked_balance"`
				MarginMode    string `json:"margin_mode"`
				MarginBalance any    `json:"margin_balance"`
			} `json:"assets"`
		} `json:"accounts"`
	}
	if err := c.getJSON(ctx, "/api/v1/account", q, "", &resp); err != nil {
		return AccountState{}, err
	}
	if len(resp.Accounts) == 0 {
		return AccountState{}, fmt.Errorf("lighter account #%d not found on %s", accountIndex, c.network)
	}
	a := resp.Accounts[0]
	idx := a.Index
	if idx == 0 {
		idx = a.AccountIndex
	}
	if len(resp.Accounts) != 1 || idx != accountIndex || a.AccountIndex != 0 && a.AccountIndex != accountIndex {
		return AccountState{}, errors.New("Lighter account response identity mismatch")
	}
	state := AccountState{
		Index:                  idx,
		L1Address:              strings.TrimSpace(a.L1Address),
		Collateral:             parseFlexibleFloat(a.Collateral),
		AvailableBalance:       parseFlexibleFloat(a.AvailableBalance),
		TotalAssetValue:        parseFlexibleFloat(a.TotalAssetValue),
		CrossAssetValue:        parseFlexibleFloat(a.CrossAssetValue),
		CrossInitialMarginReq:  parseFlexibleFloat(a.CrossInitialMarginReq),
		CrossMaintenanceMargin: parseFlexibleFloat(a.CrossMaintenanceMargin),
		TotalOrderCount:        a.TotalOrderCount,
		PendingOrderCount:      a.PendingOrderCount,
		CancelAllTime:          a.CancelAllTime,
		Positions:              make([]AccountPosition, 0, len(a.Positions)),
		Assets:                 make([]AccountAsset, 0, len(a.Assets)),
	}
	if state.TotalAssetValue == 0 && state.Collateral > 0 {
		state.TotalAssetValue = state.Collateral
	}
	snap, _ := c.GetMarketsCached(ctx)
	for _, p := range a.Positions {
		qty := math.Abs(parseFlexibleFloat(p.Position))
		if qty == 0 {
			continue
		}
		sign := p.Sign
		if sign == 0 {
			if parseFlexibleFloat(p.Position) < 0 {
				sign = -1
			} else {
				sign = 1
			}
		}
		sym := strings.ToUpper(strings.TrimSpace(p.Symbol))
		if sym == "" {
			if meta, ok := snap.FindByID(p.MarketID); ok {
				sym = meta.Symbol
			} else {
				sym = fmt.Sprintf("MARKET_%d", p.MarketID)
			}
		}
		state.Positions = append(state.Positions, AccountPosition{
			MarketID:               p.MarketID,
			Symbol:                 sym,
			Sign:                   sign,
			Position:               qty,
			AvgEntryPrice:          parseFlexibleFloat(p.AvgEntryPrice),
			PositionValue:          math.Abs(parseFlexibleFloat(p.PositionValue)),
			UnrealizedPnL:          parseFlexibleFloat(p.UnrealizedPnL),
			RealizedPnL:            parseFlexibleFloat(p.RealizedPnL),
			LiquidationPrice:       parseFlexibleFloat(p.LiquidationPrice),
			InitialMarginFraction:  parseFlexibleFloat(p.InitialMarginFraction),
			MarginMode:             p.MarginMode,
			AllocatedMargin:        parseFlexibleFloat(p.AllocatedMargin),
			TotalFundingPaidOut:    parseFlexibleFloat(p.TotalFundingPaidOut),
			OpenOrderCount:         p.OpenOrderCount,
			PendingOrderCount:      p.PendingOrderCount,
			PositionTiedOrderCount: p.PositionTiedOrderCount,
		})
	}
	for _, as := range a.Assets {
		state.Assets = append(state.Assets, AccountAsset{
			Symbol:        strings.ToUpper(strings.TrimSpace(as.Symbol)),
			AssetID:       as.AssetID,
			Balance:       parseFlexibleFloat(as.Balance),
			LockedBalance: parseFlexibleFloat(as.LockedBalance),
			MarginMode:    strings.TrimSpace(as.MarginMode),
			MarginBalance: parseFlexibleFloat(as.MarginBalance),
		})
	}
	return state, nil
}

// FetchActiveOrders queries GET /api/v1/accountActiveOrders with an authenticated token.
// When marketID < 0, queries all markets (and falls back to querying active markets if the server requires market_id).
func (c *Client) FetchActiveOrders(ctx context.Context, accountIndex int64, marketID int64, authToken string) ([]ActiveOrder, error) {
	if accountIndex <= 0 {
		return nil, errors.New("lighter accountIndex must be positive")
	}
	if strings.TrimSpace(authToken) == "" {
		return nil, errors.New("lighter auth token required for accountActiveOrders")
	}
	snap, _ := c.GetMarketsCached(ctx)
	fetchOne := func(mid int64) ([]ActiveOrder, error) {
		q := url.Values{}
		q.Set("account_index", strconv.FormatInt(accountIndex, 10))
		if mid >= 0 {
			q.Set("market_id", strconv.FormatInt(mid, 10))
		}
		var resp struct {
			Orders []rawLighterOrder `json:"orders"`
		}
		if err := c.getJSON(ctx, "/api/v1/accountActiveOrders", q, authToken, &resp); err != nil {
			return nil, err
		}
		out := make([]ActiveOrder, 0, len(resp.Orders))
		for _, ro := range resp.Orders {
			out = append(out, decodeRawOrder(ro, snap))
		}
		return out, nil
	}

	orders, err := fetchOne(marketID)
	if err == nil {
		return orders, nil
	}
	if marketID >= 0 || !strings.Contains(strings.ToLower(err.Error()), "market_id") {
		return nil, err
	}
	// Server required explicit market_id: gather candidate markets from account positions + top catalog markets (bounded).
	seenMarkets := make(map[int64]bool)
	marketIDs := make([]int64, 0, 12)
	acctState, aErr := c.FetchAccountState(ctx, accountIndex)
	if aErr != nil {
		return nil, aErr
	}
	for _, p := range acctState.Positions {
		if p.OpenOrderCount > 0 || p.PendingOrderCount > 0 || p.Position > 0 {
			if !seenMarkets[p.MarketID] {
				seenMarkets[p.MarketID] = true
				marketIDs = append(marketIDs, p.MarketID)
			}
		}
	}
	if acctState.TotalOrderCount == 0 && acctState.PendingOrderCount == 0 && len(marketIDs) == 0 {
		return []ActiveOrder{}, nil
	}
	if len(marketIDs) == 0 {
		for _, m := range snap.Markets {
			if len(marketIDs) >= 8 {
				break
			}
			if !seenMarkets[m.MarketID] {
				seenMarkets[m.MarketID] = true
				marketIDs = append(marketIDs, m.MarketID)
			}
		}
	}
	merged := make([]ActiveOrder, 0, 16)
	seenOrd := make(map[[2]int64]bool)
	for _, mid := range marketIDs {
		sub, sErr := fetchOne(mid)
		if sErr != nil {
			return nil, sErr
		}
		for _, o := range sub {
			key := [2]int64{o.MarketID, o.OrderIndex}
			if !seenOrd[key] {
				seenOrd[key] = true
				merged = append(merged, o)
			}
		}
	}
	if len(merged) < acctState.TotalOrderCount || len(merged) < acctState.PendingOrderCount {
		return nil, errors.New("incomplete Lighter active order snapshot")
	}
	return merged, nil
}

// FetchInactiveOrders queries GET /api/v1/accountInactiveOrders for historical filled/cancelled/expired orders.
func (c *Client) FetchInactiveOrders(ctx context.Context, accountIndex int64, authToken string, limit int) ([]ActiveOrder, error) {
	if accountIndex <= 0 {
		return nil, errors.New("lighter accountIndex must be positive")
	}
	if strings.TrimSpace(authToken) == "" {
		return nil, errors.New("lighter auth token required for accountInactiveOrders")
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	snap, _ := c.GetMarketsCached(ctx)
	q := url.Values{}
	q.Set("account_index", strconv.FormatInt(accountIndex, 10))
	q.Set("limit", strconv.Itoa(limit))
	var resp struct {
		Orders []rawLighterOrder `json:"orders"`
	}
	if err := c.getJSON(ctx, "/api/v1/accountInactiveOrders", q, authToken, &resp); err != nil {
		return nil, err
	}
	out := make([]ActiveOrder, 0, len(resp.Orders))
	for _, ro := range resp.Orders {
		out = append(out, decodeRawOrder(ro, snap))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs > out[j].CreatedAtMs
		}
		return out[i].OrderIndex > out[j].OrderIndex
	})
	return out, nil
}

// FetchAccountTrades queries paginated GET /api/v1/trades for accountIndex (up to maxTrades, max 100/page).
func (c *Client) FetchAccountTrades(ctx context.Context, accountIndex int64, authToken string, maxTrades int) ([]AccountTrade, error) {
	if accountIndex <= 0 {
		return nil, errors.New("lighter accountIndex must be positive")
	}
	if maxTrades <= 0 {
		maxTrades = 100
	}
	if maxTrades > 1000 {
		maxTrades = 1000
	}
	snap, _ := c.GetMarketsCached(ctx)
	out := make([]AccountTrade, 0, min(maxTrades, 200))
	seen := make(map[int64]bool)
	cursor := ""
	for pages := 0; pages < 10 && len(out) < maxTrades; pages++ {
		pageLimit := maxTrades - len(out)
		if pageLimit > 100 {
			pageLimit = 100
		}
		q := url.Values{}
		q.Set("account_index", strconv.FormatInt(accountIndex, 10))
		q.Set("sort_by", "timestamp")
		q.Set("sort_dir", "desc")
		q.Set("limit", strconv.Itoa(pageLimit))
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var resp struct {
			NextCursor string            `json:"next_cursor"`
			Trades     []rawLighterTrade `json:"trades"`
		}
		if err := c.getJSON(ctx, "/api/v1/trades", q, authToken, &resp); err != nil {
			if pages > 0 {
				break
			}
			return nil, err
		}
		if len(resp.Trades) == 0 {
			break
		}
		added := 0
		for _, rt := range resp.Trades {
			t := decodeRawTrade(rt, snap)
			if t.TradeID > 0 && seen[t.TradeID] {
				continue
			}
			if t.TradeID > 0 {
				seen[t.TradeID] = true
			}
			out = append(out, t)
			added++
		}
		if added == 0 || strings.TrimSpace(resp.NextCursor) == "" || resp.NextCursor == cursor {
			break
		}
		cursor = strings.TrimSpace(resp.NextCursor)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TimestampMs != out[j].TimestampMs {
			return out[i].TimestampMs > out[j].TimestampMs
		}
		return out[i].TradeID > out[j].TradeID
	})
	return out, nil
}

// FetchPositionFunding queries GET /api/v1/positionFunding for accountIndex.
func (c *Client) FetchPositionFunding(ctx context.Context, accountIndex int64, authToken string, limit int) ([]PositionFunding, error) {
	if accountIndex <= 0 {
		return nil, errors.New("lighter accountIndex must be positive")
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	q := url.Values{}
	q.Set("account_index", strconv.FormatInt(accountIndex, 10))
	q.Set("limit", strconv.Itoa(limit))
	var resp struct {
		PositionFundings []struct {
			FundingID    int64  `json:"funding_id"`
			MarketID     int64  `json:"market_id"`
			Timestamp    int64  `json:"timestamp"`
			Change       any    `json:"change"`
			Rate         any    `json:"rate"`
			PositionSize any    `json:"position_size"`
			PositionSide string `json:"position_side"`
		} `json:"position_fundings"`
	}
	if err := c.getJSON(ctx, "/api/v1/positionFunding", q, authToken, &resp); err != nil {
		return nil, err
	}
	snap, _ := c.GetMarketsCached(ctx)
	out := make([]PositionFunding, 0, len(resp.PositionFundings))
	for _, f := range resp.PositionFundings {
		sym := fmt.Sprintf("MARKET_%d", f.MarketID)
		if meta, ok := snap.FindByID(f.MarketID); ok {
			sym = meta.Symbol
		}
		ts := f.Timestamp
		if ts > 1_000_000_000_000 {
			ts = ts / 1000
		}
		out = append(out, PositionFunding{
			FundingID:    f.FundingID,
			MarketID:     f.MarketID,
			Symbol:       sym,
			TimestampSec: ts,
			ChangeUSD:    parseFlexibleFloat(f.Change),
			Rate:         fmt.Sprintf("%v", f.Rate),
			PositionSize: fmt.Sprintf("%v", f.PositionSize),
			PositionSide: strings.ToLower(strings.TrimSpace(f.PositionSide)),
		})
	}
	return out, nil
}

// FetchAccountPnL queries GET /api/v1/pnl for equity/PnL history charts.
func (c *Client) FetchAccountPnL(ctx context.Context, accountIndex int64, authToken, resolution string, startSec, endSec int64, countBack int) ([]PnLPoint, error) {
	if accountIndex <= 0 {
		return nil, errors.New("lighter accountIndex must be positive")
	}
	if strings.TrimSpace(resolution) == "" {
		resolution = "1d"
	}
	if countBack <= 0 || countBack > 365 {
		countBack = 30
	}
	nowSec := c.now().Unix()
	if endSec <= 0 {
		endSec = nowSec
	}
	if startSec <= 0 {
		startSec = endSec - 30*86400
	}
	q := url.Values{}
	q.Set("by", "index")
	q.Set("value", strconv.FormatInt(accountIndex, 10))
	q.Set("resolution", resolution)
	q.Set("start_timestamp", strconv.FormatInt(startSec, 10))
	q.Set("end_timestamp", strconv.FormatInt(endSec, 10))
	q.Set("count_back", strconv.Itoa(countBack))
	var resp struct {
		PnL []struct {
			Timestamp int64 `json:"timestamp"`
			TradePnL  any   `json:"trade_pnl"`
			Inflow    any   `json:"inflow"`
			Outflow   any   `json:"outflow"`
			PoolPnL   any   `json:"pool_pnl"`
		} `json:"pnl"`
	}
	if err := c.getJSON(ctx, "/api/v1/pnl", q, authToken, &resp); err != nil {
		return nil, err
	}
	out := make([]PnLPoint, 0, len(resp.PnL))
	for _, pt := range resp.PnL {
		tradePnL := parseFlexibleFloat(pt.TradePnL)
		inflow := parseFlexibleFloat(pt.Inflow)
		outflow := parseFlexibleFloat(pt.Outflow)
		poolPnL := parseFlexibleFloat(pt.PoolPnL)
		out = append(out, PnLPoint{
			TimestampSec: pt.Timestamp,
			TradePnL:     tradePnL,
			Inflow:       inflow,
			Outflow:      outflow,
			PoolPnL:      poolPnL,
			TotalEquity:  inflow - outflow + tradePnL + poolPnL,
		})
	}
	return out, nil
}

// SendTx broadcasts a single signed Lighter L2 transaction via POST /api/v1/sendTx.
func (c *Client) SendTx(ctx context.Context, txType uint8, txInfoJSON string, priceProtection bool) (SendTxResult, error) {
	if strings.TrimSpace(txInfoJSON) == "" {
		return SendTxResult{}, errors.New("lighter tx_info JSON is required")
	}
	form := url.Values{}
	form.Set("tx_type", strconv.Itoa(int(txType)))
	form.Set("tx_info", txInfoJSON)
	if priceProtection {
		form.Set("price_protection", "true")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/sendTx", strings.NewReader(form.Encode()))
	if err != nil {
		return SendTxResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return SendTxResult{}, fmt.Errorf("lighter sendTx: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return SendTxResult{}, fmt.Errorf("lighter sendTx read: %w", err)
	}
	var parsed struct {
		Code                 int32  `json:"code"`
		Message              string `json:"message"`
		TxHash               string `json:"tx_hash"`
		PredictedExecutionMs int64  `json:"predicted_execution_time_ms"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return SendTxResult{}, fmt.Errorf("invalid Lighter transaction response: %w", err)
	}
	if resp.StatusCode != http.StatusOK || (parsed.Code != 0 && parsed.Code != 200) {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return SendTxResult{Code: parsed.Code, Message: msg}, fmt.Errorf("lighter sendTx rejected (HTTP %d, code %d): %s", resp.StatusCode, parsed.Code, msg)
	}
	return SendTxResult{
		Code:                 parsed.Code,
		Message:              strings.TrimSpace(parsed.Message),
		TxHash:               strings.TrimSpace(parsed.TxHash),
		PredictedExecutionMs: parsed.PredictedExecutionMs,
	}, nil
}

// SendTxBatch broadcasts up to 50 signed Lighter L2 transactions atomically via POST /api/v1/sendTxBatch.
func (c *Client) SendTxBatch(ctx context.Context, txTypes []uint8, txInfos []string) (SendTxBatchResult, error) {
	if len(txTypes) == 0 || len(txTypes) != len(txInfos) {
		return SendTxBatchResult{}, errors.New("lighter sendTxBatch requires equal non-empty txTypes and txInfos")
	}
	if len(txTypes) > maxSendTxBatchSize {
		return SendTxBatchResult{}, fmt.Errorf("lighter sendTxBatch supports at most %d transactions", maxSendTxBatchSize)
	}
	typesInts := make([]int, len(txTypes))
	for i, tt := range txTypes {
		typesInts[i] = int(tt)
	}
	typesJSON, err := json.Marshal(typesInts)
	if err != nil {
		return SendTxBatchResult{}, err
	}
	infosJSON, err := json.Marshal(txInfos)
	if err != nil {
		return SendTxBatchResult{}, err
	}
	form := url.Values{}
	form.Set("tx_types", string(typesJSON))
	form.Set("tx_infos", string(infosJSON))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/sendTxBatch", strings.NewReader(form.Encode()))
	if err != nil {
		return SendTxBatchResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return SendTxBatchResult{}, fmt.Errorf("lighter sendTxBatch: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return SendTxBatchResult{}, fmt.Errorf("lighter sendTxBatch read: %w", err)
	}
	var parsed struct {
		Code                 int32    `json:"code"`
		Message              string   `json:"message"`
		TxHash               []string `json:"tx_hash"`
		TxHashes             []string `json:"tx_hashes"`
		PredictedExecutionMs int64    `json:"predicted_execution_time_ms"`
	}
	_ = json.Unmarshal(body, &parsed)
	if resp.StatusCode != http.StatusOK || (parsed.Code != 0 && parsed.Code != 200) {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return SendTxBatchResult{Code: parsed.Code, Message: msg}, fmt.Errorf("lighter sendTxBatch rejected (HTTP %d, code %d): %s", resp.StatusCode, parsed.Code, msg)
	}
	hashes := parsed.TxHash
	if len(hashes) == 0 {
		hashes = parsed.TxHashes
	}
	return SendTxBatchResult{
		Code:                 parsed.Code,
		Message:              strings.TrimSpace(parsed.Message),
		TxHashes:             hashes,
		PredictedExecutionMs: parsed.PredictedExecutionMs,
	}, nil
}

// IsInvalidNonceError reports whether a Lighter sendTx error indicates a stale/invalid nonce (code 21104).
func IsInvalidNonceError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "21104") || strings.Contains(low, "invalid nonce")
}

// --- Shared Order & Trade Wire Decoders ---

type rawLighterOrder struct {
	OrderIndex          int64  `json:"order_index"`
	ClientOrderIndex    int64  `json:"client_order_index"`
	OrderID             string `json:"order_id"`
	MarketIndex         int64  `json:"market_index"`
	MarketID            int64  `json:"market_id"`
	IsAsk               bool   `json:"is_ask"`
	Type                string `json:"type"`
	TimeInForce         string `json:"time_in_force"`
	ReduceOnly          bool   `json:"reduce_only"`
	Price               any    `json:"price"`
	TriggerPrice        any    `json:"trigger_price"`
	InitialBaseAmount   any    `json:"initial_base_amount"`
	RemainingBaseAmount any    `json:"remaining_base_amount"`
	FilledBaseAmount    any    `json:"filled_base_amount"`
	Status              string `json:"status"`
	CreatedAt           int64  `json:"created_at"`
	UpdatedAt           int64  `json:"updated_at"`
	Timestamp           int64  `json:"timestamp"`
	OrderExpiry         int64  `json:"order_expiry"`
}

func decodeRawOrder(ro rawLighterOrder, snap MarketSnapshot) ActiveOrder {
	mid := ro.MarketIndex
	if mid == 0 && ro.MarketID > 0 {
		mid = ro.MarketID
	}
	sym := fmt.Sprintf("MARKET_%d", mid)
	if meta, ok := snap.FindByID(mid); ok {
		sym = meta.Symbol
	}
	oid := strings.TrimSpace(ro.OrderID)
	if oid == "" && ro.OrderIndex > 0 {
		oid = strconv.FormatInt(ro.OrderIndex, 10)
	}
	created := ro.CreatedAt
	if created == 0 {
		created = ro.Timestamp
	}
	if created > 0 && created < 1_000_000_000_000 {
		created *= 1000
	}
	updated := ro.UpdatedAt
	if updated > 0 && updated < 1_000_000_000_000 {
		updated *= 1000
	}
	initSz := parseFlexibleFloat(ro.InitialBaseAmount)
	remSz := parseFlexibleFloat(ro.RemainingBaseAmount)
	filledSz := parseFlexibleFloat(ro.FilledBaseAmount)
	status := strings.ToLower(strings.TrimSpace(ro.Status))
	// A cancellation can clear the remainder without executing any quantity.
	if ro.FilledBaseAmount == nil && ro.RemainingBaseAmount != nil && initSz > remSz && remSz >= 0 &&
		(status == "filled" || status == "partially-filled" || status == "partially_filled") {
		filledSz = initSz - remSz
	}
	return ActiveOrder{
		OrderIndex:          ro.OrderIndex,
		ClientOrderIndex:    ro.ClientOrderIndex,
		OrderID:             oid,
		MarketID:            mid,
		Symbol:              sym,
		IsAsk:               ro.IsAsk,
		OrderType:           strings.ToLower(strings.TrimSpace(ro.Type)),
		TimeInForce:         strings.ToLower(strings.TrimSpace(ro.TimeInForce)),
		ReduceOnly:          ro.ReduceOnly,
		Price:               parseFlexibleFloat(ro.Price),
		TriggerPrice:        parseFlexibleFloat(ro.TriggerPrice),
		InitialBaseAmount:   initSz,
		RemainingBaseAmount: remSz,
		FilledBaseAmount:    filledSz,
		Status:              status,
		CreatedAtMs:         created,
		UpdatedAtMs:         updated,
		OrderExpiryMs:       ro.OrderExpiry,
	}
}

type rawLighterTrade struct {
	BidAccountPnL json.Number `json:"bid_account_pnl"`
	AskAccountPnL json.Number `json:"ask_account_pnl"`
	TradeID       int64       `json:"trade_id"`
	TxHash        string      `json:"tx_hash"`
	MarketID      int64       `json:"market_id"`
	Size          json.Number `json:"size"`
	Price         json.Number `json:"price"`
	USDAmount     json.Number `json:"usd_amount"`
	AskAccountID  int64       `json:"ask_account_id"`
	BidAccountID  int64       `json:"bid_account_id"`
	AskOrderID    int64       `json:"ask_id"`
	BidOrderID    int64       `json:"bid_id"`
	IsMakerAsk    bool        `json:"is_maker_ask"`
	MakerFee      json.Number `json:"maker_fee"`
	TakerFee      json.Number `json:"taker_fee"`
	Timestamp     int64       `json:"timestamp"`
	Type          string      `json:"type"`
}

func decodeRawTrade(rt rawLighterTrade, snap MarketSnapshot) AccountTrade {
	sym := fmt.Sprintf("MARKET_%d", rt.MarketID)
	if meta, ok := snap.FindByID(rt.MarketID); ok {
		sym = meta.Symbol
	}
	ts := rt.Timestamp
	if ts > 0 && ts < 1_000_000_000_000 {
		ts *= 1000
	}
	sz := parseFlexibleFloat(rt.Size.String())
	px := parseFlexibleFloat(rt.Price.String())
	usd := parseFlexibleFloat(rt.USDAmount.String())
	if usd == 0 && sz > 0 && px > 0 {
		usd = sz * px
	}
	return AccountTrade{
		BidAccountPnL: rt.BidAccountPnL.String(), AskAccountPnL: rt.AskAccountPnL.String(),
		SizeText: rt.Size.String(), PriceText: rt.Price.String(), USDText: rt.USDAmount.String(),
		MakerFeeText: rt.MakerFee.String(), TakerFeeText: rt.TakerFee.String(),
		TradeID:      rt.TradeID,
		TxHash:       strings.TrimSpace(rt.TxHash),
		MarketID:     rt.MarketID,
		Symbol:       sym,
		Size:         sz,
		Price:        px,
		USDAmount:    usd,
		AskAccountID: rt.AskAccountID,
		BidAccountID: rt.BidAccountID,
		AskOrderID:   rt.AskOrderID,
		BidOrderID:   rt.BidOrderID,
		IsMakerAsk:   rt.IsMakerAsk,
		MakerFee:     parseFlexibleFloat(rt.MakerFee.String()),
		TakerFee:     parseFlexibleFloat(rt.TakerFee.String()),
		TimestampMs:  ts,
		Type:         strings.ToLower(strings.TrimSpace(rt.Type)),
	}
}

func (c *Client) CloseIdleConnections() { c.http.CloseIdleConnections() }
func (c *Client) Controlled() bool      { return c.controlled }

// AccountState omits flat rows. For reviewed Testnet entries, require
// explicit flatness and margin settings even before the first fill.
type testnetMarginSnapshot struct {
	Accounts []struct {
		Index        int64 `json:"index"`
		AccountIndex int64 `json:"account_index"`
		Total        *int  `json:"total_order_count"`
		Pending      *int  `json:"pending_order_count"`
		Positions    []struct {
			Symbol   string
			Position json.Number
			Mode     int         `json:"margin_mode"`
			Margin   json.Number `json:"initial_margin_fraction"`
		}
	}
}

func (v testnetMarginSnapshot) ready(index int64, symbol string) bool {
	if len(v.Accounts) != 1 {
		return false
	}
	a := v.Accounts[0]
	if a.Index != index || a.AccountIndex != 0 && a.AccountIndex != index || a.Total == nil || *a.Total != 0 || a.Pending == nil || *a.Pending != 0 {
		return false
	}
	found := false
	for _, row := range a.Positions {
		qty, err := row.Position.Float64()
		if err != nil || qty != 0 {
			return false
		}
		if row.Symbol != symbol {
			continue
		}
		margin, err := row.Margin.Float64()
		if found || row.Mode != 1 || err != nil || margin != 100 {
			return false
		}
		found = true
	}
	return found
}
func (c *Client) CheckTestnetMargin(ctx context.Context, index int64, symbol string) error {
	if c.Network() != "testnet" || index <= 0 {
		return errors.New("expected Lighter Testnet account")
	}
	var data testnetMarginSnapshot
	if err := c.getJSON(ctx, "/api/v1/account", url.Values{"by": {"index"}, "value": {strconv.FormatInt(index, 10)}}, "", &data); err != nil {
		return err
	}
	if !data.ready(index, symbol) {
		return errors.New("verify a flat Lighter Testnet account at 1× isolated with no orders")
	}
	return nil
}
