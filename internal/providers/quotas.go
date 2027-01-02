package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// QuotaBook owns a profile's metering, policy edits and pending disk write.
// The host owns its lifetime. No call into a provider runs under this lock.
type QuotaBook struct {
	mu                                sync.Mutex
	path                              string
	rules                             []ServiceQuotaRule
	rpm                               map[string][]int64
	dirty, closed                     bool
	timer                             *time.Timer
	delay                             time.Duration
	reservedCredits, reservedAttempts int64
	pending                           int
}

func NewQuotaBook(dir string, delay time.Duration) *QuotaBook {
	if delay <= 0 {
		delay = 5 * time.Second
	}
	return &QuotaBook{path: filepath.Join(dir, "service-quotas.json"), delay: delay}
}

// ServiceQuotaRule governs daily spend, credit budgets, RPM ceilings, and failover for AI Providers & Data/RPC APIs.
type ServiceQuotaRule struct {
	ServiceID         string           `json:"serviceId"`
	Category          string           `json:"category"` // ai_provider | data_api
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
	// Subsets of usage already counted above, never extra charges. A request
	// is held from admission until verified settlement or billing rollover.
	HeldRequestsMonth int64 `json:"heldRequestsMonth,omitempty"`
	// A positive aggregate cannot prove every outstanding request had a tariff.
	PricedHoldsMonth  int64 `json:"pricedHoldsMonth,omitempty"`
	HeldMonthMicroUSD int64 `json:"heldMonthMicroUsd,omitempty"`
	HeldTodayMicroUSD int64 `json:"heldTodayMicroUsd,omitempty"`
	// Persist the active paid request window with its reservation. Never
	// accept these timestamps from quota editors or expose them in API reads.
	PaidWindowUTC []int64 `json:"paidWindowUtc,omitempty"`
	DayUTC        string  `json:"dayUtc"`
	MonthUTC      string  `json:"monthUtc"`
	Warning80Pct  bool    `json:"warning80Pct"`
	UpdatedAt     int64   `json:"updatedAt"`
}

// ServiceQuotaDecision reports whether a provider/API call is permitted or should fail over.
type ServiceQuotaDecision struct {
	Allowed         bool   `json:"allowed"`
	Reason          string `json:"reason,omitempty"`
	FailoverService string `json:"failoverService,omitempty"`
	FailClosed      bool   `json:"failClosed,omitempty"`
	Warning80Pct    bool   `json:"warning80Pct"`
}

func cloneRule(r ServiceQuotaRule) ServiceQuotaRule {
	r.PaidWindowUTC = nil
	r.EngineLimits = maps.Clone(r.EngineLimits)
	r.PausedEngines = slices.Clone(r.PausedEngines)
	r.AllowedTasks = slices.Clone(r.AllowedTasks)
	r.BySource = maps.Clone(r.BySource)
	r.ByHost = maps.Clone(r.ByHost)
	return r
}

func cloneRules(in []ServiceQuotaRule) []ServiceQuotaRule {
	out := make([]ServiceQuotaRule, len(in))
	for i := range in {
		out[i] = cloneRule(in[i])
	}
	return out
}

func (s *QuotaBook) recent(sid string, nowUnix int64) []int64 {
	if s.rpm == nil {
		return nil
	}
	cutoff := nowUnix - 60
	ts := s.rpm[sid]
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
		delete(s.rpm, sid)
		return nil
	}
	s.rpm[sid] = keep
	return keep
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

func RPCHostLabel(raw string) string {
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

// ReserveSolana meters direct requests and bounds in-flight delegated
// requests. The caller supplies the observed usage once the RPC returns.
func (s *QuotaBook) ReserveSolana(source, host string, cost int64) (int64, int64, func(int64, int64, int64), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	list, err := s.loadLocked(now)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("mining quota unavailable: %w", err)
	}
	dec := s.decision(list, "helius", source, source, now, 1)
	if !dec.Allowed {
		return 0, 0, nil, errors.New("mining RPC quota: " + dec.Reason)
	}
	for _, r := range list {
		if r.ServiceID != "helius" {
			continue
		}
		available := int64(math.MaxInt64)
		if cap := r.EngineLimits[source]; cap > 0 {
			available = cap - r.BySource[source]
		}
		if r.DailyCreditBudget > 0 {
			available = min(available, r.DailyCreditBudget-r.CreditsToday)
		}
		available -= s.reservedCredits
		if available < max(1, cost) {
			return 0, 0, nil, errors.New("mining RPC quota: insufficient remaining credits")
		}
		var requests int64
		if r.MaxRequestsPerMin > 0 {
			remaining := int64(r.MaxRequestsPerMin-len(s.recent("helius", now.Unix()))) - s.reservedAttempts
			if remaining <= 0 {
				return 0, 0, nil, errors.New("mining RPC quota: no requests remaining this minute")
			}
			// Leave room for concurrent wallet work on a busy signer. Every
			// unused request is returned as soon as the socket call finishes.
			requests = min(remaining, 32)
			// Share the tail of a busy minute between concurrent signer calls.
			if remaining >= 8 && s.reservedAttempts == 0 {
				requests = min(requests, (remaining+1)/2)
			}
		}
		if cost < 0 {
			return 0, 0, nil, nil
		}
		if cost > 0 {
			_, err = s.recordUsageLocked("helius", source, RPCHostLabel(host), 0, cost, now, 1, 0)
			return 0, 0, nil, err
		}
		// Reserve a bounded window without holding the store mutex over IPC.
		// No artificial request ceiling on an uncapped installation.
		held := int64(0)
		if r.DailyCreditBudget > 0 || r.EngineLimits[source] > 0 {
			held = min(available, 256)
		}
		s.reservedCredits += held
		s.reservedAttempts += requests
		s.pending++
		var once sync.Once
		return held, requests, func(credits, attempts, helius int64) {
			once.Do(func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				s.reservedCredits -= held
				s.reservedAttempts -= requests
				s.pending--
				if credits > 0 {
					_, _ = s.recordUsageLocked("helius", source, "rpc", 0, credits, time.Now().UTC(), attempts, helius)
				}
			})
		}, nil
	}
	return 0, 0, nil, errors.New("missing Solana mining quota")
}

func DefaultServiceQuotas(now time.Time) []ServiceQuotaRule {
	// Preserve historical meter ordering and limits, including DeepSeek.
	priced := func(id, label string, daily, monthly float64) ServiceQuotaRule {
		return ServiceQuotaRule{ServiceID: id, Category: "ai_provider", Label: label, Unit: "usd", MaxDailyUSD: daily, MaxMonthlyUSD: monthly, MaxRequestsPerMin: 60, FailClosed: true}
	}
	rules := []ServiceQuotaRule{
		priced("openai", "OpenAI", 20, 250), priced("anthropic", "Anthropic", 20, 250),
		priced("google", "Google Gemini", 15, 200), priced("deepseek", "DeepSeek", 15, 200),
		priced("xai", "xAI (Grok)", 15, 200), priced("openrouter", "OpenRouter", 15, 200),
		{ServiceID: "helius", Category: "data_api", Label: "Solana RPC", Unit: "credits"},
		{ServiceID: "evm_rpc", Category: "data_api", Label: "EVM RPC", Unit: "requests", FreePublic: true},
		{ServiceID: "jupiter", Category: "data_api", Label: "Jupiter Swap & Tokens API", Unit: "requests", FreePublic: true},
		{ServiceID: "geckoterminal", Category: "data_api", Label: "GeckoTerminal Multi-Chain DEX OHLCV", Unit: "requests", FreePublic: true},
		{ServiceID: "dexscreener", Category: "data_api", Label: "DexScreener Solana Pools", Unit: "requests", FreePublic: true},
		{ServiceID: "cftc_cot", Category: "data_api", Label: "CFTC COT Positioning", Unit: "requests", FreePublic: true},
		{ServiceID: "us_treasury", Category: "data_api", Label: "U.S. Treasury Yield Curve", Unit: "requests", FreePublic: true},
		{ServiceID: "defillama", Category: "data_api", Label: "DeFiLlama Liquidity & DEX Flows", Unit: "requests", FreePublic: true},
		{ServiceID: "etf_flows", Category: "data_api", Label: "BTC & ETH Spot ETF Flows", Unit: "requests", FreePublic: true},
		{ServiceID: "btc_onchain", Category: "data_api", Label: "Bitcoin On-Chain (Mempool / Blockchain)", Unit: "requests", FreePublic: true},
		{ServiceID: "birdeye", Category: "data_api", Label: "Birdeye Solana OHLCV", Unit: "cu"},
		{ServiceID: "coingecko_pro", Category: "data_api", Label: "CoinGecko Pro On-Chain", Unit: "requests"},
		{ServiceID: "mobula", Category: "data_api", Label: "Mobula Solana Data", Unit: "requests"},
		{ServiceID: "rugcheck", Category: "data_api", Label: "RugCheck Solana Audit", Unit: "requests", FreePublic: true},
		{ServiceID: "goplus", Category: "data_api", Label: "GoPlus Token Security", Unit: "requests"},
		{ServiceID: "finnhub", Category: "data_api", Label: "Finnhub Macro & News", Unit: "requests"},
		{ServiceID: "tradingeconomics", Category: "data_api", Label: "TradingEconomics Calendar", Unit: "requests"},
		{ServiceID: "cryptopanic", Category: "data_api", Label: "CryptoPanic Feed", Unit: "requests"},
		{ServiceID: "marketaux", Category: "data_api", Label: "Marketaux Global News", Unit: "requests"},
		{ServiceID: "fmp", Category: "data_api", Label: "Financial Modeling Prep", Unit: "requests"},
		{ServiceID: "twelvedata", Category: "data_api", Label: "Twelve Data Markets", Unit: "requests"},
		{ServiceID: "massive", Category: "data_api", Label: "Massive (Polygon.io)", Unit: "requests"},
	}
	// Keep user-set daily caps separate from provider transport limits.
	for _, id := range []string{"hyperliquid", "lighter", "binance", "bybit", "okx", "kraken", "coinbase", "deribit", "alpaca", "yahoo", "fred", "sec_edgar", "forexfactory", "gateio", "bitstamp", "gemini_market"} {
		unit := "requests"
		if id == "hyperliquid" || id == "binance" {
			unit = "weight"
		}
		rules = append(rules, ServiceQuotaRule{ServiceID: id, Label: strings.ToUpper(id[:1]) + id[1:], Category: "data_api", Unit: unit, FreePublic: true})
	}
	for _, p := range definitions {
		if !slices.ContainsFunc(rules, func(r ServiceQuotaRule) bool { return r.ServiceID == p.ID }) {
			rules = append(rules, ServiceQuotaRule{ServiceID: p.ID, Label: p.Name, Category: "ai_provider", Unit: "credits", FailClosed: true})
		}
	}
	day, month := now.UTC().Format("2006-01-02"), now.UTC().Format("2006-01")
	for i := range rules {
		rules[i].DayUTC, rules[i].MonthUTC, rules[i].UpdatedAt = day, month, now.Unix()
	}
	return rules
}

func refreshQuotaRollover(r *ServiceQuotaRule, now time.Time) {
	refreshQuotaDay(r, now.UTC().Format(time.DateOnly))
}

func refreshQuotaDay(r *ServiceQuotaRule, day string) {
	month := day[:7]
	// A backwards clock must not grant a second budget for either window.
	if r.DayUTC < day {
		r.SpentTodayUSD = 0
		r.HeldTodayMicroUSD = 0
		r.RequestsToday = 0
		r.CreditsToday = 0
		r.HourlyCredits = [24]int64{}
		r.BySource = nil
		r.ByHost = nil
		r.DayUTC = day
	}
	if r.MonthUTC < month {
		r.SpentMonthUSD = 0
		r.HeldRequestsMonth, r.PricedHoldsMonth, r.HeldMonthMicroUSD = 0, 0, 0
		r.MonthUTC = month
	}
	r.Warning80Pct = (r.MaxDailyUSD > 0 && r.SpentTodayUSD >= r.MaxDailyUSD*0.80) ||
		(r.DailyCreditBudget > 0 && float64(r.CreditsToday) >= float64(r.DailyCreditBudget)*0.80)
}

// Validate the whole snapshot before any rollover, defaults or in-memory
// request windows can change. A damaged date must never erase a charge.
func decodeQuotaBook(raw []byte) ([]ServiceQuotaRule, map[string]bool, error) {
	var list []ServiceQuotaRule
	invalid := errors.New("invalid service quota policy")
	if !uniqueJSON(raw, len(raw), true, false) || json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return nil, nil, invalid
	}
	seen := make(map[string]bool, len(list))
	for i := range list {
		r := &list[i]
		id := r.ServiceID
		if id == "" || id != strings.ToLower(strings.TrimSpace(id)) || seen[id] ||
			r.MaxDailyUSD < 0 || r.MaxMonthlyUSD < 0 || r.DailyCreditBudget < 0 || r.MaxRequestsPerMin < 0 ||
			r.SpentTodayUSD < 0 || r.SpentMonthUSD < r.SpentTodayUSD || r.RequestsToday < 0 || r.CreditsToday < 0 {
			return nil, nil, invalid
		}
		if r.PricedHoldsMonth < 0 || r.PricedHoldsMonth > r.HeldRequestsMonth || r.PricedHoldsMonth > r.HeldMonthMicroUSD ||
			r.HeldTodayMicroUSD < 0 || r.HeldMonthMicroUSD < r.HeldTodayMicroUSD ||
			r.HeldRequestsMonth == 0 && r.HeldMonthMicroUSD != 0 ||
			float64(r.HeldTodayMicroUSD)/1e6 > r.SpentTodayUSD || float64(r.HeldMonthMicroUSD)/1e6 > r.SpentMonthUSD {
			return nil, nil, invalid
		}
		// Legacy files do not count priced requests. Only a single positive
		// hold unambiguously covers every outstanding request.
		if r.HeldRequestsMonth == 1 && r.HeldMonthMicroUSD > 0 {
			// A single reservation belongs entirely to its admission day.
			// Never normalize a split balance by rolling over the window.
			if r.HeldTodayMicroUSD != 0 && r.HeldTodayMicroUSD != r.HeldMonthMicroUSD {
				return nil, nil, invalid
			}
			r.PricedHoldsMonth = 1
		}
		// Even without a destination book, today's usage cannot consume
		// money reserved on earlier days. Check before any UTC rollover.
		if r.HeldMonthMicroUSD > r.HeldTodayMicroUSD {
			if _, earlier := nonHeldBalances(r); earlier.Sign() < 0 {
				return nil, nil, invalid
			}
		}
		seen[id] = true
		// A legacy policy with no observed usage may have no window yet.
		if r.HeldRequestsMonth != 0 || r.DayUTC != "" || r.MonthUTC != "" || r.SpentTodayUSD != 0 || r.SpentMonthUSD != 0 ||
			r.CreditsToday != 0 || r.RequestsToday != 0 || len(r.PaidWindowUTC) != 0 || len(r.BySource) != 0 || len(r.ByHost) != 0 || r.HourlyCredits != [24]int64{} {
			day, err := time.Parse(time.DateOnly, r.DayUTC)
			if err != nil || r.MonthUTC != r.DayUTC[:7] {
				return nil, nil, invalid
			}
			// On the first UTC day every hold in this billing month
			// must still count against today's cap, even on a fresh restore.
			if day.Day() == 1 && r.HeldMonthMicroUSD != r.HeldTodayMicroUSD {
				return nil, nil, invalid
			}
		}
		for _, counters := range []map[string]int64{r.EngineLimits, r.BySource, r.ByHost} {
			for _, n := range counters {
				if n < 0 {
					return nil, nil, invalid
				}
			}
		}
		for _, n := range r.HourlyCredits {
			if n < 0 {
				return nil, nil, invalid
			}
		}
		for _, at := range r.PaidWindowUTC {
			if at <= 0 {
				return nil, nil, invalid
			}
		}
	}
	return list, seen, nil
}

// ValidateQuotaSnapshot checks staged configuration without opening a live book.
func ValidateQuotaSnapshot(dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "service-quotas.json"))
	if err != nil {
		return err
	}
	_, _, err = decodeQuotaBook(raw)
	return err
}

func (s *QuotaBook) loadLocked(now time.Time) ([]ServiceQuotaRule, error) {
	if s.closed {
		return nil, errors.New("quota book closed")
	}
	day := now.UTC().Format(time.DateOnly)
	if s.rules != nil {
		for i := range s.rules {
			refreshQuotaDay(&s.rules[i], day)
		}
		return s.rules, nil
	}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.rules = DefaultServiceQuotas(now)
		return s.rules, nil
	}
	if err != nil {
		return nil, err
	}
	list, seen, err := decodeQuotaBook(raw)
	if err != nil {
		return nil, err
	}
	defs := DefaultServiceQuotas(now)
	defByID := make(map[string]ServiceQuotaRule, len(defs))
	for _, d := range defs {
		defByID[d.ServiceID] = d
	}
	for i := range list {
		refreshQuotaDay(&list[i], day)
		if recent := list[i].PaidWindowUTC; len(recent) > 0 {
			if s.rpm == nil {
				s.rpm = make(map[string][]int64)
			}
			id := list[i].ServiceID
			s.rpm[id] = slices.Clone(recent)
			list[i].PaidWindowUTC = slices.Clone(s.recent(id, now.Unix()))
		}
		if def, ok := defByID[list[i].ServiceID]; ok {
			list[i].Label = def.Label
			list[i].Unit = def.Unit
			list[i].FreePublic = def.FreePublic
		}
	}
	for _, def := range defs {
		if !seen[def.ServiceID] {
			list = append(list, def)
		}
	}
	s.rules = list

	return s.rules, nil
}

func (s *QuotaBook) saveLocked(list []ServiceQuotaRule) error {
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.dirty = false
	s.stopTimerLocked()
	return nil
}

func (s *QuotaBook) stopTimerLocked() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

func (s *QuotaBook) scheduleLocked() {
	s.dirty = true
	if s.timer == nil && !s.closed {
		var timer *time.Timer
		timer = time.AfterFunc(s.delay, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.timer != timer {
				return
			}
			s.timer = nil
			if err := s.flushLocked(); err != nil {
				s.scheduleLocked()
			}
		})
		s.timer = timer
	}
}

func (s *QuotaBook) flushLocked() error {
	if !s.dirty {
		return nil
	}
	return s.saveLocked(s.rules)
}

// FlushForBackup snapshots committed usage without discarding active rate
// limits. Paid requests are already charged before dispatch. Delegated RPC
// reservations exist only in memory until their usage is reported.
func (s *QuotaBook) FlushForBackup() error {
	if s == nil {
		return errors.New("quota book unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.reservedAttempts != 0 || s.reservedCredits != 0 {
		return errors.New("quota snapshot unavailable during shutdown or delegated settlement")
	}
	return s.flushLocked()
}

// Reload is a restore barrier. A failed flush must leave the working book
// intact, and an outstanding settlement must finish in its original profile.
func (s *QuotaBook) Reload() error { return s.finish(false) }
func (s *QuotaBook) Close() error  { return s.finish(true) }
func (s *QuotaBook) finish(closeBook bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !closeBook && s.closed {
		return errors.New("quota book closed")
	}
	if s.pending != 0 {
		return errors.New("quota settlement pending")
	}
	if closeBook {
		s.closed = true
		s.stopTimerLocked()
	}
	if err := s.flushLocked(); err != nil {
		return fmt.Errorf("save service quotas: %w", err)
	}
	s.rules = nil
	s.rpm = nil
	return nil
}

func (s *QuotaBook) ListServiceQuotas(_ context.Context) ([]ServiceQuotaRule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadLocked(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return cloneRules(list), nil
}

func (s *QuotaBook) UpsertServiceQuota(_ context.Context, in ServiceQuotaRule) (ServiceQuotaRule, error) {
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
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadLocked(now)
	if err != nil {
		return ServiceQuotaRule{}, err
	}
	// Stage one policy edit without changing the live limits or metered usage on write failure.
	i := slices.IndexFunc(list, func(r ServiceQuotaRule) bool { return r.ServiceID == sid })
	next := slices.Clone(list)
	if i < 0 {
		i = len(next)
		next = append(next, ServiceQuotaRule{ServiceID: sid, Label: sid})
	}
	r := &next[i]
	r.Category = cat
	if label := strings.TrimSpace(in.Label); label != "" {
		r.Label = label
	}
	r.MaxDailyUSD, r.MaxMonthlyUSD = in.MaxDailyUSD, in.MaxMonthlyUSD
	r.MaxRequestsPerMin, r.DailyCreditBudget = in.MaxRequestsPerMin, in.DailyCreditBudget
	r.ReadOnly, r.FailClosed, r.Paused = in.ReadOnly, in.FailClosed, in.Paused
	r.FailoverService = strings.ToLower(strings.TrimSpace(in.FailoverService))
	r.EngineLimits = sanitizeEngineLimits(in.EngineLimits)
	r.PausedEngines = sanitizePausedEngines(in.PausedEngines)
	r.AllowedTasks = slices.Clone(in.AllowedTasks)
	r.UpdatedAt = now.Unix()
	refreshQuotaRollover(r, now)
	if err := s.saveLocked(next); err != nil {
		return ServiceQuotaRule{}, err
	}
	s.rules = next
	return cloneRule(*r), nil
}

// CheckServiceQuota evaluates whether an AI Provider or Data/RPC API call is permitted under its policy.
func (s *QuotaBook) CheckServiceQuota(ctx context.Context, serviceID string) (ServiceQuotaDecision, error) {
	return s.CheckServiceQuotaForSource(ctx, serviceID, "")
}

// CheckServiceQuotaForSource evaluates service-wide and per-engine caps/pauses for a given call source.
func (s *QuotaBook) CheckServiceQuotaForSource(_ context.Context, serviceID, source string) (ServiceQuotaDecision, error) {
	sid := strings.ToLower(strings.TrimSpace(serviceID))
	src := strings.ToLower(strings.TrimSpace(source))
	bucket := engineQuotaBucketForSource(src)
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadLocked(now)
	if err != nil {
		return ServiceQuotaDecision{FailClosed: true, Reason: "service quota unavailable"}, err
	}
	return s.decision(list, sid, src, bucket, now, 1), nil
}

func (s *QuotaBook) decision(list []ServiceQuotaRule, sid, src, bucket string, now time.Time, cost int64) ServiceQuotaDecision {
	i := slices.IndexFunc(list, func(r ServiceQuotaRule) bool { return r.ServiceID == sid })
	if i < 0 {
		return ServiceQuotaDecision{Allowed: true}
	}
	r := &list[i]
	deny := func(warning bool, format string, args ...any) ServiceQuotaDecision {
		return ServiceQuotaDecision{Reason: fmt.Sprintf(format, args...), FailoverService: r.FailoverService, FailClosed: r.FailClosed, Warning80Pct: warning}
	}
	if day := now.UTC().Format(time.DateOnly); r.DayUTC != day || r.MonthUTC != day[:7] {
		return deny(true, "%s billing clock precedes the recorded window", r.Label)
	}
	if r.Paused {
		return deny(false, "%s is paused by quota policy", r.Label)
	}
	if bucket != "" {
		if slices.Contains(r.PausedEngines, bucket) || slices.Contains(r.PausedEngines, src) {
			return deny(false, "%s %s engine is paused", r.Label, bucket)
		}
		cap := r.EngineLimits[bucket]
		if cap <= 0 {
			cap = r.EngineLimits[src]
		}
		used := r.BySource[bucket]
		if bucket == "wallets" {
			used += r.BySource["balance"]
		}
		if cap > 0 && cap-used < cost {
			return deny(true, "%s %s engine reached daily cap (%d / %d credits)", r.Label, bucket, used, cap)
		}
	}
	if (r.MaxDailyUSD > 0 || r.MaxMonthlyUSD > 0) && r.PricedHoldsMonth < r.HeldRequestsMonth {
		return deny(true, "%s has unresolved usage without a verified cost bound", r.Label)
	}
	if r.MaxDailyUSD > 0 && r.SpentTodayUSD >= r.MaxDailyUSD {
		return deny(true, "%s reached daily USD cap ($%.2f / $%.2f)", r.Label, r.SpentTodayUSD, r.MaxDailyUSD)
	}
	if r.MaxMonthlyUSD > 0 && r.SpentMonthUSD >= r.MaxMonthlyUSD {
		return deny(true, "%s reached monthly USD cap ($%.2f / $%.2f)", r.Label, r.SpentMonthUSD, r.MaxMonthlyUSD)
	}
	if r.DailyCreditBudget > 0 && r.DailyCreditBudget-r.CreditsToday < cost {
		return deny(true, "%s reached daily credit budget (%d / %d)", r.Label, r.CreditsToday, r.DailyCreditBudget)
	}
	if r.MaxRequestsPerMin > 0 {
		if n := len(s.recent(sid, now.Unix())); n >= r.MaxRequestsPerMin {
			return deny(true, "%s reached RPM limit (%d / %d req/min)", r.Label, n, r.MaxRequestsPerMin)
		}
	}
	return ServiceQuotaDecision{Allowed: true, FailClosed: r.FailClosed, Warning80Pct: r.Warning80Pct}
}

// AdmitMarket checks and charges the complete attempt atomically before I/O.
// A failed response consumes the same request slot as a successful one.
func (s *QuotaBook) AdmitMarket(id, source, host string, cost int64) error {
	if s == nil || cost <= 0 {
		return errors.New("market quota unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	list, err := s.loadLocked(now)
	if err != nil {
		return fmt.Errorf("market quota unavailable: %w", err)
	}
	if d := s.decision(list, id, source, engineQuotaBucketForSource(source), now, cost); !d.Allowed {
		return errors.New(d.Reason)
	}
	_, err = s.recordUsageLocked(id, source, RPCHostLabel(host), 0, cost, now, 1, 0)
	return err
}

// RecordServiceUsage increments daily/monthly USD spend, request count, and API credit consumption.
func (s *QuotaBook) RecordServiceUsage(ctx context.Context, serviceID string, spentUSD float64, credits int64) (ServiceQuotaRule, error) {
	return s.RecordServiceUsageWithSourceAndHost(ctx, serviceID, "", "", spentUSD, credits)
}

// RecordServiceUsageWithSourceAndHost increments spend, request count, credits, hourly bucket, source, and sanitized RPC host attribution.
func (s *QuotaBook) RecordServiceUsageWithSourceAndHost(_ context.Context, serviceID, source, host string, spentUSD float64, credits int64) (ServiceQuotaRule, error) {
	sid := strings.ToLower(strings.TrimSpace(serviceID))
	src := strings.ToLower(strings.TrimSpace(source))
	cleanHost := RPCHostLabel(host)
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recordUsageLocked(sid, src, cleanHost, spentUSD, credits, now, 1, 0)
}

func (s *QuotaBook) recordUsageLocked(sid, src, cleanHost string, spentUSD float64, credits int64, now time.Time, attempts, heliusCredits int64) (ServiceQuotaRule, error) {
	list, err := s.loadLocked(now)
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
			if s.rpm == nil {
				s.rpm = make(map[string][]int64, 4)
			}
			recent := s.recent(sid, now.Unix())
			for range attempts {
				recent = append(recent, now.Unix())
			}
			s.rpm[sid] = recent
			list[i].UpdatedAt = now.Unix()
			refreshQuotaRollover(&list[i], now)
			s.scheduleLocked()
			return cloneRule(list[i]), nil
		}
	}
	return ServiceQuotaRule{}, fmt.Errorf("unknown service %q", sid)
}

// CheckQuotaRestore compares the destination and staged books at one UTC
// instant after active services have flushed. Never add two snapshots together
// or interpret a smaller counter as an authenticated refund.
func CheckQuotaRestore(dir, stage string, now time.Time) error {
	load := func(root string) ([]ServiceQuotaRule, error) {
		raw, err := os.ReadFile(filepath.Join(root, "service-quotas.json"))
		if err != nil {
			return nil, err
		}
		list, _, err := decodeQuotaBook(raw)
		return list, err
	}
	current, err := load(dir)
	if err != nil {
		return err
	}
	candidate, err := load(stage)
	if err != nil {
		return err
	}
	day := now.UTC().Format(time.DateOnly)
	byID := make(map[string]*ServiceQuotaRule, len(candidate))
	for i := range candidate {
		r := &candidate[i]
		refreshQuotaDay(r, day)
		byID[r.ServiceID] = r
	}
	for i := range current {
		old := &current[i]
		refreshQuotaDay(old, day)
		next := byID[old.ServiceID]
		if !preservesQuota(old, next, now.Unix()) {
			return errors.New("restored quota would lose usage or relax an active limit")
		}
	}
	return nil
}

func weakerLimit[T int | int64 | float64](old, next T) bool {
	return old > 0 && (next == 0 || next > old)
}

// Compare persisted decimal amounts during recovery. Binary subtraction
// can make an unchanged earlier balance appear smaller after a new charge.
func nonHeldUSD(total float64, held int64) *big.Rat {
	// decodeQuotaBook accepts only finite JSON numbers.
	amount, _ := new(big.Rat).SetString(strconv.FormatFloat(total, 'g', -1, 64))
	return amount.Sub(amount, big.NewRat(held, 1_000_000))
}

func nonHeldBalances(r *ServiceQuotaRule) (today, earlier *big.Rat) {
	today = nonHeldUSD(r.SpentTodayUSD, r.HeldTodayMicroUSD)
	month := nonHeldUSD(r.SpentMonthUSD, r.HeldMonthMicroUSD)
	return today, month.Sub(month, today)
}

func preservesQuota(old, next *ServiceQuotaRule, now int64) bool {
	if next == nil {
		next = &ServiceQuotaRule{}
	}
	// Equal aggregate spend cannot prove a missing reservation was settled.
	if old.HeldRequestsMonth > 0 && (old.MonthUTC != next.MonthUTC || next.PricedHoldsMonth < old.PricedHoldsMonth ||
		next.HeldRequestsMonth-next.PricedHoldsMonth < old.HeldRequestsMonth-old.PricedHoldsMonth ||
		next.HeldMonthMicroUSD < old.HeldMonthMicroUSD || next.HeldTodayMicroUSD < old.HeldTodayMicroUSD) {
		return false
	}
	// An unpriced attempt blocks either USD cap for the entire month.
	// Zero recorded spend and a new UTC day do not discharge that hold.
	if old.PricedHoldsMonth < old.HeldRequestsMonth &&
		(weakerLimit(old.MaxDailyUSD, next.MaxDailyUSD) || weakerLimit(old.MaxMonthlyUSD, next.MaxMonthlyUSD)) {
		return false
	}
	// A larger pending hold must not mask lost charges. Compare today's
	// and earlier days' balances separately within the active month.
	if old.SpentMonthUSD > 0 || old.SpentTodayUSD > 0 {
		today, earlier := nonHeldBalances(old)
		incomingToday, incomingEarlier := nonHeldBalances(next)
		if incomingToday.Cmp(today) < 0 || incomingEarlier.Cmp(earlier) < 0 ||
			next.HeldMonthMicroUSD-next.HeldTodayMicroUSD < old.HeldMonthMicroUSD-old.HeldTodayMicroUSD {
			return false
		}
	}
	if old.Paused && !next.Paused {
		return false
	}
	if old.SpentMonthUSD > 0 && (old.MonthUTC != next.MonthUTC || next.SpentMonthUSD < old.SpentMonthUSD || weakerLimit(old.MaxMonthlyUSD, next.MaxMonthlyUSD)) {
		return false
	}
	if old.SpentTodayUSD > 0 || old.CreditsToday > 0 || old.RequestsToday > 0 {
		if old.DayUTC != next.DayUTC || next.SpentTodayUSD < old.SpentTodayUSD || next.RequestsToday < old.RequestsToday || next.CreditsToday < old.CreditsToday ||
			weakerLimit(old.MaxDailyUSD, next.MaxDailyUSD) || weakerLimit(old.DailyCreditBudget, next.DailyCreditBudget) {
			return false
		}
		for src, n := range old.BySource {
			if next.BySource[src] < n || weakerLimit(old.EngineLimits[src], next.EngineLimits[src]) {
				return false
			}
		}
	}
	// Each still-active request needs a slot expiring no earlier. Compare
	// newest first, including requests just before midnight.
	slices.Sort(old.PaidWindowUTC)
	slices.Sort(next.PaidWindowUTC)
	for i, j := len(old.PaidWindowUTC)-1, len(next.PaidWindowUTC)-1; i >= 0 && old.PaidWindowUTC[i] > now-60; i, j = i-1, j-1 {
		if j < 0 || next.PaidWindowUTC[j] < old.PaidWindowUTC[i] || weakerLimit(old.MaxRequestsPerMin, next.MaxRequestsPerMin) {
			return false
		}
	}
	return true
}

// CheckPaperHolds inspects the stored window before any counter rollover.
// An unpriced request is still a hold even when its amount is zero.
func CheckPaperHolds(dir string) error {
	path := filepath.Join(dir, "service-quotas.json")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("invalid Paper quota snapshot")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	rules, _, err := decodeQuotaBook(raw)
	if err != nil {
		return err
	}
	for _, r := range rules {
		if r.HeldRequestsMonth != 0 || r.HeldTodayMicroUSD != 0 || r.HeldMonthMicroUSD != 0 {
			return errors.New("Paper handoff requires provider reconciliation")
		}
	}
	// A freshly provisioned quota file may still be in the page cache.
	// Persist the exact validated image before admitting the next executor.
	if err := f.Sync(); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err = parent.Sync(); err != nil {
		return err
	}
	held, err := f.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, held) || !os.SameFile(held, current) {
		return errors.New("Paper quota snapshot changed")
	}
	return nil
}
