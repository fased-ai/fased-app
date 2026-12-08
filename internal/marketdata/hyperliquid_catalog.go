package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

const hlCatalogTTL = 15 * time.Second

func parseHyperliquidMetaAndAssetCtxs(raw []byte, nowSec int64) ([]Instrument, error) {
	var tuple [2]json.RawMessage
	if err := json.Unmarshal(raw, &tuple); err != nil {
		return nil, err
	}
	var meta struct {
		Universe []struct {
			Name         string `json:"name"`
			SzDecimals   int    `json:"szDecimals"`
			MaxLeverage  int    `json:"maxLeverage"`
			OnlyIsolated bool   `json:"onlyIsolated"`
			IsDelisted   bool   `json:"isDelisted"`
		} `json:"universe"`
	}
	if err := json.Unmarshal(tuple[0], &meta); err != nil {
		return nil, err
	}
	var ctxs []struct {
		Funding      string `json:"funding"`
		OpenInterest string `json:"openInterest"`
		PrevDayPx    string `json:"prevDayPx"`
		DayNtlVlm    string `json:"dayNtlVlm"`
		OraclePx     string `json:"oraclePx"`
		MarkPx       string `json:"markPx"`
		MidPx        string `json:"midPx"`
	}
	if len(tuple[1]) > 0 {
		_ = json.Unmarshal(tuple[1], &ctxs)
	}
	out := make([]Instrument, 0, len(meta.Universe))
	for i, u := range meta.Universe {
		name := strings.TrimSpace(u.Name)
		if name == "" || u.IsDelisted {
			continue
		}
		var markPx, oraclePx, prevPx, dayVol, funding, oiBase, chgPct float64
		if i < len(ctxs) {
			c := ctxs[i]
			markPx, _ = parseFloatStrict(c.MarkPx)
			if markPx <= 0 {
				markPx, _ = parseFloatStrict(c.MidPx)
			}
			oraclePx, _ = parseFloatStrict(c.OraclePx)
			prevPx, _ = parseFloatStrict(c.PrevDayPx)
			dayVol, _ = parseFloatStrict(c.DayNtlVlm)
			funding, _ = parseSignedFloatStrict(c.Funding)
			oiBase, _ = parseFloatStrict(c.OpenInterest)
			if prevPx > 0 && markPx > 0 {
				chgPct = ((markPx - prevPx) / prevPx) * 100.0
			}
		}
		lotSize := 0.0
		if u.SzDecimals >= 0 && u.SzDecimals <= 12 {
			lotSize = math.Pow10(-u.SzDecimals)
		}
		out = append(out, Instrument{
			Venue:           VenueHyperliquid,
			Symbol:          name,
			CoinID:          name,
			Base:            name,
			Quote:           "USDC",
			AssetClass:      "crypto_perp",
			LotSize:         lotSize,
			MaxLeverage:     float64(u.MaxLeverage),
			MarkPrice:       markPx,
			OraclePrice:     oraclePx,
			PrevDayPrice:    prevPx,
			Change24hPct:    chgPct,
			Volume24hUSD:    dayVol,
			FundingRate:     funding,
			OpenInterestUSD: oiBase * markPx,
			SzDecimals:      u.SzDecimals,
			AssetIndex:      i,
			IsSpot:          false,
			OnlyIsolated:    u.OnlyIsolated,
			UpdatedAt:       nowSec,
		})
	}
	return out, nil
}

func parseHyperliquidSpotMetaAndAssetCtxs(raw []byte, nowSec int64) ([]Instrument, error) {
	var tuple [2]json.RawMessage
	if err := json.Unmarshal(raw, &tuple); err != nil {
		return nil, err
	}
	var spotMeta struct {
		Tokens []struct {
			Name       string `json:"name"`
			SzDecimals int    `json:"szDecimals"`
			Index      int    `json:"index"`
		} `json:"tokens"`
		Universe []struct {
			Name   string `json:"name"`
			Tokens []int  `json:"tokens"`
			Index  int    `json:"index"`
		} `json:"universe"`
	}
	if err := json.Unmarshal(tuple[0], &spotMeta); err != nil {
		return nil, err
	}
	var ctxs []struct {
		PrevDayPx string `json:"prevDayPx"`
		DayNtlVlm string `json:"dayNtlVlm"`
		MarkPx    string `json:"markPx"`
		MidPx     string `json:"midPx"`
	}
	if len(tuple[1]) > 0 {
		_ = json.Unmarshal(tuple[1], &ctxs)
	}
	tokenByIdx := make(map[int]struct {
		name       string
		szDecimals int
	}, len(spotMeta.Tokens))
	for i, tk := range spotMeta.Tokens {
		idx := tk.Index
		if idx == 0 && i > 0 {
			idx = i
		}
		tokenByIdx[idx] = struct {
			name       string
			szDecimals int
		}{name: strings.TrimSpace(tk.Name), szDecimals: tk.SzDecimals}
	}
	out := make([]Instrument, 0, len(spotMeta.Universe))
	for i, u := range spotMeta.Universe {
		coinID := strings.TrimSpace(u.Name)
		if coinID == "" {
			continue
		}
		baseSym := coinID
		quoteSym := "USDC"
		szDec := 2
		if len(u.Tokens) >= 2 {
			if bt, ok := tokenByIdx[u.Tokens[0]]; ok && bt.name != "" {
				baseSym = bt.name
				szDec = bt.szDecimals
			}
			if qt, ok := tokenByIdx[u.Tokens[1]]; ok && qt.name != "" {
				quoteSym = qt.name
			}
		}
		displaySym := coinID
		if !strings.Contains(baseSym, "/") && !strings.HasPrefix(baseSym, "@") && quoteSym != "" {
			displaySym = baseSym + "/" + quoteSym
		}
		var markPx, prevPx, dayVol, chgPct float64
		if i < len(ctxs) {
			c := ctxs[i]
			markPx, _ = parseFloatStrict(c.MarkPx)
			if markPx <= 0 {
				markPx, _ = parseFloatStrict(c.MidPx)
			}
			prevPx, _ = parseFloatStrict(c.PrevDayPx)
			dayVol, _ = parseFloatStrict(c.DayNtlVlm)
			if prevPx > 0 && markPx > 0 {
				chgPct = ((markPx - prevPx) / prevPx) * 100.0
			}
		}
		lotSize := 0.0
		if szDec >= 0 && szDec <= 12 {
			lotSize = math.Pow10(-szDec)
		}
		out = append(out, Instrument{
			Venue:        VenueHyperliquid,
			Symbol:       displaySym,
			CoinID:       coinID,
			Base:         baseSym,
			Quote:        quoteSym,
			AssetClass:   "crypto_spot",
			LotSize:      lotSize,
			MaxLeverage:  1,
			MarkPrice:    markPx,
			PrevDayPrice: prevPx,
			Change24hPct: chgPct,
			Volume24hUSD: dayVol,
			SzDecimals:   szDec,
			AssetIndex:   10000 + u.Index,
			IsSpot:       true,
			UpdatedAt:    nowSec,
		})
	}
	return out, nil
}

func fixtureHyperliquidCatalog(nowSec int64) []Instrument {
	return []Instrument{
		{Venue: VenueHyperliquid, Symbol: "BTC", CoinID: "BTC", Base: "BTC", Quote: "USDC", AssetClass: "crypto_perp", TickSize: 1.0, LotSize: 0.00001, MaxLeverage: 40, MarkPrice: 96420, OraclePrice: 96410, PrevDayPrice: 94850, Change24hPct: 1.655, Volume24hUSD: 1_820_000_000, FundingRate: 0.0000125, OpenInterestUSD: 940_000_000, SzDecimals: 5, AssetIndex: 0, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "ETH", CoinID: "ETH", Base: "ETH", Quote: "USDC", AssetClass: "crypto_perp", TickSize: 0.1, LotSize: 0.0001, MaxLeverage: 25, MarkPrice: 3420.5, OraclePrice: 3419.8, PrevDayPrice: 3350.0, Change24hPct: 2.104, Volume24hUSD: 760_000_000, FundingRate: 0.000010, OpenInterestUSD: 410_000_000, SzDecimals: 4, AssetIndex: 1, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "SOL", CoinID: "SOL", Base: "SOL", Quote: "USDC", AssetClass: "crypto_perp", TickSize: 0.01, LotSize: 0.01, MaxLeverage: 20, MarkPrice: 214.8, OraclePrice: 214.7, PrevDayPrice: 208.1, Change24hPct: 3.22, Volume24hUSD: 520_000_000, FundingRate: 0.000015, OpenInterestUSD: 280_000_000, SzDecimals: 2, AssetIndex: 5, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "kPEPE", CoinID: "kPEPE", Base: "kPEPE", Quote: "USDC", AssetClass: "crypto_perp", TickSize: 0.0001, LotSize: 1, MaxLeverage: 10, MarkPrice: 0.02145, OraclePrice: 0.02144, PrevDayPrice: 0.0205, Change24hPct: 4.63, Volume24hUSD: 95_000_000, FundingRate: 0.00002, OpenInterestUSD: 42_000_000, SzDecimals: 0, AssetIndex: 12, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "PURR/USDC", CoinID: "PURR/USDC", Base: "PURR", Quote: "USDC", AssetClass: "crypto_spot", LotSize: 1, MaxLeverage: 1, MarkPrice: 0.245, PrevDayPrice: 0.23, Change24hPct: 6.52, Volume24hUSD: 18_500_000, SzDecimals: 0, AssetIndex: 10000, IsSpot: true, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "HYPE/USDC", CoinID: "@107", Base: "HYPE", Quote: "USDC", AssetClass: "crypto_spot", LotSize: 0.01, MaxLeverage: 1, MarkPrice: 26.4, PrevDayPrice: 25.1, Change24hPct: 5.18, Volume24hUSD: 240_000_000, SzDecimals: 2, AssetIndex: 10107, IsSpot: true, UpdatedAt: nowSec},
	}
}

func (s *Service) listHyperliquidInstruments(ctx context.Context) ([]Instrument, error) {
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		return fixtureHyperliquidCatalog(nowSec), nil
	}
	if s.hlCatalogCache != nil {
		if hit, ok := s.hlCatalogCache.get("hl:catalog"); ok && len(hit) > 0 {
			return hit, nil
		}
	}
	res, err := s.flight.Do("hl:catalog", func() (any, error) {
		if s.hlCatalogCache != nil {
			if hit, ok := s.hlCatalogCache.get("hl:catalog"); ok && len(hit) > 0 {
				return hit, nil
			}
		}
		fCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		rawPerp, pErr := s.client.postJSON(fCtx, "https://api.hyperliquid.xyz/info", []byte(`{"type":"metaAndAssetCtxs"}`))
		if pErr != nil {
			return nil, pErr
		}
		perps, pErr := parseHyperliquidMetaAndAssetCtxs(rawPerp, nowSec)
		if pErr != nil || len(perps) == 0 {
			if pErr == nil {
				pErr = errors.New("empty Hyperliquid perp catalog")
			}
			return nil, pErr
		}
		combined := make([]Instrument, 0, len(perps)+64)
		combined = append(combined, perps...)
		if rawSpot, sErr := s.client.postJSON(fCtx, "https://api.hyperliquid.xyz/info", []byte(`{"type":"spotMetaAndAssetCtxs"}`)); sErr == nil {
			if spots, spErr := parseHyperliquidSpotMetaAndAssetCtxs(rawSpot, nowSec); spErr == nil && len(spots) > 0 {
				combined = append(combined, spots...)
			}
		}
		sort.SliceStable(combined, func(i, j int) bool {
			return combined[i].Volume24hUSD > combined[j].Volume24hUSD
		})
		if s.hlCatalogCache != nil {
			s.hlCatalogCache.set("hl:catalog", combined, hlCatalogTTL)
		}
		return combined, nil
	})
	if err != nil {
		return nil, err
	}
	items, _ := res.([]Instrument)
	return items, nil
}

func matchHyperliquidInstrumentCoin(items []Instrument, clean string) (string, bool) {
	perpTrim := strings.TrimSuffix(strings.TrimSuffix(clean, "-PERP"), "-perp")
	for _, it := range items {
		if strings.EqualFold(it.CoinID, clean) || strings.EqualFold(it.Symbol, clean) || (!it.IsSpot && strings.EqualFold(it.Symbol, perpTrim)) {
			if it.CoinID != "" {
				return it.CoinID, true
			}
			return it.Symbol, true
		}
	}
	return "", false
}

// resolveHyperliquidCoin maps user inputs ("kpepe", "BTC-PERP", "HYPE/USDC", "@107")
// to the exact Hyperliquid upstream coin key ("kPEPE", "BTC", "@107").
func (s *Service) resolveHyperliquidCoin(ctx context.Context, symbol string) string {
	clean := strings.TrimSpace(symbol)
	if clean == "" || strings.HasPrefix(clean, "@") {
		return clean
	}
	if s.hlCatalogCache != nil {
		if hit, ok := s.hlCatalogCache.get("hl:catalog"); ok && len(hit) > 0 {
			if coin, found := matchHyperliquidInstrumentCoin(hit, clean); found {
				return coin
			}
		}
	}
	if strings.Contains(clean, "/") || strings.HasPrefix(strings.ToLower(clean), "k") {
		if items, err := s.listHyperliquidInstruments(ctx); err == nil && len(items) > 0 {
			if coin, found := matchHyperliquidInstrumentCoin(items, clean); found {
				return coin
			}
		}
	}
	return venueQuerySymbol(VenueHyperliquid, clean)
}
