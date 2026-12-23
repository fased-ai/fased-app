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

func (s *Service) solanaProviderCandidates(requested string) ([]SolanaOHLCVProvider, error) {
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
			if s.cfg.QuotaCheckFunc != nil {
				if qErr := s.cfg.QuotaCheckFunc(p.ID(), "ohlcv"); qErr != nil {
					return nil, qErr
				}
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
		if s.cfg.QuotaCheckFunc != nil {
			if s.cfg.QuotaCheckFunc(id, "ohlcv") != nil {
				continue
			}
		}
		if p, ok := solanaOHLCVProviders[id]; ok {
			out = append(out, p)
		}
	}
	// Prefer keyless mint-native Jupiter charts ahead of pool-based GeckoTerminal so
	// Ondo/xStocks/RWA/low-pool tokens never fail with 404 or DexScreener pool cliffs.
	out = append(out, solanaOHLCVProviders["jupiter"], solanaOHLCVProviders["geckoterminal"])
	return out, nil
}

func (s *Service) getSolanaCandles(ctx context.Context, q CandleQuery, sym, iv string, opts TransformOptions, stepSec, startSec, endSec, nowSec int64, limit int) (CandleSeries, error) {
	mode := strings.ToLower(strings.TrimSpace(q.Mode))
	if mode != "mcap" {
		mode = "price"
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
	if explicitPool != "" {
		storageSym = "pool:" + poolMeta.Address
		if poolMeta.TokenSide == "quote" {
			storageSym += ":quote"
		}
	} else if poolMeta.Address != "" && !isAddr {
		storageSym = "pool:" + poolMeta.Address
		if poolMeta.TokenSide == "quote" {
			storageSym += ":quote"
		}
	}

	nowBucket := (nowSec / stepSec) * stepSec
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
		if q.ToSec == 0 && s.cache != nil {
			s.cache.UpsertCandles(VenueSolana, sym, iv, base)
		}
		source = "fixture"
		usedProv = "fixture"
	} else {
		cachedSQL, _ := s.store.queryCandles(ctx, VenueSolana, storageSym, iv, startSec, endSec, q.ToSec, limit)
		isHistPage := q.ToSec > 0 && endSec < nowBucket-stepSec
		if isHistPage && len(cachedSQL) >= max(1, (limit*4)/5) {
			base = cachedSQL
			source = "sqlite-cache"
		} else {
			providers, provErr := s.solanaProviderCandidates(q.Provider)
			if provErr != nil {
				return CandleSeries{}, provErr
			}
			// When the user explicitly selected a DEX pool, try pool-aware providers before mint-native Jupiter.
			if explicitPool != "" && strings.TrimSpace(q.Provider) == "" {
				reordered := make([]SolanaOHLCVProvider, 0, len(providers))
				var jupProv SolanaOHLCVProvider
				for _, p := range providers {
					if p.ID() == "jupiter" {
						jupProv = p
						continue
					}
					reordered = append(reordered, p)
				}
				if jupProv != nil {
					reordered = append(reordered, jupProv)
				}
				providers = reordered
			}
			provTag := providers[0].ID()
			cacheKey := fmt.Sprintf("sol:%s:%s:%s:%d:%d:%s", storageSym, iv, provTag, endSec, limit, strings.TrimSpace(q.Provider))
			ramTTL := 20 * time.Second
			if providers[0].RequiresKey() {
				ramTTL = 5 * time.Second
			}
			if hit, ok := s.candleCache.get(cacheKey); ok && len(hit) > 0 {
				base = hit
				source = provTag
				usedProv = provTag
			} else if len(cachedSQL) > 0 && cachedSQL[len(cachedSQL)-1].Time >= endSec-stepSec && providers[0].ID() == "geckoterminal" && s.client.checkCooldown("api.geckoterminal.com") != nil {
				base = cachedSQL
				source = "sqlite-cache"
				usedProv = "geckoterminal"
				rateLimited = true
				warnMsg = "GeckoTerminal rate-limit cooldown active; showing cached bars"
			} else {
				type solFetchOut struct {
					bars     []Candle
					provider string
					usedPool SolanaPoolInfo
				}
				res, err := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
					if hit, ok := s.candleCache.get(cacheKey); ok && len(hit) > 0 {
						return solFetchOut{bars: hit, provider: provTag, usedPool: poolMeta}, nil
					}
					fetchLimit := limit
					if !isHistPage && len(cachedSQL) > 0 && endSec > cachedSQL[len(cachedSQL)-1].Time {
						missing := int((endSec-cachedSQL[len(cachedSQL)-1].Time)/stepSec) + 3
						if missing < 10 {
							missing = 10
						}
						if missing < fetchLimit {
							fetchLimit = missing
						}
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
						if s.cfg.QuotaCheckFunc != nil {
							if qErr := s.cfg.QuotaCheckFunc(prov.ID(), "ohlcv"); qErr != nil {
								lastErr = qErr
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
						if s.cfg.QuotaRecordFunc != nil {
							host := "api.geckoterminal.com"
							switch prov.ID() {
							case "jupiter":
								host = "datapi.jup.ag"
							case "birdeye":
								host = "public-api.birdeye.so"
							case "coingecko_pro":
								host = "pro-api.coingecko.com"
							case "mobula":
								host = "api.mobula.io"
							}
							s.cfg.QuotaRecordFunc(prov.ID(), "ohlcv", host, 1)
						}
						merged := fetched
						if len(cachedSQL) > 0 {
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
						if q.ToSec == 0 && s.cache != nil {
							s.cache.UpsertCandles(VenueSolana, sym, iv, merged)
						}
						upCtx, upCancel := context.WithTimeout(ctx, 4*time.Second)
						if q.ToSec == 0 {
							_ = s.store.UpsertCandles(upCtx, VenueSolana, storageSym, iv, fetched)
						} else if s.historySpace(len(fetched)) {
							_, _ = s.store.InsertMissingCandles(upCtx, VenueSolana, storageSym, iv, fetched)
						}
						upCancel()
						if len(merged) > limit {
							merged = merged[len(merged)-limit:]
						}
						s.candleCache.set(cacheKey, merged, ramTTL)
						return solFetchOut{bars: merged, provider: prov.ID(), usedPool: chosenPool}, nil
					}
					return nil, lastErr
				})
				if ctx.Err() != nil {
					return CandleSeries{}, ctx.Err()
				}
				fetchErr = err
				if fetchErr == nil {
					if out, ok := res.(solFetchOut); ok && len(out.bars) > 0 {
						base = out.bars
						source = out.provider
						usedProv = out.provider
						if out.usedPool.Address != "" {
							poolMeta = out.usedPool
						}
					}
				}
			}
			if len(base) == 0 {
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
		if q.ToSec == 0 && s.cache != nil && len(base) > 0 {
			if wsBars, _, hasWS := s.cache.GetCandles(VenueSolana, sym, iv, limit); hasWS && len(wsBars) > 0 {
				wsTip := wsBars[len(wsBars)-1]
				baseTip := base[len(base)-1]
				if wsTip.Time == baseTip.Time {
					merged := cloneCandles(base)
					if wsTip.High > merged[len(merged)-1].High {
						merged[len(merged)-1].High = wsTip.High
					}
					if wsTip.Low > 0 && wsTip.Low < merged[len(merged)-1].Low {
						merged[len(merged)-1].Low = wsTip.Low
					}
					merged[len(merged)-1].Close = wsTip.Close
					base = merged
				} else if wsTip.Time > baseTip.Time {
					merged := make([]Candle, len(base), len(base)+1)
					copy(merged, base)
					merged = append(merged, wsTip)
					base = merged
				}
			}
		}
	}

	base = q.window(base, limit)
	var supply, mcapUSD float64
	if s.cfg.SolanaSupplyFunc != nil {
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
	return CandleSeries{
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
	}, nil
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
