package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/httpapi"
)

// ServiceQuotaRule governs daily spend, credit budgets, RPM ceilings, and failover for AI Providers & Data/RPC APIs.
type ServiceQuotaRule struct {
	ServiceID         string   `json:"serviceId"` // openai | anthropic | google | deepseek | xai | openrouter | helius | jupiter | birdeye | telegram
	Category          string   `json:"category"`  // ai_provider | data_api
	Label             string   `json:"label"`
	MaxDailyUSD       float64  `json:"maxDailyUsd,omitempty"`
	MaxMonthlyUSD     float64  `json:"maxMonthlyUsd,omitempty"`
	MaxRequestsPerMin int      `json:"maxRequestsPerMin,omitempty"`
	DailyCreditBudget int64    `json:"dailyCreditBudget,omitempty"`
	ReadOnly          bool     `json:"readOnly,omitempty"`
	FailoverService   string   `json:"failoverService,omitempty"`
	FailClosed        bool     `json:"failClosed"`
	Paused            bool     `json:"paused"`
	AllowedTasks      []string `json:"allowedTasks,omitempty"`
	SpentTodayUSD     float64  `json:"spentTodayUsd"`
	SpentMonthUSD     float64  `json:"spentMonthUsd"`
	RequestsToday     int64    `json:"requestsToday"`
	CreditsToday      int64    `json:"creditsToday"`
	DayUTC            string   `json:"dayUtc"`
	MonthUTC          string   `json:"monthUtc"`
	Warning80Pct      bool     `json:"warning80Pct"`
	UpdatedAt         int64    `json:"updatedAt"`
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

// recordSolanaRPCUsage records real upstream Solana/Helius RPC calls into ServiceQuotas ("helius")
// whenever the sanitized host targets Helius (or any Solana RPC when explicitly metered).
func (s *Store) recordSolanaRPCUsage(host, _ string, credits int64) {
	if s == nil || credits <= 0 {
		return
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if !strings.Contains(h, "helius") {
		return
	}
	_, _ = s.RecordServiceUsage(context.Background(), "helius", 0, credits)
}

func (s *Store) checkSolanaRPCQuota(host, _ string) error {
	if s == nil {
		return nil
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if !strings.Contains(h, "helius") {
		return nil
	}
	dec, err := s.CheckServiceQuota(context.Background(), "helius")
	if err == nil && !dec.Allowed && dec.FailClosed {
		return errors.New("Helius RPC quota exceeded: " + dec.Reason)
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
		{ServiceID: "helius", Category: "data_api", Label: "Helius Solana RPC & DAS", DailyCreditBudget: 250_000, MaxRequestsPerMin: 120, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
		{ServiceID: "jupiter", Category: "data_api", Label: "Jupiter Swap & Tokens API", DailyCreditBudget: 100_000, MaxRequestsPerMin: 120, FailClosed: false, DayUTC: day, MonthUTC: month, UpdatedAt: ts},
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
	for i := range list {
		refreshQuotaRollover(&list[i], now)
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
func (s *Store) CheckServiceQuota(_ context.Context, serviceID string) (ServiceQuotaDecision, error) {
	sid := strings.ToLower(strings.TrimSpace(serviceID))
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
func (s *Store) RecordServiceUsage(_ context.Context, serviceID string, spentUSD float64, credits int64) (ServiceQuotaRule, error) {
	sid := strings.ToLower(strings.TrimSpace(serviceID))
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
