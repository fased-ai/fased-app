package soltokens

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

const verifiedCatalogTTL = 5 * time.Minute

var solanaETFBaseSet = map[string]bool{
	"SPY": true, "QQQ": true, "TQQQ": true, "SQQQ": true, "VOO": true, "VTI": true,
	"IVV": true, "IWM": true, "DIA": true, "TLT": true, "IEF": true, "SHY": true,
	"SGOV": true, "BIL": true, "HYG": true, "LQD": true, "BND": true, "EEM": true,
	"EFA": true, "EWY": true, "EWJ": true, "EWZ": true, "SMH": true, "SOXX": true,
	"SOXL": true, "SOXS": true, "ARKK": true, "UVXY": true, "IBIT": true, "FBTC": true,
	"DRAM": true, "COPX": true, "SCHH": true, "URA": true, "GLD": true, "SLV": true,
	"IAU": true, "USO": true, "UNG": true, "XLK": true, "XLF": true, "XLE": true,
	"XLV": true, "XLI": true, "VNQ": true, "PPLT": true, "MAGS": true, "QQQM": true,
}

var solanaCommodityBaseSet = map[string]bool{
	"PAXG": true, "XAUT": true, "XAUT0": true, "XAUM": true, "GOLD": true, "VNXAU": true,
	"GLD": true, "SLV": true, "IAU": true, "USO": true, "COPX": true, "PPLT": true, "UNG": true,
	"URA": true, "SILVER": true, "COPPER": true, "OIL": true, "KAG": true, "KAU": true,
}

var solanaRWACoreSymbols = map[string]bool{
	"USDY": true, "OUSG": true, "SYRUPUSDC": true, "ONYC": true, "JLUSDC": true, "JLUSDT": true,
	"PST": true, "TLTON": true, "IEFON": true, "SGOVON": true, "BILON": true,
	"XAUT0": true, "PAXG": true, "GOLD": true, "VNXAU": true, "XAUM": true,
	"GLDX": true, "GLDON": true, "SLVX": true, "SLVON": true, "SPYX": true, "SPYON": true,
	"QQQX": true, "QQQON": true, "USYC": true, "BUIDL": true, "BENJI": true,
}

var solanaDeFiCoreSymbols = map[string]bool{
	"SOL": true, "JUP": true, "JLP": true, "RAY": true, "KMNO": true, "PYTH": true,
	"JTO": true, "ORCA": true, "DRIFT": true, "MPLX": true, "JITOSOL": true, "MSOL": true,
	"JUPSOL": true, "BSOL": true, "INF": true, "W": true, "HYPE": true, "MET": true,
	"BONKSOL": true, "HSOL": true, "DSOL": true, "STEP": true, "MNDE": true, "TNSR": true,
}

func hasAnyTag(m TokenMeta, wanted ...string) bool {
	if len(m.Tags) == 0 {
		return false
	}
	for _, tg := range m.Tags {
		low := strings.ToLower(strings.TrimSpace(tg))
		for _, w := range wanted {
			if low == w {
				return true
			}
		}
	}
	return false
}

func stripIssuerSuffix(sym string) string {
	up := strings.ToUpper(strings.TrimSpace(sym))
	if len(up) >= 3 && strings.HasSuffix(up, "ON") && !strings.HasSuffix(up, "BON") && !strings.HasSuffix(up, "TON") {
		cand := up[:len(up)-2]
		if solanaETFBaseSet[cand] || solanaCommodityBaseSet[cand] {
			return cand
		}
	}
	if len(up) >= 2 && strings.HasSuffix(up, "X") {
		cand := up[:len(up)-1]
		if solanaETFBaseSet[cand] || solanaCommodityBaseSet[cand] {
			return cand
		}
	}
	return up
}

func isSolanaMemeToken(m TokenMeta) bool {
	return hasAnyTag(m, "meme", "memes", "pump")
}

func isSolanaETFToken(m TokenMeta) bool {
	if isSolanaMemeToken(m) {
		return false
	}
	base := stripIssuerSuffix(m.Symbol)
	isRWAOrStock := hasAnyTag(m, "rwa", "stocks", "xstocks", "ondo", "equities", "backpack", "prestocks", "tessera", "etf", "etfs")
	if isRWAOrStock && solanaETFBaseSet[base] {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(m.Name))
	if isRWAOrStock && (strings.Contains(name, " etf") || strings.Contains(name, "ishares") ||
		strings.Contains(name, "spdr") || strings.Contains(name, "vanguard") ||
		strings.Contains(name, "invesco") || strings.Contains(name, "proshares") ||
		strings.Contains(name, "direxion") || strings.Contains(name, "roundhill") ||
		strings.Contains(name, "treasury bond") || strings.Contains(name, "s&p 500") ||
		strings.Contains(name, "nasdaq 100") || strings.Contains(name, "nasdaq-100")) {
		return true
	}
	return false
}

func isSolanaCommodityToken(m TokenMeta) bool {
	if isSolanaMemeToken(m) {
		return false
	}
	if hasAnyTag(m, "commodities", "commodity") {
		return true
	}
	up := strings.ToUpper(strings.TrimSpace(m.Symbol))
	base := stripIssuerSuffix(up)
	if up == "PAXG" || up == "XAUT" || up == "XAUT0" || up == "XAUM" || up == "VNXAU" {
		return true
	}
	isRWAOrStock := hasAnyTag(m, "rwa", "stocks", "xstocks", "ondo", "equities", "backpack")
	if isRWAOrStock && solanaCommodityBaseSet[base] {
		return true
	}
	if isRWAOrStock {
		name := strings.ToLower(strings.TrimSpace(m.Name))
		for _, kw := range []string{"gold", "silver", "copper", "crude", "oil", "platinum", "palladium", "uranium", "natural gas"} {
			if strings.Contains(name, kw) {
				return true
			}
		}
	}
	return false
}

func isSolanaStockToken(m TokenMeta) bool {
	if isSolanaMemeToken(m) || isSolanaETFToken(m) || isSolanaCommodityToken(m) {
		return false
	}
	if hasAnyTag(m, "yb") || solanaRWACoreSymbols[strings.ToUpper(strings.TrimSpace(m.Symbol))] {
		return false
	}
	return hasAnyTag(m, "stocks", "equities", "xstocks", "ondo", "backpack", "prestocks", "tessera")
}

func isSolanaDeFiToken(m TokenMeta) bool {
	if isSolanaMemeToken(m) || isSolanaStockToken(m) || isSolanaETFToken(m) {
		return false
	}
	if hasAnyTag(m, "defi", "lst") {
		return true
	}
	return solanaDeFiCoreSymbols[strings.ToUpper(strings.TrimSpace(m.Symbol))]
}

func isSolanaRWAToken(m TokenMeta) bool {
	if isSolanaMemeToken(m) {
		return false
	}
	up := strings.ToUpper(strings.TrimSpace(m.Symbol))
	if solanaRWACoreSymbols[up] {
		return true
	}
	if hasAnyTag(m, "yb", "commodities", "commodity") {
		return true
	}
	if isSolanaCommodityToken(m) || isSolanaETFToken(m) {
		return true
	}
	return hasAnyTag(m, "rwa")
}

func rankSolanaDiscoverTokens(items []TokenMeta, preferRWACore bool) {
	slices.SortFunc(items, func(a, b TokenMeta) int {
		if preferRWACore {
			aCore := solanaRWACoreSymbols[strings.ToUpper(strings.TrimSpace(a.Symbol))] || hasAnyTag(a, "yb", "commodities")
			bCore := solanaRWACoreSymbols[strings.ToUpper(strings.TrimSpace(b.Symbol))] || hasAnyTag(b, "yb", "commodities")
			if aCore != bCore {
				if aCore {
					return -1
				}
				return 1
			}
		}
		if a.Volume24hUSD != b.Volume24hUSD {
			if a.Volume24hUSD > b.Volume24hUSD {
				return -1
			}
			return 1
		}
		if a.LiquidityUSD != b.LiquidityUSD {
			if a.LiquidityUSD > b.LiquidityUSD {
				return -1
			}
			return 1
		}
		if a.MarketCapUSD != b.MarketCapUSD {
			if a.MarketCapUSD > b.MarketCapUSD {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Symbol, b.Symbol)
	})
}

func (e *Engine) getVerifiedCatalog(ctx context.Context) ([]TokenMeta, error) {
	now := e.cfg.Now()
	e.discoverMu.Lock()
	if len(e.verifiedCatalog) > 0 && now.Before(e.verifiedCatalogExp) {
		cp := make([]TokenMeta, len(e.verifiedCatalog))
		copy(cp, e.verifiedCatalog)
		e.discoverMu.Unlock()
		return cp, nil
	}
	if e.verifiedInflight != nil {
		waitCh := e.verifiedInflight.done
		call := e.verifiedInflight
		e.discoverMu.Unlock()
		select {
		case <-waitCh:
			if call.err != nil {
				return nil, call.err
			}
			cp := make([]TokenMeta, len(call.items))
			copy(cp, call.items)
			return cp, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &verifiedCatalogCall{done: make(chan struct{})}
	e.verifiedInflight = call
	e.discoverMu.Unlock()

	fCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	items, err := e.fetchJupiterDiscoverPath(fCtx, "/tag?query=verified")
	cancel()

	call.items = items
	call.err = err
	close(call.done)

	e.discoverMu.Lock()
	e.verifiedInflight = nil
	if err == nil && len(items) > 0 {
		e.verifiedCatalog = make([]TokenMeta, len(items))
		copy(e.verifiedCatalog, items)
		e.verifiedCatalogExp = e.cfg.Now().Add(verifiedCatalogTTL)
	}
	e.discoverMu.Unlock()

	if err != nil {
		return nil, err
	}
	return items, nil
}

// ResolveMintBySymbol resolves a Solana ticker symbol (e.g. "SOL", "NVDAx", "SPYx", "JUP", "PAXG")
// into its canonical Base58 mint address using Pinned -> Verified Catalog -> SQLite -> Jupiter V2 verified search.
func (e *Engine) ResolveMintBySymbol(ctx context.Context, rawSymbol string) (string, bool) {
	sym := strings.TrimSpace(rawSymbol)
	if sym == "" {
		return "", false
	}
	if len(sym) >= 32 && len(sym) <= 44 && !strings.ContainsAny(sym, "/-:") {
		return sym, true
	}
	// Strip pair quote suffixes like "SOL-USDC" or "SOL/USDC" or "SOL-USD".
	up := strings.ToUpper(sym)
	for _, sep := range []string{"/", "-"} {
		if idx := strings.Index(up, sep); idx > 0 {
			up = up[:idx]
			break
		}
	}
	// 1. Pinned registry first (instant, zero network).
	for _, p := range e.pinnedList {
		if strings.EqualFold(p.Symbol, up) {
			return p.Mint, true
		}
	}
	// 2. Cached verified catalog in RAM.
	e.discoverMu.Lock()
	var bestRAM TokenMeta
	for _, m := range e.verifiedCatalog {
		if strings.EqualFold(m.Symbol, up) {
			if bestRAM.Mint == "" || m.Volume24hUSD > bestRAM.Volume24hUSD || (m.Volume24hUSD == bestRAM.Volume24hUSD && m.LiquidityUSD > bestRAM.LiquidityUSD) {
				bestRAM = m
			}
		}
	}
	e.discoverMu.Unlock()
	if bestRAM.Mint != "" {
		return bestRAM.Mint, true
	}
	// 3. SQLite token_meta exact symbol match (verified & highest liquidity first).
	if e.db != nil {
		e.mu.RLock()
		var mint string
		err := e.db.QueryRowContext(ctx, `
SELECT mint FROM token_meta
WHERE upper(symbol) = ?
ORDER BY is_verified DESC, liquidity_usd DESC, market_cap_usd DESC
LIMIT 1`, up).Scan(&mint)
		e.mu.RUnlock()
		if err == nil && len(mint) >= 32 {
			return mint, true
		}
	}
	// 4. Live Jupiter Tokens V2 search (verified exact-symbol match only, avoiding scam duplicates).
	if !e.cfg.FixtureMode {
		fCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if jupList, err := e.fetchJupiterTokensV2(fCtx, up); err == nil {
			var best TokenMeta
			for _, m := range jupList {
				if !strings.EqualFold(m.Symbol, up) {
					continue
				}
				if m.Verified == nil || !*m.Verified {
					continue
				}
				if best.Mint == "" || m.Volume24hUSD > best.Volume24hUSD || (m.Volume24hUSD == best.Volume24hUSD && m.LiquidityUSD > best.LiquidityUSD) {
					best = m
				}
			}
			if best.Mint != "" {
				return best.Mint, true
			}
		}
	}
	return "", false
}

// GetTokenIconsBatch resolves up to 36 Solana token icons into CSP-safe data URIs in a single request,
// pre-hydrating missing metadata in one batch Jupiter call instead of firing 25+ concurrent upstream lookups.
func (e *Engine) GetTokenIconsBatch(ctx context.Context, mints []string) map[string]string {
	cleaned := make([]string, 0, min(len(mints), 36))
	seen := make(map[string]bool, len(mints))
	for _, raw := range mints {
		m := strings.TrimSpace(raw)
		if len(m) < 32 || len(m) > 44 || seen[m] {
			continue
		}
		seen[m] = true
		cleaned = append(cleaned, m)
		if len(cleaned) >= 36 {
			break
		}
	}
	if len(cleaned) == 0 {
		return map[string]string{}
	}
	// Pre-hydrate any mints lacking cached disk icon AND lacking RemoteLogoURI in ONE batch call.
	var needMeta []string
	for _, m := range cleaned {
		if _, _, ok := e.readCachedIcon(m); ok {
			continue
		}
		if meta, ok := e.getMetaFast(ctx, m); !ok || strings.TrimSpace(meta.RemoteLogoURI) == "" {
			needMeta = append(needMeta, m)
		}
	}
	if len(needMeta) > 0 && !e.cfg.FixtureMode {
		_ = e.LookupMints(ctx, needMeta, nil)
	}
	out := make(map[string]string, len(cleaned))
	var outMu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, mint := range cleaned {
		wg.Add(1)
		sem <- struct{}{}
		go func(m string) {
			defer wg.Done()
			defer func() { <-sem }()
			data, ct, err := e.GetTokenIcon(ctx, m)
			if err == nil && len(data) > 0 {
				outMu.Lock()
				out[m] = IconDataURI(data, ct)
				outMu.Unlock()
			}
		}(mint)
	}
	wg.Wait()
	return out
}

func (e *Engine) cachedTokensForCategory(ctx context.Context, cat string, limit int) []TokenMeta {
	// Honest fallback in live mode (NO fake fixture prices!): merge pinned tokens + SQLite cached token_meta.
	byMint := make(map[string]TokenMeta, 64)
	for _, p := range e.pinnedList {
		if p.Mint == "" || p.Source == "devnet" {
			continue
		}
		if m, ok := e.getMetaFast(ctx, p.Mint); ok {
			byMint[p.Mint] = m
		} else {
			byMint[p.Mint] = p
		}
	}
	if e.db != nil {
		var sqlRows []TokenMeta
		e.mu.RLock()
		rows, err := e.db.QueryContext(ctx, `
SELECT mint, symbol, name, decimals, token_program, remote_logo_uri,
       is_verified, organic_score, organic_label, is_sus,
       mint_auth_disabled, freeze_auth_disabled, liquidity_usd, market_cap_usd,
       circulating_supply, total_supply, fdv_usd,
       volume_24h_usd, net_volume_24h_usd, created_at_sec,
       tags_json, source, updated_at
FROM token_meta
ORDER BY volume_24h_usd DESC, liquidity_usd DESC, market_cap_usd DESC
LIMIT 250`)
		if err == nil {
			for rows.Next() {
				if m, sErr := scanTokenMetaRow(rows); sErr == nil {
					sqlRows = append(sqlRows, m)
				}
			}
			rows.Close()
		}
		for i := range sqlRows {
			if pr, okP := e.getCachedPriceNoLock(ctx, sqlRows[i].Mint); okP {
				sqlRows[i].PriceUSD = pr.USDPrice
				sqlRows[i].Change24hPct = pr.Change24hPct
			}
			byMint[sqlRows[i].Mint] = sqlRows[i]
		}
		e.mu.RUnlock()
	}
	pool := make([]TokenMeta, 0, len(byMint))
	for _, m := range byMint {
		if matchesSolanaDiscoverCategory(m, cat) {
			pool = append(pool, m)
		}
	}
	rankSolanaDiscoverTokens(pool, cat == "rwa")
	if len(pool) > limit {
		pool = pool[:limit]
	}
	return pool
}

func matchesSolanaDiscoverCategory(m TokenMeta, cat string) bool {
	switch cat {
	case "stocks":
		return isSolanaStockToken(m)
	case "etfs":
		return isSolanaETFToken(m)
	case "commodities":
		return isSolanaCommodityToken(m)
	case "defi":
		return isSolanaDeFiToken(m)
	case "bridged":
		return isBridgedSolanaToken(m)
	case "rwa":
		return isSolanaRWAToken(m)
	case "memes":
		return isSolanaMemeToken(m)
	case "verified":
		return m.Verified != nil && *m.Verified
	default: // "all", "toptraded", "trending"
		return !isSolanaMemeToken(m)
	}
}
