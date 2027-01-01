package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const hlCatalogTTL = 15 * time.Second

// Keep discovered subscriptions and instrument metadata on the same TTL.
// A failed metadata request must not silently remove a market from price reads.
type hlCatalog struct {
	items    []Instrument
	dexNames []string
}

type hlPerpDexEntry struct {
	Name     string `json:"name"`
	FullName string `json:"fullName"`
	Index    int    `json:"-"`
}

func classifyHyperliquidCategory(dex, coin string, isSpot bool) string {
	if isSpot {
		return "crypto"
	}
	lowDex := strings.ToLower(strings.TrimSpace(dex))
	upCoin := strings.ToUpper(strings.TrimSpace(coin))
	if idx := strings.IndexByte(upCoin, ':'); idx >= 0 {
		upCoin = upCoin[idx+1:]
	}
	switch upCoin {
	case "XYZ100", "SP500", "S&P500", "US500", "USTECH", "QQQ", "SPY",
		"NVDA", "TSLA", "AAPL", "MSFT", "AMZN", "GOOGL", "META", "PLTR",
		"AMD", "INTC", "NFLX", "ORCL", "MU", "AVGO", "TSM", "ASML", "BABA",
		"COIN", "MSTR", "HOOD", "CRCL", "SKHYNIX", "SOXL", "ANT", "ARM",
		"GOLD", "SILVER", "COPPER", "PLATINUM", "OIL", "WTI", "BRENT", "BRENTOIL",
		"CL", "CORN", "ALUMINIUM", "EUR", "JPY", "GBP", "PAXG", "GLD":
		return "tradfi"
	}
	if lowDex == "xyz" || lowDex == "flx" || lowDex == "km" || lowDex == "abcd" || lowDex == "cash" {
		switch upCoin {
		case "BTC", "ETH", "SOL", "HYPE", "XRP", "DOGE", "BNB", "AVAX", "LINK", "SUI":
			return "crypto"
		default:
			return "tradfi"
		}
	}
	return "crypto"
}

func parseHyperliquidPerpDexs(raw []byte) ([]hlPerpDexEntry, error) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, err
	}
	out := make([]hlPerpDexEntry, 0, len(rawItems))
	for i, item := range rawItems {
		trimmed := strings.TrimSpace(string(item))
		if trimmed == "" || trimmed == "null" {
			continue
		}
		var entry hlPerpDexEntry
		if err := json.Unmarshal(item, &entry); err != nil {
			continue
		}
		entry.Name = strings.TrimSpace(entry.Name)
		if entry.Name == "" || i == 0 {
			continue
		}
		entry.Index = i
		out = append(out, entry)
	}
	return out, nil
}

func hlInfoURLForVenue(venue string) string {
	if venue == VenueHyperliquidTestnet {
		return "https://api.hyperliquid-testnet.xyz/info"
	}
	return "https://api.hyperliquid.xyz/info"
}

func hlCatalogCacheKey(venue string) string {
	if venue == VenueHyperliquidTestnet {
		return "hl:catalog:testnet"
	}
	return "hl:catalog"
}

func parseHyperliquidMetaAndAssetCtxsForVenue(venue string, raw []byte, nowSec int64) ([]Instrument, error) {
	return parseHyperliquidPerpUniverseAndCtxsForVenue(venue, raw, nowSec, "", 0)
}

func parseHyperliquidHip3MetaAndAssetCtxsForVenue(venue, dex string, dexIndex int, raw []byte, nowSec int64) ([]Instrument, error) {
	return parseHyperliquidPerpUniverseAndCtxsForVenue(venue, raw, nowSec, strings.TrimSpace(dex), dexIndex)
}

// A table ID is local to the returned universe, including Testnet and HIP-3.
func marginTables(rows [][2]json.RawMessage) map[int][]MarginBand {
	out := map[int][]MarginBand{}
	for _, row := range rows {
		var id int
		var table struct {
			MarginTiers []struct {
				LowerBound  string
				MaxLeverage int
			}
		}
		if json.Unmarshal(row[0], &id) != nil || json.Unmarshal(row[1], &table) != nil {
			continue
		}
		var bands []MarginBand
		for i, t := range table.MarginTiers {
			from, ok := parseSignedFloatStrict(t.LowerBound)
			if !ok || t.MaxLeverage < 1 || i == 0 && from != 0 || i > 0 && (from <= bands[i-1].From || t.MaxLeverage > table.MarginTiers[i-1].MaxLeverage) {
				bands = nil
				break
			}
			bands = append(bands, MarginBand{from, .5 / float64(t.MaxLeverage)})
		}
		out[id] = bands
	}
	return out
}

func parseHyperliquidPerpUniverseAndCtxsForVenue(venue string, raw []byte, nowSec int64, dex string, dexIndex int) ([]Instrument, error) {
	var tuple [2]json.RawMessage
	if err := json.Unmarshal(raw, &tuple); err != nil {
		return nil, err
	}
	var meta struct {
		MarginTables [][2]json.RawMessage
		Universe     []struct {
			MarginTableID int
			Name          string `json:"name"`
			SzDecimals    int    `json:"szDecimals"`
			MaxLeverage   int    `json:"maxLeverage"`
			OnlyIsolated  bool   `json:"onlyIsolated"`
			IsDelisted    bool   `json:"isDelisted"`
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
	tables := marginTables(meta.MarginTables)
	isHip3 := dex != "" && dexIndex > 0
	out := make([]Instrument, 0, len(meta.Universe))
	for i, u := range meta.Universe {
		rawName := strings.TrimSpace(u.Name)
		if rawName == "" || u.IsDelisted {
			continue
		}
		coinID := rawName
		base := rawName
		if isHip3 {
			if strings.Contains(rawName, ":") {
				parts := strings.SplitN(rawName, ":", 2)
				coinID = strings.ToLower(strings.TrimSpace(parts[0])) + ":" + strings.TrimSpace(parts[1])
				base = strings.TrimSpace(parts[1])
			} else {
				coinID = strings.ToLower(dex) + ":" + rawName
				base = rawName
			}
		}
		bands, listed := tables[u.MarginTableID]
		if !listed && u.MaxLeverage > 0 {
			bands = []MarginBand{{Rate: .5 / float64(u.MaxLeverage)}}
		}
		var known bool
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
			funding, known = parseSignedFloatStrict(c.Funding)
			oiBase, _ = parseFloatStrict(c.OpenInterest)
			if prevPx > 0 && markPx > 0 {
				chgPct = ((markPx - prevPx) / prevPx) * 100.0
			}
		}
		lotSize := 0.0
		if u.SzDecimals >= 0 && u.SzDecimals <= 12 {
			lotSize = math.Pow10(-u.SzDecimals)
		}
		assetIdx := i
		if isHip3 {
			assetIdx = 100000 + dexIndex*10000 + i
		}
		cat := classifyHyperliquidCategory(dex, base, false)
		assetClass := "crypto_perp"
		if cat == "tradfi" {
			assetClass = "tradfi_perp"
		}
		strict := !isHip3 || strings.EqualFold(dex, "xyz")
		out = append(out, Instrument{
			Venue:        venue,
			Symbol:       coinID,
			CoinID:       coinID,
			Base:         base,
			Quote:        "USDC",
			AssetClass:   assetClass,
			LotSize:      lotSize,
			MaxLeverage:  float64(u.MaxLeverage),
			MarkPrice:    markPx,
			OraclePrice:  oraclePx,
			PrevDayPrice: prevPx,
			Change24hPct: chgPct,
			Volume24hUSD: dayVol,
			Maintenance:  bands, FundingKnown: known, FundingRate: funding,
			Funding8hRate:   funding * 8,
			OpenInterestUSD: oiBase * markPx,
			SzDecimals:      u.SzDecimals,
			AssetIndex:      assetIdx,
			IsSpot:          false,
			OnlyIsolated:    u.OnlyIsolated,
			Dex:             strings.ToLower(dex),
			Category:        cat,
			IsHip3:          isHip3,
			Strict:          strict,
			UpdatedAt:       nowSec,
		})
	}
	return out, nil
}

func parseHyperliquidSpotMetaAndAssetCtxsForVenue(venue string, raw []byte, nowSec int64) ([]Instrument, error) {
	var tuple [2]json.RawMessage
	if err := json.Unmarshal(raw, &tuple); err != nil {
		return nil, err
	}
	var spotMeta struct {
		Tokens []struct {
			Name        string `json:"name"`
			SzDecimals  int    `json:"szDecimals"`
			Index       int    `json:"index"`
			IsCanonical bool   `json:"isCanonical"`
		} `json:"tokens"`
		Universe []struct {
			Name        string `json:"name"`
			Tokens      []int  `json:"tokens"`
			Index       int    `json:"index"`
			IsCanonical bool   `json:"isCanonical"`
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
		name        string
		szDecimals  int
		isCanonical bool
	}, len(spotMeta.Tokens))
	for i, tk := range spotMeta.Tokens {
		idx := tk.Index
		if idx == 0 && i > 0 {
			idx = i
		}
		tokenByIdx[idx] = struct {
			name        string
			szDecimals  int
			isCanonical bool
		}{name: strings.TrimSpace(tk.Name), szDecimals: tk.SzDecimals, isCanonical: tk.IsCanonical}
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
		strict := u.IsCanonical || coinID == "PURR/USDC" || coinID == "@107"
		if len(u.Tokens) >= 2 {
			if bt, ok := tokenByIdx[u.Tokens[0]]; ok && bt.name != "" {
				baseSym = bt.name
				szDec = bt.szDecimals
				if bt.isCanonical {
					strict = true
				}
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
			Venue:        venue,
			Symbol:       displaySym,
			CoinID:       coinID,
			Base:         baseSym,
			Quote:        quoteSym,
			AssetClass:   "crypto_spot",
			Category:     "crypto",
			LotSize:      lotSize,
			MaxLeverage:  1,
			MarkPrice:    markPx,
			PrevDayPrice: prevPx,
			Change24hPct: chgPct,
			Volume24hUSD: dayVol,
			SzDecimals:   szDec,
			AssetIndex:   10000 + u.Index,
			IsSpot:       true,
			Strict:       strict,
			UpdatedAt:    nowSec,
		})
	}
	return out, nil
}

func fixtureHyperliquidCatalog(nowSec int64) []Instrument {
	return []Instrument{
		{Venue: VenueHyperliquid, Symbol: "BTC", CoinID: "BTC", Base: "BTC", Quote: "USDC", AssetClass: "crypto_perp", Category: "crypto", TickSize: 1.0, LotSize: 0.00001, MaxLeverage: 40, MarkPrice: 96420, OraclePrice: 96410, PrevDayPrice: 94850, Change24hPct: 1.655, Volume24hUSD: 1_820_000_000, FundingRate: 0.0000125, Funding8hRate: 0.0001, OpenInterestUSD: 940_000_000, SzDecimals: 5, AssetIndex: 0, Strict: true, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "ETH", CoinID: "ETH", Base: "ETH", Quote: "USDC", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.1, LotSize: 0.0001, MaxLeverage: 25, MarkPrice: 3420.5, OraclePrice: 3419.8, PrevDayPrice: 3350.0, Change24hPct: 2.104, Volume24hUSD: 760_000_000, FundingRate: 0.000010, Funding8hRate: 0.00008, OpenInterestUSD: 410_000_000, SzDecimals: 4, AssetIndex: 1, Strict: true, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "xyz:XYZ100", CoinID: "xyz:XYZ100", Base: "XYZ100", Quote: "USDC", AssetClass: "tradfi_perp", Category: "tradfi", Dex: "xyz", IsHip3: true, TickSize: 1.0, LotSize: 0.0001, MaxLeverage: 30, MarkPrice: 26659, OraclePrice: 26650, PrevDayPrice: 26464, Change24hPct: 0.73, Volume24hUSD: 372_294_254, FundingRate: 0.00000625, Funding8hRate: 0.00005, OpenInterestUSD: 342_650_027, SzDecimals: 4, AssetIndex: 110000, Strict: true, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "xyz:NVDA", CoinID: "xyz:NVDA", Base: "NVDA", Quote: "USDC", AssetClass: "tradfi_perp", Category: "tradfi", Dex: "xyz", IsHip3: true, TickSize: 0.01, LotSize: 0.001, MaxLeverage: 10, MarkPrice: 130.75, OraclePrice: 130.72, PrevDayPrice: 130.50, Change24hPct: 0.19, Volume24hUSD: 278_769_129, FundingRate: 0.000040375, Funding8hRate: 0.000323, OpenInterestUSD: 392_328_344, SzDecimals: 3, AssetIndex: 110002, Strict: true, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "SOL", CoinID: "SOL", Base: "SOL", Quote: "USDC", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.01, LotSize: 0.01, MaxLeverage: 20, MarkPrice: 214.8, OraclePrice: 214.7, PrevDayPrice: 208.1, Change24hPct: 3.22, Volume24hUSD: 520_000_000, FundingRate: 0.000015, Funding8hRate: 0.00012, OpenInterestUSD: 280_000_000, SzDecimals: 2, AssetIndex: 5, Strict: true, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "kPEPE", CoinID: "kPEPE", Base: "kPEPE", Quote: "USDC", AssetClass: "crypto_perp", Category: "crypto", TickSize: 0.0001, LotSize: 1, MaxLeverage: 10, MarkPrice: 0.02145, OraclePrice: 0.02144, PrevDayPrice: 0.0205, Change24hPct: 4.63, Volume24hUSD: 95_000_000, FundingRate: 0.00002, Funding8hRate: 0.00016, OpenInterestUSD: 42_000_000, SzDecimals: 0, AssetIndex: 12, Strict: true, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "PURR/USDC", CoinID: "PURR/USDC", Base: "PURR", Quote: "USDC", AssetClass: "crypto_spot", Category: "crypto", LotSize: 1, MaxLeverage: 1, MarkPrice: 0.245, PrevDayPrice: 0.23, Change24hPct: 6.52, Volume24hUSD: 18_500_000, SzDecimals: 0, AssetIndex: 10000, IsSpot: true, Strict: true, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "HYPE/USDC", CoinID: "@107", Base: "HYPE", Quote: "USDC", AssetClass: "crypto_spot", Category: "crypto", LotSize: 0.01, MaxLeverage: 1, MarkPrice: 26.4, PrevDayPrice: 25.1, Change24hPct: 5.18, Volume24hUSD: 240_000_000, SzDecimals: 2, AssetIndex: 10107, IsSpot: true, Strict: true, UpdatedAt: nowSec},
	}
}

func (s *Service) listHyperliquidInstrumentsForVenue(ctx context.Context, venue string) ([]Instrument, error) {
	if venue != VenueHyperliquidTestnet {
		venue = VenueHyperliquid
	}
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		items := fixtureHyperliquidCatalog(nowSec)
		if venue != VenueHyperliquid {
			for i := range items {
				items[i].Venue = venue
			}
		}
		return items, nil
	}
	cacheKey := hlCatalogCacheKey(venue)
	infoURL := hlInfoURLForVenue(venue)
	catalog, err := s.hlCatalogCache.load(ctx, s.flight, cacheKey, func(ctx context.Context) (hlCatalog, error) {
		fCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		rawPerp, pErr := s.client.postJSON(fCtx, infoURL, []byte(`{"type":"metaAndAssetCtxs"}`))
		if pErr != nil {
			return hlCatalog{}, pErr
		}
		perps, pErr := parseHyperliquidMetaAndAssetCtxsForVenue(venue, rawPerp, nowSec)
		if pErr != nil || len(perps) == 0 {
			if pErr == nil {
				pErr = errors.New("empty Hyperliquid perp catalog")
			}
			return hlCatalog{}, pErr
		}
		combined := make([]Instrument, 0, len(perps)+160)
		combined = append(combined, perps...)

		var names []string
		var mu sync.Mutex
		var wg sync.WaitGroup

		wg.Add(1)
		go func() {
			defer wg.Done()
			if rawSpot, sErr := s.client.postJSON(fCtx, infoURL, []byte(`{"type":"spotMetaAndAssetCtxs"}`)); sErr == nil {
				if spots, spErr := parseHyperliquidSpotMetaAndAssetCtxsForVenue(venue, rawSpot, nowSec); spErr == nil && len(spots) > 0 {
					mu.Lock()
					combined = append(combined, spots...)
					mu.Unlock()
				}
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			dexs := s.trackedHyperliquidDexs(fCtx, venue)
			names = hlDexNames(dexs)
			sem := make(chan struct{}, 4)
			var dexWg sync.WaitGroup
			for _, dex := range dexs {
				d := dex
				dexWg.Add(1)
				go func() {
					defer dexWg.Done()
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-fCtx.Done():
						return
					}
					body, _ := json.Marshal(map[string]any{"type": "metaAndAssetCtxs", "dex": d.Name})
					if rawHip3, hErr := s.client.postJSON(fCtx, infoURL, body); hErr == nil {
						if hip3Items, hpErr := parseHyperliquidHip3MetaAndAssetCtxsForVenue(venue, d.Name, d.Index, rawHip3, nowSec); hpErr == nil && len(hip3Items) > 0 {
							mu.Lock()
							combined = append(combined, hip3Items...)
							mu.Unlock()
						}
					}
				}()
			}
			dexWg.Wait()
		}()

		wg.Wait()
		sort.SliceStable(combined, func(i, j int) bool {
			return combined[i].Volume24hUSD > combined[j].Volume24hUSD
		})
		catalog := hlCatalog{items: combined, dexNames: names}
		s.hlCatalogCache.set(cacheKey, catalog, hlCatalogTTL)
		return catalog, nil
	})
	return catalog.items, err
}

func matchHyperliquidInstrumentCoin(items []Instrument, clean string) (string, bool) {
	perpTrim := strings.TrimSuffix(strings.TrimSuffix(clean, "-PERP"), "-perp")
	perpTrim = strings.TrimSuffix(strings.TrimSuffix(perpTrim, "-USDC"), "-usdc")
	for _, it := range items {
		if strings.EqualFold(it.CoinID, clean) ||
			strings.EqualFold(it.Symbol, clean) ||
			strings.EqualFold(it.CoinID, perpTrim) ||
			strings.EqualFold(it.Symbol, perpTrim) ||
			(!it.IsSpot && !it.IsHip3 && strings.EqualFold(it.Base, perpTrim)) {
			if it.CoinID != "" {
				return it.CoinID, true
			}
			return it.Symbol, true
		}
	}
	return "", false
}

func (s *Service) resolveHyperliquidCoinForVenue(ctx context.Context, venue, symbol string) string {
	if venue != VenueHyperliquidTestnet {
		venue = VenueHyperliquid
	}
	clean := strings.TrimSpace(symbol)
	if clean == "" || strings.HasPrefix(clean, "@") {
		return clean
	}
	cacheKey := hlCatalogCacheKey(venue)
	if s.hlCatalogCache != nil {
		if hit, ok := s.hlCatalogCache.get(cacheKey); ok && len(hit.items) > 0 {
			if coin, found := matchHyperliquidInstrumentCoin(hit.items, clean); found {
				return coin
			}
		}
	}
	if strings.Contains(clean, "/") || strings.Contains(clean, ":") || strings.HasPrefix(strings.ToLower(clean), "k") {
		if items, err := s.listHyperliquidInstrumentsForVenue(ctx, venue); err == nil && len(items) > 0 {
			if coin, found := matchHyperliquidInstrumentCoin(items, clean); found {
				return coin
			}
		}
	}
	return venueQuerySymbol(venue, clean)
}

// Share only overlapping discovery reads for the same network and quota class.
// The catalog needs original provider indexes, so consumers treat entries as read-only.
func (s *Service) trackedHyperliquidDexs(ctx context.Context, venue string) []hlPerpDexEntry {
	key := "perpDexs:" + venue
	if ctx.Value(displayRead{}) == true {
		key += ":display"
	}
	result, _ := s.flight.Do(ctx, key, func(shared context.Context) (any, error) {
		raw, err := s.client.postJSON(shared, hlInfoURLForVenue(venue), []byte(`{"type":"perpDexs"}`))
		if err != nil {
			return nil, err
		}
		entries, err := parseHyperliquidPerpDexs(raw)
		if err != nil {
			return nil, err
		}
		return selectTrackedHyperliquidPerpDexs(entries, venue == VenueHyperliquidTestnet), nil
	})
	entries, _ := result.([]hlPerpDexEntry)
	return entries
}

// A fallback subscription is useful but cannot establish snapshot coverage.
func (s *Service) listHyperliquidPerpDexNames(ctx context.Context, venue string) ([]string, bool) {
	if s == nil {
		return nil, false
	}
	if venue != VenueHyperliquidTestnet {
		venue = VenueHyperliquid
	}
	if hit, ok := s.hlCatalogCache.get(hlCatalogCacheKey(venue)); ok && len(hit.dexNames) > 0 {
		return slices.Clone(hit.dexNames), true
	}
	if !s.fixtureMode && s.client != nil {
		qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if names := hlDexNames(s.trackedHyperliquidDexs(qCtx, venue)); len(names) > 0 {
			return names, true
		}
	}
	return []string{"xyz"}, false
}

func hlDexNames(entries []hlPerpDexEntry) []string {
	seen := make(map[string]struct{}, len(entries))
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		name := strings.TrimSpace(e.Name)
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok || name == "" {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

const maxTrackedHyperliquidPerpDexs = 16

var canonicalHyperliquidPerpDexPriority = []string{
	"xyz", "flx", "vntl", "hyna", "km", "abcd", "cash", "para", "mkts", "io",
}

// selectTrackedHyperliquidPerpDexs bounds HIP-3 fan-out while preserving exact L1 dex Index values.
// Hyperliquid Testnet hosts 250+ permissionless test DEXes that would otherwise trigger HTTP 429 storms.
func selectTrackedHyperliquidPerpDexs(all []hlPerpDexEntry, isTestnet bool) []hlPerpDexEntry {
	if len(all) <= maxTrackedHyperliquidPerpDexs {
		out := make([]hlPerpDexEntry, len(all))
		copy(out, all)
		return out
	}
	byLower := make(map[string]hlPerpDexEntry, len(all))
	for _, entry := range all {
		k := strings.ToLower(strings.TrimSpace(entry.Name))
		if k != "" {
			if _, exists := byLower[k]; !exists {
				byLower[k] = entry
			}
		}
	}
	out := make([]hlPerpDexEntry, 0, maxTrackedHyperliquidPerpDexs)
	picked := make(map[string]struct{}, maxTrackedHyperliquidPerpDexs)
	for _, pref := range canonicalHyperliquidPerpDexPriority {
		if entry, ok := byLower[pref]; ok {
			out = append(out, entry)
			picked[pref] = struct{}{}
		}
	}
	if isTestnet {
		if len(out) > 0 {
			return out
		}
		if len(all) > 4 {
			return append([]hlPerpDexEntry(nil), all[:4]...)
		}
		return append([]hlPerpDexEntry(nil), all...)
	}
	for _, entry := range all {
		if len(out) >= maxTrackedHyperliquidPerpDexs {
			break
		}
		k := strings.ToLower(strings.TrimSpace(entry.Name))
		if _, ok := picked[k]; ok {
			continue
		}
		picked[k] = struct{}{}
		out = append(out, entry)
	}
	return out
}

// ResolveSymbolAliases returns known non-blocking RAM symbol aliases (e.g. "@107" <-> "HYPE/USDC")
// for a venue/symbol pair from cached catalogs without performing network I/O.
func (s *Service) ResolveSymbolAliases(venue, symbol string) []string {
	clean := strings.TrimSpace(symbol)
	if clean == "" {
		return nil
	}
	out := []string{clean}
	if s == nil {
		return out
	}
	normVenue, err := NormalizeVenue(venue)
	if err != nil || (normVenue != VenueHyperliquid && normVenue != VenueHyperliquidTestnet) {
		return out
	}
	var items []Instrument
	if s.hlCatalogCache != nil {
		if hit, ok := s.hlCatalogCache.get(hlCatalogCacheKey(normVenue)); ok && len(hit.items) > 0 {
			items = hit.items
		} else if normVenue == VenueHyperliquidTestnet {
			if hitMain, ok := s.hlCatalogCache.get(hlCatalogCacheKey(VenueHyperliquid)); ok && len(hitMain.items) > 0 {
				items = hitMain.items
			}
		}
	}
	if len(items) == 0 && s.fixtureMode {
		items = fixtureHyperliquidCatalog(s.now().UTC().Unix())
	}
	if len(items) == 0 {
		return out
	}
	perpTrim := strings.TrimSuffix(strings.TrimSuffix(clean, "-PERP"), "-perp")
	perpTrim = strings.TrimSuffix(strings.TrimSuffix(perpTrim, "-USDC"), "-usdc")
	seen := map[string]struct{}{strings.ToUpper(clean): {}}
	add := func(cand string) {
		c := strings.TrimSpace(cand)
		if c == "" {
			return
		}
		key := strings.ToUpper(c)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, c)
	}
	for _, it := range items {
		if strings.EqualFold(it.CoinID, clean) ||
			strings.EqualFold(it.Symbol, clean) ||
			strings.EqualFold(it.CoinID, perpTrim) ||
			strings.EqualFold(it.Symbol, perpTrim) {
			add(it.Symbol)
			add(it.CoinID)
			break
		}
	}
	return out
}
