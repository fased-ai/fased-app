package soltokens

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	defaultRugCheckBaseURL = "https://api.rugcheck.xyz/v1/tokens"
	defaultGoPlusBaseURL   = "https://api.gopluslabs.io/api/v1/solana/token_security"
	defaultAuditTTL        = 45 * time.Second
	maxAuditRespBytes      = 128 * 1024
	maxRugCheckFullBytes   = 4 * 1024 * 1024
)

var issuerRegulatedFreezeMints = map[string]string{
	onchain.USDC: "Circle USDC",
	onchain.USDT: "Tether USDT",
	"2b1kV6DkPAnxd5ixfnxCpjxmKwqjjaYmCZfHsFu24GXo": "PayPal PYUSD",
	"cbbtcf3aa214zXHbiAZQwf4122FBYbraNdFqgw4iMij":  "Coinbase cbBTC",
	"3NZ9JMVBmGAqocybic2c7LQCJScmgsAZ6vQqTDzcqmJh": "Portal WBTC",
}

// TokenSecurityRisk describes a single risk finding returned by on-chain or third-party token auditors.
type TokenSecurityRisk struct {
	Name        string  `json:"name"`
	Level       string  `json:"level"` // info | warn | danger
	Description string  `json:"description,omitempty"`
	Value       string  `json:"value,omitempty"`
	Score       float64 `json:"score,omitempty"`
	Source      string  `json:"source,omitempty"`
}

// TokenSecurityAudit aggregates SPL/Token-2022 on-chain checks, Jupiter V2 shield, RugCheck, and optional GoPlus BYOK findings.
type TokenSecurityAudit struct {
	Mint                    string              `json:"mint"`
	Symbol                  string              `json:"symbol,omitempty"`
	Name                    string              `json:"name,omitempty"`
	CheckedAt               int64               `json:"checkedAt"`
	CacheTTLSec             int                 `json:"cacheTtlSec"`
	RiskLevel               string              `json:"riskLevel"` // safe | caution | danger | unknown
	RiskScore               float64             `json:"riskScore"`
	Verified                *bool               `json:"verified,omitempty"`
	IsSus                   bool                `json:"isSus,omitempty"`
	OrganicScore            *float64            `json:"organicScore,omitempty"`
	OrganicLabel            string              `json:"organicLabel,omitempty"`
	MintAuthorityDisabled   *bool               `json:"mintAuthorityDisabled,omitempty"`
	FreezeAuthorityDisabled *bool               `json:"freezeAuthorityDisabled,omitempty"`
	IsToken2022             bool                `json:"isToken2022,omitempty"`
	TransferFeeBps          uint16              `json:"transferFeeBps,omitempty"`
	PermanentDelegate       bool                `json:"permanentDelegate,omitempty"`
	NonTransferable         bool                `json:"nonTransferable,omitempty"`
	DefaultAccountFrozen    bool                `json:"defaultAccountFrozen,omitempty"`
	TransferHook            bool                `json:"transferHook,omitempty"`
	Extensions              []string            `json:"extensions,omitempty"`
	LPLockedPct             *float64            `json:"lpLockedPct,omitempty"`
	Top10HoldersPct         *float64            `json:"top10HoldersPct,omitempty"`
	DevHoldingsPct          *float64            `json:"devHoldingsPct,omitempty"`
	BundledDetected         bool                `json:"bundledDetected,omitempty"`
	Sources                 []string            `json:"sources"`
	Risks                   []TokenSecurityRisk `json:"risks"`
	Fixture                 bool                `json:"fixture,omitempty"`
}

// AuditOptions controls cache freshness and optional custom TTLs when auditing a mint.
type AuditOptions struct {
	Fresh bool
	TTL   time.Duration
}

type cachedAudit struct {
	audit     TokenSecurityAudit
	expiresAt time.Time
}

func cloneAuditValue[T bool | float64](v *T) *T {
	if v == nil {
		return nil
	}
	return new(*v)
}

func cloneTokenSecurityAudit(out TokenSecurityAudit) TokenSecurityAudit {
	out.Verified = cloneAuditValue(out.Verified)
	out.OrganicScore = cloneAuditValue(out.OrganicScore)
	out.MintAuthorityDisabled = cloneAuditValue(out.MintAuthorityDisabled)
	out.FreezeAuthorityDisabled = cloneAuditValue(out.FreezeAuthorityDisabled)
	out.LPLockedPct = cloneAuditValue(out.LPLockedPct)
	out.Top10HoldersPct = cloneAuditValue(out.Top10HoldersPct)
	out.DevHoldingsPct = cloneAuditValue(out.DevHoldingsPct)
	out.Extensions = append([]string{}, out.Extensions...)
	out.Sources = append([]string{}, out.Sources...)
	out.Risks = append([]TokenSecurityRisk{}, out.Risks...)
	return out
}

func (e *Engine) nowTime() time.Time {
	if e != nil && e.cfg.Now != nil {
		return e.cfg.Now()
	}
	return time.Now()
}

func addUniqueSource(sources []string, src string) []string {
	clean := strings.TrimSpace(src)
	if clean == "" || slices.Contains(sources, clean) {
		return sources
	}
	return append(sources, clean)
}

func appendUniqueRisk(risks []TokenSecurityRisk, next TokenSecurityRisk) []TokenSecurityRisk {
	nameLower := strings.ToLower(strings.TrimSpace(next.Name))
	for _, r := range risks {
		if strings.ToLower(strings.TrimSpace(r.Name)) == nameLower {
			return risks
		}
	}
	return append(risks, next)
}

// AuditToken merges SPL/Token-2022 on-chain decoding, Jupiter metadata, free RugCheck summary,
// and optional GoPlus BYOK into a 45s cached (or Fresh=true bypassed) security report.
func (e *Engine) AuditToken(ctx context.Context, mint string, reader *AccountReader, opts AuditOptions) TokenSecurityAudit {
	cleanMint := strings.TrimSpace(mint)
	now := e.nowTime().UTC()
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultAuditTTL
	}
	cacheKey := reader.key(cleanMint)
	if !opts.Fresh && cleanMint != "" && ctx.Err() == nil {
		e.auditMu.Lock()
		hit, ok := e.auditCache[cacheKey]
		e.auditMu.Unlock()
		if ok && now.Before(hit.expiresAt) {
			return cloneTokenSecurityAudit(hit.audit)
		}
	}

	audit := TokenSecurityAudit{
		Mint:        cleanMint,
		CheckedAt:   now.Unix(),
		CacheTTLSec: int(ttl.Seconds()),
		RiskLevel:   "safe",
		Sources:     []string{},
		Risks:       []TokenSecurityRisk{},
	}

	if ctx.Err() != nil {
		audit.RiskLevel = "unknown"
		return audit
	}

	// Canonical native SOL has fixed zero-risk posture.
	if cleanMint == onchain.SOL {
		tTrue := true
		lp100 := 100.0
		org100 := 100.0
		audit.Symbol = "SOL"
		audit.Name = "Solana"
		audit.Verified = &tTrue
		audit.OrganicScore = &org100
		audit.MintAuthorityDisabled = &tTrue
		audit.FreezeAuthorityDisabled = &tTrue
		audit.LPLockedPct = &lp100
		audit.Sources = []string{"native"}
		e.storeCachedAudit(ctx, cacheKey, audit, now.Add(ttl))
		return audit
	}

	if e.cfg.FixtureMode {
		tTrue := true
		lp98 := 98.5
		top10 := 14.2
		devPct := 1.8
		org96 := 96.0
		audit.Fixture = true
		audit.Verified = &tTrue
		audit.OrganicScore = &org96
		audit.MintAuthorityDisabled = &tTrue
		audit.FreezeAuthorityDisabled = &tTrue
		audit.LPLockedPct = &lp98
		audit.Top10HoldersPct = &top10
		audit.DevHoldingsPct = &devPct
		audit.Sources = []string{"onchain", "jupiter-v2", "rugcheck"}
		if metaMap := e.LookupMints(ctx, []string{cleanMint}, nil); len(metaMap) > 0 {
			if m, ok := metaMap[cleanMint]; ok {
				audit.Symbol = m.Symbol
				audit.Name = m.Name
				audit.IsToken2022 = strings.EqualFold(m.TokenProgram, "token-2022")
			}
		}
		e.storeCachedAudit(ctx, cacheKey, audit, now.Add(ttl))
		return cloneTokenSecurityAudit(audit)
	}

	// 1. Metadata lookup (pinned / SQLite / Jupiter V2).
	if metas := e.LookupMints(ctx, []string{cleanMint}, reader); len(metas) > 0 {
		if m, ok := metas[cleanMint]; ok {
			audit.Symbol = m.Symbol
			audit.Name = m.Name
			audit.Verified = m.Verified
			audit.IsSus = m.IsSus
			audit.OrganicScore = m.OrganicScore
			audit.OrganicLabel = m.OrganicLabel
			audit.MintAuthorityDisabled = m.MintAuthorityDisabled
			audit.FreezeAuthorityDisabled = m.FreezeAuthorityDisabled
			audit.IsToken2022 = strings.EqualFold(m.TokenProgram, "token-2022")
			if m.Source != "" {
				audit.Sources = addUniqueSource(audit.Sources, m.Source)
			}
		}
	}

	// 2–4. Run direct SPL/Token-2022 decode, RugCheck report, and optional GoPlus concurrently.
	var (
		wg         sync.WaitGroup
		onchainSec *SPLMintSecurity
		rcAudit    TokenSecurityAudit
		gpAudit    TokenSecurityAudit
	)
	if reader != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if res, err := reader.Read(ctx, reader.WalletID, []string{cleanMint}); err == nil && len(res.Accounts) > 0 && len(res.Accounts[0]) > 0 {
				ownerProg := ""
				if len(res.Owners) > 0 {
					ownerProg = res.Owners[0]
				}
				if sec, sErr := DecodeSPLMintSecurity(res.Accounts[0], ownerProg); sErr == nil {
					secCopy := sec
					onchainSec = &secCopy
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		e.mergeRugCheckSummary(ctx, cleanMint, &rcAudit)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		e.mergeGoPlusSecurity(ctx, cleanMint, &gpAudit)
	}()
	wg.Wait()

	if onchainSec != nil {
		audit.Sources = addUniqueSource(audit.Sources, "onchain")
		audit.MintAuthorityDisabled = boolPtr(onchainSec.MintAuthorityDisabled)
		audit.FreezeAuthorityDisabled = boolPtr(onchainSec.FreezeAuthorityDisabled)
		audit.IsToken2022 = onchainSec.IsToken2022
		audit.TransferFeeBps = onchainSec.TransferFeeBps
		audit.PermanentDelegate = onchainSec.PermanentDelegate
		audit.NonTransferable = onchainSec.NonTransferable
		audit.DefaultAccountFrozen = onchainSec.DefaultAccountFrozen
		audit.TransferHook = onchainSec.TransferHook
		audit.Extensions = append([]string(nil), onchainSec.Extensions...)
	}
	mergeExternalAuditOverlay(&audit, rcAudit, onchainSec != nil)
	mergeExternalAuditOverlay(&audit, gpAudit, onchainSec != nil)

	// Derive standardized risk flags & aggregate RiskLevel / RiskScore.
	finalizeAuditRisks(&audit)

	e.storeCachedAudit(ctx, cacheKey, audit, now.Add(ttl))
	return cloneTokenSecurityAudit(audit)
}

func mergeExternalAuditOverlay(dst *TokenSecurityAudit, ext TokenSecurityAudit, hasOnchain bool) {
	for _, s := range ext.Sources {
		dst.Sources = addUniqueSource(dst.Sources, s)
	}
	if ext.RiskScore > dst.RiskScore {
		dst.RiskScore = ext.RiskScore
	}
	if ext.LPLockedPct != nil && dst.LPLockedPct == nil {
		v := *ext.LPLockedPct
		dst.LPLockedPct = &v
	}
	if ext.Top10HoldersPct != nil && dst.Top10HoldersPct == nil {
		v := *ext.Top10HoldersPct
		dst.Top10HoldersPct = &v
	}
	if ext.DevHoldingsPct != nil && dst.DevHoldingsPct == nil {
		v := *ext.DevHoldingsPct
		dst.DevHoldingsPct = &v
	}
	if ext.BundledDetected {
		dst.BundledDetected = true
	}
	if ext.IsToken2022 {
		dst.IsToken2022 = true
	}
	if ext.NonTransferable {
		dst.NonTransferable = true
	}
	if ext.PermanentDelegate {
		dst.PermanentDelegate = true
	}
	if ext.MintAuthorityDisabled != nil && (dst.MintAuthorityDisabled == nil || (!*ext.MintAuthorityDisabled && !hasOnchain)) {
		dst.MintAuthorityDisabled = boolPtr(*ext.MintAuthorityDisabled)
	}
	if ext.FreezeAuthorityDisabled != nil && (dst.FreezeAuthorityDisabled == nil || (!*ext.FreezeAuthorityDisabled && !hasOnchain)) {
		dst.FreezeAuthorityDisabled = boolPtr(*ext.FreezeAuthorityDisabled)
	}
	for _, r := range ext.Risks {
		dst.Risks = appendUniqueRisk(dst.Risks, r)
	}
}

func (e *Engine) storeCachedAudit(ctx context.Context, key tokenKey, audit TokenSecurityAudit, expiresAt time.Time) {
	if key.mint == "" || ctx.Err() != nil || len(audit.Sources) == 0 {
		return
	}
	e.auditMu.Lock()
	defer e.auditMu.Unlock()
	if e.auditCache == nil {
		e.auditCache = make(map[tokenKey]cachedAudit)
	}
	if len(e.auditCache) >= 256 {
		now := e.nowTime().UTC()
		for k, v := range e.auditCache {
			if now.After(v.expiresAt) {
				delete(e.auditCache, k)
			}
		}
	}
	if _, exists := e.auditCache[key]; !exists && len(e.auditCache) >= 256 {
		return
	}
	e.auditCache[key] = cachedAudit{
		audit:     cloneTokenSecurityAudit(audit),
		expiresAt: expiresAt,
	}
}

func (e *Engine) mergeRugCheckSummary(ctx context.Context, mint string, audit *TokenSecurityAudit) {
	base := strings.TrimRight(strings.TrimSpace(e.cfg.RugCheckBaseURL), "/")
	if base == "" {
		base = defaultRugCheckBaseURL
	}
	fetchRC := func(reqURL string, maxBytes int64) ([]byte, bool) {
		callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(callCtx, http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, false
		}
		req.Header.Set("Accept", "application/json")
		resp, err := e.httpClient.Do(req)
		if err != nil {
			return nil, false
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		_ = resp.Body.Close()
		if rErr != nil || resp.StatusCode != http.StatusOK || int64(len(body)) > maxBytes {
			return nil, false
		}
		return body, true
	}
	// Prefer full /report (exposes topHolders, creatorBalance, markets LP lock, rugged, insiders)
	// and gracefully fall back to /report/summary when unavailable or too large.
	body, ok := fetchRC(fmt.Sprintf("%s/%s/report", base, url.PathEscape(mint)), maxRugCheckFullBytes)
	if !ok {
		body, ok = fetchRC(fmt.Sprintf("%s/%s/report/summary", base, url.PathEscape(mint)), maxAuditRespBytes)
		if !ok {
			return
		}
	}
	var rc struct {
		Score           float64  `json:"score"`
		ScoreNormalised *float64 `json:"score_normalised"`
		NormalizedScore *float64 `json:"normalizedScore"`
		LPLockedPct     *float64 `json:"lpLockedPct"`
		TokenProgram    string   `json:"tokenProgram"`
		Rugged          bool     `json:"rugged"`
		Creator         string   `json:"creator"`
		CreatorBalance  float64  `json:"creatorBalance"`
		Token           *struct {
			Supply   float64 `json:"supply"`
			Decimals uint8   `json:"decimals"`
		} `json:"token"`
		TopHolders []struct {
			Address string  `json:"address"`
			Pct     float64 `json:"pct"`
			Insider bool    `json:"insider"`
		} `json:"topHolders"`
		Markets []struct {
			LP *struct {
				LPLockedPct float64 `json:"lpLockedPct"`
			} `json:"lp"`
		} `json:"markets"`
		InsiderNetworks []json.RawMessage `json:"insiderNetworks"`
		Risks           []struct {
			Name        string  `json:"name"`
			Value       string  `json:"value"`
			Description string  `json:"description"`
			Level       string  `json:"level"`
			Score       float64 `json:"score"`
		} `json:"risks"`
	}
	if err := json.Unmarshal(body, &rc); err != nil {
		return
	}
	audit.Sources = addUniqueSource(audit.Sources, "rugcheck")
	switch {
	case rc.ScoreNormalised != nil:
		if *rc.ScoreNormalised > audit.RiskScore {
			audit.RiskScore = *rc.ScoreNormalised
		}
	case rc.NormalizedScore != nil:
		if *rc.NormalizedScore > audit.RiskScore {
			audit.RiskScore = *rc.NormalizedScore
		}
	case rc.Score > 0:
		// RugCheck raw scores can exceed 100; clamp to 0..100 when normalized score is absent.
		clamped := rc.Score
		if clamped > 100 {
			clamped = 100
		}
		if clamped > audit.RiskScore {
			audit.RiskScore = clamped
		}
	}
	if rc.LPLockedPct != nil {
		v := *rc.LPLockedPct
		audit.LPLockedPct = &v
	} else if len(rc.Markets) > 0 {
		maxLP := -1.0
		for _, m := range rc.Markets {
			if m.LP != nil && m.LP.LPLockedPct > maxLP {
				maxLP = m.LP.LPLockedPct
			}
		}
		if maxLP >= 0 {
			v := maxLP
			audit.LPLockedPct = &v
		}
	}
	if len(rc.TopHolders) > 0 {
		var top10 float64
		for i, h := range rc.TopHolders {
			if i >= 10 {
				break
			}
			if h.Pct > 0 {
				top10 += h.Pct
			}
			if h.Insider {
				audit.BundledDetected = true
			}
		}
		if top10 > 0 {
			if top10 > 100 {
				top10 = 100
			}
			audit.Top10HoldersPct = floatPtr(top10)
		}
	}
	if rc.Token != nil && rc.Token.Supply > 0 && rc.CreatorBalance >= 0 && strings.TrimSpace(rc.Creator) != "" {
		devPct := (rc.CreatorBalance / rc.Token.Supply) * 100.0
		if devPct >= 0 && devPct <= 100 {
			audit.DevHoldingsPct = floatPtr(devPct)
		}
	}
	if len(rc.InsiderNetworks) > 0 {
		audit.BundledDetected = true
	}
	if rc.Rugged {
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "RuggedToken",
			Level:       "danger",
			Description: "Token flagged as rugged by RugCheck",
			Source:      "rugcheck",
		})
	}
	if strings.TrimSpace(rc.TokenProgram) == onchain.Token2022 {
		audit.IsToken2022 = true
	}
	for _, r := range rc.Risks {
		lvl := strings.ToLower(strings.TrimSpace(r.Level))
		if lvl != "danger" && lvl != "warn" {
			lvl = "info"
		}
		nameLower := strings.ToLower(r.Name)
		if strings.Contains(nameLower, "bundle") || strings.Contains(nameLower, "insider") {
			audit.BundledDetected = true
		}
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        r.Name,
			Level:       lvl,
			Description: r.Description,
			Value:       r.Value,
			Score:       r.Score,
			Source:      "rugcheck",
		})
	}
}

func (e *Engine) mergeGoPlusSecurity(ctx context.Context, mint string, audit *TokenSecurityAudit) {
	if e.cfg.GoPlusAPIKeyFunc == nil {
		return
	}
	key := strings.TrimSpace(e.cfg.GoPlusAPIKeyFunc())
	if key == "" {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(e.cfg.GoPlusBaseURL), "/")
	if base == "" {
		base = defaultGoPlusBaseURL
	}
	reqURL := fmt.Sprintf("%s?contract_addresses=%s", base, url.QueryEscape(mint))
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", key)
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return
	}
	body, rErr := io.ReadAll(io.LimitReader(resp.Body, maxAuditRespBytes+1))
	_ = resp.Body.Close()
	if rErr != nil || resp.StatusCode != http.StatusOK || len(body) > maxAuditRespBytes {
		return
	}
	var gp struct {
		Result map[string]struct {
			Mintable struct {
				Status string `json:"status"`
			} `json:"mintable"`
			Freezable struct {
				Status string `json:"status"`
			} `json:"freezable"`
			Closable struct {
				Status string `json:"status"`
			} `json:"closable"`
			BalanceMutableAuthority struct {
				Status string `json:"status"`
			} `json:"balance_mutable_authority"`
			NonTransferable string `json:"non_transferable"`
			Holders         []struct {
				Percent  string `json:"percent"`
				IsLocked int    `json:"is_locked"`
			} `json:"holders"`
			Creators []struct {
				Percent string `json:"percent"`
			} `json:"creators"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &gp); err != nil {
		return
	}
	item, ok := gp.Result[mint]
	if !ok {
		for k, v := range gp.Result {
			if strings.EqualFold(k, mint) {
				item = v
				ok = true
				break
			}
		}
	}
	if !ok {
		return
	}
	audit.Sources = addUniqueSource(audit.Sources, "goplus")
	if item.Mintable.Status == "1" {
		audit.MintAuthorityDisabled = boolPtr(false)
	} else if item.Mintable.Status == "0" && audit.MintAuthorityDisabled == nil {
		audit.MintAuthorityDisabled = boolPtr(true)
	}
	if item.Freezable.Status == "1" {
		audit.FreezeAuthorityDisabled = boolPtr(false)
	} else if item.Freezable.Status == "0" && audit.FreezeAuthorityDisabled == nil {
		audit.FreezeAuthorityDisabled = boolPtr(true)
	}
	if item.NonTransferable == "1" {
		audit.NonTransferable = true
	}
	if item.BalanceMutableAuthority.Status == "1" {
		audit.PermanentDelegate = true
	}
	if len(item.Holders) > 0 {
		var top10 float64
		for i, h := range item.Holders {
			if i >= 10 {
				break
			}
			if pct, pErr := strconv.ParseFloat(strings.TrimSpace(h.Percent), 64); pErr == nil && pct > 0 {
				if pct <= 1.0 {
					pct *= 100
				}
				top10 += pct
			}
		}
		if top10 > 0 {
			audit.Top10HoldersPct = floatPtr(top10)
		}
	}
	if len(item.Creators) > 0 {
		var devPct float64
		for _, c := range item.Creators {
			if pct, pErr := strconv.ParseFloat(strings.TrimSpace(c.Percent), 64); pErr == nil && pct > 0 {
				if pct <= 1.0 {
					pct *= 100
				}
				devPct += pct
			}
		}
		if devPct > 0 {
			audit.DevHoldingsPct = floatPtr(devPct)
		}
	}
}

func finalizeAuditRisks(audit *TokenSecurityAudit) {
	if audit.IsSus {
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "JupiterShieldFlagged",
			Level:       "danger",
			Description: "Token flagged suspicious by Jupiter Shield",
			Source:      "jupiter-v2",
		})
	}
	if audit.MintAuthorityDisabled != nil && !*audit.MintAuthorityDisabled {
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "ActiveMintAuthority",
			Level:       "warn",
			Description: "Mint authority can issue additional supply",
			Source:      "onchain",
		})
	}
	if audit.FreezeAuthorityDisabled != nil && !*audit.FreezeAuthorityDisabled {
		if issuerName, isCanonical := issuerRegulatedFreezeMints[strings.TrimSpace(audit.Mint)]; isCanonical {
			audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
				Name:        "IssuerFreezeAuthority",
				Level:       "info",
				Value:       issuerName,
				Description: "Issuer-regulated canonical asset maintains a compliance freeze authority",
				Source:      "onchain",
			})
		} else {
			audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
				Name:        "ActiveFreezeAuthority",
				Level:       "danger",
				Description: "Freeze authority can freeze holder token accounts",
				Source:      "onchain",
			})
		}
	}
	if slices.Contains(audit.Extensions, "Pausable") {
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "PausableMint",
			Level:       "danger",
			Description: "Token-2022 Pausable extension can halt all transfers",
			Source:      "onchain",
		})
	}
	if audit.PermanentDelegate {
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "PermanentDelegate",
			Level:       "danger",
			Description: "Token-2022 PermanentDelegate can burn or transfer tokens from any account",
			Source:      "onchain",
		})
	}
	if audit.NonTransferable {
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "NonTransferable",
			Level:       "danger",
			Description: "Token-2022 NonTransferable mint cannot be transferred or sold freely",
			Source:      "onchain",
		})
	}
	if audit.DefaultAccountFrozen {
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "DefaultAccountFrozen",
			Level:       "danger",
			Description: "Token-2022 DefaultAccountState creates new accounts frozen",
			Source:      "onchain",
		})
	}
	if audit.TransferHook {
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "TransferHook",
			Level:       "warn",
			Description: "Token-2022 TransferHook invokes an external program on every transfer",
			Source:      "onchain",
		})
	}
	if audit.TransferFeeBps > 0 {
		lvl := "warn"
		if audit.TransferFeeBps >= 500 {
			lvl = "danger"
		}
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "TransferFeeConfig",
			Level:       lvl,
			Value:       fmt.Sprintf("%.2f%%", float64(audit.TransferFeeBps)/100.0),
			Description: "Token-2022 transfer tax applies on sends/swaps",
			Source:      "onchain",
		})
	}
	if audit.Top10HoldersPct != nil && *audit.Top10HoldersPct >= 50 {
		top10Source := "rugcheck"
		if slices.Contains(audit.Sources, "goplus") {
			top10Source = "goplus"
		}
		audit.Risks = appendUniqueRisk(audit.Risks, TokenSecurityRisk{
			Name:        "HighTop10Concentration",
			Level:       "warn",
			Value:       fmt.Sprintf("%.1f%%", *audit.Top10HoldersPct),
			Description: "Top 10 wallets control a high share of token supply",
			Source:      top10Source,
		})
	}

	hasDanger := false
	hasWarn := false
	score := audit.RiskScore
	for _, r := range audit.Risks {
		switch r.Level {
		case "danger":
			hasDanger = true
			if score < 70 {
				score += 25
			}
		case "warn":
			hasWarn = true
			if score < 40 {
				score += 10
			}
		}
	}
	if hasDanger || score >= 70 {
		audit.RiskLevel = "danger"
	} else if hasWarn || score >= 25 {
		audit.RiskLevel = "caution"
	} else {
		audit.RiskLevel = "safe"
	}
	audit.RiskScore = score
	if len(audit.Sources) == 0 {
		audit.RiskLevel = "unknown"
	}
}
