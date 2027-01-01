package marketdata

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

func scaleCandlesMarketCap(bars []Candle, supply float64) []Candle {
	if len(bars) == 0 || supply <= 0 || math.IsNaN(supply) || math.IsInf(supply, 0) {
		return bars
	}
	out := cloneCandles(bars)
	for i := range out {
		out[i].Open *= supply
		out[i].High *= supply
		out[i].Low *= supply
		out[i].Close *= supply
	}
	return out
}

func (s *Service) solanaProviderCandidates(requested string, poolFirst bool) ([]SolanaOHLCVProvider, error) {
	req := strings.ToLower(strings.TrimSpace(requested))
	if req != "" && req != "auto" {
		p, ok := solanaOHLCVProviders[req]
		if !ok {
			return nil, fmt.Errorf("unsupported solana provider %q", requested)
		}
		if p.RequiresKey() {
			if _, ok := s.providerKey(p.ID()); !ok {
				return nil, fmt.Errorf("provider %q is disabled or missing API key in Usage & APIs", req)
			}
		}
		return []SolanaOHLCVProvider{p}, nil
	}
	order := []string{"birdeye", "coingecko_pro", "mobula"}
	out := make([]SolanaOHLCVProvider, 0, 5)
	for _, id := range order {
		if _, enabled := s.providerKey(id); !enabled {
			continue
		}
		if p, ok := solanaOHLCVProviders[id]; ok {
			out = append(out, p)
		}
	}
	// A selected pool takes precedence over the mint-wide chart.
	jupiter, gecko := solanaOHLCVProviders["jupiter"], solanaOHLCVProviders["geckoterminal"]
	if poolFirst {
		return append(out, gecko, jupiter), nil
	}
	return append(out, jupiter, gecko), nil

}

func (s *Service) getSolanaCandles(ctx context.Context, q CandleQuery, sym, iv string, opts TransformOptions, stepSec, startSec, endSec, nowSec int64, limit int) (CandleSeries, error) {
	mode := strings.ToLower(strings.TrimSpace(q.Mode))
	if mode != "mcap" {
		mode = "price"
	}
	if q.ToSec > 0 && mode == "mcap" {
		return CandleSeries{}, errors.New("historical market cap requires historical supply")
	}
	canonicalMint, isAddr := s.resolveMarketMint(ctx, sym)
	explicitPool := strings.TrimSpace(q.Pool)
	var candidatePools []SolanaPoolInfo
	if pools, pErr := s.ListSolanaPools(ctx, canonicalMint); pErr == nil && len(pools) > 0 {
		candidatePools = pools
	}
	var poolMeta SolanaPoolInfo
	if explicitPool != "" {
		poolMeta.Address = explicitPool
		for _, p := range candidatePools {
			if strings.EqualFold(p.Address, explicitPool) {
				poolMeta = p
				break
			}
		}
	} else if len(candidatePools) > 0 {
		poolMeta = candidatePools[0]
	}
	if poolMeta.TokenSide == "" {
		poolMeta.TokenSide = "base"
	}
	storageSym := "mint:" + canonicalMint
	if explicitPool != "" || (poolMeta.Address != "" && !isAddr) {
		storageSym = "pool:" + poolMeta.Address
		if poolMeta.TokenSide == "quote" {
			storageSym += ":quote"
		}
	}
	pinned := strings.ToLower(strings.TrimSpace(q.Provider))
	if pinned != "" && pinned != "auto" {
		if _, err := s.solanaProviderCandidates(pinned, false); err != nil {
			return CandleSeries{}, err
		}
		storageSym += ":" + pinned
	}
	nowBucket := candleStart(nowSec, stepSec)
	var (
		base        []Candle
		source      = "sqlite-cache"
		usedProv    = ""
		rateLimited bool
		warnMsg     string
		fetchErr    error
	)

	if s.fixtureMode {
		base = generateSyntheticCandles(VenueSolana, canonicalMint, stepSec, startSec, limit)
		if q.ToSec == 0 {
			_ = s.store.UpsertCandles(ctx, VenueSolana, storageSym, iv, base)
		}
		if q.ToSec == 0 && s.cache != nil && storageSym == "mint:"+canonicalMint {
			s.cache.UpsertCandles(VenueSolana, sym, iv, base)
		}
		source = "fixture"
		usedProv = "fixture"
	} else {
		read := func() ([]Candle, error) {
			return s.store.queryCandles(ctx, VenueSolana, storageSym, iv, startSec, endSec, q.ToSec, limit)
		}
		var cachedSQL []Candle
		if !q.trading {
			cachedSQL, _ = read()
		}
		isHistPage := q.ToSec > 0 && endSec < nowBucket-stepSec
		if isHistPage && len(cachedSQL) >= max(1, (limit*4)/5) {
			base = cachedSQL
			source = "sqlite-cache"
		} else {
			providers, provErr := s.solanaProviderCandidates(q.Provider, explicitPool != "" && pinned == "")
			if provErr != nil {
				return CandleSeries{}, provErr
			}
			identity := fmt.Sprintf("%s/%s/%s/%s/%s", storageSym, canonicalMint, poolMeta.Address, poolMeta.TokenSide, providers[0].ID())
			ramTTL := 20 * time.Second
			if providers[0].RequiresKey() {
				ramTTL = 5 * time.Second
			}
			out, err := s.chartPage(ctx, q, VenueSolana, identity, iv, endSec, limit, ramTTL, func(ctx context.Context) (chartPage, error) {
				fetchLimit := limit
				if q.ToSec == 0 && len(cachedSQL) > 0 && cachedSQL[0].Time <= startSec+stepSec && endSec > cachedSQL[len(cachedSQL)-1].Time {
					fetchLimit = min(limit, max(10, int((endSec-cachedSQL[len(cachedSQL)-1].Time)/stepSec)+3))
				}
				var lastErr error
				for _, prov := range providers {
					key := ""
					if prov.RequiresKey() {
						var enabled bool
						key, enabled = s.providerKey(prov.ID())
						if !enabled {
							lastErr = ErrDisabled
							continue
						}
					}
					poolsToTry := []SolanaPoolInfo{poolMeta}
					if explicitPool == "" && (prov.ID() == "geckoterminal" || prov.ID() == "coingecko_pro") && len(candidatePools) > 1 {
						maxPools := minInt(len(candidatePools), 3)
						poolsToTry = candidatePools[:maxPools]
					}
					var fetched []Candle
					var chosenPool = poolMeta
					var fErr error
					for _, tryPool := range poolsToTry {
						if (prov.ID() == "geckoterminal" || prov.ID() == "coingecko_pro") && strings.TrimSpace(tryPool.Address) == "" {
							fErr = errors.New("solana pool address unavailable")
							continue
						}
						side := tryPool.TokenSide
						if side == "" {
							side = "base"
						}
						fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
						fetched, fErr = prov.FetchOHLCV(fetchCtx, s.client, SolanaOHLCVRequest{
							Mint:           canonicalMint,
							Pool:           tryPool.Address,
							ExplicitPool:   explicitPool != "",
							HistoricalPage: q.ToSec > 0,
							TokenSide:      side,
							Interval:       iv,
							StartSec:       startSec,
							EndSec:         endSec,
							Limit:          fetchLimit,
						}, key)
						cancel()
						if fErr == nil && len(fetched) > 0 {
							chosenPool = tryPool
							break
						}
						// Only iterate multiple pools for pool-based providers.
						if prov.ID() != "geckoterminal" && prov.ID() != "coingecko_pro" {
							break
						}
					}
					if fErr != nil || len(fetched) == 0 {
						if fErr != nil {
							lastErr = fErr
						} else {
							lastErr = fmt.Errorf("%s returned no bars", prov.ID())
						}
						continue
					}
					if err := ctx.Err(); err != nil {
						return chartPage{}, err
					}
					merged := fetched
					if q.ToSec == 0 && len(cachedSQL) > 0 {
						byTime := make(map[int64]Candle, len(cachedSQL)+len(fetched))
						for _, c := range cachedSQL {
							byTime[c.Time] = c
						}
						for _, c := range fetched {
							byTime[c.Time] = c
						}
						comb := make([]Candle, 0, len(byTime))
						for _, c := range byTime {
							comb = append(comb, c)
						}
						if san, sErr := sanitizeCandles(comb); sErr == nil {
							merged = san
						}
					}
					if q.ToSec == 0 && s.cache != nil && storageSym == "mint:"+canonicalMint {
						s.cache.UpsertCandles(VenueSolana, sym, iv, merged)
					}
					return chartPage{bars: merged, provider: prov.ID(), usedPool: chosenPool}, s.persistPage(ctx, VenueSolana, storageSym, iv, fetched, q.ToSec > 0)
				}
				return chartPage{}, lastErr
			})
			if ctx.Err() != nil {
				return CandleSeries{}, ctx.Err()
			}
			if q.trading && err != nil {
				return CandleSeries{}, err
			}
			fetchErr = err
			if err == nil && len(out.bars) > 0 {
				base, source, usedProv, poolMeta = out.bars, out.provider, out.provider, out.usedPool
			}
			if q.ToSec > 0 && err == nil {
				base, err = read()
				if err != nil {
					return CandleSeries{}, err
				}
				source = "sqlite-cache"
			} else if !q.trading && len(base) == 0 {
				if len(cachedSQL) == 0 {
					cachedSQL, _ = s.store.queryCandles(ctx, VenueSolana, storageSym, iv, 0, endSec, q.ToSec, limit)
				}
				if len(cachedSQL) > 0 {
					base = cachedSQL
					source = "sqlite-cache"
					var rlErr *RateLimitError
					if errors.As(fetchErr, &rlErr) {
						rateLimited = true
						warnMsg = rlErr.Error()
					} else if fetchErr != nil {
						warnMsg = "Showing cached historical bars while upstream market feed recovers"
					}
				} else if fetchErr != nil {
					return CandleSeries{}, fetchErr
				}
			}
		}
		if !q.trading && q.ToSec == 0 && storageSym == "mint:"+canonicalMint {
			base = s.cache.chartTip(VenueSolana, sym, iv, base)
		}
	}

	base = q.window(base, limit)
	var supply, mcapUSD float64
	if q.ToSec > 0 || q.trading {
		poolMeta.MarketCapUSD, poolMeta.FDVUSD, poolMeta.LiquidityUSD = 0, 0, 0
	} else if s.cfg.SolanaSupplyFunc != nil {
		if sp, mc, ok := s.cfg.SolanaSupplyFunc(ctx, canonicalMint); ok {
			supply = sp
			mcapUSD = mc
		}
	}
	if mcapUSD <= 0 && poolMeta.MarketCapUSD > 0 {
		mcapUSD = poolMeta.MarketCapUSD
	}
	if mcapUSD <= 0 && poolMeta.FDVUSD > 0 {
		mcapUSD = poolMeta.FDVUSD
	}
	if supply <= 0 && mcapUSD > 0 && len(base) > 0 && base[len(base)-1].Close > 0 {
		supply = mcapUSD / base[len(base)-1].Close
	}
	if mcapUSD <= 0 && supply > 0 && len(base) > 0 {
		mcapUSD = supply * base[len(base)-1].Close
	}
	workBars := base
	if mode == "mcap" {
		if supply <= 0 {
			return CandleSeries{}, errors.New("token supply unavailable for Market-Cap mode")
		}
		workBars = scaleCandlesMarketCap(base, supply)
	}
	transformed, err := TransformCandles(workBars, opts)
	if err != nil {
		return CandleSeries{}, err
	}
	series := CandleSeries{
		Venue:            VenueSolana,
		Symbol:           sym,
		Interval:         iv,
		Style:            opts.Style,
		Candles:          transformed,
		Source:           source,
		Pool:             poolMeta.Address,
		PoolDEX:          poolMeta.DEX,
		PoolLiquidityUSD: poolMeta.LiquidityUSD,
		Mode:             mode,
		Supply:           supply,
		MarketCapUSD:     mcapUSD,
		Provider:         usedProv,
		RateLimited:      rateLimited,
		Warning:          warnMsg,
		Fixture:          s.fixtureMode,
		UpdatedAt:        nowSec,
	}
	if q.ToSec == 0 {
		series.checkTip(base, stepSec)
	}
	return series, nil
}

func (s *Service) providerKey(id string) (string, bool) {
	if s.cfg.ProviderKeyFunc == nil {
		return "", false
	}
	key, enabled := s.cfg.ProviderKeyFunc(id)
	key = strings.TrimSpace(key)
	if !enabled || key == "" {
		return "", false
	}
	return key, true
}
