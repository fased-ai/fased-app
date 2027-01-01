package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Config parameterizes a marketdata Service.
type Config struct {
	CanWriteHistory        func(estimatedBytes uint64) bool
	DataDir                string
	FixtureMode            bool
	Now                    func() time.Time
	HTTPTransport          http.RoundTripper // Tests only.
	WSEndpoints            map[string]string // Tests only.
	FeedIdleGrace          time.Duration     // Tests only.
	FeedEmitInterval       time.Duration     // Tests only.
	SolanaPollInterval     time.Duration     // Tests only.
	EnabledProviders       func() Providers
	ProviderKeyFunc        func(providerID string) (string, bool)
	AdmitAttempt           func(serviceID, source, host string, weight int64) error
	SolanaSupplyFunc       func(ctx context.Context, mint string) (supply, mcapUSD float64, ok bool)
	SolanaPriceFunc        func(ctx context.Context, mint string) (priceUSD float64, ok bool)
	SolanaMintResolverFunc func(ctx context.Context, symbol string) (mint string, ok bool)
}

// Service unifies multi-venue market data connectors, deterministic chart transforms,
// monthly SQLite candle persistence, watchlists, lazy upstream WebSockets, and in-process pub/sub.
type Service struct {
	topics              topicGroup
	cfg                 Config
	store               *Store
	bus                 *Bus
	client              *upstreamClient
	cache               *FeedCache
	hub                 *FeedHub
	flight              *callGroup
	candleCache         *ttlCache[chartPage]
	hlCatalogCache      *ttlCache[hlCatalog]
	lighterCatalogCache *ttlCache[[]Instrument]
	binanceCatalogCache *ttlCache[[]Instrument]
	yahooCatalogCache   *ttlCache[[]Instrument]
	poolListCache       *ttlCache[[]SolanaPoolInfo]
	dexPoolCache        *ttlCache[[]MultiChainDEXPool]
	tradeCache          *ttlCache[[]TradeTick]
	cohortCache         *ttlCache[CohortSnapshot]
	macroCache          *ttlCache[[]MacroPoint]
	secCache            *ttlCache[[]SECFiling]
	compositeCache      *ttlCache[CompositeSnapshot]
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
	if err := store.beginRecorderSession(nil, nowFn().Unix()); err != nil {
		store.Close()
		return nil, err
	}
	store.canWriteHistory = cfg.CanWriteHistory
	bus := NewBus()
	cache := newFeedCache(nowFn)
	client := newUpstreamClient(cfg.HTTPTransport)
	client.now = nowFn
	client.admit = cfg.AdmitAttempt
	client.telemetry = newVenueTelemetryStore(nowFn)
	client.poolCache = newTTLCache[string](256, nowFn)
	svc := &Service{
		cfg:                 cfg,
		store:               store,
		bus:                 bus,
		client:              client,
		cache:               cache,
		flight:              newCallGroup(),
		candleCache:         newTTLCache[chartPage](128, nowFn),
		hlCatalogCache:      newTTLCache[hlCatalog](16, nowFn),
		lighterCatalogCache: newTTLCache[[]Instrument](4, nowFn),
		binanceCatalogCache: newTTLCache[[]Instrument](4, nowFn),
		yahooCatalogCache:   newTTLCache[[]Instrument](4, nowFn),
		poolListCache:       newTTLCache[[]SolanaPoolInfo](256, nowFn),
		dexPoolCache:        newTTLCache[[]MultiChainDEXPool](64, nowFn),
		tradeCache:          newTTLCache[[]TradeTick](128, nowFn),
		cohortCache:         newTTLCache[CohortSnapshot](16, nowFn),
		macroCache:          newTTLCache[[]MacroPoint](64, nowFn),
		secCache:            newTTLCache[[]SECFiling](64, nowFn),
		compositeCache:      newTTLCache[CompositeSnapshot](32, nowFn),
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
	// 128 slots of 1,000 candles bound chart backing arrays to 9.77 MiB.
	svc.candleCache.weight = func(p chartPage) int { return max(1, (cap(p.bars)+999)/1000) }
	price := cfg.SolanaPriceFunc
	if price != nil {
		price = func(ctx context.Context, sym string) (float64, bool) {
			mint, _ := svc.resolveMarketMint(ctx, sym)
			return cfg.SolanaPriceFunc(ctx, mint)
		}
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
		solanaPriceFn:  price,
		hlCoinFn: func(hCtx context.Context, venue, sym string) string {
			return svc.resolveHyperliquidCoinForVenue(hCtx, venue, sym)
		},
		hlDexNamesFn: func(hCtx context.Context, venue string) []string {
			names, _ := svc.listHyperliquidPerpDexNames(hCtx, venue)
			return names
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
		onReconnect: svc.healReconnectGap,
	})
	svc.syncer = newSyncWorker(svc)
	// Zero-by-default: only auto-resume recorder if the owner previously enabled it in meta.sqlite.
	if rCfg, err := store.GetRecorderConfig(context.Background()); err == nil && rCfg.active() {
		if err := svc.checkRecorderSources(rCfg); err != nil {
			svc.rec.lastError = err.Error()
		} else if err := svc.startRecorderLoop(rCfg); err != nil {
			svc.rec.lastError = err.Error()
		}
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
	s.cache.booksClosed.Store(true)
	s.topics.mu.Lock()
	s.topics.closed = true
	for _, topic := range s.topics.active {
		for l := range topic.listeners {
			l.cancel()
		}
		clear(topic.listeners)
	}
	clear(s.topics.active)
	s.topics.mu.Unlock()
	if s.syncer != nil {
		s.syncer.stop()
	}
	s.rec.control.Lock()
	s.rec.closed = true
	s.stopRecorder()
	s.rec.control.Unlock()
	if s.hub != nil {
		s.hub.Close()
	}
	s.bus.Close()
	s.topics.wg.Wait()
	s.flight.close()
	s.icons.flight.close()
	s.client.poolFlight.close()
	return s.store.Close()
}

// AcquireFeed reference-counts a lazy upstream WebSocket feed for (venue, symbol).
func (s *Service) AcquireFeed(venue, symbol string) func() {
	if s == nil || s.hub == nil {
		return func() {}
	}
	return s.hub.Acquire(venue, symbol)
}

// Only opted-in production venues provide the cross-venue liquidation tape.
func liquidationSources(enabled func(string) bool, base string) []Filter {
	var sources []Filter
	for _, venue := range []string{VenueLighter, VenueOKX, VenueBinance, VenueBybit} {
		if enabled(venue) {
			sources = append(sources, Filter{Type: "liquidation", Venue: venue, Symbol: base})
		}
	}
	return sources
}

func (s *Service) acquireLiquidations(sources []Filter) func() {
	var releases []func()
	for _, f := range sources {
		releases = append(releases, s.hub.Acquire(f.Venue, f.Symbol))
	}
	return func() {
		for _, release := range releases {
			release()
		}
	}
}

// AcquireAllMids reference-counts a Hyperliquid allMids WS feed (mainnet or testnet).
func (s *Service) AcquireAllMids(venue string) func() {
	if s == nil || s.hub == nil {
		return func() {}
	}
	return s.hub.AcquireAllMids(venue)
}

// GetAllMids returns a venue snapshot. A live delta or incomplete provider
// response can supply prices without declaring full coverage.
func (s *Service) GetAllMids(ctx context.Context, rawVenue string) (AllMidsPayload, error) {
	v, err := s.enabledVenue(rawVenue)
	if err != nil {
		return AllMidsPayload{}, err
	}
	if v != VenueHyperliquid && v != VenueHyperliquidTestnet && v != VenueLighter && v != VenueLighterTestnet && v != VenueBinance {
		return AllMidsPayload{}, fmt.Errorf("allMids unsupported for venue %q", rawVenue)
	}
	nowMs := s.now().UTC().UnixMilli()
	if s.cache == nil {
		return AllMidsPayload{}, errors.New("mid-price cache unavailable")
	}
	cached, version := s.cache.midsSnapshot(v, nowMs)
	if len(cached.Mids) > 0 {
		return cached, nil
	}
	store := func(mids map[string]float64, ts int64, full bool) error {
		if _, ok := s.cache.mergeMids(v, mids, ts, &version, full); !ok {
			return errors.New("mid prices unavailable or invalidated during refresh")
		}
		return nil
	}
	// Build an independent view for each waiter after the shared write.
	// Include intervening live observations without exposing the seed map.
	current := func(err error) (AllMidsPayload, error) {
		if ctx.Err() != nil {
			return AllMidsPayload{}, ctx.Err()
		}
		snap, _ := s.cache.midsSnapshot(v, 0)
		if len(snap.Mids) > 0 {
			if err != nil {
				snap.Full = false
			}
			return snap, nil
		}
		if err == nil {
			err = errors.New("mid prices unavailable after refresh")
		}
		return AllMidsPayload{}, err
	}
	if v == VenueBinance || v == VenueLighter || v == VenueLighterTestnet {
		var items []Instrument
		var err error
		if v == VenueBinance {
			items, err = s.listBinanceInstruments(ctx)
		} else {
			items, err = s.listLighterInstrumentsForVenue(ctx, v)
		}
		if err != nil {
			return AllMidsPayload{}, err
		}
		mids := make(map[string]float64, len(items))
		for _, inst := range items {
			if inst.MarkPrice > 0 {
				mids[inst.Symbol] = inst.MarkPrice
			}
		}
		return current(store(mids, nowMs, true))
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
		return current(store(mids, nowMs, true))
	}
	_, fErr := s.flight.Do(ctx, fmt.Sprintf("allmids:%s:%d", v, version.generation), func(ctx context.Context) (any, error) {
		infoURL := hlInfoURLForVenue(v)
		u, err := validateUpstreamURL(infoURL)
		if err != nil {
			return nil, err
		}
		// Avoid starting discovery and one worker per market during a known
		// cooldown. Admission still checks every actual request.
		if err := s.client.checkCooldown(u.Hostname()); err != nil {
			return nil, err
		}
		dexes, discovered := s.listHyperliquidPerpDexNames(ctx, v)
		if err := s.client.checkCooldown(u.Hostname()); err != nil {
			return nil, err
		}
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
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// A disconnected feed cannot use this response. Skip decoding it,
		// but keep transport cooldowns and the final generation check in mergeMids.
		if !s.cache.currentMidsGeneration(v, version) {
			if err := s.client.checkCooldown(u.Hostname()); err != nil {
				return nil, err
			}
			return nil, errors.New("mid prices invalidated during refresh")
		}
		var rawMap map[string]string
		if mainErr == nil {
			mainErr = json.Unmarshal(mainRaw, &rawMap)
		}
		parsed := make(map[string]float64, len(rawMap)+160)
		add := func(prices map[string]string) bool {
			complete := len(prices) > 0
			for coin, raw := range prices {
				px, ok := parseFloatStrict(raw)
				if !ok || !isFinitePositive(px) || strings.TrimSpace(coin) == "" {
					complete = false
					continue
				}
				parsed[coin] = px
			}
			return complete
		}
		full := mainErr == nil && add(rawMap) && discovered
		for _, raw := range dexRaws {
			var prices map[string]string
			if json.Unmarshal(raw, &prices) != nil || !add(prices) {
				full = false
			}
		}
		if len(parsed) == 0 {
			if err := s.client.checkCooldown(u.Hostname()); err != nil {
				return nil, err
			}
			if mainErr != nil {
				return nil, mainErr
			}
		}
		// A slow sibling must not start another five-second freshness
		// window for incomplete coverage after a provider cooldown.
		observed := nowMs
		if full {
			observed = s.now().UnixMilli()
		}
		return nil, store(parsed, observed, full)
	})
	return current(fErr)
}

// Restore only closed bars in [from, until). Partial results must not clear the gap.
func (s *Service) healReconnectGap(ctx context.Context, venue, sym string, from, until int64) bool {
	count := int((until - from) / 60)
	if s.fixtureMode || s.client == nil || count < 1 || count > 120 || !s.historySpace(count) {
		return false
	}
	rows, err := s.client.fetchCandles(ctx, venue, sym, "1m", from, until-1, count)
	if err != nil {
		return false
	}
	bars, err := DecisionCandles(rows, "1m", from, until, count, true)
	if err != nil || len(bars) != count || bars[0].Time != from || bars[count-1].Time+60 != until || ctx.Err() != nil {
		return false
	}
	if s.store != nil && s.store.UpsertCandles(ctx, venue, sym, "1m", bars) != nil {
		return false
	}
	merged := s.cache.UpsertCandles(venue, sym, "1m", bars)
	if len(merged) > 0 {
		s.bus.Publish(Event{Type: "candle", Venue: venue, Symbol: sym, Interval: "1m", Style: StyleStandard, Timestamp: s.now().UnixMilli(), Payload: merged[len(merged)-1]})
	}
	return true
}

// ActiveFeedConnections returns the number of open upstream WebSockets.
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
	v, err := s.enabledVenue(venue)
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

// MaintainHistory applies monthly candle and daily recorder retention even
// when live recording is stopped. Core only schedules the maintenance window.
func (s *Service) MaintainHistory(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, cache := range []interface{ expire() }{
		s.candleCache, s.hlCatalogCache, s.lighterCatalogCache, s.binanceCatalogCache,
		s.yahooCatalogCache, s.poolListCache, s.dexPoolCache, s.tradeCache,
		s.cohortCache, s.macroCache, s.secCache, s.compositeCache,
		s.hlIntelCache, s.defiLlamaCache, s.calendarCache, s.perpsMatrixCache,
		s.screenerCache, s.liqMapCache, s.seasonalityCache, s.cotCache,
		s.treasuryCache, s.etfFlowCache, s.btcOnchainCache, s.okxLiqCache,
		s.okxCtValCache, s.gateLiqCache, s.gateMultCache, s.deribitLiqCache,
		s.krakenTickersCache, s.lighterFundingCache, s.client.poolCache,
	} {
		cache.expire()
	}
	s.cache.EvictIdleShards(defaultShardIdleMaxAge)
	_, monthly := s.store.PruneOldPartitions(ctx, 365)
	_, daily := s.PruneRecorderPartitions(ctx)
	return errors.Join(monthly, daily)
}

// ListInstruments lists live/cached symbols across venues or for a specific venue.
func (s *Service) ListInstruments(ctx context.Context, venueFilter string) ([]Instrument, error) {
	if strings.TrimSpace(venueFilter) == "" {
		if s.cfg.EnabledProviders != nil {
			return s.enabledInstruments(ctx, s.cfg.EnabledProviders().Enabled), nil
		}
		return s.listInstruments(ctx, "")
	}
	v, err := s.enabledVenue(venueFilter)
	if err != nil {
		return nil, err
	}
	return s.listInstruments(ctx, v)
}

func (s *Service) listInstruments(ctx context.Context, wantVenue string) ([]Instrument, error) {
	nowSec := s.now().UTC().Unix()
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

// GetOrderBook returns top-of-book L2 depth for a symbol.
func (s *Service) GetOrderBook(ctx context.Context, venue, symbol string, limit int) (OrderBookSnapshot, error) {
	if s.cache.booksClosed.Load() {
		return OrderBookSnapshot{}, context.Canceled
	}
	v, err := s.enabledVenue(venue)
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
		s.bus.publishBook(v, sym, s.now().UnixMilli(), book)
		return book, nil
	}
	display := ctx.Value(displayRead{}) == true
	decision := !display && (v == VenueHyperliquid || v == VenueHyperliquidTestnet || v == VenueLighter || v == VenueLighterTestnet)
	cached := func(limit int) (OrderBookSnapshot, bool) {
		snap, updated, ok := s.cache.getOrderBook(v, sym, limit, decision)
		age := s.now().UnixMilli() - updated
		return snap, ok && age >= 0 && age < 3000
	}
	if snap, ok := cached(limit); ok {
		return snap.detached(), nil
	}
	epoch := s.cache.bookEpoch(v, sym)
	// Hyperliquid returns a fixed page for l2Book. Keep provider-dependent
	// limits, request priority and the subscription generation isolated.
	pageLimit := limit
	if v == VenueHyperliquid || v == VenueHyperliquidTestnet {
		pageLimit = 100
	}
	cacheKey := fmt.Sprintf("book:%s:%s:%d:%d:%t", v, sym, pageLimit, epoch, display)
	res, err := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
		if snap, ok := cached(pageLimit); ok {
			return snap, nil
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		fetchSym := sym
		if v == VenueHyperliquid || v == VenueHyperliquidTestnet {
			fetchSym = s.resolveHyperliquidCoinForVenue(fetchCtx, v, sym)
		}
		book, fetchErr := s.client.fetchOrderBook(fetchCtx, v, fetchSym, pageLimit, nowMs)
		if fetchErr != nil {
			return OrderBookSnapshot{}, fetchErr
		}
		if err := fetchCtx.Err(); err != nil {
			return nil, err
		}
		book.AvailableAtMs = s.now().UnixMilli()
		if book.Time > book.AvailableAtMs {
			return nil, errors.New("order book timestamp after receipt")
		}
		if !s.cache.setBook(v, sym, book, &epoch, max(pageLimit, min(len(book.Bids), len(book.Asks)))) {
			return nil, errors.New("order book invalidated during refresh")
		}
		s.bus.publishBook(v, sym, s.now().UnixMilli(), book)
		return book, nil
	})
	if err != nil {
		return OrderBookSnapshot{}, err
	}
	book, _ := res.(OrderBookSnapshot)
	return book.limited(limit).detached(), nil
}

// GetTrades returns recent trades for a venue and symbol.
func (s *Service) GetTrades(ctx context.Context, venue, symbol string, limit int) ([]TradeTick, error) {
	return s.GetTradesWithPool(ctx, venue, symbol, "", limit)
}

// GetTradesWithPool returns recent trades for a venue/symbol, honoring an explicit Solana DEX pool address when provided.
func (s *Service) GetTradesWithPool(ctx context.Context, venue, symbol, pool string, limit int) ([]TradeTick, error) {
	v, err := s.enabledVenue(venue)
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
	if cleanPool == "" && s.cache != nil && s.hub.live(v, sym, nowMs) {
		if liveTicks, updatedMs, ok := s.cache.RecentTrades(v, sym, limit); ok && len(liveTicks) > 0 && nowMs >= updatedMs && nowMs-updatedMs < defaultWSFreshnessWindow.Milliseconds() {
			return liveTicks, nil
		}
	}
	// Hyperliquid recentTrades has no limit on the wire. Share its bounded
	// page across display windows, then give each reader a private tail.
	pageLimit := limit
	sharedPage := v == VenueHyperliquid || v == VenueHyperliquidTestnet
	if sharedPage {
		pageLimit = 200
	}
	cacheKey := fmt.Sprintf("trades:%s:%s:%s:%d", v, venueQuerySymbol(v, sym), cleanPool, pageLimit)
	page, err := s.tradeCache.load(ctx, s.flight, cacheKey, func(ctx context.Context) ([]TradeTick, error) {
		fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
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
				trades, fetchErr = s.client.fetchSolanaPoolTrades(fetchCtx, poolAddr, tokenSide, limit)
			} else {
				trades, fetchErr = s.client.fetchTrades(fetchCtx, v, sym, limit)
			}
		} else {
			fetchSym := sym
			if sharedPage {
				fetchSym = s.resolveHyperliquidCoinForVenue(fetchCtx, v, sym)
			}
			trades, fetchErr = s.client.fetchTrades(fetchCtx, v, fetchSym, pageLimit)
		}
		if fetchErr != nil {
			if SolanaRateLimited(v, fetchErr) {
				if cleanPool == "" && s.cache != nil {
					if liveTicks, _, ok := s.cache.RecentTrades(v, sym, limit); ok && len(liveTicks) > 0 {
						return liveTicks, nil
					}
				}
			}
			return nil, fetchErr
		}
		received := s.now().UnixMilli()
		for _, t := range trades {
			if !validTrade(t, received) {
				return nil, errors.New("invalid provider trade")
			}
		}
		// Reject contradictory provider rows before trimming a caller's window
		// or letting one arbitrary version seed the shared tape.
		slices.SortStableFunc(trades, compareTrades)
		page := trades[:0]
		for _, t := range trades {
			if n := len(page); n > 0 && compareTrades(page[n-1], t) == 0 {
				if conflictingPrints(page[n-1], t) {
					return nil, errConflictingTrade
				}
				continue
			}
			page = append(page, t)
		}
		if s.cache != nil && len(page) > 0 && cleanPool == "" {
			if err := s.cache.appendOrderedTrades(v, sym, page, received); err != nil {
				return nil, err
			}
		}
		if len(page) < len(trades) || len(page) > pageLimit {
			page = slices.Clone(page[max(0, len(page)-pageLimit):])
		}
		ttl := 1500 * time.Millisecond
		if v == VenueSolana {
			ttl = 15 * time.Second
		}
		s.tradeCache.set(cacheKey, page, ttl)
		return page, nil
	})
	if err != nil || !sharedPage {
		return page, err
	}
	return slices.Clone(page[max(0, len(page)-limit):]), nil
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
			endMs := s.now().UTC().UnixMilli()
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
	step, err := IntervalSeconds(candles.Interval)
	if err != nil {
		return FootprintSeries{}, err
	}
	nowMs := s.now().UnixMilli()
	valid := make([]TradeTick, 0, len(ticks))
	for _, tick := range ticks {
		if tick.Time <= nowMs {
			valid = append(valid, tick)
		}
	}
	bars, err := computeFootprint(candles.Candles, valid, stepSize, step)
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
	out := slices.Concat(a, b)
	slices.SortStableFunc(out, compareTrades)
	return slices.CompactFunc(out, func(a, b TradeTick) bool { return compareTrades(a, b) == 0 })
}

// GetMacroSeries returns FRED observations, cached in meta.sqlite.
func (s *Service) GetMacroSeries(ctx context.Context, seriesID string, limit int) ([]MacroPoint, error) {
	if !s.sourceEnabled(VenueFRED) {
		return nil, ErrDisabled
	}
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
			res, fetchErr := s.flight.Do(ctx, cacheKey, func(ctx context.Context) (any, error) {
				if hit, ok := s.macroCache.get(cacheKey); ok && len(hit) > 0 {
					return hit, nil
				}
				fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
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
	if !s.sourceEnabled(VenueSEC) {
		return nil, ErrDisabled
	}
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
	return s.secCache.load(ctx, s.flight, cacheKey, func(ctx context.Context) ([]SECFiling, error) {
		fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		filings, fetchErr := s.client.fetchSECFilings(fetchCtx, padded, limit)
		if fetchErr != nil {
			return nil, fetchErr
		}
		s.secCache.set(cacheKey, filings, 5*time.Minute)
		return filings, nil
	})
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
	return s.cohortCache.load(ctx, s.flight, cacheKey, func(ctx context.Context) (CohortSnapshot, error) {
		fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		snap, fetchErr := s.client.fetchCohorts(fetchCtx, w, nowSec)
		if fetchErr != nil {
			return CohortSnapshot{}, fetchErr
		}
		s.cohortCache.set(cacheKey, snap, 60*time.Second)
		return snap, nil
	})
}

// ListWatchlists lists saved watchlists.
func (s *Service) ListWatchlists(ctx context.Context) ([]Watchlist, error) {
	return s.store.ListWatchlists(ctx)
}

// SaveWatchlist creates or updates a watchlist and notifies bus listeners.
func (s *Service) SaveWatchlist(ctx context.Context, w Watchlist) (Watchlist, error) {
	var previous map[shardKey]bool
	if !s.fixtureMode && s.cfg.EnabledProviders != nil {
		lists, err := s.ListWatchlists(ctx)
		if err != nil {
			return Watchlist{}, err
		}
		previous = make(map[shardKey]bool)
		for _, list := range lists {
			if list.ID == w.ID {
				for _, it := range list.Items {
					previous[canonicalShardKey(it.Venue, it.Symbol)] = true
				}
			}
		}
	}
	saved, err := s.store.SaveWatchlist(ctx, w)
	if err != nil {
		return Watchlist{}, err
	}
	s.Publish(Event{Type: "watchlist", Payload: saved})
	if previous != nil {
		var added []WatchlistItem
		for _, it := range saved.Items {
			k := canonicalShardKey(it.Venue, it.Symbol)
			if !previous[k] && s.sourceEnabled(it.Venue) {
				added = append(added, it)
				previous[k] = true
			}
		}
		if len(added) > 0 {
			s.EnqueueWatchlistSync(added, "watchlist")
		}
	}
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
	if strings.TrimSpace(venue) == "" {
		venue = VenueCustom
	}
	if strings.TrimSpace(symbol) == "" || strings.TrimSpace(interval) == "" {
		return errors.New("venue, symbol, and interval are required")
	}
	_, err := s.deleteSeries(ctx, venue, symbol, interval, true)
	return err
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
	if req.Verify && (format != "json" || len(req.Candles) == 0 || len(req.Candles) != len(candles)) {
		return CustomFeedSummary{}, errors.New("verified chunks require unique structured candles")
	}
	mergeMode := strings.ToLower(strings.TrimSpace(req.MergeMode))
	if mergeMode != "overwrite" {
		mergeMode = "fill_missing"
	}
	if !s.historySpace(len(candles)) {
		return CustomFeedSummary{}, errHistorySpace
	}
	s.store.customFeedMu.Lock()
	defer s.store.customFeedMu.Unlock()
	insertedCount := len(candles)
	skippedCount := 0
	if mergeMode == "fill_missing" || req.Verify {
		n, iErr := s.store.insertCandles(ctx, targetVenue, sym, iv, candles, req.Verify, mergeMode == "overwrite")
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
	if s.candleCache != nil {
		s.invalidateCharts(fmt.Sprintf("candles:%s:", targetVenue))
	}
	latest := candles[len(candles)-1]
	summary := CustomFeedSummary{Verified: req.Verify, RequestedSymbol: strings.TrimSpace(req.Symbol),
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
	// History is available to queries only. It is never a live observation.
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
	if !s.historySpace(barsPer * len(targets) * len(ivs)) {
		return BackfillResult{}, errHistorySpace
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
