package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Config parameterizes a marketdata Service.
type Config struct {
	DataDir                string
	FixtureMode            bool
	Now                    func() time.Time
	HTTPTransport          http.RoundTripper // Tests only.
	WSEndpoints            map[string]string // Tests only.
	FeedIdleGrace          time.Duration     // Tests only.
	FeedEmitInterval       time.Duration     // Tests only.
	SolanaPollInterval     time.Duration     // Tests only.
	ProviderKeyFunc        func(providerID string) (string, bool)
	QuotaCheckFunc         func(serviceID, source string) error
	QuotaRecordFunc        func(serviceID, source, host string, count int)
	SolanaSupplyFunc       func(ctx context.Context, mint string) (supply, mcapUSD float64, ok bool)
	SolanaPriceFunc        func(ctx context.Context, mint string) (priceUSD float64, ok bool)
	SolanaMintResolverFunc func(ctx context.Context, symbol string) (mint string, ok bool)
}

// Service unifies multi-venue market data connectors, deterministic chart transforms,
// monthly SQLite candle persistence, watchlists, lazy upstream WebSockets, and in-process pub/sub.
type Service struct {
	cfg                 Config
	store               *Store
	bus                 *Bus
	client              *upstreamClient
	cache               *FeedCache
	hub                 *FeedHub
	flight              *callGroup
	candleCache         *ttlCache[[]Candle]
	hlCatalogCache      *ttlCache[[]Instrument]
	lighterCatalogCache *ttlCache[[]Instrument]
	binanceCatalogCache *ttlCache[[]Instrument]
	yahooCatalogCache   *ttlCache[[]Instrument]
	poolListCache       *ttlCache[[]SolanaPoolInfo]
	dexPoolCache        *ttlCache[[]MultiChainDEXPool]
	bookCache           *ttlCache[OrderBookSnapshot]
	tradeCache          *ttlCache[[]TradeTick]
	cohortCache         *ttlCache[CohortSnapshot]
	macroCache          *ttlCache[[]MacroPoint]
	secCache            *ttlCache[[]SECFiling]
	compositeCache      *ttlCache[CompositeSnapshot]
	optionsGexCache     *ttlCache[OptionsGEXSnapshot]
	hlIntelCache        *ttlCache[HyperliquidIntelSnapshot]
	defiLlamaCache      *ttlCache[DeFiLlamaIntelSnapshot]
	calendarCache       *ttlCache[EconomicCalendarSnapshot]
	perpsMatrixCache    *ttlCache[PerpsMatrixSnapshot]
	screenerCache       *ttlCache[ScreenerHeatmapSnapshot]
	liqMapCache         *ttlCache[EstimatedLiqMapSnapshot]
	seasonalityCache    *ttlCache[SeasonalitySnapshot]
	cotCache            *ttlCache[CFTCCOTSnapshot]
	treasuryCache       *ttlCache[TreasuryYieldCurveSnapshot]
	etfFlowCache        *ttlCache[SpotETFFlowsSnapshot]
	btcOnchainCache     *ttlCache[BTCOnchainStatsSnapshot]
	okxLiqCache         *ttlCache[[]LiquidationEvent]
	okxCtValCache       *ttlCache[float64]
	gateLiqCache        *ttlCache[[]LiquidationEvent]
	gateMultCache       *ttlCache[float64]
	deribitLiqCache     *ttlCache[[]LiquidationEvent]
	krakenTickersCache  *ttlCache[[]krakenFuturesTicker]
	lighterFundingCache *ttlCache[map[string]float64]
	lighterStatsMu      sync.RWMutex
	lighterLiveStats    map[string]map[string]LighterMarketStats
	lighterLastGood     map[string][]Instrument
	binanceLastGood     []Instrument
	yahooLastGood       []Instrument
	rec                 recorderRuntime
	syncer              *syncWorker
	icons               *IconStore
	fixtureMode         bool
	now                 func() time.Time
}

// NewService opens the marketdata partition store, initializes the pub/sub bus,
// and seeds a default Core Desk watchlist if none exist.
func NewService(cfg Config) (*Service, error) {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	store, err := NewStore(cfg.DataDir, nowFn)
	if err != nil {
		return nil, err
	}
	bus := NewBus()
	cache := newFeedCache(nowFn)
	client := newUpstreamClient(cfg.HTTPTransport)
	client.now = nowFn
	client.telemetry = newVenueTelemetryStore(nowFn)
	client.poolCache = newTTLCache[string](256, nowFn)
	svc := &Service{
		cfg:                 cfg,
		store:               store,
		bus:                 bus,
		client:              client,
		cache:               cache,
		flight:              newCallGroup(),
		candleCache:         newTTLCache[[]Candle](128, nowFn),
		hlCatalogCache:      newTTLCache[[]Instrument](16, nowFn),
		lighterCatalogCache: newTTLCache[[]Instrument](4, nowFn),
		binanceCatalogCache: newTTLCache[[]Instrument](4, nowFn),
		yahooCatalogCache:   newTTLCache[[]Instrument](4, nowFn),
		poolListCache:       newTTLCache[[]SolanaPoolInfo](256, nowFn),
		dexPoolCache:        newTTLCache[[]MultiChainDEXPool](64, nowFn),
		bookCache:           newTTLCache[OrderBookSnapshot](128, nowFn),
		tradeCache:          newTTLCache[[]TradeTick](128, nowFn),
		cohortCache:         newTTLCache[CohortSnapshot](16, nowFn),
		macroCache:          newTTLCache[[]MacroPoint](64, nowFn),
		secCache:            newTTLCache[[]SECFiling](64, nowFn),
		compositeCache:      newTTLCache[CompositeSnapshot](32, nowFn),
		optionsGexCache:     newTTLCache[OptionsGEXSnapshot](32, nowFn),
		hlIntelCache:        newTTLCache[HyperliquidIntelSnapshot](16, nowFn),
		defiLlamaCache:      newTTLCache[DeFiLlamaIntelSnapshot](8, nowFn),
		calendarCache:       newTTLCache[EconomicCalendarSnapshot](8, nowFn),
		perpsMatrixCache:    newTTLCache[PerpsMatrixSnapshot](16, nowFn),
		screenerCache:       newTTLCache[ScreenerHeatmapSnapshot](8, nowFn),
		liqMapCache:         newTTLCache[EstimatedLiqMapSnapshot](64, nowFn),
		seasonalityCache:    newTTLCache[SeasonalitySnapshot](64, nowFn),
		cotCache:            newTTLCache[CFTCCOTSnapshot](4, nowFn),
		treasuryCache:       newTTLCache[TreasuryYieldCurveSnapshot](8, nowFn),
		etfFlowCache:        newTTLCache[SpotETFFlowsSnapshot](4, nowFn),
		btcOnchainCache:     newTTLCache[BTCOnchainStatsSnapshot](4, nowFn),
		okxLiqCache:         newTTLCache[[]LiquidationEvent](32, nowFn),
		okxCtValCache:       newTTLCache[float64](64, nowFn),
		gateLiqCache:        newTTLCache[[]LiquidationEvent](32, nowFn),
		gateMultCache:       newTTLCache[float64](64, nowFn),
		deribitLiqCache:     newTTLCache[[]LiquidationEvent](32, nowFn),
		krakenTickersCache:  newTTLCache[[]krakenFuturesTicker](4, nowFn),
		lighterFundingCache: newTTLCache[map[string]float64](4, nowFn),
		lighterLiveStats:    make(map[string]map[string]LighterMarketStats),
		lighterLastGood:     make(map[string][]Instrument),
		icons:               newIconStore(cfg.DataDir, client.http, cfg.FixtureMode, nowFn),
		fixtureMode:         cfg.FixtureMode,
		now:                 nowFn,
	}
	svc.hub = newFeedHub(hubOptions{
		fixtureMode:    cfg.FixtureMode,
		cache:          cache,
		bus:            bus,
		now:            nowFn,
		wsEndpoints:    cfg.WSEndpoints,
		idleGrace:      cfg.FeedIdleGrace,
		emitInterval:   cfg.FeedEmitInterval,
		solanaPollFreq: cfg.SolanaPollInterval,
		solanaPriceFn:  cfg.SolanaPriceFunc,
		hlCoinFn: func(hCtx context.Context, venue, sym string) string {
			return svc.resolveHyperliquidCoinForVenue(hCtx, venue, sym)
		},
		hlDexNamesFn: func(hCtx context.Context, venue string) []string {
			return svc.listHyperliquidPerpDexNames(hCtx, venue)
		},
		lighterMarketIDFn: func(lCtx context.Context, venue, sym string) (int, error) {
			if svc.client == nil {
				return 0, errors.New("lighter client unavailable")
			}
			return svc.client.resolveLighterMarketIDForVenue(lCtx, venue, sym)
		},
		onLighterStats: func(venue, canonSym string, stats LighterMarketStats) {
			if canonSym == "" {
				return
			}
			canonVenue := lighterCanonicalVenue(venue)
			svc.lighterStatsMu.Lock()
			if svc.lighterLiveStats == nil {
				svc.lighterLiveStats = make(map[string]map[string]LighterMarketStats)
			}
			if svc.lighterLiveStats[canonVenue] == nil {
				svc.lighterLiveStats[canonVenue] = make(map[string]LighterMarketStats)
			}
			svc.lighterLiveStats[canonVenue][canonSym] = stats
			svc.lighterStatsMu.Unlock()
		},
		depthSnapshotFn: func(dCtx context.Context, venue, sym string, futures bool) (OrderBookSnapshot, int64, error) {
			if svc.client == nil || venue != VenueBinance {
				return OrderBookSnapshot{}, 0, errors.New("depth snapshot unavailable")
			}
			return svc.client.fetchBinanceDepthSnapshot(dCtx, sym, 100, futures, svc.now().UTC().UnixMilli())
		},
		onReconnect: func(rCtx context.Context, venue string, syms []string, discAt time.Time) {
			svc.healReconnectGap(rCtx, venue, syms, discAt)
		},
	})
	svc.syncer = newSyncWorker(svc)
	// Zero-by-default: only auto-resume recorder if the owner previously enabled it in meta.sqlite.
	if rCfg, err := store.GetRecorderConfig(context.Background()); err == nil && rCfg.Enabled && len(rCfg.Symbols) > 0 {
		svc.startRecorderLoop(rCfg)
	}
	return svc, nil
}

// SeedDefaultWatchlists optionally populates a starter watchlist on explicit owner action.
func (s *Service) SeedDefaultWatchlists(ctx context.Context) error {
	existing, err := s.store.ListWatchlists(ctx)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return nil
	}
	_, err = s.store.SaveWatchlist(ctx, Watchlist{
		ID:       "core-desk",
		Name:     "Core Desk",
		Sections: []string{"Crypto", "Indices", "Stocks", "Commodities", "Forex"},
		Items: []WatchlistItem{
			{Venue: VenueHyperliquid, Symbol: "BTC", Label: "BTC", Interval: "1h", Style: StyleStandard, Section: "Crypto"},
			{Venue: VenueHyperliquid, Symbol: "ETH", Label: "ETH", Interval: "1h", Style: StyleStandard, Section: "Crypto"},
			{Venue: VenueHyperliquid, Symbol: "SOL", Label: "SOL", Interval: "15m", Style: StyleStandard, Section: "Crypto"},
			{Venue: VenueHyperliquid, Symbol: "ZEC", Label: "ZEC", Interval: "1h", Style: StyleStandard, Section: "Crypto"},
			{Venue: VenueHyperliquid, Symbol: "HYPE", Label: "HYPE", Interval: "1h", Style: StyleStandard, Section: "Crypto"},
			{Venue: VenueHyperliquid, Symbol: "XRP", Label: "XRP", Interval: "1h", Style: StyleStandard, Section: "Crypto"},
			{Venue: VenueHyperliquid, Symbol: "xyz:SP500", Label: "SP500", Interval: "1h", Style: StyleStandard, Section: "Indices"},
			{Venue: VenueHyperliquid, Symbol: "xyz:XYZ100", Label: "NDX 100", Interval: "1h", Style: StyleStandard, Section: "Indices"},
			{Venue: VenueYahoo, Symbol: "DJI", Label: "DJI", Interval: "1h", Style: StyleStandard, Section: "Indices"},
			{Venue: VenueYahoo, Symbol: "VIX", Label: "VIX", Interval: "1h", Style: StyleStandard, Section: "Indices"},
			{Venue: VenueYahoo, Symbol: "DXY", Label: "DXY", Interval: "1h", Style: StyleStandard, Section: "Indices"},
			{Venue: VenueHyperliquid, Symbol: "xyz:NVDA", Label: "NVDA", Interval: "1h", Style: StyleStandard, Section: "Stocks"},
			{Venue: VenueHyperliquid, Symbol: "xyz:AAPL", Label: "AAPL", Interval: "1h", Style: StyleStandard, Section: "Stocks"},
			{Venue: VenueHyperliquid, Symbol: "xyz:TSLA", Label: "TSLA", Interval: "1h", Style: StyleStandard, Section: "Stocks"},
			{Venue: VenueHyperliquid, Symbol: "xyz:MSFT", Label: "MSFT", Interval: "1h", Style: StyleStandard, Section: "Stocks"},
			{Venue: VenueHyperliquid, Symbol: "xyz:GOOGL", Label: "GOOGL", Interval: "1h", Style: StyleStandard, Section: "Stocks"},
			{Venue: VenueHyperliquid, Symbol: "xyz:GOLD", Label: "GOLD", Interval: "1h", Style: StyleStandard, Section: "Commodities"},
			{Venue: VenueHyperliquid, Symbol: "xyz:SILVER", Label: "SILVER", Interval: "1h", Style: StyleStandard, Section: "Commodities"},
			{Venue: VenueHyperliquid, Symbol: "xyz:CL", Label: "USOIL", Interval: "1h", Style: StyleStandard, Section: "Commodities"},
			{Venue: VenueHyperliquid, Symbol: "xyz:EUR", Label: "EURUSD", Interval: "1h", Style: StyleStandard, Section: "Forex"},
			{Venue: VenueLighter, Symbol: "GBPUSD", Label: "GBPUSD", Interval: "1h", Style: StyleStandard, Section: "Forex"},
			{Venue: VenueHyperliquid, Symbol: "xyz:JPY", Label: "USDJPY", Interval: "1h", Style: StyleStandard, Section: "Forex"},
		},
	})
	return err
}

// Close stops the sync worker, recorder, upstream feeds, releases the pub/sub bus, and closes all SQLite partitions cleanly.
func (s *Service) Close() error {
	if s.syncer != nil {
		s.syncer.stop()
	}
	s.StopRecorder()
	if s.hub != nil {
		s.hub.Close()
	}
	s.bus.Close()
	return s.store.Close()
}

// AcquireFeed reference-counts a lazy upstream WebSocket feed for (venue, symbol).
func (s *Service) AcquireFeed(venue, symbol string) func() {
	if s == nil || s.hub == nil {
		return func() {}
	}
	return s.hub.Acquire(venue, symbol)
}

// AcquireLiquidations reference-counts live liquidation WS feeds for a base asset across supported venues.
func (s *Service) AcquireLiquidations(rawBase string) func() {
	if s == nil || s.hub == nil {
		return func() {}
	}
	return s.hub.AcquireLiquidations(rawBase)
}

// AcquireAllMids reference-counts a Hyperliquid allMids WS feed (mainnet or testnet).
func (s *Service) AcquireAllMids(venue string) func() {
	if s == nil || s.hub == nil {
		return func() {}
	}
	return s.hub.AcquireAllMids(venue)
}

// MarkIntervalActive marks (venue, symbol, interval) so live trade ticks roll that timeframe incrementally.
func (s *Service) MarkIntervalActive(venue, symbol, interval string) {
	if s == nil || s.cache == nil {
		return
	}
	s.cache.MarkIntervalActive(venue, symbol, interval)
}

// GetAllMids returns a full mid-price snapshot for Hyperliquid mainnet or testnet,
// serving from FeedCache when fresh (< 5s) or fetching via singleflight REST /info allMids.
func (s *Service) GetAllMids(ctx context.Context, rawVenue string) (AllMidsPayload, error) {
	v, err := NormalizeVenue(rawVenue)
	if err != nil || (v != VenueHyperliquid && v != VenueHyperliquidTestnet && v != VenueLighter && v != VenueLighterTestnet && v != VenueBinance) {
		return AllMidsPayload{}, fmt.Errorf("allMids unsupported for venue %q", rawVenue)
	}
	nowMs := s.now().UTC().UnixMilli()
	if s.cache != nil {
		if mids, updatedMs, ok := s.cache.GetAllMids(v); ok && len(mids) > 0 && nowMs-updatedMs < 5000 {
			return AllMidsPayload{Venue: v, Full: true, Mids: mids, Timestamp: updatedMs}, nil
		}
	}
	if v == VenueBinance {
		items, bErr := s.listBinanceInstruments(ctx)
		if bErr != nil {
			return AllMidsPayload{}, bErr
		}
		mids := make(map[string]float64, len(items))
		for _, inst := range items {
			if inst.MarkPrice > 0 {
				mids[inst.Symbol] = inst.MarkPrice
			}
		}
		if s.cache != nil && len(mids) > 0 {
			s.cache.UpdateAllMids(v, mids, nowMs)
		}
		return AllMidsPayload{Venue: v, Full: true, Mids: mids, Timestamp: nowMs}, nil
	}
	if v == VenueLighter || v == VenueLighterTestnet {
		items, lErr := s.listLighterInstrumentsForVenue(ctx, v)
		if lErr != nil {
			return AllMidsPayload{}, lErr
		}
		mids := make(map[string]float64, len(items))
		for _, inst := range items {
			if inst.MarkPrice > 0 {
				mids[inst.Symbol] = inst.MarkPrice
			}
		}
		if s.cache != nil && len(mids) > 0 {
			s.cache.UpdateAllMids(v, mids, nowMs)
		}
		return AllMidsPayload{Venue: v, Full: true, Mids: mids, Timestamp: nowMs}, nil
	}
	if s.fixtureMode {
		mids := make(map[string]float64, 16)
		for _, inst := range fixtureHyperliquidCatalog(s.now().UTC().Unix()) {
			if inst.MarkPrice > 0 {
				if inst.CoinID != "" {
					mids[inst.CoinID] = inst.MarkPrice
				}
				if inst.Symbol != "" {
					mids[inst.Symbol] = inst.MarkPrice
				}
			}
		}
		if s.cache != nil {
			s.cache.UpdateAllMids(v, mids, nowMs)
		}
		return AllMidsPayload{Venue: v, Full: true, Mids: mids, Timestamp: nowMs}, nil
	}
	val, fErr := s.flight.Do("allmids:"+v, func() (any, error) {
		infoURL := hlInfoURLForVenue(v)
		dexes := s.listHyperliquidPerpDexNames(ctx, v)
		var (
			mainRaw []byte
			mainErr error
			dexRaws = make([][]byte, len(dexes))
			wg      sync.WaitGroup
		)
		wg.Add(1)
		go func() {
			defer wg.Done()
			mainRaw, mainErr = s.client.postJSON(ctx, infoURL, []byte(`{"type":"allMids"}`))
		}()
		sem := make(chan struct{}, 4)
		for i, dex := range dexes {
			d := strings.TrimSpace(dex)
			if d == "" {
				continue
			}
			wg.Add(1)
			go func(idx int, dexName string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-sem }()
				body, _ := json.Marshal(map[string]string{"type": "allMids", "dex": dexName})
				if raw, err := s.client.postJSON(ctx, infoURL, body); err == nil {
					dexRaws[idx] = raw
				}
			}(i, d)
		}
		wg.Wait()
		if mainErr != nil {
			return nil, mainErr
		}
		var rawMap map[string]string
		if uErr := json.Unmarshal(mainRaw, &rawMap); uErr != nil {
			return nil, uErr
		}
		parsed := make(map[string]float64, len(rawMap)+160)
		for coin, pxStr := range rawMap {
			if px, ok := parseFloatStrict(pxStr); ok && px > 0 && strings.TrimSpace(coin) != "" {
				parsed[coin] = px
			}
		}
		for _, dexRaw := range dexRaws {
			if len(dexRaw) == 0 {
				continue
			}
			var dexMap map[string]string
			if json.Unmarshal(dexRaw, &dexMap) == nil {
				for coin, pxStr := range dexMap {
					if px, ok := parseFloatStrict(pxStr); ok && px > 0 && strings.TrimSpace(coin) != "" {
						parsed[coin] = px
					}
				}
			}
		}
		ts := s.now().UTC().UnixMilli()
		if s.cache != nil && len(parsed) > 0 {
			s.cache.UpdateAllMids(v, parsed, ts)
		}
		return AllMidsPayload{Venue: v, Full: true, Mids: parsed, Timestamp: ts}, nil
	})
	if fErr != nil {
		if s.cache != nil {
			if mids, updatedMs, ok := s.cache.GetAllMids(v); ok && len(mids) > 0 {
				return AllMidsPayload{Venue: v, Full: true, Mids: mids, Timestamp: updatedMs}, nil
			}
		}
		return AllMidsPayload{}, fErr
	}
	return val.(AllMidsPayload), nil
}

func (s *Service) healReconnectGap(ctx context.Context, venue string, symbols []string, disconnectedAt time.Time) {
	if s == nil || s.fixtureMode || s.client == nil || len(symbols) == 0 {
		return
	}
	now := s.now().UTC()
	nowSec := now.Unix()
	nowMs := now.UnixMilli()
	fromSec := nowSec - 900
	if !disconnectedAt.IsZero() && disconnectedAt.Unix()-120 < fromSec {
		fromSec = disconnectedAt.Unix() - 120
	}
	if fromSec < nowSec-7200 {
		fromSec = nowSec - 7200
	}
	for _, sym := range symbols {
		if ctx.Err() != nil {
			return
		}
		if candles, err := s.client.fetchCandles(ctx, venue, sym, "1m", fromSec, nowSec, 120); err == nil && len(candles) > 0 {
			if clean, sErr := sanitizeCandles(candles); sErr == nil && len(clean) > 0 {
				var merged []Candle
				if s.cache != nil {
					merged = s.cache.UpsertCandles(venue, sym, "1m", clean)
				}
				if s.store != nil {
					_ = s.store.UpsertCandles(ctx, venue, sym, "1m", clean)
				}
				tip := clean[len(clean)-1]
				if len(merged) > 0 {
					tip = merged[len(merged)-1]
				}
				s.bus.Publish(Event{
					Type:      "candle",
					Venue:     venue,
					Symbol:    sym,
					Interval:  "1m",
					Style:     StyleStandard,
					Timestamp: nowMs,
					Payload:   tip,
				})
			}
		}
		if ticks, err := s.client.fetchTrades(ctx, venue, sym, 100); err == nil && len(ticks) > 0 && s.cache != nil {
			s.cache.AppendTrades(venue, sym, ticks)
		}
		if book, err := s.client.fetchOrderBook(ctx, venue, sym, 25, nowMs); err == nil && (len(book.Bids) > 0 || len(book.Asks) > 0) {
			if s.cache != nil {
				s.cache.SetOrderBook(venue, sym, book)
			}
			s.bus.Publish(Event{
				Type:      "orderbook",
				Venue:     venue,
				Symbol:    sym,
				Timestamp: nowMs,
				Payload:   book,
			})
		}
	}
}

// ActiveFeedConnections returns the number of active upstream WebSocket workers.
func (s *Service) ActiveFeedConnections() int {
	if s == nil || s.hub == nil {
		return 0
	}
	return s.hub.ActiveConnections()
}

// CachedCandles returns in-memory buffered candles for (venue, symbol, interval) when present.
func (s *Service) CachedCandles(venue, symbol, interval string, limit int) ([]Candle, bool) {
	if s == nil || s.cache == nil {
		return nil, false
	}
	v, err := NormalizeVenue(venue)
	if err != nil {
		return nil, false
	}
	sym, err := NormalizeSymbol(symbol)
	if err != nil {
		return nil, false
	}
	iv, err := NormalizeInterval(interval)
	if err != nil {
		return nil, false
	}
	bars, _, ok := s.cache.GetCandles(v, sym, iv, limit)
	return bars, ok
}

// Subscribe attaches a subscriber channel to the pub/sub bus.
func (s *Service) Subscribe(filter Filter) (<-chan Event, func()) {
	return s.bus.Subscribe(filter)
}

// SubscribeMulti attaches a single subscriber channel matching any of filters.
func (s *Service) SubscribeMulti(filters []Filter) (<-chan Event, func()) {
	return s.bus.SubscribeMulti(filters)
}

// BusHasSubscribers reports whether any active subscriber matches evt.
func (s *Service) BusHasSubscribers(evt Event) bool {
	if s == nil || s.bus == nil {
		return false
	}
	return s.bus.HasSubscribers(evt)
}

// Publish emits an event onto the in-process marketdata bus.
func (s *Service) Publish(evt Event) {
	if evt.Timestamp == 0 {
		evt.Timestamp = s.now().UTC().UnixMilli()
	}
	s.bus.Publish(evt)
}

// PruneOldPartitions deletes monthly SQLite candle files older than maxAgeDays.
func (s *Service) PruneOldPartitions(maxAgeDays int) (int, error) {
	return s.store.PruneOldPartitions(maxAgeDays)
}

// PruneRecorderPartitions enforces daily recorder retention and disk-budget pruning
// even while live recording is stopped.
func (s *Service) PruneRecorderPartitions(ctx context.Context) (int, error) {
	if s == nil || s.store == nil {
		return 0, nil
	}
	cfg, err := s.store.GetRecorderConfig(ctx)
	if err != nil {
		cfg = DefaultRecorderConfig()
	}
	return s.store.PruneRecorderPartitions(cfg.RetentionDays, int64(cfg.MaxDiskMB)*1024*1024)
}

// ListInstruments lists live/cached symbols across venues or for a specific venue.
func (s *Service) ListInstruments(ctx context.Context, venueFilter string) ([]Instrument, error) {
	nowSec := s.now().UTC().Unix()
	wantVenue := ""
	if strings.TrimSpace(venueFilter) != "" {
		v, err := NormalizeVenue(venueFilter)
		if err != nil {
			return nil, err
		}
		wantVenue = v
	}

	var all []Instrument
	if wantVenue == "" || wantVenue == VenueHyperliquid || wantVenue == VenueHyperliquidTestnet {
		hlVenue := VenueHyperliquid
		if wantVenue == VenueHyperliquidTestnet {
			hlVenue = VenueHyperliquidTestnet
		}
		if hlItems, err := s.listHyperliquidInstrumentsForVenue(ctx, hlVenue); err == nil && len(hlItems) > 0 {
			all = append(all, hlItems...)
		} else {
			for _, inst := range defaultInstrumentsCatalog(nowSec) {
				if inst.Venue == VenueHyperliquid {
					if hlVenue == VenueHyperliquidTestnet {
						inst.Venue = VenueHyperliquidTestnet
					}
					all = append(all, inst)
				}
			}
		}
	}
	if wantVenue == "" || wantVenue == VenueLighter || wantVenue == VenueLighterTestnet {
		ltVenue := VenueLighter
		if wantVenue == VenueLighterTestnet {
			ltVenue = VenueLighterTestnet
		}
		lighterItems, lErr := s.listLighterInstrumentsForVenue(ctx, ltVenue)
		if lErr != nil {
			if wantVenue == VenueLighter || wantVenue == VenueLighterTestnet {
				return nil, lErr
			}
		} else if len(lighterItems) > 0 {
			all = append(all, lighterItems...)
		}
	}
	if wantVenue == "" || wantVenue == VenueBinance {
		binanceItems, bErr := s.listBinanceInstruments(ctx)
		if bErr != nil {
			if wantVenue == VenueBinance {
				return nil, bErr
			}
		} else if len(binanceItems) > 0 {
			all = append(all, binanceItems...)
		}
	}
	if wantVenue == "" || wantVenue == VenueYahoo {
		yahooItems, yErr := s.listYahooInstruments(ctx)
		if yErr != nil {
			if wantVenue == VenueYahoo {
				return nil, yErr
			}
		} else if len(yahooItems) > 0 {
			all = append(all, yahooItems...)
		}
	}
	if wantVenue != VenueHyperliquid && wantVenue != VenueHyperliquidTestnet && wantVenue != VenueLighter && wantVenue != VenueLighterTestnet && wantVenue != VenueBinance && wantVenue != VenueYahoo {
		for _, inst := range defaultInstrumentsCatalog(nowSec) {
			if inst.Venue != VenueHyperliquid && inst.Venue != VenueBinance {
				all = append(all, inst)
			}
		}
	}
	if customFeeds, err := s.store.ListCustomFeeds(ctx); err == nil {
		seen := make(map[string]bool, len(customFeeds))
		for _, f := range customFeeds {
			if seen[f.Symbol] {
				continue
			}
			seen[f.Symbol] = true
			all = append(all, Instrument{
				Venue:      VenueCustom,
				Symbol:     f.Symbol,
				Base:       f.Symbol,
				Quote:      "CUSTOM",
				AssetClass: "custom",
				UpdatedAt:  f.UpdatedAt,
			})
		}
	}
	if wantVenue == "" {
		return all, nil
	}
	filtered := make([]Instrument, 0, len(all))
	for _, inst := range all {
		if inst.Venue == wantVenue {
			filtered = append(filtered, inst)
		}
	}
	return filtered, nil
}

// GetCandles returns normalized OHLCV or transformed candles, backed by monthly SQLite
// partitions and offline synthetic FixtureMode when configured.
func (s *Service) GetCandles(ctx context.Context, venue, symbol, interval string, opts TransformOptions, limit int) (CandleSeries, error) {
	return s.GetCandlesWithOptions(ctx, CandleQuery{
		Venue:    venue,
		Symbol:   symbol,
		Interval: interval,
		Options:  opts,
		Limit:    limit,
	})
}

func cloneCandles(in []Candle) []Candle {
	out := make([]Candle, len(in))
	copy(out, in)
	return out
}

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
			key := ""
			if s.cfg.ProviderKeyFunc != nil {
				key, _ = s.cfg.ProviderKeyFunc(p.ID())
			}
			if strings.TrimSpace(key) == "" {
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
		if s.cfg.ProviderKeyFunc == nil {
			continue
		}
		key, enabled := s.cfg.ProviderKeyFunc(id)
		if !enabled || strings.TrimSpace(key) == "" {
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
	canonicalMint := strings.TrimSpace(sym)
	isAddr := len(canonicalMint) >= 32 && len(canonicalMint) <= 44 && !strings.ContainsAny(canonicalMint, "/-:")
	if !isAddr && s.cfg.SolanaMintResolverFunc != nil {
		if resolved, ok := s.cfg.SolanaMintResolverFunc(ctx, canonicalMint); ok && len(resolved) >= 32 && len(resolved) <= 44 {
			canonicalMint = resolved
			isAddr = true
		}
	}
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
		_ = s.store.UpsertCandles(ctx, VenueSolana, storageSym, iv, base)
		if s.cache != nil {
			s.cache.UpsertCandles(VenueSolana, sym, iv, base)
		}
		source = "fixture"
		usedProv = "fixture"
	} else {
		cachedSQL, _ := s.store.QueryCandles(ctx, VenueSolana, storageSym, iv, startSec, endSec, limit)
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
				res, err := s.flight.Do(cacheKey, func() (any, error) {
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
						if prov.RequiresKey() && s.cfg.ProviderKeyFunc != nil {
							key, _ = s.cfg.ProviderKeyFunc(prov.ID())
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
							fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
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
						if s.cache != nil {
							s.cache.UpsertCandles(VenueSolana, sym, iv, merged)
						}
						upCtx, upCancel := context.WithTimeout(context.Background(), 4*time.Second)
						_ = s.store.UpsertCandles(upCtx, VenueSolana, storageSym, iv, fetched)
						upCancel()
						if len(merged) > limit {
							merged = merged[len(merged)-limit:]
						}
						s.candleCache.set(cacheKey, merged, ramTTL)
						return solFetchOut{bars: merged, provider: prov.ID(), usedPool: chosenPool}, nil
					}
					return nil, lastErr
				})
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
					cachedSQL, _ = s.store.QueryCandles(ctx, VenueSolana, storageSym, iv, 0, endSec, limit)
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

	if limit > 0 && len(base) > limit {
		base = base[len(base)-limit:]
	}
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

// GetCandlesWithOptions supports from/to historical pagination, Solana pool selection,
// Price vs Market-Cap scaling, and BYOK OHLCV providers.
func (s *Service) GetCandlesWithOptions(ctx context.Context, q CandleQuery) (CandleSeries, error) {
	v, err := NormalizeVenue(q.Venue)
	if err != nil {
		return CandleSeries{}, err
	}
	sym, err := NormalizeSymbol(q.Symbol)
	if err != nil {
		return CandleSeries{}, err
	}
	iv, err := NormalizeInterval(q.Interval)
	if err != nil {
		return CandleSeries{}, err
	}
	opts := q.Options
	style, err := NormalizeStyle(opts.Style)
	if err != nil {
		return CandleSeries{}, err
	}
	opts.Style = style
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	} else if limit > maxCandlesLimit {
		limit = maxCandlesLimit
	}

	stepSec, _ := IntervalSeconds(iv)
	nowSec := s.now().UTC().Unix()
	endSec := (nowSec / stepSec) * stepSec
	if q.ToSec > 0 {
		endSec = q.ToSec
	}
	startSec := endSec - int64(limit)*stepSec
	if q.FromSec > 0 {
		startSec = q.FromSec
	}

	if v == VenueSolana && style != StyleTick && style != StyleVolume {
		return s.getSolanaCandles(ctx, q, sym, iv, opts, stepSec, startSec, endSec, nowSec, limit)
	}

	if v == VenueDEX && style != StyleTick && style != StyleVolume {
		chain, poolAddr, ok := ParseDEXSymbol(sym)
		if !ok {
			return CandleSeries{}, fmt.Errorf("invalid multi-chain dex symbol %q (expected <chain>:<pool>)", sym)
		}
		var dexBars []Candle
		dexSource := "geckoterminal"
		if s.fixtureMode {
			dexBars = generateSyntheticCandles(VenueDEX, sym, stepSec, startSec, limit)
			dexSource = "fixture"
		} else {
			cacheKey := fmt.Sprintf("dex:%s:%s:%s:%d:%d", chain, poolAddr, iv, endSec, limit)
			if hit, ok := s.candleCache.get(cacheKey); ok && len(hit) > 0 {
				dexBars = hit
			} else {
				if s.cfg.QuotaCheckFunc != nil {
					if qErr := s.cfg.QuotaCheckFunc("geckoterminal", "ohlcv"); qErr != nil {
						return CandleSeries{}, qErr
					}
				}
				basePrefix := "https://api.geckoterminal.com/api/v2/networks/" + url.PathEscape(chain)
				fetched, fErr := fetchGeckoStyleOHLCV(ctx, s.client, basePrefix, SolanaOHLCVRequest{
					Pool:           poolAddr,
					ExplicitPool:   true,
					HistoricalPage: q.ToSec > 0,
					TokenSide:      "base",
					Interval:       iv,
					StartSec:       startSec,
					EndSec:         endSec,
					Limit:          limit,
				}, nil)
				if fErr != nil {
					return CandleSeries{}, fErr
				}
				if s.cfg.QuotaRecordFunc != nil {
					s.cfg.QuotaRecordFunc("geckoterminal", "ohlcv", "api.geckoterminal.com", 1)
				}
				dexBars = fetched
				if len(dexBars) > 0 {
					s.candleCache.set(cacheKey, dexBars, 20*time.Second)
					upCtx, upCancel := context.WithTimeout(context.Background(), 4*time.Second)
					_ = s.store.UpsertCandles(upCtx, VenueDEX, sym, iv, dexBars)
					upCancel()
				}
			}
		}
		transformed, tErr := TransformCandles(dexBars, opts)
		if tErr != nil {
			return CandleSeries{}, tErr
		}
		return CandleSeries{
			Venue:     VenueDEX,
			Symbol:    sym,
			Interval:  iv,
			Style:     opts.Style,
			Candles:   transformed,
			Source:    dexSource,
			Pool:      poolAddr,
			PoolDEX:   chain,
			Provider:  "geckoterminal",
			Fixture:   s.fixtureMode,
			UpdatedAt: nowSec,
		}, nil
	}

	if v == VenueFRED {
		pts, mErr := s.GetMacroSeries(ctx, sym, limit)
		if mErr != nil {
			return CandleSeries{}, mErr
		}
		type fredBar struct {
			ts  int64
			val float64
		}
		parsed := make([]fredBar, 0, len(pts))
		for _, pt := range pts {
			if math.IsNaN(pt.Value) || math.IsInf(pt.Value, 0) {
				continue
			}
			tm, tErr := time.Parse("2006-01-02", strings.TrimSpace(pt.Date))
			if tErr != nil {
				continue
			}
			parsed = append(parsed, fredBar{ts: tm.UTC().Unix(), val: pt.Value})
		}
		sort.Slice(parsed, func(i, j int) bool { return parsed[i].ts < parsed[j].ts })
		bars := make([]Candle, 0, len(parsed))
		for i, item := range parsed {
			open := item.val
			if i > 0 {
				open = parsed[i-1].val
			}
			if len(bars) > 0 && bars[len(bars)-1].Time == item.ts {
				last := &bars[len(bars)-1]
				last.Close = item.val
				last.High = math.Max(last.High, item.val)
				last.Low = math.Min(last.Low, item.val)
				continue
			}
			bars = append(bars, Candle{
				Time:   item.ts,
				Open:   open,
				High:   math.Max(open, item.val),
				Low:    math.Min(open, item.val),
				Close:  item.val,
				Volume: 0,
			})
		}
		src := VenueFRED
		if s.fixtureMode {
			src = "fixture"
		}
		return CandleSeries{
			Venue:     VenueFRED,
			Symbol:    strings.ToUpper(sym),
			Interval:  "1d",
			Style:     StyleStandard,
			Candles:   bars,
			Source:    src,
			Fixture:   s.fixtureMode,
			UpdatedAt: nowSec,
		}, nil
	}

	fetchSym := sym
	if (v == VenueHyperliquid || v == VenueHyperliquidTestnet) && !s.fixtureMode {
		fetchSym = s.resolveHyperliquidCoinForVenue(ctx, v, sym)
	}

	var base []Candle
	source := "cache"
	if v == VenueCustom {
		cached, qErr := s.store.QueryCandles(ctx, v, sym, iv, q.FromSec, q.ToSec, limit)
		if qErr != nil {
			return CandleSeries{}, qErr
		}
		if len(cached) == 0 {
			return CandleSeries{
				Venue:     v,
				Symbol:    sym,
				Interval:  iv,
				Style:     style,
				Candles:   []Candle{},
				Source:    "custom",
				UpdatedAt: nowSec,
			}, nil
		}
		base = cached
		source = "custom"
	} else if s.fixtureMode {
		base = generateSyntheticCandles(v, sym, stepSec, startSec, limit)
		_ = s.store.UpsertCandles(ctx, v, sym, iv, base)
		if s.cache != nil {
			s.cache.UpsertCandles(v, sym, iv, base)
		}
		source = "fixture"
	} else {
		fetchEnd := nowSec
		if q.ToSec > 0 {
			fetchEnd = q.ToSec
		}
		cacheKey := fmt.Sprintf("candles:%s:%s:%s:%d:%d:%d", v, venueQuerySymbol(v, fetchSym), iv, limit, q.FromSec, q.ToSec)
		if q.ToSec > 0 {
			if cachedHist, cErr := s.store.QueryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, limit); cErr == nil && len(cachedHist) >= limit {
				base = cachedHist
				source = "sqlite"
			}
		}
		if len(base) == 0 {
			if hit, ok := s.candleCache.get(cacheKey); ok && len(hit) > 0 {
				base = hit
				source = v
			} else {
				res, fetchErr := s.flight.Do(cacheKey, func() (any, error) {
					if hit, ok := s.candleCache.get(cacheKey); ok && len(hit) > 0 {
						return hit, nil
					}
					fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
					defer cancel()
					fetched, err := s.client.fetchCandles(fetchCtx, v, fetchSym, iv, startSec, fetchEnd, limit)
					if err != nil || len(fetched) == 0 {
						return nil, err
					}
					merged := fetched
					if q.ToSec == 0 && s.cache != nil {
						merged = s.cache.UpsertCandles(v, fetchSym, iv, fetched)
					}
					_ = s.store.UpsertCandles(fetchCtx, v, fetchSym, iv, merged)
					s.candleCache.set(cacheKey, merged, 2*time.Second)
					return merged, nil
				})
				if fetchErr == nil {
					if fetched, ok := res.([]Candle); ok && len(fetched) > 0 {
						base = fetched
						source = v
					}
				}
				if q.ToSec > 0 && len(base) < limit {
					if cachedHist, cErr := s.store.QueryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, limit); cErr == nil && len(cachedHist) > len(base) {
						base = cachedHist
						if source == "cache" {
							source = "sqlite"
						}
					}
				} else if q.ToSec == 0 && len(base) > 0 && len(base) < limit {
					if cachedAll, cErr := s.store.QueryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, limit); cErr == nil && len(cachedAll) > len(base) {
						base = cachedAll
					}
				}
				if len(base) == 0 {
					cached, cacheErr := s.store.QueryCandles(ctx, v, fetchSym, iv, startSec, fetchEnd, limit)
					if cacheErr == nil && len(cached) > 0 {
						base = cached
					} else if fetchErr != nil {
						return CandleSeries{}, fetchErr
					}
				}
			}
		}
		if q.ToSec == 0 && s.cache != nil && len(base) > 0 {
			if wsBars, _, hasWS := s.cache.GetCandles(v, fetchSym, iv, limit); hasWS && len(wsBars) > 0 {
				wsTip := wsBars[len(wsBars)-1]
				baseTip := base[len(base)-1]
				if wsTip.Time == baseTip.Time && wsTip.Volume > baseTip.Volume {
					merged := cloneCandles(base)
					merged[len(merged)-1] = wsTip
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
	if limit > 0 && len(base) > limit {
		base = base[len(base)-limit:]
	}

	if (style == StyleTick || style == StyleVolume) && v != VenueCustom {
		var ticks []TradeTick
		if s.fixtureMode {
			ticks = generateSyntheticTicks(v, sym, endSec*1000, 180)
		} else {
			if s.cache != nil {
				ticks, _, _ = s.cache.RecentTrades(v, sym, 500)
			}
			if len(ticks) < 10 {
				if restTicks, tErr := s.GetTrades(ctx, v, sym, 200); tErr == nil && len(restTicks) > 0 {
					ticks = mergeUniqueTrades(ticks, restTicks)
				}
			}
		}
		if len(ticks) > 0 {
			agg, aggErr := AggregateTicksToCandles(ticks, opts)
			if aggErr != nil {
				return CandleSeries{}, aggErr
			}
			if limit > 0 && len(agg) > limit {
				agg = agg[len(agg)-limit:]
			}
			series := CandleSeries{
				Venue:     v,
				Symbol:    sym,
				Interval:  iv,
				Style:     style,
				Candles:   agg,
				Source:    source,
				Fixture:   s.fixtureMode,
				UpdatedAt: nowSec,
			}
			s.Publish(Event{Type: "candle", Venue: v, Symbol: sym, Interval: iv, Style: style, Payload: series})
			return series, nil
		}
	}

	transformed, err := TransformCandles(base, opts)
	if err != nil {
		return CandleSeries{}, err
	}
	series := CandleSeries{
		Venue:     v,
		Symbol:    sym,
		Interval:  iv,
		Style:     style,
		Candles:   transformed,
		Source:    source,
		Fixture:   s.fixtureMode,
		UpdatedAt: nowSec,
	}
	if len(transformed) > 0 {
		s.Publish(Event{Type: "candle", Venue: v, Symbol: sym, Interval: iv, Style: style, Payload: transformed[len(transformed)-1]})
	}
	return series, nil
}

// GetOrderBook returns top-of-book L2 depth for a symbol.
func (s *Service) GetOrderBook(ctx context.Context, venue, symbol string, limit int) (OrderBookSnapshot, error) {
	v, err := NormalizeVenue(venue)
	if err != nil {
		return OrderBookSnapshot{}, err
	}
	sym, err := NormalizeSymbol(symbol)
	if err != nil {
		return OrderBookSnapshot{}, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	nowMs := s.now().UTC().UnixMilli()
	if s.fixtureMode {
		book := generateSyntheticOrderBook(v, sym, nowMs, limit)
		s.Publish(Event{Type: "orderbook", Venue: v, Symbol: sym, Payload: book})
		return book, nil
	}
	if s.cache != nil {
		if snap, updatedMs, ok := s.cache.GetOrderBook(v, sym, limit); ok && (nowMs-updatedMs) < 3000 {
			return snap, nil
		}
	}
	cacheKey := fmt.Sprintf("book:%s:%s:%d", v, venueQuerySymbol(v, sym), limit)
	if hit, ok := s.bookCache.get(cacheKey); ok {
		return hit, nil
	}
	res, err := s.flight.Do(cacheKey, func() (any, error) {
		if hit, ok := s.bookCache.get(cacheKey); ok {
			return hit, nil
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		fetchSym := sym
		if v == VenueHyperliquid || v == VenueHyperliquidTestnet {
			fetchSym = s.resolveHyperliquidCoinForVenue(fetchCtx, v, sym)
		}
		book, fetchErr := s.client.fetchOrderBook(fetchCtx, v, fetchSym, limit, nowMs)
		if fetchErr != nil {
			return OrderBookSnapshot{}, fetchErr
		}
		if s.cache != nil {
			s.cache.SetOrderBook(v, sym, book)
		}
		s.bookCache.set(cacheKey, book, time.Second)
		s.Publish(Event{Type: "orderbook", Venue: v, Symbol: sym, Payload: book})
		return book, nil
	})
	if err != nil {
		return OrderBookSnapshot{}, err
	}
	book, _ := res.(OrderBookSnapshot)
	return book, nil
}

// GetTrades returns recent trades for a venue and symbol.
func (s *Service) GetTrades(ctx context.Context, venue, symbol string, limit int) ([]TradeTick, error) {
	return s.GetTradesWithPool(ctx, venue, symbol, "", limit)
}

// GetTradesWithPool returns recent trades for a venue/symbol, honoring an explicit Solana DEX pool address when provided.
func (s *Service) GetTradesWithPool(ctx context.Context, venue, symbol, pool string, limit int) ([]TradeTick, error) {
	v, err := NormalizeVenue(venue)
	if err != nil {
		return nil, err
	}
	sym, err := NormalizeSymbol(symbol)
	if err != nil {
		return nil, err
	}
	cleanPool := strings.TrimSpace(pool)
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	nowMs := s.now().UTC().UnixMilli()
	if s.fixtureMode {
		return generateSyntheticTicks(v, sym, nowMs, limit), nil
	}
	if cleanPool == "" && s.cache != nil && s.ActiveFeedConnections() > 0 {
		if liveTicks, updatedMs, ok := s.cache.RecentTrades(v, sym, limit); ok && len(liveTicks) > 0 && (nowMs-updatedMs) < 5000 {
			return liveTicks, nil
		}
	}
	cacheKey := fmt.Sprintf("trades:%s:%s:%s:%d", v, venueQuerySymbol(v, sym), cleanPool, limit)
	if hit, ok := s.tradeCache.get(cacheKey); ok {
		return hit, nil
	}
	res, err := s.flight.Do(cacheKey, func() (any, error) {
		if hit, ok := s.tradeCache.get(cacheKey); ok {
			return hit, nil
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		var (
			trades   []TradeTick
			fetchErr error
		)
		if v == VenueSolana {
			poolAddr := cleanPool
			tokenSide := "base"
			if pools, pErr := s.ListSolanaPools(fetchCtx, sym); pErr == nil && len(pools) > 0 {
				if poolAddr == "" {
					poolAddr = pools[0].Address
					tokenSide = pools[0].TokenSide
				} else {
					for _, p := range pools {
						if strings.EqualFold(p.Address, poolAddr) {
							tokenSide = p.TokenSide
							break
						}
					}
				}
			}
			if poolAddr != "" {
				if s.cfg.QuotaCheckFunc != nil {
					if qErr := s.cfg.QuotaCheckFunc("geckoterminal", "trades"); qErr != nil {
						return nil, qErr
					}
				}
				trades, fetchErr = s.client.fetchSolanaPoolTrades(fetchCtx, poolAddr, tokenSide, limit)
				if fetchErr == nil && s.cfg.QuotaRecordFunc != nil {
					s.cfg.QuotaRecordFunc("geckoterminal", "trades", "api.geckoterminal.com", 1)
				}
			} else {
				trades, fetchErr = s.client.fetchTrades(fetchCtx, v, sym, limit)
			}
		} else {
			fetchSym := sym
			if v == VenueHyperliquid || v == VenueHyperliquidTestnet {
				fetchSym = s.resolveHyperliquidCoinForVenue(fetchCtx, v, sym)
			}
			trades, fetchErr = s.client.fetchTrades(fetchCtx, v, fetchSym, limit)
		}
		if fetchErr != nil {
			if v == VenueSolana && strings.Contains(strings.ToLower(fetchErr.Error()), "rate-limited") {
				if cleanPool == "" && s.cache != nil {
					if liveTicks, _, ok := s.cache.RecentTrades(v, sym, limit); ok && len(liveTicks) > 0 {
						return liveTicks, nil
					}
				}
			}
			return nil, fetchErr
		}
		if s.cache != nil && len(trades) > 0 && cleanPool == "" {
			s.cache.AppendTrades(v, sym, trades)
		}
		ttl := 1500 * time.Millisecond
		if v == VenueSolana {
			ttl = 15 * time.Second
		}
		s.tradeCache.set(cacheKey, trades, ttl)
		return trades, nil
	})
	if err != nil {
		return nil, err
	}
	trades, _ := res.([]TradeTick)
	return trades, nil
}

// GetFootprint computes orderflow footprint bars, delta, CVD, VPOC, VAH, and VAL.
func (s *Service) GetFootprint(ctx context.Context, venue, symbol, interval string, stepSize float64, limit int) (FootprintSeries, error) {
	return s.GetFootprintWithTickMult(ctx, venue, symbol, interval, stepSize, 1, limit)
}

// GetFootprintWithTickMult computes footprint bars with an optional integer tick aggregation multiplier (1..10).
func (s *Service) GetFootprintWithTickMult(ctx context.Context, venue, symbol, interval string, stepSize float64, tickMult, limit int) (FootprintSeries, error) {
	if limit <= 0 {
		limit = 48
	} else if limit > 200 {
		limit = 200
	}
	if tickMult < 1 || tickMult > 10 {
		tickMult = 1
	}
	candles, err := s.GetCandles(ctx, venue, symbol, interval, TransformOptions{Style: StyleStandard}, limit)
	if err != nil {
		return FootprintSeries{}, err
	}
	var ticks []TradeTick
	if s.fixtureMode {
		ticks, _ = s.GetTrades(ctx, venue, symbol, 150)
	} else {
		restTicks, _ := s.GetTrades(ctx, venue, symbol, 200)
		var ringTicks []TradeTick
		var recTicks []TradeTick
		if len(candles.Candles) > 0 {
			startMs := candles.Candles[0].Time * 1000
			endMs := s.now().UTC().UnixMilli() + 1000
			if s.cache != nil {
				ringTicks = s.cache.TradesInRange(candles.Venue, candles.Symbol, startMs, endMs)
			}
			if s.store != nil {
				recSym := firstNonEmptyStr(venueQuerySymbol(candles.Venue, candles.Symbol), candles.Symbol)
				if rec, rErr := s.store.QueryRecordedTrades(ctx, candles.Venue, recSym, "", startMs, endMs, 4000); rErr == nil {
					for _, rt := range rec {
						recTicks = append(recTicks, TradeTick{
							ID:    rt.TradeID,
							Time:  rt.TimeMs,
							Price: rt.Price,
							Size:  rt.Size,
							Side:  rt.Side,
						})
					}
				}
			}
		}
		ticks = mergeUniqueTrades(mergeUniqueTrades(recTicks, ringTicks), restTicks)
	}
	if stepSize <= 0 && len(candles.Candles) > 0 {
		stepSize = autoPriceStep(candles.Candles, 4.0) * float64(tickMult)
	}
	bars, err := ComputeFootprintAndProfile(candles.Candles, ticks, stepSize)
	if err != nil {
		return FootprintSeries{}, err
	}
	return FootprintSeries{
		Venue:     candles.Venue,
		Symbol:    candles.Symbol,
		Interval:  candles.Interval,
		StepSize:  stepSize,
		Bars:      bars,
		Source:    candles.Source,
		Fixture:   s.fixtureMode,
		UpdatedAt: s.now().UTC().Unix(),
	}, nil
}

func mergeUniqueTrades(a, b []TradeTick) []TradeTick {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]TradeTick, 0, len(a)+len(b))
	add := func(list []TradeTick) {
		for _, t := range list {
			key := fmt.Sprintf("%s|%d|%.8f|%.8f|%s", t.ID, t.Time, t.Price, t.Size, t.Side)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, t)
		}
	}
	add(a)
	add(b)
	return out
}

// GetMacroSeries returns FRED observations, cached in meta.sqlite.
func (s *Service) GetMacroSeries(ctx context.Context, seriesID string, limit int) ([]MacroPoint, error) {
	id, err := NormalizeSeriesID(seriesID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 120
	}
	nowSec := s.now().UTC().Unix()
	var pts []MacroPoint
	if s.fixtureMode {
		pts = generateSyntheticMacro(id, nowSec)
		_ = s.store.SaveMacroCache(ctx, id, pts)
	} else {
		cacheKey := "macro:" + id
		if hit, ok := s.macroCache.get(cacheKey); ok && len(hit) > 0 {
			pts = hit
		} else {
			res, fetchErr := s.flight.Do(cacheKey, func() (any, error) {
				if hit, ok := s.macroCache.get(cacheKey); ok && len(hit) > 0 {
					return hit, nil
				}
				fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
				defer cancel()
				fetched, err := s.client.fetchFREDSeries(fetchCtx, id, nowSec)
				if err != nil || len(fetched) == 0 {
					return nil, err
				}
				_ = s.store.SaveMacroCache(fetchCtx, id, fetched)
				s.macroCache.set(cacheKey, fetched, 5*time.Minute)
				return fetched, nil
			})
			if fetchErr == nil {
				if fetched, ok := res.([]MacroPoint); ok && len(fetched) > 0 {
					pts = fetched
				}
			}
			if len(pts) == 0 {
				cached, _, ok, cacheErr := s.store.LoadMacroCache(ctx, id)
				if cacheErr == nil && ok {
					pts = cached
				} else if fetchErr != nil {
					return nil, fetchErr
				}
			}
		}
	}
	if len(pts) > limit {
		pts = pts[len(pts)-limit:]
	}
	return pts, nil
}

// GetSECFilings fetches recent EDGAR filings for a company CIK.
func (s *Service) GetSECFilings(ctx context.Context, cik string, limit int) ([]SECFiling, error) {
	padded, err := NormalizeCIK(cik)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if s.fixtureMode {
		return generateSyntheticSECFilings(padded, limit), nil
	}
	cacheKey := fmt.Sprintf("sec:%s:%d", padded, limit)
	if hit, ok := s.secCache.get(cacheKey); ok {
		return hit, nil
	}
	res, err := s.flight.Do(cacheKey, func() (any, error) {
		if hit, ok := s.secCache.get(cacheKey); ok {
			return hit, nil
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
		defer cancel()
		filings, fetchErr := s.client.fetchSECFilings(fetchCtx, padded, limit)
		if fetchErr != nil {
			return nil, fetchErr
		}
		s.secCache.set(cacheKey, filings, 5*time.Minute)
		return filings, nil
	})
	if err != nil {
		return nil, err
	}
	filings, _ := res.([]SECFiling)
	return filings, nil
}

// GetCohorts returns ranked trader cohorts for a venue and window.
func (s *Service) GetCohorts(ctx context.Context, window string) (CohortSnapshot, error) {
	w, err := NormalizeCohortWindow(window)
	if err != nil {
		return CohortSnapshot{}, err
	}
	nowSec := s.now().UTC().Unix()
	if s.fixtureMode {
		return generateSyntheticCohorts(w, nowSec), nil
	}
	cacheKey := "cohorts:" + w
	if hit, ok := s.cohortCache.get(cacheKey); ok {
		return hit, nil
	}
	res, err := s.flight.Do(cacheKey, func() (any, error) {
		if hit, ok := s.cohortCache.get(cacheKey); ok {
			return hit, nil
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
		defer cancel()
		snap, fetchErr := s.client.fetchCohorts(fetchCtx, w, nowSec)
		if fetchErr != nil {
			return CohortSnapshot{}, fetchErr
		}
		s.cohortCache.set(cacheKey, snap, 60*time.Second)
		return snap, nil
	})
	if err != nil {
		return CohortSnapshot{}, err
	}
	snap, _ := res.(CohortSnapshot)
	return snap, nil
}

// ListWatchlists lists saved watchlists.
func (s *Service) ListWatchlists(ctx context.Context) ([]Watchlist, error) {
	return s.store.ListWatchlists(ctx)
}

// SaveWatchlist creates or updates a watchlist and notifies bus listeners.
func (s *Service) SaveWatchlist(ctx context.Context, w Watchlist) (Watchlist, error) {
	saved, err := s.store.SaveWatchlist(ctx, w)
	if err != nil {
		return Watchlist{}, err
	}
	s.Publish(Event{Type: "watchlist", Payload: saved})
	return saved, nil
}

// DeleteWatchlist deletes a watchlist by ID and notifies bus listeners.
func (s *Service) DeleteWatchlist(ctx context.Context, id string) (bool, error) {
	deleted, err := s.store.DeleteWatchlist(ctx, id)
	if err != nil {
		return false, err
	}
	if deleted {
		s.Publish(Event{Type: "watchlist", Payload: map[string]any{"deletedId": id}})
	}
	return deleted, nil
}

// ListDrawings lists saved chart drawings with optional venue, symbol, and interval filters.
func (s *Service) ListDrawings(ctx context.Context, venue, symbol, interval string) ([]ChartDrawing, error) {
	var cleanVenue, cleanSymbol, cleanInterval string
	if strings.TrimSpace(venue) != "" {
		v, err := NormalizeVenue(venue)
		if err != nil {
			return nil, err
		}
		cleanVenue = v
	}
	if strings.TrimSpace(symbol) != "" {
		sym, err := NormalizeSymbol(symbol)
		if err != nil {
			return nil, err
		}
		cleanSymbol = sym
	}
	if strings.TrimSpace(interval) != "" {
		iv, err := NormalizeInterval(interval)
		if err != nil {
			return nil, err
		}
		cleanInterval = iv
	}
	return s.store.ListDrawings(ctx, cleanVenue, cleanSymbol, cleanInterval)
}

// GetDrawing returns a saved chart drawing by ID.
func (s *Service) GetDrawing(ctx context.Context, id string) (ChartDrawing, bool, error) {
	return s.store.GetDrawing(ctx, id)
}

// SaveDrawing validates and persists a chart drawing, then publishes a drawing event.
func (s *Service) SaveDrawing(ctx context.Context, d ChartDrawing) (ChartDrawing, error) {
	saved, err := s.store.SaveDrawing(ctx, d)
	if err != nil {
		return ChartDrawing{}, err
	}
	s.Publish(Event{
		Type:      "drawing",
		Venue:     saved.Venue,
		Symbol:    saved.Symbol,
		Interval:  saved.Interval,
		Timestamp: saved.UpdatedAt,
		Payload:   saved,
	})
	return saved, nil
}

// DeleteDrawing deletes a saved chart drawing by ID and notifies bus listeners.
func (s *Service) DeleteDrawing(ctx context.Context, id string) (bool, error) {
	deleted, err := s.store.DeleteDrawing(ctx, id)
	if err != nil {
		return false, err
	}
	if deleted {
		s.Publish(Event{
			Type:      "drawing",
			Timestamp: s.now().UTC().Unix(),
			Payload:   map[string]any{"deletedId": strings.TrimSpace(id)},
		})
	}
	return deleted, nil
}

// ListCustomFeeds returns stored custom ingested OHLCV feed summaries.
func (s *Service) ListCustomFeeds(ctx context.Context) ([]CustomFeedSummary, error) {
	return s.store.ListCustomFeeds(ctx)
}

// DeleteCustomFeed deletes an imported OHLCV feed summary and any cached candles.
func (s *Service) DeleteCustomFeed(ctx context.Context, venue, symbol, interval string) error {
	return s.store.DeleteCustomFeed(ctx, venue, symbol, interval)
}

// IngestCustomCandles parses CSV, JSON, or NDJSON OHLCV candles, stores them under the requested
// venue (defaulting to "custom"), and publishes a candle event on the bus for reactive charts.
func (s *Service) IngestCustomCandles(ctx context.Context, req IngestCandlesRequest) (CustomFeedSummary, error) {
	targetVenue := VenueCustom
	if strings.TrimSpace(req.Venue) != "" {
		v, vErr := NormalizeVenue(req.Venue)
		if vErr != nil {
			return CustomFeedSummary{}, vErr
		}
		targetVenue = v
	}
	sym, err := NormalizeSymbol(req.Symbol)
	if err != nil {
		return CustomFeedSummary{}, err
	}
	if targetVenue == VenueHyperliquid || targetVenue == VenueHyperliquidTestnet {
		sym = s.resolveHyperliquidCoinForVenue(ctx, targetVenue, sym)
	} else if targetVenue != VenueCustom && targetVenue != VenueSolana {
		sym = venueQuerySymbol(targetVenue, sym)
	}
	iv, err := NormalizeInterval(req.Interval)
	if err != nil {
		return CustomFeedSummary{}, err
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		if strings.TrimSpace(req.CSV) != "" {
			format = "csv"
		} else if strings.TrimSpace(req.NDJSON) != "" {
			format = "ndjson"
		} else {
			format = "json"
		}
	}
	var candles []Candle
	switch format {
	case "csv":
		candles, err = ParseCSVOHLCV(req.CSV)
	case "json":
		if len(req.Candles) > 0 {
			candles, err = normalizeCandleSlice(req.Candles)
		} else {
			candles, err = ParseFlexibleJSONCandles(req.CSV)
		}
	case "ndjson", "jsonl":
		raw := req.NDJSON
		if strings.TrimSpace(raw) == "" {
			raw = req.CSV
		}
		candles, err = ParseFlexibleJSONCandles(raw)
	default:
		return CustomFeedSummary{}, fmt.Errorf("unsupported ingest format %q", req.Format)
	}
	if err != nil {
		return CustomFeedSummary{}, err
	}
	mergeMode := strings.ToLower(strings.TrimSpace(req.MergeMode))
	if mergeMode != "overwrite" {
		mergeMode = "fill_missing"
	}
	insertedCount := len(candles)
	skippedCount := 0
	if mergeMode == "fill_missing" {
		n, iErr := s.store.InsertMissingCandles(ctx, targetVenue, sym, iv, candles)
		if iErr != nil {
			return CustomFeedSummary{}, iErr
		}
		insertedCount = n
		skippedCount = len(candles) - n
		if skippedCount < 0 {
			skippedCount = 0
		}
	} else {
		if err := s.store.UpsertCandles(ctx, targetVenue, sym, iv, candles); err != nil {
			return CustomFeedSummary{}, err
		}
	}
	if s.cache != nil && mergeMode == "overwrite" {
		s.cache.UpsertCandles(targetVenue, sym, iv, candles)
	}
	if s.candleCache != nil {
		s.candleCache.deletePrefix(fmt.Sprintf("candles:%s:", targetVenue))
	}
	latest := candles[len(candles)-1]
	summary := CustomFeedSummary{
		Venue:         targetVenue,
		Symbol:        sym,
		Interval:      iv,
		BarCount:      len(candles),
		InsertedCount: insertedCount,
		SkippedCount:  skippedCount,
		MergeMode:     mergeMode,
		LastTime:      latest.Time,
		UpdatedAt:     s.now().UTC().Unix(),
	}
	if err := s.store.UpsertCustomFeedMeta(ctx, summary); err != nil {
		return CustomFeedSummary{}, err
	}
	s.Publish(Event{
		Type:      "candle",
		Venue:     targetVenue,
		Symbol:    sym,
		Interval:  iv,
		Style:     StyleStandard,
		Timestamp: latest.Time,
		Payload:   latest,
	})
	return summary, nil
}

// BackfillCandles performs bounded, rate-limited SQLite historical candle warmup across target pairs.
func (s *Service) BackfillCandles(ctx context.Context, req BackfillRequest) (BackfillResult, error) {
	if len(req.Targets) == 0 {
		return BackfillResult{}, nil
	}
	targets := req.Targets
	if len(targets) > 10 {
		targets = targets[:10]
	}
	ivs := req.Intervals
	if len(ivs) == 0 {
		ivs = []string{"15m", "1h", "4h", "1d"}
	}
	if len(ivs) > 4 {
		ivs = ivs[:4]
	}
	barsPer := req.BarsPerInterval
	if barsPer <= 0 {
		barsPer = 300
	}
	if barsPer < 100 {
		barsPer = 100
	}
	if barsPer > 500 {
		barsPer = 500
	}
	skipThreshold := min(barsPer, 200)
	nowSec := s.now().UTC().Unix()
	var res BackfillResult
	firstCall := true
	var paceTicker *time.Ticker
	if !s.fixtureMode {
		paceTicker = time.NewTicker(450 * time.Millisecond)
		defer paceTicker.Stop()
	}

	for _, tgt := range targets {
		v, vErr := NormalizeVenue(tgt.Venue)
		if vErr != nil || v == VenueCustom {
			res.Skipped++
			continue
		}
		sym, sErr := NormalizeSymbol(tgt.Symbol)
		if sErr != nil {
			res.Skipped++
			continue
		}
		fetchSym := sym
		if (v == VenueHyperliquid || v == VenueHyperliquidTestnet) && !s.fixtureMode {
			fetchSym = s.resolveHyperliquidCoinForVenue(ctx, v, sym)
		}
		for _, rawIv := range ivs {
			iv, ivErr := NormalizeInterval(rawIv)
			if ivErr != nil {
				res.Skipped++
				continue
			}
			stepSec, _ := IntervalSeconds(iv)
			startSec := nowSec - int64(barsPer)*stepSec
			if startSec < 0 {
				startSec = 0
			}
			existing, qErr := s.store.QueryCandles(ctx, v, fetchSym, iv, startSec, nowSec, barsPer)
			if qErr == nil && len(existing) >= skipThreshold {
				res.Skipped++
				continue
			}
			if !firstCall && paceTicker != nil {
				select {
				case <-ctx.Done():
					res.Errors = append(res.Errors, ctx.Err().Error())
					return res, nil
				case <-paceTicker.C:
				}
			}
			firstCall = false
			if _, gErr := s.GetCandles(ctx, v, sym, iv, TransformOptions{Style: StyleStandard}, barsPer); gErr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s %s %s: %v", v, sym, iv, gErr))
			} else {
				res.Warmed++
			}
		}
	}
	return res, nil
}

func defaultInstrumentsCatalog(nowSec int64) []Instrument {
	return []Instrument{
		{Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", Quote: "USDC", AssetClass: "crypto_perp", TickSize: 1.0, LotSize: 0.001, MaxLeverage: 40, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "ETH", Base: "ETH", Quote: "USDC", AssetClass: "crypto_perp", TickSize: 0.1, LotSize: 0.01, MaxLeverage: 25, UpdatedAt: nowSec},
		{Venue: VenueHyperliquid, Symbol: "SOL", Base: "SOL", Quote: "USDC", AssetClass: "crypto_perp", TickSize: 0.01, LotSize: 0.1, MaxLeverage: 20, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "BTCUSDT", Base: "BTC", Quote: "USDT", AssetClass: "crypto_spot", TickSize: 0.01, LotSize: 0.0001, UpdatedAt: nowSec},
		{Venue: VenueBinance, Symbol: "ETHUSDT", Base: "ETH", Quote: "USDT", AssetClass: "crypto_spot", TickSize: 0.01, LotSize: 0.001, UpdatedAt: nowSec},
		{Venue: VenueBybit, Symbol: "BTCUSDT", Base: "BTC", Quote: "USDT", AssetClass: "crypto_perp", TickSize: 0.1, LotSize: 0.001, MaxLeverage: 50, UpdatedAt: nowSec},
		{Venue: VenueKraken, Symbol: "XBTUSD", Base: "BTC", Quote: "USD", AssetClass: "crypto_spot", TickSize: 0.1, LotSize: 0.0001, UpdatedAt: nowSec},
		{Venue: VenueSolana, Symbol: "So11111111111111111111111111111111111111112", Base: "SOL", Quote: "USDC", AssetClass: "solana_dex", TickSize: 0.01, LotSize: 0.01, UpdatedAt: nowSec},
		{Venue: VenueOKX, Symbol: "BTC-USDT-SWAP", Base: "BTC", Quote: "USDT", AssetClass: "crypto_perp", TickSize: 0.1, LotSize: 0.01, MaxLeverage: 50, UpdatedAt: nowSec},
		{Venue: VenueCoinbase, Symbol: "BTC-USD", Base: "BTC", Quote: "USD", AssetClass: "crypto_spot", TickSize: 0.01, LotSize: 0.0001, UpdatedAt: nowSec},
		{Venue: VenueDeribit, Symbol: "BTC-PERPETUAL", Base: "BTC", Quote: "USD", AssetClass: "crypto_perp", TickSize: 0.5, LotSize: 10, MaxLeverage: 50, UpdatedAt: nowSec},
		{Venue: VenueAlpaca, Symbol: "SPY", Base: "SPY", Quote: "USD", AssetClass: "equity", TickSize: 0.01, LotSize: 1, UpdatedAt: nowSec},
		{Venue: VenueAlpaca, Symbol: "NVDA", Base: "NVDA", Quote: "USD", AssetClass: "equity", TickSize: 0.01, LotSize: 1, UpdatedAt: nowSec},
		{Venue: VenueFRED, Symbol: "CPIAUCSL", Base: "CPIAUCSL", Quote: "INDEX", AssetClass: "macro", UpdatedAt: nowSec},
		{Venue: VenueSEC, Symbol: "0000320193", Base: "AAPL", Quote: "USD", AssetClass: "sec_filing", UpdatedAt: nowSec},
	}
}

func seedPriceForSymbol(venue, symbol string) (float64, uint64) {
	h := fnv.New64a()
	_, _ = h.Write([]byte(venue + ":" + symbol))
	digest := h.Sum64()
	base := normalizeCoinBase(symbol)
	switch base {
	case "BTC", "XBT":
		return 94500.0, digest
	case "ETH":
		return 3350.0, digest
	case "SOL", "SO11111111111111111111111111111111111111112":
		return 218.0, digest
	case "SPY":
		return 598.40, digest
	case "NVDA":
		return 142.85, digest
	case "AAPL":
		return 234.50, digest
	default:
		return 100.0 + float64(digest%500), digest
	}
}

func syntheticBarPrice(basePrice float64, seed uint64, idx int64) float64 {
	f := float64(idx)
	s := float64(seed % 97)
	phase := f*0.19 + s*0.03
	drift := math.Sin(f*0.05+float64(seed%31)*0.1)*0.026 +
		math.Sin(phase)*0.014 +
		math.Cos(phase*0.5)*0.008 +
		math.Sin(f*1.45+s)*0.012
	return math.Max(basePrice*(1.0+drift), basePrice*0.25)
}

func generateSyntheticCandles(venue, symbol string, stepSec, startSec int64, count int) []Candle {
	if stepSec <= 0 {
		stepSec = 3600
	}
	basePrice, seed := seedPriceForSymbol(venue, symbol)
	barPrice := func(idx int64) float64 {
		return syntheticBarPrice(basePrice, seed, idx)
	}
	out := make([]Candle, 0, count)
	for i := 0; i < count; i++ {
		ts := startSec + int64(i)*stepSec
		barIdx := ts / stepSec
		open := barPrice(barIdx - 1)
		closePrice := barPrice(barIdx)
		absIdx := int(barIdx & 0x7fffffff)
		wick := math.Abs(open) * (0.003 + float64((absIdx+int(seed%7))%5)*0.001)
		high := math.Max(open, closePrice) + wick
		low := math.Max(math.Min(open, closePrice)-wick, 1e-6)
		vol := 120.0 + float64((absIdx*17+int(seed%53))%300)*1.75
		buyRatio := 0.45
		if closePrice >= open {
			buyRatio = 0.62
		}
		out = append(out, Candle{
			Time:       ts,
			Open:       round2(open),
			High:       round2(high),
			Low:        round2(low),
			Close:      round2(closePrice),
			Volume:     round2(vol),
			BuyVolume:  round2(vol * buyRatio),
			SellVolume: round2(vol * (1 - buyRatio)),
			Trades:     int64(45 + (absIdx*11)%140),
		})
	}
	return out
}

func generateSyntheticOrderBook(venue, symbol string, nowMs int64, levels int) OrderBookSnapshot {
	basePrice, seed := seedPriceForSymbol(venue, symbol)
	mid := round2(syntheticBarPrice(basePrice, seed, (nowMs/1000)/3600))
	step := math.Max(mid*0.0005, 0.01)
	bids := make([]OrderBookLevel, 0, levels)
	asks := make([]OrderBookLevel, 0, levels)
	var bidRun, askRun float64
	for i := 0; i < levels; i++ {
		offset := float64(i+1) * step
		sz := 1.5 + float64((i*3)%11)*0.4
		bidRun += sz
		askRun += sz * 1.05
		bids = append(bids, OrderBookLevel{Price: round2(mid - offset), Size: round2(sz), Total: round2(bidRun)})
		asks = append(asks, OrderBookLevel{Price: round2(mid + offset), Size: round2(sz * 1.05), Total: round2(askRun)})
	}
	snap := buildOrderBookSnapshot(venue, symbol, nowMs, bids, asks, "fixture")
	snap.Fixture = true
	return snap
}

func generateSyntheticTicks(venue, symbol string, endMs int64, count int) []TradeTick {
	basePrice, seed := seedPriceForSymbol(venue, symbol)
	mid := round2(syntheticBarPrice(basePrice, seed, (endMs/1000)/3600))
	out := make([]TradeTick, 0, count)
	for i := 0; i < count; i++ {
		ts := endMs - int64(count-1-i)*1500
		offset := math.Sin(float64(i)*0.4+float64(seed%19)) * mid * 0.0025
		side := "buy"
		if (i+int(seed))%3 == 0 {
			side = "sell"
		}
		out = append(out, TradeTick{
			ID:    fmt.Sprintf("fix-%d", ts),
			Time:  ts,
			Price: round2(math.Max(mid+offset, 1e-4)),
			Size:  round2(0.15 + float64((i*7)%19)*0.12),
			Side:  side,
		})
	}
	return out
}

func generateSyntheticMacro(seriesID string, nowSec int64) []MacroPoint {
	base := 310.5
	if seriesID == "UNRATE" {
		base = 4.1
	} else if seriesID == "DFF" {
		base = 4.5
	}
	out := make([]MacroPoint, 0, 12)
	endMonth := time.Unix(nowSec, 0).UTC()
	for i := 11; i >= 0; i-- {
		d := endMonth.AddDate(0, -i, 0).Format("2006-01-01")
		out = append(out, MacroPoint{
			SeriesID:  seriesID,
			Date:      d,
			Value:     round2(base + float64(11-i)*0.15),
			Source:    "fixture",
			UpdatedAt: nowSec,
		})
	}
	return out
}

func generateSyntheticSECFilings(cik string, limit int) []SECFiling {
	forms := []string{"10-Q", "8-K", "10-K", "4"}
	n := minInt(limit, 8)
	out := make([]SECFiling, 0, n)
	for i := 0; i < n; i++ {
		form := forms[i%len(forms)]
		acc := fmt.Sprintf("0000320193-26-%06d", 1000+i)
		out = append(out, SECFiling{
			CIK:             cik,
			Company:         "Fixture Issuer Corp",
			Form:            form,
			FilingDate:      fmt.Sprintf("2026-%02d-15", 11-(i%10)),
			AccessionNumber: acc,
			PrimaryDocument: "filing.htm",
			URL:             fmt.Sprintf("https://www.sec.gov/Archives/edgar/data/%s/%s/filing.htm", strings.TrimLeft(cik, "0"), strings.ReplaceAll(acc, "-", "")),
			Description:     form + " periodic report",
		})
	}
	return out
}

func generateSyntheticCohorts(window string, nowSec int64) CohortSnapshot {
	return finalizeCohortSnapshot([]CohortEntry{
		{Address: "0x1111111111111111111111111111111111111111", DisplayName: "desk-alpha", AccountValue: 2450000, DayROI: 0.042, WeekROI: 0.148, MonthROI: 0.312, AllTimeROI: 1.84, Rank: 1},
		{Address: "0x2222222222222222222222222222222222222222", DisplayName: "delta-neutral-1", AccountValue: 1820000, DayROI: 0.019, WeekROI: 0.084, MonthROI: 0.205, AllTimeROI: 1.12, Rank: 2},
		{Address: "0x3333333333333333333333333333333333333333", DisplayName: "sol-momentum", AccountValue: 940000, DayROI: 0.031, WeekROI: 0.112, MonthROI: 0.275, AllTimeROI: 0.96, Rank: 3},
	}, window, nowSec, "fixture", true)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
