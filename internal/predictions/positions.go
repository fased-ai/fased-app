package predictions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const positionsCacheTTL = 15 * time.Second

// PolymarketPosition represents a live or redeemable Polymarket position from Data API v2.
type PolymarketPosition struct {
	WalletID        string  `json:"walletId,omitempty"`
	ProxyWallet     string  `json:"proxyWallet,omitempty"`
	TokenID         string  `json:"tokenId"`
	ConditionID     string  `json:"conditionId"`
	Title           string  `json:"title"`
	Slug            string  `json:"slug,omitempty"`
	EventSlug       string  `json:"eventSlug,omitempty"`
	Outcome         string  `json:"outcome"`
	OutcomeIndex    int     `json:"outcomeIndex"`
	CurrentSize     float64 `json:"currentSize"`
	AvgPrice        float64 `json:"avgPrice"`
	CurrentPrice    float64 `json:"currentPrice"`
	EntryCostUSD    float64 `json:"entryCostUsd"`
	EntryFeesUSD    float64 `json:"entryFeesUsd"`
	CurrentValueUSD float64 `json:"currentValueUsd"`
	UnrealizedPnL   float64 `json:"unrealizedPnlUsd"`
	RealizedPnL     float64 `json:"realizedPnlUsd"`
	TotalPnL        float64 `json:"totalPnlUsd"`
	PercentPnL      float64 `json:"percentPnl"`
	Status          string  `json:"status"` // OPEN | CLOSED | REDEEMED
	Redeemable      bool    `json:"redeemable"`
	Mergeable       bool    `json:"mergeable,omitempty"`
	NegRisk         bool    `json:"negRisk"`
	EndDate         string  `json:"endDate,omitempty"`
	FirstEntryAt    int64   `json:"firstEntryAt,omitempty"`
	LastEventAt     int64   `json:"lastEventAt,omitempty"`
	URL             string  `json:"url,omitempty"`
}

// PolymarketPositionsSummary aggregates live Polymarket positions and redeemable winners.
type PolymarketPositionsSummary struct {
	WalletID           string               `json:"walletId,omitempty"`
	Address            string               `json:"address,omitempty"`
	FunderAddress      string               `json:"funderAddress,omitempty"`
	TotalValueUSD      float64              `json:"totalValueUsd"`
	TotalCostUSD       float64              `json:"totalCostUsd"`
	UnrealizedPnLUSD   float64              `json:"unrealizedPnlUsd"`
	RealizedPnLUSD     float64              `json:"realizedPnlUsd"`
	RedeemableCount    int                  `json:"redeemableCount"`
	RedeemableValueUSD float64              `json:"redeemableValueUsd"`
	Positions          []PolymarketPosition `json:"positions"`
	Fixture            bool                 `json:"fixture,omitempty"`
	CheckedAt          int64                `json:"checkedAt"`
}

// PolymarketTradeFill represents an executed Polymarket fill from Data API v2 /v2/trades.
type PolymarketTradeFill struct {
	FeeMicros       *int64  `json:"-"` // nil until linked to a finalized exchange event
	ProxyWallet     string  `json:"proxyWallet,omitempty"`
	Side            string  `json:"side"` // BUY | SELL
	TokenID         string  `json:"tokenId"`
	ConditionID     string  `json:"conditionId"`
	Size            float64 `json:"size"`
	Price           float64 `json:"price"`
	Timestamp       int64   `json:"timestamp"`
	Title           string  `json:"title"`
	Slug            string  `json:"slug,omitempty"`
	EventSlug       string  `json:"eventSlug,omitempty"`
	Outcome         string  `json:"outcome"`
	OutcomeIndex    int     `json:"outcomeIndex"`
	TransactionHash string  `json:"transactionHash,omitempty"`
}

// SearchMarketResult represents a searchable Polymarket Gamma market returned by SearchGammaMarkets.
type SearchMarketResult struct {
	ID           string  `json:"id"`
	ConditionID  string  `json:"conditionId,omitempty"`
	Venue        string  `json:"venue"`
	Slug         string  `json:"slug,omitempty"`
	Question     string  `json:"question"`
	Category     string  `json:"category,omitempty"`
	YesProb      float64 `json:"yesProb"`
	NoProb       float64 `json:"noProb"`
	VolumeUSD    float64 `json:"volumeUsd"`
	LiquidityUSD float64 `json:"liquidityUsd"`
	NegRisk      bool    `json:"negRisk"`
	EndDateISO   string  `json:"endDateIso,omitempty"`
	URL          string  `json:"url,omitempty"`
	Fixture      bool    `json:"fixture,omitempty"`
}

type cachedPositions struct {
	val       PolymarketPositionsSummary
	expiresAt time.Time
}

// InvalidatePositionsCache drops cached Polymarket Data API v2 positions for an address (or all if empty).
func (c *PolymarketClient) InvalidatePositionsCache(address string) {
	addr := strings.ToLower(strings.TrimSpace(address))
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.positionsCache {
		if addr == "" || k == addr {
			delete(c.positionsCache, k)
		}
	}
}

// FetchUserPositions queries Polymarket Data API v2 (/v2/positions) for an EVM EOA or Proxy/Safe address.
func (c *PolymarketClient) FetchUserPositions(ctx context.Context, walletID, address string, force bool) (PolymarketPositionsSummary, error) {
	canonAddr, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return PolymarketPositionsSummary{}, fmt.Errorf("invalid EVM address: %w", err)
	}
	now := c.now().UTC()
	cacheKey := strings.ToLower(canonAddr)
	if !force {
		c.mu.RLock()
		if entry, ok := c.positionsCache[cacheKey]; ok && now.Before(entry.expiresAt) {
			c.mu.RUnlock()
			out := entry.val
			out.WalletID = strings.TrimSpace(walletID)
			out.Positions = slices.Clone(out.Positions)
			for i := range out.Positions {
				out.Positions[i].WalletID = out.WalletID
			}
			return out, nil
		}
		c.mu.RUnlock()
	}

	if c.fixtureMode {
		out := fixturePositionsSummary(strings.TrimSpace(walletID), canonAddr, now)
		return out, nil
	}

	rows, err := c.positionRows(ctx, canonAddr)
	if err != nil {
		c.InvalidatePositionsCache(canonAddr)
		return PolymarketPositionsSummary{}, err
	}
	seen := map[string]bool{}
	positions := make([]PolymarketPosition, 0, len(rows))
	var totalVal, totalCost, totalUPnL, totalRPnL, redeemVal float64
	redeemCount := 0
	for _, item := range rows {
		if item.Archived {
			continue
		}
		// A residual position matters when verifying redemption.
		if item.CurrentSize == nil || *item.CurrentSize < 0 || item.CurrentPrice < 0 || item.CurrentPrice > 1 {
			c.InvalidatePositionsCache(canonAddr)
			return PolymarketPositionsSummary{}, errors.New("invalid Polymarket position amount")
		}
		if *item.CurrentSize == 0 && !item.Redeemable {
			continue
		}
		evSlug := nonEmptyStr(item.EventSlug, item.Slug)
		mktURL := ""
		if evSlug != "" {
			mktURL = "https://polymarket.com/event/" + evSlug
		}
		if item.PositionID != "" {
			id, ok := new(big.Int).SetString(item.PositionID, 10)
			if !ok || id.Sign() <= 0 || id.BitLen() > 256 || item.OutcomeIndex < 0 || item.OutcomeIndex > 1 || int(id.Uint64()&255) != item.OutcomeIndex {
				item.Redeemable = false
			} else {
				condition := fmt.Sprintf("0x%062x", id.Rsh(id, 8))
				if item.ConditionID != "" && !strings.EqualFold(item.ConditionID, condition) && !strings.EqualFold(item.ConditionID, condition+"00") {
					item.Redeemable = false
				}
				item.ConditionID = condition
			}
			item.TokenID = item.PositionID
		}
		token := strings.TrimSpace(item.TokenID)
		if token == "" || seen[token] || !strings.EqualFold(strings.TrimSpace(item.ProxyWallet), canonAddr) {
			c.InvalidatePositionsCache(canonAddr)
			return PolymarketPositionsSummary{}, errors.New("ambiguous Polymarket position")
		}
		seen[token] = true
		pos := PolymarketPosition{
			WalletID:        strings.TrimSpace(walletID),
			ProxyWallet:     strings.TrimSpace(item.ProxyWallet),
			TokenID:         strings.TrimSpace(item.TokenID),
			ConditionID:     strings.TrimSpace(item.ConditionID),
			Title:           strings.TrimSpace(item.Title),
			Slug:            strings.TrimSpace(item.Slug),
			EventSlug:       evSlug,
			Outcome:         strings.TrimSpace(item.Outcome),
			OutcomeIndex:    item.OutcomeIndex,
			CurrentSize:     *item.CurrentSize,
			AvgPrice:        round4(item.AvgPrice),
			CurrentPrice:    item.CurrentPrice,
			EntryCostUSD:    item.EntryCostUSDC,
			EntryFeesUSD:    item.EntryFeesUSDC,
			CurrentValueUSD: item.CurrentValue,
			UnrealizedPnL:   item.UnrealizedPnL,
			RealizedPnL:     item.RealizedPnL,
			TotalPnL:        item.TotalPnL,
			PercentPnL:      round2(item.PercentPnL),
			Status:          nonEmptyStr(strings.ToUpper(item.Status), "OPEN"),
			Redeemable:      item.Redeemable,
			Mergeable:       item.Mergeable,
			NegRisk:         item.NegativeRisk,
			EndDate:         strings.TrimSpace(item.EndDate),
			FirstEntryAt:    item.FirstEntryAt,
			LastEventAt:     item.LastEventAt,
			URL:             mktURL,
		}
		positions = append(positions, pos)
		totalVal += pos.CurrentValueUSD
		totalCost += pos.EntryCostUSD
		totalUPnL += pos.UnrealizedPnL
		totalRPnL += pos.RealizedPnL
		if pos.Redeemable && pos.CurrentSize >= 0.01 {
			redeemCount++
			redeemVal += pos.CurrentValueUSD
		}
	}

	sort.Slice(positions, func(i, j int) bool {
		if positions[i].Redeemable != positions[j].Redeemable {
			return positions[i].Redeemable
		}
		return positions[i].CurrentValueUSD > positions[j].CurrentValueUSD
	})

	out := PolymarketPositionsSummary{
		WalletID:           strings.TrimSpace(walletID),
		Address:            canonAddr,
		TotalValueUSD:      round2(totalVal),
		TotalCostUSD:       round2(totalCost),
		UnrealizedPnLUSD:   round2(totalUPnL),
		RealizedPnLUSD:     round2(totalRPnL),
		RedeemableCount:    redeemCount,
		RedeemableValueUSD: round2(redeemVal),
		Positions:          positions,
		CheckedAt:          now.Unix(),
	}

	c.mu.Lock()
	if c.positionsCache == nil {
		c.positionsCache = make(map[string]cachedPositions)
	}
	if len(c.positionsCache) > 128 {
		for k, v := range c.positionsCache {
			if now.After(v.expiresAt) {
				delete(c.positionsCache, k)
			}
		}
	}
	cached := out
	cached.Positions = slices.Clone(positions)
	c.positionsCache[cacheKey] = cachedPositions{val: cached, expiresAt: now.Add(positionsCacheTTL)}
	c.mu.Unlock()
	return out, nil
}

type pageCursor struct {
	Next json.RawMessage `json:"next_cursor"`
	More *bool           `json:"has_more"`
}

func (p pageCursor) check(count, limit int) (string, error) {
	var next string
	raw := p.Next
	if len(raw) > 0 && (json.Unmarshal(raw, &next) != nil || (string(raw) != "null" && strings.TrimSpace(next) == "")) {
		return "", errors.New("invalid Polymarket data cursor")
	}
	more := p.More
	if count > limit || (more != nil && *more != (next != "")) || (count == limit && more == nil && len(raw) == 0) {
		return "", errors.New("incomplete Polymarket data page")
	}
	return next, nil
}
func (c *PolymarketClient) dataPage(ctx context.Context, resource, canonAddr string, limit int, cursor string) ([]byte, error) {
	endpoint := fmt.Sprintf("%s/v2/%s?user=%s&limit=%d", c.dataBase, resource, url.QueryEscape(canonAddr), limit)
	if cursor != "" {
		endpoint += "&cursor=" + url.QueryEscape(cursor)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("polymarket data-api v2 request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("polymarket data-api v2 %s HTTP %d", resource, resp.StatusCode)
	}
	if len(body) > 2<<20 {
		return nil, errors.New("Polymarket data response too large")
	}
	return body, nil
}

type positionRow struct {
	ProxyWallet   string   `json:"proxy_wallet"`
	TokenID       string   `json:"token_id"`
	PositionID    string   `json:"position_id"`
	ConditionID   string   `json:"condition_id"`
	CurrentSize   *float64 `json:"current_size"`
	AvgPrice      float64  `json:"avg_price"`
	EntryCostUSDC float64  `json:"entry_cost_usdc"`
	EntryFeesUSDC float64  `json:"entry_fees_usdc"`
	CurrentPrice  float64  `json:"current_price"`
	CurrentValue  float64  `json:"current_value"`
	RealizedPnL   float64  `json:"realized_pnl"`
	UnrealizedPnL float64  `json:"unrealized_pnl"`
	TotalPnL      float64  `json:"total_pnl"`
	PercentPnL    float64  `json:"percent_pnl"`
	Status        string   `json:"status"`
	Redeemable    bool     `json:"redeemable"`
	Mergeable     bool     `json:"mergeable"`
	NegativeRisk  bool     `json:"negative_risk"`
	Archived      bool     `json:"archived"`
	Title         string   `json:"title"`
	Slug          string   `json:"slug"`
	EventSlug     string   `json:"event_slug"`
	Outcome       string   `json:"outcome"`
	OutcomeIndex  int      `json:"outcome_index"`
	EndDate       string   `json:"end_date"`
	FirstEntryAt  int64    `json:"first_entry_at"`
	LastEventAt   int64    `json:"last_event_at"`
}

func (c *PolymarketClient) positionRows(ctx context.Context, addr string) ([]positionRow, error) {
	var rows []positionRow
	seen := map[string]bool{}
	for cursor := ""; !seen[cursor] && len(seen) < 100; {
		seen[cursor] = true
		body, err := c.dataPage(ctx, "positions", addr, 100, cursor)
		if err != nil {
			return nil, err
		}
		var page struct {
			Data       []positionRow `json:"data"`
			Pagination pageCursor    `json:"pagination"`
		}
		if json.Unmarshal(body, &page) != nil || page.Data == nil {
			return nil, errors.New("invalid Polymarket position page")
		}
		next, err := page.Pagination.check(len(page.Data), 100)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page.Data...)
		if next == "" {
			return rows, nil
		}
		cursor = next
	}
	return nil, errors.New("incomplete Polymarket positions")
}

// FetchUserTrades reads a complete cursor chain. Never hand a prefix to FIFO.
func (c *PolymarketClient) FetchUserTrades(ctx context.Context, address string, limit int) ([]PolymarketTradeFill, error) {
	canonAddr, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, fmt.Errorf("invalid EVM address: %w", err)
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if c.fixtureMode {
		// The two fixed transaction hashes represent historical fills. Their
		// execution times must survive repeated journal sync and client restart.
		const fixtureTime = int64(1770007200)
		return []PolymarketTradeFill{
			{
				ProxyWallet:     canonAddr,
				Side:            "BUY",
				TokenID:         "71321045679252212594626385532706912750332728571942532289631379312455583992563",
				ConditionID:     "0x1111111111111111111111111111111111111111111111111111111111111111",
				Size:            100,
				Price:           0.55,
				Timestamp:       fixtureTime - 7200,
				Title:           "Will the Federal Reserve cut interest rates by 25 bps at the next FOMC meeting?",
				Slug:            "fed-cut-25bps-q3",
				EventSlug:       "fed-cut-25bps-q3",
				Outcome:         "YES",
				OutcomeIndex:    0,
				TransactionHash: "0xfixturepolytradebuy000000000000000000000000000000000000000000001",
			},
			{
				ProxyWallet:     canonAddr,
				Side:            "SELL",
				TokenID:         "71321045679252212594626385532706912750332728571942532289631379312455583992563",
				ConditionID:     "0x1111111111111111111111111111111111111111111111111111111111111111",
				Size:            100,
				Price:           0.72,
				Timestamp:       fixtureTime - 1800,
				Title:           "Will the Federal Reserve cut interest rates by 25 bps at the next FOMC meeting?",
				Slug:            "fed-cut-25bps-q3",
				EventSlug:       "fed-cut-25bps-q3",
				Outcome:         "YES",
				OutcomeIndex:    0,
				TransactionHash: "0xfixturepolytradesell00000000000000000000000000000000000000000002",
			},
		}, nil
	}

	var history []PolymarketTradeFill
	seen := map[string]bool{}
	for cursor := ""; ; {
		if seen[cursor] || len(seen) >= 100 {
			return nil, errors.New("incomplete Polymarket trade history")
		}
		seen[cursor] = true
		page, next, err := c.tradePage(ctx, canonAddr, limit, cursor)
		if err != nil {
			return nil, err
		}
		history = append(history, page...)
		if next == "" {
			return history, nil
		}
		cursor = next
	}
}

func (c *PolymarketClient) tradePage(ctx context.Context, canonAddr string, limit int, cursor string) ([]PolymarketTradeFill, string, error) {
	body, err := c.dataPage(ctx, "trades", canonAddr, limit, cursor)
	if err != nil {
		return nil, "", err
	}
	var payload struct {
		Pagination pageCursor `json:"pagination"`
		Data       []struct {
			ProxyWallet     string  `json:"proxy_wallet"`
			Side            string  `json:"side"`
			TokenID         string  `json:"token_id"`
			ConditionID     string  `json:"condition_id"`
			Size            float64 `json:"size"`
			Price           float64 `json:"price"`
			Timestamp       int64   `json:"timestamp"`
			Title           string  `json:"title"`
			Slug            string  `json:"slug"`
			EventSlug       string  `json:"event_slug"`
			Outcome         string  `json:"outcome"`
			OutcomeIndex    int     `json:"outcome_index"`
			TransactionHash string  `json:"transaction_hash"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, "", fmt.Errorf("decode polymarket trades: %w", err)
	}
	next, err := payload.Pagination.check(len(payload.Data), limit)
	if err != nil || payload.Data == nil {
		return nil, "", errors.New("incomplete Polymarket trade page")
	}
	out := make([]PolymarketTradeFill, 0, len(payload.Data))
	for _, t := range payload.Data {
		side := strings.ToUpper(strings.TrimSpace(t.Side))
		if t.Size <= 0 || t.Price <= 0 || t.Price > 1 || t.Timestamp <= 0 || strings.TrimSpace(t.TransactionHash) == "" || strings.TrimSpace(t.TokenID) == "" || !strings.EqualFold(strings.TrimSpace(t.ProxyWallet), canonAddr) || (side != "BUY" && side != "SELL") {
			return nil, "", errors.New("invalid Polymarket trade history row")
		}
		out = append(out, PolymarketTradeFill{
			ProxyWallet:     strings.TrimSpace(t.ProxyWallet),
			Side:            side,
			TokenID:         strings.TrimSpace(t.TokenID),
			ConditionID:     strings.TrimSpace(t.ConditionID),
			Size:            t.Size,
			Price:           t.Price,
			Timestamp:       t.Timestamp,
			Title:           strings.TrimSpace(t.Title),
			Slug:            strings.TrimSpace(t.Slug),
			EventSlug:       nonEmptyStr(t.EventSlug, t.Slug),
			Outcome:         strings.TrimSpace(t.Outcome),
			OutcomeIndex:    t.OutcomeIndex,
			TransactionHash: strings.TrimSpace(t.TransactionHash),
		})
	}
	return out, next, nil
}

// SearchGammaMarkets searches the live Polymarket Gamma catalog (/public-search?q=...) for active markets.
func (c *PolymarketClient) SearchGammaMarkets(ctx context.Context, query string, limit int) ([]SearchMarketResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, errors.New("search query q is required")
	}
	if len(q) > 120 {
		q = q[:120]
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	if c.fixtureMode {
		return fixtureSearchMarkets(q, c.now().UTC()), nil
	}

	endpoint := fmt.Sprintf("%s/public-search?q=%s&limit_per_type=%d", c.gammaBase, url.QueryEscape(q), limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("polymarket gamma search failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("polymarket gamma search HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Events []struct {
			Slug    string               `json:"slug"`
			Title   string               `json:"title"`
			Markets []gammaMarketPayload `json:"markets"`
		} `json:"events"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode polymarket gamma search: %w", err)
	}

	seen := make(map[string]struct{}, limit)
	results := make([]SearchMarketResult, 0, limit)
	for _, ev := range payload.Events {
		for _, m := range ev.Markets {
			if m.Closed || !m.Active {
				continue
			}
			if m.AcceptingOrders != nil && !*m.AcceptingOrders {
				continue
			}
			id := strings.TrimSpace(m.ID)
			if id == "" {
				continue
			}
			key := "poly-" + id
			if _, dup := seen[key]; dup {
				continue
			}
			labels := parseStringSliceAny(m.Outcomes)
			prices := parseFloatSliceAny(m.OutcomePrices)
			if len(labels) != 2 || len(prices) != 2 {
				continue
			}
			if strings.EqualFold(labels[0], "no") && strings.EqualFold(labels[1], "yes") {
				prices[0], prices[1] = prices[1], prices[0]
			} else if !strings.EqualFold(labels[0], "yes") || !strings.EqualFold(labels[1], "no") {
				continue
			}
			if !(prices[0] >= 0 && prices[0] <= 1 && prices[1] >= 0 && prices[1] <= 1) {
				continue
			}
			seen[key] = struct{}{}
			yesProb, noProb := round4(prices[0]), round4(prices[1])
			liq := parseFloatAny(m.LiquidityNum)
			if liq <= 0 {
				liq = parseFloatAny(m.Liquidity)
			}
			vol := parseFloatAny(m.Volume24hr)
			slug := nonEmptyStr(m.Slug, ev.Slug)
			mktURL := ""
			if slug != "" {
				mktURL = "https://polymarket.com/event/" + slug
			}
			results = append(results, SearchMarketResult{
				ID:           key,
				ConditionID:  strings.TrimSpace(m.ConditionID),
				Venue:        "polymarket",
				Slug:         slug,
				Question:     nonEmptyStr(m.Question, ev.Title),
				YesProb:      yesProb,
				NoProb:       noProb,
				VolumeUSD:    round2(vol),
				LiquidityUSD: round2(liq),
				NegRisk:      m.NegRisk,
				EndDateISO:   nonEmptyStr(m.EndDateISO, m.EndDate),
				URL:          mktURL,
			})
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].VolumeUSD != results[j].VolumeUSD {
			return results[i].VolumeUSD > results[j].VolumeUSD
		}
		return results[i].LiquidityUSD > results[j].LiquidityUSD
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

func fixturePositionsSummary(walletID, addr string, now time.Time) PolymarketPositionsSummary {
	endISO := now.Add(21 * 24 * time.Hour).Format("2006-01-02")
	positions := []PolymarketPosition{
		{
			WalletID:        walletID,
			ProxyWallet:     addr,
			TokenID:         "71321045679252212594626385532706912750332728571942532289631379312455583992563",
			ConditionID:     "0x2222222222222222222222222222222222222222222222222222222222222222",
			Title:           "Will CPI YoY print below 2.5% this month?",
			Slug:            "cpi-below-2pt5-fixture",
			EventSlug:       "cpi-below-2pt5-fixture",
			Outcome:         "YES",
			OutcomeIndex:    0,
			CurrentSize:     80,
			AvgPrice:        0.52,
			CurrentPrice:    1.0,
			EntryCostUSD:    41.60,
			EntryFeesUSD:    0,
			CurrentValueUSD: 80.00,
			UnrealizedPnL:   38.40,
			RealizedPnL:     0,
			TotalPnL:        38.40,
			PercentPnL:      92.31,
			Status:          "OPEN",
			Redeemable:      true,
			NegRisk:         false,
			EndDate:         now.Add(-24 * time.Hour).Format("2006-01-02"),
			FirstEntryAt:    now.Add(-72 * time.Hour).Unix(),
			LastEventAt:     now.Add(-24 * time.Hour).Unix(),
			URL:             "https://polymarket.com/event/cpi-below-2pt5-fixture",
		},
		{
			WalletID:        walletID,
			ProxyWallet:     addr,
			TokenID:         "21742633143463906290569050155826241533067272736897614950488156847949938836455",
			ConditionID:     "0x1111111111111111111111111111111111111111111111111111111111111111",
			Title:           "Will the Federal Reserve cut interest rates by 25 bps at the next FOMC meeting?",
			Slug:            "fed-cut-25bps-q3",
			EventSlug:       "fed-cut-25bps-q3",
			Outcome:         "YES",
			OutcomeIndex:    0,
			CurrentSize:     100,
			AvgPrice:        0.58,
			CurrentPrice:    0.62,
			EntryCostUSD:    58.00,
			EntryFeesUSD:    0,
			CurrentValueUSD: 62.00,
			UnrealizedPnL:   4.00,
			RealizedPnL:     0,
			TotalPnL:        4.00,
			PercentPnL:      6.90,
			Status:          "OPEN",
			Redeemable:      false,
			NegRisk:         false,
			EndDate:         endISO,
			FirstEntryAt:    now.Add(-48 * time.Hour).Unix(),
			LastEventAt:     now.Add(-2 * time.Hour).Unix(),
			URL:             "https://polymarket.com/event/fed-cut-25bps-q3",
		},
	}
	return PolymarketPositionsSummary{
		WalletID:           walletID,
		Address:            addr,
		TotalValueUSD:      142.00,
		TotalCostUSD:       99.60,
		UnrealizedPnLUSD:   42.40,
		RealizedPnLUSD:     0,
		RedeemableCount:    1,
		RedeemableValueUSD: 80.00,
		Positions:          positions,
		Fixture:            true,
		CheckedAt:          now.Unix(),
	}
}

func fixtureSearchMarkets(q string, now time.Time) []SearchMarketResult {
	low := strings.ToLower(q)
	endISO := now.Add(30 * 24 * time.Hour).Format("2006-01-02")
	catalog := []SearchMarketResult{
		{
			ID:           "poly_fed_cut",
			ConditionID:  "0x1111111111111111111111111111111111111111111111111111111111111111",
			Venue:        "polymarket",
			Slug:         "fed-cut-25bps-q3",
			Question:     "Will the Federal Reserve cut interest rates by 25 bps at the next FOMC meeting?",
			Category:     "macro",
			YesProb:      0.62,
			NoProb:       0.38,
			VolumeUSD:    2400000,
			LiquidityUSD: 610000,
			EndDateISO:   endISO,
			URL:          "https://polymarket.com/event/fed-cut-25bps-q3",
			Fixture:      true,
		},
		{
			ID:           "poly_btc_150k",
			ConditionID:  "0x3333333333333333333333333333333333333333333333333333333333333333",
			Venue:        "polymarket",
			Slug:         "bitcoin-above-150k",
			Question:     "Will Bitcoin trade above $150,000 before year end?",
			Category:     "crypto",
			YesProb:      0.42,
			NoProb:       0.58,
			VolumeUSD:    1850000,
			LiquidityUSD: 420000,
			EndDateISO:   endISO,
			URL:          "https://polymarket.com/event/bitcoin-above-150k",
			Fixture:      true,
		},
	}
	var out []SearchMarketResult
	for _, m := range catalog {
		if strings.Contains(strings.ToLower(m.Question+" "+m.Slug+" "+m.Category), low) {
			out = append(out, m)
		}
	}
	return out
}
