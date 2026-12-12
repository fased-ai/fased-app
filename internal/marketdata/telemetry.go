package marketdata

import (
	"strings"
	"sync"
	"time"
)

// VenueWSState captures the live WebSocket runner status for a single venue.
type VenueWSState struct {
	State       string `json:"state"` // connected | idle | disconnected
	SymbolCount int    `json:"symbolCount"`
	AllMids     bool   `json:"allMids,omitempty"`
}

// VenueTelemetry exposes live runtime HTTP fetch and WebSocket health metrics
// for an exchange, DEX, or institutional data plugin.
type VenueTelemetry struct {
	Venue           string `json:"venue"`
	RequestsToday   int64  `json:"requestsToday"`
	ErrorsToday     int64  `json:"errorsToday"`
	RateLimitsToday int64  `json:"rateLimitsToday"`
	GeoBlocked      bool   `json:"geoBlocked,omitempty"`
	LastHTTPStatus  int    `json:"lastHttpStatus,omitempty"`
	AvgLatencyMs    int64  `json:"avgLatencyMs,omitempty"`
	LastLatencyMs   int64  `json:"lastLatencyMs,omitempty"`
	LastSuccessAt   int64  `json:"lastSuccessAt,omitempty"`
	LastErrorAt     int64  `json:"lastErrorAt,omitempty"`
	LastError       string `json:"lastError,omitempty"`
	WSState         string `json:"wsState,omitempty"`
	WSSymbols       int    `json:"wsSymbols,omitempty"`
	CooldownSec     int    `json:"cooldownSec,omitempty"`
	DayUTC          string `json:"dayUtc,omitempty"`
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
	dayUTC          string
	requestsToday   int64
	errorsToday     int64
	rateLimitsToday int64
	geoBlocked      bool
	lastHTTPStatus  int
	latencySamples  int64
	latencySumMs    int64
	lastLatencyMs   int64
	lastSuccessAt   int64
	lastErrorAt     int64
	lastError       string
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

func (ts *venueTelemetryStore) record(host string, statusCode int, latency time.Duration, reqErr error, rateLimited bool) {
	if ts == nil {
		return
	}
	id := hostToPluginID(host)
	if id == "" {
		return
	}
	now := ts.nowTime()
	day := now.Format("2006-01-02")
	latMs := latency.Milliseconds()
	if latMs < 0 {
		latMs = 0
	}

	ts.mu.Lock()
	defer ts.mu.Unlock()
	ent, ok := ts.entries[id]
	if !ok {
		ent = &venueTelemetryEntry{dayUTC: day}
		ts.entries[id] = ent
	} else if ent.dayUTC != day {
		ent.dayUTC = day
		ent.requestsToday = 0
		ent.errorsToday = 0
		ent.rateLimitsToday = 0
		ent.latencySamples = 0
		ent.latencySumMs = 0
		ent.geoBlocked = false
	}

	ent.requestsToday++
	ent.lastLatencyMs = latMs
	if statusCode > 0 {
		ent.lastHTTPStatus = statusCode
	}
	if latMs > 0 {
		ent.latencySamples++
		ent.latencySumMs += latMs
		if ent.latencySamples > 200 {
			ent.latencySumMs = (ent.latencySumMs / ent.latencySamples) * 50
			ent.latencySamples = 50
		}
	}

	if rateLimited || statusCode == 429 {
		ent.rateLimitsToday++
		ent.errorsToday++
		ent.lastErrorAt = now.Unix()
		if reqErr != nil {
			ent.lastError = trimTelemetryError(reqErr.Error())
		} else {
			ent.lastError = "HTTP 429 rate limited"
		}
		return
	}
	if statusCode == 451 {
		ent.geoBlocked = true
		ent.errorsToday++
		ent.lastErrorAt = now.Unix()
		ent.lastError = "Region restricted (HTTP 451)"
		return
	}
	if reqErr != nil || (statusCode >= 400 && statusCode != 0) {
		ent.errorsToday++
		ent.lastErrorAt = now.Unix()
		if reqErr != nil {
			errMsg := trimTelemetryError(reqErr.Error())
			ent.lastError = errMsg
			if strings.Contains(errMsg, "HTTP 451") || strings.Contains(strings.ToLower(errMsg), "restricted location") {
				ent.geoBlocked = true
			}
		} else {
			ent.lastError = "HTTP error"
		}
		return
	}
	ent.lastSuccessAt = now.Unix()
	if statusCode >= 200 && statusCode < 300 {
		ent.geoBlocked = false
		ent.lastError = ""
	}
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
		item := VenueTelemetry{
			Venue:          id,
			DayUTC:         day,
			LastHTTPStatus: ent.lastHTTPStatus,
			LastLatencyMs:  ent.lastLatencyMs,
			LastSuccessAt:  ent.lastSuccessAt,
			LastErrorAt:    ent.lastErrorAt,
			LastError:      ent.lastError,
			GeoBlocked:     ent.geoBlocked,
		}
		if ent.dayUTC == day {
			item.RequestsToday = ent.requestsToday
			item.ErrorsToday = ent.errorsToday
			item.RateLimitsToday = ent.rateLimitsToday
			if ent.latencySamples > 0 {
				item.AvgLatencyMs = ent.latencySumMs / ent.latencySamples
			}
		}
		out[id] = item
	}
	ts.mu.RUnlock()

	for id, cd := range cooldowns {
		if cd <= 0 {
			continue
		}
		item := out[id]
		item.Venue = id
		item.DayUTC = day
		if cd > item.CooldownSec {
			item.CooldownSec = cd
		}
		out[id] = item
	}
	for id, ws := range wsStates {
		item := out[id]
		item.Venue = id
		item.DayUTC = day
		item.WSState = ws.State
		item.WSSymbols = ws.SymbolCount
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
		out := make(map[string]VenueTelemetry, len(wsStates))
		day := s.now().UTC().Format("2006-01-02")
		for id, ws := range wsStates {
			out[id] = VenueTelemetry{
				Venue:     id,
				DayUTC:    day,
				WSState:   ws.State,
				WSSymbols: ws.SymbolCount,
			}
		}
		return out
	}
	return s.client.telemetry.snapshot(cooldowns, wsStates)
}
