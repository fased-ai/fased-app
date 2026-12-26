package dataplugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

type MarketFeeds interface {
	GetVenueTelemetry() map[string]marketdata.VenueTelemetry
	RecheckRecorderSources()
	Publish(marketdata.Event)
}
type IntelSources interface {
	SaveSource(context.Context, worldintel.SourceInput) (worldintel.SourceConfig, error)
	DeleteSource(context.Context, string) (bool, error)
}

// Catalog is the single writer for data connections. Each update starts
// from a private copy, and only durable changes become visible to readers.
type Catalog struct {
	projectMu    sync.Mutex
	usageEpoch   atomic.Uint64
	LowCredits   func(context.Context, HeliusProjectUsageReport, string)
	mu           sync.Mutex
	cached       *Document
	probes       map[string]*Record
	Dir          string
	Now          func() time.Time
	ReadPrivate  func(string) ([]byte, error)
	WritePrivate func(string, any) error
	Seal         func(string, string, string) (*providersecrets.SealedValue, error)
	Unseal       Unsealer
	OpenReader   func() (Unsealer, func(), error)
	LoadedMarket func() MarketFeeds
	LoadedIntel  func() IntelSources
	OpenIntel    func() (IntelSources, error)
	Transport    func(bool) http.RoundTripper
	Fixture      func() bool
	ValidName    func(string) bool
}

const (
	PluginCatExchanges   = "exchanges"
	PluginCatNews        = "news"
	PluginCatPredictions = "predictions"
	PluginCatRPCs        = "rpcs"
)

type sealedPluginSecret = providersecrets.SealedValue

type Record struct {
	ID              string              `json:"id"`
	Name            string              `json:"name"`
	Category        string              `json:"category"`
	Kind            string              `json:"kind,omitempty"`
	Region          string              `json:"region,omitempty"`
	Cluster         string              `json:"cluster,omitempty"`
	Endpoint        string              `json:"endpoint,omitempty"`
	Enabled         bool                `json:"enabled"`
	DataFeedEnabled bool                `json:"dataFeedEnabled"`
	TradingEnabled  bool                `json:"tradingEnabled"`
	UserDisabled    bool                `json:"userDisabled,omitempty"`
	SupportsFeed    bool                `json:"supportsFeed"`
	SupportsTrading bool                `json:"supportsTrading"`
	DefaultChart    bool                `json:"defaultChart,omitempty"`
	BuiltIn         bool                `json:"builtIn"`
	Custom          bool                `json:"custom,omitempty"`
	AllowLocalhost  bool                `json:"allowLocalhost,omitempty"`
	SealedAPIKey    *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	SealedAPISecret *sealedPluginSecret `json:"sealedApiSecret,omitempty"`
	LastCheckedAt   int64               `json:"lastCheckedAt,omitempty"`
	LastStatus      string              `json:"lastStatus,omitempty"`
	LastLatencyMs   int64               `json:"lastLatencyMs,omitempty"`
	LastError       string              `json:"lastError,omitempty"`
}

type Document struct {
	// Retain retired built-ins on disk only, including sealed settings.
	inactive []Record
	Version  int      `json:"version"`
	Plugins  []Record `json:"plugins"`
}

// DataPluginView is the safe HTTP-facing representation of a pluggable data/feed/RPC source.
// Raw API keys and secrets are never serialized into JSON responses.
type DataPluginView struct {
	ID              string                     `json:"id"`
	Name            string                     `json:"name"`
	Category        string                     `json:"category"`
	Kind            string                     `json:"kind,omitempty"`
	Region          string                     `json:"region,omitempty"`
	Cluster         string                     `json:"cluster,omitempty"`
	Endpoint        string                     `json:"endpoint,omitempty"`
	Enabled         bool                       `json:"enabled"`
	DataFeedEnabled bool                       `json:"dataFeedEnabled"`
	TradingEnabled  bool                       `json:"tradingEnabled"`
	UserDisabled    bool                       `json:"userDisabled,omitempty"`
	SupportsFeed    bool                       `json:"supportsFeed"`
	SupportsTrading bool                       `json:"supportsTrading"`
	DefaultChart    bool                       `json:"defaultChart,omitempty"`
	BuiltIn         bool                       `json:"builtIn"`
	Custom          bool                       `json:"custom,omitempty"`
	AllowLocalhost  bool                       `json:"allowLocalhost,omitempty"`
	HasAPIKey       bool                       `json:"hasApiKey"`
	HasAPISecret    bool                       `json:"hasApiSecret"`
	MaskedAPIKey    string                     `json:"maskedApiKey,omitempty"`
	LastCheckedAt   int64                      `json:"lastCheckedAt,omitempty"`
	LastStatus      string                     `json:"lastStatus,omitempty"`
	LastLatencyMs   int64                      `json:"lastLatencyMs,omitempty"`
	LastError       string                     `json:"lastError,omitempty"`
	Telemetry       *marketdata.VenueTelemetry `json:"telemetry,omitempty"`
}

type DataPluginsSummary struct {
	ActiveTotal       int `json:"activeTotal"`
	ActiveExchanges   int `json:"activeExchanges"`
	ActiveNews        int `json:"activeNews"`
	ActivePredictions int `json:"activePredictions"`
	ActiveRPCs        int `json:"activeRpcs"`
}

type DataPluginsResponse struct {
	Plugins []DataPluginView   `json:"plugins"`
	Summary DataPluginsSummary `json:"summary"`
}

type DataPluginPatch struct {
	Enabled         *bool   `json:"enabled,omitempty"`
	DataFeedEnabled *bool   `json:"dataFeedEnabled,omitempty"`
	TradingEnabled  *bool   `json:"tradingEnabled,omitempty"`
	DefaultChart    *bool   `json:"defaultChart,omitempty"`
	Endpoint        *string `json:"endpoint,omitempty"`
	APIKey          *string `json:"apiKey,omitempty"`
	APISecret       *string `json:"apiSecret,omitempty"`
	AllowLocalhost  *bool   `json:"allowLocalhost,omitempty"`
}

type CustomDataPluginInput struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Category       string `json:"category"`
	Kind           string `json:"kind"`
	Region         string `json:"region"`
	Cluster        string `json:"cluster"`
	Endpoint       string `json:"endpoint"`
	Enabled        *bool  `json:"enabled,omitempty"`
	AllowLocalhost bool   `json:"allowLocalhost"`
	APIKey         string `json:"apiKey,omitempty"`
	APISecret      string `json:"apiSecret,omitempty"`
}

func defaultDataPluginsCatalog() []Record {
	out := []Record{
		{ID: "hyperliquid", Name: "Hyperliquid", Category: PluginCatExchanges, Endpoint: "https://api.hyperliquid.xyz", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "binance", Name: "Binance", Category: PluginCatExchanges, Endpoint: "https://data-api.binance.vision", SupportsFeed: true, SupportsTrading: false, BuiltIn: true},
		{ID: "bybit", Name: "Bybit", Category: PluginCatExchanges, Endpoint: "https://api.bybit.com", SupportsFeed: true, SupportsTrading: false, BuiltIn: true},
		{ID: "okx", Name: "OKX", Category: PluginCatExchanges, Endpoint: "https://www.okx.com", SupportsFeed: true, SupportsTrading: false, BuiltIn: true},
		{ID: "kraken", Name: "Kraken", Category: PluginCatExchanges, Endpoint: "https://api.kraken.com", SupportsFeed: true, SupportsTrading: false, BuiltIn: true},
		{ID: "coinbase", Name: "Coinbase", Category: PluginCatExchanges, Endpoint: "https://api.exchange.coinbase.com", SupportsFeed: true, SupportsTrading: false, BuiltIn: true},
		{ID: "deribit", Name: "Deribit", Category: PluginCatExchanges, Endpoint: "https://www.deribit.com", SupportsFeed: true, SupportsTrading: false, BuiltIn: true},
		{ID: "solana", Name: "Solana DEX (Jupiter / Gecko)", Category: PluginCatExchanges, Endpoint: "https://api.geckoterminal.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "birdeye", Name: "Birdeye Solana OHLCV", Category: PluginCatExchanges, Kind: "solana_ohlcv", Endpoint: "https://public-api.birdeye.so", SupportsFeed: true, BuiltIn: true},
		{ID: "coingecko_pro", Name: "CoinGecko Pro On-Chain", Category: PluginCatExchanges, Kind: "solana_ohlcv", Endpoint: "https://pro-api.coingecko.com", SupportsFeed: true, BuiltIn: true},
		{ID: "mobula", Name: "Mobula Solana Data", Category: PluginCatExchanges, Kind: "solana_ohlcv", Endpoint: "https://api.mobula.io", SupportsFeed: true, BuiltIn: true},
		{ID: "rugcheck", Name: "RugCheck Solana Audit", Category: PluginCatExchanges, Kind: "solana_security", Endpoint: "https://api.rugcheck.xyz", SupportsFeed: true, BuiltIn: true},
		{ID: "goplus", Name: "GoPlus Token Security", Category: PluginCatExchanges, Kind: "solana_security", Endpoint: "https://api.gopluslabs.io", SupportsFeed: true, BuiltIn: true},
		{ID: "finnhub", Name: "Finnhub Macro & News", Category: PluginCatNews, Kind: "macro_news", Endpoint: "https://finnhub.io", SupportsFeed: true, BuiltIn: true},
		{ID: "tradingeconomics", Name: "TradingEconomics Calendar", Category: PluginCatNews, Kind: "macro_calendar", Endpoint: "https://api.tradingeconomics.com", SupportsFeed: true, BuiltIn: true},
		{ID: "cryptopanic", Name: "CryptoPanic Feed", Category: PluginCatNews, Kind: "macro_news", Endpoint: "https://cryptopanic.com", SupportsFeed: true, BuiltIn: true},
		{ID: "marketaux", Name: "Marketaux Global News", Category: PluginCatNews, Kind: "macro_news", Endpoint: "https://api.marketaux.com", SupportsFeed: true, BuiltIn: true},
		{ID: "fmp", Name: "Financial Modeling Prep", Category: PluginCatNews, Kind: "macro_news", Endpoint: "https://financialmodelingprep.com", SupportsFeed: true, BuiltIn: true},
		{ID: "twelvedata", Name: "Twelve Data Markets", Category: PluginCatNews, Kind: "macro_news", Endpoint: "https://api.twelvedata.com", SupportsFeed: true, BuiltIn: true},
		{ID: "massive", Name: "Massive (Polygon.io)", Category: PluginCatNews, Kind: "macro_news", Endpoint: "https://api.massive.com", SupportsFeed: true, BuiltIn: true},
		{ID: "alpaca", Name: "Alpaca Markets", Category: PluginCatExchanges, Endpoint: "https://data.alpaca.markets", SupportsFeed: true, SupportsTrading: false, BuiltIn: true},
		{ID: "fred", Name: "FRED Macro Series", Category: PluginCatExchanges, Endpoint: "https://fred.stlouisfed.org", SupportsFeed: true, BuiltIn: true},
		{ID: "sec_edgar", Name: "SEC EDGAR Filings", Category: PluginCatExchanges, Endpoint: "https://data.sec.gov", SupportsFeed: true, BuiltIn: true},
		{ID: "lighter", Name: "Lighter", Category: PluginCatExchanges, Endpoint: "https://mainnet.zklighter.elliot.ai", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "yahoo", Name: "Global Cash Indices (SPX / NDQ / DJI / VIX / DXY)", Category: PluginCatExchanges, Endpoint: "https://query1.finance.yahoo.com", SupportsFeed: true, BuiltIn: true},
		{ID: "geckoterminal_dex", Name: "GeckoTerminal Multi-Chain DEX", Category: PluginCatExchanges, Kind: "multichain_dex", Endpoint: "https://api.geckoterminal.com", SupportsFeed: true, BuiltIn: true},
		{ID: "defillama", Name: "DeFiLlama Liquidity & DEX Flows", Category: PluginCatExchanges, Kind: "onchain_data", Endpoint: "https://api.llama.fi", SupportsFeed: true, BuiltIn: true},
		{ID: "btc_onchain", Name: "Bitcoin On-Chain (Mempool / Blockchain)", Category: PluginCatExchanges, Kind: "onchain_data", Endpoint: "https://mempool.space", SupportsFeed: true, BuiltIn: true},
		{ID: "cftc_cot", Name: "CFTC COT Positioning", Category: PluginCatNews, Kind: "macro_institutional", Endpoint: "https://publicreporting.cftc.gov", SupportsFeed: true, BuiltIn: true},
		{ID: "us_treasury", Name: "U.S. Treasury Yield Curve", Category: PluginCatNews, Kind: "macro_institutional", Endpoint: "https://home.treasury.gov", SupportsFeed: true, BuiltIn: true},
		{ID: "etf_flows", Name: "BTC & ETH Spot ETF Flows", Category: PluginCatNews, Kind: "macro_institutional", Endpoint: "https://farside.co.uk", SupportsFeed: true, BuiltIn: true},
		{ID: "custom", Name: "Custom CSV / Webhook Feeds", Category: PluginCatExchanges, SupportsFeed: true, BuiltIn: true},
		// Chain RPC Providers (all disabled until explicitly configured/activated by user)
		{ID: "solana-mainnet", Name: "Solana Mainnet RPC", Category: PluginCatRPCs, Kind: "solana", Cluster: "mainnet-beta", Endpoint: "https://api.mainnet-beta.solana.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "solana-devnet", Name: "Solana Devnet RPC", Category: PluginCatRPCs, Kind: "solana", Cluster: "devnet", Endpoint: "https://api.devnet.solana.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "evm-mainnet", Name: "Ethereum Mainnet RPC", Category: PluginCatRPCs, Kind: "evm", Cluster: "ethereum", Endpoint: "https://eth.llamarpc.com", SupportsFeed: true, BuiltIn: true},
	}

	for _, src := range worldintel.DefaultSources() {
		cat := PluginCatNews
		supportsTrading := false
		if src.Kind == worldintel.KindPolymarket {
			cat = PluginCatPredictions
			supportsTrading = true
		}
		out = append(out, Record{
			ID:              src.ID,
			Name:            src.Name,
			Category:        cat,
			Kind:            src.Kind,
			Region:          src.Region,
			Endpoint:        src.Endpoint,
			Enabled:         false,
			DataFeedEnabled: false,
			TradingEnabled:  false,
			SupportsFeed:    true,
			SupportsTrading: supportsTrading,
			BuiltIn:         true,
			AllowLocalhost:  src.AllowLocalhost,
		})
	}
	return out
}

func MaskPluginSecret(v string) string {
	trimmed := strings.TrimSpace(v)
	if len(trimmed) <= 4 {
		if trimmed == "" {
			return ""
		}
		return "****"
	}
	return "****" + trimmed[len(trimmed)-4:]
}

func ValidPluginID(part string) bool {
	return part != "" && part != "." && part != ".." && strings.TrimSpace(part) == part && !strings.ContainsAny(part, "/\\")
}

func retiredPluginID(id string) bool {
	return id == "worldmonitor-local" || id == "kalshi-open"
}

func (d *Document) activeIndex(id string) int {
	for i := range d.Plugins {
		if d.Plugins[i].ID == id {
			return i
		}
	}
	return -1
}

func mergePluginDefaults(doc *Document) {
	if doc.Version <= 0 {
		doc.Version = 1
	}
	byID := make(map[string]Record, len(doc.Plugins))
	for _, p := range doc.Plugins {
		byID[p.ID] = p
	}
	defaults := defaultDataPluginsCatalog()
	merged := make([]Record, 0, len(defaults)+len(doc.Plugins))
	seen := make(map[string]bool, len(defaults))
	for _, def := range defaults {
		seen[def.ID] = true
		if cur, ok := byID[def.ID]; ok {
			cur.Name = def.Name
			cur.Category = def.Category
			cur.Kind = def.Kind
			if cur.Region == "" {
				cur.Region = def.Region
			}
			if cur.Cluster == "" {
				cur.Cluster = def.Cluster
			}
			cur.SupportsFeed = def.SupportsFeed
			cur.SupportsTrading = def.SupportsTrading
			if !cur.SupportsTrading {
				cur.TradingEnabled = false
			}
			cur.BuiltIn = true
			if cur.Endpoint == "" {
				cur.Endpoint = def.Endpoint
			}
			merged = append(merged, cur)
		} else {
			merged = append(merged, def)
		}
	}
	for _, p := range doc.Plugins {
		if !seen[p.ID] {
			if p.BuiltIn || retiredPluginID(p.ID) {
				doc.inactive = append(doc.inactive, p)
				continue
			}
			p.SupportsTrading = false
			p.TradingEnabled = false
			merged = append(merged, p)
		}
	}
	doc.Plugins = merged
}

func (s *Catalog) DataPluginsPath() string {
	return filepath.Join(s.Dir, "data-plugins.json")
}

func (s *Catalog) editLocked() (*Document, error) {
	d, err := s.loadDataPluginsLocked()
	if err != nil {
		return nil, err
	}
	next := *d
	next.Plugins = slices.Clone(d.Plugins)
	return &next, nil
}

func (s *Catalog) loadDataPluginsLocked() (*Document, error) {
	if s.cached != nil {
		return s.cached, nil
	}
	doc, err := s.readDataPluginsLocked(true)
	if err == nil {
		s.cached = doc
	}
	return doc, err
}

// Account reads never persist catalog upgrades or populate the editor cache.
func (s *Catalog) readDataPluginsLocked(upgrade bool) (*Document, error) {
	if s.cached != nil {
		return s.cached, nil
	}
	doc := &Document{Version: 1}
	raw, err := s.ReadPrivate(s.DataPluginsPath())
	hadFile := err == nil && len(raw) > 0
	if hadFile {
		if jErr := json.Unmarshal(raw, doc); jErr != nil {
			return nil, errors.New("corrupt data-plugins state")
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	beforeCount := len(doc.Plugins)
	hadLegacyText := hadFile && (strings.Contains(string(raw), "worldmonitor-local") || strings.Contains(string(raw), "(BYOK)"))
	mergePluginDefaults(doc)
	if upgrade && hadFile && (hadLegacyText || len(doc.Plugins)+len(doc.inactive) != beforeCount) {
		_ = s.writeDataPluginsLocked(doc)
	}
	return doc, nil
}

func (s *Catalog) writeDataPluginsLocked(doc *Document) error {
	disk := *doc
	disk.Plugins = append(doc.Plugins[:len(doc.Plugins):len(doc.Plugins)], doc.inactive...)
	return s.WritePrivate(s.DataPluginsPath(), &disk)
}

func (s *Catalog) saveDataPluginsLocked(doc *Document) error {
	if err := s.writeDataPluginsLocked(doc); err != nil {
		return err
	}
	// Invalidate even if a later edit restores the same values or reuses the ID.
	for id, tested := range s.probes {
		if i := doc.activeIndex(id); i < 0 || !tested.sameProbeTarget(doc.Plugins[i]) {
			delete(s.probes, id)
		}
	}
	s.cached = doc
	return nil
}

func toDataPluginView(rec Record) DataPluginView {
	status := rec.LastStatus
	if !rec.Enabled {
		status = "disabled"
	}
	masked := ""
	if rec.SealedAPIKey != nil {
		masked = rec.SealedAPIKey.Masked
	}
	return DataPluginView{
		ID:              rec.ID,
		Name:            rec.Name,
		Category:        rec.Category,
		Kind:            rec.Kind,
		Region:          rec.Region,
		Cluster:         rec.Cluster,
		Endpoint:        RedactedPluginEndpoint(rec.Endpoint),
		Enabled:         rec.Enabled,
		DataFeedEnabled: rec.DataFeedEnabled,
		TradingEnabled:  rec.TradingEnabled,
		UserDisabled:    rec.UserDisabled,
		SupportsFeed:    rec.SupportsFeed,
		SupportsTrading: rec.SupportsTrading,
		DefaultChart:    rec.DefaultChart,
		BuiltIn:         rec.BuiltIn,
		Custom:          rec.Custom,
		AllowLocalhost:  rec.AllowLocalhost,
		HasAPIKey:       rec.SealedAPIKey != nil && len(rec.SealedAPIKey.Ciphertext) > 0,
		HasAPISecret:    rec.SealedAPISecret != nil && len(rec.SealedAPISecret.Ciphertext) > 0,
		MaskedAPIKey:    masked,
		LastCheckedAt:   rec.LastCheckedAt,
		LastStatus:      status,
		LastLatencyMs:   rec.LastLatencyMs,
		LastError:       rec.LastError,
	}
}

func RedactedPluginEndpoint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	changed := false
	// Redact path-embedded RPC API keys (/v2/<key>, /v3/<key>, QuickNode /<hex-token>/).
	if u.Path != "" && u.Path != "/" {
		segs := strings.Split(u.Path, "/")
		for i, seg := range segs {
			if seg == "" {
				continue
			}
			prev := ""
			if i > 0 {
				prev = strings.ToLower(segs[i-1])
			}
			if (prev == "v2" || prev == "v3" || prev == "apikey" || prev == "token") && len(seg) >= 16 {
				segs[i] = "REDACTED"
				changed = true
				continue
			}
			if len(seg) >= 32 && isTokenLikePathSegment(seg) {
				segs[i] = "REDACTED"
				changed = true
			}
		}
		if changed {
			u.Path = strings.Join(segs, "/")
		}
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			lk := strings.ToLower(strings.TrimSpace(k))
			if strings.Contains(lk, "key") || strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "auth") || strings.Contains(lk, "pass") {
				q.Set(k, "REDACTED")
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	if !changed {
		return trimmed
	}
	return u.String()
}

func extractAndStripEndpointSecret(raw string) (cleanURL string, extractedKey string, hasRedacted bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed, "", false
	}
	changed := false
	if IsTrustedHeliusHost(u) && u.RawQuery != "" {
		q := u.Query()
		for k, vals := range q {
			lk := strings.ToLower(strings.TrimSpace(k))
			if lk == "api-key" || lk == "apikey" {
				if len(vals) > 0 {
					v := strings.TrimSpace(vals[0])
					if strings.EqualFold(v, "REDACTED") {
						hasRedacted = true
					} else if v != "" && extractedKey == "" {
						extractedKey = v
					}
				}
				q.Del(k)
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	} else if u.RawQuery != "" {
		q := u.Query()
		for k, vals := range q {
			lk := strings.ToLower(strings.TrimSpace(k))
			if strings.Contains(lk, "key") || strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "auth") || strings.Contains(lk, "pass") {
				for _, v := range vals {
					if strings.EqualFold(strings.TrimSpace(v), "REDACTED") {
						hasRedacted = true
					}
				}
			}
		}
	}
	if IsTrustedAlchemyHost(u) && u.Path != "" && u.Path != "/" {
		segs := strings.Split(u.Path, "/")
		for i := 1; i < len(segs); i++ {
			prev := strings.ToLower(segs[i-1])
			seg := strings.TrimSpace(segs[i])
			if (prev == "v2" || prev == "v3") && seg != "" {
				if strings.EqualFold(seg, "REDACTED") {
					hasRedacted = true
					segs = segs[:i-1]
					changed = true
					break
				}
				if len(seg) >= 16 {
					if extractedKey == "" {
						extractedKey = seg
					}
					segs = segs[:i-1]
					changed = true
					break
				}
			}
		}
		if changed {
			u.Path = strings.Join(segs, "/")
		}
	} else if strings.Contains(u.Path, "/REDACTED") {
		hasRedacted = true
	}
	if !changed {
		return trimmed, extractedKey, hasRedacted
	}
	return u.String(), extractedKey, hasRedacted
}

func isTokenLikePathSegment(seg string) bool {
	hasDigit := false
	hasAlpha := false
	for _, r := range seg {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			hasAlpha = true
		case r == '-' || r == '_':
		default:
			return false
		}
	}
	return hasDigit && hasAlpha
}

func buildPluginsResponse(doc *Document) DataPluginsResponse {
	views := make([]DataPluginView, 0, len(doc.Plugins))
	var summary DataPluginsSummary
	for _, p := range doc.Plugins {
		views = append(views, toDataPluginView(p))
		if !p.Enabled {
			continue
		}
		summary.ActiveTotal++
		switch p.Category {
		case PluginCatExchanges:
			summary.ActiveExchanges++
		case PluginCatNews:
			summary.ActiveNews++
		case PluginCatPredictions:
			summary.ActivePredictions++
		case PluginCatRPCs:
			summary.ActiveRPCs++
		}
	}
	return DataPluginsResponse{Plugins: views, Summary: summary}
}

// ValidationError carries a fixed, client-facing description of invalid input.
type ValidationError string

func (e ValidationError) Error() string { return string(e) }

func validatePluginEndpointURL(raw string, allowLocalhost bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", ValidationError("valid endpoint URL required")
	}
	if u.User != nil {
		return "", ValidationError("embedded URL credentials are not allowed; use the API key field")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	isLocal := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if isLocal {
		if !allowLocalhost {
			return "", ValidationError("localhost endpoints require AllowLocalhost opt-in")
		}
		if scheme != "http" && scheme != "https" {
			return "", ValidationError("endpoint must use http or https")
		}
		return u.String(), nil
	}
	if scheme != "https" {
		return "", ValidationError("remote endpoints must use https")
	}
	if ip, err := netip.ParseAddr(host); err == nil && !netguard.IsPublicUnicastIP(ip) {
		return "", ValidationError("private or non-public IP endpoints are blocked")
	}
	return u.String(), nil
}

func (s *Catalog) ListDataPlugins() (DataPluginsResponse, error) {
	if s == nil {
		return DataPluginsResponse{}, errors.New("workspace store unavailable")
	}
	s.mu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.mu.Unlock()
		return DataPluginsResponse{}, err
	}
	res := buildPluginsResponse(doc)
	s.mu.Unlock()
	md := s.LoadedMarket()
	if md != nil {
		telem := md.GetVenueTelemetry()
		for i := range res.Plugins {
			if t, ok := telem[res.Plugins[i].ID]; ok {
				tCopy := t
				res.Plugins[i].Telemetry = &tCopy
			}
		}
	}
	return res, nil
}

func (s *Catalog) UpdateDataPlugin(ctx context.Context, id string, patch DataPluginPatch) (DataPluginView, error) {
	if s == nil {
		return DataPluginView{}, errors.New("workspace store unavailable")
	}
	s.mu.Lock()
	doc, err := s.editLocked()
	if err != nil {
		s.mu.Unlock()
		return DataPluginView{}, err
	}
	idx := doc.activeIndex(strings.TrimSpace(id))
	if idx < 0 {
		s.mu.Unlock()
		return DataPluginView{}, os.ErrNotExist
	}
	rec := doc.Plugins[idx]
	if rec.Category == PluginCatExchanges && patch.APISecret != nil && strings.TrimSpace(*patch.APISecret) != "" {
		s.mu.Unlock()
		return DataPluginView{}, ValidationError("data connections cannot store exchange signing secrets")
	}
	if patch.AllowLocalhost != nil {
		rec.AllowLocalhost = *patch.AllowLocalhost
		if !rec.AllowLocalhost && rec.Endpoint != "" && patch.Endpoint == nil {
			if _, err := validatePluginEndpointURL(rec.Endpoint, false); err != nil {
				s.mu.Unlock()
				return DataPluginView{}, err
			}
		}
	}
	if patch.Endpoint != nil {
		rawEP := strings.TrimSpace(*patch.Endpoint)
		if rawEP != "" && rec.Endpoint != "" && rawEP == RedactedPluginEndpoint(rec.Endpoint) {
			// Re-saving an already-redacted UI view must not overwrite stored credentials with REDACTED.
		} else {
			validated, err := validatePluginEndpointURL(rawEP, rec.AllowLocalhost)
			if err != nil {
				s.mu.Unlock()
				return DataPluginView{}, err
			}
			cleanEP, extKey, hasRedacted := extractAndStripEndpointSecret(validated)
			rec.Endpoint = cleanEP
			if patch.APIKey == nil && !hasRedacted && extKey != "" {
				patch.APIKey = &extKey
			}
		}
	}
	if patch.Enabled != nil {
		rec.Enabled = *patch.Enabled
		rec.UserDisabled = !*patch.Enabled
		if *patch.Enabled && rec.SupportsFeed && patch.DataFeedEnabled == nil {
			rec.DataFeedEnabled = true
		}
		if !*patch.Enabled {
			rec.DataFeedEnabled = false
			rec.TradingEnabled = false
		}
	}
	if patch.DataFeedEnabled != nil {
		if *patch.DataFeedEnabled && !rec.SupportsFeed {
			s.mu.Unlock()
			return DataPluginView{}, ValidationError("plugin does not support market data feed")
		}
		rec.DataFeedEnabled = *patch.DataFeedEnabled
		if *patch.DataFeedEnabled {
			rec.Enabled = true
			rec.UserDisabled = false
		} else if !rec.Enabled || rec.Category == PluginCatExchanges {
			rec.UserDisabled = true
		}
	}
	if patch.TradingEnabled != nil {
		if *patch.TradingEnabled && !rec.SupportsTrading {
			s.mu.Unlock()
			return DataPluginView{}, ValidationError("plugin does not support trading execution")
		}
		rec.TradingEnabled = *patch.TradingEnabled
		if *patch.TradingEnabled {
			rec.Enabled = true
		}
	}
	if patch.DefaultChart != nil {
		if *patch.DefaultChart {
			for i := range doc.Plugins {
				if doc.Plugins[i].Category == PluginCatExchanges {
					doc.Plugins[i].DefaultChart = false
				}
			}
		}
		rec.DefaultChart = *patch.DefaultChart
	}
	if patch.APIKey != nil {
		if strings.TrimSpace(*patch.APIKey) == "" {
			rec.SealedAPIKey = nil
		} else {
			sealed, sErr := s.Seal(rec.ID, "apiKey", *patch.APIKey)
			if sErr != nil {
				s.mu.Unlock()
				return DataPluginView{}, sErr
			}
			rec.SealedAPIKey = sealed
		}
	}
	if patch.APISecret != nil {
		if strings.TrimSpace(*patch.APISecret) == "" {
			rec.SealedAPISecret = nil
		} else {
			sealed, sErr := s.Seal(rec.ID, "apiSecret", *patch.APISecret)
			if sErr != nil {
				s.mu.Unlock()
				return DataPluginView{}, sErr
			}
			rec.SealedAPISecret = sealed
		}
	}
	if !rec.sameProbeTarget(doc.Plugins[idx]) {
		rec.clearProbeHealth()
	}
	doc.Plugins[idx] = rec
	if err := s.saveDataPluginsLocked(doc); err != nil {
		s.mu.Unlock()
		return DataPluginView{}, err
	}
	s.mu.Unlock()

	if rec.Category == PluginCatExchanges && (!rec.Enabled || !rec.DataFeedEnabled) {
		if md := s.LoadedMarket(); md != nil {
			md.RecheckRecorderSources()
		}
	}
	s.syncPluginToWorldIntel(ctx, rec)
	return toDataPluginView(rec), nil
}

func (s *Catalog) AddCustomDataPlugin(ctx context.Context, in CustomDataPluginInput) (DataPluginView, error) {
	if s == nil {
		return DataPluginView{}, errors.New("workspace store unavailable")
	}
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	if cat == PluginCatExchanges && strings.TrimSpace(in.APISecret) != "" {
		return DataPluginView{}, ValidationError("data connections cannot store exchange signing secrets")
	}
	if cat != PluginCatExchanges && cat != PluginCatNews && cat != PluginCatPredictions && cat != PluginCatRPCs {
		return DataPluginView{}, ValidationError("invalid category (exchanges, news, predictions, or rpcs)")
	}
	name := strings.TrimSpace(in.Name)
	if !s.ValidName(name) {
		return DataPluginView{}, ValidationError("valid plugin name required")
	}
	validatedURL, err := validatePluginEndpointURL(in.Endpoint, in.AllowLocalhost)
	if err != nil {
		return DataPluginView{}, err
	}
	if validatedURL == "" {
		return DataPluginView{}, ValidationError("endpoint URL is required")
	}
	cleanURL, extractedKey, _ := extractAndStripEndpointSecret(validatedURL)
	id := strings.TrimSpace(in.ID)
	if id == "" {
		sum := sha256.Sum256([]byte(cat + ":" + name + ":" + cleanURL + ":" + s.Now().String()))
		id = "custom-" + hex.EncodeToString(sum[:6])
	} else if !ValidPluginID(id) {
		return DataPluginView{}, ValidationError("invalid plugin id")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		if cat == PluginCatNews {
			kind = worldintel.KindRSS
		} else if cat == PluginCatRPCs {
			kind = "solana"
		}
	}
	region := strings.TrimSpace(in.Region)
	if region == "" && cat == PluginCatNews {
		region = worldintel.RegionGlobal
	}
	rec := Record{
		ID:              id,
		Name:            name,
		Category:        cat,
		Kind:            kind,
		Region:          region,
		Cluster:         strings.TrimSpace(in.Cluster),
		Endpoint:        cleanURL,
		Enabled:         enabled,
		DataFeedEnabled: enabled,
		SupportsFeed:    true,
		SupportsTrading: false,
		BuiltIn:         false,
		Custom:          true,
		AllowLocalhost:  in.AllowLocalhost,
	}
	effectiveAPIKey := strings.TrimSpace(in.APIKey)
	if effectiveAPIKey == "" {
		effectiveAPIKey = extractedKey
	}
	if effectiveAPIKey != "" {
		sealed, sErr := s.Seal(rec.ID, "apiKey", effectiveAPIKey)
		if sErr != nil {
			return DataPluginView{}, sErr
		}
		rec.SealedAPIKey = sealed
	}
	if strings.TrimSpace(in.APISecret) != "" {
		sealed, sErr := s.Seal(rec.ID, "apiSecret", in.APISecret)
		if sErr != nil {
			return DataPluginView{}, sErr
		}
		rec.SealedAPISecret = sealed
	}

	s.mu.Lock()
	doc, err := s.editLocked()
	if err != nil {
		s.mu.Unlock()
		return DataPluginView{}, err
	}
	if retiredPluginID(id) || doc.activeIndex(id) >= 0 || slices.ContainsFunc(doc.inactive, func(p Record) bool { return p.ID == id }) {
		s.mu.Unlock()
		return DataPluginView{}, ValidationError("plugin id already exists")
	}
	doc.Plugins = append(doc.Plugins, rec)
	if err := s.saveDataPluginsLocked(doc); err != nil {
		s.mu.Unlock()
		return DataPluginView{}, err
	}
	s.mu.Unlock()

	s.syncPluginToWorldIntel(ctx, rec)
	return toDataPluginView(rec), nil
}

func (s *Catalog) DeleteCustomDataPlugin(ctx context.Context, id string) (bool, error) {
	if s == nil {
		return false, errors.New("workspace store unavailable")
	}
	s.mu.Lock()
	doc, err := s.editLocked()
	if err != nil {
		s.mu.Unlock()
		return false, err
	}
	idx := doc.activeIndex(strings.TrimSpace(id))
	if idx < 0 {
		s.mu.Unlock()
		return false, nil
	}
	if doc.Plugins[idx].BuiltIn {
		s.mu.Unlock()
		return false, ValidationError("built-in plugins cannot be deleted; disable them instead")
	}
	removed := doc.Plugins[idx]
	doc.Plugins = slices.Delete(doc.Plugins, idx, idx+1)
	if err := s.saveDataPluginsLocked(doc); err != nil {
		s.mu.Unlock()
		return false, err
	}
	s.mu.Unlock()

	if removed.Category == PluginCatExchanges {
		if md := s.LoadedMarket(); md != nil {
			md.RecheckRecorderSources()
		}
	}
	if removed.Category == PluginCatNews || removed.Category == PluginCatPredictions {
		if wi := s.LoadedIntel(); wi != nil {
			_, _ = wi.DeleteSource(ctx, removed.ID)
		}
	}
	return true, nil
}

func (s *Catalog) syncPluginToWorldIntel(ctx context.Context, rec Record) {
	if s.Dir == "" || (rec.Category != PluginCatNews && rec.Category != PluginCatPredictions) ||
		rec.Kind == "macro_institutional" || rec.Kind == "macro_news" || rec.Kind == "macro_calendar" {
		return
	}
	wi := s.LoadedIntel()
	if wi == nil {
		if _, err := os.Stat(filepath.Join(s.Dir, "worldintel", "intel.sqlite")); err != nil {
			if !rec.Enabled {
				return
			}
		}
		var err error
		wi, err = s.OpenIntel()
		if err != nil || wi == nil {
			return
		}
	}
	kind := rec.Kind
	if kind == "" {
		kind = worldintel.KindRSS
	}
	cat := worldintel.CategoryMacro
	if rec.Category == PluginCatPredictions {
		cat = worldintel.CategoryPrediction
	}
	reg := rec.Region
	if reg == "" {
		reg = worldintel.RegionGlobal
	}
	enabled := rec.Enabled
	_, _ = wi.SaveSource(ctx, worldintel.SourceInput{
		ID:             rec.ID,
		Name:           rec.Name,
		Kind:           kind,
		Endpoint:       rec.Endpoint,
		Category:       cat,
		Region:         reg,
		Enabled:        &enabled,
		AllowLocalhost: rec.AllowLocalhost,
	})
}

// ProjectSources mirrors a committed news batch once. A matching string ID
// cannot confer authority over a venue, RPC, or an unrelated provider.
func (s *Catalog) ProjectSources(rows []worldintel.SourceConfig) error {
	if s == nil || s.Dir == "" || len(rows) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.editLocked()
	if err != nil {
		return err
	}
	changes := make(map[string]worldintel.SourceConfig, len(rows))
	for _, src := range rows {
		changes[src.ID] = src
	}
	dirty := false
	for i := range doc.Plugins {
		p := &doc.Plugins[i]
		src, ok := changes[p.ID]
		if !ok || (p.Category != PluginCatNews && p.Category != PluginCatPredictions) {
			continue
		}
		if p.Enabled != src.Enabled || p.DataFeedEnabled != src.Enabled {
			p.Enabled, p.DataFeedEnabled = src.Enabled, src.Enabled
			dirty = true
		}
		if !p.BuiltIn && src.Endpoint != "" && src.Endpoint != p.Endpoint {
			p.Endpoint = src.Endpoint
			p.clearProbeHealth()
			dirty = true
		}
	}
	if dirty {
		return s.saveDataPluginsLocked(doc)
	}
	return nil
}

// lookup returns a snapshot. Editors replace records and sealed values on save.
func (s *Catalog) lookup(id string) Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err == nil && doc != nil {
		if i := doc.activeIndex(id); i >= 0 {
			return doc.Plugins[i]
		}
	}
	return Record{}
}

func (s *Catalog) EnabledPluginKey(providerID string) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(providerID))
	if id == "" {
		return "", false
	}
	p := s.lookup(id)
	if !p.Enabled || p.SealedAPIKey == nil {
		return "", false
	}
	key, uErr := s.Unseal(id, "apiKey", p.SealedAPIKey)
	if uErr != nil || strings.TrimSpace(key) == "" {
		return "", false
	}
	return strings.TrimSpace(key), true
}

// BootstrapMarketFeeds atomically activates data feeds for the requested scope ("news" or "trading")
// while leaving TradingEnabled untouched and respecting manual user opt-outs unless forceReset=true.
func (s *Catalog) BootstrapMarketFeeds(scope string, forceReset bool) (marketdata.BootstrapFeedsResult, error) {
	if s == nil {
		return marketdata.BootstrapFeedsResult{}, errors.New("workspace store unavailable")
	}

	s.mu.Lock()
	doc, err := s.editLocked()
	if err != nil {
		s.mu.Unlock()
		return marketdata.BootstrapFeedsResult{}, err
	}
	feeds := make([]marketdata.FeedSetting, len(doc.Plugins))
	for i, p := range doc.Plugins {
		feeds[i] = marketdata.FeedSetting{ID: p.ID, Kind: p.Kind, Active: p.Enabled && p.DataFeedEnabled, UserDisabled: p.UserDisabled}
	}
	result := marketdata.PlanBootstrap(scope, forceReset, feeds)
	changed := false
	for i := range doc.Plugins {
		p := &doc.Plugins[i]
		if !slices.Contains(result.Enabled, p.ID) || (feeds[i].Active && !p.UserDisabled) {
			continue
		}
		p.Enabled, p.DataFeedEnabled, p.UserDisabled = true, true, false
		changed = true
	}
	if changed {
		if err := s.saveDataPluginsLocked(doc); err != nil {
			s.mu.Unlock()
			return marketdata.BootstrapFeedsResult{}, err
		}
	}
	s.mu.Unlock()

	if changed {
		md := s.LoadedMarket()
		if md != nil {
			md.Publish(marketdata.Event{
				Type:      "data_plugins.changed",
				Timestamp: s.Now().UTC().UnixMilli(),
				Payload: map[string]any{
					"scope":   result.Scope,
					"enabled": result.Enabled,
				},
			})
		}
	}
	return result, nil
}

// EnableCoreMarketFeeds atomically activates data feeds for the canonical Trading default bundle
// while leaving TradingEnabled strictly untouched.
func (s *Catalog) EnableCoreMarketFeeds() ([]string, error) {
	res, err := s.BootstrapMarketFeeds("trading", false)
	if err != nil {
		return nil, err
	}
	return res.Enabled, nil
}

func (s *Catalog) EnabledMarketPluginIDs() marketdata.Providers {
	out := marketdata.Providers{}
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		return out
	}
	for _, p := range doc.Plugins {
		if p.Category == PluginCatExchanges && p.Enabled && p.DataFeedEnabled {
			out[p.ID] = true
		}
	}
	return out
}

func (s *Catalog) EnabledWorldIntelPluginCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		return 0
	}
	count := 0
	for _, p := range doc.Plugins {
		if (p.Category == PluginCatNews || p.Category == PluginCatPredictions) && p.Enabled {
			count++
		}
	}
	return count
}

// ResolveSolanaRPC returns the enabled Solana RPC URL for cluster ("mainnet-beta" or "devnet")
// with any stored API key interpolated ONLY inside Go server-side outbound callers.
func (s *Catalog) ResolveSolanaRPC(cluster string) (rawURL string, maskedHost string, ok bool) {
	if s == nil {
		return "", "", false
	}
	targetID := "solana-mainnet"
	if strings.EqualFold(strings.TrimSpace(cluster), "devnet") {
		targetID = "solana-devnet"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		return "", "", false
	}
	for _, p := range doc.Plugins {
		if p.Category != PluginCatRPCs || !p.Enabled {
			continue
		}
		if p.ID != targetID && !strings.EqualFold(p.Cluster, cluster) {
			continue
		}
		ep := strings.TrimSpace(p.Endpoint)
		if ep == "" {
			continue
		}
		parsed, err := url.Parse(ep)
		hostOnly := ep
		if err == nil && parsed.Host != "" {
			hostOnly = parsed.Scheme + "://" + parsed.Host
		}
		if p.SealedAPIKey != nil {
			if apiKey, kErr := s.Unseal(p.ID, "apiKey", p.SealedAPIKey); kErr == nil && apiKey != "" {
				if IsTrustedHeliusHost(parsed) && !parsed.Query().Has("api-key") {
					q := parsed.Query()
					q.Set("api-key", apiKey)
					parsed.RawQuery = q.Encode()
					ep = parsed.String()
				} else if IsTrustedAlchemyHost(parsed) && !strings.Contains(parsed.Path, "/v2/") {
					parsed.Path = "/v2/" + apiKey
					ep = parsed.String()
				}
			}
		}
		return ep, hostOnly, true
	}
	return "", "", false
}

func IsTrustedHeliusHost(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return h == "helius-rpc.com" || strings.HasSuffix(h, ".helius-rpc.com")
}

func IsTrustedAlchemyHost(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return h == "g.alchemy.com" || strings.HasSuffix(h, ".g.alchemy.com")
}

func (s *Catalog) ResolveWatchRPCEndpoint(pluginID, fallback string) string {
	if endpoint := strings.TrimSpace(s.lookup(pluginID).Endpoint); endpoint != "" {
		return endpoint
	}
	return fallback
}

// WorldIntelBYOKCredentials resolves optional sealed BYOK API credentials from Data & APIs plugins
// for Finnhub and CryptoPanic.
func (s *Catalog) WorldIntelBYOKCredentials(provider string) (string, string, bool) {
	id := strings.ToLower(strings.TrimSpace(provider))
	if s == nil || id == "" {
		return "", "", false
	}
	s.mu.Lock()
	doc, err := s.loadDataPluginsLocked()
	var (
		sealedKey    *sealedPluginSecret
		sealedSecret *sealedPluginSecret
	)
	if err == nil && doc != nil {
		for _, p := range doc.Plugins {
			if strings.EqualFold(p.ID, id) {
				if p.SealedAPIKey != nil {
					cp := *p.SealedAPIKey
					sealedKey = &cp
				}
				if p.SealedAPISecret != nil {
					cp := *p.SealedAPISecret
					sealedSecret = &cp
				}
				break
			}
		}
	}
	s.mu.Unlock()
	if sealedKey == nil {
		return "", "", false
	}
	apiKey, err := s.Unseal(id, "apiKey", sealedKey)
	if err != nil || strings.TrimSpace(apiKey) == "" {
		return "", "", false
	}
	var apiSecret string
	if sealedSecret != nil {
		if sec, sErr := s.Unseal(id, "apiSecret", sealedSecret); sErr == nil {
			apiSecret = strings.TrimSpace(sec)
		}
	}
	return strings.TrimSpace(apiKey), apiSecret, true
}

// JupiterConfigResponse reports non-secret Jupiter routing API key status.
type JupiterConfigResponse struct {
	HasAPIKey    bool   `json:"hasApiKey"`
	Source       string `json:"source"` // user | plugin | none
	MaskedAPIKey string `json:"maskedApiKey,omitempty"`
	UpdatedAt    int64  `json:"updatedAt,omitempty"`
}

type jupiterConfigDoc struct {
	Version      int                 `json:"version"`
	SealedAPIKey *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	UpdatedAt    int64               `json:"updatedAt,omitempty"`
}

func (s *Catalog) JupiterConfigPath() string {
	return filepath.Join(s.Dir, "jupiter-config.json")
}

func (s *Catalog) loadJupiterConfigDoc() (jupiterConfigDoc, error) {
	if s == nil || strings.TrimSpace(s.Dir) == "" {
		return jupiterConfigDoc{Version: 1}, nil
	}
	raw, err := s.ReadPrivate(s.JupiterConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return jupiterConfigDoc{Version: 1}, nil
	}
	if err != nil {
		return jupiterConfigDoc{Version: 1}, err
	}
	var doc jupiterConfigDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return jupiterConfigDoc{Version: 1}, nil
	}
	if doc.Version <= 0 {
		doc.Version = 1
	}
	return doc, nil
}

func (s *Catalog) ResolveJupiterAPIKey() (apiKey, source, masked string, updatedAt int64) {
	if s == nil {
		return "", "none", "", 0
	}
	if doc, err := s.loadJupiterConfigDoc(); err == nil && doc.SealedAPIKey != nil && len(doc.SealedAPIKey.Ciphertext) > 0 {
		if plain, uErr := s.Unseal("jupiter", "apiKey", doc.SealedAPIKey); uErr == nil && strings.TrimSpace(plain) != "" {
			m := doc.SealedAPIKey.Masked
			if m == "" {
				m = MaskPluginSecret(plain)
			}
			return strings.TrimSpace(plain), "user", m, doc.UpdatedAt
		}
	}
	if p := s.lookup("solana"); p.SealedAPIKey != nil {
		if k, err := s.Unseal(p.ID, "apiKey", p.SealedAPIKey); err == nil && strings.TrimSpace(k) != "" {
			m := p.SealedAPIKey.Masked
			if m == "" {
				m = MaskPluginSecret(k)
			}
			return strings.TrimSpace(k), "plugin", m, 0
		}
	}
	return "", "none", "", 0
}

// GetJupiterConfig returns non-secret metadata for the configured Jupiter Swap API key.
func (s *Catalog) GetJupiterConfig() JupiterConfigResponse {
	key, src, masked, updatedAt := s.ResolveJupiterAPIKey()
	return JupiterConfigResponse{
		HasAPIKey:    key != "",
		Source:       src,
		MaskedAPIKey: masked,
		UpdatedAt:    updatedAt,
	}
}

// SaveJupiterConfig stores or clears the user's sealed Jupiter API key on disk (0o600).
func (s *Catalog) SaveJupiterConfig(apiKey string) (JupiterConfigResponse, error) {
	if s == nil || strings.TrimSpace(s.Dir) == "" {
		return JupiterConfigResponse{}, errors.New("workspace store unavailable")
	}
	trimmed := strings.TrimSpace(apiKey)
	if trimmed == "" {
		if err := os.Remove(s.JupiterConfigPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return JupiterConfigResponse{}, err
		}
		return s.GetJupiterConfig(), nil
	}
	sealed, err := s.Seal("jupiter", "apiKey", trimmed)
	if err != nil {
		return JupiterConfigResponse{}, err
	}
	doc := jupiterConfigDoc{
		Version:      1,
		SealedAPIKey: sealed,
		UpdatedAt:    s.Now().UnixMilli(),
	}
	if err := s.WritePrivate(s.JupiterConfigPath(), doc); err != nil {
		return JupiterConfigResponse{}, err
	}
	return s.GetJupiterConfig(), nil
}

func (s *Catalog) JupiterAPIKey() string {
	key, _, _, _ := s.ResolveJupiterAPIKey()
	return key
}

// TradingGrants is a detached snapshot. Data feed consent alone never
// grants trading access, and unreadable settings grant nothing.
func (s *Catalog) TradingGrants() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.readDataPluginsLocked(false)
	if err != nil || doc == nil {
		return nil
	}
	grants := make(map[string]bool)
	for _, p := range doc.Plugins {
		if p.Category == PluginCatExchanges && p.BuiltIn {
			grants[p.ID] = p.Enabled && p.SupportsTrading && p.TradingEnabled
		}
	}
	return grants
}

func (s *Catalog) Invalidate() {
	s.mu.Lock()
	s.usageEpoch.Add(1)
	s.cached, s.probes = nil, nil
	s.mu.Unlock()
}
