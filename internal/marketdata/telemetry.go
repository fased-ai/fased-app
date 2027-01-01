package marketdata

import (
	"strings"
	"sync"
	"time"
)

// StreamHealth separates transport, event time and missing closed candles.
// Keys include the actual network even when two networks share one plugin.
type StreamHealth struct {
	State               string `json:"state"`
	LastMessageMs       int64  `json:"lastMessageMs,omitempty"`
	LastEventMs         int64  `json:"lastEventMs,omitempty"`
	LastSnapshotMs      int64  `json:"lastSnapshotMs,omitempty"`
	DriftMs             int64  `json:"driftMs,omitempty"`
	Reconnects          int    `json:"reconnects,omitempty"`
	SequenceGaps        int    `json:"sequenceGaps,omitempty"`
	MissingFrom         int64  `json:"missingFrom,omitempty"`
	MissingUntil        int64  `json:"missingUntil,omitempty"`
	RecoveredMs         int64  `json:"recoveredMs,omitempty"`
	fresh, gap, healing bool
	bookFloorMs         int64 // Survives cache eviction for the lifetime of the subscription.
}

// Report the least healthy requested stream, independent of map iteration order.
var severity = map[string]int{"live": 1, "subscribed": 2, "connecting": 3, "synchronizing": 4, "stale": 5, "reconnecting": 6, "disconnected": 7, "gap": 8}

func (vr *venueRunner) status(s StreamHealth, now int64) string {
	switch {
	case vr.venue == VenueSolana:
		return "idle"
	case !vr.running:
		return "disconnected"
	case !vr.socket && vr.retries > 0:
		return "reconnecting"
	case !vr.socket || !vr.ready:
		return "connecting"
	case s.healing:
		return "synchronizing"
	case s.gap || s.MissingFrom != 0:
		return "gap"
	case !s.fresh:
		return "subscribed"
	case now < s.LastEventMs || now-s.LastEventMs > defaultWSFreshnessWindow.Milliseconds():
		return "stale"
	default:
		return "live"
	}
}

// VenueWSState captures the live WebSocket runner status for a single venue.
type VenueWSState struct {
	Consumers   int
	Reconnects  int                     `json:"reconnects"`
	State       string                  `json:"state"`
	SymbolCount int                     `json:"symbolCount"`
	AllMids     bool                    `json:"allMids,omitempty"`
	Sockets     int                     `json:"sockets"`
	Streams     map[string]StreamHealth `json:"streams,omitempty"`
}

// VenueTelemetry exposes live runtime HTTP fetch and WebSocket health metrics
// for an exchange, DEX, or institutional data plugin.
type VenueTelemetry struct {
	WSConsumers     int                     `json:"wsConsumers"`
	ChartReads      int64                   `json:"chartReads"`
	ChartHits       int64                   `json:"chartHits"`
	MinuteUsed      int                     `json:"minuteUsed"`
	MinuteLimit     int                     `json:"minuteLimit"`
	WSReconnects    int                     `json:"wsReconnects"`
	ObservedAtMs    int64                   `json:"observedAtMs"`
	WeightToday     int64                   `json:"weightToday"`
	Venue           string                  `json:"venue"`
	RequestsToday   int64                   `json:"requestsToday"`
	ErrorsToday     int64                   `json:"errorsToday"`
	RateLimitsToday int64                   `json:"rateLimitsToday"`
	GeoBlocked      bool                    `json:"geoBlocked,omitempty"`
	LastHTTPStatus  int                     `json:"lastHttpStatus,omitempty"`
	AvgLatencyMs    int64                   `json:"avgLatencyMs,omitempty"`
	LastLatencyMs   int64                   `json:"lastLatencyMs,omitempty"`
	LastSuccessAt   int64                   `json:"lastSuccessAt,omitempty"`
	LastErrorAt     int64                   `json:"lastErrorAt,omitempty"`
	LastError       string                  `json:"lastError,omitempty"`
	WSState         string                  `json:"wsState,omitempty"`
	WSSymbols       int                     `json:"wsSymbols,omitempty"`
	WSSockets       int                     `json:"wsSockets"`
	WSStreams       map[string]StreamHealth `json:"wsStreams,omitempty"`
	CooldownSec     int                     `json:"cooldownSec,omitempty"`
	DayUTC          string                  `json:"dayUtc,omitempty"`
}

// hostToPluginID maps an allowlisted upstream hostname to its canonical Data Plugin ID.
func hostToPluginID(rawHost string) string {
	host := strings.ToLower(strings.TrimSpace(rawHost))
	switch host {
	case "api.hyperliquid.xyz", "api.hyperliquid-testnet.xyz", "stats-data.hyperliquid.xyz":
		return "hyperliquid"
	case "mainnet.zklighter.elliot.ai", "api.testnet.lighter.xyz":
		return "lighter"
	case "api.binance.com", "fapi.binance.com", "data-api.binance.vision":
		return "binance"
	case "api.bybit.com":
		return "bybit"
	case "www.okx.com":
		return "okx"
	case "api.kraken.com", "futures.kraken.com":
		return "kraken"
	case "api.exchange.coinbase.com":
		return "coinbase"
	case "www.deribit.com":
		return "deribit"
	case "data.alpaca.markets":
		return "alpaca"
	case "query1.finance.yahoo.com":
		return "yahoo"
	case "datapi.jup.ag", "api.geckoterminal.com":
		return "solana"
	case "api.dexscreener.com":
		return "dexscreener"
	case "public-api.birdeye.so":
		return "birdeye"
	case "pro-api.coingecko.com":
		return "coingecko_pro"
	case "api.mobula.io":
		return "mobula"
	case "api.rugcheck.xyz":
		return "rugcheck"
	case "api.gopluslabs.io":
		return "goplus"
	case "fred.stlouisfed.org":
		return "fred"
	case "data.sec.gov", "www.sec.gov":
		return "sec_edgar"
	case "api.llama.fi", "stablecoins.llama.fi":
		return "defillama"
	case "publicreporting.cftc.gov":
		return "cftc_cot"
	case "home.treasury.gov":
		return "us_treasury"
	case "farside.co.uk":
		return "etf_flows"
	case "mempool.space", "api.blockchain.info":
		return "btc_onchain"
	case "finnhub.io":
		return "finnhub"
	case "cryptopanic.com":
		return "cryptopanic"
	case "api.tradingeconomics.com":
		return "tradingeconomics"
	case "nfs.faireconomy.media":
		return "forexfactory"
	case "api.gateio.ws":
		return "gateio"
	default:
		return host
	}
}

type venueTelemetryEntry struct {
	VenueTelemetry
	latencySamples, latencySumMs int64
}

type venueTelemetryStore struct {
	mu      sync.RWMutex
	now     func() time.Time
	entries map[string]*venueTelemetryEntry
}

func newVenueTelemetryStore(now func() time.Time) *venueTelemetryStore {
	if now == nil {
		now = time.Now
	}
	return &venueTelemetryStore{
		now:     now,
		entries: make(map[string]*venueTelemetryEntry, 24),
	}
}

func (ts *venueTelemetryStore) nowTime() time.Time {
	if ts != nil && ts.now != nil {
		return ts.now().UTC()
	}
	return time.Now().UTC()
}

func (ts *venueTelemetryStore) entry(id string) *venueTelemetryEntry {
	if ts.entries[id] == nil {
		ts.entries[id] = &venueTelemetryEntry{}
	}
	return ts.entries[id]
}

// Count callers once before singleflight. Joined misses are not cache hits.
func (ts *venueTelemetryStore) chart(v string, hit bool) {
	id, _ := RecorderVenue(v, "")
	ts.mu.Lock()
	defer ts.mu.Unlock()
	entry := ts.entry(id)
	entry.ChartReads++
	if hit {
		entry.ChartHits++
	}
}

func (ts *venueTelemetryStore) record(host string, weight, statusCode int, latency time.Duration, reqErr error, rateLimited bool) {
	if ts == nil {
		return
	}
	id := hostToPluginID(host)
	if id == "" {
		return
	}
	now := ts.nowTime()
	day := now.Format("2006-01-02")
	latMs := max(0, latency.Milliseconds())
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ent := ts.entry(id)
	if ent.DayUTC != day {
		ent.DayUTC = day
		ent.RequestsToday, ent.WeightToday, ent.ErrorsToday, ent.RateLimitsToday = 0, 0, 0, 0
		ent.latencySamples, ent.latencySumMs = 0, 0
	}
	ent.RequestsToday++
	ent.WeightToday += int64(weight)
	ent.LastLatencyMs, ent.LastHTTPStatus = latMs, statusCode
	if latMs > 0 {
		ent.latencySamples++
		ent.latencySumMs += latMs
		if ent.latencySamples > 200 {
			ent.latencySumMs = (ent.latencySumMs / ent.latencySamples) * 50
			ent.latencySamples = 50
		}
	}

	if rateLimited || statusCode == 429 {
		ent.RateLimitsToday++
	}
	if reqErr == nil && statusCode >= 200 && statusCode < 300 {
		ent.LastSuccessAt, ent.GeoBlocked, ent.LastError = now.Unix(), false, ""
		return
	}
	ent.ErrorsToday++
	ent.LastErrorAt = now.Unix()
	switch {
	case statusCode == 451:
		ent.LastError = "Region restricted (HTTP 451)"
	case statusCode == 0:
		// Transport errors may include the request URL and provider credentials.
		ent.LastError = "Connection failed"
	case reqErr != nil:
		ent.LastError = trimTelemetryError(reqErr.Error())
	default:
		ent.LastError = "HTTP error"
	}
	ent.GeoBlocked = statusCode == 451 || strings.Contains(ent.LastError, "HTTP 451") || strings.Contains(strings.ToLower(ent.LastError), "restricted location")
}

func trimTelemetryError(msg string) string {
	clean := strings.TrimSpace(msg)
	if len(clean) > 180 {
		return clean[:177] + "..."
	}
	return clean
}

func (ts *venueTelemetryStore) snapshot(cooldowns map[string]int, wsStates map[string]VenueWSState) map[string]VenueTelemetry {
	out := make(map[string]VenueTelemetry, 24)
	if ts == nil {
		return out
	}
	now := ts.nowTime()
	day := now.Format("2006-01-02")

	ts.mu.RLock()
	for id, ent := range ts.entries {
		item := ent.VenueTelemetry
		if item.DayUTC != day {
			item.RequestsToday, item.WeightToday, item.ErrorsToday, item.RateLimitsToday = 0, 0, 0, 0
		} else if ent.latencySamples > 0 {
			item.AvgLatencyMs = ent.latencySumMs / ent.latencySamples
		}
		out[id] = item
	}
	ts.mu.RUnlock()

	for id, cd := range cooldowns {
		if cd <= 0 {
			continue
		}
		item := out[id]
		if cd > item.CooldownSec {
			item.CooldownSec = cd
		}
		out[id] = item
	}
	for id, ws := range wsStates {
		item := out[id]
		item.WSState, item.WSConsumers = ws.State, ws.Consumers
		item.WSSymbols, item.WSReconnects = ws.SymbolCount, ws.Reconnects
		item.WSSockets, item.WSStreams = ws.Sockets, ws.Streams
		out[id] = item
	}
	for id, item := range out {
		item.Venue, item.DayUTC, item.ObservedAtMs = id, day, now.UnixMilli()
		out[id] = item
	}
	return out
}

// GetVenueTelemetry returns live per-venue REST request/error/latency/geo-block
// telemetry combined with active WebSocket stream states.
func (s *Service) GetVenueTelemetry() map[string]VenueTelemetry {
	if s == nil {
		return map[string]VenueTelemetry{}
	}
	cooldowns := map[string]int{}
	if s.client != nil {
		cooldowns = s.client.activeCooldownsByPlugin()
	}
	wsStates := map[string]VenueWSState{}
	if s.hub != nil {
		wsStates = s.hub.VenueWSStates()
	}
	if s.client == nil || s.client.telemetry == nil {
		return newVenueTelemetryStore(s.now).snapshot(cooldowns, wsStates)
	}
	out := s.client.telemetry.snapshot(cooldowns, wsStates)
	s.client.minuteUsage(out)
	return out
}
