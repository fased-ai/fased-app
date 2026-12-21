package marketdata

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// HyperliquidVaultEntry describes a public Hyperliquid vault (including HLP).
type HyperliquidVaultEntry struct {
	Name         string  `json:"name"`
	VaultAddress string  `json:"vaultAddress"`
	Leader       string  `json:"leader,omitempty"`
	TVLUSD       float64 `json:"tvlUsd"`
	APRPct       float64 `json:"aprPct"`
	PnL30dUSD    float64 `json:"pnl30dUsd"`
	Followers    int     `json:"followers,omitempty"`
	IsHLP        bool    `json:"isHlp,omitempty"`
}

// HyperliquidIntelSnapshot combines top trader cohorts and top HL vaults/HLP stats.
type HyperliquidIntelSnapshot struct {
	Window    string                  `json:"window"`
	Cohorts   CohortSnapshot          `json:"cohorts"`
	Vaults    []HyperliquidVaultEntry `json:"vaults"`
	TotalTVL  float64                 `json:"totalTvlUsd"`
	Source    string                  `json:"source"`
	Fixture   bool                    `json:"fixture,omitempty"`
	UpdatedAt int64                   `json:"updatedAt"`
}

// DeFiChainEntry summarizes TVL and flows for a major chain from DeFiLlama.
type DeFiChainEntry struct {
	Name        string  `json:"name"`
	TokenSymbol string  `json:"tokenSymbol,omitempty"`
	TVLUSD      float64 `json:"tvlUsd"`
	SharePct    float64 `json:"sharePct"`
}

// DeFiProtocolEntry summarizes a top DeFi protocol from DeFiLlama.
type DeFiProtocolEntry struct {
	Name        string  `json:"name"`
	Symbol      string  `json:"symbol,omitempty"`
	Category    string  `json:"category,omitempty"`
	Chain       string  `json:"chain,omitempty"`
	TVLUSD      float64 `json:"tvlUsd"`
	Change1dPct float64 `json:"change1dPct"`
	Change7dPct float64 `json:"change7dPct"`
}

// DeFiStablecoinEntry summarizes circulating supply and weekly change for major stablecoins.
type DeFiStablecoinEntry struct {
	Name        string  `json:"name"`
	Symbol      string  `json:"symbol"`
	PegType     string  `json:"pegType,omitempty"`
	SupplyUSD   float64 `json:"supplyUsd"`
	Change7dPct float64 `json:"change7dPct"`
}

// DeFiDexVolumeEntry summarizes 24h & 7d DEX volume from DeFiLlama /overview/dexs.
type DeFiDexVolumeEntry struct {
	Name        string  `json:"name"`
	Volume24h   float64 `json:"volume24hUsd"`
	Volume7d    float64 `json:"volume7dUsd"`
	Change1dPct float64 `json:"change1dPct"`
}

// DeFiFeeProtocolEntry summarizes 24h protocol fee/revenue generation from DeFiLlama /overview/fees.
type DeFiFeeProtocolEntry struct {
	Name        string  `json:"name"`
	Category    string  `json:"category,omitempty"`
	Fees24hUSD  float64 `json:"fees24hUsd"`
	Fees7dUSD   float64 `json:"fees7dUsd"`
	Change1dPct float64 `json:"change1dPct"`
}

// DeFiStablecoinPoint tracks historical global stablecoin supply from stablecoins.llama.fi/stablecoincharts/all.
type DeFiStablecoinPoint struct {
	Time      int64   `json:"time"`
	SupplyUSD float64 `json:"supplyUsd"`
}

// DeFiLlamaIntelSnapshot bundles chain TVL, top protocols, stablecoin supply/history, DEX volumes, and protocol fees.
type DeFiLlamaIntelSnapshot struct {
	TotalTVLUSD       float64                `json:"totalTvlUsd"`
	TotalStableUSD    float64                `json:"totalStableUsd"`
	DexVolume24hUSD   float64                `json:"dexVolume24hUsd,omitempty"`
	DexVolume7dUSD    float64                `json:"dexVolume7dUsd,omitempty"`
	Fees24hUSD        float64                `json:"fees24hUsd,omitempty"`
	Chains            []DeFiChainEntry       `json:"chains"`
	Protocols         []DeFiProtocolEntry    `json:"protocols"`
	Stablecoins       []DeFiStablecoinEntry  `json:"stablecoins"`
	TopDexes          []DeFiDexVolumeEntry   `json:"topDexes,omitempty"`
	TopFeeProtocols   []DeFiFeeProtocolEntry `json:"topFeeProtocols,omitempty"`
	StablecoinHistory []DeFiStablecoinPoint  `json:"stablecoinHistory,omitempty"`
	Source            string                 `json:"source"`
	Fixture           bool                   `json:"fixture,omitempty"`
	UpdatedAt         int64                  `json:"updatedAt"`
}

// EconomicCalendarEvent represents a scheduled macro catalyst rendered on charts and Task risk gates.
type EconomicCalendarEvent struct {
	ID         string `json:"id"`
	Time       int64  `json:"time"` // Unix seconds UTC
	ShortLabel string `json:"shortLabel"`
	Title      string `json:"title"`
	Country    string `json:"country"`
	Category   string `json:"category"`
	Impact     string `json:"impact"` // high | medium | low
	Forecast   string `json:"forecast,omitempty"`
	Previous   string `json:"previous,omitempty"`
}

// EconomicCalendarSnapshot holds upcoming and recent macro calendar catalysts.
type EconomicCalendarSnapshot struct {
	Events    []EconomicCalendarEvent `json:"events"`
	Days      int                     `json:"days"`
	Source    string                  `json:"source"`
	Fixture   bool                    `json:"fixture,omitempty"`
	UpdatedAt int64                   `json:"updatedAt"`
}

// PerpsMatrixRow represents a Velo-style perpetuals market summary row.
type PerpsMatrixRow struct {
	Venue           string  `json:"venue"`
	Symbol          string  `json:"symbol"`
	Base            string  `json:"base"`
	MarkPrice       float64 `json:"markPrice"`
	OraclePrice     float64 `json:"oraclePrice"`
	Change24hPct    float64 `json:"change24hPct"`
	FundingRate8h   float64 `json:"fundingRate8h"`
	FundingAPRPct   float64 `json:"fundingAprPct"`
	OpenInterestUSD float64 `json:"openInterestUsd"`
	Volume24hUSD    float64 `json:"volume24hUsd"`
	BasisBps        float64 `json:"basisBps"`
	OIToVolRatio    float64 `json:"oiToVolRatio"`
}

// PerpsMatrixSnapshot bundles sorted top perpetuals contracts.
type PerpsMatrixSnapshot struct {
	Rows           []PerpsMatrixRow `json:"rows"`
	TotalOIUSD     float64          `json:"totalOiUsd"`
	TotalVolumeUSD float64          `json:"totalVolumeUsd"`
	AvgFundingAPR  float64          `json:"avgFundingApr"`
	Source         string           `json:"source"`
	Fixture        bool             `json:"fixture,omitempty"`
	UpdatedAt      int64            `json:"updatedAt"`
}

// ScreenerAsset represents a Finviz-style heatmap / screener tile.
type ScreenerAsset struct {
	Symbol       string  `json:"symbol"`
	Name         string  `json:"name"`
	Sector       string  `json:"sector"`
	Price        float64 `json:"price"`
	Change24hPct float64 `json:"change24hPct"`
	VolumeUSD    float64 `json:"volumeUsd"`
	Weight       float64 `json:"weight"`
	Venue        string  `json:"venue,omitempty"`
	ChartSymbol  string  `json:"chartSymbol,omitempty"`
}

// ScreenerSectorSummary aggregates performance by sector.
type ScreenerSectorSummary struct {
	Sector       string  `json:"sector"`
	AvgChangePct float64 `json:"avgChangePct"`
	VolumeUSD    float64 `json:"volumeUsd"`
	Count        int     `json:"count"`
}

// ScreenerHeatmapSnapshot returns grouped sector heatmaps + top movers.
type ScreenerHeatmapSnapshot struct {
	Sectors   []ScreenerSectorSummary `json:"sectors"`
	Assets    []ScreenerAsset         `json:"assets"`
	Source    string                  `json:"source"`
	Fixture   bool                    `json:"fixture,omitempty"`
	UpdatedAt int64                   `json:"updatedAt"`
}

// LiqMapBucket holds estimated + realized long vs short liquidation cluster volume at a discrete price level.
type LiqMapBucket struct {
	Price               float64 `json:"price"`
	LongLiqUSD          float64 `json:"longLiqUsd"`
	ShortLiqUSD         float64 `json:"shortLiqUsd"`
	RealizedLongLiqUSD  float64 `json:"realizedLongLiqUsd,omitempty"`
	RealizedShortLiqUSD float64 `json:"realizedShortLiqUsd,omitempty"`
	RealizedCount       int     `json:"realizedCount,omitempty"`
	TierLabel           string  `json:"tierLabel,omitempty"` // 5x | 10x | 25x | 50x | 100x
	Swept               bool    `json:"swept,omitempty"`
	Intensity           float64 `json:"intensity,omitempty"` // 0..1 normalized magnet heat
}

// EstimatedLiqMapSnapshot models aggregated cross-exchange liquidation heatmap clusters + realized force orders.
type EstimatedLiqMapSnapshot struct {
	Venue            string         `json:"venue"`
	Symbol           string         `json:"symbol"`
	MarkPrice        float64        `json:"markPrice"`
	OpenInterestUSD  float64        `json:"openInterestUsd"`
	ActiveVenues     int            `json:"activeVenues,omitempty"`
	FundingWeighted  float64        `json:"fundingWeighted,omitempty"`
	LongBiasPct      float64        `json:"longBiasPct,omitempty"`
	TotalLongLiqUSD  float64        `json:"totalLongLiqUsd"`
	TotalShortLiqUSD float64        `json:"totalShortLiqUsd"`
	RealizedLiqUSD   float64        `json:"realizedLiqUsd,omitempty"`
	RealizedCount    int            `json:"realizedCount,omitempty"`
	MaxBucketUSD     float64        `json:"maxBucketUsd"`
	BucketStep       float64        `json:"bucketStep,omitempty"`
	Buckets          []LiqMapBucket `json:"buckets"`
	Source           string         `json:"source"`
	Fixture          bool           `json:"fixture,omitempty"`
	UpdatedAt        int64          `json:"updatedAt"`
}

// SeasonalityHourCell aggregates return statistics by weekday (0=Mon..6=Sun) and 4h UTC block.
type SeasonalityHourCell struct {
	Weekday    int     `json:"weekday"` // 0=Mon .. 6=Sun
	DayLabel   string  `json:"dayLabel"`
	BlockStart int     `json:"blockStart"` // 0, 4, 8, 12, 16, 20
	BlockLabel string  `json:"blockLabel"`
	AvgRetBps  float64 `json:"avgRetBps"`
	WinRatePct float64 `json:"winRatePct"`
	Samples    int     `json:"samples"`
}

// SeasonalityMonthCell aggregates average return and win rate by calendar month (1..12).
type SeasonalityMonthCell struct {
	Month      int     `json:"month"` // 1..12
	Label      string  `json:"label"`
	AvgRetPct  float64 `json:"avgRetPct"`
	WinRatePct float64 `json:"winRatePct"`
	Samples    int     `json:"samples"`
}

// SeasonalitySnapshot provides Day-of-Week x UTC block + Monthly return seasonality.
type SeasonalitySnapshot struct {
	Venue     string                 `json:"venue"`
	Symbol    string                 `json:"symbol"`
	Hourly    []SeasonalityHourCell  `json:"hourly"`
	Monthly   []SeasonalityMonthCell `json:"monthly"`
	Source    string                 `json:"source"`
	Fixture   bool                   `json:"fixture,omitempty"`
	UpdatedAt int64                  `json:"updatedAt"`
}

// GetHyperliquidIntel returns Hyperliquid public trader cohorts paired with top vaults (including HLP).
func (s *Service) GetHyperliquidIntel(ctx context.Context, window string) (HyperliquidIntelSnapshot, error) {
	w, err := NormalizeCohortWindow(window)
	if err != nil {
		return HyperliquidIntelSnapshot{}, err
	}
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		cohorts := generateSyntheticCohorts(w, nowSec)
		vaults := fixtureHyperliquidVaults()
		var totalTVL float64
		for _, v := range vaults {
			totalTVL += v.TVLUSD
		}
		return HyperliquidIntelSnapshot{
			Window:    w,
			Cohorts:   cohorts,
			Vaults:    vaults,
			TotalTVL:  totalTVL,
			Source:    "fixture",
			Fixture:   true,
			UpdatedAt: nowSec,
		}, nil
	}

	cacheKey := "hl-intel:" + w
	if hit, ok := s.hlIntelCache.get(cacheKey); ok {
		return hit, nil
	}
	res, err := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
		if hit, ok := s.hlIntelCache.get(cacheKey); ok {
			return hit, nil
		}
		fallback := false
		cohorts, cErr := s.GetCohorts(ctx, w)
		if cErr != nil {
			cohorts = generateSyntheticCohorts(w, nowSec)
			fallback = true
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		vaults, vErr := s.client.fetchHyperliquidVaults(fetchCtx)
		source := "hyperliquid-public"
		if vErr != nil || len(vaults) == 0 {
			vaults = fixtureHyperliquidVaults()
			fallback = true
			if vErr != nil {
				source = "hyperliquid-fallback"
			}
		}
		var totalTVL float64
		for _, v := range vaults {
			totalTVL += v.TVLUSD
		}
		snap := HyperliquidIntelSnapshot{
			Window:    w,
			Cohorts:   cohorts,
			Vaults:    vaults,
			TotalTVL:  totalTVL,
			Source:    source,
			Fixture:   fallback,
			UpdatedAt: s.now().UTC().Unix(),
		}
		s.hlIntelCache.set(cacheKey, snap, 120*time.Second)
		return snap, nil
	})
	if err != nil {
		return HyperliquidIntelSnapshot{}, err
	}
	snap, _ := res.(HyperliquidIntelSnapshot)
	return snap, nil
}

func (c *upstreamClient) fetchHyperliquidVaults(ctx context.Context) ([]HyperliquidVaultEntry, error) {
	raw, err := c.get(ctx, "https://stats-data.hyperliquid.xyz/Mainnet/vaults")
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Summary struct {
			Name         string `json:"name"`
			VaultAddress string `json:"vaultAddress"`
			Leader       string `json:"leader"`
			TVL          string `json:"tvl"`
			Followers    []any  `json:"followers"`
		} `json:"summary"`
		APR  any     `json:"apr"`
		PNLs [][]any `json:"pnls"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]HyperliquidVaultEntry, 0, len(rows))
	for _, r := range rows {
		tvl, _ := strconv.ParseFloat(strings.TrimSpace(r.Summary.TVL), 64)
		if tvl <= 0 {
			continue
		}
		apr := parseAnyFloat(r.APR) * 100.0
		pnl30d := 0.0
		for _, p := range r.PNLs {
			if len(p) == 2 {
				period, _ := p[0].(string)
				if period == "month" {
					if arr, ok := p[1].([]any); ok && len(arr) > 0 {
						pnl30d = parseAnyFloat(arr[len(arr)-1])
					}
				}
			}
		}
		name := strings.TrimSpace(r.Summary.Name)
		if name == "" {
			name = r.Summary.VaultAddress
		}
		isHlp := strings.Contains(strings.ToLower(name), "hyperliquidity provider") || strings.EqualFold(name, "HLP")
		out = append(out, HyperliquidVaultEntry{
			Name:         name,
			VaultAddress: r.Summary.VaultAddress,
			Leader:       r.Summary.Leader,
			TVLUSD:       tvl,
			APRPct:       apr,
			PnL30dUSD:    pnl30d,
			Followers:    len(r.Summary.Followers),
			IsHLP:        isHlp,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsHLP != out[j].IsHLP {
			return out[i].IsHLP
		}
		return out[i].TVLUSD > out[j].TVLUSD
	})
	if len(out) > 12 {
		out = out[:12]
	}
	return out, nil
}

func parseAnyFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	default:
		return 0
	}
}

func fixtureHyperliquidVaults() []HyperliquidVaultEntry {
	return []HyperliquidVaultEntry{
		{Name: "Hyperliquidity Provider (HLP)", VaultAddress: "0xdfc24b077bc1425ad1dea75bcb6f8158e10df303", Leader: "0xdfc2...f303", TVLUSD: 412500000, APRPct: 18.4, PnL30dUSD: 6280000, Followers: 9420, IsHLP: true},
		{Name: "Systematic Perps Alpha", VaultAddress: "0x912b38c4e8a71290432f11a9e7710a24c9031b12", Leader: "0x912b...1b12", TVLUSD: 18400000, APRPct: 34.2, PnL30dUSD: 521000, Followers: 412},
		{Name: "Delta Neutral Basis Vault", VaultAddress: "0x7f1920e4d8c93471ab03c8d20944b89e71a2f004", Leader: "0x7f19...f004", TVLUSD: 12900000, APRPct: 14.8, PnL30dUSD: 158000, Followers: 685},
		{Name: "Funding Carry Core", VaultAddress: "0x4e80291c3489bd21a09fe1237761a0b34c8d1129", Leader: "0x4e80...1129", TVLUSD: 8650000, APRPct: 11.6, PnL30dUSD: 84200, Followers: 294},
	}
}

// GetDeFiLlamaIntel fetches chain TVL, top DeFi protocols, and stablecoin circulating supply from DeFiLlama.
func (s *Service) GetDeFiLlamaIntel(ctx context.Context) (DeFiLlamaIntelSnapshot, error) {
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		snap := fixtureDeFiLlamaIntel(nowSec)
		snap.Fixture = true
		return snap, nil
	}
	if hit, ok := s.defiLlamaCache.get("defillama"); ok {
		return hit, nil
	}
	res, err := s.flight.Do(ctx, "defillama", func(ctx context.Context) (any, error) {
		if hit, ok := s.defiLlamaCache.get("defillama"); ok {
			return hit, nil
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		snap, fErr := s.client.fetchDeFiLlamaIntel(fetchCtx, s.now().UTC().Unix())
		if fErr != nil {
			fb := fixtureDeFiLlamaIntel(s.now().UTC().Unix())
			fb.Source = "defillama-fallback"
			fb.Fixture = true
			s.defiLlamaCache.set("defillama", fb, 120*time.Second)
			return fb, nil
		}
		s.defiLlamaCache.set("defillama", snap, 600*time.Second)
		return snap, nil
	})
	if err != nil {
		return DeFiLlamaIntelSnapshot{}, err
	}
	snap, _ := res.(DeFiLlamaIntelSnapshot)
	return snap, nil
}

func (c *upstreamClient) fetchDeFiLlamaIntel(ctx context.Context, nowSec int64) (DeFiLlamaIntelSnapshot, error) {
	chainsRaw, err := c.get(ctx, "https://api.llama.fi/v2/chains")
	if err != nil {
		return DeFiLlamaIntelSnapshot{}, err
	}
	var rawChains []struct {
		Name        string  `json:"name"`
		TokenSymbol string  `json:"tokenSymbol"`
		TVL         float64 `json:"tvl"`
	}
	if err := json.Unmarshal(chainsRaw, &rawChains); err != nil {
		return DeFiLlamaIntelSnapshot{}, err
	}
	var totalTVL float64
	for _, ch := range rawChains {
		if ch.TVL > 0 {
			totalTVL += ch.TVL
		}
	}
	sort.Slice(rawChains, func(i, j int) bool { return rawChains[i].TVL > rawChains[j].TVL })
	if len(rawChains) > 10 {
		rawChains = rawChains[:10]
	}
	chains := make([]DeFiChainEntry, 0, len(rawChains))
	for _, ch := range rawChains {
		share := 0.0
		if totalTVL > 0 {
			share = (ch.TVL / totalTVL) * 100.0
		}
		chains = append(chains, DeFiChainEntry{
			Name:        ch.Name,
			TokenSymbol: ch.TokenSymbol,
			TVLUSD:      ch.TVL,
			SharePct:    share,
		})
	}

	protocols := []DeFiProtocolEntry{}
	type llamaProtoRaw struct {
		Name     string   `json:"name"`
		Symbol   string   `json:"symbol"`
		Category string   `json:"category"`
		Chain    string   `json:"chain"`
		TVL      float64  `json:"tvl"`
		Change1d *float64 `json:"change_1d"`
		Change7d *float64 `json:"change_7d"`
	}
	_ = c.streamGetLimit(ctx, "https://api.llama.fi/protocols", 40<<20, func(r io.Reader) error {
		dec := json.NewDecoder(r)
		tok, tErr := dec.Token()
		if tErr != nil {
			return tErr
		}
		if d, ok := tok.(json.Delim); !ok || d != '[' {
			return errors.New("unexpected DeFiLlama protocols JSON shape")
		}
		top := make([]DeFiProtocolEntry, 0, 16)
		for dec.More() {
			var pr llamaProtoRaw
			if dErr := dec.Decode(&pr); dErr != nil {
				break
			}
			if pr.TVL <= 0 || strings.EqualFold(pr.Category, "CEX") {
				continue
			}
			c1, c7 := 0.0, 0.0
			if pr.Change1d != nil {
				c1 = *pr.Change1d
			}
			if pr.Change7d != nil {
				c7 = *pr.Change7d
			}
			entry := DeFiProtocolEntry{
				Name:        pr.Name,
				Symbol:      pr.Symbol,
				Category:    pr.Category,
				Chain:       pr.Chain,
				TVLUSD:      pr.TVL,
				Change1dPct: c1,
				Change7dPct: c7,
			}
			if len(top) < 12 || entry.TVLUSD > top[len(top)-1].TVLUSD {
				top = append(top, entry)
				sort.Slice(top, func(i, j int) bool { return top[i].TVLUSD > top[j].TVLUSD })
				if len(top) > 12 {
					top = top[:12]
				}
			}
		}
		protocols = top
		return nil
	})

	stablecoins := []DeFiStablecoinEntry{}
	var totalStable float64
	if sRaw, sErr := c.get(ctx, "https://stablecoins.llama.fi/stablecoins?includePrices=false"); sErr == nil {
		var resp struct {
			PeggedAssets []struct {
				Name             string             `json:"name"`
				Symbol           string             `json:"symbol"`
				PegType          string             `json:"pegType"`
				Circulating      map[string]float64 `json:"circulating"`
				CirculatingPrevW map[string]float64 `json:"circulatingPrevWeek"`
			} `json:"peggedAssets"`
		}
		if json.Unmarshal(sRaw, &resp) == nil {
			type row struct {
				entry DeFiStablecoinEntry
			}
			var list []row
			for _, st := range resp.PeggedAssets {
				cur := st.Circulating["peggedUSD"]
				prevW := st.CirculatingPrevW["peggedUSD"]
				if cur <= 0 {
					continue
				}
				totalStable += cur
				chg := 0.0
				if prevW > 0 {
					chg = ((cur - prevW) / prevW) * 100.0
				}
				list = append(list, row{entry: DeFiStablecoinEntry{
					Name:        st.Name,
					Symbol:      st.Symbol,
					PegType:     st.PegType,
					SupplyUSD:   cur,
					Change7dPct: chg,
				}})
			}
			sort.Slice(list, func(i, j int) bool { return list[i].entry.SupplyUSD > list[j].entry.SupplyUSD })
			if len(list) > 8 {
				list = list[:8]
			}
			for _, item := range list {
				stablecoins = append(stablecoins, item.entry)
			}
		}
	}

	var (
		dexVol24h, dexVol7d, fees24h float64
		topDexes                     []DeFiDexVolumeEntry
		topFees                      []DeFiFeeProtocolEntry
		stableHist                   []DeFiStablecoinPoint
	)
	var dResp struct {
		Total24h  float64 `json:"total24h"`
		Total7d   float64 `json:"total7d"`
		Protocols []struct {
			Name     string   `json:"name"`
			Total24h *float64 `json:"total24h"`
			Total7d  *float64 `json:"total7d"`
			Change1d *float64 `json:"change_1d"`
		} `json:"protocols"`
	}
	if c.streamGetLimit(ctx, "https://api.llama.fi/overview/dexs?excludeTotalDataChart=true&excludeTotalDataChartBreakdown=true", 24<<20, func(r io.Reader) error {
		return json.NewDecoder(r).Decode(&dResp)
	}) == nil {
		dexVol24h = dResp.Total24h
		dexVol7d = dResp.Total7d
		list := make([]DeFiDexVolumeEntry, 0, len(dResp.Protocols))
		for _, pr := range dResp.Protocols {
			if pr.Total24h == nil || *pr.Total24h <= 0 {
				continue
			}
			v7, c1 := 0.0, 0.0
			if pr.Total7d != nil {
				v7 = *pr.Total7d
			}
			if pr.Change1d != nil {
				c1 = *pr.Change1d
			}
			list = append(list, DeFiDexVolumeEntry{
				Name:        pr.Name,
				Volume24h:   *pr.Total24h,
				Volume7d:    v7,
				Change1dPct: c1,
			})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Volume24h > list[j].Volume24h })
		if len(list) > 8 {
			list = list[:8]
		}
		topDexes = list
	}
	var fResp struct {
		Total24h  float64 `json:"total24h"`
		Protocols []struct {
			Name     string   `json:"name"`
			Category string   `json:"category"`
			Total24h *float64 `json:"total24h"`
			Total7d  *float64 `json:"total7d"`
			Change1d *float64 `json:"change_1d"`
		} `json:"protocols"`
	}
	if c.streamGetLimit(ctx, "https://api.llama.fi/overview/fees?excludeTotalDataChart=true&excludeTotalDataChartBreakdown=true", 24<<20, func(r io.Reader) error {
		return json.NewDecoder(r).Decode(&fResp)
	}) == nil {
		fees24h = fResp.Total24h
		list := make([]DeFiFeeProtocolEntry, 0, len(fResp.Protocols))
		for _, pr := range fResp.Protocols {
			if pr.Total24h == nil || *pr.Total24h <= 0 {
				continue
			}
			v7, c1 := 0.0, 0.0
			if pr.Total7d != nil {
				v7 = *pr.Total7d
			}
			if pr.Change1d != nil {
				c1 = *pr.Change1d
			}
			list = append(list, DeFiFeeProtocolEntry{
				Name:        pr.Name,
				Category:    pr.Category,
				Fees24hUSD:  *pr.Total24h,
				Fees7dUSD:   v7,
				Change1dPct: c1,
			})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Fees24hUSD > list[j].Fees24hUSD })
		if len(list) > 8 {
			list = list[:8]
		}
		topFees = list
	}
	if hRaw, hErr := c.get(ctx, "https://stablecoins.llama.fi/stablecoincharts/all"); hErr == nil {
		var hRows []struct {
			Date                string             `json:"date"`
			TotalCirculatingUSD map[string]float64 `json:"totalCirculatingUSD"`
		}
		if json.Unmarshal(hRaw, &hRows) == nil && len(hRows) > 0 {
			start := max(0, len(hRows)-30)
			stableHist = make([]DeFiStablecoinPoint, 0, len(hRows)-start)
			for _, r := range hRows[start:] {
				ts, _ := strconv.ParseInt(strings.TrimSpace(r.Date), 10, 64)
				val := r.TotalCirculatingUSD["peggedUSD"]
				if ts > 0 && val > 0 {
					stableHist = append(stableHist, DeFiStablecoinPoint{Time: ts, SupplyUSD: val})
				}
			}
		}
	}

	return DeFiLlamaIntelSnapshot{
		TotalTVLUSD:       totalTVL,
		TotalStableUSD:    totalStable,
		DexVolume24hUSD:   dexVol24h,
		DexVolume7dUSD:    dexVol7d,
		Fees24hUSD:        fees24h,
		Chains:            chains,
		Protocols:         protocols,
		Stablecoins:       stablecoins,
		TopDexes:          topDexes,
		TopFeeProtocols:   topFees,
		StablecoinHistory: stableHist,
		Source:            "defillama",
		UpdatedAt:         nowSec,
	}, nil
}

func fixtureDeFiLlamaIntel(nowSec int64) DeFiLlamaIntelSnapshot {
	return DeFiLlamaIntelSnapshot{
		TotalTVLUSD:    118400000000,
		TotalStableUSD: 214600000000,
		Chains: []DeFiChainEntry{
			{Name: "Ethereum", TokenSymbol: "ETH", TVLUSD: 63200000000, SharePct: 53.4},
			{Name: "Solana", TokenSymbol: "SOL", TVLUSD: 11850000000, SharePct: 10.0},
			{Name: "Hyperliquid L1", TokenSymbol: "HYPE", TVLUSD: 4120000000, SharePct: 3.5},
			{Name: "Arbitrum", TokenSymbol: "ARB", TVLUSD: 3680000000, SharePct: 3.1},
			{Name: "Base", TokenSymbol: "ETH", TVLUSD: 3420000000, SharePct: 2.9},
			{Name: "BSC", TokenSymbol: "BNB", TVLUSD: 5210000000, SharePct: 4.4},
		},
		Protocols: []DeFiProtocolEntry{
			{Name: "Aave V3", Symbol: "AAVE", Category: "Lending", Chain: "Multi-Chain", TVLUSD: 21800000000, Change1dPct: 1.4, Change7dPct: 4.9},
			{Name: "Lido", Symbol: "LDO", Category: "Liquid Staking", Chain: "Ethereum", TVLUSD: 20400000000, Change1dPct: 0.9, Change7dPct: 3.1},
			{Name: "EigenLayer", Symbol: "EIGEN", Category: "Restaking", Chain: "Ethereum", TVLUSD: 12900000000, Change1dPct: 1.1, Change7dPct: 2.4},
			{Name: "Hyperliquid Perps", Symbol: "HYPE", Category: "Derivatives", Chain: "Hyperliquid L1", TVLUSD: 3890000000, Change1dPct: 3.8, Change7dPct: 11.2},
			{Name: "Jito", Symbol: "JTO", Category: "Liquid Staking", Chain: "Solana", TVLUSD: 3420000000, Change1dPct: 2.1, Change7dPct: 6.4},
			{Name: "Jupiter", Symbol: "JUP", Category: "DEX / Perps", Chain: "Solana", TVLUSD: 2780000000, Change1dPct: 1.6, Change7dPct: 5.2},
		},
		Stablecoins: []DeFiStablecoinEntry{
			{Name: "Tether", Symbol: "USDT", PegType: "peggedUSD", SupplyUSD: 138400000000, Change7dPct: 1.12},
			{Name: "USD Coin", Symbol: "USDC", PegType: "peggedUSD", SupplyUSD: 54200000000, Change7dPct: 2.45},
			{Name: "Ethena USDe", Symbol: "USDe", PegType: "peggedUSD", SupplyUSD: 6150000000, Change7dPct: 4.18},
			{Name: "Sky USDS", Symbol: "USDS", PegType: "peggedUSD", SupplyUSD: 5280000000, Change7dPct: 0.65},
		},
		Source:    "fixture",
		UpdatedAt: nowSec,
	}
}

type macroTemplate struct {
	ID         string
	OffsetHrs  int64
	HourUTC    int
	MinUTC     int
	ShortLabel string
	Title      string
	Country    string
	Category   string
	Impact     string
	Forecast   string
	Previous   string
}

var scheduledMacroTemplates = []macroTemplate{
	{ID: "us-claims", OffsetHrs: -24, HourUTC: 13, MinUTC: 30, ShortLabel: "Claims", Title: "US Initial Jobless Claims", Country: "US", Category: "Labor", Impact: "medium", Forecast: "221K", Previous: "219K"},
	{ID: "us-cpi", OffsetHrs: 0, HourUTC: 18, MinUTC: 0, ShortLabel: "CPI", Title: "US Consumer Price Index (YoY)", Country: "US", Category: "Inflation", Impact: "high", Forecast: "2.7%", Previous: "2.6%"},
	{ID: "us-ppi", OffsetHrs: 24, HourUTC: 13, MinUTC: 30, ShortLabel: "PPI", Title: "US Producer Price Index (MoM)", Country: "US", Category: "Inflation", Impact: "high", Forecast: "0.2%", Previous: "0.2%"},
	{ID: "fomc-rate", OffsetHrs: 48, HourUTC: 19, MinUTC: 0, ShortLabel: "FOMC", Title: "FOMC Federal Funds Rate Decision", Country: "US", Category: "Central Bank", Impact: "high", Forecast: "4.25%", Previous: "4.50%"},
	{ID: "ecb-rate", OffsetHrs: 72, HourUTC: 13, MinUTC: 15, ShortLabel: "ECB", Title: "ECB Main Refinancing Rate", Country: "EU", Category: "Central Bank", Impact: "medium", Forecast: "2.90%", Previous: "3.15%"},
	{ID: "us-nfp", OffsetHrs: 120, HourUTC: 13, MinUTC: 30, ShortLabel: "NFP", Title: "US Non-Farm Payrolls", Country: "US", Category: "Labor", Impact: "high", Forecast: "185K", Previous: "212K"},
	{ID: "us-gdp", OffsetHrs: 168, HourUTC: 13, MinUTC: 30, ShortLabel: "GDP", Title: "US Real GDP Annualized (QoQ)", Country: "US", Category: "Growth", Impact: "medium", Forecast: "2.6%", Previous: "2.8%"},
	{ID: "us-pce", OffsetHrs: 240, HourUTC: 13, MinUTC: 30, ShortLabel: "PCE", Title: "US Core PCE Price Index (MoM)", Country: "US", Category: "Inflation", Impact: "high", Forecast: "0.2%", Previous: "0.3%"},
}

func buildEconomicCalendarEvents(now time.Time, days int) []EconomicCalendarEvent {
	if days < 1 {
		days = 1
	} else if days > 30 {
		days = 30
	}
	baseDay := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	maxHorizonSec := int64(days) * 86400
	nowSec := now.UTC().Unix()
	out := make([]EconomicCalendarEvent, 0, len(scheduledMacroTemplates))
	for _, tpl := range scheduledMacroTemplates {
		dayOffset := tpl.OffsetHrs / 24
		evTime := baseDay.Add(time.Duration(dayOffset)*24*time.Hour + time.Duration(tpl.HourUTC)*time.Hour + time.Duration(tpl.MinUTC)*time.Minute)
		delta := evTime.Unix() - nowSec
		if delta < -2*86400 || delta > maxHorizonSec {
			continue
		}
		out = append(out, EconomicCalendarEvent{
			ID:         fmt.Sprintf("%s-%s", tpl.ID, evTime.Format("20060102")),
			Time:       evTime.Unix(),
			ShortLabel: tpl.ShortLabel,
			Title:      tpl.Title,
			Country:    tpl.Country,
			Category:   tpl.Category,
			Impact:     tpl.Impact,
			Forecast:   tpl.Forecast,
			Previous:   tpl.Previous,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out
}

// GetEconomicCalendar returns scheduled macro catalysts from ForexFactory's public weekly feed
// (or explicit fixture catalysts in FixtureMode) for chart overlays and Task risk gates.
func (s *Service) GetEconomicCalendar(ctx context.Context, days int) (EconomicCalendarSnapshot, error) {
	if days <= 0 {
		days = 14
	}
	if days > 30 {
		days = 30
	}
	now := s.now().UTC()
	if s.fixtureMode {
		return EconomicCalendarSnapshot{
			Events:    buildEconomicCalendarEvents(now, days),
			Days:      days,
			Source:    "fixture",
			Fixture:   true,
			UpdatedAt: now.Unix(),
		}, nil
	}
	cacheKey := fmt.Sprintf("cal:%d", days)
	if hit, ok := s.calendarCache.get(cacheKey); ok {
		return hit, nil
	}
	res, err := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
		if hit, ok := s.calendarCache.get(cacheKey); ok {
			return hit, nil
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		curNow := s.now().UTC()
		events, fErr := s.client.fetchForexFactoryCalendar(fetchCtx, curNow, days)
		if fErr != nil {
			emptySnap := EconomicCalendarSnapshot{
				Events:    []EconomicCalendarEvent{},
				Days:      days,
				Source:    "calendar-unavailable",
				Fixture:   false,
				UpdatedAt: curNow.Unix(),
			}
			s.calendarCache.set(cacheKey, emptySnap, 60*time.Second)
			return emptySnap, nil
		}
		snap := EconomicCalendarSnapshot{
			Events:    events,
			Days:      days,
			Source:    "forexfactory-public",
			Fixture:   false,
			UpdatedAt: curNow.Unix(),
		}
		s.calendarCache.set(cacheKey, snap, 15*time.Minute)
		return snap, nil
	})
	if err != nil {
		return EconomicCalendarSnapshot{}, err
	}
	snap, _ := res.(EconomicCalendarSnapshot)
	return snap, nil
}

type forexFactoryEvent struct {
	Title    string `json:"title"`
	Country  string `json:"country"`
	Date     string `json:"date"`
	Impact   string `json:"impact"`
	Forecast string `json:"forecast"`
	Previous string `json:"previous"`
}

func (c *upstreamClient) fetchForexFactoryCalendar(ctx context.Context, now time.Time, days int) ([]EconomicCalendarEvent, error) {
	urls := []string{"https://nfs.faireconomy.media/ff_calendar_thisweek.json"}
	if days > 7 {
		urls = append(urls, "https://nfs.faireconomy.media/ff_calendar_nextweek.json")
	}
	var rawAll []forexFactoryEvent
	var fetchErr error
	for idx, u := range urls {
		raw, err := c.get(ctx, u)
		if err != nil {
			if idx == 0 {
				fetchErr = err
				break
			}
			continue
		}
		var rows []forexFactoryEvent
		if uErr := json.Unmarshal(raw, &rows); uErr != nil {
			if idx == 0 {
				fetchErr = uErr
				break
			}
			continue
		}
		rawAll = append(rawAll, rows...)
	}
	if fetchErr != nil {
		return nil, fetchErr
	}
	nowSec := now.UTC().Unix()
	maxHorizonSec := int64(days) * 86400
	seen := make(map[string]bool, len(rawAll))
	out := make([]EconomicCalendarEvent, 0, len(rawAll))
	for _, r := range rawAll {
		rawImp := strings.ToLower(strings.TrimSpace(r.Impact))
		imp := rawImp
		isHoliday := false
		switch rawImp {
		case "high", "medium", "low":
		case "holiday":
			imp = "low"
			isHoliday = true
		default:
			continue
		}
		ts, ok := parseCalendarTimestamp(r.Date)
		if !ok {
			continue
		}
		delta := ts.Unix() - nowSec
		if delta < -2*86400 || delta > maxHorizonSec {
			continue
		}
		title := strings.TrimSpace(r.Title)
		country := strings.TrimSpace(r.Country)
		if title == "" {
			continue
		}
		short, cat := classifyMacroEvent(title)
		if isHoliday {
			short = "Holiday"
			cat = "Holiday"
		}
		sum := sha256.Sum256([]byte(strings.ToLower(country + "|" + title)))
		id := fmt.Sprintf("ff-%s-%d-%x", strings.ToLower(country), ts.Unix(), sum[:4])
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, EconomicCalendarEvent{
			ID:         id,
			Time:       ts.Unix(),
			ShortLabel: short,
			Title:      title,
			Country:    country,
			Category:   cat,
			Impact:     imp,
			Forecast:   strings.TrimSpace(r.Forecast),
			Previous:   strings.TrimSpace(r.Previous),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

func parseCalendarTimestamp(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05-07:00", "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func classifyMacroEvent(title string) (shortLabel, category string) {
	up := strings.ToUpper(title)
	switch {
	case strings.Contains(up, "CPI") || strings.Contains(up, "CONSUMER PRICE"):
		return "CPI", "Inflation"
	case strings.Contains(up, "PPI") || strings.Contains(up, "PRODUCER PRICE"):
		return "PPI", "Inflation"
	case strings.Contains(up, "PCE") || strings.Contains(up, "INFLATION"):
		return "PCE", "Inflation"
	case strings.Contains(up, "FOMC") || strings.Contains(up, "FEDERAL FUNDS") || strings.Contains(up, "POWELL"):
		return "FOMC", "Central Bank"
	case strings.Contains(up, "ECB") || strings.Contains(up, "LAGARDE"):
		return "ECB", "Central Bank"
	case strings.Contains(up, "BOJ"):
		return "BOJ", "Central Bank"
	case strings.Contains(up, "BOE") || strings.Contains(up, "BANK OF ENGLAND"):
		return "BOE", "Central Bank"
	case strings.Contains(up, "RBA") || strings.Contains(up, "BOC") || strings.Contains(up, "RBNZ") || strings.Contains(up, "SNB") || strings.Contains(up, "PBOC") || strings.Contains(up, "SPEAKS") || strings.Contains(up, "RATE") || strings.Contains(up, "MONETARY POLICY"):
		return "Central Bank", "Central Bank"
	case strings.Contains(up, "NON-FARM") || strings.Contains(up, "NONFARM") || strings.Contains(up, "NFP") || strings.Contains(up, "ADP"):
		return "NFP", "Labor"
	case strings.Contains(up, "UNEMPLOYMENT") || strings.Contains(up, "JOBLESS") || strings.Contains(up, "CLAIMS") || strings.Contains(up, "JOLTS") || strings.Contains(up, "EMPLOYMENT") || strings.Contains(up, "PAYROLL") || strings.Contains(up, "WAGE"):
		return "Labor", "Labor"
	case strings.Contains(up, "CRUDE OIL") || strings.Contains(up, "NATURAL GAS") || strings.Contains(up, "EIA") || strings.Contains(up, "INVENTORIES"):
		return "Energy", "Energy"
	case strings.Contains(up, "GDP"):
		return "GDP", "Growth"
	case strings.Contains(up, "RETAIL SALES"):
		return "Retail", "Growth"
	case strings.Contains(up, "PMI") || strings.Contains(up, "ISM") || strings.Contains(up, "INDUSTRIAL") || strings.Contains(up, "MANUFACTURING"):
		return "PMI", "Growth"
	case strings.Contains(up, "HOME") || strings.Contains(up, "HOUSING") || strings.Contains(up, "BUILDING PERMITS"):
		return "Housing", "Housing"
	case strings.Contains(up, "CONFIDENCE") || strings.Contains(up, "SENTIMENT") || strings.Contains(up, "MICHIGAN") || strings.Contains(up, "ZEW") || strings.Contains(up, "IFO"):
		return "Sentiment", "Sentiment"
	case strings.Contains(up, "TRADE BALANCE") || strings.Contains(up, "CURRENT ACCOUNT") || strings.Contains(up, "EXPORT") || strings.Contains(up, "IMPORT"):
		return "Trade", "Trade"
	case strings.Contains(up, "AUCTION") || strings.Contains(up, "BOND") || strings.Contains(up, "TREASURY"):
		return "Bonds", "Bonds"
	default:
		fields := strings.Fields(title)
		if len(fields) > 0 {
			lbl := fields[0]
			if len(lbl) > 8 {
				lbl = lbl[:8]
			}
			return lbl, "Macro"
		}
		return "Macro", "Macro"
	}
}

// ActiveMacroWindowFromEvents returns true, the matching catalyst event, and signed minutes
// until the event (>0 pre-event, <=0 post-event) when now lies within [-preMin, +postMin]
// of any economic calendar event matching impacts (default: ["high"]).
func ActiveMacroWindowFromEvents(now time.Time, events []EconomicCalendarEvent, preMin, postMin int, impacts []string) (bool, EconomicCalendarEvent, int) {
	if preMin <= 0 && postMin <= 0 {
		return false, EconomicCalendarEvent{}, 0
	}
	if preMin < 0 {
		preMin = 0
	}
	if postMin < 0 {
		postMin = 0
	}
	allowAll := false
	allowSet := make(map[string]bool, len(impacts))
	for _, imp := range impacts {
		low := strings.ToLower(strings.TrimSpace(imp))
		if low == "all" || low == "*" {
			allowAll = true
			break
		}
		if low != "" {
			allowSet[low] = true
		}
	}
	if !allowAll && len(allowSet) == 0 {
		allowSet["high"] = true
	}

	preSec := int64(preMin) * 60
	postSec := int64(postMin) * 60
	nowSec := now.UTC().Unix()
	var (
		matched     bool
		bestEv      EconomicCalendarEvent
		bestAbsDiff int64
		bestMinTo   int
	)
	for _, ev := range events {
		if !allowAll && !allowSet[strings.ToLower(strings.TrimSpace(ev.Impact))] {
			continue
		}
		// diff > 0 means event is in the future (pre-event window); diff < 0 means event already fired (post-event window).
		diff := ev.Time - nowSec
		if diff >= 0 && diff <= preSec {
			if !matched || diff < bestAbsDiff {
				matched = true
				bestEv = ev
				bestAbsDiff = diff
				bestMinTo = int((diff + 59) / 60)
			}
		} else if diff < 0 && -diff <= postSec {
			absD := -diff
			if !matched || absD < bestAbsDiff {
				matched = true
				bestEv = ev
				bestAbsDiff = absD
				bestMinTo = -int((absD + 59) / 60)
			}
		}
	}
	return matched, bestEv, bestMinTo
}

// ActiveMacroBlackoutFromEvents returns true and the matching high-impact event if now lies within +/- windowMin minutes.
func ActiveMacroBlackoutFromEvents(now time.Time, events []EconomicCalendarEvent, windowMin int) (bool, EconomicCalendarEvent) {
	ok, ev, _ := ActiveMacroWindowFromEvents(now, events, windowMin, windowMin, []string{"high"})
	return ok, ev
}

// ActiveMacroWindow checks real cached/live calendar catalysts for asymmetric pre/post windows & impact filters.
func (s *Service) ActiveMacroWindow(ctx context.Context, preMin, postMin int, impacts []string) (bool, EconomicCalendarEvent, int) {
	if s == nil || (preMin <= 0 && postMin <= 0) {
		return false, EconomicCalendarEvent{}, 0
	}
	snap, err := s.GetEconomicCalendar(ctx, 7)
	if err != nil || len(snap.Events) == 0 {
		return false, EconomicCalendarEvent{}, 0
	}
	return ActiveMacroWindowFromEvents(s.now().UTC(), snap.Events, preMin, postMin, impacts)
}

// ActiveMacroBlackout checks real cached/live calendar catalysts for high-impact macro windows.
func (s *Service) ActiveMacroBlackout(ctx context.Context, windowMin int) (bool, EconomicCalendarEvent) {
	ok, ev, _ := s.ActiveMacroWindow(ctx, windowMin, windowMin, []string{"high"})
	return ok, ev
}

// ActiveMacroBlackout (static package helper) fails closed without static fake CPI events.
// Callers must use (*Service).ActiveMacroBlackout(ctx, windowMin).
func ActiveMacroBlackout(_ time.Time, _ int) (bool, EconomicCalendarEvent) {
	return false, EconomicCalendarEvent{}
}

// GetPerpsMatrix builds a Velo-style perpetuals matrix from cached Hyperliquid asset contexts.
func (s *Service) GetPerpsMatrix(ctx context.Context, limit int) (PerpsMatrixSnapshot, error) {
	if limit <= 0 {
		limit = 25
	}
	if limit > 50 {
		limit = 50
	}
	cacheKey := fmt.Sprintf("perps-matrix:%d", limit)
	if !s.fixtureMode {
		if hit, ok := s.perpsMatrixCache.get(cacheKey); ok {
			return hit, nil
		}
	}
	instruments, err := s.ListInstruments(ctx, VenueHyperliquid)
	if err != nil {
		return PerpsMatrixSnapshot{}, err
	}
	var rows []PerpsMatrixRow
	var totalOI, totalVol, sumAPR float64
	for _, inst := range instruments {
		if inst.IsSpot || inst.MarkPrice <= 0 {
			continue
		}
		apr := inst.FundingRate * 24.0 * 365.0 * 100.0
		basisBps := 0.0
		if inst.OraclePrice > 0 {
			basisBps = ((inst.MarkPrice - inst.OraclePrice) / inst.OraclePrice) * 10000.0
		}
		oiToVol := 0.0
		if inst.Volume24hUSD > 0 {
			oiToVol = inst.OpenInterestUSD / inst.Volume24hUSD
		}
		totalOI += inst.OpenInterestUSD
		totalVol += inst.Volume24hUSD
		rows = append(rows, PerpsMatrixRow{
			Venue:           VenueHyperliquid,
			Symbol:          inst.Symbol,
			Base:            inst.Base,
			MarkPrice:       inst.MarkPrice,
			OraclePrice:     inst.OraclePrice,
			Change24hPct:    inst.Change24hPct,
			FundingRate8h:   inst.FundingRate * 8.0 * 100.0, // percent per 8h
			FundingAPRPct:   apr,
			OpenInterestUSD: inst.OpenInterestUSD,
			Volume24hUSD:    inst.Volume24hUSD,
			BasisBps:        basisBps,
			OIToVolRatio:    oiToVol,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Volume24hUSD != rows[j].Volume24hUSD {
			return rows[i].Volume24hUSD > rows[j].Volume24hUSD
		}
		return rows[i].OpenInterestUSD > rows[j].OpenInterestUSD
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	for _, r := range rows {
		sumAPR += r.FundingAPRPct
	}
	avgAPR := 0.0
	if len(rows) > 0 {
		avgAPR = sumAPR / float64(len(rows))
	}
	source := "hyperliquid-meta"
	if s.fixtureMode {
		source = "fixture"
	}
	snap := PerpsMatrixSnapshot{
		Rows:           rows,
		TotalOIUSD:     totalOI,
		TotalVolumeUSD: totalVol,
		AvgFundingAPR:  avgAPR,
		Source:         source,
		Fixture:        s.fixtureMode,
		UpdatedAt:      s.now().UTC().Unix(),
	}
	if !s.fixtureMode {
		s.perpsMatrixCache.set(cacheKey, snap, 30*time.Second)
	}
	return snap, nil
}

// GetScreenerHeatmap returns a Finviz-style Crypto Sector + Macro Equity screener & heatmap.
func (s *Service) GetScreenerHeatmap(ctx context.Context) (ScreenerHeatmapSnapshot, error) {
	nowSec := s.now().UTC().Unix()
	if !s.fixtureMode {
		if hit, ok := s.screenerCache.get("screener"); ok {
			return hit, nil
		}
	}
	instruments, _ := s.ListInstruments(ctx, VenueHyperliquid)
	bySym := make(map[string]Instrument, len(instruments)*2)
	for _, inst := range instruments {
		if inst.IsSpot {
			continue
		}
		baseUp := strings.ToUpper(strings.TrimSpace(inst.Base))
		symUp := strings.ToUpper(strings.TrimSpace(inst.Symbol))
		if baseUp != "" {
			if prev, exists := bySym[baseUp]; !exists || inst.Volume24hUSD > prev.Volume24hUSD {
				bySym[baseUp] = inst
			}
			if strings.HasPrefix(baseUp, "K") && len(baseUp) > 1 {
				alias := baseUp[1:] // kPEPE -> PEPE, kBONK -> BONK
				if _, exists := bySym[alias]; !exists {
					bySym[alias] = inst
				}
			}
		}
		if symUp != "" {
			if idx := strings.LastIndex(symUp, ":"); idx >= 0 && idx+1 < len(symUp) {
				sub := symUp[idx+1:] // xyz:NVDA -> NVDA
				if _, exists := bySym[sub]; !exists {
					bySym[sub] = inst
				}
			}
		}
	}
	sectorSpecs := []struct {
		Symbol, Name, Sector                         string
		FallbackPx, FallbackChg, FallbackVol, Weight float64
		Venue, ChartSym                              string
	}{
		{"BTC", "Bitcoin", "Layer 1", 98450, 2.45, 2940000000, 10, VenueHyperliquid, "BTC"},
		{"ETH", "Ethereum", "Layer 1", 3420, 3.12, 1680000000, 8, VenueHyperliquid, "ETH"},
		{"SOL", "Solana", "Layer 1", 218.5, 4.85, 1140000000, 7, VenueHyperliquid, "SOL"},
		{"SUI", "Sui", "Layer 1", 4.18, -1.35, 310000000, 4, VenueHyperliquid, "SUI"},
		{"AVAX", "Avalanche", "Layer 1", 41.2, 1.92, 195000000, 3.5, VenueHyperliquid, "AVAX"},
		{"HYPE", "Hyperliquid", "Perps & DEX", 29.4, 6.42, 620000000, 6.5, VenueHyperliquid, "HYPE"},
		{"JUP", "Jupiter", "Perps & DEX", 1.18, 2.18, 145000000, 4, VenueHyperliquid, "JUP"},
		{"UNI", "Uniswap", "DeFi", 14.2, 1.64, 185000000, 4, VenueHyperliquid, "UNI"},
		{"AAVE", "Aave", "DeFi", 328.0, 2.95, 210000000, 4.5, VenueHyperliquid, "AAVE"},
		{"ENA", "Ethena", "DeFi", 0.96, -2.14, 175000000, 3.5, VenueHyperliquid, "ENA"},
		{"RENDER", "Render", "AI & Compute", 8.45, 3.65, 140000000, 4, VenueHyperliquid, "RENDER"},
		{"TAO", "Bittensor", "AI & Compute", 542.0, 4.12, 162000000, 4.5, VenueHyperliquid, "TAO"},
		{"WIF", "dogwifhat", "Memes", 2.45, -3.45, 290000000, 4, VenueHyperliquid, "WIF"},
		{"PEPE", "Pepe", "Memes", 0.000018, 5.12, 410000000, 4.5, VenueHyperliquid, "kPEPE"},
		{"DOGE", "Dogecoin", "Memes", 0.365, 1.75, 520000000, 5.5, VenueHyperliquid, "DOGE"},
		{"SPY", "SPDR S&P 500", "Equities", 604.2, 0.48, 28500000000, 7, VenueAlpaca, "SPY"},
		{"QQQ", "Invesco QQQ", "Equities", 522.8, 0.82, 19400000000, 6.5, VenueAlpaca, "QQQ"},
		{"NVDA", "NVIDIA Corp", "Equities", 142.6, 1.94, 34200000000, 6, VenueAlpaca, "NVDA"},
		{"AAPL", "Apple Inc", "Equities", 244.1, 0.32, 11800000000, 5.5, VenueAlpaca, "AAPL"},
	}

	assets := make([]ScreenerAsset, 0, len(sectorSpecs))
	sectorMap := make(map[string]*ScreenerSectorSummary)
	sectorOrder := []string{}
	for _, spec := range sectorSpecs {
		inst, hasLive := bySym[spec.Symbol]
		if hasLive && inst.MarkPrice > 0 {
			px := inst.MarkPrice
			chg := inst.Change24hPct
			vol := inst.Volume24hUSD
			chartSym := inst.Symbol
			assets = append(assets, ScreenerAsset{
				Symbol:       spec.Symbol,
				Name:         spec.Name,
				Sector:       spec.Sector,
				Price:        px,
				Change24hPct: chg,
				VolumeUSD:    vol,
				Weight:       spec.Weight,
				Venue:        VenueHyperliquid,
				ChartSymbol:  chartSym,
			})
			agg, exists := sectorMap[spec.Sector]
			if !exists {
				agg = &ScreenerSectorSummary{Sector: spec.Sector}
				sectorMap[spec.Sector] = agg
				sectorOrder = append(sectorOrder, spec.Sector)
			}
			agg.AvgChangePct += chg
			agg.VolumeUSD += vol
			agg.Count++
		} else if s.fixtureMode {
			assets = append(assets, ScreenerAsset{
				Symbol:       spec.Symbol,
				Name:         spec.Name,
				Sector:       spec.Sector,
				Price:        spec.FallbackPx,
				Change24hPct: spec.FallbackChg,
				VolumeUSD:    spec.FallbackVol,
				Weight:       spec.Weight,
				Venue:        spec.Venue,
				ChartSymbol:  spec.ChartSym,
			})
			agg, exists := sectorMap[spec.Sector]
			if !exists {
				agg = &ScreenerSectorSummary{Sector: spec.Sector}
				sectorMap[spec.Sector] = agg
				sectorOrder = append(sectorOrder, spec.Sector)
			}
			agg.AvgChangePct += spec.FallbackChg
			agg.VolumeUSD += spec.FallbackVol
			agg.Count++
		}
	}
	sectors := make([]ScreenerSectorSummary, 0, len(sectorOrder))
	for _, secName := range sectorOrder {
		agg := sectorMap[secName]
		if agg.Count > 0 {
			agg.AvgChangePct /= float64(agg.Count)
		}
		sectors = append(sectors, *agg)
	}
	source := "hyperliquid-screener"
	if s.fixtureMode {
		source = "fixture"
	} else if len(assets) == 0 {
		source = "screener-unavailable"
	}
	snap := ScreenerHeatmapSnapshot{
		Sectors:   sectors,
		Assets:    assets,
		Source:    source,
		Fixture:   s.fixtureMode,
		UpdatedAt: nowSec,
	}
	if !s.fixtureMode {
		s.screenerCache.set("screener", snap, 45*time.Second)
	}
	return snap, nil
}

// GetEstimatedLiqMap models aggregated cross-exchange liquidation clusters around mark price
// using composite multi-venue OI, funding-weighted L/S skew, causal forward-bar sweep decay,
// and realized multi-exchange forced liquidations.
func (s *Service) GetEstimatedLiqMap(ctx context.Context, venue, symbol string) (EstimatedLiqMapSnapshot, error) {
	v := strings.ToLower(strings.TrimSpace(venue))
	if v == "" {
		v = VenueHyperliquid
	}
	sym := strings.TrimSpace(symbol)
	if sym == "" {
		sym = "BTC"
	}
	cacheKey := fmt.Sprintf("liqmap:%s:%s", v, sym)
	if !s.fixtureMode {
		if hit, ok := s.liqMapCache.get(cacheKey); ok {
			return hit, nil
		}
	}

	series, err := s.GetCandles(ctx, v, sym, "1h", TransformOptions{Style: StyleStandard}, 120)
	if err != nil {
		return EstimatedLiqMapSnapshot{}, err
	}
	if len(series.Candles) == 0 {
		return EstimatedLiqMapSnapshot{}, fmt.Errorf("no candles available for liquidation map")
	}
	markPrice := series.Candles[len(series.Candles)-1].Close
	base := NormalizeBaseAsset(sym)

	oiUSD := 0.0
	activeVenues := 0
	fundingWeighted := 0.0
	compCtx, compCancel := context.WithTimeout(ctx, 4*time.Second)
	comp, cErr := s.GetCrossExchangeComposite(compCtx, base, 3600)
	compCancel()
	if cErr == nil && comp.TotalOIUSD > 0 {
		oiUSD = comp.TotalOIUSD
		activeVenues = comp.ActiveVenues
		fundingWeighted = comp.FundingWeighted
	}
	if oiUSD <= 0 {
		if list, lErr := s.ListInstruments(ctx, VenueHyperliquid); lErr == nil {
			for _, inst := range list {
				if strings.EqualFold(inst.Symbol, sym) || strings.EqualFold(inst.Base, base) {
					if inst.OpenInterestUSD > 0 {
						oiUSD = inst.OpenInterestUSD
						activeVenues = 1
						fundingWeighted = inst.Funding8hRate
						break
					}
				}
			}
		}
	}
	if oiUSD <= 0 {
		var volSum float64
		for _, c := range series.Candles {
			volSum += c.Volume * c.Close
		}
		oiUSD = math.Max(volSum*0.35, markPrice*1000.0)
	}

	// Funding-informed positioning skew: positive funding implies crowded longs (higher long-liq weight below price),
	// clamped cleanly within [38%, 62%].
	longFrac := 0.50 + fundingWeighted*200.0
	if longFrac < 0.38 {
		longFrac = 0.38
	}
	if longFrac > 0.62 {
		longFrac = 0.62
	}
	shortFrac := 1.0 - longFrac

	// Build 40 finer symmetrical buckets covering [-10%, +10%] around markPrice anchored across leverage tiers.
	const numBuckets = 40
	minPx := markPrice * 0.90
	maxPx := markPrice * 1.10
	step := (maxPx - minPx) / float64(numBuckets)
	buckets := make([]LiqMapBucket, numBuckets)
	sweptWeight := make([]float64, numBuckets)
	freshWeight := make([]float64, numBuckets)
	tierWeight := make([]float64, numBuckets)
	for i := 0; i < numBuckets; i++ {
		buckets[i] = LiqMapBucket{
			Price: minPx + (float64(i)+0.5)*step,
		}
	}

	tiers := []struct {
		lev    float64
		label  string
		weight float64
	}{
		{100, "100x", 0.14},
		{50, "50x", 0.24},
		{25, "25x", 0.30},
		{10, "10x", 0.20},
		{5, "5x", 0.12},
	}

	lookback := series.Candles
	if len(lookback) > 72 {
		lookback = lookback[len(lookback)-72:]
	}
	// Precompute subsequent causal extreme low/high after each candle i to decay already-swept liquidation clusters.
	nLB := len(lookback)
	minLowAfter := make([]float64, nLB)
	maxHighAfter := make([]float64, nLB)
	if nLB > 0 {
		minLowAfter[nLB-1] = math.Inf(1)
		maxHighAfter[nLB-1] = math.Inf(-1)
		for i := nLB - 2; i >= 0; i-- {
			nextLow := lookback[i+1].Low
			if minLowAfter[i+1] < nextLow {
				nextLow = minLowAfter[i+1]
			}
			minLowAfter[i] = nextLow
			nextHigh := lookback[i+1].High
			if maxHighAfter[i+1] > nextHigh {
				nextHigh = maxHighAfter[i+1]
			}
			maxHighAfter[i] = nextHigh
		}
	}

	var totalWeight float64
	for _, c := range lookback {
		w := math.Max(1.0, c.Volume)
		totalWeight += w
	}
	if totalWeight <= 0 {
		totalWeight = float64(nLB)
	}

	for i, c := range lookback {
		barFrac := math.Max(1.0, c.Volume) / totalWeight
		barOI := oiUSD * barFrac
		for _, tier := range tiers {
			liqOffset := 0.92 / tier.lev
			longLiqPx := c.Close * (1.0 - liqOffset)
			shortLiqPx := c.Close * (1.0 + liqOffset)
			if longLiqPx < markPrice && longLiqPx >= minPx {
				idx := int((longLiqPx - minPx) / step)
				if idx >= 0 && idx < numBuckets {
					rawAmt := barOI * longFrac * tier.weight
					if minLowAfter[i] <= longLiqPx {
						buckets[idx].LongLiqUSD += rawAmt * 0.15
						sweptWeight[idx] += rawAmt
					} else {
						buckets[idx].LongLiqUSD += rawAmt
						freshWeight[idx] += rawAmt
					}
					if rawAmt > tierWeight[idx] {
						tierWeight[idx] = rawAmt
						buckets[idx].TierLabel = tier.label
					}
				}
			}
			if shortLiqPx > markPrice && shortLiqPx <= maxPx {
				idx := int((shortLiqPx - minPx) / step)
				if idx >= 0 && idx < numBuckets {
					rawAmt := barOI * shortFrac * tier.weight
					if maxHighAfter[i] >= shortLiqPx {
						buckets[idx].ShortLiqUSD += rawAmt * 0.15
						sweptWeight[idx] += rawAmt
					} else {
						buckets[idx].ShortLiqUSD += rawAmt
						freshWeight[idx] += rawAmt
					}
					if rawAmt > tierWeight[idx] {
						tierWeight[idx] = rawAmt
						buckets[idx].TierLabel = tier.label
					}
				}
			}
		}
	}

	// Fuse real multi-venue forced liquidations (Binance, Bybit, OKX, Lighter) from the last 24h into matching buckets.
	nowSec := s.now().UTC().Unix()
	var realizedTotal float64
	realizedCount := 0
	liqCtx, liqCancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	realLiqs, lErr := s.GetLiquidations(liqCtx, base, "", (nowSec-86400)*1000, nowSec*1000, 200)
	liqCancel()
	if lErr == nil {
		for _, ev := range realLiqs {
			if ev.Price < minPx || ev.Price > maxPx || ev.NotionalUSD <= 0 {
				continue
			}
			idx := int((ev.Price - minPx) / step)
			if idx < 0 || idx >= numBuckets {
				continue
			}
			if strings.EqualFold(ev.Side, "long") {
				buckets[idx].RealizedLongLiqUSD += ev.NotionalUSD
			} else {
				buckets[idx].RealizedShortLiqUSD += ev.NotionalUSD
			}
			buckets[idx].RealizedCount++
			realizedTotal += ev.NotionalUSD
			realizedCount++
		}
	}

	var totalLong, totalShort, maxBucket float64
	for i := range buckets {
		buckets[i].LongLiqUSD = round2(buckets[i].LongLiqUSD)
		buckets[i].ShortLiqUSD = round2(buckets[i].ShortLiqUSD)
		buckets[i].RealizedLongLiqUSD = round2(buckets[i].RealizedLongLiqUSD)
		buckets[i].RealizedShortLiqUSD = round2(buckets[i].RealizedShortLiqUSD)
		if sweptWeight[i] > freshWeight[i]*2.0 && sweptWeight[i] > 0 {
			buckets[i].Swept = true
		}
		totalLong += buckets[i].LongLiqUSD
		totalShort += buckets[i].ShortLiqUSD
		tot := buckets[i].LongLiqUSD + buckets[i].ShortLiqUSD
		if tot > maxBucket {
			maxBucket = tot
		}
	}
	if maxBucket > 0 {
		for i := range buckets {
			tot := buckets[i].LongLiqUSD + buckets[i].ShortLiqUSD
			buckets[i].Intensity = math.Round((tot/maxBucket)*1000.0) / 1000.0
		}
	}

	source := "aggregated-oi-and-force-orders"
	if s.fixtureMode {
		source = "fixture"
	} else if activeVenues <= 1 {
		source = "estimated-oi-model"
	}
	snap := EstimatedLiqMapSnapshot{
		Venue:            v,
		Symbol:           sym,
		MarkPrice:        markPrice,
		OpenInterestUSD:  round2(oiUSD),
		ActiveVenues:     activeVenues,
		FundingWeighted:  fundingWeighted,
		LongBiasPct:      round2(longFrac * 100.0),
		TotalLongLiqUSD:  round2(totalLong),
		TotalShortLiqUSD: round2(totalShort),
		RealizedLiqUSD:   round2(realizedTotal),
		RealizedCount:    realizedCount,
		MaxBucketUSD:     round2(maxBucket),
		BucketStep:       step,
		Buckets:          buckets,
		Source:           source,
		Fixture:          s.fixtureMode,
		UpdatedAt:        nowSec,
	}
	if !s.fixtureMode {
		s.liqMapCache.set(cacheKey, snap, 30*time.Second)
	}
	return snap, nil
}

// GetSeasonality computes Day-of-Week x 4h UTC block and Monthly seasonality matrices from candles.
func (s *Service) GetSeasonality(ctx context.Context, venue, symbol string) (SeasonalitySnapshot, error) {
	v := strings.ToLower(strings.TrimSpace(venue))
	if v == "" {
		v = VenueHyperliquid
	}
	sym := strings.TrimSpace(symbol)
	if sym == "" {
		sym = "BTC"
	}
	cacheKey := fmt.Sprintf("seasonality:%s:%s", v, sym)
	if !s.fixtureMode {
		if hit, ok := s.seasonalityCache.get(cacheKey); ok {
			return hit, nil
		}
	}

	hourlySeries, err := s.GetCandles(ctx, v, sym, "1h", TransformOptions{Style: StyleStandard}, 720)
	if err != nil {
		return SeasonalitySnapshot{}, err
	}
	dailySeries, _ := s.GetCandles(ctx, v, sym, "1d", TransformOptions{Style: StyleStandard}, 365)

	dayLabels := [7]string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
	blockLabels := [6]string{"00-04", "04-08", "08-12", "12-16", "16-20", "20-24"}
	type acc struct {
		sumRet float64
		wins   int
		count  int
	}
	var grid [7][6]acc
	for _, c := range hourlySeries.Candles {
		if c.Open <= 0 {
			continue
		}
		ts := time.Unix(c.Time, 0).UTC()
		wd := (int(ts.Weekday()) + 6) % 7 // Mon=0..Sun=6
		blk := ts.Hour() / 4
		if blk < 0 || blk > 5 {
			blk = 0
		}
		retBps := ((c.Close - c.Open) / c.Open) * 10000.0
		grid[wd][blk].sumRet += retBps
		if retBps > 0 {
			grid[wd][blk].wins++
		}
		grid[wd][blk].count++
	}

	hourly := make([]SeasonalityHourCell, 0, 42)
	for wd := 0; wd < 7; wd++ {
		for blk := 0; blk < 6; blk++ {
			a := grid[wd][blk]
			avgBps, winPct := 0.0, 0.0
			if a.count > 0 {
				avgBps = a.sumRet / float64(a.count)
				winPct = (float64(a.wins) / float64(a.count)) * 100.0
			}
			hourly = append(hourly, SeasonalityHourCell{
				Weekday:    wd,
				DayLabel:   dayLabels[wd],
				BlockStart: blk * 4,
				BlockLabel: blockLabels[blk],
				AvgRetBps:  avgBps,
				WinRatePct: winPct,
				Samples:    a.count,
			})
		}
	}

	monthLabels := [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	var monthsAcc [12]acc
	// Compute true calendar-month compounded returns per distinct (year, month) span
	// instead of averaging single daily bar returns as monthly samples.
	dailyCandles := dailySeries.Candles
	if len(dailyCandles) == 0 {
		dailyCandles = hourlySeries.Candles
	}
	type ymSpan struct {
		month     int
		firstTime int64
		firstOpen float64
		lastTime  int64
		lastClose float64
	}
	spans := make(map[int]*ymSpan)
	for _, c := range dailyCandles {
		if c.Open <= 0 || c.Close <= 0 {
			continue
		}
		ts := time.Unix(c.Time, 0).UTC()
		ymKey := ts.Year()*100 + int(ts.Month())
		sp, exists := spans[ymKey]
		if !exists {
			spans[ymKey] = &ymSpan{
				month:     int(ts.Month()) - 1,
				firstTime: c.Time,
				firstOpen: c.Open,
				lastTime:  c.Time,
				lastClose: c.Close,
			}
			continue
		}
		if c.Time < sp.firstTime {
			sp.firstTime = c.Time
			sp.firstOpen = c.Open
		}
		if c.Time >= sp.lastTime {
			sp.lastTime = c.Time
			sp.lastClose = c.Close
		}
	}
	for _, sp := range spans {
		if sp.month < 0 || sp.month >= 12 || sp.firstOpen <= 0 {
			continue
		}
		retPct := ((sp.lastClose - sp.firstOpen) / sp.firstOpen) * 100.0
		monthsAcc[sp.month].sumRet += retPct
		if retPct > 0 {
			monthsAcc[sp.month].wins++
		}
		monthsAcc[sp.month].count++
	}
	monthly := make([]SeasonalityMonthCell, 12)
	for i := 0; i < 12; i++ {
		a := monthsAcc[i]
		avgPct, winPct := 0.0, 0.0
		if a.count > 0 {
			avgPct = a.sumRet / float64(a.count)
			winPct = (float64(a.wins) / float64(a.count)) * 100.0
		}
		monthly[i] = SeasonalityMonthCell{
			Month:      i + 1,
			Label:      monthLabels[i],
			AvgRetPct:  avgPct,
			WinRatePct: winPct,
			Samples:    a.count,
		}
	}

	source := "candle-seasonality"
	if s.fixtureMode {
		source = "fixture"
	}
	snap := SeasonalitySnapshot{
		Venue:     v,
		Symbol:    sym,
		Hourly:    hourly,
		Monthly:   monthly,
		Source:    source,
		Fixture:   s.fixtureMode,
		UpdatedAt: s.now().UTC().Unix(),
	}
	if !s.fixtureMode {
		s.seasonalityCache.set(cacheKey, snap, 120*time.Second)
	}
	return snap, nil
}
