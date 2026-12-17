package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	defaultKrakenWSURL           = "wss://ws.kraken.com/v2"
	defaultCoinbaseWSURL         = "wss://ws-feed.exchange.coinbase.com"
	defaultKrakenRESTBase        = "https://api.kraken.com"
	defaultCoinbaseRESTBase      = "https://api.exchange.coinbase.com"
	defaultBitstampRESTBase      = "https://www.bitstamp.net"
	defaultGeminiRESTBase        = "https://api.gemini.com"
	defaultFailoverSilence       = 5 * time.Second
	defaultKrakenStall           = 15 * time.Second
	defaultRESTPollInterval      = 2 * time.Second
	defaultBackfillInterval      = 15 * time.Minute
	defaultConsensusInterval     = 30 * time.Second
	defaultIdleConsensusInterval = 15 * time.Minute
	defaultEmitMinInterval       = 200 * time.Millisecond
	defaultFlushInterval         = 5 * time.Second
	defaultPruneInterval         = 1 * time.Hour
	defaultMemPruneInterval      = 5 * time.Minute
	defaultRetention10sSec       = int64(48 * 3600)
	defaultWSFreshnessWindow     = 5 * time.Second
	defaultRESTFreshnessWin      = 10 * time.Second
	maxQuoteSpreadBps            = 100
	defaultConsensusSpreadBps    = 25
	defaultConsensusMinExch      = 2
	circuitBreakerFailures       = 2
	circuitBreakerCooldown       = 60 * time.Second
)

// USDQuoteTick represents a live coalesced BTC/USD tick emitted over /api/v1/stream
// ("mining:price") and /api/v1/mining/stream (SSE).
type USDQuoteTick struct {
	Quote             float64  `json:"quote"`
	Bid               float64  `json:"bid,omitempty"`
	Ask               float64  `json:"ask,omitempty"`
	QuoteAtMs         int64    `json:"quoteAtMs"`
	ActiveFeed        string   `json:"activeFeed"`
	Connection        string   `json:"connection"`
	Stale             bool     `json:"stale"`
	Change24hPct      *float64 `json:"change24hPct,omitempty"`
	Volume24h         *float64 `json:"volume24h,omitempty"`
	High24h           *float64 `json:"high24h,omitempty"`
	Low24h            *float64 `json:"low24h,omitempty"`
	Bar10s            *Candle  `json:"bar10s,omitempty"`
	Open10m           float64  `json:"open10m,omitempty"`
	MoveBps10m        int      `json:"moveBps10m"`
	OracleRefPriceUSD float64  `json:"oracleRefPriceUsd,omitempty"`
	OracleAgreeing    int      `json:"oracleAgreeing,omitempty"`
}

// BTCUSDFeedSnapshot captures the current live quote, feed health, and optional
// 4-exchange consensus sanity price.
type BTCUSDFeedSnapshot struct {
	ActiveFeed        string   `json:"activeFeed"`
	Source            string   `json:"source"`
	Connection        string   `json:"connection"`
	Stale             bool     `json:"stale"`
	Fixture           bool     `json:"fixture,omitempty"`
	ObservedAtMs      int64    `json:"observedAtMs"`
	LivePrice         float64  `json:"livePrice,omitempty"`
	Bid               float64  `json:"bid,omitempty"`
	Ask               float64  `json:"ask,omitempty"`
	Change24hPct      *float64 `json:"change24hPct,omitempty"`
	Volume24h         *float64 `json:"volume24h,omitempty"`
	High24h           *float64 `json:"high24h,omitempty"`
	Low24h            *float64 `json:"low24h,omitempty"`
	Open10m           float64  `json:"open10m,omitempty"`
	MoveBps10m        int      `json:"moveBps10m"`
	OracleRefPriceUSD float64  `json:"oracleRefPriceUsd,omitempty"`
	OracleAgreeing    int      `json:"oracleAgreeing,omitempty"`
}

// SpotExchangeSample is one public USD exchange's validated midpoint in integer cents (p2).
type SpotExchangeSample struct {
	Exchange string `json:"exchange"`
	PriceP2  int64  `json:"priceP2"`
	Observed int64  `json:"observedAtMs"`
}

// SpotConsensusQuote is the agreeing-cluster median across free public USD exchanges.
type SpotConsensusQuote struct {
	PriceP2      int64                `json:"priceP2"`
	PriceUSD     float64              `json:"priceUsd"`
	SpreadBps    int                  `json:"spreadBps"`
	Agreeing     int                  `json:"agreeing"`
	Exchanges    []string             `json:"exchanges"`
	ObservedAtMs int64                `json:"observedAtMs"`
	Samples      []SpotExchangeSample `json:"samples,omitempty"`
}

// BTCUSDFeedConfig configures the free-USD WEN mining data feed supervisor.
type BTCUSDFeedConfig struct {
	FixtureMode bool
	Transport   http.RoundTripper
	WSHTTP      *http.Client
	Now         func() time.Time

	// Optional test endpoint overrides (bypass allowlist only when explicitly set).
	KrakenWSURL         string
	CoinbaseWSURL       string
	KrakenRESTBaseURL   string
	CoinbaseRESTBaseURL string
	BitstampRESTBaseURL string
	GeminiRESTBaseURL   string

	FailoverSilence       time.Duration
	KrakenStall           time.Duration
	RESTPollInterval      time.Duration
	BackfillInterval      time.Duration
	ConsensusInterval     time.Duration
	IdleConsensusInterval time.Duration
	EmitMinInterval       time.Duration
	FlushInterval         time.Duration
	PruneInterval         time.Duration
	Retention10sSec       int64
	WSFreshnessWindow     time.Duration
	RESTFreshnessWin      time.Duration

	// Optional consumer-activity probe (e.g. wired by MiningPriceRecorder to detect active UI/SSE readers).
	HasActiveConsumers func() bool

	// Optional persistence callbacks (wired by core/wenmining to mining/prices.sqlite).
	LoadBars   func(ctx context.Context, interval string, limit int) ([]Candle, error)
	UpsertBars func(ctx context.Context, interval string, bars []Candle, source string) error
	PruneBars  func(ctx context.Context, interval string, cutoffTsSec int64) error
}

type exchangeBreaker struct {
	failures  int
	openUntil time.Time
}

type usdTickInput struct {
	feed      string
	bid       float64
	ask       float64
	price     float64
	vol24h    *float64
	chg24hPct *float64
	high24h   *float64
	low24h    *float64
	tsMs      int64
}

// BTCUSDFeed maintains WEN-aligned free public USD price data:
// Kraken WS v2 primary -> Coinbase Exchange WS (>5s silence failover) ->
// Coinbase/Bitstamp REST ticker fallback + Kraken/Coinbase/Bitstamp OHLC backfill
// + optional 4-exchange consensus check (+Gemini). Zero Pyth, zero USDT.
type BTCUSDFeed struct {
	cfg BTCUSDFeedConfig
	now func() time.Time

	restClient *http.Client
	wsClient   *http.Client
	allowAny   bool // true only when test URL overrides are configured

	mu sync.RWMutex

	started bool
	closed  bool
	rootCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	// Connection state
	krakenConnected   bool
	krakenLastFrameMs int64
	krakenLastTickMs  int64
	coinbaseDesired   bool
	coinbaseConnected bool
	coinbaseLastTick  int64
	coinbaseCancel    context.CancelFunc

	// Live quote state
	activeFeed   string
	liveQuote    float64
	bid          float64
	ask          float64
	quoteAtMs    int64
	change24hPct *float64
	volume24h    *float64
	high24h      *float64
	low24h       *float64

	// Per-feed 24h volume delta tracker (prevents failover spikes)
	lastVol24   float64
	lastVolFeed string

	// Optional 4-exchange consensus sanity quote
	consensusQuote *SpotConsensusQuote
	breakers       map[string]*exchangeBreaker

	// Persisted & live bars keyed by bar open timestamp (Unix seconds)
	bars10s  map[int64]Candle
	bars1m   map[int64]Candle
	bars1h   map[int64]Candle
	dirty10s map[int64]Candle
	dirty1m  map[int64]Candle
	dirty1h  map[int64]Candle

	// Coalesced subscriber fan-out & idle/prune bookkeeping
	subMu              sync.Mutex
	nextSubID          int64
	subs               map[int64]chan USDQuoteTick
	emitDirty          bool
	emitLastMs         int64
	emitPokeCh         chan struct{}
	backfillMu         sync.Mutex
	lastReadAtMs       atomic.Int64
	last1mBackfillAtMs atomic.Int64
	lastConsensusAtMs  atomic.Int64
	lastMemPruneSec    int64
	lastDBPruneSec     int64
}

// NewBTCUSDFeed constructs a BTC/USD feed supervisor (lazy-started via EnsureStarted).
func NewBTCUSDFeed(cfg BTCUSDFeedConfig) *BTCUSDFeed {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if cfg.FailoverSilence <= 0 {
		cfg.FailoverSilence = defaultFailoverSilence
	}
	if cfg.KrakenStall <= 0 {
		cfg.KrakenStall = defaultKrakenStall
	}
	if cfg.RESTPollInterval <= 0 {
		cfg.RESTPollInterval = defaultRESTPollInterval
	}
	if cfg.BackfillInterval <= 0 {
		cfg.BackfillInterval = defaultBackfillInterval
	}
	if cfg.ConsensusInterval <= 0 {
		cfg.ConsensusInterval = defaultConsensusInterval
	}
	if cfg.IdleConsensusInterval <= 0 {
		cfg.IdleConsensusInterval = defaultIdleConsensusInterval
	}
	if cfg.EmitMinInterval <= 0 {
		cfg.EmitMinInterval = defaultEmitMinInterval
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = defaultFlushInterval
	}
	if cfg.PruneInterval <= 0 {
		cfg.PruneInterval = defaultPruneInterval
	}
	if cfg.Retention10sSec <= 0 {
		cfg.Retention10sSec = defaultRetention10sSec
	}
	if cfg.WSFreshnessWindow <= 0 {
		cfg.WSFreshnessWindow = defaultWSFreshnessWindow
	}
	if cfg.RESTFreshnessWin <= 0 {
		cfg.RESTFreshnessWin = defaultRESTFreshnessWin
	}

	allowAny := cfg.KrakenWSURL != "" ||
		cfg.CoinbaseWSURL != "" ||
		cfg.KrakenRESTBaseURL != "" ||
		cfg.CoinbaseRESTBaseURL != "" ||
		cfg.BitstampRESTBaseURL != "" ||
		cfg.GeminiRESTBaseURL != ""

	transport := cfg.Transport
	if transport == nil {
		transport = netguard.NewSafeTransport(netguard.Options{
			DialTimeout:           5 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 6 * time.Second,
			MaxIdleConns:          12,
		})
	}
	restHTTP := &http.Client{
		Transport:     transport,
		Timeout:       8 * time.Second,
		CheckRedirect: netguard.RefuseRedirects,
	}
	wsHTTP := cfg.WSHTTP
	if wsHTTP == nil {
		if cfg.Transport != nil {
			wsHTTP = &http.Client{
				Transport:     cfg.Transport,
				CheckRedirect: netguard.RefuseRedirects,
			}
		} else {
			wsHTTP = newUpstreamWSHttpClient()
		}
	}

	return &BTCUSDFeed{
		cfg:        cfg,
		now:        nowFn,
		restClient: restHTTP,
		wsClient:   wsHTTP,
		allowAny:   allowAny,
		activeFeed: "unavailable",
		breakers:   make(map[string]*exchangeBreaker),
		bars10s:    make(map[int64]Candle),
		bars1m:     make(map[int64]Candle),
		bars1h:     make(map[int64]Candle),
		dirty10s:   make(map[int64]Candle),
		dirty1m:    make(map[int64]Candle),
		dirty1h:    make(map[int64]Candle),
		subs:       make(map[int64]chan USDQuoteTick),
		emitPokeCh: make(chan struct{}, 1),
	}
}

// EnsureStarted lazily hydrates persisted SQLite bars and starts background
// WS/failover/backfill workers. In FixtureMode, it never dials external hosts.
func (f *BTCUSDFeed) EnsureStarted() {
	if f == nil {
		return
	}
	f.mu.Lock()
	if f.started || f.closed || f.cfg.FixtureMode {
		f.mu.Unlock()
		return
	}
	f.started = true
	f.rootCtx, f.cancel = context.WithCancel(context.Background())
	ctx := f.rootCtx
	f.mu.Unlock()

	f.hydrateFromStore(ctx)

	f.wg.Add(5)
	go f.runKrakenLoop(ctx)
	go f.runWatchdogLoop(ctx)
	go f.runBackfillLoop(ctx)
	go f.runEmitLoop(ctx)
	go f.runFlushLoop(ctx)
}

// Close shuts down all WS loops, flushes dirty bars to storage, and closes subscriber channels.
func (f *BTCUSDFeed) Close() {
	if f == nil {
		return
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	cancel := f.cancel
	cbCancel := f.coinbaseCancel
	f.coinbaseCancel = nil
	started := f.started
	f.mu.Unlock()

	if cbCancel != nil {
		cbCancel()
	}
	if cancel != nil {
		cancel()
	}
	if started {
		f.wg.Wait()
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 3*time.Second)
		f.flushDirtyBars(flushCtx)
		flushCancel()
	}

	f.subMu.Lock()
	for id, ch := range f.subs {
		close(ch)
		delete(f.subs, id)
	}
	f.subMu.Unlock()
}

// Subscribe registers a non-blocking coalesced tick channel (~200ms cadence).
func (f *BTCUSDFeed) Subscribe() (<-chan USDQuoteTick, func()) {
	if f == nil {
		ch := make(chan USDQuoteTick)
		close(ch)
		return ch, func() {}
	}
	f.EnsureStarted()

	ch := make(chan USDQuoteTick, 16)
	f.subMu.Lock()
	f.mu.RLock()
	closed := f.closed
	f.mu.RUnlock()
	if closed {
		f.subMu.Unlock()
		close(ch)
		return ch, func() {}
	}
	f.nextSubID++
	id := f.nextSubID
	f.subs[id] = ch
	f.subMu.Unlock()

	// Send an immediate snapshot if a live quote is already present.
	if tick, ok := f.CurrentTick(); ok {
		select {
		case ch <- tick:
		default:
		}
	}

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			f.subMu.Lock()
			if existing, ok := f.subs[id]; ok {
				delete(f.subs, id)
				close(existing)
			}
			f.subMu.Unlock()
		})
	}
}

// CurrentTick returns the latest tick payload if a quote has been observed.
func (f *BTCUSDFeed) CurrentTick() (USDQuoteTick, bool) {
	if f == nil {
		return USDQuoteTick{}, false
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.liveQuote <= 0 {
		return USDQuoteTick{}, false
	}
	return f.buildTickLocked(), true
}

func (f *BTCUSDFeed) touchRead() {
	if f != nil {
		f.lastReadAtMs.Store(f.now().UTC().UnixMilli())
	}
}

func (f *BTCUSDFeed) hasActiveConsumers(nowMs int64) bool {
	if f == nil {
		return false
	}
	if f.cfg.HasActiveConsumers != nil {
		return f.cfg.HasActiveConsumers()
	}
	f.subMu.Lock()
	hasSubs := len(f.subs) > 0
	f.subMu.Unlock()
	if hasSubs {
		return true
	}
	lastRead := f.lastReadAtMs.Load()
	return lastRead > 0 && nowMs-lastRead <= int64(2*time.Minute/time.Millisecond)
}

// Snapshot returns current feed health & live quote metadata.
func (f *BTCUSDFeed) Snapshot() BTCUSDFeedSnapshot {
	if f == nil {
		return BTCUSDFeedSnapshot{ActiveFeed: "unavailable", Source: "unavailable", Connection: "disconnected", Stale: true}
	}
	f.touchRead()
	f.EnsureStarted()
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.buildSnapshotLocked()
}

// GetBars returns persisted + live BTC/USD candles for 10s/1m/5m/10m/1h/1d alongside live quote metadata.
// Never fabricates synthetic prices or linearly interpolated 10s bars.
func (f *BTCUSDFeed) GetBars(ctx context.Context, rawInterval string, limit int) ([]Candle, BTCUSDFeedSnapshot) {
	if f == nil {
		return nil, BTCUSDFeedSnapshot{ActiveFeed: "unavailable", Source: "unavailable", Connection: "disconnected", Stale: true}
	}
	f.touchRead()
	f.EnsureStarted()

	iv := normalizeMiningInterval(rawInterval)
	if limit <= 0 {
		limit = 240
	}
	if limit > 720 {
		limit = 720
	}

	// If historical bars are not populated yet (e.g. cold startup before first backfill completes),
	// perform one bounded synchronous backfill for 1m/1h intervals.
	if !f.cfg.FixtureMode && iv != "10s" {
		needBackfill := false
		f.mu.RLock()
		if (iv == "1h" || iv == "1d") && len(f.bars1h) < 12 {
			needBackfill = true
		} else if (iv == "1m" || iv == "5m" || iv == "10m") && len(f.bars1m) < 12 {
			needBackfill = true
		}
		f.mu.RUnlock()
		if needBackfill {
			bfCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if iv == "1h" || iv == "1d" {
				f.backfillInterval(bfCtx, "1h")
			} else {
				f.backfillInterval(bfCtx, "1m")
			}
			cancel()
		}
	}

	f.mu.RLock()
	defer f.mu.RUnlock()

	var bars []Candle
	switch iv {
	case "10s":
		bars = mapValuesSorted(f.bars10s)
	case "1m":
		bars = mapValuesSorted(f.bars1m)
	case "5m":
		bars = rollupBars(mapValuesSorted(f.bars1m), 300)
	case "10m":
		bars = rollupBars(mapValuesSorted(f.bars1m), 600)
	case "1h":
		bars = mergeHourlyWithMinutes(f.bars1h, f.bars1m)
	case "1d":
		bars = rollupBars(mergeHourlyWithMinutes(f.bars1h, f.bars1m), 86400)
	default:
		bars = rollupBars(mapValuesSorted(f.bars1m), 600)
	}
	if len(bars) > limit {
		bars = bars[len(bars)-limit:]
	}
	return bars, f.buildSnapshotLocked()
}

// FetchConsensus fetches the 4-exchange agreeing-cluster median (Kraken, Coinbase, Bitstamp, Gemini)
// matching WEN's Team Keeper oracle math (<= 25 bps cluster, min 2 exchanges, $0/mo).
func (f *BTCUSDFeed) FetchConsensus(ctx context.Context) (*SpotConsensusQuote, error) {
	if f == nil || f.cfg.FixtureMode {
		return nil, errors.New("consensus disabled in fixture mode")
	}
	type exSpec struct {
		name string
		fn   func(context.Context) (SpotExchangeSample, error)
	}
	specs := []exSpec{
		{VenueKraken, f.fetchKrakenSpotSample},
		{VenueCoinbase, f.fetchCoinbaseSpotSample},
		{VenueBitstamp, f.fetchBitstampSpotSample},
		{VenueGemini, f.fetchGeminiSpotSample},
	}

	var (
		wg      sync.WaitGroup
		resMu   sync.Mutex
		samples []SpotExchangeSample
	)
	now := f.now()
	for _, sp := range specs {
		if f.isBreakerOpen(sp.name, now) {
			continue
		}
		wg.Add(1)
		go func(spec exSpec) {
			defer wg.Done()
			reqCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
			defer cancel()
			s, err := spec.fn(reqCtx)
			if err != nil {
				f.recordBreakerFailure(spec.name)
				return
			}
			f.recordBreakerSuccess(spec.name)
			resMu.Lock()
			samples = append(samples, s)
			resMu.Unlock()
		}(sp)
	}
	wg.Wait()

	q, err := SelectAgreeingExchangeMedian(samples, defaultConsensusSpreadBps, defaultConsensusMinExch)
	if err != nil {
		return nil, err
	}
	q.ObservedAtMs = f.now().UTC().UnixMilli()
	f.mu.Lock()
	cp := q
	f.consensusQuote = &cp
	f.mu.Unlock()
	return &q, nil
}

// ---- Exact WEN 4-Exchange Oracle Consensus Math (keeper-lean-v1-oracle.mjs) ----

// MidpointFromBidAskP2 converts bid/ask USD prices to an integer-cent (p2) midpoint,
// rejecting crossed books (bid > ask) or wide spreads (> 100 bps).
func MidpointFromBidAskP2(bid, ask float64) (int64, error) {
	if !isFinitePositive(bid) || !isFinitePositive(ask) {
		return 0, errors.New("non-positive bid/ask")
	}
	if bid > ask {
		return 0, fmt.Errorf("crossed book bid=%.4f ask=%.4f", bid, ask)
	}
	bidP2 := int64(math.Round(bid * 100))
	askP2 := int64(math.Round(ask * 100))
	if bidP2 <= 0 || askP2 <= 0 || bidP2 > askP2 {
		return 0, errors.New("invalid integer cents bid/ask")
	}
	if (askP2-bidP2)*10_000 > bidP2*maxQuoteSpreadBps {
		return 0, fmt.Errorf("bid/ask spread exceeds %d bps", maxQuoteSpreadBps)
	}
	return (bidP2 + askP2 + 1) / 2, nil
}

// SelectAgreeingExchangeMedian finds the largest contiguous cluster of exchange quotes
// within maxSpreadBps (default 25 bps), tie-breaking by smallest spread, and returns
// its integer-cent median. Requires at least minExchanges (default 2).
func SelectAgreeingExchangeMedian(samples []SpotExchangeSample, maxSpreadBps, minExchanges int) (SpotConsensusQuote, error) {
	if maxSpreadBps <= 0 {
		maxSpreadBps = defaultConsensusSpreadBps
	}
	if minExchanges <= 0 {
		minExchanges = defaultConsensusMinExch
	}
	valid := make([]SpotExchangeSample, 0, len(samples))
	for _, s := range samples {
		if s.PriceP2 > 0 && s.Exchange != "" {
			valid = append(valid, s)
		}
	}
	if len(valid) < minExchanges {
		return SpotConsensusQuote{}, fmt.Errorf("insufficient exchange samples (%d < %d)", len(valid), minExchanges)
	}
	sort.Slice(valid, func(i, j int) bool {
		if valid[i].PriceP2 != valid[j].PriceP2 {
			return valid[i].PriceP2 < valid[j].PriceP2
		}
		return valid[i].Exchange < valid[j].Exchange
	})

	withinBps := func(lo, hi int64) bool {
		return (hi-lo)*10_000 <= lo*int64(maxSpreadBps)
	}

	bestStart, bestLen := -1, 0
	bestSpread := int64(math.MaxInt64)
	for i := 0; i < len(valid); i++ {
		for j := i; j < len(valid); j++ {
			if !withinBps(valid[i].PriceP2, valid[j].PriceP2) {
				break
			}
			curLen := j - i + 1
			if curLen < minExchanges {
				continue
			}
			curSpread := valid[j].PriceP2 - valid[i].PriceP2
			if curLen > bestLen || (curLen == bestLen && curSpread < bestSpread) {
				bestStart = i
				bestLen = curLen
				bestSpread = curSpread
			}
		}
	}
	if bestStart < 0 || bestLen < minExchanges {
		return SpotConsensusQuote{}, fmt.Errorf("no agreeing exchange cluster within %d bps", maxSpreadBps)
	}
	cluster := valid[bestStart : bestStart+bestLen]
	midIdx := len(cluster) / 2
	var medianP2 int64
	if len(cluster)%2 == 1 {
		medianP2 = cluster[midIdx].PriceP2
	} else {
		medianP2 = (cluster[midIdx-1].PriceP2 + cluster[midIdx].PriceP2) / 2
	}
	lo := cluster[0].PriceP2
	hi := cluster[len(cluster)-1].PriceP2
	spreadBps := int(((hi - lo) * 10_000) / lo)
	exNames := make([]string, len(cluster))
	for i, s := range cluster {
		exNames[i] = s.Exchange
	}
	return SpotConsensusQuote{
		PriceP2:   medianP2,
		PriceUSD:  float64(medianP2) / 100.0,
		SpreadBps: spreadBps,
		Agreeing:  len(cluster),
		Exchanges: exNames,
		Samples:   cluster,
	}, nil
}

// ---- Background Loops ----

func (f *BTCUSDFeed) hydrateFromStore(ctx context.Context) {
	if f.cfg.LoadBars == nil {
		return
	}
	loadCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	nowSec := f.now().UTC().Unix()

	if bars, err := f.cfg.LoadBars(loadCtx, "10s", 720); err == nil {
		cutoff := nowSec - 7200
		f.mu.Lock()
		for _, b := range bars {
			if b.Time >= cutoff && b.Close > 0 {
				f.bars10s[b.Time] = b
			}
		}
		f.mu.Unlock()
	}
	if bars, err := f.cfg.LoadBars(loadCtx, "1m", 7200); err == nil {
		cutoff := nowSec - 120*3600
		f.mu.Lock()
		for _, b := range bars {
			if b.Time >= cutoff && b.Close > 0 {
				f.bars1m[b.Time] = b
			}
		}
		f.mu.Unlock()
	}
	if bars, err := f.cfg.LoadBars(loadCtx, "1h", 8760); err == nil {
		cutoff := nowSec - 365*86400
		f.mu.Lock()
		for _, b := range bars {
			if b.Time >= cutoff && b.Close > 0 {
				f.bars1h[b.Time] = b
			}
		}
		f.mu.Unlock()
	}
}

func (f *BTCUSDFeed) runKrakenLoop(ctx context.Context) {
	defer f.wg.Done()
	backoffs := []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 30 * time.Second,
	}
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		connectedAt := f.now()
		_ = f.runKrakenSession(ctx)
		if ctx.Err() != nil {
			return
		}
		if f.now().Sub(connectedAt) >= 15*time.Second {
			attempt = 0
		}
		wait := backoffs[minInt(attempt, len(backoffs)-1)]
		attempt++
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (f *BTCUSDFeed) runKrakenSession(ctx context.Context) error {
	rawURL := f.cfg.KrakenWSURL
	if rawURL == "" {
		rawURL = defaultKrakenWSURL
	}
	conn, err := f.dialWS(ctx, rawURL)
	if err != nil {
		return err
	}
	defer conn.CloseNow()

	subPayload, _ := json.Marshal(map[string]any{
		"method": "subscribe",
		"params": map[string]any{
			"channel":       "ticker",
			"symbol":        []string{"BTC/USD"},
			"event_trigger": "bbo",
			"snapshot":      true,
		},
	})
	writeCtx, cancelWrite := context.WithTimeout(ctx, wsWriteTimeout)
	err = conn.Write(writeCtx, websocket.MessageText, subPayload)
	cancelWrite()
	if err != nil {
		return err
	}

	nowMs := f.now().UTC().UnixMilli()
	f.mu.Lock()
	f.krakenConnected = true
	f.krakenLastFrameMs = nowMs
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.krakenConnected = false
		f.mu.Unlock()
	}()

	// Trigger lightweight reconnect backfill asynchronously only when 1m was not recently backfilled
	// (avoids duplicating startup backfill while still healing real reconnect gaps).
	if lastBF := f.last1mBackfillAtMs.Load(); lastBF > 0 && nowMs-lastBF >= 30_000 {
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			bfCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			if bfCtx.Err() != nil {
				return
			}
			f.backfillInterval(bfCtx, "1m")
		}()
	}

	var wdWG sync.WaitGroup
	defer wdWG.Wait()
	sessCtx, cancelSess := context.WithCancel(ctx)
	defer cancelSess()

	// Stall watchdog + heartbeat ping for Kraken WS session.
	wdWG.Add(1)
	go func() {
		defer wdWG.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		pingEvery := 25 * time.Second
		lastPing := f.now()
		for {
			select {
			case <-sessCtx.Done():
				return
			case <-ticker.C:
				now := f.now()
				f.mu.RLock()
				lastFrame := f.krakenLastFrameMs
				f.mu.RUnlock()
				if now.UTC().UnixMilli()-lastFrame >= f.cfg.KrakenStall.Milliseconds() {
					cancelSess()
					_ = conn.CloseNow()
					return
				}
				if now.Sub(lastPing) >= pingEvery {
					lastPing = now
					pCtx, pCancel := context.WithTimeout(sessCtx, wsWriteTimeout)
					_ = conn.Write(pCtx, websocket.MessageText, []byte(`{"method":"ping"}`))
					pCancel()
				}
			}
		}
	}()

	for {
		_, data, rErr := conn.Read(sessCtx)
		if rErr != nil {
			return rErr
		}
		f.mu.Lock()
		f.krakenLastFrameMs = f.now().UTC().UnixMilli()
		f.mu.Unlock()
		f.handleKrakenTickerFrame(data)
	}
}

func (f *BTCUSDFeed) handleKrakenTickerFrame(raw []byte) {
	var env struct {
		Channel string          `json:"channel"`
		Type    string          `json:"type"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Channel != "ticker" || len(env.Data) == 0 {
		return
	}
	var rows []struct {
		Symbol    string  `json:"symbol"`
		Bid       float64 `json:"bid"`
		Ask       float64 `json:"ask"`
		Last      float64 `json:"last"`
		Volume    float64 `json:"volume"`
		ChangePct float64 `json:"change_pct"`
		High      float64 `json:"high"`
		Low       float64 `json:"low"`
		Timestamp string  `json:"timestamp"`
	}
	if json.Unmarshal(env.Data, &rows) != nil {
		return
	}
	nowMs := f.now().UTC().UnixMilli()
	for _, r := range rows {
		if r.Symbol != "" && !strings.EqualFold(r.Symbol, "BTC/USD") && !strings.EqualFold(r.Symbol, "XBT/USD") {
			continue
		}
		tsMs := parseKrakenTimestampMs(r.Timestamp, nowMs)
		if tsMs > nowMs+1000 {
			continue
		}
		var vol, chg, hi, lo *float64
		if isFinitePositive(r.Volume) {
			v := r.Volume
			vol = &v
		}
		if !math.IsNaN(r.ChangePct) && !math.IsInf(r.ChangePct, 0) {
			v := math.Round(r.ChangePct*100) / 100
			chg = &v
		}
		if isFinitePositive(r.High) {
			v := r.High
			hi = &v
		}
		if isFinitePositive(r.Low) {
			v := r.Low
			lo = &v
		}
		if f.ingestTick(usdTickInput{
			feed:      VenueKraken,
			bid:       r.Bid,
			ask:       r.Ask,
			price:     r.Last,
			vol24h:    vol,
			chg24hPct: chg,
			high24h:   hi,
			low24h:    lo,
			tsMs:      tsMs,
		}) {
			// Seamless failback: close Coinbase WS immediately once Kraken ticks again.
			f.stopCoinbaseFailover()
		}
	}
}

func (f *BTCUSDFeed) runWatchdogLoop(ctx context.Context) {
	defer f.wg.Done()
	checkEvery := minDuration(time.Second, maxDuration(50*time.Millisecond, f.cfg.FailoverSilence/4))
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()

	var lastRESTPoll time.Time
	for {
		select {
		case <-ctx.Done():
			f.stopCoinbaseFailover()
			return
		case <-ticker.C:
			now := f.now()
			nowMs := now.UTC().UnixMilli()
			f.mu.RLock()
			kFresh := f.krakenConnected && f.krakenLastTickMs > 0 && (nowMs-f.krakenLastTickMs) <= f.cfg.FailoverSilence.Milliseconds()
			cbFresh := f.coinbaseConnected && f.coinbaseLastTick > 0 && (nowMs-f.coinbaseLastTick) <= f.cfg.FailoverSilence.Milliseconds()
			cbDesired := f.coinbaseDesired
			f.mu.RUnlock()

			if kFresh {
				if cbDesired {
					f.stopCoinbaseFailover()
				}
				continue
			}

			// Primary silent > FailoverSilence or disconnected: ensure Coinbase WS is running.
			if !cbDesired {
				f.startCoinbaseFailover(ctx)
			}

			// Secondary REST ticker fallback when BOTH Kraken WS and Coinbase WS are silent.
			if !cbFresh && now.Sub(lastRESTPoll) >= f.cfg.RESTPollInterval {
				lastRESTPoll = now
				f.pollRESTFallbackTicker(ctx)
			}
		}
	}
}

func (f *BTCUSDFeed) startCoinbaseFailover(parentCtx context.Context) {
	f.mu.Lock()
	if f.coinbaseDesired || f.closed {
		f.mu.Unlock()
		return
	}
	cbCtx, cbCancel := context.WithCancel(parentCtx)
	f.coinbaseDesired = true
	f.coinbaseCancel = cbCancel
	f.wg.Add(1)
	f.mu.Unlock()

	go f.runCoinbaseLoop(cbCtx)
}

func (f *BTCUSDFeed) stopCoinbaseFailover() {
	f.mu.Lock()
	cancel := f.coinbaseCancel
	f.coinbaseDesired = false
	f.coinbaseCancel = nil
	f.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (f *BTCUSDFeed) runCoinbaseLoop(ctx context.Context) {
	defer f.wg.Done()
	defer func() {
		f.mu.Lock()
		f.coinbaseConnected = false
		f.mu.Unlock()
	}()
	backoffs := []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 30 * time.Second,
	}
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		connectedAt := f.now()
		_ = f.runCoinbaseSession(ctx)
		if ctx.Err() != nil {
			return
		}
		if f.now().Sub(connectedAt) >= 15*time.Second {
			attempt = 0
		}
		wait := backoffs[minInt(attempt, len(backoffs)-1)]
		attempt++
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (f *BTCUSDFeed) runCoinbaseSession(ctx context.Context) error {
	rawURL := f.cfg.CoinbaseWSURL
	if rawURL == "" {
		rawURL = defaultCoinbaseWSURL
	}
	conn, err := f.dialWS(ctx, rawURL)
	if err != nil {
		return err
	}
	defer conn.CloseNow()

	subPayload, _ := json.Marshal(map[string]any{
		"type":        "subscribe",
		"product_ids": []string{"BTC-USD"},
		"channels":    []string{"ticker"},
	})
	writeCtx, cancelWrite := context.WithTimeout(ctx, wsWriteTimeout)
	err = conn.Write(writeCtx, websocket.MessageText, subPayload)
	cancelWrite()
	if err != nil {
		return err
	}

	f.mu.Lock()
	f.coinbaseConnected = true
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.coinbaseConnected = false
		f.mu.Unlock()
	}()

	for {
		_, data, rErr := conn.Read(ctx)
		if rErr != nil {
			return rErr
		}
		f.handleCoinbaseTickerFrame(data)
	}
}

func (f *BTCUSDFeed) handleCoinbaseTickerFrame(raw []byte) {
	var msg struct {
		Type      string `json:"type"`
		ProductID string `json:"product_id"`
		Price     string `json:"price"`
		BestBid   string `json:"best_bid"`
		BestAsk   string `json:"best_ask"`
		Open24h   string `json:"open_24h"`
		Volume24h string `json:"volume_24h"`
		High24h   string `json:"high_24h"`
		Low24h    string `json:"low_24h"`
		Time      string `json:"time"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Type != "ticker" {
		return
	}
	if msg.ProductID != "" && !strings.EqualFold(msg.ProductID, "BTC-USD") {
		return
	}
	nowMs := f.now().UTC().UnixMilli()
	tsMs := parseKrakenTimestampMs(msg.Time, nowMs)
	if tsMs > nowMs+1000 {
		return // reject future timestamps > now + 1000ms (WEN parity)
	}
	bid, _ := parseFloatStrict(msg.BestBid)
	ask, _ := parseFloatStrict(msg.BestAsk)
	price, _ := parseFloatStrict(msg.Price)
	mid := price
	if isFinitePositive(bid) && isFinitePositive(ask) && ask >= bid {
		mid = (bid + ask) / 2
	}
	var vol, chg, hi, lo *float64
	if v, ok := parseFloatStrict(msg.Volume24h); ok && isFinitePositive(v) {
		vol = &v
	}
	if open24, ok := parseFloatStrict(msg.Open24h); ok && isFinitePositive(open24) && isFinitePositive(mid) {
		pct := math.Round(((mid-open24)/open24)*10000) / 100
		chg = &pct
	}
	if v, ok := parseFloatStrict(msg.High24h); ok && isFinitePositive(v) {
		hi = &v
	}
	if v, ok := parseFloatStrict(msg.Low24h); ok && isFinitePositive(v) {
		lo = &v
	}
	f.ingestTick(usdTickInput{
		feed:      VenueCoinbase,
		bid:       bid,
		ask:       ask,
		price:     price,
		vol24h:    vol,
		chg24hPct: chg,
		high24h:   hi,
		low24h:    lo,
		tsMs:      tsMs,
	})
}

func (f *BTCUSDFeed) pollRESTFallbackTicker(ctx context.Context) {
	reqCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	if in, err := f.fetchCoinbaseRESTTicker(reqCtx); err == nil && f.ingestTick(in) {
		return
	}
	reqCtx2, cancel2 := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel2()
	if in, err := f.fetchBitstampRESTTicker(reqCtx2); err == nil {
		f.ingestTick(in)
	}
}

func (f *BTCUSDFeed) runBackfillLoop(ctx context.Context) {
	defer f.wg.Done()
	// Initial startup backfill + initial consensus check.
	f.backfillInterval(ctx, "1m")
	f.backfillInterval(ctx, "1h")
	if _, err := f.FetchConsensus(ctx); err == nil {
		f.lastConsensusAtMs.Store(f.now().UTC().UnixMilli())
	}

	bfTicker := time.NewTicker(f.cfg.BackfillInterval)
	defer bfTicker.Stop()
	consTicker := time.NewTicker(f.cfg.ConsensusInterval)
	defer consTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-bfTicker.C:
			f.backfillInterval(ctx, "1m")
			f.backfillInterval(ctx, "1h")
		case <-consTicker.C:
			nowMs := f.now().UTC().UnixMilli()
			if !f.hasActiveConsumers(nowMs) {
				if lastMs := f.lastConsensusAtMs.Load(); lastMs > 0 && nowMs-lastMs < f.cfg.IdleConsensusInterval.Milliseconds() {
					continue
				}
			}
			if _, err := f.FetchConsensus(ctx); err == nil {
				f.lastConsensusAtMs.Store(nowMs)
			}
		}
	}
}

func (f *BTCUSDFeed) backfillInterval(ctx context.Context, interval string) {
	f.backfillMu.Lock()
	defer f.backfillMu.Unlock()

	// Strict fallback order: Kraken REST -> Coinbase REST -> Bitstamp REST.
	var (
		bars   []Candle
		source string
		err    error
	)
	if bars, err = f.fetchKrakenOHLC(ctx, interval); err == nil && len(bars) > 0 {
		source = VenueKraken
	} else if bars, err = f.fetchCoinbaseOHLC(ctx, interval); err == nil && len(bars) > 0 {
		source = VenueCoinbase
	} else if bars, err = f.fetchBitstampOHLC(ctx, interval); err == nil && len(bars) > 0 {
		source = VenueBitstamp
	} else {
		return
	}

	nowSec := f.now().UTC().Unix()
	toPersist := make([]Candle, 0, len(bars))

	f.mu.Lock()
	switch interval {
	case "1m":
		for _, b := range bars {
			if b.Close <= 0 {
				continue
			}
			// Preserve existing bar volume/extremes if already merged live for the current tip minute.
			existing, ok := f.bars1m[b.Time]
			finalBar := b
			if ok && existing.Time >= nowSec-120 {
				if existing.High > finalBar.High {
					finalBar.High = existing.High
				}
				if existing.Low > 0 && existing.Low < finalBar.Low {
					finalBar.Low = existing.Low
				}
				finalBar.Close = existing.Close
				if existing.Volume > finalBar.Volume {
					finalBar.Volume = existing.Volume
				}
			}
			if !ok || existing != finalBar {
				f.bars1m[b.Time] = finalBar
				// Remove any stale dirty entry; backfill persists finalBar directly in one batch below.
				delete(f.dirty1m, b.Time)
				toPersist = append(toPersist, finalBar)
			}
		}
		f.pruneInMemoryLocked()
		f.lastMemPruneSec = nowSec
	case "1h":
		for _, b := range bars {
			if b.Close <= 0 {
				continue
			}
			if existing, ok := f.bars1h[b.Time]; !ok || existing != b {
				f.bars1h[b.Time] = b
				delete(f.dirty1h, b.Time)
				toPersist = append(toPersist, b)
			}
		}
		f.pruneInMemoryLocked()
		f.lastMemPruneSec = nowSec
	}
	f.mu.Unlock()

	if interval == "1m" {
		f.last1mBackfillAtMs.Store(f.now().UTC().UnixMilli())
	}

	if f.cfg.UpsertBars != nil && len(toPersist) > 0 {
		upCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		upErr := f.cfg.UpsertBars(upCtx, interval, toPersist, source)
		cancel()
		if upErr != nil {
			// Re-queue failed bars into dirty maps so the periodic flush retries them.
			f.mu.Lock()
			switch interval {
			case "1m":
				for _, b := range toPersist {
					f.dirty1m[b.Time] = b
				}
			case "1h":
				for _, b := range toPersist {
					f.dirty1h[b.Time] = b
				}
			}
			f.mu.Unlock()
		}
	}
}

func (f *BTCUSDFeed) runEmitLoop(ctx context.Context) {
	defer f.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.emitPokeCh:
			for {
				f.mu.Lock()
				if !f.emitDirty {
					f.mu.Unlock()
					break
				}
				nowMs := f.now().UTC().UnixMilli()
				waitMs := f.cfg.EmitMinInterval.Milliseconds() - (nowMs - f.emitLastMs)
				if waitMs > 0 {
					f.mu.Unlock()
					t := time.NewTimer(time.Duration(waitMs) * time.Millisecond)
					select {
					case <-ctx.Done():
						t.Stop()
						return
					case <-t.C:
					}
					continue
				}
				f.emitDirty = false
				f.emitLastMs = nowMs
				tick := f.buildTickLocked()
				f.mu.Unlock()
				f.broadcastTick(tick)
				break
			}
		}
	}
}

func (f *BTCUSDFeed) runFlushLoop(ctx context.Context) {
	defer f.wg.Done()
	t := time.NewTicker(f.cfg.FlushInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f.flushDirtyBars(ctx)
		}
	}
}

func (f *BTCUSDFeed) flushDirtyBars(ctx context.Context) {
	if f.cfg.UpsertBars == nil && f.cfg.PruneBars == nil {
		return
	}
	nowSec := f.now().UTC().Unix()
	shouldDBPrune := false

	f.mu.Lock()
	d10 := drainCandleMap(f.dirty10s)
	d1m := drainCandleMap(f.dirty1m)
	d1h := drainCandleMap(f.dirty1h)
	src := f.activeFeed
	if src == "" || src == "unavailable" {
		src = VenueKraken
	}
	if f.lastMemPruneSec == 0 || nowSec-f.lastMemPruneSec >= int64(defaultMemPruneInterval/time.Second) {
		f.pruneInMemoryLocked()
		f.lastMemPruneSec = nowSec
	}
	pruneIntervalSec := int64(f.cfg.PruneInterval / time.Second)
	if pruneIntervalSec <= 0 {
		pruneIntervalSec = int64(defaultPruneInterval / time.Second)
	}
	if f.cfg.PruneBars != nil && (f.lastDBPruneSec == 0 || nowSec-f.lastDBPruneSec >= pruneIntervalSec) {
		shouldDBPrune = true
		f.lastDBPruneSec = nowSec
	}
	f.mu.Unlock()

	if f.cfg.UpsertBars != nil {
		if len(d10) > 0 {
			_ = f.cfg.UpsertBars(ctx, "10s", d10, src)
		}
		if len(d1m) > 0 {
			_ = f.cfg.UpsertBars(ctx, "1m", d1m, src)
		}
		if len(d1h) > 0 {
			_ = f.cfg.UpsertBars(ctx, "1h", d1h, src)
		}
	}
	if shouldDBPrune {
		// Preserve full 48h persisted 10s retention (matching priceRetention10sSec) and prune hourly.
		_ = f.cfg.PruneBars(ctx, "10s", nowSec-f.cfg.Retention10sSec)
		_ = f.cfg.PruneBars(ctx, "1m", nowSec-30*86400)
		_ = f.cfg.PruneBars(ctx, "1h", nowSec-365*86400)
	}
}

// ---- Tick Ingestion & Bar Rollups ----

func (f *BTCUSDFeed) ingestTick(in usdTickInput) bool {
	mid := in.price
	if in.bid != 0 || in.ask != 0 {
		if _, err := MidpointFromBidAskP2(in.bid, in.ask); err != nil {
			return false
		}
		mid = (in.bid + in.ask) / 2
	}
	if !isFinitePositive(mid) {
		return false
	}
	nowMs := f.now().UTC().UnixMilli()
	tsMs := in.tsMs
	// A delayed response must not restart the freshness clock or take back
	// the primary feed. Kraken ticker frames can omit the exchange timestamp.
	if tsMs <= 0 {
		tsMs = nowMs
	}
	freshness := f.cfg.WSFreshnessWindow
	if strings.HasSuffix(in.feed, "-rest") {
		freshness = f.cfg.RESTFreshnessWin
	}
	if tsMs > nowMs+1000 || nowMs-tsMs > freshness.Milliseconds() {
		return false
	}
	tsMs = min(tsMs, nowMs)
	tsSec := tsMs / 1000

	f.mu.Lock()
	if tsMs < f.quoteAtMs {
		f.mu.Unlock()
		return false
	}
	// If primary Kraken WS is fresh, ignore stale fallback ticks from Coinbase/REST.
	if in.feed != VenueKraken && f.krakenConnected && f.krakenLastTickMs > 0 && (nowMs-f.krakenLastTickMs) <= f.cfg.FailoverSilence.Milliseconds() {
		f.mu.Unlock()
		return false
	}

	// Per-feed 24h volume delta tracker (prevents huge fake volume spikes on failover).
	var tickVol float64
	if in.vol24h != nil && isFinitePositive(*in.vol24h) {
		v24 := *in.vol24h
		if f.lastVolFeed == in.feed && v24 > f.lastVol24 && (v24-f.lastVol24) < 500 {
			tickVol = v24 - f.lastVol24
		}
		f.lastVol24 = v24
		f.lastVolFeed = in.feed
		cp := v24
		f.volume24h = &cp
	}

	if in.feed == VenueKraken {
		f.krakenLastTickMs = tsMs
	} else if in.feed == VenueCoinbase {
		f.coinbaseLastTick = tsMs
	}

	f.activeFeed = in.feed
	f.liveQuote = mid
	if isFinitePositive(in.bid) {
		f.bid = in.bid
	}
	if isFinitePositive(in.ask) {
		f.ask = in.ask
	}
	f.quoteAtMs = tsMs
	if in.chg24hPct != nil {
		cp := *in.chg24hPct
		f.change24hPct = &cp
	}
	if in.high24h != nil {
		cp := *in.high24h
		f.high24h = &cp
	}
	if in.low24h != nil {
		cp := *in.low24h
		f.low24h = &cp
	}

	updateBarMap(f.bars10s, f.dirty10s, (tsSec/10)*10, mid, tickVol)
	updateBarMap(f.bars1m, f.dirty1m, (tsSec/60)*60, mid, tickVol)
	updateBarMap(f.bars1h, f.dirty1h, (tsSec/3600)*3600, mid, tickVol)
	f.emitDirty = true
	f.mu.Unlock()

	select {
	case f.emitPokeCh <- struct{}{}:
	default:
	}
	return true
}

func updateBarMap(m, dirty map[int64]Candle, slotSec int64, price, vol float64) {
	b, ok := m[slotSec]
	if !ok {
		b = Candle{
			Time:   slotSec,
			Open:   price,
			High:   price,
			Low:    price,
			Close:  price,
			Volume: vol,
			Trades: 1,
		}
	} else {
		if price > b.High {
			b.High = price
		}
		if price < b.Low {
			b.Low = price
		}
		b.Close = price
		b.Volume += vol
		b.Trades++
	}
	m[slotSec] = b
	dirty[slotSec] = b
}

func (f *BTCUSDFeed) pruneInMemoryLocked() {
	nowSec := f.now().UTC().Unix()
	pruneMap(f.bars10s, nowSec-7200)
	pruneMap(f.bars1m, nowSec-120*3600)
	pruneMap(f.bars1h, nowSec-365*86400)
}

func pruneMap(m map[int64]Candle, cutoffSec int64) {
	for k := range m {
		if k < cutoffSec {
			delete(m, k)
		}
	}
}

func (f *BTCUSDFeed) compute10mOpenLocked(nowSec int64) float64 {
	slotStart := (nowSec / 600) * 600
	var earliestTs int64 = math.MaxInt64
	var openPrice float64
	for ts, b := range f.bars1m {
		if ts >= slotStart && ts < slotStart+600 && ts < earliestTs && b.Open > 0 {
			earliestTs = ts
			openPrice = b.Open
		}
	}
	if openPrice > 0 {
		return openPrice
	}
	for ts, b := range f.bars10s {
		if ts >= slotStart && ts < slotStart+600 && ts < earliestTs && b.Open > 0 {
			earliestTs = ts
			openPrice = b.Open
		}
	}
	return openPrice
}

func (f *BTCUSDFeed) computeChange24hLocked(nowSec int64) *float64 {
	if f.change24hPct != nil {
		cp := *f.change24hPct
		return &cp
	}
	if f.liveQuote <= 0 {
		return nil
	}
	target := nowSec - 86400
	var bestDiff int64 = math.MaxInt64
	var ref float64
	for ts, b := range f.bars1h {
		diff := abs64(ts - target)
		if diff < bestDiff && diff <= 7200 && b.Close > 0 {
			bestDiff = diff
			ref = b.Close
		}
	}
	if ref <= 0 {
		return nil
	}
	pct := math.Round(((f.liveQuote-ref)/ref)*10000) / 100
	return &pct
}

func (f *BTCUSDFeed) freshnessLocked() (stale bool, conn string) {
	nowMs := f.now().UTC().UnixMilli()
	if f.liveQuote <= 0 || f.quoteAtMs <= 0 {
		return true, "disconnected"
	}
	ageMs := nowMs - f.quoteAtMs
	isREST := strings.HasSuffix(f.activeFeed, "-rest")
	limitMs := f.cfg.WSFreshnessWindow.Milliseconds()
	if isREST {
		limitMs = f.cfg.RESTFreshnessWin.Milliseconds()
	}
	if ageMs > limitMs {
		return true, "disconnected"
	}
	if f.activeFeed == VenueKraken && f.krakenConnected {
		return false, "connected"
	}
	return false, "degraded"
}

func (f *BTCUSDFeed) buildTickLocked() USDQuoteTick {
	nowSec := f.now().UTC().Unix()
	stale, conn := f.freshnessLocked()
	open10m := f.compute10mOpenLocked(nowSec)
	var moveBps int
	if open10m > 0 && f.liveQuote > 0 {
		moveBps = int(math.Round(((f.liveQuote - open10m) / open10m) * 10_000))
	}
	var bar10s *Candle
	slot10 := (nowSec / 10) * 10
	if b, ok := f.bars10s[slot10]; ok {
		cp := b
		bar10s = &cp
	}
	tick := USDQuoteTick{
		Quote:        f.liveQuote,
		Bid:          f.bid,
		Ask:          f.ask,
		QuoteAtMs:    f.quoteAtMs,
		ActiveFeed:   f.activeFeed,
		Connection:   conn,
		Stale:        stale,
		Change24hPct: f.computeChange24hLocked(nowSec),
		Volume24h:    cloneFloatPtr(f.volume24h),
		High24h:      cloneFloatPtr(f.high24h),
		Low24h:       cloneFloatPtr(f.low24h),
		Bar10s:       bar10s,
		Open10m:      open10m,
		MoveBps10m:   moveBps,
	}
	if f.consensusQuote != nil && f.now().UTC().UnixMilli()-f.consensusQuote.ObservedAtMs <= 90_000 {
		tick.OracleRefPriceUSD = f.consensusQuote.PriceUSD
		tick.OracleAgreeing = f.consensusQuote.Agreeing
	}
	return tick
}

func (f *BTCUSDFeed) buildSnapshotLocked() BTCUSDFeedSnapshot {
	tick := f.buildTickLocked()
	src := tick.ActiveFeed
	if tick.Stale {
		if src == "" || src == "unavailable" {
			src = "unavailable"
		}
	}
	return BTCUSDFeedSnapshot{
		ActiveFeed:        tick.ActiveFeed,
		Source:            src,
		Connection:        tick.Connection,
		Stale:             tick.Stale,
		Fixture:           f.cfg.FixtureMode,
		ObservedAtMs:      tick.QuoteAtMs,
		LivePrice:         tick.Quote,
		Bid:               tick.Bid,
		Ask:               tick.Ask,
		Change24hPct:      tick.Change24hPct,
		Volume24h:         tick.Volume24h,
		High24h:           tick.High24h,
		Low24h:            tick.Low24h,
		Open10m:           tick.Open10m,
		MoveBps10m:        tick.MoveBps10m,
		OracleRefPriceUSD: tick.OracleRefPriceUSD,
		OracleAgreeing:    tick.OracleAgreeing,
	}
}

func (f *BTCUSDFeed) broadcastTick(tick USDQuoteTick) {
	f.subMu.Lock()
	for _, ch := range f.subs {
		select {
		case ch <- tick:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- tick:
			default:
			}
		}
	}
	f.subMu.Unlock()
}

// ---- Upstream Transport, OHLC & Ticker Fetchers ----

func (f *BTCUSDFeed) dialWS(ctx context.Context, rawURL string) (*websocket.Conn, error) {
	if !f.allowAny {
		if _, err := validateUpstreamWSURL(rawURL); err != nil {
			return nil, err
		}
	}
	dialOpts := &websocket.DialOptions{
		HTTPClient: f.wsClient,
		HTTPHeader: http.Header{"User-Agent": []string{defaultUserAgent}},
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, rawURL, dialOpts)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(wsReadLimitBytes)
	return conn, nil
}

func (f *BTCUSDFeed) getJSON(ctx context.Context, rawURL string) ([]byte, error) {
	if !f.allowAny {
		if _, err := validateUpstreamURL(rawURL); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := f.restClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, errors.New("upstream redirect blocked by security policy")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxUpstreamBodyBytes {
		return nil, fmt.Errorf("upstream response exceeded %d bytes", maxUpstreamBodyBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func (f *BTCUSDFeed) krakenBase() string {
	if f.cfg.KrakenRESTBaseURL != "" {
		return strings.TrimRight(f.cfg.KrakenRESTBaseURL, "/")
	}
	return defaultKrakenRESTBase
}

func (f *BTCUSDFeed) coinbaseBase() string {
	if f.cfg.CoinbaseRESTBaseURL != "" {
		return strings.TrimRight(f.cfg.CoinbaseRESTBaseURL, "/")
	}
	return defaultCoinbaseRESTBase
}

func (f *BTCUSDFeed) bitstampBase() string {
	if f.cfg.BitstampRESTBaseURL != "" {
		return strings.TrimRight(f.cfg.BitstampRESTBaseURL, "/")
	}
	return defaultBitstampRESTBase
}

func (f *BTCUSDFeed) geminiBase() string {
	if f.cfg.GeminiRESTBaseURL != "" {
		return strings.TrimRight(f.cfg.GeminiRESTBaseURL, "/")
	}
	return defaultGeminiRESTBase
}

func (f *BTCUSDFeed) fetchKrakenOHLC(ctx context.Context, interval string) ([]Candle, error) {
	ivMin := 1
	if interval == "1h" {
		ivMin = 60
	}
	raw, err := f.getJSON(ctx, fmt.Sprintf("%s/0/public/OHLC?pair=XBTUSD&interval=%d", f.krakenBase(), ivMin))
	if err != nil {
		return nil, err
	}
	return ParseKrakenOHLC(raw)
}

func (f *BTCUSDFeed) fetchCoinbaseOHLC(ctx context.Context, interval string) ([]Candle, error) {
	gran := 60
	if interval == "1h" {
		gran = 3600
	}
	raw, err := f.getJSON(ctx, fmt.Sprintf("%s/products/BTC-USD/candles?granularity=%d", f.coinbaseBase(), gran))
	if err != nil {
		return nil, err
	}
	return ParseCoinbaseCandles(raw)
}

func (f *BTCUSDFeed) fetchBitstampOHLC(ctx context.Context, interval string) ([]Candle, error) {
	step := 60
	if interval == "1h" {
		step = 3600
	}
	raw, err := f.getJSON(ctx, fmt.Sprintf("%s/api/v2/ohlc/btcusd/?step=%d&limit=720", f.bitstampBase(), step))
	if err != nil {
		return nil, err
	}
	return ParseBitstampOHLC(raw)
}

func (f *BTCUSDFeed) fetchCoinbaseRESTTicker(ctx context.Context) (usdTickInput, error) {
	raw, err := f.getJSON(ctx, fmt.Sprintf("%s/products/BTC-USD/ticker", f.coinbaseBase()))
	if err != nil {
		return usdTickInput{}, err
	}
	var msg struct {
		Bid    string `json:"bid"`
		Ask    string `json:"ask"`
		Price  string `json:"price"`
		Volume string `json:"volume"`
		Time   string `json:"time"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return usdTickInput{}, err
	}
	bid, _ := parseFloatStrict(msg.Bid)
	ask, _ := parseFloatStrict(msg.Ask)
	price, _ := parseFloatStrict(msg.Price)
	var vol *float64
	if v, ok := parseFloatStrict(msg.Volume); ok && isFinitePositive(v) {
		vol = &v
	}
	nowMs := f.now().UTC().UnixMilli()
	tsMs := parseKrakenTimestampMs(msg.Time, nowMs)

	return usdTickInput{
		feed:   "coinbase-rest",
		bid:    bid,
		ask:    ask,
		price:  price,
		vol24h: vol,
		tsMs:   tsMs,
	}, nil
}

func (f *BTCUSDFeed) fetchBitstampRESTTicker(ctx context.Context) (usdTickInput, error) {
	raw, err := f.getJSON(ctx, fmt.Sprintf("%s/api/v2/ticker/btcusd/", f.bitstampBase()))
	if err != nil {
		return usdTickInput{}, err
	}
	var msg struct {
		Bid        string `json:"bid"`
		Ask        string `json:"ask"`
		Last       string `json:"last"`
		Volume     string `json:"volume"`
		High       string `json:"high"`
		Low        string `json:"low"`
		Change24   string `json:"percent_change_24"`
		TimestampS string `json:"timestamp"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return usdTickInput{}, err
	}
	bid, _ := parseFloatStrict(msg.Bid)
	ask, _ := parseFloatStrict(msg.Ask)
	last, _ := parseFloatStrict(msg.Last)
	var vol, chg, hi, lo *float64
	if v, ok := parseFloatStrict(msg.Volume); ok && isFinitePositive(v) {
		vol = &v
	}
	if v, ok := parseFloatStrict(msg.Change24); ok {
		chg = &v
	}
	if v, ok := parseFloatStrict(msg.High); ok && isFinitePositive(v) {
		hi = &v
	}
	if v, ok := parseFloatStrict(msg.Low); ok && isFinitePositive(v) {
		lo = &v
	}
	nowMs := f.now().UTC().UnixMilli()
	tsMs := nowMs
	if sec, err := strconv.ParseInt(strings.TrimSpace(msg.TimestampS), 10, 64); err == nil && sec > 0 {
		tsMs = sec * 1000
	}
	return usdTickInput{
		feed:      "bitstamp-rest",
		bid:       bid,
		ask:       ask,
		price:     last,
		vol24h:    vol,
		chg24hPct: chg,
		high24h:   hi,
		low24h:    lo,
		tsMs:      tsMs,
	}, nil
}

func (f *BTCUSDFeed) fetchKrakenSpotSample(ctx context.Context) (SpotExchangeSample, error) {
	raw, err := f.getJSON(ctx, fmt.Sprintf("%s/0/public/Ticker?pair=XBTUSD", f.krakenBase()))
	if err != nil {
		return SpotExchangeSample{}, err
	}
	var env struct {
		Error  []string `json:"error"`
		Result map[string]struct {
			Ask []string `json:"a"`
			Bid []string `json:"b"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || len(env.Error) > 0 {
		return SpotExchangeSample{}, errors.New("kraken ticker decode failed")
	}
	for _, entry := range env.Result {
		if len(entry.Bid) == 0 || len(entry.Ask) == 0 {
			continue
		}
		bid, okB := parseFloatStrict(entry.Bid[0])
		ask, okA := parseFloatStrict(entry.Ask[0])
		if !okB || !okA {
			continue
		}
		p2, mErr := MidpointFromBidAskP2(bid, ask)
		if mErr != nil {
			return SpotExchangeSample{}, mErr
		}
		return SpotExchangeSample{Exchange: VenueKraken, PriceP2: p2, Observed: f.now().UTC().UnixMilli()}, nil
	}
	return SpotExchangeSample{}, errors.New("kraken ticker missing pair")
}

func (f *BTCUSDFeed) fetchCoinbaseSpotSample(ctx context.Context) (SpotExchangeSample, error) {
	in, err := f.fetchCoinbaseRESTTicker(ctx)
	if err != nil {
		return SpotExchangeSample{}, err
	}
	var p2 int64
	if isFinitePositive(in.bid) && isFinitePositive(in.ask) {
		p2, err = MidpointFromBidAskP2(in.bid, in.ask)
	} else if isFinitePositive(in.price) {
		p2 = int64(math.Round(in.price * 100))
	} else {
		err = errors.New("coinbase ticker empty")
	}
	if err != nil {
		return SpotExchangeSample{}, err
	}
	return SpotExchangeSample{Exchange: VenueCoinbase, PriceP2: p2, Observed: f.now().UTC().UnixMilli()}, nil
}

func (f *BTCUSDFeed) fetchBitstampSpotSample(ctx context.Context) (SpotExchangeSample, error) {
	in, err := f.fetchBitstampRESTTicker(ctx)
	if err != nil {
		return SpotExchangeSample{}, err
	}
	var p2 int64
	if isFinitePositive(in.bid) && isFinitePositive(in.ask) {
		p2, err = MidpointFromBidAskP2(in.bid, in.ask)
	} else if isFinitePositive(in.price) {
		p2 = int64(math.Round(in.price * 100))
	} else {
		err = errors.New("bitstamp ticker empty")
	}
	if err != nil {
		return SpotExchangeSample{}, err
	}
	return SpotExchangeSample{Exchange: VenueBitstamp, PriceP2: p2, Observed: f.now().UTC().UnixMilli()}, nil
}

func (f *BTCUSDFeed) fetchGeminiSpotSample(ctx context.Context) (SpotExchangeSample, error) {
	raw, err := f.getJSON(ctx, fmt.Sprintf("%s/v1/pubticker/btcusd", f.geminiBase()))
	if err != nil {
		return SpotExchangeSample{}, err
	}
	var msg struct {
		Bid  string `json:"bid"`
		Ask  string `json:"ask"`
		Last string `json:"last"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return SpotExchangeSample{}, err
	}
	bid, okB := parseFloatStrict(msg.Bid)
	ask, okA := parseFloatStrict(msg.Ask)
	var p2 int64
	if okB && okA && isFinitePositive(bid) && isFinitePositive(ask) {
		p2, err = MidpointFromBidAskP2(bid, ask)
	} else if last, okL := parseFloatStrict(msg.Last); okL && isFinitePositive(last) {
		p2 = int64(math.Round(last * 100))
	} else {
		err = errors.New("gemini ticker empty")
	}
	if err != nil {
		return SpotExchangeSample{}, err
	}
	return SpotExchangeSample{Exchange: VenueGemini, PriceP2: p2, Observed: f.now().UTC().UnixMilli()}, nil
}

func (f *BTCUSDFeed) isBreakerOpen(exchange string, now time.Time) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	b, ok := f.breakers[exchange]
	return ok && now.Before(b.openUntil)
}

func (f *BTCUSDFeed) recordBreakerFailure(exchange string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.breakers[exchange]
	if !ok {
		b = &exchangeBreaker{}
		f.breakers[exchange] = b
	}
	b.failures++
	if b.failures >= circuitBreakerFailures {
		b.openUntil = f.now().Add(circuitBreakerCooldown)
	}
}

func (f *BTCUSDFeed) recordBreakerSuccess(exchange string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.breakers, exchange)
}

// ---- Pure Helper Functions ----

func normalizeMiningInterval(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "10s", "1m", "5m", "10m", "1h", "1d":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "10m"
	}
}

func mapValuesSorted(m map[int64]Candle) []Candle {
	if len(m) == 0 {
		return nil
	}
	out := make([]Candle, 0, len(m))
	for _, b := range m {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out
}

func drainCandleMap(m map[int64]Candle) []Candle {
	if len(m) == 0 {
		return nil
	}
	out := make([]Candle, 0, len(m))
	for k, v := range m {
		out = append(out, v)
		delete(m, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out
}

func rollupBars(bars []Candle, stepSec int64) []Candle {
	if len(bars) == 0 || stepSec <= 0 {
		return nil
	}
	out := make([]Candle, 0, len(bars)/2+1)
	var cur *Candle
	var curSlot int64 = -1
	for _, b := range bars {
		slot := (b.Time / stepSec) * stepSec
		if cur == nil || slot != curSlot {
			if cur != nil {
				out = append(out, *cur)
			}
			curSlot = slot
			cp := Candle{
				Time:   slot,
				Open:   b.Open,
				High:   b.High,
				Low:    b.Low,
				Close:  b.Close,
				Volume: b.Volume,
				Trades: b.Trades,
			}
			cur = &cp
			continue
		}
		if b.High > cur.High {
			cur.High = b.High
		}
		if b.Low < cur.Low {
			cur.Low = b.Low
		}
		cur.Close = b.Close
		cur.Volume += b.Volume
		cur.Trades += b.Trades
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

func mergeHourlyWithMinutes(hours, mins map[int64]Candle) []Candle {
	merged := make(map[int64]Candle, len(hours)+2)
	for k, v := range hours {
		merged[k] = v
	}
	// Roll up recent 1m bars into their hour buckets so the live hour tip stays current.
	minList := mapValuesSorted(mins)
	if len(minList) > 0 {
		rolled := rollupBars(minList, 3600)
		for _, rh := range rolled {
			if existing, ok := merged[rh.Time]; !ok {
				merged[rh.Time] = rh
			} else {
				if rh.High > existing.High {
					existing.High = rh.High
				}
				if rh.Low > 0 && rh.Low < existing.Low {
					existing.Low = rh.Low
				}
				existing.Close = rh.Close
				if rh.Volume > existing.Volume {
					existing.Volume = rh.Volume
				}
				merged[rh.Time] = existing
			}
		}
	}
	return mapValuesSorted(merged)
}

func cloneFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
