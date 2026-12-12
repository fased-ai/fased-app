package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/vault"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

const (
	PluginCatExchanges   = "exchanges"
	PluginCatNews        = "news"
	PluginCatPredictions = "predictions"
	PluginCatRPCs        = "rpcs"
)

type sealedPluginSecret struct {
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
	Masked     string `json:"masked,omitempty"`
}

type dataPluginRecord struct {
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

type dataPluginsDoc struct {
	Version int                `json:"version"`
	Plugins []dataPluginRecord `json:"plugins"`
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

func defaultDataPluginsCatalog() []dataPluginRecord {
	out := []dataPluginRecord{
		{ID: "hyperliquid", Name: "Hyperliquid", Category: PluginCatExchanges, Endpoint: "https://api.hyperliquid.xyz", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "binance", Name: "Binance", Category: PluginCatExchanges, Endpoint: "https://data-api.binance.vision", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "bybit", Name: "Bybit", Category: PluginCatExchanges, Endpoint: "https://api.bybit.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "okx", Name: "OKX", Category: PluginCatExchanges, Endpoint: "https://www.okx.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "kraken", Name: "Kraken", Category: PluginCatExchanges, Endpoint: "https://api.kraken.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "coinbase", Name: "Coinbase", Category: PluginCatExchanges, Endpoint: "https://api.exchange.coinbase.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "deribit", Name: "Deribit", Category: PluginCatExchanges, Endpoint: "https://www.deribit.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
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
		{ID: "alpaca", Name: "Alpaca Markets", Category: PluginCatExchanges, Endpoint: "https://data.alpaca.markets", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "ibkr", Name: "Interactive Brokers", Category: PluginCatExchanges, Endpoint: "https://127.0.0.1:5000", SupportsFeed: true, SupportsTrading: true, AllowLocalhost: true, BuiltIn: true},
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
		{ID: "evm-arbitrum", Name: "Arbitrum One RPC", Category: PluginCatRPCs, Kind: "evm", Cluster: "arbitrum", Endpoint: "https://arb1.arbitrum.io/rpc", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
		{ID: "evm-mainnet", Name: "Ethereum Mainnet RPC", Category: PluginCatRPCs, Kind: "evm", Cluster: "ethereum", Endpoint: "https://eth.llamarpc.com", SupportsFeed: true, SupportsTrading: true, BuiltIn: true},
	}

	for _, src := range worldintel.DefaultSources() {
		cat := PluginCatNews
		supportsTrading := false
		if src.Kind == worldintel.KindPolymarket || src.Kind == worldintel.KindKalshi {
			cat = PluginCatPredictions
			supportsTrading = true
		}
		out = append(out, dataPluginRecord{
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

func maskPluginSecret(v string) string {
	trimmed := strings.TrimSpace(v)
	if len(trimmed) <= 4 {
		if trimmed == "" {
			return ""
		}
		return "****"
	}
	return "****" + trimmed[len(trimmed)-4:]
}

func pluginAAD(pluginID, field string) []byte {
	return []byte("fased-data-plugin-v1:" + pluginID + ":" + field)
}

type sealedPluginKeyEnvelope struct {
	Version    int    `json:"version"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

const dataPluginsKeyPurpose = "fased-data-plugins-key:v1"

func dataPluginsKEKInstanceID(dir string) string {
	sum := sha256.Sum256([]byte("fased-data-plugins-kek-instance:v1\x00" + filepath.Clean(dir)))
	return "fased-data-plugins-" + hex.EncodeToString(sum[:16])
}

func openLegacyDataPluginsSealedKey(dir string) providersecrets.LegacyKeyOpener {
	return func(ctx context.Context, src providersecrets.Source, raw []byte) ([]byte, error) {
		var env sealedPluginKeyEnvelope
		if jErr := json.Unmarshal(raw, &env); jErr != nil || env.Version != 1 {
			return nil, errors.New("corrupt sealed data-plugins key")
		}
		if src == nil {
			return nil, providersecrets.ErrUnavailable
		}
		// Try legacy per-dir hashed instance ID first, then Linux raw-path fallback.
		candidates := []string{dataPluginsKEKInstanceID(dir)}
		if runtime.GOOS == "linux" {
			candidates = append(candidates, dir+":data-plugins")
		}
		for _, id := range candidates {
			legacyK, lErr := src.Key(ctx, id, false)
			if lErr != nil || len(legacyK) != 32 {
				if legacyK != nil {
					clear(legacyK)
				}
				continue
			}
			plain, oErr := providersecrets.Open(legacyK, env.Nonce, env.Ciphertext, []byte("fased-data-plugins-kek:v1"))
			clear(legacyK)
			if oErr == nil && len(plain) == 32 {
				return plain, nil
			}
			if plain != nil {
				clear(plain)
			}
		}
		return nil, errors.New("failed to unwrap legacy sealed data-plugins key")
	}
}

func (s *Store) pluginSecretKey(create bool) ([]byte, error) {
	ctx := context.Background()
	sealedPath := filepath.Join(s.dir, "data-plugins.key.sealed")
	legacyPlainPath := filepath.Join(s.dir, "data-plugins.key")

	// Migrate legacy plaintext data-plugins.key into data-plugins.key.sealed if sealed file does not exist yet.
	if _, sErr := os.Stat(sealedPath); errors.Is(sErr, os.ErrNotExist) {
		if raw, pErr := readPrivateFile(legacyPlainPath); pErr == nil && len(raw) == 32 {
			defer clear(raw)
			if _, sealErr := providersecrets.SealRawKey(ctx, s.taskSecrets, sealedPath, dataPluginsKeyPurpose, raw, false); sealErr == nil {
				_ = os.Remove(legacyPlainPath)
			}
			out := make([]byte, 32)
			copy(out, raw)
			return out, nil
		}
	}

	legacyOpener := openLegacyDataPluginsSealedKey(s.dir)
	if !create {
		key, _, err := providersecrets.LoadExistingSealedKeyWithLegacy(ctx, s.taskSecrets, sealedPath, dataPluginsKeyPurpose, legacyOpener)
		return key, err
	}
	if err := privateDir(s.dir); err != nil {
		return nil, err
	}
	key, _, err := providersecrets.LoadOrCreateSealedKeyWithLegacy(ctx, s.taskSecrets, sealedPath, dataPluginsKeyPurpose, false, legacyOpener)
	return key, err
}

func (s *Store) sealPluginValue(pluginID, field, plain string) (*sealedPluginSecret, error) {
	trimmed := strings.TrimSpace(plain)
	if trimmed == "" {
		return nil, nil
	}
	key, err := s.pluginSecretKey(true)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	nonce, err := vault.RandomBytes(12)
	if err != nil {
		return nil, err
	}
	ct, err := vault.SealAESGCM(key, nonce, []byte(trimmed), pluginAAD(pluginID, field))
	if err != nil {
		return nil, err
	}
	return &sealedPluginSecret{
		Nonce:      nonce,
		Ciphertext: ct,
		Masked:     maskPluginSecret(trimmed),
	}, nil
}

func (s *Store) unsealPluginValue(pluginID, field string, sec *sealedPluginSecret) (string, error) {
	if sec == nil || len(sec.Ciphertext) == 0 {
		return "", nil
	}
	key, err := s.pluginSecretKey(false)
	if err != nil {
		return "", err
	}
	defer clear(key)
	plain, err := vault.OpenAESGCM(key, sec.Nonce, sec.Ciphertext, pluginAAD(pluginID, field))
	if err != nil {
		return "", err
	}
	defer clear(plain)
	return string(plain), nil
}

func mergePluginDefaults(doc *dataPluginsDoc) {
	if doc.Version <= 0 {
		doc.Version = 1
	}
	byID := make(map[string]dataPluginRecord, len(doc.Plugins))
	for _, p := range doc.Plugins {
		byID[p.ID] = p
	}
	defaults := defaultDataPluginsCatalog()
	merged := make([]dataPluginRecord, 0, len(defaults)+len(doc.Plugins))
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
			if p.ID == "worldmonitor-local" || p.ID == "kalshi-open" {
				continue
			}
			merged = append(merged, p)
		}
	}
	doc.Plugins = merged
}

func (s *Store) dataPluginsPath() string {
	return filepath.Join(s.dir, "data-plugins.json")
}

func (s *Store) loadDataPluginsLocked() (*dataPluginsDoc, error) {
	if s.dataPlugins != nil {
		return s.dataPlugins, nil
	}
	doc := &dataPluginsDoc{Version: 1}
	raw, err := readPrivateFile(s.dataPluginsPath())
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
	if hadFile && (hadLegacyText || len(doc.Plugins) != beforeCount) {
		_ = WritePrivateJSON(s.dataPluginsPath(), doc)
	}
	s.dataPlugins = doc
	return doc, nil
}

func (s *Store) saveDataPluginsLocked(doc *dataPluginsDoc) error {
	if err := WritePrivateJSON(s.dataPluginsPath(), doc); err != nil {
		return err
	}
	s.dataPlugins = doc
	return nil
}

func toDataPluginView(rec dataPluginRecord) DataPluginView {
	status := rec.LastStatus
	if status == "" {
		if rec.Enabled {
			status = "ready"
		} else {
			status = "disabled"
		}
	}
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
		Endpoint:        redactedPluginEndpoint(rec.Endpoint),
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

func redactedPluginEndpoint(raw string) string {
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
	if isTrustedHeliusHost(u) && u.RawQuery != "" {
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
	if isTrustedAlchemyHost(u) && u.Path != "" && u.Path != "/" {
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

func buildPluginsResponse(doc *dataPluginsDoc) DataPluginsResponse {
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

func validatePluginEndpointURL(raw string, allowLocalhost bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", errors.New("valid endpoint URL required")
	}
	if u.User != nil {
		return "", errors.New("embedded URL credentials are not allowed; use the API key field")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	isLocal := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if isLocal {
		if !allowLocalhost {
			return "", errors.New("localhost endpoints require AllowLocalhost opt-in")
		}
		if scheme != "http" && scheme != "https" {
			return "", errors.New("endpoint must use http or https")
		}
		return u.String(), nil
	}
	if scheme != "https" {
		return "", errors.New("remote endpoints must use https")
	}
	if ip, err := netip.ParseAddr(host); err == nil && !custody.IsPublicUnicastIP(ip) {
		return "", errors.New("private or non-public IP endpoints are blocked")
	}
	return u.String(), nil
}

func (s *Store) ListDataPlugins() (DataPluginsResponse, error) {
	if s == nil {
		return DataPluginsResponse{}, errors.New("workspace store unavailable")
	}
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.pluginsMu.Unlock()
		return DataPluginsResponse{}, err
	}
	res := buildPluginsResponse(doc)
	s.pluginsMu.Unlock()

	s.marketDataMu.Lock()
	md := s.marketData
	s.marketDataMu.Unlock()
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

func (s *Store) UpdateDataPlugin(ctx context.Context, id string, patch DataPluginPatch) (DataPluginView, error) {
	if s == nil {
		return DataPluginView{}, errors.New("workspace store unavailable")
	}
	cleanID := strings.TrimSpace(id)
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.pluginsMu.Unlock()
		return DataPluginView{}, err
	}
	idx := -1
	for i := range doc.Plugins {
		if doc.Plugins[i].ID == cleanID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.pluginsMu.Unlock()
		return DataPluginView{}, os.ErrNotExist
	}
	rec := doc.Plugins[idx]
	if patch.AllowLocalhost != nil {
		rec.AllowLocalhost = *patch.AllowLocalhost
		if !rec.AllowLocalhost && rec.Endpoint != "" && patch.Endpoint == nil {
			if _, err := validatePluginEndpointURL(rec.Endpoint, false); err != nil {
				s.pluginsMu.Unlock()
				return DataPluginView{}, err
			}
		}
	}
	var extractedEndpointKey string
	if patch.Endpoint != nil {
		rawEP := strings.TrimSpace(*patch.Endpoint)
		if rawEP != "" && rec.Endpoint != "" && rawEP == redactedPluginEndpoint(rec.Endpoint) {
			// Re-saving an already-redacted UI view must not overwrite stored credentials with REDACTED.
		} else {
			validated, err := validatePluginEndpointURL(rawEP, rec.AllowLocalhost)
			if err != nil {
				s.pluginsMu.Unlock()
				return DataPluginView{}, err
			}
			cleanEP, extKey, hasRedacted := extractAndStripEndpointSecret(validated)
			if hasRedacted && patch.APIKey == nil {
				// Strip literal REDACTED placeholder without corrupting the sealed API key.
				rec.Endpoint = cleanEP
			} else {
				rec.Endpoint = cleanEP
				extractedEndpointKey = extKey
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
			s.pluginsMu.Unlock()
			return DataPluginView{}, errors.New("plugin does not support market data feed")
		}
		rec.DataFeedEnabled = *patch.DataFeedEnabled
		if *patch.DataFeedEnabled {
			rec.Enabled = true
			rec.UserDisabled = false
		} else if !rec.Enabled {
			rec.UserDisabled = true
		}
	}
	if patch.TradingEnabled != nil {
		if *patch.TradingEnabled && !rec.SupportsTrading {
			s.pluginsMu.Unlock()
			return DataPluginView{}, errors.New("plugin does not support trading execution")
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
			sealed, sErr := s.sealPluginValue(rec.ID, "apiKey", *patch.APIKey)
			if sErr != nil {
				s.pluginsMu.Unlock()
				return DataPluginView{}, sErr
			}
			rec.SealedAPIKey = sealed
		}
	} else if extractedEndpointKey != "" {
		sealed, sErr := s.sealPluginValue(rec.ID, "apiKey", extractedEndpointKey)
		if sErr != nil {
			s.pluginsMu.Unlock()
			return DataPluginView{}, sErr
		}
		rec.SealedAPIKey = sealed
	}
	if patch.APISecret != nil {
		if strings.TrimSpace(*patch.APISecret) == "" {
			rec.SealedAPISecret = nil
		} else {
			sealed, sErr := s.sealPluginValue(rec.ID, "apiSecret", *patch.APISecret)
			if sErr != nil {
				s.pluginsMu.Unlock()
				return DataPluginView{}, sErr
			}
			rec.SealedAPISecret = sealed
		}
	}
	doc.Plugins[idx] = rec
	if err := s.saveDataPluginsLocked(doc); err != nil {
		s.pluginsMu.Unlock()
		return DataPluginView{}, err
	}
	s.pluginsMu.Unlock()

	if (rec.Category == PluginCatNews || rec.Category == PluginCatPredictions) &&
		rec.Kind != "macro_institutional" && rec.Kind != "macro_news" && rec.Kind != "macro_calendar" {
		s.syncPluginToWorldIntel(ctx, rec)
	}
	return toDataPluginView(rec), nil
}

func (s *Store) AddCustomDataPlugin(ctx context.Context, in CustomDataPluginInput) (DataPluginView, error) {
	if s == nil {
		return DataPluginView{}, errors.New("workspace store unavailable")
	}
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	if cat != PluginCatExchanges && cat != PluginCatNews && cat != PluginCatPredictions && cat != PluginCatRPCs {
		return DataPluginView{}, errors.New("invalid category (exchanges, news, predictions, or rpcs)")
	}
	name := strings.TrimSpace(in.Name)
	if !validName(name) {
		return DataPluginView{}, errors.New("valid plugin name required")
	}
	validatedURL, err := validatePluginEndpointURL(in.Endpoint, in.AllowLocalhost)
	if err != nil {
		return DataPluginView{}, err
	}
	if validatedURL == "" {
		return DataPluginView{}, errors.New("endpoint URL is required")
	}
	cleanURL, extractedKey, _ := extractAndStripEndpointSecret(validatedURL)
	id := strings.TrimSpace(in.ID)
	if id == "" {
		sum := sha256.Sum256([]byte(cat + ":" + name + ":" + cleanURL + ":" + s.now().String()))
		id = "custom-" + hex.EncodeToString(sum[:6])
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
	rec := dataPluginRecord{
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
		SupportsTrading: cat == PluginCatRPCs || cat == PluginCatExchanges,
		BuiltIn:         false,
		Custom:          true,
		AllowLocalhost:  in.AllowLocalhost,
	}
	effectiveAPIKey := strings.TrimSpace(in.APIKey)
	if effectiveAPIKey == "" {
		effectiveAPIKey = extractedKey
	}
	if effectiveAPIKey != "" {
		sealed, sErr := s.sealPluginValue(rec.ID, "apiKey", effectiveAPIKey)
		if sErr != nil {
			return DataPluginView{}, sErr
		}
		rec.SealedAPIKey = sealed
	}
	if strings.TrimSpace(in.APISecret) != "" {
		sealed, sErr := s.sealPluginValue(rec.ID, "apiSecret", in.APISecret)
		if sErr != nil {
			return DataPluginView{}, sErr
		}
		rec.SealedAPISecret = sealed
	}

	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.pluginsMu.Unlock()
		return DataPluginView{}, err
	}
	for _, existing := range doc.Plugins {
		if existing.ID == rec.ID {
			s.pluginsMu.Unlock()
			return DataPluginView{}, errors.New("plugin id already exists")
		}
	}
	doc.Plugins = append(doc.Plugins, rec)
	if err := s.saveDataPluginsLocked(doc); err != nil {
		s.pluginsMu.Unlock()
		return DataPluginView{}, err
	}
	s.pluginsMu.Unlock()

	if (rec.Category == PluginCatNews || rec.Category == PluginCatPredictions) &&
		rec.Kind != "macro_institutional" && rec.Kind != "macro_news" && rec.Kind != "macro_calendar" {
		s.syncPluginToWorldIntel(ctx, rec)
	}
	return toDataPluginView(rec), nil
}

func (s *Store) DeleteCustomDataPlugin(ctx context.Context, id string) (bool, error) {
	if s == nil {
		return false, errors.New("workspace store unavailable")
	}
	cleanID := strings.TrimSpace(id)
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.pluginsMu.Unlock()
		return false, err
	}
	idx := -1
	for i := range doc.Plugins {
		if doc.Plugins[i].ID == cleanID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.pluginsMu.Unlock()
		return false, nil
	}
	if doc.Plugins[idx].BuiltIn {
		s.pluginsMu.Unlock()
		return false, errors.New("built-in plugins cannot be deleted; disable them instead")
	}
	removed := doc.Plugins[idx]
	doc.Plugins = append(doc.Plugins[:idx], doc.Plugins[idx+1:]...)
	if err := s.saveDataPluginsLocked(doc); err != nil {
		s.pluginsMu.Unlock()
		return false, err
	}
	s.pluginsMu.Unlock()

	if removed.Category == PluginCatNews || removed.Category == PluginCatPredictions {
		if wi := s.loadedWorldIntelService(); wi != nil {
			_, _ = wi.DeleteSource(ctx, removed.ID)
		}
	}
	return true, nil
}

func (s *Store) syncPluginToWorldIntel(ctx context.Context, rec dataPluginRecord) {
	if s == nil || s.dir == "" {
		return
	}
	wi := s.loadedWorldIntelService()
	if wi == nil {
		if _, err := os.Stat(filepath.Join(s.dir, "worldintel", "intel.sqlite")); err != nil {
			if !rec.Enabled {
				return
			}
		}
		var err error
		wi, err = s.worldIntelService()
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

func (s *Store) syncWorldIntelSourceState(id string, src worldintel.SourceConfig) {
	if s == nil || s.dir == "" {
		return
	}
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		return
	}
	for i := range doc.Plugins {
		if doc.Plugins[i].ID == id {
			doc.Plugins[i].Enabled = src.Enabled
			doc.Plugins[i].DataFeedEnabled = src.Enabled
			if src.Endpoint != "" {
				doc.Plugins[i].Endpoint = src.Endpoint
			}
			_ = s.saveDataPluginsLocked(doc)
			return
		}
	}
}

func pluginIDsForMarketVenue(venue string) []string {
	switch strings.ToLower(strings.TrimSpace(venue)) {
	case marketdata.VenueHyperliquid, marketdata.VenueHyperliquidTestnet:
		return []string{"hyperliquid"}
	case marketdata.VenueBinance:
		return []string{"binance"}
	case marketdata.VenueBybit:
		return []string{"bybit"}
	case marketdata.VenueOKX:
		return []string{"okx"}
	case marketdata.VenueKraken:
		return []string{"kraken"}
	case marketdata.VenueCoinbase:
		return []string{"coinbase"}
	case marketdata.VenueDeribit:
		return []string{"deribit"}
	case marketdata.VenueSolana, "jupiter":
		return []string{"solana"}
	case marketdata.VenueAlpaca, "equities", "ibkr":
		return []string{"alpaca", "ibkr"}
	case marketdata.VenueFRED:
		return []string{"fred"}
	case marketdata.VenueSEC:
		return []string{"sec_edgar"}
	case marketdata.VenueLighter, marketdata.VenueLighterTestnet:
		return []string{"lighter"}
	case marketdata.VenueYahoo:
		return []string{"yahoo"}
	case marketdata.VenueDEX:
		return []string{"geckoterminal_dex"}
	case marketdata.VenueCustom:
		return []string{"custom"}
	default:
		return []string{strings.ToLower(strings.TrimSpace(venue))}
	}
}

func (s *Store) isMarketVenueEnabled(venue string) bool {
	if s == nil {
		return false
	}
	// Fixture tests stay compatible unless the test explicitly enables strict plugin enforcement.
	if s.providerFixture && !s.enforceDataPlugins {
		return true
	}
	if strings.TrimSpace(venue) == "" {
		return len(s.enabledMarketPluginIDs()) > 0
	}
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		return false
	}
	candidates := pluginIDsForMarketVenue(venue)
	for _, p := range doc.Plugins {
		if p.Category != PluginCatExchanges {
			continue
		}
		for _, want := range candidates {
			if p.ID == want && p.Enabled && p.DataFeedEnabled {
				return true
			}
		}
	}
	return false
}

// CoreNewsFeedPluginIDs lists the free zero-key ticker/chart feeds activated when
// enabling #news (or #trade), ensuring live prices, heatmaps, and Solana audits work immediately.
var CoreNewsFeedPluginIDs = []string{
	"hyperliquid", "lighter", "solana", "rugcheck", "binance", "okx", "coinbase", "yahoo",
}

// ProTradingIndicatorPluginIDs lists the additional free zero-key feeds required for
// full #trade indicators & orderflow (aggregated liquidations, global OI/funding, Options GEX, FRED macro).
var ProTradingIndicatorPluginIDs = []string{
	"bybit", "kraken", "deribit", "fred",
}

// CoreMarketFeedPluginIDs lists the full zero-key Trading + Indicators default feed bundle.
var CoreMarketFeedPluginIDs = []string{
	"hyperliquid", "lighter", "solana", "rugcheck", "binance", "okx", "coinbase", "yahoo",
	"bybit", "kraken", "deribit", "fred",
}

// BootstrapFeedsResult describes the outcome of an idempotent market feed bootstrap call.
type BootstrapFeedsResult struct {
	Scope               string   `json:"scope"`
	Enabled             []string `json:"enabled"`
	SkippedUserDisabled []string `json:"skippedUserDisabled,omitempty"`
	Count               int      `json:"count"`
}

// BootstrapMarketFeeds atomically activates data feeds for the requested scope ("news" or "trading")
// while leaving TradingEnabled untouched and respecting manual user opt-outs unless forceReset=true.
func (s *Store) BootstrapMarketFeeds(scope string, forceReset bool) (BootstrapFeedsResult, error) {
	if s == nil {
		return BootstrapFeedsResult{}, errors.New("workspace store unavailable")
	}
	normScope := strings.ToLower(strings.TrimSpace(scope))
	if normScope != "news" {
		normScope = "trading"
	}
	targetList := CoreMarketFeedPluginIDs
	if normScope == "news" {
		targetList = CoreNewsFeedPluginIDs
	}
	want := make(map[string]bool, len(targetList))
	for _, id := range targetList {
		want[id] = true
	}

	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.pluginsMu.Unlock()
		return BootstrapFeedsResult{}, err
	}
	var enabledIDs []string
	var skippedIDs []string
	changed := false
	// If all primary trading venues (hyperliquid, lighter, solana) were explicitly stopped
	// (e.g. via "Stop Feeds" -> zero-feeds state) and zero target exchanges are currently active,
	// clicking "Start Feeds" / bootstrap must recover the scope rather than staying stuck at 0 feeds.
	anyTargetEnabled := false
	allPrimaryUserDisabled := true
	primaryCount := 0
	for i := range doc.Plugins {
		p := doc.Plugins[i]
		if !want[p.ID] || p.Kind == "solana_security" {
			continue
		}
		if p.Enabled && p.DataFeedEnabled {
			anyTargetEnabled = true
		}
		if p.ID == "hyperliquid" || p.ID == "lighter" || p.ID == "solana" {
			primaryCount++
			if !p.UserDisabled {
				allPrimaryUserDisabled = false
			}
		}
	}
	effectiveReset := forceReset || (!anyTargetEnabled && primaryCount > 0 && allPrimaryUserDisabled)
	for i := range doc.Plugins {
		if !want[doc.Plugins[i].ID] {
			continue
		}
		if doc.Plugins[i].UserDisabled && !effectiveReset {
			skippedIDs = append(skippedIDs, doc.Plugins[i].ID)
			continue
		}
		if effectiveReset && doc.Plugins[i].UserDisabled {
			doc.Plugins[i].UserDisabled = false
			changed = true
		}
		if !doc.Plugins[i].Enabled || !doc.Plugins[i].DataFeedEnabled {
			doc.Plugins[i].Enabled = true
			doc.Plugins[i].DataFeedEnabled = true
			if doc.Plugins[i].LastStatus == "" || doc.Plugins[i].LastStatus == "disabled" {
				doc.Plugins[i].LastStatus = "ready"
			}
			changed = true
		}
		enabledIDs = append(enabledIDs, doc.Plugins[i].ID)
	}
	if changed {
		if err := s.saveDataPluginsLocked(doc); err != nil {
			s.pluginsMu.Unlock()
			return BootstrapFeedsResult{}, err
		}
	}
	s.pluginsMu.Unlock()

	if changed {
		s.marketDataMu.Lock()
		md := s.marketData
		s.marketDataMu.Unlock()
		if md != nil {
			md.Publish(marketdata.Event{
				Type:      "data_plugins.changed",
				Timestamp: s.now().UTC().UnixMilli(),
				Payload: map[string]any{
					"scope":   normScope,
					"enabled": enabledIDs,
				},
			})
		}
	}
	return BootstrapFeedsResult{
		Scope:               normScope,
		Enabled:             enabledIDs,
		SkippedUserDisabled: skippedIDs,
		Count:               len(enabledIDs),
	}, nil
}

// EnableCoreMarketFeeds atomically activates data feeds for the canonical Trading default bundle
// while leaving TradingEnabled strictly untouched.
func (s *Store) EnableCoreMarketFeeds() ([]string, error) {
	res, err := s.BootstrapMarketFeeds("trading", false)
	if err != nil {
		return nil, err
	}
	return res.Enabled, nil
}

func (s *Store) enabledMarketPluginIDs() map[string]bool {
	out := map[string]bool{}
	if s == nil {
		return out
	}
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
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

func (s *Store) enabledWorldIntelPluginCount() int {
	if s == nil {
		return 0
	}
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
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

// resolveSolanaRPC returns the enabled Solana RPC URL for cluster ("mainnet-beta" or "devnet")
// with any stored API key interpolated ONLY inside Go server-side outbound callers.
func (s *Store) resolveSolanaRPC(cluster string) (rawURL string, maskedHost string, ok bool) {
	if s == nil {
		return "", "", false
	}
	targetID := "solana-mainnet"
	if strings.EqualFold(strings.TrimSpace(cluster), "devnet") {
		targetID = "solana-devnet"
	}
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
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
			if apiKey, kErr := s.unsealPluginValue(p.ID, "apiKey", p.SealedAPIKey); kErr == nil && apiKey != "" {
				if isTrustedHeliusHost(parsed) && !parsed.Query().Has("api-key") {
					q := parsed.Query()
					q.Set("api-key", apiKey)
					parsed.RawQuery = q.Encode()
					ep = parsed.String()
				} else if isTrustedAlchemyHost(parsed) && !strings.Contains(parsed.Path, "/v2/") {
					parsed.Path = "/v2/" + apiKey
					ep = parsed.String()
				}
			}
		}
		return ep, hostOnly, true
	}
	return "", "", false
}

func isTrustedHeliusHost(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return h == "helius-rpc.com" || strings.HasSuffix(h, ".helius-rpc.com")
}

// syncSolanaRPCPluginFromCustody mirrors a custom Custody wallet/default RPC into the cluster's
// Data Plugin (sealing embedded Helius/Alchemy secrets) and activates WS watching if mining is enabled.
func (s *Store) syncSolanaRPCPluginFromCustody(ctx context.Context, cluster, rawPrimaryURL string) {
	if s == nil || s.dir == "" || !s.rpcAdmission {
		return
	}
	raw := strings.TrimSpace(rawPrimaryURL)
	if raw == "" || strings.EqualFold(raw, custody.OfficialDevnetRPC) || strings.EqualFold(raw, custody.OfficialMainnetRPC) {
		return
	}
	c := strings.ToLower(strings.TrimSpace(cluster))
	var targetID string
	switch c {
	case "mainnet-beta":
		targetID = "solana-mainnet"
	case "devnet":
		targetID = "solana-devnet"
	default:
		return
	}
	en := true
	patch := DataPluginPatch{Enabled: &en, Endpoint: &raw}
	if !onchain.IsReleaseBuild() && os.Getenv("FASED_ALLOW_LOOPBACK_RPC") == "1" && isLoopbackOSINTURL(raw) {
		allowLocal := true
		patch.AllowLocalhost = &allowLocal
	}
	_, _ = s.UpdateDataPlugin(ctx, targetID, patch)
	if eng := s.loadedWENMiningEngine(); eng != nil && eng.IsMiningEnabled() {
		eng.RestartWSWatcherIfEnabled(c)
	}
}

func isTrustedAlchemyHost(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return h == "g.alchemy.com" || strings.HasSuffix(h, ".g.alchemy.com")
}

func (s *Store) TestDataPlugin(ctx context.Context, id string) (DataPluginView, error) {
	if s == nil {
		return DataPluginView{}, errors.New("workspace store unavailable")
	}
	cleanID := strings.TrimSpace(id)
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.pluginsMu.Unlock()
		return DataPluginView{}, err
	}
	idx := -1
	var rec dataPluginRecord
	for i := range doc.Plugins {
		if doc.Plugins[i].ID == cleanID {
			idx = i
			rec = doc.Plugins[i]
			break
		}
	}
	if idx < 0 {
		s.pluginsMu.Unlock()
		return DataPluginView{}, os.ErrNotExist
	}
	apiKey, _ := s.unsealPluginValue(rec.ID, "apiKey", rec.SealedAPIKey)
	s.pluginsMu.Unlock()

	start := time.Now()
	nowSec := s.now().UTC().Unix()
	status := "ready"
	probeErr := ""

	if s.providerFixture {
		rec.LastCheckedAt = nowSec
		rec.LastStatus = "ready"
		rec.LastLatencyMs = 4
		rec.LastError = ""
	} else if rec.Endpoint != "" {
		probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		transport := http.RoundTripper(getSharedSafeTransport(rec.AllowLocalhost))
		if s.marketDataTransport != nil {
			transport = s.marketDataTransport
		}
		client := &http.Client{
			Transport: transport,
			Timeout:   8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("redirects blocked")
			},
		}
		var req *http.Request
		var reqErr error
		if rec.Category == PluginCatRPCs {
			ep := rec.Endpoint
			if parsed, pErr := url.Parse(ep); pErr == nil && apiKey != "" {
				if isTrustedHeliusHost(parsed) && !parsed.Query().Has("api-key") {
					q := parsed.Query()
					q.Set("api-key", apiKey)
					parsed.RawQuery = q.Encode()
					ep = parsed.String()
				} else if isTrustedAlchemyHost(parsed) && !strings.Contains(parsed.Path, "/v2/") {
					parsed.Path = "/v2/" + apiKey
					ep = parsed.String()
				}
			}
			body := `{"jsonrpc":"2.0","id":1,"method":"getHealth"}`
			if rec.Kind == "evm" {
				body = `{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}`
			}
			req, reqErr = http.NewRequestWithContext(probeCtx, http.MethodPost, ep, strings.NewReader(body))
			if reqErr == nil {
				req.Header.Set("Content-Type", "application/json")
			}
		} else {
			ep := rec.Endpoint
			var extraHeaders map[string]string
			if apiKey != "" {
				if parsed, pErr := url.Parse(ep); pErr == nil {
					host := strings.ToLower(parsed.Hostname())
					pathEmpty := parsed.Path == "" || parsed.Path == "/"
					switch rec.ID {
					case "birdeye":
						if host == "public-api.birdeye.so" {
							if pathEmpty {
								parsed.Path = "/defi/price"
								parsed.RawQuery = "address=So11111111111111111111111111111111111111112"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"X-API-KEY": apiKey,
								"x-chain":   "solana",
							}
						}
					case "coingecko_pro":
						if host == "pro-api.coingecko.com" {
							if pathEmpty {
								parsed.Path = "/api/v3/ping"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"x-cg-pro-api-key": apiKey,
							}
						}
					case "mobula":
						if host == "api.mobula.io" {
							if pathEmpty {
								parsed.Path = "/api/1/market/data"
								parsed.RawQuery = "blockchain=solana&asset=So11111111111111111111111111111111111111112"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"Authorization": apiKey,
							}
						}
					case "goplus":
						if host == "api.gopluslabs.io" {
							if pathEmpty {
								parsed.Path = "/api/v1/solana/token_security"
								parsed.RawQuery = "contract_addresses=So11111111111111111111111111111111111111112"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"Authorization": apiKey,
							}
						}
					case "finnhub":
						if host == "finnhub.io" {
							if pathEmpty {
								parsed.Path = "/api/v1/calendar/economic"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"X-Finnhub-Token": apiKey,
							}
						}
					case "tradingeconomics":
						if host == "api.tradingeconomics.com" {
							if pathEmpty {
								parsed.Path = "/calendar"
								parsed.RawQuery = "c=" + url.QueryEscape(apiKey)
								ep = parsed.String()
							}
						}
					case "cryptopanic":
						if host == "cryptopanic.com" {
							if pathEmpty {
								parsed.Path = "/api/v1/posts/"
								parsed.RawQuery = "auth_token=" + url.QueryEscape(apiKey) + "&public=true"
								ep = parsed.String()
							}
						}
					case "marketaux":
						if host == "api.marketaux.com" {
							if pathEmpty {
								parsed.Path = "/v1/news/all"
								parsed.RawQuery = "language=en&limit=1&api_token=" + url.QueryEscape(apiKey)
								ep = parsed.String()
							}
						}
					case "fmp":
						if host == "financialmodelingprep.com" {
							if pathEmpty {
								parsed.Path = "/stable/news/general-latest"
								parsed.RawQuery = "limit=1&apikey=" + url.QueryEscape(apiKey)
								ep = parsed.String()
							}
						}
					case "twelvedata":
						if host == "api.twelvedata.com" {
							if pathEmpty {
								parsed.Path = "/quote"
								parsed.RawQuery = "symbol=AAPL&apikey=" + url.QueryEscape(apiKey)
								ep = parsed.String()
							}
						}
					case "massive":
						if host == "api.massive.com" {
							if pathEmpty {
								parsed.Path = "/v2/reference/news"
								parsed.RawQuery = "limit=1"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"Authorization": "Bearer " + apiKey,
							}
						}
					}
				}
			}
			if parsed, pErr := url.Parse(ep); pErr == nil && (parsed.Path == "" || parsed.Path == "/") {
				host := strings.ToLower(parsed.Hostname())
				switch rec.ID {
				case "rugcheck":
					if host == "api.rugcheck.xyz" {
						parsed.Path = "/v1/tokens/So11111111111111111111111111111111111111112/report/summary"
						ep = parsed.String()
					}
				case "solana":
					if host == "api.geckoterminal.com" {
						parsed.Path = "/api/v2/networks/solana/trending_pools"
						ep = parsed.String()
					}
				case "geckoterminal_dex":
					if host == "api.geckoterminal.com" {
						parsed.Path = "/api/v2/networks/base/trending_pools"
						ep = parsed.String()
					}
				case "cftc_cot":
					if host == "publicreporting.cftc.gov" {
						parsed.Path = "/resource/gpe5-46if.json"
						parsed.RawQuery = "$limit=1"
						ep = parsed.String()
					}
				case "us_treasury":
					if host == "home.treasury.gov" {
						yr := s.now().UTC().Format("2006")
						parsed.Path = "/resource-center/data-chart-center/interest-rates/daily-treasury-rates.csv/" + yr + "/all"
						parsed.RawQuery = "type=daily_treasury_yield_curve&field_tdr_date_value=" + yr + "&page&_format=csv"
						ep = parsed.String()
					}
				case "defillama":
					if host == "api.llama.fi" {
						parsed.Path = "/overview/dexs"
						parsed.RawQuery = "excludeTotalDataChart=true&excludeTotalDataChartBreakdown=true"
						ep = parsed.String()
					}
				case "etf_flows":
					if host == "farside.co.uk" {
						parsed.Path = "/btc/"
						ep = parsed.String()
					}
				case "btc_onchain":
					if host == "mempool.space" {
						parsed.Path = "/api/v1/fees/recommended"
						ep = parsed.String()
					}
				case "fred":
					if host == "fred.stlouisfed.org" {
						parsed.Path = "/graph/fredgraph.csv"
						parsed.RawQuery = "id=DGS10"
						ep = parsed.String()
					}
				case "sec_edgar":
					if host == "data.sec.gov" {
						parsed.Path = "/submissions/CIK0000320193.json"
						ep = parsed.String()
						if extraHeaders == nil {
							extraHeaders = map[string]string{}
						}
						extraHeaders["User-Agent"] = "FasedApp/1.0 (contact@fased.ai)"
					}
				}
			}
			req, reqErr = http.NewRequestWithContext(probeCtx, http.MethodGet, ep, nil)
			if reqErr == nil {
				req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; FasedApp/1.0)")
				for hk, hv := range extraHeaders {
					req.Header.Set(hk, hv)
				}
			}
		}
		if reqErr != nil {
			status = "error"
			probeErr = "invalid plugin endpoint"
		} else {
			resp, doErr := client.Do(req)
			if doErr != nil {
				status = "error"
				probeErr = "connection probe failed"
			} else {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode >= 500 || resp.StatusCode == 401 || resp.StatusCode == 403 {
					status = "error"
					probeErr = "HTTP " + http.StatusText(resp.StatusCode)
				}
			}
		}
		rec.LastCheckedAt = nowSec
		rec.LastStatus = status
		rec.LastLatencyMs = time.Since(start).Milliseconds()
		rec.LastError = probeErr
	}

	s.pluginsMu.Lock()
	doc, err = s.loadDataPluginsLocked()
	if err == nil {
		for i := range doc.Plugins {
			if doc.Plugins[i].ID == cleanID {
				doc.Plugins[i].LastCheckedAt = rec.LastCheckedAt
				doc.Plugins[i].LastStatus = rec.LastStatus
				doc.Plugins[i].LastLatencyMs = rec.LastLatencyMs
				doc.Plugins[i].LastError = rec.LastError
				_ = s.saveDataPluginsLocked(doc)
				rec = doc.Plugins[i]
				break
			}
		}
	}
	s.pluginsMu.Unlock()
	return toDataPluginView(rec), nil
}

func (h *HTTPHandler) dataPluginsAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "data-plugins", 120) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/data-plugins"), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	switch {
	case rel == "":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		resp, err := h.store.ListDataPlugins()
		if err != nil {
			writeError(w, 500, "data plugins unavailable")
			return
		}
		writeJSON(w, 200, resp)

	case rel == "custom":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in CustomDataPluginInput
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		created, err := h.store.AddCustomDataPlugin(ctx, in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, created)

	case strings.HasPrefix(rel, "custom/") && !strings.Contains(strings.TrimPrefix(rel, "custom/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "custom/")
		deleted, err := h.store.DeleteCustomDataPlugin(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "custom plugin not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	case strings.HasSuffix(rel, "/test"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(rel, "/test")
		view, err := h.store.TestDataPlugin(ctx, id)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "data plugin not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, view)

	case !strings.Contains(rel, "/"):
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var patch DataPluginPatch
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &patch) {
			return
		}
		if patch.Endpoint != nil || patch.APIKey != nil || patch.APISecret != nil || patch.TradingEnabled != nil {
			if _, ok := h.requireStepUpIfOwnerAuthConfigured(w, r, token, "data-plugin", "*", false); !ok {
				return
			}
		}
		updated, err := h.store.UpdateDataPlugin(ctx, rel, patch)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "data plugin not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, updated)

	default:
		writeError(w, 404, "unknown data-plugins operation")
	}
}
