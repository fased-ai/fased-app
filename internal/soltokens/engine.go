package soltokens

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	defaultJupTokensV2URL   = "https://api.jup.ag/tokens/v2/search"
	fallbackJupTokensURL    = "https://lite-api.jup.ag/tokens/v2/search"
	defaultJupTokensV2Root  = "https://api.jup.ag/tokens/v2"
	fallbackJupTokensV2Root = "https://lite-api.jup.ag/tokens/v2"
	datapiJupAssetsRoot     = "https://datapi.jup.ag/v1/assets"
	defaultJupPriceV3URL    = "https://api.jup.ag/price/v3"
	fallbackJupPriceURL     = "https://lite-api.jup.ag/price/v3"
	krakenSOLTickerURL      = "https://api.kraken.com/0/public/Ticker?pair=SOLUSD"

	metaCacheTTL         = 24 * time.Hour
	priceCacheTTL        = 30 * time.Second
	discoverCacheTTL     = 60 * time.Second
	maxUpstreamRespBytes = 2 * 1024 * 1024
	maxDiscoverRespBytes = 16 * 1024 * 1024
	maxOffchainJSONBytes = 64 * 1024
)

// AccountReader reads raw Solana accounts via a wallet's signer-encrypted RPC for on-chain metadata fallback.
type AccountReader struct {
	WalletID string
	Read     func(context.Context, string, []string) (custody.WalletAccountsRPCResult, error)
}

type tokenKey struct{ mint, walletID string }

func (r *AccountReader) key(mint string) tokenKey {
	if r == nil {
		return tokenKey{mint: mint}
	}
	return tokenKey{mint, r.WalletID}
}

// TokenMeta describes a Solana token resolved via pinned registry, Helius DAS, Jupiter v2, or on-chain metadata.
type TokenMeta struct {
	Mint                    string   `json:"mint"`
	Symbol                  string   `json:"symbol"`
	Name                    string   `json:"name"`
	Decimals                uint8    `json:"decimals"`
	TokenProgram            string   `json:"tokenProgram"` // native | spl | token-2022
	LogoURI                 string   `json:"logoUri"`
	RemoteLogoURI           string   `json:"-"`
	PriceUSD                float64  `json:"priceUsd,omitempty"`
	Change24hPct            *float64 `json:"change24hPct,omitempty"`
	LiquidityUSD            float64  `json:"liquidityUsd,omitempty"`
	MarketCapUSD            float64  `json:"marketCapUsd,omitempty"`
	Volume24hUSD            float64  `json:"volume24hUsd,omitempty"`
	NetVolume24hUSD         float64  `json:"netVolume24hUsd,omitempty"`
	CreatedAtSec            int64    `json:"createdAtSec,omitempty"`
	CirculatingSupply       float64  `json:"circulatingSupply,omitempty"`
	TotalSupply             float64  `json:"totalSupply,omitempty"`
	FDVUSD                  float64  `json:"fdvUsd,omitempty"`
	Verified                *bool    `json:"verified,omitempty"`
	OrganicScore            *float64 `json:"organicScore,omitempty"`
	OrganicLabel            string   `json:"organicLabel,omitempty"`
	IsSus                   bool     `json:"isSus,omitempty"`
	MintAuthorityDisabled   *bool    `json:"mintAuthorityDisabled,omitempty"`
	FreezeAuthorityDisabled *bool    `json:"freezeAuthorityDisabled,omitempty"`
	Tags                    []string `json:"tags,omitempty"`
	Source                  string   `json:"source,omitempty"`
	UpdatedAt               int64    `json:"updatedAt,omitempty"`
}

// TokenPrice stores cached USD spot pricing for a Solana mint.
type TokenPrice struct {
	Mint         string   `json:"mint"`
	USDPrice     float64  `json:"usdPrice"`
	Change24hPct *float64 `json:"change24hPct,omitempty"`
	LiquidityUSD float64  `json:"liquidityUsd,omitempty"`
	UpdatedAt    int64    `json:"updatedAt"`
}

// Config configures the Universal Solana Token Engine.
type Config struct {
	DataDir          string
	HTTPTransport    http.RoundTripper
	APIKeyFunc       func() string
	GoPlusAPIKeyFunc func() string
	QuotaCheck       func(source string) error
	QuotaRecord      func(source, host string, count int)
	FixtureMode      bool
	TokensBaseURL    string // Optional override for tests
	PriceBaseURL     string // Optional override for tests
	KrakenSOLURL     string // Optional override for tests
	RugCheckBaseURL  string // Optional override for tests
	GoPlusBaseURL    string // Optional override for tests
	Now              func() time.Time
}

// Engine manages 3-layer Solana token metadata, search, pricing, CSP-safe icon proxying, and security auditing.
type Engine struct {
	cfg                Config
	db                 *sql.DB
	iconDir            string
	httpClient         *http.Client
	iconClient         *http.Client
	mu                 sync.RWMutex
	iconMu             sync.Mutex
	iconInflight       map[string]*iconCall
	auditMu            sync.Mutex
	auditCache         map[tokenKey]cachedAudit
	discoverMu         sync.Mutex
	discoverCache      map[string]cachedDiscover
	verifiedCatalog    []TokenMeta
	verifiedCatalogExp time.Time
	verifiedInflight   *verifiedCatalogCall
	pinned             map[string]TokenMeta
	pinnedList         []TokenMeta
	// RPC evidence stays in memory, scoped to the selected wallet.
	readerMeta map[tokenKey]TokenMeta
}

type verifiedCatalogCall struct {
	done  chan struct{}
	items []TokenMeta
	err   error
}

type cachedDiscover struct {
	items     []TokenMeta
	expiresAt time.Time
}

type iconCall struct {
	done chan struct{}
	data []byte
	ct   string
	err  error
}

// ProxyIconPath returns the canonical same-origin icon proxy URL for a mint.
func ProxyIconPath(mint string) string {
	clean := strings.TrimSpace(mint)
	if clean == "" {
		return ""
	}
	return "/api/v1/solana/token-icon?mint=" + url.QueryEscape(clean)
}

func boolPtr(v bool) *bool        { return &v }
func floatPtr(v float64) *float64 { return &v }

func buildPinnedTokens() (map[string]TokenMeta, []TokenMeta) {
	list := []TokenMeta{
		{
			Mint:                    onchain.SOL,
			Symbol:                  "SOL",
			Name:                    "Solana",
			Decimals:                9,
			TokenProgram:            "native",
			LogoURI:                 "/wen/sol-icon.svg",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(100),
			MintAuthorityDisabled:   boolPtr(true),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:                    "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
			Symbol:                  "USDC",
			Name:                    "USD Coin",
			Decimals:                6,
			TokenProgram:            "spl",
			RemoteLogoURI:           "https://raw.githubusercontent.com/solana-labs/token-list/main/assets/mainnet/EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v/logo.png",
			PriceUSD:                1.0,
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(100),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(false),
			Source:                  "pinned",
		},
		{
			Mint:                    "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB",
			Symbol:                  "USDT",
			Name:                    "Tether USD",
			Decimals:                6,
			TokenProgram:            "spl",
			PriceUSD:                1.0,
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(99),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(false),
			Source:                  "pinned",
		},
		{
			Mint:                    onchain.WENMiningMainnetBTCMint,
			Symbol:                  "cbBTC",
			Name:                    "Coinbase Wrapped BTC",
			Decimals:                8,
			TokenProgram:            "spl",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(98),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(false),
			Source:                  "pinned",
		},
		{
			Mint:         onchain.WENMiningDevnetBTCMint,
			Symbol:       "cbBTC",
			Name:         "Coinbase Wrapped BTC",
			Decimals:     8,
			TokenProgram: "spl",
			Verified:     boolPtr(true),
			OrganicScore: floatPtr(98),
			Source:       "pinned",
		},
		{
			Mint:                    "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN",
			Symbol:                  "JUP",
			Name:                    "Jupiter",
			Decimals:                6,
			TokenProgram:            "spl",
			RemoteLogoURI:           "https://static.jup.ag/jup/icon.png",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(99),
			MintAuthorityDisabled:   boolPtr(true),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:                    "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263",
			Symbol:                  "BONK",
			Name:                    "Bonk",
			Decimals:                5,
			TokenProgram:            "spl",
			RemoteLogoURI:           "https://arweave.net/hQiPZOsRZXGXBJd_82PhVdlM_hACsT_q6wqwf5cSY7I",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(97),
			MintAuthorityDisabled:   boolPtr(true),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:                    "EKpQGSJtjMFqKZ9KQanSqYXRcF8fBopzLHYxdM65zcjm",
			Symbol:                  "WIF",
			Name:                    "dogwifhat",
			Decimals:                6,
			TokenProgram:            "spl",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(95),
			MintAuthorityDisabled:   boolPtr(true),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:                    "J1toso1uCk3RLmjorhTtrVwY9HJ7X8V9yYac6Y7kGCPn",
			Symbol:                  "JitoSOL",
			Name:                    "Jito Staked SOL",
			Decimals:                9,
			TokenProgram:            "spl",
			RemoteLogoURI:           "https://storage.googleapis.com/token-metadata/JitoSOL-256.png",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(99),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:                    "mSoLzYCxHdYgdzU16g5QSh3i5K3z3KZK7ytfqcJm7So",
			Symbol:                  "mSOL",
			Name:                    "Marinade staked SOL",
			Decimals:                9,
			TokenProgram:            "spl",
			RemoteLogoURI:           "https://raw.githubusercontent.com/solana-labs/token-list/main/assets/mainnet/mSoLzYCxHdYgdzU16g5QSh3i5K3z3KZK7ytfqcJm7So/logo.png",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(98),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:                    "jtojtomepa8beP8AuQc6eXt5FriJwfFMwQx2v2f9mCL",
			Symbol:                  "JTO",
			Name:                    "Jito",
			Decimals:                9,
			TokenProgram:            "spl",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(96),
			MintAuthorityDisabled:   boolPtr(true),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:                    "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp",
			Symbol:                  "AAPLx",
			Name:                    "Apple xStock (Backed)",
			Decimals:                8,
			TokenProgram:            "token-2022",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(92),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(true),
			Tags:                    []string{"rwa", "stock", "xstocks"},
			Source:                  "pinned",
		},
		{
			Mint:                    "Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh",
			Symbol:                  "NVDAx",
			Name:                    "NVIDIA xStock (Backed)",
			Decimals:                8,
			TokenProgram:            "token-2022",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(94),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(true),
			Tags:                    []string{"rwa", "stock", "xstocks"},
			Source:                  "pinned",
		},
		{
			Mint:                    "XsDoVfqeBukxuZHWhdvWHBhgEHjGNst4MLodqsJHzoB",
			Symbol:                  "TSLAx",
			Name:                    "Tesla xStock (Backed)",
			Decimals:                8,
			TokenProgram:            "token-2022",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(93),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(true),
			Tags:                    []string{"rwa", "stock", "xstocks"},
			Source:                  "pinned",
		},
		{
			Mint:                    "XsoCS1TfEyfFhfvj8EtZ528L3CaKBDBRqRapnBbDF2W",
			Symbol:                  "SPYx",
			Name:                    "S&P 500 xStock (Backed)",
			Decimals:                8,
			TokenProgram:            "token-2022",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(94),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(true),
			Tags:                    []string{"rwa", "stock", "xstocks"},
			Source:                  "pinned",
		},
		{
			Mint:                    "XsP7xzNPvEHS1m6qfanPUGjNmdnmsLKEoNAnHjdxxyZ",
			Symbol:                  "MSTRx",
			Name:                    "MicroStrategy xStock (Backed)",
			Decimals:                8,
			TokenProgram:            "token-2022",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(92),
			MintAuthorityDisabled:   boolPtr(false),
			FreezeAuthorityDisabled: boolPtr(true),
			Tags:                    []string{"rwa", "stock", "xstocks"},
			Source:                  "pinned",
		},
		{
			Mint:                    "4k3Dyjzvzp8eMZWUXbBCjEvwSkkk59S5iCNLY3QrkX6R",
			Symbol:                  "RAY",
			Name:                    "Raydium",
			Decimals:                6,
			TokenProgram:            "spl",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(97),
			MintAuthorityDisabled:   boolPtr(true),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:                    "HZ1JovNiVvGrGNiiYvEozEVgZ58xaU3RKwX8eACQBCt3",
			Symbol:                  "PYTH",
			Name:                    "Pyth Network",
			Decimals:                6,
			TokenProgram:            "spl",
			Verified:                boolPtr(true),
			OrganicScore:            floatPtr(96),
			MintAuthorityDisabled:   boolPtr(true),
			FreezeAuthorityDisabled: boolPtr(true),
			Source:                  "pinned",
		},
		{
			Mint:         "3NZ9JMVBmGAqocybic2c7LQCJScmgsAZ6vQqTDzcqmJh",
			Symbol:       "WBTC",
			Name:         "Wrapped BTC (Portal)",
			Decimals:     8,
			TokenProgram: "spl",
			Verified:     boolPtr(true),
			OrganicScore: floatPtr(95),
			Source:       "pinned",
		},
		{
			Mint:         "7vfCXTUXx5WJV5JADk17DUJ4ksgau7utNKj4b963voxs",
			Symbol:       "WETH",
			Name:         "Wrapped Ether (Portal)",
			Decimals:     8,
			TokenProgram: "spl",
			Verified:     boolPtr(true),
			OrganicScore: floatPtr(95),
			Source:       "pinned",
		},
	}
	for _, pair := range [][2]string{
		{onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID},
		{custody.EffectiveDevnetProgramID(), custody.EffectiveDevnetLedgerID()},
	} {
		if devnetSatMint, err := onchain.WENMiningMintPDA(pair[0], pair[1]); err == nil && devnetSatMint != "" {
			list = append(list, TokenMeta{
				Mint:                    devnetSatMint,
				Symbol:                  "WENSAT",
				Name:                    "WEN Satcoin",
				Decimals:                9,
				TokenProgram:            "spl",
				Verified:                boolPtr(true),
				OrganicScore:            floatPtr(100),
				MintAuthorityDisabled:   boolPtr(false),
				FreezeAuthorityDisabled: boolPtr(true),
				Source:                  "pinned",
			})
		}
	}
	m := make(map[string]TokenMeta, len(list))
	for i := range list {
		if list[i].LogoURI == "" {
			list[i].LogoURI = ProxyIconPath(list[i].Mint)
		}
		m[list[i].Mint] = list[i]
	}
	return m, list
}

// NewEngine opens (or creates) the SQLite-backed Universal Solana Token Engine.
func NewEngine(cfg Config) (*Engine, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, errors.New("dataDir required for soltokens engine")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	iconDir := filepath.Join(cfg.DataDir, "token-icons")
	if err := os.MkdirAll(iconDir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(cfg.DataDir, "solana-tokens.sqlite")
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousNormal,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, err
	}
	if err := initSchema(db); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	_ = os.Chmod(dbPath, 0o600)

	rt := cfg.HTTPTransport
	if rt == nil {
		rt = netguard.NewSafeTransport(netguard.Options{
			DialTimeout:           5 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 8 * time.Second,
		})
	}
	apiClient := &http.Client{
		Transport: rt,
		Timeout:   10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirects disabled on token api")
		},
	}
	iconClient := &http.Client{
		Transport: rt,
		Timeout:   5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many icon redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("icon redirect must use https")
			}
			return nil
		},
	}
	pinnedMap, pinnedList := buildPinnedTokens()
	return &Engine{
		cfg:        cfg,
		db:         db,
		iconDir:    iconDir,
		httpClient: apiClient,
		iconClient: iconClient,
		pinned:     pinnedMap,
		pinnedList: pinnedList,
	}, nil
}

func initSchema(db *sql.DB) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS token_meta (
	mint TEXT PRIMARY KEY,
	symbol TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	decimals INTEGER NOT NULL DEFAULT 0,
	token_program TEXT NOT NULL DEFAULT 'spl',
	remote_logo_uri TEXT NOT NULL DEFAULT '',
	is_verified INTEGER NOT NULL DEFAULT -1,
	organic_score REAL NOT NULL DEFAULT -1,
	organic_label TEXT NOT NULL DEFAULT '',
	is_sus INTEGER NOT NULL DEFAULT 0,
	mint_auth_disabled INTEGER NOT NULL DEFAULT -1,
	freeze_auth_disabled INTEGER NOT NULL DEFAULT -1,
	liquidity_usd REAL NOT NULL DEFAULT 0,
	market_cap_usd REAL NOT NULL DEFAULT 0,
	circulating_supply REAL NOT NULL DEFAULT 0,
	total_supply REAL NOT NULL DEFAULT 0,
	fdv_usd REAL NOT NULL DEFAULT 0,
	volume_24h_usd REAL NOT NULL DEFAULT 0,
	net_volume_24h_usd REAL NOT NULL DEFAULT 0,
	created_at_sec INTEGER NOT NULL DEFAULT 0,
	tags_json TEXT NOT NULL DEFAULT '[]',
	source TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_token_meta_symbol ON token_meta(symbol);
CREATE TABLE IF NOT EXISTS token_prices (
	mint TEXT PRIMARY KEY,
	usd_price REAL NOT NULL DEFAULT 0,
	change_24h REAL,
	liquidity_usd REAL NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);
`
	if _, err := db.Exec(ddl); err != nil {
		return err
	}
	for _, alter := range []string{
		`ALTER TABLE token_meta ADD COLUMN circulating_supply REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE token_meta ADD COLUMN total_supply REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE token_meta ADD COLUMN fdv_usd REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE token_meta ADD COLUMN volume_24h_usd REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE token_meta ADD COLUMN net_volume_24h_usd REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE token_meta ADD COLUMN created_at_sec INTEGER NOT NULL DEFAULT 0`,
	} {
		_, _ = db.Exec(alter)
	}
	return nil
}

// Close closes the underlying SQLite connection.
func (e *Engine) Close() error {
	if e == nil || e.db == nil {
		return nil
	}
	sqliteutil.UnregisterDB(e.db)
	return e.db.Close()
}

// PruneCache bounds token_meta rows and cached token-icons/ files by LRU mtime/updated_at.
func (e *Engine) PruneCache(ctx context.Context, maxTokenMeta, maxIconFiles int) (int64, int, error) {
	if e == nil || e.db == nil {
		return 0, 0, nil
	}
	var prunedRows int64
	if maxTokenMeta > 0 {
		res, err := e.db.ExecContext(ctx, `
DELETE FROM token_meta
WHERE mint NOT IN (
	SELECT mint FROM token_meta ORDER BY updated_at DESC LIMIT ?
)`, maxTokenMeta)
		if err != nil {
			return 0, 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			prunedRows = n
		}
	}
	prunedIcons := 0
	if maxIconFiles > 0 && e.iconDir != "" {
		entries, err := os.ReadDir(e.iconDir)
		if err == nil && len(entries) > maxIconFiles {
			type iconEntry struct {
				path  string
				mtime int64
			}
			var files []iconEntry
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				if info, sErr := ent.Info(); sErr == nil && info.Mode().IsRegular() {
					files = append(files, iconEntry{
						path:  filepath.Join(e.iconDir, ent.Name()),
						mtime: info.ModTime().UnixNano(),
					})
				}
			}
			if len(files) > maxIconFiles {
				slices.SortFunc(files, func(a, b iconEntry) int {
					if a.mtime < b.mtime {
						return -1
					}
					if a.mtime > b.mtime {
						return 1
					}
					return 0
				})
				toRemove := len(files) - maxIconFiles
				for i := 0; i < toRemove; i++ {
					if os.Remove(files[i].path) == nil {
						prunedIcons++
					}
				}
			}
		}
	}
	return prunedRows, prunedIcons, nil
}

func triStateToInt(b *bool) int {
	if b == nil {
		return -1
	}
	if *b {
		return 1
	}
	return 0
}

func intToTriState(v int) *bool {
	if v < 0 {
		return nil
	}
	b := v > 0
	return &b
}

func (e *Engine) upsertMeta(ctx context.Context, m TokenMeta) {
	if e == nil || e.db == nil || strings.TrimSpace(m.Mint) == "" {
		return
	}
	if m.UpdatedAt == 0 {
		m.UpdatedAt = e.cfg.Now().Unix()
	}
	tagsJSON := "[]"
	if len(m.Tags) > 0 {
		if b, err := json.Marshal(m.Tags); err == nil {
			tagsJSON = string(b)
		}
	}
	orgScore := -1.0
	if m.OrganicScore != nil {
		orgScore = *m.OrganicScore
	}
	isSus := 0
	if m.IsSus {
		isSus = 1
	}
	prog := strings.TrimSpace(m.TokenProgram)
	if prog == "" {
		prog = "spl"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_, _ = e.db.ExecContext(ctx, `
INSERT INTO token_meta (
	mint, symbol, name, decimals, token_program, remote_logo_uri,
	is_verified, organic_score, organic_label, is_sus,
	mint_auth_disabled, freeze_auth_disabled, liquidity_usd, market_cap_usd,
	circulating_supply, total_supply, fdv_usd,
	volume_24h_usd, net_volume_24h_usd, created_at_sec,
	tags_json, source, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(mint) DO UPDATE SET
	symbol = CASE WHEN excluded.symbol != '' THEN excluded.symbol ELSE token_meta.symbol END,
	name = CASE WHEN excluded.name != '' THEN excluded.name ELSE token_meta.name END,
	decimals = CASE WHEN excluded.decimals > 0 THEN excluded.decimals ELSE token_meta.decimals END,
	token_program = CASE WHEN excluded.token_program != '' THEN excluded.token_program ELSE token_meta.token_program END,
	remote_logo_uri = CASE WHEN excluded.remote_logo_uri != '' THEN excluded.remote_logo_uri ELSE token_meta.remote_logo_uri END,
	is_verified = CASE WHEN excluded.is_verified >= 0 THEN excluded.is_verified ELSE token_meta.is_verified END,
	organic_score = CASE WHEN excluded.organic_score >= 0 THEN excluded.organic_score ELSE token_meta.organic_score END,
	organic_label = CASE WHEN excluded.organic_label != '' THEN excluded.organic_label ELSE token_meta.organic_label END,
	is_sus = excluded.is_sus,
	mint_auth_disabled = CASE WHEN excluded.mint_auth_disabled >= 0 THEN excluded.mint_auth_disabled ELSE token_meta.mint_auth_disabled END,
	freeze_auth_disabled = CASE WHEN excluded.freeze_auth_disabled >= 0 THEN excluded.freeze_auth_disabled ELSE token_meta.freeze_auth_disabled END,
	liquidity_usd = CASE WHEN excluded.liquidity_usd > 0 THEN excluded.liquidity_usd ELSE token_meta.liquidity_usd END,
	market_cap_usd = CASE WHEN excluded.market_cap_usd > 0 THEN excluded.market_cap_usd ELSE token_meta.market_cap_usd END,
	circulating_supply = CASE WHEN excluded.circulating_supply > 0 THEN excluded.circulating_supply ELSE token_meta.circulating_supply END,
	total_supply = CASE WHEN excluded.total_supply > 0 THEN excluded.total_supply ELSE token_meta.total_supply END,
	fdv_usd = CASE WHEN excluded.fdv_usd > 0 THEN excluded.fdv_usd ELSE token_meta.fdv_usd END,
	volume_24h_usd = CASE WHEN excluded.volume_24h_usd > 0 THEN excluded.volume_24h_usd ELSE token_meta.volume_24h_usd END,
	net_volume_24h_usd = CASE WHEN excluded.net_volume_24h_usd != 0 THEN excluded.net_volume_24h_usd ELSE token_meta.net_volume_24h_usd END,
	created_at_sec = CASE WHEN excluded.created_at_sec > 0 THEN excluded.created_at_sec ELSE token_meta.created_at_sec END,
	tags_json = CASE WHEN excluded.tags_json != '[]' THEN excluded.tags_json ELSE token_meta.tags_json END,
	source = CASE WHEN excluded.source != '' THEN excluded.source ELSE token_meta.source END,
	updated_at = excluded.updated_at
`,
		m.Mint, m.Symbol, m.Name, m.Decimals, prog, NormalizeIconURL(m.RemoteLogoURI),
		triStateToInt(m.Verified), orgScore, m.OrganicLabel, isSus,
		triStateToInt(m.MintAuthorityDisabled), triStateToInt(m.FreezeAuthorityDisabled),
		m.LiquidityUSD, m.MarketCapUSD, m.CirculatingSupply, m.TotalSupply, m.FDVUSD,
		m.Volume24hUSD, m.NetVolume24hUSD, m.CreatedAtSec,
		tagsJSON, m.Source, m.UpdatedAt,
	)
}

func (e *Engine) upsertPrice(ctx context.Context, p TokenPrice) {
	if e == nil || e.db == nil || strings.TrimSpace(p.Mint) == "" || p.USDPrice <= 0 || math.IsNaN(p.USDPrice) {
		return
	}
	if p.UpdatedAt == 0 {
		p.UpdatedAt = e.cfg.Now().Unix()
	}
	var ch any
	if p.Change24hPct != nil && !math.IsNaN(*p.Change24hPct) {
		ch = *p.Change24hPct
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_, _ = e.db.ExecContext(ctx, `
INSERT INTO token_prices (mint, usd_price, change_24h, liquidity_usd, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(mint) DO UPDATE SET
	usd_price = excluded.usd_price,
	change_24h = COALESCE(excluded.change_24h, token_prices.change_24h),
	liquidity_usd = CASE WHEN excluded.liquidity_usd > 0 THEN excluded.liquidity_usd ELSE token_prices.liquidity_usd END,
	updated_at = excluded.updated_at
`, p.Mint, p.USDPrice, ch, p.LiquidityUSD, p.UpdatedAt)
}

func (e *Engine) getMetaFast(ctx context.Context, mint string) (TokenMeta, bool) {
	pinnedMeta, isPinned := e.pinned[mint]
	if e.db == nil {
		return pinnedMeta, isPinned
	}
	e.mu.RLock()
	row := e.db.QueryRowContext(ctx, `
SELECT mint, symbol, name, decimals, token_program, remote_logo_uri,
       is_verified, organic_score, organic_label, is_sus,
       mint_auth_disabled, freeze_auth_disabled, liquidity_usd, market_cap_usd,
       circulating_supply, total_supply, fdv_usd,
       volume_24h_usd, net_volume_24h_usd, created_at_sec,
       tags_json, source, updated_at
FROM token_meta WHERE mint = ? AND source NOT IN ('onchain-t22','onchain-metaplex')`, mint)
	m, err := scanTokenMetaRow(row)
	pr, hasPrice := e.getCachedPriceNoLock(ctx, mint)
	e.mu.RUnlock()
	if err != nil {
		if isPinned && hasPrice {
			pinnedMeta.PriceUSD = pr.USDPrice
			pinnedMeta.Change24hPct = pr.Change24hPct
			if pinnedMeta.LiquidityUSD <= 0 && pr.LiquidityUSD > 0 {
				pinnedMeta.LiquidityUSD = pr.LiquidityUSD
			}
		}
		return pinnedMeta, isPinned
	}
	if hasPrice {
		if m.PriceUSD <= 0 && pr.USDPrice > 0 {
			m.PriceUSD = pr.USDPrice
		}
		if m.Change24hPct == nil && pr.Change24hPct != nil {
			m.Change24hPct = pr.Change24hPct
		}
		if m.LiquidityUSD <= 0 && pr.LiquidityUSD > 0 {
			m.LiquidityUSD = pr.LiquidityUSD
		}
	}
	if isPinned {
		// Merge dynamically resolved remote_logo_uri & live stats from SQLite onto pinned token defaults.
		if pinnedMeta.RemoteLogoURI == "" && m.RemoteLogoURI != "" {
			pinnedMeta.RemoteLogoURI = m.RemoteLogoURI
		}
		if m.PriceUSD > 0 {
			pinnedMeta.PriceUSD = m.PriceUSD
		}
		if m.Change24hPct != nil {
			pinnedMeta.Change24hPct = m.Change24hPct
		}
		if m.LiquidityUSD > 0 {
			pinnedMeta.LiquidityUSD = m.LiquidityUSD
		}
		if m.MarketCapUSD > 0 {
			pinnedMeta.MarketCapUSD = m.MarketCapUSD
		}
		if m.Volume24hUSD > 0 {
			pinnedMeta.Volume24hUSD = m.Volume24hUSD
		}
		if m.NetVolume24hUSD != 0 {
			pinnedMeta.NetVolume24hUSD = m.NetVolume24hUSD
		}
		if m.CreatedAtSec > 0 {
			pinnedMeta.CreatedAtSec = m.CreatedAtSec
		}
		if m.CirculatingSupply > 0 {
			pinnedMeta.CirculatingSupply = m.CirculatingSupply
		}
		if m.TotalSupply > 0 {
			pinnedMeta.TotalSupply = m.TotalSupply
		}
		if m.FDVUSD > 0 {
			pinnedMeta.FDVUSD = m.FDVUSD
		}
		if m.UpdatedAt > pinnedMeta.UpdatedAt {
			pinnedMeta.UpdatedAt = m.UpdatedAt
		}
		return pinnedMeta, true
	}
	if m.LogoURI == "" {
		m.LogoURI = ProxyIconPath(m.Mint)
	}
	return m, true
}

func (e *Engine) getCachedPriceNoLock(ctx context.Context, mint string) (TokenPrice, bool) {
	if e.db == nil {
		return TokenPrice{}, false
	}
	var (
		p  TokenPrice
		ch sql.NullFloat64
	)
	err := e.db.QueryRowContext(ctx, `
SELECT mint, usd_price, change_24h, liquidity_usd, updated_at
FROM token_prices WHERE mint = ?`, mint).Scan(&p.Mint, &p.USDPrice, &ch, &p.LiquidityUSD, &p.UpdatedAt)
	if err != nil || p.USDPrice <= 0 {
		return TokenPrice{}, false
	}
	if ch.Valid {
		v := ch.Float64
		p.Change24hPct = &v
	}
	return p, true
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTokenMetaRow(s rowScanner) (TokenMeta, error) {
	var (
		m         TokenMeta
		ver       int
		orgScore  float64
		isSus     int
		mintDis   int
		freezeDis int
		tagsJSON  string
	)
	if err := s.Scan(
		&m.Mint, &m.Symbol, &m.Name, &m.Decimals, &m.TokenProgram, &m.RemoteLogoURI,
		&ver, &orgScore, &m.OrganicLabel, &isSus,
		&mintDis, &freezeDis, &m.LiquidityUSD, &m.MarketCapUSD,
		&m.CirculatingSupply, &m.TotalSupply, &m.FDVUSD,
		&m.Volume24hUSD, &m.NetVolume24hUSD, &m.CreatedAtSec,
		&tagsJSON, &m.Source, &m.UpdatedAt,
	); err != nil {
		return TokenMeta{}, err
	}
	m.Verified = intToTriState(ver)
	if orgScore >= 0 {
		m.OrganicScore = floatPtr(orgScore)
	}
	m.IsSus = isSus > 0
	m.MintAuthorityDisabled = intToTriState(mintDis)
	m.FreezeAuthorityDisabled = intToTriState(freezeDis)
	_ = json.Unmarshal([]byte(tagsJSON), &m.Tags)
	m.LogoURI = ProxyIconPath(m.Mint)
	return m, nil
}

func (e *Engine) getCachedPrice(ctx context.Context, mint string) (TokenPrice, bool) {
	if e.db == nil {
		return TokenPrice{}, false
	}
	e.mu.RLock()
	var (
		p  TokenPrice
		ch sql.NullFloat64
	)
	err := e.db.QueryRowContext(ctx, `
SELECT mint, usd_price, change_24h, liquidity_usd, updated_at
FROM token_prices WHERE mint = ?`, mint).Scan(&p.Mint, &p.USDPrice, &ch, &p.LiquidityUSD, &p.UpdatedAt)
	e.mu.RUnlock()
	if err != nil || p.USDPrice <= 0 {
		return TokenPrice{}, false
	}
	if ch.Valid {
		v := ch.Float64
		p.Change24hPct = &v
	}
	return p, true
}

func (e *Engine) jupAPIKey() string {
	if e.cfg.APIKeyFunc != nil {
		return strings.TrimSpace(e.cfg.APIKeyFunc())
	}
	return ""
}

type jupTokenV2Item struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Symbol            string   `json:"symbol"`
	Icon              string   `json:"icon"`
	Decimals          uint8    `json:"decimals"`
	TokenProgram      string   `json:"tokenProgram"`
	IsVerified        *bool    `json:"isVerified"`
	OrganicScore      *float64 `json:"organicScore"`
	OrganicScoreLabel string   `json:"organicScoreLabel"`
	Tags              []string `json:"tags"`
	USDPrice          float64  `json:"usdPrice"`
	MCap              float64  `json:"mcap"`
	FDV               float64  `json:"fdv"`
	CircSupply        float64  `json:"circSupply"`
	TotalSupply       float64  `json:"totalSupply"`
	Liquidity         float64  `json:"liquidity"`
	FirstPool         *struct {
		ID        string `json:"id"`
		CreatedAt string `json:"createdAt"`
	} `json:"firstPool"`
	Stats24h *struct {
		PriceChange *float64 `json:"priceChange"`
		BuyVolume   float64  `json:"buyVolume"`
		SellVolume  float64  `json:"sellVolume"`
	} `json:"stats24h"`
	Audit *struct {
		IsSus                   bool  `json:"isSus"`
		MintAuthorityDisabled   *bool `json:"mintAuthorityDisabled"`
		FreezeAuthorityDisabled *bool `json:"freezeAuthorityDisabled"`
	} `json:"audit"`
}

func (e *Engine) lookupJupiterIconURL(ctx context.Context, mint string) string {
	if e == nil || strings.TrimSpace(mint) == "" {
		return ""
	}
	hits, err := e.fetchJupiterTokensV2(ctx, mint)
	if err != nil || len(hits) == 0 {
		return ""
	}
	for _, h := range hits {
		if h.Mint == mint && h.RemoteLogoURI != "" {
			return NormalizeIconURL(h.RemoteLogoURI)
		}
	}
	return NormalizeIconURL(hits[0].RemoteLogoURI)
}

func (e *Engine) batchResolveMissingIcons(ctx context.Context, list []TokenMeta) {
	if e == nil || e.cfg.FixtureMode || len(list) == 0 {
		return
	}
	var need []string
	seen := make(map[string]bool)
	for _, it := range list {
		mint := strings.TrimSpace(it.Mint)
		if mint == "" || mint == onchain.SOL || seen[mint] || strings.HasPrefix(it.LogoURI, "/wen/") {
			continue
		}
		if _, _, cached := e.readCachedIcon(mint); cached {
			continue
		}
		if meta, ok := e.getMetaFast(ctx, mint); ok && meta.RemoteLogoURI != "" {
			continue
		}
		seen[mint] = true
		need = append(need, mint)
		if len(need) >= 50 {
			break
		}
	}
	if len(need) == 0 {
		return
	}
	_, _ = e.fetchJupiterTokensV2(ctx, strings.Join(need, ","))
}

func (e *Engine) lookupDexScreenerIconURL(ctx context.Context, mint string) string {
	if e == nil || e.cfg.FixtureMode || strings.TrimSpace(mint) == "" {
		return ""
	}
	u := "https://api.dexscreener.com/latest/dex/tokens/" + url.PathEscape(strings.TrimSpace(mint))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/json")
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return ""
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamRespBytes))
	_ = resp.Body.Close()
	if rErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	var doc struct {
		Pairs []struct {
			BaseToken struct {
				Address string `json:"address"`
				Name    string `json:"name"`
				Symbol  string `json:"symbol"`
			} `json:"baseToken"`
			Info struct {
				ImageURL string `json:"imageUrl"`
			} `json:"info"`
		} `json:"pairs"`
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Pairs) == 0 {
		return ""
	}
	for _, p := range doc.Pairs {
		var sym, name string
		if strings.EqualFold(p.BaseToken.Address, mint) {
			sym = strings.TrimSpace(p.BaseToken.Symbol)
			name = strings.TrimSpace(p.BaseToken.Name)
		} else {
			continue
		}
		if img := NormalizeIconURL(p.Info.ImageURL); img != "" {
			e.upsertMeta(ctx, TokenMeta{
				Mint:          mint,
				Symbol:        sym,
				Name:          name,
				LogoURI:       ProxyIconPath(mint),
				RemoteLogoURI: img,
				Source:        "dexscreener",
				UpdatedAt:     e.cfg.Now().Unix(),
			})
			return img
		}
	}
	return ""
}

func (e *Engine) fetchJupiterTokensV2(ctx context.Context, query string) ([]TokenMeta, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if e.cfg.QuotaCheck != nil {
		if qErr := e.cfg.QuotaCheck("tokens"); qErr != nil {
			return nil, qErr
		}
	}
	key := e.jupAPIKey()
	endpoints := []string{}
	if e.cfg.TokensBaseURL != "" {
		endpoints = append(endpoints, e.cfg.TokensBaseURL)
	} else if key != "" {
		endpoints = append(endpoints, defaultJupTokensV2URL, fallbackJupTokensURL)
	} else {
		endpoints = append(endpoints, fallbackJupTokensURL, defaultJupTokensV2URL)
	}

	var lastErr error
	for _, base := range endpoints {
		u := base + "?query=" + url.QueryEscape(q)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Accept", "application/json")
		if key != "" && strings.Contains(base, "api.jup.ag") && !strings.Contains(base, "lite-api.jup.ag") {
			req.Header.Set("x-api-key", key)
		}
		resp, err := e.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamRespBytes))
		resp.Body.Close()
		if rErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("jupiter tokens status %d", resp.StatusCode)
			continue
		}
		var items []jupTokenV2Item
		if jErr := json.Unmarshal(raw, &items); jErr != nil {
			lastErr = jErr
			continue
		}
		if e.cfg.QuotaRecord != nil {
			host := "api.jup.ag"
			if parsedU, pErr := url.Parse(base); pErr == nil && parsedU.Hostname() != "" {
				host = parsedU.Hostname()
			}
			e.cfg.QuotaRecord("tokens", host, 1)
		}
		now := e.cfg.Now().Unix()
		out := make([]TokenMeta, 0, len(items))
		for _, it := range items {
			m, ok := parseJupTokenV2Item(it, now)
			if !ok {
				continue
			}
			e.upsertMeta(ctx, m)
			if m.PriceUSD > 0 {
				e.upsertPrice(ctx, TokenPrice{
					Mint:         m.Mint,
					USDPrice:     m.PriceUSD,
					Change24hPct: m.Change24hPct,
					LiquidityUSD: m.LiquidityUSD,
					UpdatedAt:    now,
				})
			}
			out = append(out, m)
		}
		return out, nil
	}
	return nil, lastErr
}

func parseJupTokenV2Item(it jupTokenV2Item, now int64) (TokenMeta, bool) {
	mint := strings.TrimSpace(it.ID)
	if mint == "" {
		return TokenMeta{}, false
	}
	prog := "spl"
	if strings.TrimSpace(it.TokenProgram) == custody.SolanaToken2022 {
		prog = "token-2022"
	} else if mint == onchain.SOL {
		prog = "native"
	}
	m := TokenMeta{
		Mint:              mint,
		Symbol:            strings.TrimSpace(it.Symbol),
		Name:              strings.TrimSpace(it.Name),
		Decimals:          it.Decimals,
		TokenProgram:      prog,
		LogoURI:           ProxyIconPath(mint),
		RemoteLogoURI:     NormalizeIconURL(it.Icon),
		PriceUSD:          it.USDPrice,
		LiquidityUSD:      it.Liquidity,
		MarketCapUSD:      it.MCap,
		CirculatingSupply: it.CircSupply,
		TotalSupply:       it.TotalSupply,
		FDVUSD:            it.FDV,
		Verified:          it.IsVerified,
		OrganicScore:      it.OrganicScore,
		OrganicLabel:      strings.TrimSpace(it.OrganicScoreLabel),
		Tags:              it.Tags,
		Source:            "jupiter-v2",
		UpdatedAt:         now,
	}
	if mint == onchain.SOL {
		m.LogoURI = "/wen/sol-icon.svg"
	}
	if it.FirstPool != nil && strings.TrimSpace(it.FirstPool.CreatedAt) != "" {
		rawTs := strings.TrimSpace(it.FirstPool.CreatedAt)
		if parsed, err := time.Parse(time.RFC3339Nano, rawTs); err == nil {
			m.CreatedAtSec = parsed.UTC().Unix()
		} else if parsed, err := time.Parse(time.RFC3339, rawTs); err == nil {
			m.CreatedAtSec = parsed.UTC().Unix()
		}
	}
	if it.Stats24h != nil {
		if it.Stats24h.PriceChange != nil && !math.IsNaN(*it.Stats24h.PriceChange) && !math.IsInf(*it.Stats24h.PriceChange, 0) {
			v := *it.Stats24h.PriceChange
			m.Change24hPct = &v
		}
		buyV := it.Stats24h.BuyVolume
		sellV := it.Stats24h.SellVolume
		if !math.IsNaN(buyV) && !math.IsInf(buyV, 0) && !math.IsNaN(sellV) && !math.IsInf(sellV, 0) {
			if buyV > 0 || sellV > 0 {
				m.Volume24hUSD = buyV + sellV
				m.NetVolume24hUSD = buyV - sellV
			}
		}
	}
	if it.Audit != nil {
		m.IsSus = it.Audit.IsSus
		m.MintAuthorityDisabled = it.Audit.MintAuthorityDisabled
		m.FreezeAuthorityDisabled = it.Audit.FreezeAuthorityDisabled
	}
	return m, true
}

func normalizeDiscoverCategory(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return "all"
	case "toptraded", "top_traded":
		return "toptraded"
	case "trending", "toptrending":
		return "trending"
	case "defi":
		return "defi"
	case "stocks", "stock", "xstocks", "equities":
		return "stocks"
	case "etfs", "etf":
		return "etfs"
	case "commodities", "commodity":
		return "commodities"
	case "rwa", "rwas":
		return "rwa"
	case "bridged", "wrapped":
		return "bridged"
	case "memes", "meme":
		return "memes"
	case "verified":
		return "verified"
	default:
		return "all"
	}
}

func (e *Engine) jupV2RootEndpoints() []string {
	key := e.jupAPIKey()
	if e.cfg.TokensBaseURL != "" {
		root := strings.TrimRight(strings.TrimSuffix(strings.TrimSpace(e.cfg.TokensBaseURL), "/search"), "/")
		return []string{root}
	}
	if key != "" {
		return []string{defaultJupTokensV2Root, fallbackJupTokensV2Root, datapiJupAssetsRoot}
	}
	return []string{fallbackJupTokensV2Root, datapiJupAssetsRoot, defaultJupTokensV2Root}
}

func (e *Engine) fetchJupiterDiscoverPath(ctx context.Context, pathWithQuery string) ([]TokenMeta, error) {
	if e.cfg.QuotaCheck != nil {
		if qErr := e.cfg.QuotaCheck("tokens"); qErr != nil {
			return nil, qErr
		}
	}
	key := e.jupAPIKey()
	var lastErr error
	for _, root := range e.jupV2RootEndpoints() {
		u := root + pathWithQuery
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Accept", "application/json")
		if key != "" && strings.Contains(root, "api.jup.ag") && !strings.Contains(root, "lite-api.jup.ag") {
			req.Header.Set("x-api-key", key)
		}
		resp, err := e.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxDiscoverRespBytes))
		resp.Body.Close()
		if rErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("jupiter discover status %d", resp.StatusCode)
			continue
		}
		var items []jupTokenV2Item
		if jErr := json.Unmarshal(raw, &items); jErr != nil {
			lastErr = jErr
			continue
		}
		if e.cfg.QuotaRecord != nil {
			host := "api.jup.ag"
			if parsedU, pErr := url.Parse(root); pErr == nil && parsedU.Hostname() != "" {
				host = parsedU.Hostname()
			}
			e.cfg.QuotaRecord("tokens", host, 1)
		}
		now := e.cfg.Now().Unix()
		out := make([]TokenMeta, 0, len(items))
		for _, it := range items {
			if m, ok := parseJupTokenV2Item(it, now); ok {
				out = append(out, m)
			}
		}
		return out, nil
	}
	return nil, lastErr
}

func isBridgedSolanaToken(m TokenMeta) bool {
	sym := strings.ToUpper(strings.TrimSpace(m.Symbol))
	name := strings.ToLower(strings.TrimSpace(m.Name))
	switch sym {
	case "CBBTC", "WBTC", "WETH", "TBTC", "ZBTC", "SOLVBTC", "USDE", "SUSDE", "EURC", "PYUSD", "USDG", "WBNB", "WAVAX":
		return true
	}
	if strings.Contains(name, "wormhole") || strings.Contains(name, "portal") || strings.Contains(name, "wrapped ") || strings.Contains(name, "bridged") {
		return true
	}
	for _, tg := range m.Tags {
		l := strings.ToLower(strings.TrimSpace(tg))
		if l == "wormhole" || l == "portal" || l == "bridged" || l == "wrapped" {
			return true
		}
	}
	return false
}

func (e *Engine) fixtureDiscoverTokens(category string) []TokenMeta {
	now := e.cfg.Now().Unix()
	chg := func(v float64) *float64 { return &v }
	all := []TokenMeta{
		{Mint: onchain.SOL, Symbol: "SOL", Name: "Solana", Decimals: 9, TokenProgram: "native", LogoURI: "/wen/sol-icon.svg", PriceUSD: 218.45, Change24hPct: chg(3.42), LiquidityUSD: 840000000, MarketCapUSD: 104000000000, Volume24hUSD: 3420000000, NetVolume24hUSD: 145000000, CreatedAtSec: now - 86400*1200, Verified: boolPtr(true), OrganicScore: floatPtr(100), Tags: []string{"verified", "defi"}, Source: "fixture"},
		{Mint: "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN", Symbol: "JUP", Name: "Jupiter", Decimals: 6, TokenProgram: "spl", LogoURI: ProxyIconPath("JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN"), PriceUSD: 1.12, Change24hPct: chg(5.18), LiquidityUSD: 62000000, MarketCapUSD: 1510000000, Volume24hUSD: 185000000, NetVolume24hUSD: 12400000, CreatedAtSec: now - 86400*365, Verified: boolPtr(true), OrganicScore: floatPtr(99), Tags: []string{"verified", "defi"}, Source: "fixture"},
		{Mint: "4k3Dyjzvzp8eMZWUXbBCjEvwSkkk59S5iCNLY3QrkX6R", Symbol: "RAY", Name: "Raydium", Decimals: 6, TokenProgram: "spl", LogoURI: ProxyIconPath("4k3Dyjzvzp8eMZWUXbBCjEvwSkkk59S5iCNLY3QrkX6R"), PriceUSD: 4.82, Change24hPct: chg(2.91), LiquidityUSD: 48000000, MarketCapUSD: 1390000000, Volume24hUSD: 142000000, NetVolume24hUSD: 8200000, CreatedAtSec: now - 86400*900, Verified: boolPtr(true), OrganicScore: floatPtr(97), Tags: []string{"verified", "defi"}, Source: "fixture"},
		{Mint: "HZ1JovNiVvGrGNiiYvEozEVgZ58xaU3RKwX8eACQBCt3", Symbol: "PYTH", Name: "Pyth Network", Decimals: 6, TokenProgram: "spl", LogoURI: ProxyIconPath("HZ1JovNiVvGrGNiiYvEozEVgZ58xaU3RKwX8eACQBCt3"), PriceUSD: 0.44, Change24hPct: chg(-1.24), LiquidityUSD: 28000000, MarketCapUSD: 1600000000, Volume24hUSD: 94000000, NetVolume24hUSD: -3100000, CreatedAtSec: now - 86400*500, Verified: boolPtr(true), OrganicScore: floatPtr(96), Tags: []string{"verified", "defi"}, Source: "fixture"},
		{Mint: "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263", Symbol: "BONK", Name: "Bonk", Decimals: 5, TokenProgram: "spl", LogoURI: ProxyIconPath("DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"), PriceUSD: 0.0000314, Change24hPct: chg(14.8), LiquidityUSD: 35000000, MarketCapUSD: 2350000000, Volume24hUSD: 268000000, NetVolume24hUSD: 19200000, CreatedAtSec: now - 86400*700, Verified: boolPtr(true), OrganicScore: floatPtr(97), Tags: []string{"verified", "meme"}, Source: "fixture"},
		{Mint: "EKpQGSJtjMFqKZ9KQanSqYXRcF8fBopzLHYxdM65zcjm", Symbol: "WIF", Name: "dogwifhat", Decimals: 6, TokenProgram: "spl", LogoURI: ProxyIconPath("EKpQGSJtjMFqKZ9KQanSqYXRcF8fBopzLHYxdM65zcjm"), PriceUSD: 2.38, Change24hPct: chg(8.4), LiquidityUSD: 41000000, MarketCapUSD: 2380000000, Volume24hUSD: 310000000, NetVolume24hUSD: 22400000, CreatedAtSec: now - 86400*420, Verified: boolPtr(true), OrganicScore: floatPtr(95), Tags: []string{"verified", "meme"}, Source: "fixture"},
		{Mint: "Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh", Symbol: "NVDAx", Name: "NVIDIA xStock", Decimals: 8, TokenProgram: "token-2022", LogoURI: ProxyIconPath("Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh"), PriceUSD: 130.75, Change24hPct: chg(1.42), LiquidityUSD: 14000000, MarketCapUSD: 185000000, Volume24hUSD: 44000000, NetVolume24hUSD: 3200000, CreatedAtSec: now - 86400*180, Verified: boolPtr(true), OrganicScore: floatPtr(94), Tags: []string{"verified", "stocks", "xstocks", "rwa"}, Source: "fixture"},
		{Mint: "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp", Symbol: "AAPLx", Name: "Apple xStock", Decimals: 8, TokenProgram: "token-2022", LogoURI: ProxyIconPath("XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp"), PriceUSD: 234.50, Change24hPct: chg(-0.50), LiquidityUSD: 11000000, MarketCapUSD: 140000000, Volume24hUSD: 32000000, NetVolume24hUSD: -1100000, CreatedAtSec: now - 86400*180, Verified: boolPtr(true), OrganicScore: floatPtr(92), Tags: []string{"verified", "stocks", "xstocks", "rwa"}, Source: "fixture"},
		{Mint: "XsDoVfqeBukxuZHWhdvWHBhgEHjGNst4MLodqsJHzoB", Symbol: "TSLAx", Name: "Tesla xStock", Decimals: 8, TokenProgram: "token-2022", LogoURI: ProxyIconPath("XsDoVfqeBukxuZHWhdvWHBhgEHjGNst4MLodqsJHzoB"), PriceUSD: 349.02, Change24hPct: chg(-4.30), LiquidityUSD: 9800000, MarketCapUSD: 120000000, Volume24hUSD: 29000000, NetVolume24hUSD: -2400000, CreatedAtSec: now - 86400*180, Verified: boolPtr(true), OrganicScore: floatPtr(93), Tags: []string{"verified", "stocks", "xstocks", "rwa"}, Source: "fixture"},
		{Mint: "XsoCS1TfEyfFhfvj8EtZ528L3CaKBDBRqRapnBbDF2W", Symbol: "SPYx", Name: "SP500 xStock ETF", Decimals: 8, TokenProgram: "token-2022", LogoURI: ProxyIconPath("XsoCS1TfEyfFhfvj8EtZ528L3CaKBDBRqRapnBbDF2W"), PriceUSD: 725.80, Change24hPct: chg(0.34), LiquidityUSD: 12500000, MarketCapUSD: 165000000, Volume24hUSD: 38000000, NetVolume24hUSD: 1900000, CreatedAtSec: now - 86400*180, Verified: boolPtr(true), OrganicScore: floatPtr(95), Tags: []string{"verified", "stocks", "xstocks", "rwa"}, Source: "fixture"},
		{Mint: "Xsv9hRk1z5ystj9MhnA7Lq4vjSsLwzL2nxrwmwtD3re", Symbol: "GLDx", Name: "SPDR Gold xStock", Decimals: 8, TokenProgram: "token-2022", LogoURI: ProxyIconPath("Xsv9hRk1z5ystj9MhnA7Lq4vjSsLwzL2nxrwmwtD3re"), PriceUSD: 348.20, Change24hPct: chg(-0.92), LiquidityUSD: 8400000, MarketCapUSD: 92000000, Volume24hUSD: 19500000, NetVolume24hUSD: 820000, CreatedAtSec: now - 86400*150, Verified: boolPtr(true), OrganicScore: floatPtr(94), Tags: []string{"verified", "stocks", "xstocks", "commodities", "rwa"}, Source: "fixture"},
		{Mint: "A1KLoBrKBde8Ty9qtNQUtq3C2ortoC3u7twggz7sEto6", Symbol: "USDY", Name: "Ondo US Dollar Yield", Decimals: 6, TokenProgram: "spl", LogoURI: ProxyIconPath("A1KLoBrKBde8Ty9qtNQUtq3C2ortoC3u7twggz7sEto6"), PriceUSD: 1.09, Change24hPct: chg(0.01), LiquidityUSD: 46000000, MarketCapUSD: 210000000, Volume24hUSD: 14800000, NetVolume24hUSD: 2100000, CreatedAtSec: now - 86400*360, Verified: boolPtr(true), OrganicScore: floatPtr(97), Tags: []string{"verified", "rwa", "yb"}, Source: "fixture"},
		{Mint: onchain.WENMiningMainnetBTCMint, Symbol: "cbBTC", Name: "Coinbase Wrapped BTC", Decimals: 8, TokenProgram: "spl", LogoURI: ProxyIconPath(onchain.WENMiningMainnetBTCMint), PriceUSD: 94500.0, Change24hPct: chg(0.82), LiquidityUSD: 195000000, MarketCapUSD: 2800000000, Volume24hUSD: 210000000, NetVolume24hUSD: 14000000, CreatedAtSec: now - 86400*240, Verified: boolPtr(true), OrganicScore: floatPtr(98), Tags: []string{"verified", "bridged", "wrapped"}, Source: "fixture"},
		{Mint: "3NZ9JMVBmGAqocybic2c7LQCJScmgsAZ6vQqTDzcqmJh", Symbol: "WBTC", Name: "Wrapped BTC (Portal)", Decimals: 8, TokenProgram: "spl", LogoURI: ProxyIconPath("3NZ9JMVBmGAqocybic2c7LQCJScmgsAZ6vQqTDzcqmJh"), PriceUSD: 94480.0, Change24hPct: chg(0.79), LiquidityUSD: 92000000, MarketCapUSD: 980000000, Volume24hUSD: 86000000, NetVolume24hUSD: 4200000, CreatedAtSec: now - 86400*800, Verified: boolPtr(true), OrganicScore: floatPtr(95), Tags: []string{"verified", "bridged", "portal"}, Source: "fixture"},
		{Mint: "7vfCXTUXx5WJV5JADk17DUJ4ksgau7utNKj4b963voxs", Symbol: "WETH", Name: "Wrapped Ether (Portal)", Decimals: 8, TokenProgram: "spl", LogoURI: ProxyIconPath("7vfCXTUXx5WJV5JADk17DUJ4ksgau7utNKj4b963voxs"), PriceUSD: 3350.0, Change24hPct: chg(1.15), LiquidityUSD: 85000000, MarketCapUSD: 740000000, Volume24hUSD: 79000000, NetVolume24hUSD: 3100000, CreatedAtSec: now - 86400*800, Verified: boolPtr(true), OrganicScore: floatPtr(95), Tags: []string{"verified", "bridged", "portal"}, Source: "fixture"},
	}
	if category == "all" || category == "toptraded" || category == "trending" || category == "verified" {
		out := make([]TokenMeta, 0, len(all))
		for _, tok := range all {
			if category == "all" && isSolanaMemeToken(tok) {
				continue
			}
			out = append(out, tok)
		}
		return out
	}
	out := make([]TokenMeta, 0, len(all))
	for _, tok := range all {
		if matchesSolanaDiscoverCategory(tok, category) {
			out = append(out, tok)
		}
	}
	return out
}

// Discover returns category-ranked Solana tokens from Jupiter Tokens V2 (with 60s category cache,
// 5m singleflight verified catalog cache across 3,800+ tokens & 2,100+ tokenized stocks/ETFs/RWAs,
// and SQLite metadata/icon hydration so token avatars load via the same-origin proxy).
func (e *Engine) Discover(ctx context.Context, rawCategory string, limit int) []TokenMeta {
	cat := normalizeDiscoverCategory(rawCategory)
	if limit <= 0 || limit > 60 {
		limit = 30
	}
	if e.cfg.FixtureMode {
		items := e.fixtureDiscoverTokens(cat)
		if len(items) > limit {
			items = items[:limit]
		}
		return items
	}

	now := e.cfg.Now()
	e.discoverMu.Lock()
	if e.discoverCache != nil {
		if hit, ok := e.discoverCache[cat]; ok && now.Before(hit.expiresAt) && len(hit.items) > 0 {
			cp := make([]TokenMeta, len(hit.items))
			copy(cp, hit.items)
			e.discoverMu.Unlock()
			if len(cp) > limit {
				cp = cp[:limit]
			}
			return cp
		}
	}
	e.discoverMu.Unlock()

	var (
		fetched []TokenMeta
		err     error
	)
	switch cat {
	case "trending":
		fetched, err = e.fetchJupiterDiscoverPath(ctx, "/toptrending/24h?limit=40")
	case "stocks", "etfs", "commodities", "defi", "bridged", "rwa":
		// Jupiter Tokens V2 /tag only supports query=verified (3,800+ tokens with exact item tags:
		// stocks/xstocks/ondo/equities/defi/lst/yb/rwa/commodities) and /stocks/24h?limit=100.
		seen := make(map[string]TokenMeta, 128)
		if cat == "stocks" || cat == "etfs" || cat == "commodities" || cat == "rwa" {
			if stockTop, sErr := e.fetchJupiterDiscoverPath(ctx, "/stocks/24h?limit=100"); sErr == nil {
				for _, tok := range stockTop {
					if matchesSolanaDiscoverCategory(tok, cat) {
						seen[tok.Mint] = tok
					}
				}
			}
		}
		if verifiedCat, vErr := e.getVerifiedCatalog(ctx); vErr == nil {
			for _, tok := range verifiedCat {
				if matchesSolanaDiscoverCategory(tok, cat) {
					if prev, exists := seen[tok.Mint]; !exists || tok.Volume24hUSD > prev.Volume24hUSD {
						seen[tok.Mint] = tok
					}
				}
			}
		} else if len(seen) == 0 {
			err = vErr
		}
		if cat == "defi" {
			if lstItems, lErr := e.fetchJupiterDiscoverPath(ctx, "/tag?query=lst"); lErr == nil {
				for _, tok := range lstItems {
					if _, exists := seen[tok.Mint]; !exists {
						seen[tok.Mint] = tok
					}
				}
			}
		}
		fetched = make([]TokenMeta, 0, len(seen))
		for _, tok := range seen {
			fetched = append(fetched, tok)
		}
		rankSolanaDiscoverTokens(fetched, cat == "rwa")
	case "memes":
		fetched, err = e.fetchJupiterDiscoverPath(ctx, "/toptraded/24h?limit=50")
		if err == nil {
			filtered := make([]TokenMeta, 0, len(fetched))
			for _, tok := range fetched {
				if isSolanaMemeToken(tok) {
					filtered = append(filtered, tok)
				}
			}
			fetched = filtered
		}
	case "verified":
		fetched, err = e.fetchJupiterDiscoverPath(ctx, "/toptraded/24h?limit=50")
		if err == nil {
			filtered := make([]TokenMeta, 0, len(fetched))
			for _, tok := range fetched {
				if tok.Verified != nil && *tok.Verified {
					filtered = append(filtered, tok)
				}
			}
			fetched = filtered
		}
	default: // "all", "toptraded"
		// Combine top-traded non-meme Solana tokens + high-volume verified catalog leaders.
		topTraded, tErr := e.fetchJupiterDiscoverPath(ctx, "/toptraded/24h?limit=50")
		seen := make(map[string]TokenMeta, 64)
		if tErr == nil {
			for _, tok := range topTraded {
				if cat == "all" && isSolanaMemeToken(tok) {
					continue
				}
				seen[tok.Mint] = tok
			}
		}
		if cat == "all" {
			if verifiedCat, vErr := e.getVerifiedCatalog(ctx); vErr == nil {
				for _, tok := range verifiedCat {
					if tok.Volume24hUSD >= 500_000 && !isSolanaMemeToken(tok) {
						if prev, exists := seen[tok.Mint]; !exists || tok.Volume24hUSD > prev.Volume24hUSD {
							seen[tok.Mint] = tok
						}
					}
				}
			} else if len(seen) == 0 {
				err = tErr
			}
		} else {
			err = tErr
		}
		fetched = make([]TokenMeta, 0, len(seen))
		for _, tok := range seen {
			fetched = append(fetched, tok)
		}
		rankSolanaDiscoverTokens(fetched, false)
	}

	if err != nil && len(fetched) == 0 {
		// Honest live fallback: serve cached SQLite / pinned rows with real cached prices (never fake fixture prices).
		return e.cachedTokensForCategory(ctx, cat, limit)
	}
	if len(fetched) == 0 {
		return e.cachedTokensForCategory(ctx, cat, limit)
	}

	if len(fetched) > 60 {
		fetched = fetched[:60]
	}

	nowSec := now.Unix()
	for _, tok := range fetched {
		e.upsertMeta(ctx, tok)
		if tok.PriceUSD > 0 {
			e.upsertPrice(ctx, TokenPrice{
				Mint:         tok.Mint,
				USDPrice:     tok.PriceUSD,
				Change24hPct: tok.Change24hPct,
				LiquidityUSD: tok.LiquidityUSD,
				UpdatedAt:    nowSec,
			})
		}
	}

	e.discoverMu.Lock()
	if e.discoverCache == nil {
		e.discoverCache = make(map[string]cachedDiscover)
	}
	stored := make([]TokenMeta, len(fetched))
	copy(stored, fetched)
	e.discoverCache[cat] = cachedDiscover{items: stored, expiresAt: now.Add(discoverCacheTTL)}
	e.discoverMu.Unlock()

	if len(fetched) > limit {
		fetched = fetched[:limit]
	}
	return fetched
}

// Search searches pinned tokens, local SQLite cache, and Jupiter Tokens API v2 (580k+ tokens).
func (e *Engine) Search(ctx context.Context, query string, limit int) []TokenMeta {
	if limit <= 0 || limit > 40 {
		limit = 20
	}
	q := strings.TrimSpace(query)
	qLower := strings.ToLower(q)

	byMint := make(map[string]TokenMeta)
	// 1. Always start with pinned tokens matching query (or default popular list if query is empty),
	// hydrated with any cached SQLite live stats/icons/prices via getMetaFast.
	for _, p := range e.pinnedList {
		if qLower == "" && p.Mint == onchain.WENMiningDevnetBTCMint {
			continue
		}
		if qLower == "" ||
			strings.Contains(strings.ToLower(p.Symbol), qLower) ||
			strings.Contains(strings.ToLower(p.Name), qLower) ||
			strings.EqualFold(p.Mint, q) {
			cp := p
			if hydrated, ok := e.getMetaFast(ctx, p.Mint); ok {
				cp = hydrated
			}
			byMint[cp.Mint] = cp
		}
	}

	// 2. Local SQLite cache matches (fixed 23-column projection matching scanTokenMetaRow).
	if e.db != nil && qLower != "" {
		var sqlMatches []TokenMeta
		e.mu.RLock()
		rows, err := e.db.QueryContext(ctx, `
SELECT mint, symbol, name, decimals, token_program, remote_logo_uri,
       is_verified, organic_score, organic_label, is_sus,
       mint_auth_disabled, freeze_auth_disabled, liquidity_usd, market_cap_usd,
       circulating_supply, total_supply, fdv_usd,
       volume_24h_usd, net_volume_24h_usd, created_at_sec,
       tags_json, source, updated_at
FROM token_meta
WHERE source NOT IN ('onchain-t22','onchain-metaplex')
 AND (lower(symbol) LIKE ? OR lower(name) LIKE ? OR mint = ?)
ORDER BY is_verified DESC, volume_24h_usd DESC, liquidity_usd DESC
LIMIT 25`, "%"+qLower+"%", "%"+qLower+"%", q)
		if err == nil {
			for rows.Next() {
				if m, sErr := scanTokenMetaRow(rows); sErr == nil {
					sqlMatches = append(sqlMatches, m)
				}
			}
			rows.Close()
		}
		for i := range sqlMatches {
			if pr, okP := e.getCachedPriceNoLock(ctx, sqlMatches[i].Mint); okP {
				sqlMatches[i].PriceUSD = pr.USDPrice
				sqlMatches[i].Change24hPct = pr.Change24hPct
			}
			if _, pinned := byMint[sqlMatches[i].Mint]; !pinned {
				byMint[sqlMatches[i].Mint] = sqlMatches[i]
			}
		}
		e.mu.RUnlock()
	}

	// 2b. Cached verified catalog matches in RAM (3,800+ tokens incl. 2,100+ stocks/ETFs/RWAs).
	if qLower != "" {
		e.discoverMu.Lock()
		for _, m := range e.verifiedCatalog {
			if strings.Contains(strings.ToLower(m.Symbol), qLower) ||
				strings.Contains(strings.ToLower(m.Name), qLower) ||
				strings.EqualFold(m.Mint, q) {
				if existing, exists := byMint[m.Mint]; !exists || m.Volume24hUSD > existing.Volume24hUSD || existing.PriceUSD <= 0 {
					if exists && strings.HasPrefix(existing.LogoURI, "/wen/") {
						m.LogoURI = existing.LogoURI
					}
					byMint[m.Mint] = m
				}
			}
		}
		e.discoverMu.Unlock()
	}

	// 3. Live Jupiter Tokens v2 query (returns verified + Shield audit + live USD price across 580k+ mints).
	if q != "" && !e.cfg.FixtureMode {
		if jupList, err := e.fetchJupiterTokensV2(ctx, q); err == nil {
			for _, m := range jupList {
				if existing, ok := byMint[m.Mint]; ok && existing.Source == "pinned" {
					// Preserve pinned local SVG logo (SOL/cbBTC) while enriching live price & Shield stats.
					if existing.LogoURI != "" && strings.HasPrefix(existing.LogoURI, "/wen/") {
						m.LogoURI = existing.LogoURI
					}
				}
				byMint[m.Mint] = m
			}
		}
	}

	results := make([]TokenMeta, 0, len(byMint))
	for _, m := range byMint {
		results = append(results, m)
	}
	slices.SortFunc(results, func(a, b TokenMeta) int {
		aExact := strings.EqualFold(a.Symbol, q) || strings.EqualFold(a.Mint, q)
		bExact := strings.EqualFold(b.Symbol, q) || strings.EqualFold(b.Mint, q)
		if aExact != bExact {
			if aExact {
				return -1
			}
			return 1
		}
		aVer := a.Verified != nil && *a.Verified
		bVer := b.Verified != nil && *b.Verified
		if aVer != bVer {
			if aVer {
				return -1
			}
			return 1
		}
		aOrg, bOrg := 0.0, 0.0
		if a.OrganicScore != nil {
			aOrg = *a.OrganicScore
		}
		if b.OrganicScore != nil {
			bOrg = *b.OrganicScore
		}
		if aOrg != bOrg {
			if aOrg > bOrg {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Symbol, b.Symbol)
	})
	if len(results) > limit {
		results = results[:limit]
	}
	e.batchResolveMissingIcons(ctx, results)
	return results
}

// ParseMintBatch counts only distinct valid addresses against the endpoint limit.
func ParseMintBatch(raw string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	seen := make(map[string]bool)
	var mints []string
	for part := range strings.SplitSeq(raw, ",") {
		mint, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(part))
		if err != nil || seen[mint] {
			continue
		}
		seen[mint] = true
		mints = append(mints, mint)
		if len(mints) == limit {
			break
		}
	}
	return mints
}

// MetadataBatchLimit allows one mint and one metadata account per token in a 100-account read.
const MetadataBatchLimit = 50

// LookupMints resolves token metadata across Pinned -> SQLite -> Jupiter v2 -> On-Chain Token-2022/Metaplex PDA.
func (e *Engine) LookupMints(ctx context.Context, mints []string, reader *AccountReader) map[string]TokenMeta {
	out := make(map[string]TokenMeta, len(mints))
	now := e.cfg.Now().Unix()
	var missing []string
	seen := make(map[string]bool, len(mints))

	for _, raw := range mints {
		mint := strings.TrimSpace(raw)
		if mint == "" || seen[mint] {
			continue
		}
		seen[mint] = true
		if m, ok := e.getMetaFast(ctx, mint); ok && m.Symbol != "" {
			_, isPinned := e.pinned[mint]
			// Pinned tokens still need live stats/icon hydration if SQLite has never refreshed them
			// (avoiding PriceUSD=0, MCap=0, Liq=0, blank RemoteLogoURI on SOL/xStocks/cbBTC/etc.).
			needsPinnedHydration := isPinned && !e.cfg.FixtureMode &&
				mint != onchain.WENMiningDevnetBTCMint &&
				(m.UpdatedAt == 0 || now-m.UpdatedAt >= int64(metaCacheTTL.Seconds()) || (m.MarketCapUSD <= 0 && m.LiquidityUSD <= 0))
			if !needsPinnedHydration && (isPinned || now-m.UpdatedAt < int64(metaCacheTTL.Seconds())) {
				out[mint] = m
				continue
			}
			out[mint] = m
		}
		if reader != nil {
			e.mu.RLock()
			m, ok := e.readerMeta[reader.key(mint)]
			e.mu.RUnlock()
			if ok && m.Source == "" && now-m.UpdatedAt < 900 {
				continue
			}
			if ok && m.Source != "" && now-m.UpdatedAt < int64(metaCacheTTL.Seconds()) {
				out[mint] = m
				continue
			}
		}
		missing = append(missing, mint)
	}

	// Layer 1: Batch query Jupiter Tokens v2 (chunks of 50).
	if !e.cfg.FixtureMode {
		for batch := range slices.Chunk(missing, MetadataBatchLimit) {
			if items, err := e.fetchJupiterTokensV2(ctx, strings.Join(batch, ",")); err == nil {
				for _, m := range items {
					if prev, ok := out[m.Mint]; ok && strings.HasPrefix(prev.LogoURI, "/wen/") {
						m.LogoURI = prev.LogoURI
					}
					out[m.Mint] = m
				}
			}
		}
	}

	// Layer 2: On-chain Token-2022 TLV + Metaplex Metadata PDA fallback for unknown / Devnet / fresh mints.
	var stillMissing []string
	for _, mint := range missing {
		if _, ok := out[mint]; !ok {
			stillMissing = append(stillMissing, mint)
		}
	}
	if len(stillMissing) > 0 && reader != nil && ctx.Err() == nil {
		e.resolveOnchainMetadata(ctx, stillMissing, reader, out)
	}
	return out
}

func (e *Engine) resolveOnchainMetadata(ctx context.Context, mints []string, reader *AccountReader, out map[string]TokenMeta) {
	mints = mints[:min(len(mints), MetadataBatchLimit)]
	addrs := make([]string, 0, len(mints)*2)
	pdaIdx := make([]int, len(mints))
	for i, mint := range mints {
		addrs = append(addrs, mint)
		pda, err := DeriveMetaplexMetadataPDA(mint)
		if err == nil && pda != "" {
			pdaIdx[i] = len(addrs)
			addrs = append(addrs, pda)
		} else {
			pdaIdx[i] = -1
		}
	}
	res, err := reader.Read(ctx, reader.WalletID, addrs)
	if err != nil || ctx.Err() != nil || len(res.Accounts) == 0 {
		return
	}
	now := e.cfg.Now().Unix()
	addrPos := 0
	for i, mint := range mints {
		mintIdx := addrPos
		addrPos++
		if pdaIdx[i] >= 0 {
			addrPos++
		}
		var mintBytes, pdaBytes []byte
		var mintOwner string
		if mintIdx < len(res.Accounts) {
			mintBytes = res.Accounts[mintIdx]
		}
		if mintIdx < len(res.Owners) {
			mintOwner = res.Owners[mintIdx]
		}
		if pdaIdx[i] >= 0 && pdaIdx[i] < len(res.Accounts) {
			pdaBytes = res.Accounts[pdaIdx[i]]
		}

		prog := "spl"
		if mintOwner == custody.SolanaToken2022 {
			prog = "token-2022"
		}
		var name, symbol, uri, source string
		var decimals uint8
		var totalSupply float64
		if supRaw, dec, dErr := DecodeSPLMintInfo(mintBytes); dErr == nil {
			decimals = dec
			if supRaw > 0 && dec <= 18 {
				totalSupply = float64(supRaw) / math.Pow10(int(dec))
			}
		}
		if n, s, u, d, ok := DecodeToken2022Metadata(mintBytes); ok {
			name, symbol, uri, decimals, source = n, s, u, d, "onchain-t22"
			prog = "token-2022"
		} else if n, s, u, ok := DecodeMetaplexMetadata(pdaBytes); ok {
			name, symbol, uri, source = n, s, u, "onchain-metaplex"
		}
		if name == "" && symbol == "" {
			if mintIdx < len(res.Accounts) && pdaIdx[i] < len(res.Accounts) {
				e.cacheReaderMeta(reader.key(mint), TokenMeta{UpdatedAt: now})
			}
			continue
		}
		var remoteImg string
		if safeURI := NormalizeIconURL(uri); safeURI != "" && !e.cfg.FixtureMode {
			remoteImg = e.fetchOffchainImageURI(ctx, safeURI)
		}
		m := TokenMeta{
			Mint:          mint,
			Symbol:        symbol,
			Name:          name,
			Decimals:      decimals,
			TotalSupply:   totalSupply,
			TokenProgram:  prog,
			LogoURI:       ProxyIconPath(mint),
			RemoteLogoURI: remoteImg,
			Source:        source,
			UpdatedAt:     now,
		}
		if ctx.Err() == nil {
			e.cacheReaderMeta(reader.key(mint), m)
		}
		out[mint] = m
	}
}

func (e *Engine) cacheReaderMeta(key tokenKey, m TokenMeta) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.readerMeta == nil || len(e.readerMeta) >= 512 {
		e.readerMeta = make(map[tokenKey]TokenMeta)
	}
	e.readerMeta[key] = m
}

func (e *Engine) fetchOffchainImageURI(ctx context.Context, metaURL string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/json")
	resp, err := e.iconClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOffchainJSONBytes))
	if err != nil {
		return ""
	}
	var doc struct {
		Image string `json:"image"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return NormalizeIconURL(doc.Image)
}

// FetchPrices resolves USD prices + 24h changes via SQLite cache (30s TTL) -> Jupiter Price v3 -> Kraken SOL fallback.
func (e *Engine) FetchPrices(ctx context.Context, mints []string) map[string]TokenPrice {
	out := make(map[string]TokenPrice, len(mints))
	now := e.cfg.Now().Unix()
	var stale []string
	seen := make(map[string]bool, len(mints))

	for _, raw := range mints {
		mint := strings.TrimSpace(raw)
		if mint == "" || seen[mint] {
			continue
		}
		seen[mint] = true
		if p, ok := e.getCachedPrice(ctx, mint); ok {
			out[mint] = p
			if now-p.UpdatedAt < int64(priceCacheTTL.Seconds()) {
				continue
			}
		}
		stale = append(stale, mint)
	}

	if e.cfg.FixtureMode {
		for _, mint := range stale {
			switch mint {
			case onchain.SOL:
				out[mint] = TokenPrice{Mint: mint, USDPrice: 150.0, Change24hPct: floatPtr(2.4), UpdatedAt: now}
			case "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB":
				out[mint] = TokenPrice{Mint: mint, USDPrice: 1.0, Change24hPct: floatPtr(0.0), UpdatedAt: now}
			case onchain.WENMiningMainnetBTCMint, onchain.WENMiningDevnetBTCMint:
				out[mint] = TokenPrice{Mint: mint, USDPrice: 95000.0, Change24hPct: floatPtr(1.2), UpdatedAt: now}
			}
		}
		return out
	}

	if len(stale) > 0 {
		for i := 0; i < len(stale); i += 50 {
			end := i + 50
			if end > len(stale) {
				end = len(stale)
			}
			fetched, err := e.fetchJupiterPricesV3(ctx, stale[i:end])
			if err == nil {
				for mint, p := range fetched {
					out[mint] = p
				}
			}
		}
	}

	// Ensure SOL always has a reliable $0/mo USD fallback via Kraken if Jupiter Price v3 was unavailable.
	if seen[onchain.SOL] {
		if cur, ok := out[onchain.SOL]; !ok || cur.USDPrice <= 0 {
			if solPrice, err := e.fetchKrakenSOLUSD(ctx); err == nil && solPrice > 0 {
				p := TokenPrice{Mint: onchain.SOL, USDPrice: solPrice, UpdatedAt: now}
				e.upsertPrice(ctx, p)
				out[onchain.SOL] = p
			}
		}
	}
	// Stablecoin fallback for USDC/USDT if upstream price API is temporarily unavailable.
	for _, stable := range []string{"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"} {
		if seen[stable] {
			if cur, ok := out[stable]; !ok || cur.USDPrice <= 0 {
				out[stable] = TokenPrice{Mint: stable, USDPrice: 1.0, UpdatedAt: now}
			}
		}
	}
	return out
}

func (e *Engine) fetchJupiterPricesV3(ctx context.Context, mints []string) (map[string]TokenPrice, error) {
	if len(mints) == 0 {
		return nil, nil
	}
	if e.cfg.QuotaCheck != nil {
		if qErr := e.cfg.QuotaCheck("price"); qErr != nil {
			return nil, qErr
		}
	}
	key := e.jupAPIKey()
	endpoints := []string{}
	if e.cfg.PriceBaseURL != "" {
		endpoints = append(endpoints, e.cfg.PriceBaseURL)
	} else if key != "" {
		endpoints = append(endpoints, defaultJupPriceV3URL, fallbackJupPriceURL)
	} else {
		endpoints = append(endpoints, fallbackJupPriceURL, defaultJupPriceV3URL)
	}
	ids := strings.Join(mints, ",")
	var lastErr error
	for _, base := range endpoints {
		u := base + "?ids=" + url.QueryEscape(ids)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Accept", "application/json")
		if key != "" && strings.Contains(base, "api.jup.ag") && !strings.Contains(base, "lite-api.jup.ag") {
			req.Header.Set("x-api-key", key)
		}
		resp, err := e.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamRespBytes))
		resp.Body.Close()
		if rErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("jupiter price status %d", resp.StatusCode)
			continue
		}
		var parsed map[string]*struct {
			USDPrice       float64  `json:"usdPrice"`
			PriceChange24h *float64 `json:"priceChange24h"`
			Liquidity      float64  `json:"liquidity"`
		}
		if jErr := json.Unmarshal(raw, &parsed); jErr != nil {
			lastErr = jErr
			continue
		}
		if e.cfg.QuotaRecord != nil {
			host := "api.jup.ag"
			if parsedU, pErr := url.Parse(base); pErr == nil && parsedU.Hostname() != "" {
				host = parsedU.Hostname()
			}
			e.cfg.QuotaRecord("price", host, 1)
		}
		now := e.cfg.Now().Unix()
		out := make(map[string]TokenPrice, len(parsed))
		for mint, item := range parsed {
			if item == nil || item.USDPrice <= 0 || math.IsNaN(item.USDPrice) {
				continue
			}
			p := TokenPrice{
				Mint:         mint,
				USDPrice:     item.USDPrice,
				Change24hPct: item.PriceChange24h,
				LiquidityUSD: item.Liquidity,
				UpdatedAt:    now,
			}
			e.upsertPrice(ctx, p)
			out[mint] = p
		}
		return out, nil
	}
	return nil, lastErr
}

func (e *Engine) fetchKrakenSOLUSD(ctx context.Context) (float64, error) {
	target := e.cfg.KrakenSOLURL
	if target == "" {
		target = krakenSOLTickerURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("kraken status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return 0, err
	}
	var doc struct {
		Result map[string]struct {
			C []string `json:"c"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, err
	}
	for _, pair := range doc.Result {
		if len(pair.C) > 0 {
			if v, pErr := strconv.ParseFloat(pair.C[0], 64); pErr == nil && v > 0 {
				return v, nil
			}
		}
	}
	return 0, errors.New("no SOL price in kraken ticker")
}

// EnrichBalance merges signer-queried balances (Helius DAS or dual SPL/Token-2022) with
// 3-layer metadata, Shield safety flags, CSP-safe proxy icon paths, and live USD valuations.
func (e *Engine) EnrichBalance(ctx context.Context, bal custody.BalanceResult, reader *AccountReader) custody.BalanceResult {
	if e == nil {
		return bal
	}
	now := e.cfg.Now().Unix()

	// Seed SQLite cache with any metadata/prices Helius DAS already gave us!
	mints := make([]string, 0, len(bal.Tokens)+1)
	mints = append(mints, onchain.SOL)
	for _, tok := range bal.Tokens {
		mints = append(mints, tok.Mint)
		if tok.Symbol != "" || tok.Name != "" || tok.LogoURI != "" {
			e.upsertMeta(ctx, TokenMeta{
				Mint:          tok.Mint,
				Symbol:        tok.Symbol,
				Name:          tok.Name,
				Decimals:      tok.Decimals,
				TokenProgram:  tok.TokenProgram,
				RemoteLogoURI: tok.LogoURI,
				Source:        "helius-das",
				UpdatedAt:     now,
			})
		}
		if tok.PriceUSD > 0 {
			e.upsertPrice(ctx, TokenPrice{
				Mint:      tok.Mint,
				USDPrice:  tok.PriceUSD,
				UpdatedAt: now,
			})
		}
	}
	if bal.SOLPriceUSD > 0 {
		e.upsertPrice(ctx, TokenPrice{
			Mint:      onchain.SOL,
			USDPrice:  bal.SOLPriceUSD,
			UpdatedAt: now,
		})
	}

	metaMap := e.LookupMints(ctx, mints, reader)
	priceMap := e.FetchPrices(ctx, mints)

	if sp, ok := priceMap[onchain.SOL]; ok && sp.USDPrice > 0 {
		if bal.SOLPriceUSD <= 0 {
			bal.SOLPriceUSD = sp.USDPrice
		}
		bal.SOLChange24hPct = sp.Change24hPct
	}
	if bal.SOLPriceUSD > 0 {
		bal.SOLValueUSD = (float64(bal.Lamports) / 1e9) * bal.SOLPriceUSD
	}

	totalUSD := bal.SOLValueUSD
	enriched := make([]custody.TokenBalance, len(bal.Tokens))
	for i, tok := range bal.Tokens {
		if m, ok := metaMap[tok.Mint]; ok {
			if tok.Symbol == "" {
				tok.Symbol = m.Symbol
			}
			if tok.Name == "" {
				tok.Name = m.Name
			}
			if tok.TokenProgram == "" {
				tok.TokenProgram = m.TokenProgram
			}
			if m.LogoURI != "" {
				tok.LogoURI = m.LogoURI
			}
			tok.Verified = m.Verified
			tok.OrganicScore = m.OrganicScore
			tok.MintAuthorityDisabled = m.MintAuthorityDisabled
			tok.FreezeAuthorityDisabled = m.FreezeAuthorityDisabled
		}
		// Always rewrite logoUri to a CSP-safe local path (never raw third-party URLs in UI).
		if !strings.HasPrefix(tok.LogoURI, "/wen/") && !strings.HasPrefix(tok.LogoURI, "/api/v1/solana/token-icon") {
			tok.LogoURI = ProxyIconPath(tok.Mint)
		}
		if p, ok := priceMap[tok.Mint]; ok && p.USDPrice > 0 {
			if tok.PriceUSD <= 0 {
				tok.PriceUSD = p.USDPrice
			}
			tok.Change24hPct = p.Change24hPct
		}
		if tok.PriceUSD > 0 {
			tok.ValueUSD = (float64(tok.AmountRaw) / math.Pow10(int(tok.Decimals))) * tok.PriceUSD
		}
		totalUSD += tok.ValueUSD
		enriched[i] = tok
	}
	slices.SortFunc(enriched, func(a, b custody.TokenBalance) int {
		if a.ValueUSD != b.ValueUSD {
			if a.ValueUSD > b.ValueUSD {
				return -1
			}
			return 1
		}
		aSym := a.Symbol
		if aSym == "" {
			aSym = a.Mint
		}
		bSym := b.Symbol
		if bSym == "" {
			bSym = b.Mint
		}
		return strings.Compare(aSym, bSym)
	})
	bal.Tokens = enriched
	bal.TotalUSD = totalUSD
	return bal
}

// EnrichHistory resolves symbols and CSP-safe icon paths for token deltas in on-chain tx history.
func (e *Engine) EnrichHistory(ctx context.Context, txs []custody.OnchainTxRecord, reader *AccountReader) []custody.OnchainTxRecord {
	if e == nil || len(txs) == 0 {
		return txs
	}
	var mints []string
	seen := make(map[string]bool)
	for _, tx := range txs {
		for _, td := range tx.TokenDeltas {
			if td.Mint != "" && !seen[td.Mint] {
				seen[td.Mint] = true
				mints = append(mints, td.Mint)
			}
		}
	}
	if len(mints) == 0 {
		return txs
	}
	metaMap := e.LookupMints(ctx, mints, reader)
	for i := range txs {
		for j := range txs[i].TokenDeltas {
			td := &txs[i].TokenDeltas[j]
			if m, ok := metaMap[td.Mint]; ok {
				td.Symbol = m.Symbol
				td.LogoURI = m.LogoURI
			} else {
				td.LogoURI = ProxyIconPath(td.Mint)
			}
		}
	}
	return txs
}
