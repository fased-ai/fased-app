package providers

import (
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/permissions"
)

const streamOutputLimit = 4096

// One authenticated inference request. Admission runs after credential and route
// validation, before the provider transport. Never hold the book during I/O.
type paidAttempt struct {
	book       *QuotaBook
	provider   string
	model      CurrentModel
	next       http.RoundTripper
	finish     func(Result, bool)
	settleTask func(int64, bool) error
	denied     error
}

func (a *paidAttempt) RoundTrip(req *http.Request) (*http.Response, error) {
	if a.finish != nil || a.denied != nil {
		a.denied = errors.New("provider attempt already used")
	} else {
		_, bound := paidBound(a.model)
		a.settleTask, a.denied = permissions.ReservePaidAttempt(req.Context(), bound)
		if a.denied == nil {
			a.finish, a.denied = a.book.reservePaid(req.Context(), a.provider, a.model)
			if a.denied != nil && a.settleTask != nil {
				// The provider refused locally. No wire request was made.
				a.denied = errors.Join(a.denied, a.settleTask(0, true))
			}
		}
	}
	if a.denied != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, a.denied
	}
	return a.next.RoundTrip(req)
}

func verifiedUsage(id string, m CurrentModel, res Result) bool {
	return res.InputTokens > 0 && res.OutputTokens > 0 && res.CachedTokens >= 0 && res.CachedTokens <= res.InputTokens &&
		res.CostMicroUSD > 0 && res.InputTokens <= math.MaxInt64-res.OutputTokens &&
		(m.ContextTokens <= 0 || res.InputTokens <= m.ContextTokens && res.OutputTokens <= streamOutputLimit) &&
		res.ReportedModel != "" && (res.ReportedModel == m.ID || res.ReportedModel == ProviderRemoteModel(id, m.ID))
}

// Only an identified, consistently priced response can contribute a dollar
// amount to the caller. A display estimate cannot settle a reservation.
func (a *paidAttempt) charge(r Result) int64 {
	if strings.TrimSpace(r.ResponseID) == "" || a.model.Cached < 0 {
		return 0
	}
	_, bound := paidBound(a.model)
	if bound == 0 || r.InputTokens > a.model.ContextTokens || r.OutputTokens > streamOutputLimit {
		return 0
	}
	cost, known := a.model.estimate(a.provider, r.InputTokens, r.CachedTokens, r.OutputTokens)
	r.CostMicroUSD = cost
	if !known || cost > bound || !verifiedUsage(a.provider, a.model, r) {
		return 0
	}
	return cost
}

// The deferred call also closes an interrupted transport. Neither budget lock
// is held while settling the other. Losing a receipt never authorizes a retry.
func (a *paidAttempt) settle(res Result, ok bool) error {
	if a.finish == nil {
		return nil
	}
	finish := a.finish
	a.finish = nil
	// A clean EOF alone cannot link anonymous token counts to a response.
	// Keep the same reservation for missing identity as on a stream reset.
	ok = ok && strings.TrimSpace(res.ResponseID) != ""
	if a.settleTask == nil {
		finish(res, ok)
		return nil
	}
	confirmed := ok && verifiedUsage(a.provider, a.model, res)
	finish(res, confirmed)
	if !confirmed {
		return errors.Join(errors.New("task provider usage unconfirmed"), a.settleTask(0, false))
	}
	return a.settleTask(res.CostMicroUSD, true)
}

// Price a complete input window without cache discounts. All paid inference
// payloads cap output at 4096. Unknown tariffs cannot authorize a USD cap.
func paidBound(m CurrentModel) (int64, int64) {
	const output = streamOutputLimit
	input := m.ContextTokens
	if input <= 0 || input > math.MaxInt64-output {
		return 0, 0
	}
	credits := input + output
	rate := max(m.Input, m.CacheWrite, m.Cached)
	if m.Currency != "" && m.Currency != "USD" || m.Input <= 0 || m.Output <= 0 || m.Output > (math.MaxInt64-999999)/output || rate > (math.MaxInt64-999999-output*m.Output)/input {
		return credits, 0
	}
	return credits, (input*rate + output*m.Output + 999999) / 1_000_000
}

// Paid attempts use whole microdollars. Do the addition before converting
// back to the public USD field so releasing one bound cannot perturb another.
// Older, fractional usage from other callers must not be rounded away.
func adjustPaidUSD(usd float64, delta int64) float64 {
	units := math.Round(usd * 1e6)
	if units <= 1<<52 && units/1e6 == usd {
		return max(0, (units+float64(delta))/1e6)
	}
	return max(0, usd+float64(delta)/1e6)
}

func (s *QuotaBook) reservePaid(ctx context.Context, id string, m CurrentModel) (func(Result, bool), error) {
	if s == nil {
		return nil, errors.New("provider quota unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	rules, err := s.loadLocked(now)
	if err != nil {
		return nil, errors.New("provider quota unavailable")
	}
	i := slices.IndexFunc(rules, func(r ServiceQuotaRule) bool { return r.ServiceID == id })
	if i < 0 {
		return nil, errors.New("unknown provider quota")
	}
	before := rules[i]
	credits, micro := paidBound(m)
	if before.HeldRequestsMonth == math.MaxInt64 || micro > math.MaxInt64-before.HeldMonthMicroUSD ||
		before.SpentTodayUSD < 0 || before.SpentMonthUSD < 0 || before.RequestsToday < 0 || before.RequestsToday == math.MaxInt64 ||
		before.CreditsToday < 0 || credits > math.MaxInt64-before.CreditsToday || before.HourlyCredits[now.Hour()] < 0 || credits > math.MaxInt64-before.HourlyCredits[now.Hour()] {
		return nil, errors.New("invalid provider usage")
	}
	if d := s.decision(rules, id, "", "", now, max(1, credits)); !d.Allowed {
		return nil, errors.New("provider quota: " + d.Reason)
	}
	if (before.MaxDailyUSD > 0 || before.MaxMonthlyUSD > 0) && micro == 0 || before.DailyCreditBudget > 0 && credits == 0 {
		return nil, errors.New("provider quota requires verified pricing and token limits")
	}
	day, month := adjustPaidUSD(before.SpentTodayUSD, micro), adjustPaidUSD(before.SpentMonthUSD, micro)
	if micro > 0 && (day <= before.SpentTodayUSD || month <= before.SpentMonthUSD) {
		return nil, errors.New("provider quota cannot represent additional usage")
	}
	if before.MaxDailyUSD > 0 && day > before.MaxDailyUSD || before.MaxMonthlyUSD > 0 && month > before.MaxMonthlyUSD {
		return nil, errors.New("provider quota cannot cover maximum request cost")
	}
	// Stage a conservative charge. A failed write cannot consume the last slot.
	r := &rules[i]
	recent := append(s.recent(id, now.Unix()), now.Unix())
	if r.MaxRequestsPerMin > 0 {
		r.PaidWindowUTC = slices.Clone(recent)
	}
	r.RequestsToday++
	r.HeldRequestsMonth++
	if micro > 0 {
		r.PricedHoldsMonth++
	}
	r.HeldTodayMicroUSD += micro
	r.HeldMonthMicroUSD += micro
	r.CreditsToday += credits
	r.HourlyCredits[now.Hour()] += credits
	r.SpentTodayUSD, r.SpentMonthUSD = day, month
	r.UpdatedAt = now.Unix()
	refreshQuotaRollover(r, now)
	if err := s.saveLocked(rules); err != nil {
		*r = before
		return nil, errors.New("provider quota reservation could not be saved")
	}
	// Cancellation during the disk write is still a confirmed local refusal.
	if err := ctx.Err(); err != nil {
		*r = before
		if saveErr := s.saveLocked(rules); saveErr != nil {
			s.scheduleLocked()
		}
		return nil, err
	}
	if s.rpm == nil {
		s.rpm = make(map[string][]int64)
	}
	s.rpm[id] = recent
	s.pending++
	var once sync.Once
	return func(res Result, ok bool) {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.pending--
			// Unconfirmed usage retains the reservation, including on restart.
			if !ok || !verifiedUsage(id, m, res) {
				return
			}
			current := &s.rules[i] // Policy edits preserve order. Reload waits for pending attempts.
			delta := res.CostMicroUSD - micro
			change := res.InputTokens + res.OutputTokens - credits
			if current.MonthUTC != before.MonthUTC {
				return
			}
			// Apply only to the original billing windows, even after policy edits.
			if current.DayUTC == before.DayUTC {
				current.HeldTodayMicroUSD -= micro
				current.SpentTodayUSD = adjustPaidUSD(current.SpentTodayUSD, delta)
				current.CreditsToday += change
				current.HourlyCredits[now.Hour()] += change
			}
			current.HeldRequestsMonth--
			if micro > 0 {
				current.PricedHoldsMonth--
			}
			current.HeldMonthMicroUSD -= micro
			current.SpentMonthUSD = adjustPaidUSD(current.SpentMonthUSD, delta)
			refreshQuotaRollover(current, time.Now().UTC())
			// Persist before the task records its final charge. On failure the
			// original reservation stays on disk. Existing flush and admission
			// paths retry the aggregate without replaying the external request.
			if err := s.saveLocked(s.rules); err != nil {
				s.scheduleLocked()
			}
		})
	}, nil
}
