package marketdata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	hyperliquidIconBaseURL = "https://app.hyperliquid.xyz/coins/"
	iconDiskTTL            = 7 * 24 * time.Hour
	iconNegTTL             = 24 * time.Hour
	iconMaxBytes           = 128 * 1024
	iconMaxBatchSymbols    = 40
	iconFetchConcurrency   = 6
)

var (
	validIconKeyRe       = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,32}$`)
	svgEventAttrRe       = regexp.MustCompile(`(?i)\bon[a-z]{2,24}\s*=`)
	svgExternalHrefRe    = regexp.MustCompile(`(?i)(?:xlink:)?href\s*=\s*["']\s*(?:https?:|//)`)
	svgExternalURLFuncRe = regexp.MustCompile(`(?i)url\(\s*["']?\s*(?:https?:|//)`)
)

// knownHIP3Equities are HIP-3 equity tickers hosted under xyz:<TICKER>.svg on Hyperliquid.
var knownHIP3Equities = map[string]string{
	"NVDA":    "NVDA",
	"AAPL":    "AAPL",
	"TSLA":    "TSLA",
	"MSFT":    "MSFT",
	"GOOGL":   "GOOGL",
	"GOOG":    "GOOGL",
	"AMZN":    "AMZN",
	"META":    "META",
	"COIN":    "COIN",
	"MSTR":    "MSTR",
	"AMD":     "AMD",
	"PLTR":    "PLTR",
	"NFLX":    "NFLX",
	"ORCL":    "ORCL",
	"INTC":    "INTC",
	"CRCL":    "CRCL",
	"HOOD":    "HOOD",
	"MU":      "MU",
	"SNDK":    "SNDK",
	"CRWV":    "CRWV",
	"RIVN":    "RIVN",
	"SMSN":    "SMSN",
	"HYUNDAI": "HYUNDAI",
	"SKHX":    "SKHX",
	"BABA":    "BABA",
	"TSM":     "TSM",
	"AVGO":    "AVGO",
	"ARM":     "ARM",
	"SMCI":    "SMCI",
	"GME":     "GME",
	"JPM":     "JPM",
	"GS":      "GS",
	"UBER":    "UBER",
	"LLY":     "LLY",
	"XOM":     "XOM",
	"CVX":     "CVX",
}

// knownIconAliases map canonical trading / news symbols (including Lighter & Yahoo aliases)
// to ordered Hyperliquid icon keys on app.hyperliquid.xyz/coins/{key}.svg.
var knownIconAliases = map[string][]string{
	"GOLD":      {"xyz:GOLD", "GOLD"},
	"XAU":       {"xyz:GOLD", "GOLD"},
	"XAUUSD":    {"xyz:GOLD", "GOLD"},
	"GC":        {"xyz:GOLD", "GOLD"},
	"PAXG":      {"PAXG", "xyz:GOLD"},
	"SILVER":    {"xyz:SILVER", "SILVER"},
	"XAG":       {"xyz:SILVER", "SILVER"},
	"XAGUSD":    {"xyz:SILVER", "SILVER"},
	"SI":        {"xyz:SILVER", "SILVER"},
	"OIL":       {"xyz:CL"},
	"USOIL":     {"xyz:CL"},
	"WTI":       {"xyz:CL"},
	"WTIUSD":    {"xyz:CL"},
	"CL":        {"xyz:CL"},
	"BRENT":     {"xyz:BRENTOIL", "xyz:CL"},
	"BRENTOIL":  {"xyz:BRENTOIL", "xyz:CL"},
	"UKOIL":     {"xyz:BRENTOIL", "xyz:CL"},
	"NG":        {"xyz:NATGAS"},
	"NATGAS":    {"xyz:NATGAS"},
	"COPPER":    {"xyz:COPPER"},
	"HG":        {"xyz:COPPER"},
	"PLATINUM":  {"xyz:PLATINUM"},
	"XPT":       {"xyz:PLATINUM"},
	"PALLADIUM": {"xyz:PALLADIUM"},
	"XPD":       {"xyz:PALLADIUM"},
	"SP500":     {"xyz:SP500"},
	"SPX":       {"xyz:SP500"},
	"SPX500":    {"xyz:SP500"},
	"SPY":       {"xyz:SP500"},
	"US500":     {"xyz:SP500"},
	"ES":        {"xyz:SP500"},
	"NDQ":       {"xyz:XYZ100"},
	"NDQ100":    {"xyz:XYZ100"},
	"NAS100":    {"xyz:XYZ100"},
	"NASDAQ":    {"xyz:XYZ100"},
	"QQQ":       {"xyz:XYZ100"},
	"XYZ100":    {"xyz:XYZ100"},
	"USTEC":     {"xyz:XYZ100"},
	"EUR":       {"xyz:EUR"},
	"EURUSD":    {"xyz:EUR"},
	"JPY":       {"xyz:JPY"},
	"USDJPY":    {"xyz:JPY"},
	"GBP":       {"xyz:GBP"},
	"GBPUSD":    {"xyz:GBP"},
	"WBTC":      {"BTC"},
	"CBBTC":     {"BTC"},
	"WETH":      {"ETH"},
	"STETH":     {"ETH"},
	"WSOL":      {"SOL"},
	"JITOSOL":   {"SOL"},
	"MSOL":      {"SOL"},
	"PEPE":      {"kPEPE", "PEPE"},
	"1000PEPE":  {"kPEPE", "PEPE"},
	"SHIB":      {"kSHIB", "SHIB"},
	"1000SHIB":  {"kSHIB", "SHIB"},
	"BONK":      {"kBONK", "BONK"},
	"1000BONK":  {"kBONK", "BONK"},
	"FLOKI":     {"kFLOKI", "FLOKI"},
	"1000FLOKI": {"kFLOKI", "FLOKI"},
	"LUNC":      {"kLUNC", "LUNC"},
	"1000LUNC":  {"kLUNC", "LUNC"},
	"NEIRO":     {"kNEIRO", "NEIRO"},
	"DOGS":      {"kDOGS", "DOGS"},
}

// ResolveHyperliquidIconCandidates returns an ordered, deduplicated list of safe
// Hyperliquid icon keys (for https://app.hyperliquid.xyz/coins/{key}.svg) for a raw market symbol.
func ResolveHyperliquidIconCandidates(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "@") {
		return nil
	}

	// Preserve explicit HIP-3 dex prefix if present (e.g. xyz:NVDA, xyz:SP500, flx:TSLA).
	var dexPrefix string
	body := trimmed
	if idx := strings.IndexByte(trimmed, ':'); idx > 0 && idx < len(trimmed)-1 {
		dexPrefix = strings.ToLower(strings.TrimSpace(trimmed[:idx]))
		body = strings.TrimSpace(trimmed[idx+1:])
	}

	// Strip pair/contract suffixes (-PERP, -USDC, -USDT, -USD, /USDC, /USDT, /USD).
	if slash := strings.IndexByte(body, '/'); slash > 0 {
		body = body[:slash]
	}
	body = strings.TrimPrefix(body, "^")
	body = strings.TrimSuffix(body, "=F")
	body = strings.TrimSuffix(body, "=X")
	upper := strings.ToUpper(body)
	for _, suf := range []string{"-PERP", "_PERP", "-USDC", "-USDT", "-USD", "_USDC", "_USDT", "_USD"} {
		if strings.HasSuffix(upper, suf) && len(body) > len(suf) {
			body = body[:len(body)-len(suf)]
			upper = strings.ToUpper(body)
			break
		}
	}
	if len(upper) > 5 && strings.HasSuffix(upper, "FDUSD") && upper != "FDUSD" {
		body = body[:len(body)-5]
		upper = strings.ToUpper(body)
	} else if len(upper) > 4 && strings.HasSuffix(upper, "USDT") && upper != "USDT" {
		body = body[:len(body)-4]
		upper = strings.ToUpper(body)
	} else if len(upper) > 4 && strings.HasSuffix(upper, "USDC") && upper != "USDC" {
		body = body[:len(body)-4]
		upper = strings.ToUpper(body)
	} else if len(upper) > 4 && strings.HasSuffix(upper, "BUSD") && upper != "BUSD" {
		body = body[:len(body)-4]
		upper = strings.ToUpper(body)
	}
	body = strings.TrimSpace(body)
	upper = strings.ToUpper(body)
	if upper == "" {
		return nil
	}
	// Strip Binance tokenized stock trailing "B" suffix (e.g. NVDAB -> NVDA, TSLAB -> TSLA, QQQB -> QQQ)
	// when the stripped ticker is a known equity or index alias.
	if len(upper) > 3 && strings.HasSuffix(upper, "B") {
		candidate := upper[:len(upper)-1]
		if _, ok := knownHIP3Equities[candidate]; ok {
			body = candidate
			upper = candidate
		} else if _, ok := knownIconAliases[candidate]; ok {
			body = candidate
			upper = candidate
		}
	}

	var out []string
	seen := make(map[string]struct{}, 4)
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" || !validIconKeyRe.MatchString(k) {
			return
		}
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}

	if dexPrefix != "" {
		add(dexPrefix + ":" + upper)
		if dexPrefix != "xyz" {
			add("xyz:" + upper)
		}
	}

	if mapped, ok := knownIconAliases[upper]; ok {
		for _, cand := range mapped {
			add(cand)
		}
	}
	if eq, ok := knownHIP3Equities[upper]; ok {
		add("xyz:" + eq)
		add(eq)
	}

	// Preserve k-prefix casing (e.g. kPEPE, kBONK, kSHIB).
	if len(body) > 1 && (body[0] == 'k' || body[0] == 'K') && strings.HasPrefix(body, "k") {
		add("k" + strings.ToUpper(body[1:]))
	}
	add(upper)
	if dexPrefix == "" {
		add("xyz:" + upper)
	}
	return out
}

// SanitizeSVG validates an official SVG asset logo and rejects any active content,
// scripts, event handlers, foreignObjects, or external URL references.
func SanitizeSVG(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty svg payload")
	}
	if len(raw) > iconMaxBytes {
		return nil, fmt.Errorf("svg payload exceeds %d bytes", iconMaxBytes)
	}
	cleaned := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	cleaned = bytes.TrimSpace(cleaned)
	// Strip XML declaration if present.
	if bytes.HasPrefix(cleaned, []byte("<?xml")) {
		if end := bytes.Index(cleaned, []byte("?>")); end > 0 {
			cleaned = bytes.TrimSpace(cleaned[end+2:])
		}
	}
	// Strip HTML/XML comments so hidden tags can't slip past checks.
	for {
		start := bytes.Index(cleaned, []byte("<!--"))
		if start < 0 {
			break
		}
		end := bytes.Index(cleaned[start+4:], []byte("-->"))
		if end < 0 {
			return nil, errors.New("unterminated svg comment")
		}
		cleaned = append(append([]byte{}, cleaned[:start]...), cleaned[start+4+end+3:]...)
		cleaned = bytes.TrimSpace(cleaned)
	}

	lower := strings.ToLower(string(cleaned))
	if !strings.HasPrefix(lower, "<svg") || !strings.Contains(lower, "</svg>") {
		return nil, errors.New("payload is not a valid svg document")
	}
	forbidden := []string{
		"<script",
		"</script",
		"<foreignobject",
		"<iframe",
		"<object",
		"<embed",
		"<applet",
		"<meta",
		"<link",
		"javascript:",
		"vbscript:",
		"data:text/html",
		"@import",
		"expression(",
	}
	for _, pat := range forbidden {
		if strings.Contains(lower, pat) {
			return nil, fmt.Errorf("svg contains forbidden construct %q", pat)
		}
	}
	if svgEventAttrRe.Match(cleaned) {
		return nil, errors.New("svg contains forbidden event handler attribute")
	}
	if svgExternalHrefRe.Match(cleaned) || svgExternalURLFuncRe.Match(cleaned) {
		return nil, errors.New("svg contains forbidden external url reference")
	}
	return cleaned, nil
}

type cachedMarketIcon struct {
	dataURI   string
	expiresAt time.Time
	notFound  bool
}

// IconStore proxies, sanitizes, and caches official Hyperliquid / HIP-3 asset SVG icons
// on disk (7d TTL) and in memory so both #trade and #news render crisp logos with zero
// third-party browser requests.
type IconStore struct {
	cacheDir    string
	httpClient  *http.Client
	fixtureMode bool
	now         func() time.Time
	baseURL     string

	mu     sync.RWMutex
	mem    map[string]cachedMarketIcon
	flight *callGroup
}

func newIconStore(dataDir string, client *http.Client, fixtureMode bool, nowFn func() time.Time) *IconStore {
	if nowFn == nil {
		nowFn = time.Now
	}
	cacheDir := ""
	if strings.TrimSpace(dataDir) != "" {
		cacheDir = filepath.Join(dataDir, "market-icons")
	}
	return &IconStore{
		cacheDir:    cacheDir,
		httpClient:  client,
		fixtureMode: fixtureMode,
		now:         nowFn,
		baseURL:     hyperliquidIconBaseURL,
		mem:         make(map[string]cachedMarketIcon, 64),
		flight:      newCallGroup(),
	}
}

func (s *IconStore) diskPath(symbolKey string) string {
	if s.cacheDir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(symbolKey))
	return filepath.Join(s.cacheDir, hex.EncodeToString(sum[:16])+".svg")
}

func encodeSVGDataURI(svg []byte) string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(svg)
}

// GetIcon returns a sanitized data:image/svg+xml;base64,... URI for rawSymbol, or "" if unavailable.
func (s *IconStore) GetIcon(ctx context.Context, rawSymbol string) string {
	if s == nil || s.fixtureMode {
		return ""
	}
	candidates := ResolveHyperliquidIconCandidates(rawSymbol)
	if len(candidates) == 0 {
		return ""
	}
	cacheKey := candidates[0]
	now := s.now()

	s.mu.RLock()
	if hit, ok := s.mem[cacheKey]; ok && now.Before(hit.expiresAt) {
		s.mu.RUnlock()
		if hit.notFound {
			return ""
		}
		return hit.dataURI
	}
	s.mu.RUnlock()

	val, _ := s.flight.Do(ctx, "icon:"+cacheKey, func(ctx context.Context) (any, error) {
		// Re-check memory under singleflight.
		s.mu.RLock()
		if hit, ok := s.mem[cacheKey]; ok && s.now().Before(hit.expiresAt) {
			s.mu.RUnlock()
			if hit.notFound {
				return "", nil
			}
			return hit.dataURI, nil
		}
		s.mu.RUnlock()

		// Check disk cache first (validates/sanitizes on load too).
		if p := s.diskPath(cacheKey); p != "" {
			if info, err := os.Stat(p); err == nil && s.now().Sub(info.ModTime()) < iconDiskTTL {
				if raw, rErr := os.ReadFile(p); rErr == nil {
					if clean, sErr := SanitizeSVG(raw); sErr == nil {
						uri := encodeSVGDataURI(clean)
						s.mu.Lock()
						s.mem[cacheKey] = cachedMarketIcon{dataURI: uri, expiresAt: s.now().Add(iconDiskTTL)}
						s.mu.Unlock()
						return uri, nil
					}
				}
			}
		}

		// Fetch ordered candidates from pinned Hyperliquid coin SVG endpoint.
		for _, cand := range candidates {
			svgBytes, ok := s.fetchCandidateSVG(ctx, cand)
			if !ok {
				continue
			}
			uri := encodeSVGDataURI(svgBytes)
			s.mu.Lock()
			s.mem[cacheKey] = cachedMarketIcon{dataURI: uri, expiresAt: s.now().Add(iconDiskTTL)}
			s.mu.Unlock()
			if p := s.diskPath(cacheKey); p != "" {
				if mkErr := os.MkdirAll(s.cacheDir, 0o700); mkErr == nil {
					tmp := p + ".tmp"
					if wErr := os.WriteFile(tmp, svgBytes, 0o600); wErr == nil {
						_ = os.Rename(tmp, p)
					}
				}
			}
			return uri, nil
		}

		// Negative cache so unmapped tickers never hammer upstream.
		s.mu.Lock()
		s.mem[cacheKey] = cachedMarketIcon{notFound: true, expiresAt: s.now().Add(iconNegTTL)}
		s.mu.Unlock()
		return "", nil
	})
	if str, ok := val.(string); ok {
		return str
	}
	return ""
}

func (s *IconStore) fetchCandidateSVG(ctx context.Context, candidate string) ([]byte, bool) {
	if s.httpClient == nil || !validIconKeyRe.MatchString(candidate) {
		return nil, false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Preserve literal ':' in xyz:NVDA as expected by app.hyperliquid.xyz/coins/xyz:NVDA.svg.
	escaped := strings.ReplaceAll(url.PathEscape(candidate), "%3A", ":")
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, s.baseURL+escaped+".svg", nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "image/svg+xml")
	req.Header.Set("User-Agent", "FasedApp/1.0")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, iconMaxBytes+1))
	if err != nil || len(raw) > iconMaxBytes {
		return nil, false
	}
	clean, err := SanitizeSVG(raw)
	if err != nil {
		return nil, false
	}
	return clean, true
}

// GetIconsBatch resolves up to iconMaxBatchSymbols symbols concurrently and returns a map
// of requested raw symbol -> sanitized data URI (omitting symbols without an icon).
func (s *IconStore) GetIconsBatch(ctx context.Context, rawSymbols []string) map[string]string {
	out := make(map[string]string)
	if s == nil || s.fixtureMode || len(rawSymbols) == 0 {
		return out
	}
	unique := make([]string, 0, min(len(rawSymbols), iconMaxBatchSymbols))
	seen := make(map[string]struct{}, iconMaxBatchSymbols)
	for _, raw := range rawSymbols {
		sym := strings.TrimSpace(raw)
		if sym == "" || len(sym) > 64 {
			continue
		}
		if _, ok := seen[sym]; ok {
			continue
		}
		seen[sym] = struct{}{}
		unique = append(unique, sym)
		if len(unique) >= iconMaxBatchSymbols {
			break
		}
	}
	if len(unique) == 0 {
		return out
	}

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, iconFetchConcurrency)
	)
	for _, sym := range unique {
		wg.Add(1)
		sem <- struct{}{}
		go func(symbol string) {
			defer wg.Done()
			defer func() { <-sem }()
			if uri := s.GetIcon(ctx, symbol); uri != "" {
				mu.Lock()
				out[symbol] = uri
				mu.Unlock()
			}
		}(sym)
	}
	wg.Wait()
	return out
}

// GetMarketIcon resolves a single official asset SVG data URI.
func (s *Service) GetMarketIcon(ctx context.Context, symbol string) string {
	if s == nil || s.icons == nil {
		return ""
	}
	return s.icons.GetIcon(ctx, symbol)
}

// GetMarketIconsBatch resolves a batch of official asset SVG data URIs.
func (s *Service) GetMarketIconsBatch(ctx context.Context, symbols []string) map[string]string {
	if s == nil || s.icons == nil {
		return map[string]string{}
	}
	return s.icons.GetIconsBatch(ctx, symbols)
}
