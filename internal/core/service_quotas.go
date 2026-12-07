package core

import (
	"context"
	"encoding/json"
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

	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/netguard"
)

// ServiceQuotaRule governs daily spend, credit budgets, RPM ceilings, and failover for AI Providers & Data/RPC APIs.
type ServiceQuotaRule struct {
	ServiceID         string           `json:"serviceId"` // openai | anthropic | google | deepseek | xai | openrouter | helius | evm_rpc | jupiter | birdeye | telegram
	Category          string           `json:"category"`  // ai_provider | data_api
	Label             string           `json:"label"`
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

var (
	serviceQuotasMu  sync.Mutex
	serviceRPMWindow = map[string][]int64{}
)

func serviceRPMKey(dir, sid string) string {
	return dir + "\x00" + sid
}

func pruneServiceRPMLocked(key string, nowUnix int64) []int64 {
	cutoff := nowUnix - 60
	ts := serviceRPMWindow[key]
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
		delete(serviceRPMWindow, key)
		return nil
	}
	serviceRPMWindow[key] = keep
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
	if err == nil && !dec.Allowed && (dec.FailClosed || strings.Contains(strings.ToLower(dec.Reason), "engine")) {
		return errors.New("Solana RPC quota exceeded: " + dec.Reason)
	}
	return nil
}

func (s *Store) recordEVMRPCUsage(source string, credits int64) {
	if s == nil || credits <= 0 {
		return
	}
	if strings.TrimSpace(source) == "" {
		source = "evm"
	}
	_, _ = s.RecordServiceUsageWithSource(context.Background(), "evm_rpc", source, 0, credits)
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
		{ServiceID: "openai", Category: "ai_provider", Label: "OpenAI", MaxDailyUSD: 20, MaxMonthlyUSD: 250, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "anthropic", Category: "ai_provider", Label: "Anthropic", MaxDailyUSD: 20, MaxMonthlyUSD: 250, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "google", Category: "ai_provider", Label: "Google Gemini", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "openrouter", Category: "ai_provider", Label: "OpenRouter", MaxDailyUSD: 15, MaxMonthlyUSD: 200, MaxRequestsPerMin: 60, FailClosed: true, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "helius", Category: "data_api", Label: "Solana RPC", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "evm_rpc", Category: "data_api", Label: "EVM RPC", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "jupiter", Category: "data_api", Label: "Jupiter Swap & Tokens API", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "rocketx", Category: "data_api", Label: "RocketX PAL (Private Send)", DailyCreditBudget: 0, MaxRequestsPerMin: 0, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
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
	raw, err := os.ReadFile(s.serviceQuotasPath())
	if errors.Is(err, os.ErrNotExist) {
		return defaultServiceQuotas(now), nil
	}
	if err != nil {
		return nil, err
	}
	var list []ServiceQuotaRule
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
		return defaultServiceQuotas(now), nil
	}
	seen := make(map[string]bool, len(list))
	for i := range list {
		refreshQuotaRollover(&list[i], now)
		seen[list[i].ServiceID] = true
	}
	for _, def := range defaultServiceQuotas(now) {
		if !seen[def.ServiceID] {
			list = append(list, def)
		}
	}
	return list, nil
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
	return os.Rename(tmp, s.serviceQuotasPath())
}

func (s *Store) ListServiceQuotas(_ context.Context) ([]ServiceQuotaRule, error) {
	serviceQuotasMu.Lock()
	defer serviceQuotasMu.Unlock()
	return s.loadServiceQuotasLocked(time.Now().UTC())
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
	serviceQuotasMu.Lock()
	defer serviceQuotasMu.Unlock()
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
			list[i].AllowedTasks = in.AllowedTasks
			list[i].UpdatedAt = now.Unix()
			refreshQuotaRollover(&list[i], now)
			found = true
			if err := s.saveServiceQuotasLocked(list); err != nil {
				return ServiceQuotaRule{}, err
			}
			return list[i], nil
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
			AllowedTasks:      in.AllowedTasks,
			DayUTC:            now.Format("2006-01-02"),
			MonthUTC:          now.Format("2006-01"),
			UpdatedAt:         now.Unix(),
		}
		list = append(list, rule)
		if err := s.saveServiceQuotasLocked(list); err != nil {
			return ServiceQuotaRule{}, err
		}
		return rule, nil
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
	serviceQuotasMu.Lock()
	defer serviceQuotasMu.Unlock()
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
			recent := pruneServiceRPMLocked(serviceRPMKey(s.dir, sid), now.Unix())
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
	serviceQuotasMu.Lock()
	defer serviceQuotasMu.Unlock()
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
			list[i].RequestsToday++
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
					list[i].ByHost[cleanHost] += credits
				}
			}
			rpmKey := serviceRPMKey(s.dir, sid)
			recent := pruneServiceRPMLocked(rpmKey, now.Unix())
			serviceRPMWindow[rpmKey] = append(recent, now.Unix())
			list[i].UpdatedAt = now.Unix()
			refreshQuotaRollover(&list[i], now)
			_ = s.saveServiceQuotasLocked(list)
			return list[i], nil
		}
	}
	return ServiceQuotaRule{}, fmt.Errorf("unknown service %q", sid)
}

var heliusProjectIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{4,80}$`)

type heliusAdminStored struct {
	ProjectIDMasked string              `json:"projectIdMasked"`
	SealedProjectID *sealedPluginSecret `json:"sealedProjectId,omitempty"`
	SealedAPIKey    *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	UpdatedAt       int64               `json:"updatedAt"`
}

// HeliusUsageReport contains optional Helius Admin API billing usage metadata (never secrets).
type HeliusUsageReport struct {
	Configured              bool             `json:"configured"`
	ProjectIDMasked         string           `json:"projectIdMasked,omitempty"`
	CreditsRemaining        int64            `json:"creditsRemaining,omitempty"`
	CreditsUsed             int64            `json:"creditsUsed,omitempty"`
	PrepaidCreditsRemaining int64            `json:"prepaidCreditsRemaining,omitempty"`
	PrepaidCreditsUsed      int64            `json:"prepaidCreditsUsed,omitempty"`
	CreditsLimit            int64            `json:"creditsLimit,omitempty"`
	Plan                    string           `json:"plan,omitempty"`
	CycleStart              string           `json:"cycleStart,omitempty"`
	CycleEnd                string           `json:"cycleEnd,omitempty"`
	Breakdown               map[string]int64 `json:"breakdown,omitempty"`
	FetchedAt               int64            `json:"fetchedAt,omitempty"`
	Error                   string           `json:"error,omitempty"`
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

// SaveHeliusAdminCredentials stores encrypted Helius Project ID and API Key for billing usage lookups.
func (s *Store) SaveHeliusAdminCredentials(projectID, apiKey string) error {
	pid := strings.TrimSpace(projectID)
	key := strings.TrimSpace(apiKey)
	if pid == "" {
		if err := os.Remove(s.heliusAdminPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if !heliusProjectIDRe.MatchString(pid) {
		return errors.New("Helius project ID must be 4..80 alphanumeric/hyphen characters")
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
	rec := heliusAdminStored{
		ProjectIDMasked: maskProjectID(pid),
		SealedProjectID: sPID,
		SealedAPIKey:    sKey,
		UpdatedAt:       time.Now().UTC().Unix(),
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.heliusAdminPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.heliusAdminPath())
}

// FetchHeliusAdminUsage queries Helius Admin API (/v0/admin/projects/{id}/usage) if configured.
func (s *Store) FetchHeliusAdminUsage(ctx context.Context) HeliusUsageReport {
	raw, err := os.ReadFile(s.heliusAdminPath())
	if err != nil {
		return HeliusUsageReport{Configured: false}
	}
	var rec heliusAdminStored
	if json.Unmarshal(raw, &rec) != nil || rec.SealedProjectID == nil || rec.SealedAPIKey == nil {
		return HeliusUsageReport{Configured: false}
	}
	out := HeliusUsageReport{
		Configured:      true,
		ProjectIDMasked: rec.ProjectIDMasked,
		FetchedAt:       time.Now().UTC().Unix(),
	}
	if s.providerFixture {
		out.Plan = "fixture"
		out.CreditsLimit = 1_000_000
		out.CreditsUsed = 12_400
		out.CreditsRemaining = 987_600
		out.Breakdown = map[string]int64{"rpc": 5400, "das": 7000}
		return out
	}
	pid, err := s.unsealPluginValue("helius-admin", "projectId", rec.SealedProjectID)
	if err != nil || !heliusProjectIDRe.MatchString(pid) {
		out.Error = "Stored Helius credentials could not be unsealed"
		return out
	}
	key, err := s.unsealPluginValue("helius-admin", "apiKey", rec.SealedAPIKey)
	if err != nil || key == "" {
		out.Error = "Stored Helius API key could not be unsealed"
		return out
	}
	endpoint := "https://admin-api.helius.xyz/v0/admin/projects/" + pid + "/usage"
	client := netguard.NewSafeClient(8*time.Second, netguard.Options{})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		out.Error = "Could not create Helius usage request"
		return out
	}
	req.Header.Set("X-Api-Key", key)
	resp, err := client.Do(req)
	if err != nil {
		out.Error = "Helius Admin API request failed"
		return out
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		out.Error = fmt.Sprintf("Helius Admin API returned HTTP %d", resp.StatusCode)
		return out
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
		out.Error = "Invalid Helius usage response"
		return out
	}
	out.CreditsRemaining = parsed.CreditsRemaining
	out.CreditsUsed = parsed.CreditsUsed
	out.PrepaidCreditsRemaining = parsed.PrepaidCreditsRemaining
	out.PrepaidCreditsUsed = parsed.PrepaidCreditsUsed
	out.CreditsLimit = parsed.SubscriptionDetails.CreditsLimit
	out.Plan = parsed.SubscriptionDetails.Plan
	out.CycleStart = nonEmpty(parsed.CreditCycle.Start, parsed.SubscriptionDetails.BillingCycle.Start)
	out.CycleEnd = nonEmpty(parsed.CreditCycle.End, parsed.SubscriptionDetails.BillingCycle.End)
	out.Breakdown = parsed.Credits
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
