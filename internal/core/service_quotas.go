package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/providers"
)

// ServiceQuotaRule governs daily spend, credit budgets, RPM ceilings, and failover for AI Providers & Data/RPC APIs.
type ServiceQuotaRule struct {
	ServiceID         string           `json:"serviceId"` // openai | anthropic | google | deepseek | xai | openrouter | helius | evm_rpc | jupiter | birdeye | telegram
	Category          string           `json:"category"`  // ai_provider | data_api
	Label             string           `json:"label"`
	Unit              string           `json:"unit,omitempty"`       // usd | credits | cu | requests
	FreePublic        bool             `json:"freePublic,omitempty"` // true for zero-key public APIs (rate-limited by requests, no billing)
	MaxDailyUSD       float64          `json:"maxDailyUsd,omitempty"`
	MaxMonthlyUSD     float64          `json:"maxMonthlyUsd,omitempty"`
	MaxRequestsPerMin int              `json:"maxRequestsPerMin,omitempty"`
	DailyCreditBudget int64            `json:"dailyCreditBudget,omitempty"`
	ReadOnly          bool             `json:"readOnly,omitempty"`
	FailoverService   string           `json:"failoverService,omitempty"`
	FailClosed        bool             `json:"failClosed"`
	Paused            bool             `json:"paused"`
	EngineLimits      map[string]int64 `json:"engineLimits,omitempty"`
	PausedEngines     []string         `json:"pausedEngines,omitempty"`
	AllowedTasks      []string         `json:"allowedTasks,omitempty"`
	SpentTodayUSD     float64          `json:"spentTodayUsd"`
	SpentMonthUSD     float64          `json:"spentMonthUsd"`
	RequestsToday     int64            `json:"requestsToday"`
	CreditsToday      int64            `json:"creditsToday"`
	HourlyCredits     [24]int64        `json:"hourlyCredits,omitempty"`
	BySource          map[string]int64 `json:"bySource,omitempty"`
	ByHost            map[string]int64 `json:"byHost,omitempty"`
	DayUTC            string           `json:"dayUtc"`
	MonthUTC          string           `json:"monthUtc"`
	Warning80Pct      bool             `json:"warning80Pct"`
	UpdatedAt         int64            `json:"updatedAt"`
}

// ServiceQuotaDecision reports whether a provider/API call is permitted or should fail over.
type ServiceQuotaDecision struct {
	Allowed         bool   `json:"allowed"`
	Reason          string `json:"reason,omitempty"`
	FailoverService string `json:"failoverService,omitempty"`
	FailClosed      bool   `json:"failClosed,omitempty"`
	Warning80Pct    bool   `json:"warning80Pct"`
}

const defaultServiceQuotasFlushDelay = 5 * time.Second

func cloneServiceQuotaRule(in ServiceQuotaRule) ServiceQuotaRule {
	out := in
	if len(in.EngineLimits) > 0 {
		out.EngineLimits = make(map[string]int64, len(in.EngineLimits))
		for k, v := range in.EngineLimits {
			out.EngineLimits[k] = v
		}
	}
	if len(in.PausedEngines) > 0 {
		out.PausedEngines = append([]string(nil), in.PausedEngines...)
	}
	if len(in.AllowedTasks) > 0 {
		out.AllowedTasks = append([]string(nil), in.AllowedTasks...)
	}
	if len(in.BySource) > 0 {
		out.BySource = make(map[string]int64, len(in.BySource))
		for k, v := range in.BySource {
			out.BySource[k] = v
		}
	}
	if len(in.ByHost) > 0 {
		out.ByHost = make(map[string]int64, len(in.ByHost))
		for k, v := range in.ByHost {
			out.ByHost[k] = v
		}
	}
	return out
}

func cloneServiceQuotaRules(in []ServiceQuotaRule) []ServiceQuotaRule {
	out := make([]ServiceQuotaRule, len(in))
	for i := range in {
		out[i] = cloneServiceQuotaRule(in[i])
	}
	return out
}

func (s *Store) pruneServiceRPMLocked(sid string, nowUnix int64) []int64 {
	if s.quotasRPMWindow == nil {
		return nil
	}
	cutoff := nowUnix - 60
	ts := s.quotasRPMWindow[sid]
	if len(ts) == 0 {
		return nil
	}
	keep := ts[:0]
	for _, v := range ts {
		if v > cutoff {
			keep = append(keep, v)
		}
	}
	if len(keep) == 0 {
		delete(s.quotasRPMWindow, sid)
		return nil
	}
	s.quotasRPMWindow[sid] = keep
	return keep
}

func solanaRPCSourceForMethod(method string) string {
	low := strings.ToLower(strings.TrimSpace(method))
	switch {
	case strings.Contains(low, "wen") || strings.Contains(low, "mining") || strings.Contains(low, "programaccounts"):
		return "mine"
	case strings.Contains(low, "watch"):
		return "watch"
	case strings.Contains(low, "trade") || strings.Contains(low, "swap"):
		return "trade"
	case strings.Contains(low, "asset") || strings.Contains(low, "token") || strings.Contains(low, "history") || strings.Contains(low, "signature"):
		return "wallets"
	case strings.Contains(low, "balance") || strings.Contains(low, "account"):
		return "balance"
	default:
		return "rpc"
	}
}

func engineQuotaBucketForSource(src string) string {
	switch strings.ToLower(strings.TrimSpace(src)) {
	case "balance", "wallets":
		return "wallets"
	default:
		return strings.ToLower(strings.TrimSpace(src))
	}
}

func sanitizeEngineLimits(in map[string]int64) map[string]int64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int64, len(in))
	for k, v := range in {
		clean := strings.ToLower(strings.TrimSpace(k))
		if clean == "" || v <= 0 {
			continue
		}
		out[clean] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizePausedEngines(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		clean := strings.ToLower(strings.TrimSpace(raw))
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeRPCHostLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return strings.ToLower(u.Hostname())
		}
	}
	if i := strings.IndexAny(s, "?/#"); i >= 0 {
		s = s[:i]
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// Mining is an authenticated caller scope, independent of the RPC method used
// to price each attempt. A zero cost reserves a signer request whose exact cost
// is returned by the daemon. Negative cost only probes admission (WebSocket).
func (s *Store) beginMiningRPC(host string, cost int64) (custody.MiningRPCBudget, func(custody.MiningRPCUsage), error) {
	s.quotasMu.Lock()
	defer s.quotasMu.Unlock()
	now := time.Now().UTC()
	list, err := s.loadServiceQuotasLocked(now)
	if err != nil {
		return custody.MiningRPCBudget{}, nil, fmt.Errorf("mining quota unavailable: %w", err)
	}
	dec, err := s.checkQuotaLocked("helius", "mine", "mine", now)
	if err != nil {
		return custody.MiningRPCBudget{}, nil, err
	}
	if !dec.Allowed {
		return custody.MiningRPCBudget{}, nil, errors.New("mining RPC quota: " + dec.Reason)
	}
	for _, r := range list {
		if r.ServiceID != "helius" {
			continue
		}
		available := int64(math.MaxInt64)
		if cap := r.EngineLimits["mine"]; cap > 0 {
			available = cap - r.BySource["mine"]
		}
		if r.DailyCreditBudget > 0 {
			available = min(available, r.DailyCreditBudget-r.CreditsToday)
		}
		available -= s.miningRPCReserved
		if available < max(1, cost) {
			return custody.MiningRPCBudget{}, nil, errors.New("mining RPC quota: insufficient remaining credits")
		}
		var requests int64
		if r.MaxRequestsPerMin > 0 {
			remaining := int64(r.MaxRequestsPerMin-len(s.pruneServiceRPMLocked("helius", now.Unix()))) - s.miningRequestsReserved
			if remaining <= 0 {
				return custody.MiningRPCBudget{}, nil, errors.New("mining RPC quota: no requests remaining this minute")
			}
			// Leave room for concurrent wallet work on a busy signer. Every
			// unused request is returned as soon as the socket call finishes.
			requests = min(remaining, 32)
			// Share the tail of a busy minute between concurrent signer calls.
			if remaining >= 8 && s.miningRequestsReserved == 0 {
				requests = min(requests, (remaining+1)/2)
			}
		}
		if cost < 0 {
			return custody.MiningRPCBudget{}, nil, nil
		}
		if cost > 0 {
			_, err = s.recordQuotaLocked("helius", "mine", sanitizeRPCHostLabel(host), 0, cost, now)
			return custody.MiningRPCBudget{}, nil, err
		}
		// Reserve a bounded window without holding the store mutex over IPC.
		// No artificial request ceiling on an uncapped installation.
		held := int64(0)
		if r.DailyCreditBudget > 0 || r.EngineLimits["mine"] > 0 {
			held = min(available, 256)
		}
		s.miningRPCReserved += held
		s.miningRequestsReserved += requests
		return custody.MiningRPCBudget{Credits: held, Attempts: requests}, func(usage custody.MiningRPCUsage) {
			s.quotasMu.Lock()
			defer s.quotasMu.Unlock()
			s.miningRPCReserved -= held
			s.miningRequestsReserved -= requests
			if usage.Credits > 0 {
				_, _ = s.recordUsageLocked("helius", "mine", "rpc", 0, usage.Credits, time.Now().UTC(), usage.Attempts, usage.HeliusCredits)
			}
		}, nil
	}
	return custody.MiningRPCBudget{}, nil, errors.New("missing Solana mining quota")
}

// recordSolanaRPCUsage records real upstream Solana RPC calls into ServiceQuotas ("helius")
// for any Solana RPC provider, tracking both local daily credits and hourly/source/host attribution.
func (s *Store) recordSolanaRPCUsage(host string, method string, credits int64) {
	if s == nil || credits <= 0 {
		return
	}
	src := solanaRPCSourceForMethod(method)
	_, _ = s.RecordServiceUsageWithSourceAndHost(context.Background(), "helius", src, host, 0, credits)
}

func (s *Store) checkSolanaRPCQuota(host, method string) error {
	if s == nil || strings.TrimSpace(host) == "" {
		return nil
	}
	src := solanaRPCSourceForMethod(method)
	dec, err := s.CheckServiceQuotaForSource(context.Background(), "helius", src)
	if err == nil && !dec.Allowed {
		reasonLower := strings.ToLower(dec.Reason)
		if dec.FailClosed || strings.Contains(reasonLower, "engine") || strings.Contains(reasonLower, "paused") {
			return errors.New("Solana RPC quota exceeded: " + dec.Reason)
		}
	}
	return nil
}

func (s *Store) recordEVMRPCUsage(host, source string, credits int64) {
	if s == nil || credits <= 0 {
		return
	}
	if strings.TrimSpace(source) == "" {
		source = "evm"
	}
	_, _ = s.RecordServiceUsageWithSourceAndHost(context.Background(), "evm_rpc", source, host, 0, credits)
}

func (s *Store) checkEVMRPCQuota() error {
	if s == nil {
		return nil
	}
	dec, err := s.CheckServiceQuota(context.Background(), "evm_rpc")
	if err == nil && !dec.Allowed && dec.FailClosed {
		return errors.New("EVM RPC quota exceeded: " + dec.Reason)
	}
	return nil
}

func defaultServiceQuotas(now time.Time) []ServiceQuotaRule {
	day := now.UTC().Format("2006-01-02")
	month := now.UTC().Format("2006-01")
	ts := now.UTC().Unix()
	rules := []ServiceQuotaRule{
		{ServiceID: "openai", Category: "ai_provider", Label: "OpenAI", Unit: "usd", MaxDailyUSD: 20, MaxMonthlyUSD: 250, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "anthropic", Category: "ai_provider", Label: "Anthropic", Unit: "usd", MaxDailyUSD: 20, MaxMonthlyUSD: 250, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "google", Category: "ai_provider", Label: "Google Gemini", Unit: "usd", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "deepseek", Category: "ai_provider", Label: "DeepSeek", Unit: "usd", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "xai", Category: "ai_provider", Label: "xAI (Grok)", Unit: "usd", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "openrouter", Category: "ai_provider", Label: "OpenRouter", Unit: "usd", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "helius", Category: "data_api", Label: "Solana RPC", Unit: "credits", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "evm_rpc", Category: "data_api", Label: "EVM RPC", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "jupiter", Category: "data_api", Label: "Jupiter Swap & Tokens API", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "geckoterminal", Category: "data_api", Label: "GeckoTerminal Multi-Chain DEX OHLCV", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "dexscreener", Category: "data_api", Label: "DexScreener Solana Pools", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "cftc_cot", Category: "data_api", Label: "CFTC COT Positioning", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "us_treasury", Category: "data_api", Label: "U.S. Treasury Yield Curve", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "defillama", Category: "data_api", Label: "DeFiLlama Liquidity & DEX Flows", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "etf_flows", Category: "data_api", Label: "BTC & ETH Spot ETF Flows", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "btc_onchain", Category: "data_api", Label: "Bitcoin On-Chain (Mempool / Blockchain)", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "birdeye", Category: "data_api", Label: "Birdeye Solana OHLCV", Unit: "cu", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "coingecko_pro", Category: "data_api", Label: "CoinGecko Pro On-Chain", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "mobula", Category: "data_api", Label: "Mobula Solana Data", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "rugcheck", Category: "data_api", Label: "RugCheck Solana Audit", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "goplus", Category: "data_api", Label: "GoPlus Token Security", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "finnhub", Category: "data_api", Label: "Finnhub Macro & News", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "tradingeconomics", Category: "data_api", Label: "TradingEconomics Calendar", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "cryptopanic", Category: "data_api", Label: "CryptoPanic Feed", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "marketaux", Category: "data_api", Label: "Marketaux Global News", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "fmp", Category: "data_api", Label: "Financial Modeling Prep", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "twelvedata", Category: "data_api", Label: "Twelve Data Markets", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "massive", Category: "data_api", Label: "Massive (Polygon.io)", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
	}
	// Keep explicit budgets above. Newly registered providers meter tokens
	// without inventing a spending cap or granting access to inference.
	for _, id := range providers.CanonicalProviderOrder {
		if slices.ContainsFunc(rules, func(r ServiceQuotaRule) bool { return r.ServiceID == id }) {
			continue
		}
		def, _ := providers.ProviderDefinitionFor(id)
		rules = append(rules, ServiceQuotaRule{ServiceID: id, Category: "ai_provider", Label: def.Name, Unit: "credits", FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts})
	}
	return rules
}

func (s *Store) serviceQuotasPath() string {
	return filepath.Join(s.dir, "service-quotas.json")
}

func refreshQuotaRollover(r *ServiceQuotaRule, now time.Time) {
	day := now.UTC().Format("2006-01-02")
	month := now.UTC().Format("2006-01")
	if r.DayUTC != day {
		r.SpentTodayUSD = 0
		r.RequestsToday = 0
		r.CreditsToday = 0
		r.HourlyCredits = [24]int64{}
		r.BySource = nil
		r.ByHost = nil
		r.DayUTC = day
	}
	if r.MonthUTC != month {
		r.SpentMonthUSD = 0
		r.MonthUTC = month
	}
	r.Warning80Pct = (r.MaxDailyUSD > 0 && r.SpentTodayUSD >= r.MaxDailyUSD*0.80) ||
		(r.DailyCreditBudget > 0 && float64(r.CreditsToday) >= float64(r.DailyCreditBudget)*0.80)
}

func (s *Store) loadServiceQuotasLocked(now time.Time) ([]ServiceQuotaRule, error) {
	if s.quotasLoaded {
		for i := range s.quotasCache {
			refreshQuotaRollover(&s.quotasCache[i], now)
		}
		return s.quotasCache, nil
	}
	raw, err := os.ReadFile(s.serviceQuotasPath())
	if errors.Is(err, os.ErrNotExist) {
		s.quotasCache = defaultServiceQuotas(now)
		s.quotasLoaded = true
		return s.quotasCache, nil
	}
	if err != nil {
		return nil, err
	}
	var list []ServiceQuotaRule
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
		return nil, errors.New("invalid service quota policy")
	}
	defs := defaultServiceQuotas(now)
	defByID := make(map[string]ServiceQuotaRule, len(defs))
	for _, d := range defs {
		defByID[d.ServiceID] = d
	}
	seen := make(map[string]bool, len(list))
	for i := range list {
		refreshQuotaRollover(&list[i], now)
		if def, ok := defByID[list[i].ServiceID]; ok {
			list[i].Label = def.Label
			list[i].Unit = def.Unit
			list[i].FreePublic = def.FreePublic
		}
		seen[list[i].ServiceID] = true
	}
	for _, def := range defs {
		if !seen[def.ServiceID] {
			list = append(list, def)
		}
	}
	s.quotasCache = list
	s.quotasLoaded = true
	return s.quotasCache, nil
}

func (s *Store) saveServiceQuotasLocked(list []ServiceQuotaRule) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.serviceQuotasPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.serviceQuotasPath()); err != nil {
		return err
	}
	s.quotasDirty = false
	if s.quotasTimer != nil {
		s.quotasTimer.Stop()
		s.quotasTimer = nil
	}
	return nil
}

func (s *Store) scheduleServiceQuotasFlushLocked() {
	s.quotasDirty = true
	if s.quotasClosed {
		return
	}
	if s.quotasTimer != nil {
		return
	}
	delay := s.quotasFlushDelay
	if delay <= 0 {
		delay = defaultServiceQuotasFlushDelay
	}
	s.quotasTimer = time.AfterFunc(delay, func() {
		_ = s.flushServiceQuotas()
	})
}

func (s *Store) flushServiceQuotas() error {
	if s == nil {
		return nil
	}
	s.quotasMu.Lock()
	defer s.quotasMu.Unlock()
	if s.quotasTimer != nil {
		s.quotasTimer.Stop()
		s.quotasTimer = nil
	}
	if !s.quotasDirty || !s.quotasLoaded {
		return nil
	}
	return s.saveServiceQuotasLocked(s.quotasCache)
}

func (s *Store) closeServiceQuotas() {
	if s == nil {
		return
	}
	s.quotasMu.Lock()
	s.quotasClosed = true
	if s.quotasTimer != nil {
		s.quotasTimer.Stop()
		s.quotasTimer = nil
	}
	if s.quotasDirty && s.quotasLoaded {
		_ = s.saveServiceQuotasLocked(s.quotasCache)
	}
	s.quotasRPMWindow = nil
	s.quotasMu.Unlock()
}

func (s *Store) ListServiceQuotas(_ context.Context) ([]ServiceQuotaRule, error) {
	s.quotasMu.Lock()
	defer s.quotasMu.Unlock()
	list, err := s.loadServiceQuotasLocked(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return cloneServiceQuotaRules(list), nil
}

func (s *Store) UpsertServiceQuota(_ context.Context, in ServiceQuotaRule) (ServiceQuotaRule, error) {
	sid := strings.ToLower(strings.TrimSpace(in.ServiceID))
	if sid == "" || len(sid) > 48 {
		return ServiceQuotaRule{}, errors.New("serviceId must be 1..48 characters")
	}
	if in.MaxDailyUSD < 0 || in.MaxMonthlyUSD < 0 || in.MaxRequestsPerMin < 0 || in.DailyCreditBudget < 0 {
		return ServiceQuotaRule{}, errors.New("quota bounds must be non-negative")
	}
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	if cat != "ai_provider" && cat != "data_api" {
		cat = "data_api"
	}
	now := time.Now().UTC()
	s.quotasMu.Lock()
	defer s.quotasMu.Unlock()
	list, err := s.loadServiceQuotasLocked(now)
	if err != nil {
		return ServiceQuotaRule{}, err
	}
	found := false
	for i := range list {
		if list[i].ServiceID == sid {
			list[i].Category = cat
			if strings.TrimSpace(in.Label) != "" {
				list[i].Label = strings.TrimSpace(in.Label)
			}
			list[i].MaxDailyUSD = in.MaxDailyUSD
			list[i].MaxMonthlyUSD = in.MaxMonthlyUSD
			list[i].MaxRequestsPerMin = in.MaxRequestsPerMin
			list[i].DailyCreditBudget = in.DailyCreditBudget
			list[i].ReadOnly = in.ReadOnly
			list[i].FailoverService = strings.ToLower(strings.TrimSpace(in.FailoverService))
			list[i].FailClosed = in.FailClosed
			list[i].Paused = in.Paused
			list[i].EngineLimits = sanitizeEngineLimits(in.EngineLimits)
			list[i].PausedEngines = sanitizePausedEngines(in.PausedEngines)
			list[i].AllowedTasks = append([]string(nil), in.AllowedTasks...)
			list[i].UpdatedAt = now.Unix()
			refreshQuotaRollover(&list[i], now)
			found = true
			if err := s.saveServiceQuotasLocked(list); err != nil {
				return ServiceQuotaRule{}, err
			}
			return cloneServiceQuotaRule(list[i]), nil
		}
	}
	if !found {
		rule := ServiceQuotaRule{
			ServiceID:         sid,
			Category:          cat,
			Label:             nonEmpty(strings.TrimSpace(in.Label), sid),
			MaxDailyUSD:       in.MaxDailyUSD,
			MaxMonthlyUSD:     in.MaxMonthlyUSD,
			MaxRequestsPerMin: in.MaxRequestsPerMin,
			DailyCreditBudget: in.DailyCreditBudget,
			ReadOnly:          in.ReadOnly,
			FailoverService:   strings.ToLower(strings.TrimSpace(in.FailoverService)),
			FailClosed:        in.FailClosed,
			Paused:            in.Paused,
			EngineLimits:      sanitizeEngineLimits(in.EngineLimits),
			PausedEngines:     sanitizePausedEngines(in.PausedEngines),
			AllowedTasks:      append([]string(nil), in.AllowedTasks...),
			DayUTC:            now.Format("2006-01-02"),
			MonthUTC:          now.Format("2006-01"),
			UpdatedAt:         now.Unix(),
		}
		list = append(list, rule)
		s.quotasCache = list
		if err := s.saveServiceQuotasLocked(list); err != nil {
			return ServiceQuotaRule{}, err
		}
		return cloneServiceQuotaRule(rule), nil
	}
	return ServiceQuotaRule{}, errors.New("failed to save service quota")
}

// CheckServiceQuota evaluates whether an AI Provider or Data/RPC API call is permitted under its policy.
func (s *Store) CheckServiceQuota(ctx context.Context, serviceID string) (ServiceQuotaDecision, error) {
	return s.CheckServiceQuotaForSource(ctx, serviceID, "")
}

// CheckServiceQuotaForSource evaluates service-wide and per-engine caps/pauses for a given call source.
func (s *Store) CheckServiceQuotaForSource(_ context.Context, serviceID, source string) (ServiceQuotaDecision, error) {
	sid := strings.ToLower(strings.TrimSpace(serviceID))
	src := strings.ToLower(strings.TrimSpace(source))
	bucket := engineQuotaBucketForSource(src)
	now := time.Now().UTC()
	s.quotasMu.Lock()
	defer s.quotasMu.Unlock()
	return s.checkQuotaLocked(sid, src, bucket, now)
}

func (s *Store) checkQuotaLocked(sid, src, bucket string, now time.Time) (ServiceQuotaDecision, error) {
	list, err := s.loadServiceQuotasLocked(now)
	if err != nil {
		return ServiceQuotaDecision{FailClosed: true, Reason: "service quota unavailable"}, err
	}
	for i := range list {
		r := list[i]
		if r.ServiceID != sid {
			continue
		}
		if r.Paused {
			return ServiceQuotaDecision{Allowed: false, Reason: fmt.Sprintf("%s is paused by quota policy", r.Label), FailoverService: r.FailoverService, FailClosed: r.FailClosed}, nil
		}
		if bucket != "" {
			for _, pe := range r.PausedEngines {
				if pe == bucket || pe == src {
					return ServiceQuotaDecision{Allowed: false, Reason: fmt.Sprintf("%s %s engine is paused", r.Label, bucket), FailoverService: r.FailoverService, FailClosed: r.FailClosed}, nil
				}
			}
			if len(r.EngineLimits) > 0 {
				var capVal int64
				if v, ok := r.EngineLimits[bucket]; ok && v > 0 {
					capVal = v
				} else if src != "" {
					if v, ok := r.EngineLimits[src]; ok && v > 0 {
						capVal = v
					}
				}
				if capVal > 0 {
					var used int64
					if bucket == "wallets" {
						used = r.BySource["wallets"] + r.BySource["balance"]
					} else {
						used = r.BySource[bucket]
					}
					if used >= capVal {
						return ServiceQuotaDecision{Allowed: false, Reason: fmt.Sprintf("%s %s engine reached daily cap (%d / %d credits)", r.Label, bucket, used, capVal), FailoverService: r.FailoverService, FailClosed: r.FailClosed, Warning80Pct: true}, nil
					}
				}
			}
		}
		if r.MaxDailyUSD > 0 && r.SpentTodayUSD >= r.MaxDailyUSD {
			return ServiceQuotaDecision{Allowed: false, Reason: fmt.Sprintf("%s reached daily USD cap ($%.2f / $%.2f)", r.Label, r.SpentTodayUSD, r.MaxDailyUSD), FailoverService: r.FailoverService, FailClosed: r.FailClosed, Warning80Pct: true}, nil
		}
		if r.MaxMonthlyUSD > 0 && r.SpentMonthUSD >= r.MaxMonthlyUSD {
			return ServiceQuotaDecision{Allowed: false, Reason: fmt.Sprintf("%s reached monthly USD cap ($%.2f / $%.2f)", r.Label, r.SpentMonthUSD, r.MaxMonthlyUSD), FailoverService: r.FailoverService, FailClosed: r.FailClosed, Warning80Pct: true}, nil
		}
		if r.DailyCreditBudget > 0 && r.CreditsToday >= r.DailyCreditBudget {
			return ServiceQuotaDecision{Allowed: false, Reason: fmt.Sprintf("%s reached daily credit budget (%d / %d)", r.Label, r.CreditsToday, r.DailyCreditBudget), FailoverService: r.FailoverService, FailClosed: r.FailClosed, Warning80Pct: true}, nil
		}
		if r.MaxRequestsPerMin > 0 {
			recent := s.pruneServiceRPMLocked(sid, now.Unix())
			if len(recent) >= r.MaxRequestsPerMin {
				return ServiceQuotaDecision{
					Allowed:         false,
					Reason:          fmt.Sprintf("%s reached RPM limit (%d / %d req/min)", r.Label, len(recent), r.MaxRequestsPerMin),
					FailoverService: r.FailoverService,
					FailClosed:      r.FailClosed,
					Warning80Pct:    true,
				}, nil
			}
		}
		return ServiceQuotaDecision{Allowed: true, FailClosed: r.FailClosed, Warning80Pct: r.Warning80Pct}, nil
	}
	return ServiceQuotaDecision{Allowed: true}, nil
}

// RecordServiceUsage increments daily/monthly USD spend, request count, and API credit consumption.
func (s *Store) RecordServiceUsage(ctx context.Context, serviceID string, spentUSD float64, credits int64) (ServiceQuotaRule, error) {
	return s.RecordServiceUsageWithSourceAndHost(ctx, serviceID, "", "", spentUSD, credits)
}

// RecordServiceUsageWithSourceAndHost increments spend, request count, credits, hourly bucket, source, and sanitized RPC host attribution.
func (s *Store) RecordServiceUsageWithSourceAndHost(_ context.Context, serviceID, source, host string, spentUSD float64, credits int64) (ServiceQuotaRule, error) {
	sid := strings.ToLower(strings.TrimSpace(serviceID))
	src := strings.ToLower(strings.TrimSpace(source))
	cleanHost := sanitizeRPCHostLabel(host)
	now := time.Now().UTC()
	s.quotasMu.Lock()
	defer s.quotasMu.Unlock()
	return s.recordQuotaLocked(sid, src, cleanHost, spentUSD, credits, now)
}

func (s *Store) recordQuotaLocked(sid, src, cleanHost string, spentUSD float64, credits int64, now time.Time) (ServiceQuotaRule, error) {
	return s.recordUsageLocked(sid, src, cleanHost, spentUSD, credits, now, 1, 0)
}

func (s *Store) recordUsageLocked(sid, src, cleanHost string, spentUSD float64, credits int64, now time.Time, attempts, heliusCredits int64) (ServiceQuotaRule, error) {
	list, err := s.loadServiceQuotasLocked(now)
	if err != nil {
		return ServiceQuotaRule{}, err
	}
	for i := range list {
		if list[i].ServiceID == sid {
			refreshQuotaRollover(&list[i], now)
			if spentUSD > 0 {
				list[i].SpentTodayUSD += spentUSD
				list[i].SpentMonthUSD += spentUSD
			}
			list[i].RequestsToday += attempts
			if credits > 0 {
				list[i].CreditsToday += credits
				list[i].HourlyCredits[now.Hour()] += credits
				if src != "" {
					if list[i].BySource == nil {
						list[i].BySource = make(map[string]int64, 4)
					}
					list[i].BySource[src] += credits
				}
				if cleanHost != "" {
					if list[i].ByHost == nil {
						list[i].ByHost = make(map[string]int64, 4)
					}
					if heliusCredits > 0 {
						list[i].ByHost["helius-rpc.com"] += heliusCredits
					}
					if credits > heliusCredits {
						list[i].ByHost[cleanHost] += credits - heliusCredits
					}
				}
			}
			if s.quotasRPMWindow == nil {
				s.quotasRPMWindow = make(map[string][]int64, 4)
			}
			recent := s.pruneServiceRPMLocked(sid, now.Unix())
			for range attempts {
				recent = append(recent, now.Unix())
			}
			s.quotasRPMWindow[sid] = recent
			list[i].UpdatedAt = now.Unix()
			refreshQuotaRollover(&list[i], now)
			s.scheduleServiceQuotasFlushLocked()
			return cloneServiceQuotaRule(list[i]), nil
		}
	}
	return ServiceQuotaRule{}, fmt.Errorf("unknown service %q", sid)
}

func (h *HTTPHandler) handleServiceQuotasAPI(w http.ResponseWriter, r *http.Request, token string) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		list, err := h.store.ListServiceQuotas(ctx)
		if err != nil {
			writeError(w, 500, "service quotas unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"quotas": list, "count": len(list)})
	case http.MethodPut:
		var in ServiceQuotaRule
		if !h.decodeMutation(w, r, token, true, 16*1024, &in) {
			return
		}
		saved, err := h.store.UpsertServiceQuota(ctx, in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"quota": saved})
	default:
		writeError(w, 405, "method not allowed")
	}
}
