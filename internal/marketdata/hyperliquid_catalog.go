package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const hlCatalogTTL = 15 * time.Second

type hlPerpDexEntry struct {
	Name     string `json:"name"`
	FullName string `json:"fullName"`
	Index    int    `json:"-"`
}

func classifyHyperliquidCategory(dex, coin string, isSpot, isOutcome bool) string {
	if isOutcome {
		return "outcome"
	}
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

func parseHyperliquidMetaAndAssetCtxs(raw []byte, nowSec int64) ([]Instrument, error) {
	return parseHyperliquidPerpUniverseAndCtxs(raw, nowSec, "", 0)
}

func parseHyperliquidHip3MetaAndAssetCtxs(dex string, dexIndex int, raw []byte, nowSec int64) ([]Instrument, error) {
	return parseHyperliquidPerpUniverseAndCtxs(raw, nowSec, strings.TrimSpace(dex), dexIndex)
}

func parseHyperliquidPerpUniverseAndCtxs(raw []byte, nowSec int64, dex string, dexIndex int) ([]Instrument, error) {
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
		assetIdx := i
		if isHip3 {
			assetIdx = 100000 + dexIndex*10000 + i
		}
		cat := classifyHyperliquidCategory(dex, base, false, false)
		assetClass := "crypto_perp"
		if cat == "tradfi" {
			assetClass = "tradfi_perp"
		}
		strict := !isHip3 || strings.EqualFold(dex, "xyz")
		out = append(out, Instrument{
			Venue:           VenueHyperliquid,
			Symbol:          coinID,
			CoinID:          coinID,
			Base:            base,
			Quote:           "USDC",
			AssetClass:      assetClass,
			LotSize:         lotSize,
			MaxLeverage:     float64(u.MaxLeverage),
			MarkPrice:       markPx,
			OraclePrice:     oraclePx,
			PrevDayPrice:    prevPx,
			Change24hPct:    chgPct,
			Volume24hUSD:    dayVol,
			FundingRate:     funding,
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

func parseHyperliquidSpotMetaAndAssetCtxs(raw []byte, nowSec int64) ([]Instrument, error) {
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
			Venue:        VenueHyperliquid,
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

func formatOutcomeDisplayName(rawName, desc, sideName string, outcomeID int) string {
	sideClean := strings.TrimPrefix(strings.TrimSpace(sideName), "template:")
	if sideClean == "" {
		sideClean = "Outcome"
	}
	fields := make(map[string]string)
	for _, part := range strings.Split(desc, "|") {
		kv := strings.SplitN(part, ":", 2)
		if len(kv) == 2 {
			fields[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	title := strings.TrimPrefix(strings.TrimSpace(rawName), "template:")
	switch {
	case fields["perp"] != "" && fields["target"] != "":
		title = fmt.Sprintf("%s > %s", fields["perp"], fields["target"])
	case fields["perp"] != "" && fields["high"] != "" && fields["low"] != "":
		title = fmt.Sprintf("%s %s-%s", fields["perp"], fields["low"], fields["high"])
	case fields["participant"] != "":
		title = fields["participant"]
	case title == "":
		title = fmt.Sprintf("OUTCOME-%d", outcomeID)
	}
	return fmt.Sprintf("%s (%s)", title, sideClean)
}

func parseHyperliquidOutcomeMeta(raw []byte, nowSec int64) ([]Instrument, error) {
	var payload struct {
		Outcomes []struct {
			Outcome     int    `json:"outcome"`
			Name        string `json:"name"`
			Description string `json:"description"`
			QuoteToken  string `json:"quoteToken"`
			SideSpecs   []struct {
				Name string `json:"name"`
			} `json:"sideSpecs"`
		} `json:"outcomes"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	out := make([]Instrument, 0, len(payload.Outcomes)*2)
	for _, o := range payload.Outcomes {
		if o.Outcome <= 0 && o.Name == "" {
			continue
		}
		quote := strings.TrimSpace(o.QuoteToken)
		if quote == "" {
			quote = "USDC"
		}
		sides := o.SideSpecs
		if len(sides) == 0 {
			sides = []struct {
				Name string `json:"name"`
			}{{Name: "Yes"}, {Name: "No"}}
		}
		for sideIdx, sp := range sides {
			if sideIdx > 1 {
				break
			}
			encoding := 10*o.Outcome + sideIdx
			coinID := fmt.Sprintf("#%d", encoding)
			label := formatOutcomeDisplayName(o.Name, o.Description, sp.Name, o.Outcome)
			out = append(out, Instrument{
				Venue:       VenueHyperliquid,
				Symbol:      label,
				CoinID:      coinID,
				Base:        label,
				Quote:       quote,
				AssetClass:  "outcome",
				Category:    "outcome",
				Dex:         "out",
				LotSize:     1,
				MaxLeverage: 1,
				SzDecimals:  0,
				AssetIndex:  100_000_000 + encoding,
				IsOutcome:   true,
				Strict:      false,
				UpdatedAt:   nowSec,
			})
		}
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
		{Venue: VenueHyperliquid, Symbol: "BTC > 100000 (Yes)", CoinID: "#538920", Base: "BTC > 100000 (Yes)", Quote: "USDC", AssetClass: "outcome", Category: "outcome", Dex: "out", LotSize: 1, MaxLeverage: 1, MarkPrice: 0.54, PrevDayPrice: 0.50, Change24hPct: 8.0, Volume24hUSD: 4_200_000, OpenInterestUSD: 1_900_000, SzDecimals: 0, AssetIndex: 100538920, IsOutcome: true, Strict: false, UpdatedAt: nowSec},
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
		combined := make([]Instrument, 0, len(perps)+160)
		combined = append(combined, perps...)

		var mu sync.Mutex
		var wg sync.WaitGroup

		wg.Add(1)
		go func() {
			defer wg.Done()
			if rawSpot, sErr := s.client.postJSON(fCtx, "https://api.hyperliquid.xyz/info", []byte(`{"type":"spotMetaAndAssetCtxs"}`)); sErr == nil {
				if spots, spErr := parseHyperliquidSpotMetaAndAssetCtxs(rawSpot, nowSec); spErr == nil && len(spots) > 0 {
					mu.Lock()
					combined = append(combined, spots...)
					mu.Unlock()
				}
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			rawDexs, dErr := s.client.postJSON(fCtx, "https://api.hyperliquid.xyz/info", []byte(`{"type":"perpDexs"}`))
			if dErr != nil {
				return
			}
			dexs, pdErr := parseHyperliquidPerpDexs(rawDexs)
			if pdErr != nil || len(dexs) == 0 {
				return
			}
			var dexWg sync.WaitGroup
			for _, dex := range dexs {
				d := dex
				dexWg.Add(1)
				go func() {
					defer dexWg.Done()
					body, _ := json.Marshal(map[string]any{"type": "metaAndAssetCtxs", "dex": d.Name})
					if rawHip3, hErr := s.client.postJSON(fCtx, "https://api.hyperliquid.xyz/info", body); hErr == nil {
						if hip3Items, hpErr := parseHyperliquidHip3MetaAndAssetCtxs(d.Name, d.Index, rawHip3, nowSec); hpErr == nil && len(hip3Items) > 0 {
							mu.Lock()
							combined = append(combined, hip3Items...)
							mu.Unlock()
						}
					}
				}()
			}
			dexWg.Wait()
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			if rawOut, oErr := s.client.postJSON(fCtx, "https://api.hyperliquid.xyz/info", []byte(`{"type":"outcomeMeta"}`)); oErr == nil {
				if outcomes, omErr := parseHyperliquidOutcomeMeta(rawOut, nowSec); omErr == nil && len(outcomes) > 0 {
					if len(outcomes) > 64 {
						outcomes = outcomes[:64]
					}
					mu.Lock()
					combined = append(combined, outcomes...)
					mu.Unlock()
				}
			}
		}()

		wg.Wait()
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

// resolveHyperliquidCoin maps user inputs ("kpepe", "BTC-PERP", "BTC-USDC", "HYPE/USDC", "@107", "xyz:XYZ100", "#538920")
// to the exact Hyperliquid upstream coin key ("kPEPE", "BTC", "@107", "xyz:XYZ100", "#538920").
func (s *Service) resolveHyperliquidCoin(ctx context.Context, symbol string) string {
	clean := strings.TrimSpace(symbol)
	if clean == "" || strings.HasPrefix(clean, "@") || strings.HasPrefix(clean, "#") {
		return clean
	}
	if s.hlCatalogCache != nil {
		if hit, ok := s.hlCatalogCache.get("hl:catalog"); ok && len(hit) > 0 {
			if coin, found := matchHyperliquidInstrumentCoin(hit, clean); found {
				return coin
			}
		}
	}
	if strings.Contains(clean, "/") || strings.Contains(clean, ":") || strings.HasPrefix(strings.ToLower(clean), "k") {
		if items, err := s.listHyperliquidInstruments(ctx); err == nil && len(items) > 0 {
			if coin, found := matchHyperliquidInstrumentCoin(items, clean); found {
				return coin
			}
		}
	}
	return venueQuerySymbol(VenueHyperliquid, clean)
}
