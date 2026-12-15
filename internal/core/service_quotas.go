package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/netguard"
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

var heliusAdminMu sync.Mutex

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
	case strings.Contains(low, "osint") || strings.Contains(low, "sleuth") || strings.Contains(low, "bubble"):
		return "osint"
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
	return []ServiceQuotaRule{
		{ServiceID: "openai", Category: "ai_provider", Label: "OpenAI", Unit: "usd", MaxDailyUSD: 20, MaxMonthlyUSD: 250, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "anthropic", Category: "ai_provider", Label: "Anthropic", Unit: "usd", MaxDailyUSD: 20, MaxMonthlyUSD: 250, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "google", Category: "ai_provider", Label: "Google Gemini", Unit: "usd", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "deepseek", Category: "ai_provider", Label: "DeepSeek", Unit: "usd", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "xai", Category: "ai_provider", Label: "xAI (Grok)", Unit: "usd", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "openrouter", Category: "ai_provider", Label: "OpenRouter", Unit: "usd", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "helius", Category: "data_api", Label: "Solana RPC", Unit: "credits", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "evm_rpc", Category: "data_api", Label: "EVM RPC", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "jupiter", Category: "data_api", Label: "Jupiter Swap & Tokens API", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "near_intents", Category: "data_api", Label: "NEAR Intents 1Click (Private Send & Bridge)", Unit: "requests", FreePublic: true, DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "rocketx", Category: "data_api", Label: "RocketX PAL (Legacy)", Unit: "requests", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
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
		s.quotasCache = defaultServiceQuotas(now)
		s.quotasLoaded = true
		return s.quotasCache, nil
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
		return ServiceQuotaDecision{Allowed: true}, nil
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
	return s.RecordServiceUsageWithSource(ctx, serviceID, "", spentUSD, credits)
}

// RecordServiceUsageWithSource increments spend, request count, credits, hourly bucket, and source attribution.
func (s *Store) RecordServiceUsageWithSource(ctx context.Context, serviceID, source string, spentUSD float64, credits int64) (ServiceQuotaRule, error) {
	return s.RecordServiceUsageWithSourceAndHost(ctx, serviceID, source, "", spentUSD, credits)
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

var heliusProjectIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{4,80}$`)

type heliusProjectStored struct {
	ID              string              `json:"id"`
	Label           string              `json:"label"`
	ProjectIDMasked string              `json:"projectIdMasked"`
	SealedProjectID *sealedPluginSecret `json:"sealedProjectId,omitempty"`
	SealedAPIKey    *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	LowCreditPct    int                 `json:"lowCreditPct,omitempty"`
	UpdatedAt       int64               `json:"updatedAt"`
}

type heliusStoreFile struct {
	Projects []heliusProjectStored `json:"projects,omitempty"`
	// Legacy single-project fields for seamless transparent read compatibility.
	ProjectIDMasked string              `json:"projectIdMasked,omitempty"`
	SealedProjectID *sealedPluginSecret `json:"sealedProjectId,omitempty"`
	SealedAPIKey    *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	UpdatedAt       int64               `json:"updatedAt,omitempty"`
}

// HeliusProjectUsageReport contains per-project Helius RPC cycle credits & remaining balance.
type HeliusProjectUsageReport struct {
	ID                      string           `json:"id"`
	Label                   string           `json:"label"`
	ProjectIDMasked         string           `json:"projectIdMasked,omitempty"`
	CreditsRemaining        int64            `json:"creditsRemaining"`
	CreditsUsed             int64            `json:"creditsUsed"`
	PrepaidCreditsRemaining int64            `json:"prepaidCreditsRemaining,omitempty"`
	PrepaidCreditsUsed      int64            `json:"prepaidCreditsUsed,omitempty"`
	CreditsLimit            int64            `json:"creditsLimit,omitempty"`
	PctRemaining            float64          `json:"pctRemaining,omitempty"`
	LowAlert                bool             `json:"lowAlert,omitempty"`
	LowCreditPct            int              `json:"lowCreditPct,omitempty"`
	Plan                    string           `json:"plan,omitempty"`
	CycleStart              string           `json:"cycleStart,omitempty"`
	CycleEnd                string           `json:"cycleEnd,omitempty"`
	Breakdown               map[string]int64 `json:"breakdown,omitempty"`
	FetchedAt               int64            `json:"fetchedAt,omitempty"`
	Error                   string           `json:"error,omitempty"`
}

// HeliusUsageReport contains optional Helius RPC billing & credits metadata (never secrets).
type HeliusUsageReport struct {
	Configured              bool                       `json:"configured"`
	ProjectIDMasked         string                     `json:"projectIdMasked,omitempty"`
	CreditsRemaining        int64                      `json:"creditsRemaining,omitempty"`
	CreditsUsed             int64                      `json:"creditsUsed,omitempty"`
	PrepaidCreditsRemaining int64                      `json:"prepaidCreditsRemaining,omitempty"`
	PrepaidCreditsUsed      int64                      `json:"prepaidCreditsUsed,omitempty"`
	CreditsLimit            int64                      `json:"creditsLimit,omitempty"`
	PctRemaining            float64                    `json:"pctRemaining,omitempty"`
	LowAlert                bool                       `json:"lowAlert,omitempty"`
	LowCreditPct            int                        `json:"lowCreditPct,omitempty"`
	Plan                    string                     `json:"plan,omitempty"`
	CycleStart              string                     `json:"cycleStart,omitempty"`
	CycleEnd                string                     `json:"cycleEnd,omitempty"`
	Breakdown               map[string]int64           `json:"breakdown,omitempty"`
	Projects                []HeliusProjectUsageReport `json:"projects,omitempty"`
	FetchedAt               int64                      `json:"fetchedAt,omitempty"`
	Error                   string                     `json:"error,omitempty"`
}

func (s *Store) heliusAdminPath() string {
	return filepath.Join(s.dir, "helius-admin.json")
}

func maskProjectID(pid string) string {
	if len(pid) <= 8 {
		return "****"
	}
	return pid[:4] + "…" + pid[len(pid)-4:]
}

func normalizeHeliusLowPct(pct int) int {
	if pct <= 0 {
		return 20
	}
	if pct > 90 {
		return 90
	}
	return pct
}

func computeHeliusPctRemaining(remaining, used, limit int64) float64 {
	denom := limit
	if denom <= 0 && (remaining > 0 || used > 0) {
		denom = remaining + used
	}
	if denom <= 0 {
		return 0
	}
	pct := (float64(remaining) / float64(denom)) * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return math.Round(pct*10) / 10
}

func (s *Store) loadHeliusProjectsLocked() []heliusProjectStored {
	raw, err := os.ReadFile(s.heliusAdminPath())
	if err != nil {
		return nil
	}
	var doc heliusStoreFile
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	if len(doc.Projects) > 0 {
		for i := range doc.Projects {
			if strings.TrimSpace(doc.Projects[i].Label) == "" {
				doc.Projects[i].Label = fmt.Sprintf("Project %d", i+1)
			}
			doc.Projects[i].LowCreditPct = normalizeHeliusLowPct(doc.Projects[i].LowCreditPct)
		}
		return doc.Projects
	}
	if doc.SealedProjectID != nil && doc.SealedAPIKey != nil {
		return []heliusProjectStored{{
			ID:              "proj-primary",
			Label:           "Primary Project",
			ProjectIDMasked: doc.ProjectIDMasked,
			SealedProjectID: doc.SealedProjectID,
			SealedAPIKey:    doc.SealedAPIKey,
			LowCreditPct:    20,
			UpdatedAt:       doc.UpdatedAt,
		}}
	}
	return nil
}

func (s *Store) saveHeliusProjectsLocked(projects []heliusProjectStored) error {
	if len(projects) == 0 {
		if err := os.Remove(s.heliusAdminPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.MarshalIndent(heliusStoreFile{Projects: projects}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.heliusAdminPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.heliusAdminPath())
}

// SaveHeliusAdminCredentials preserves backwards compatibility for single-project callers and clearing all projects.
func (s *Store) SaveHeliusAdminCredentials(projectID, apiKey string) error {
	if strings.TrimSpace(projectID) == "" {
		return s.ClearHeliusProjects()
	}
	return s.UpsertHeliusProject("", "", projectID, apiKey, 20)
}

// ClearHeliusProjects removes all saved Helius project credentials.
func (s *Store) ClearHeliusProjects() error {
	heliusAdminMu.Lock()
	defer heliusAdminMu.Unlock()
	return s.saveHeliusProjectsLocked(nil)
}

// DeleteHeliusProject removes one saved Helius project by ID.
func (s *Store) DeleteHeliusProject(id string) error {
	target := strings.TrimSpace(id)
	if target == "" {
		return errors.New("project entry id required")
	}
	heliusAdminMu.Lock()
	defer heliusAdminMu.Unlock()
	projects := s.loadHeliusProjectsLocked()
	filtered := make([]heliusProjectStored, 0, len(projects))
	for _, p := range projects {
		if p.ID != target {
			filtered = append(filtered, p)
		}
	}
	return s.saveHeliusProjectsLocked(filtered)
}

// UpsertHeliusProject encrypts and stores a Helius Project ID + regular Helius API key for credit monitoring.
func (s *Store) UpsertHeliusProject(id, label, projectID, apiKey string, lowCreditPct int) error {
	pid := strings.TrimSpace(projectID)
	key := strings.TrimSpace(apiKey)
	if !heliusProjectIDRe.MatchString(pid) {
		return errors.New("Helius Project ID must be 4..80 alphanumeric/hyphen characters")
	}
	if len(key) < 8 || len(key) > 256 {
		return errors.New("Helius API key must be 8..256 characters")
	}
	sPID, err := s.sealPluginValue("helius-admin", "projectId", pid)
	if err != nil {
		return err
	}
	sKey, err := s.sealPluginValue("helius-admin", "apiKey", key)
	if err != nil {
		return err
	}
	heliusAdminMu.Lock()
	defer heliusAdminMu.Unlock()
	projects := s.loadHeliusProjectsLocked()
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		prefix := pid
		if len(prefix) > 10 {
			prefix = prefix[:10]
		}
		cleanID = "proj-" + prefix
	}
	cleanLabel := strings.TrimSpace(label)
	if cleanLabel == "" {
		cleanLabel = fmt.Sprintf("Project %d (%s)", len(projects)+1, maskProjectID(pid))
	}
	rec := heliusProjectStored{
		ID:              cleanID,
		Label:           cleanLabel,
		ProjectIDMasked: maskProjectID(pid),
		SealedProjectID: sPID,
		SealedAPIKey:    sKey,
		LowCreditPct:    normalizeHeliusLowPct(lowCreditPct),
		UpdatedAt:       time.Now().UTC().Unix(),
	}
	replaced := false
	for i := range projects {
		samePID := false
		if existingPID, uErr := s.unsealPluginValue("helius-admin", "projectId", projects[i].SealedProjectID); uErr == nil && existingPID == pid {
			samePID = true
		}
		if projects[i].ID == cleanID || samePID {
			rec.ID = projects[i].ID
			projects[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		projects = append(projects, rec)
	}
	return s.saveHeliusProjectsLocked(projects)
}

func (s *Store) fetchOneHeliusProjectUsage(ctx context.Context, client *http.Client, rec heliusProjectStored) HeliusProjectUsageReport {
	now := time.Now().UTC().Unix()
	lowPct := normalizeHeliusLowPct(rec.LowCreditPct)
	rep := HeliusProjectUsageReport{
		ID:              rec.ID,
		Label:           rec.Label,
		ProjectIDMasked: rec.ProjectIDMasked,
		LowCreditPct:    lowPct,
		FetchedAt:       now,
	}
	if s.providerFixture {
		rep.Plan = "Developer"
		rep.CreditsLimit = 1_000_000
		if strings.Contains(strings.ToLower(rec.Label), "low") {
			rep.CreditsUsed = 920_000
			rep.CreditsRemaining = 80_000
		} else {
			rep.CreditsUsed = 12_400
			rep.CreditsRemaining = 987_600
		}
		rep.PctRemaining = computeHeliusPctRemaining(rep.CreditsRemaining, rep.CreditsUsed, rep.CreditsLimit)
		rep.LowAlert = rep.CreditsLimit > 0 && rep.PctRemaining <= float64(lowPct)
		rep.Breakdown = map[string]int64{"rpc": rep.CreditsUsed}
		return rep
	}
	pid, err := s.unsealPluginValue("helius-admin", "projectId", rec.SealedProjectID)
	if err != nil || !heliusProjectIDRe.MatchString(pid) {
		rep.Error = "Stored Helius Project ID could not be unsealed"
		return rep
	}
	key, err := s.unsealPluginValue("helius-admin", "apiKey", rec.SealedAPIKey)
	if err != nil || key == "" {
		rep.Error = "Stored Helius API key could not be unsealed"
		return rep
	}
	endpoint := "https://admin-api.helius.xyz/v0/admin/projects/" + url.PathEscape(pid) + "/usage"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		rep.Error = "Could not create Helius usage request"
		return rep
	}
	req.Header.Set("X-Api-Key", key)
	resp, err := client.Do(req)
	if err != nil {
		rep.Error = "Helius RPC usage API request failed"
		return rep
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			rep.Error = fmt.Sprintf("Helius usage API rejected HTTP %d — check that Project ID matches API key", resp.StatusCode)
		} else {
			rep.Error = fmt.Sprintf("Helius usage API returned HTTP %d", resp.StatusCode)
		}
		return rep
	}
	var parsed struct {
		CreditsRemaining        int64            `json:"creditsRemaining"`
		CreditsUsed             int64            `json:"creditsUsed"`
		PrepaidCreditsRemaining int64            `json:"prepaidCreditsRemaining"`
		PrepaidCreditsUsed      int64            `json:"prepaidCreditsUsed"`
		Credits                 map[string]int64 `json:"credits"`
		CreditCycle             struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"creditCycle"`
		SubscriptionDetails struct {
			CreditsLimit int64  `json:"creditsLimit"`
			Plan         string `json:"plan"`
			BillingCycle struct {
				Start string `json:"start"`
				End   string `json:"end"`
			} `json:"billingCycle"`
		} `json:"subscriptionDetails"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		rep.Error = "Invalid Helius usage response"
		return rep
	}
	rep.CreditsRemaining = parsed.CreditsRemaining
	rep.CreditsUsed = parsed.CreditsUsed
	rep.PrepaidCreditsRemaining = parsed.PrepaidCreditsRemaining
	rep.PrepaidCreditsUsed = parsed.PrepaidCreditsUsed
	rep.CreditsLimit = parsed.SubscriptionDetails.CreditsLimit
	rep.Plan = parsed.SubscriptionDetails.Plan
	rep.CycleStart = nonEmpty(parsed.CreditCycle.Start, parsed.SubscriptionDetails.BillingCycle.Start)
	rep.CycleEnd = nonEmpty(parsed.CreditCycle.End, parsed.SubscriptionDetails.BillingCycle.End)
	rep.Breakdown = parsed.Credits
	rep.PctRemaining = computeHeliusPctRemaining(rep.CreditsRemaining, rep.CreditsUsed, rep.CreditsLimit)
	rep.LowAlert = (rep.CreditsLimit > 0 || rep.CreditsUsed > 0) && rep.PctRemaining <= float64(lowPct)
	return rep
}

// FetchHeliusAdminUsage queries Helius RPC usage across all connected Helius projects and emits low-credit notifications.
func (s *Store) FetchHeliusAdminUsage(ctx context.Context) HeliusUsageReport {
	heliusAdminMu.Lock()
	projects := append([]heliusProjectStored(nil), s.loadHeliusProjectsLocked()...)
	heliusAdminMu.Unlock()
	if len(projects) == 0 {
		return HeliusUsageReport{Configured: false}
	}
	client := s.sharedPublicHTTPClient(8*time.Second, netguard.RefuseRedirects)
	reports := make([]HeliusProjectUsageReport, len(projects))
	var wg sync.WaitGroup
	for i, p := range projects {
		wg.Add(1)
		go func(idx int, rec heliusProjectStored) {
			defer wg.Done()
			reports[idx] = s.fetchOneHeliusProjectUsage(ctx, client, rec)
		}(i, p)
	}
	wg.Wait()

	out := HeliusUsageReport{
		Configured:      true,
		ProjectIDMasked: reports[0].ProjectIDMasked,
		Plan:            reports[0].Plan,
		CycleStart:      reports[0].CycleStart,
		CycleEnd:        reports[0].CycleEnd,
		Breakdown:       reports[0].Breakdown,
		LowCreditPct:    reports[0].LowCreditPct,
		Projects:        reports,
		FetchedAt:       time.Now().UTC().Unix(),
		Error:           reports[0].Error,
	}
	dayUTC := time.Now().UTC().Format("2006-01-02")
	for _, r := range reports {
		out.CreditsRemaining += r.CreditsRemaining
		out.CreditsUsed += r.CreditsUsed
		out.PrepaidCreditsRemaining += r.PrepaidCreditsRemaining
		out.PrepaidCreditsUsed += r.PrepaidCreditsUsed
		out.CreditsLimit += r.CreditsLimit
		if r.LowAlert {
			out.LowAlert = true
			if !s.providerFixture {
				if autoSvc, aErr := s.automationService(); aErr == nil && autoSvc != nil {
					_, _ = autoSvc.RecordNotification(ctx, automation.Notification{
						Source:      automation.SourceWallets,
						Category:    "rpc",
						EventKey:    "helius_low_credits",
						Kind:        "system",
						Severity:    automation.SeverityWarn,
						Tone:        "warn",
						Title:       fmt.Sprintf("Helius RPC credits low · %s", r.Label),
						Body:        fmt.Sprintf("%d credits remaining (%.1f%% left)", r.CreditsRemaining, r.PctRemaining),
						ActionRoute: "wallets/usage",
						ActionLabel: "View Usage",
						DedupeKey:   fmt.Sprintf("helius-low:%s:%s", r.ID, dayUTC),
					})
				}
			}
		}
	}
	out.PctRemaining = computeHeliusPctRemaining(out.CreditsRemaining, out.CreditsUsed, out.CreditsLimit)
	return out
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
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in ServiceQuotaRule
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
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
