package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQuotaBookSettlementAndFailedClose(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b := NewQuotaBook(dir, time.Hour)
	_, err := b.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "helius", DailyCreditBudget: 900})
	if err != nil {
		t.Fatal(err)
	}
	held, _, settle, err := b.ReserveSolana("trade", "rpc", 0)
	if err != nil || held != 256 || settle == nil {
		t.Fatalf("reservation %d: %v", held, err)
	}
	if b.Reload() == nil || b.Close() == nil {
		t.Fatal("lost in-flight usage")
	}
	settle(17, 2, 12)
	settle(17, 2, 12)
	tmp := b.path + ".tmp"
	if err := os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	if b.Reload() == nil {
		t.Fatal("reload discarded unsaved usage")
	}
	check := func(book *QuotaBook) {
		t.Helper()
		list, err := book.ListServiceQuotas(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range list {
			if r.ServiceID == "helius" && r.CreditsToday == 17 && r.RequestsToday == 2 && r.DailyCreditBudget == 900 && r.ByHost["helius-rpc.com"] == 12 && r.ByHost["rpc"] == 5 {
				return
			}
		}
		t.Fatal("quota or settlement drift")
	}
	check(b)
	if b.Close() == nil || b.timer != nil {
		t.Fatal("failed close left a background writer")
	}
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if b.Reload() == nil {
		t.Fatal("closed quota book reopened")
	}
	if _, err := b.RecordServiceUsage(ctx, "helius", 0, 5); err == nil {
		t.Fatal("closed quota book accepted late usage")
	}
	check(NewQuotaBook(dir, time.Hour))
}

func TestMarketQuotaAtomic(t *testing.T) {
	dir := t.TempDir()
	b := NewQuotaBook(dir, time.Hour)
	if _, err := b.UpsertServiceQuota(t.Context(), ServiceQuotaRule{ServiceID: "hyperliquid", DailyCreditBudget: 55, EngineLimits: map[string]int64{"ohlcv": 54}}); err != nil {
		t.Fatal(err)
	}
	admit := func(src string, n int64) error {
		return b.AdmitMarket("hyperliquid", src, "api.hyperliquid-testnet.xyz", n)
	}
	results := make(chan error, 16)
	for range cap(results) {
		go func() { results <- admit("ohlcv", 28) }()
	}
	successes := 0
	for range cap(results) {
		if <-results == nil {
			successes++
		}
	}
	if successes != 1 || admit("ohlcv", 27) == nil || admit("market", 27) != nil || admit("market", 1) == nil {
		t.Fatalf("bad admission, %d concurrent successes", successes)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if admit("market", 1) == nil {
		t.Fatal("closed quota book admitted request")
	}
	b = NewQuotaBook(dir, time.Hour)
	defer b.Close()
	rules, err := b.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.ServiceID == "hyperliquid" && r.RequestsToday == 2 && r.CreditsToday == 55 && r.BySource["ohlcv"] == 28 {
			return
		}
	}
	t.Fatal("weighted usage did not persist")
}

func TestPaidReservation(t *testing.T) {
	ctx := t.Context()
	b := NewQuotaBook(t.TempDir(), time.Hour)
	defer b.Close()
	m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	rule := ServiceQuotaRule{ServiceID: "openai", Category: "ai_provider", MaxMonthlyUSD: 0.01, DailyCreditBudget: 10000}
	set := func() {
		t.Helper()
		if _, err := b.UpsertServiceQuota(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	set()
	reserve := func() (func(Result, bool), error) { return b.reservePaid(t.Context(), rule.ServiceID, m) }
	if _, err := b.reservePaid(t.Context(), rule.ServiceID, CurrentModel{}); err == nil {
		t.Fatal("allowed unpriced model")
	}
	if err := os.Mkdir(b.path+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := reserve(); err == nil {
		t.Fatal("allowed request without persisted reservation")
	}
	if err := os.Remove(b.path + ".tmp"); err != nil {
		t.Fatal(err)
	}
	calls := make(chan func(Result, bool), 8)
	for range cap(calls) {
		go func() { f, _ := reserve(); calls <- f }()
	}
	var finish func(Result, bool)
	for range cap(calls) {
		if f := <-calls; f != nil {
			if finish != nil {
				t.Fatal("overbooked final credits")
			}
			finish = f
		}
	}
	if finish == nil || b.Reload() == nil {
		t.Fatal("missing reservation or restored over pending usage")
	}
	rule.Paused = true
	set()
	finish(Result{ReportedModel: m.ID, InputTokens: 12, OutputTokens: 3, CostMicroUSD: 15}, true)
	finish(Result{}, false)
	if err := b.Reload(); err != nil {
		t.Fatal(err)
	}
	list, err := b.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		if r.ServiceID != rule.ServiceID {
			continue
		}
		if !r.Paused || r.RequestsToday != 1 || r.CreditsToday != 15 || r.SpentTodayUSD < 0.00001499 || r.SpentMonthUSD > 0.00001501 || r.SpentMonthUSD != r.SpentTodayUSD {
			t.Fatalf("reservation drift %+v", r)
		}
	}
	rule.DailyCreditBudget = 0
	rule.MaxMonthlyUSD = 1
	set()
	if _, err := reserve(); err == nil {
		t.Fatal("retry while paused")
	}
	rule.Paused = false
	rule.MaxMonthlyUSD = 0.01
	set()
	if _, err := reserve(); err == nil {
		t.Fatal("monthly limit ignored")
	}
	rule.MaxMonthlyUSD = 1
	set()
	f, err := reserve()
	if err != nil {
		t.Fatal(err)
	}
	f(Result{}, false)
	if err := b.Reload(); err != nil {
		t.Fatal(err)
	}
	rule.MaxMonthlyUSD = 0.02
	set()
	if _, err := reserve(); err == nil {
		t.Fatal("lost uncertain charge after restart")
	}
}

func TestPaidReservationModelChange(t *testing.T) {
	b := NewQuotaBook(t.TempDir(), time.Hour)
	defer b.Close()
	const id = "openai"
	m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	finish, err := b.reservePaid(t.Context(), id, m)
	if err != nil {
		t.Fatal(err)
	}
	finish(Result{InputTokens: 7, OutputTokens: 3, CostMicroUSD: 10, ReportedModel: "different"}, true)
	rules, err := b.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.ServiceID == id && r.CreditsToday == 10000 && r.SpentTodayUSD == 0.01 && r.SpentMonthUSD == 0.01 {
			return
		}
	}
	t.Fatal("unexpected refund for a different model")
}

func TestPaidQuotaRecovery(t *testing.T) {
	const id = "openai"
	m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	for _, tc := range []string{"clock reversal", "missing model", "cold RPM", "negative spend"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			b := NewQuotaBook(dir, time.Hour)
			defer b.Close()
			rule := ServiceQuotaRule{ServiceID: id, Category: "ai_provider", MaxDailyUSD: 0.015, MaxMonthlyUSD: 0.015}
			if tc == "cold RPM" {
				rule.MaxRequestsPerMin = 1
				rule.MaxDailyUSD = 1
				rule.MaxMonthlyUSD = 1
			}
			if _, err := b.UpsertServiceQuota(t.Context(), rule); err != nil {
				t.Fatal(err)
			}
			var live *ServiceQuotaRule
			for i := range b.rules {
				if b.rules[i].ServiceID == id {
					live = &b.rules[i]
				}
			}
			if tc == "negative spend" {
				live.SpentTodayUSD = -1
				live.SpentMonthUSD = -1
				if err := b.saveLocked(b.rules); err != nil {
					t.Fatal(err)
				}
			} else {
				finish, err := b.reservePaid(t.Context(), id, m)
				if err != nil {
					t.Fatal(err)
				}
				finish(Result{InputTokens: 1, OutputTokens: 1, CostMicroUSD: 2}, tc == "missing model")
				if tc == "clock reversal" {
					// Read across a month boundary, then return to the original UTC window.
					if _, err := b.loadLocked(time.Now().UTC().AddDate(0, 0, -35)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc != "negative spend" {
				// Policy edits cannot supply or read internal request timestamps.
				rule.PaidWindowUTC = []int64{1}
				saved, err := b.UpsertServiceQuota(t.Context(), rule)
				if err != nil || len(saved.PaidWindowUTC) != 0 {
					t.Fatalf("quota edit leaked timing %v", err)
				}
			}
			reopened := NewQuotaBook(dir, time.Hour)
			defer reopened.Close()
			if finish, err := reopened.reservePaid(t.Context(), id, m); err == nil {
				finish(Result{}, false)
				t.Fatal("reopened paid allowance without verified capacity")
			}
			if tc == "cold RPM" {
				rules, err := reopened.ListServiceQuotas(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range rules {
					if len(r.PaidWindowUTC) != 0 {
						t.Fatal("private timing in quota list")
					}
				}
				recent := reopened.rpm[id]
				if len(recent) != 1 {
					t.Fatal("expected one retained attempt")
				}
				at := time.Unix(recent[0], 0).UTC()
				for _, delta := range []int{59, 60} {
					now := at.Add(time.Duration(delta) * time.Second)
					list, err := reopened.loadLocked(now)
					if err != nil {
						t.Fatal(err)
					}
					if d := reopened.decision(list, id, "", "", now, 1); d.Allowed != (delta == 60) {
						t.Fatalf("after %ds: %+v", delta, d)
					}
				}
			}
		})
	}
}

func BenchmarkQuotaAdmissionCheck(b *testing.B) {
	book := NewQuotaBook(b.TempDir(), time.Hour)
	defer book.Close()
	if _, err := book.ListServiceQuotas(b.Context()); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if d, err := book.CheckServiceQuota(b.Context(), "openai"); err != nil || !d.Allowed {
			b.Fatal(d, err)
		}
	}
}

func TestQuotaColdEvidence(t *testing.T) {
	now := time.Now().UTC()
	valid := `{"serviceId":"openai","dayUtc":"` + now.Format(time.DateOnly) + `","monthUtc":"` + now.Format("2006-01") + `","spentTodayUsd":1,"spentMonthUsd":1,"maxDailyUsd":1,"requestsToday":1,"creditsToday":1}`
	for name, raw := range map[string]string{
		"folded limit":      "[" + strings.Replace(valid, `"maxDailyUsd":1`, `"maxDailyUsd":1,"maxDailyU\u017fd":0`, 1) + "]",
		"case duplicate":    "[" + strings.Replace(valid, `"maxDailyUsd":1`, `"maxDailyUsd":1,"MaxDailyUSD":0`, 1) + "]",
		"null charge":       "[" + strings.Replace(valid, `"spentTodayUsd":1`, `"spentTodayUsd":null`, 1) + "]",
		"duplicate service": `[{"serviceId":"openai"},` + valid + `]`,
		"aliased service":   `[{"serviceId":" OpenAI ","paused":true}]`,
		"missing identity":  `[null]`,
		"duplicate usage":   "[" + strings.Replace(valid, `"spentTodayUsd":1`, `"spentTodayUsd":1,"spentTodayUsd":0`, 1) + "]",
		"missing day":       "[" + strings.Replace(valid, now.Format(time.DateOnly), "", 1) + "]",
		"invalid day":       "[" + strings.Replace(valid, now.Format(time.DateOnly), "0000-13-31", 1) + "]",
		"negative limit":    "[" + strings.Replace(valid, `"maxDailyUsd":1`, `"maxDailyUsd":-1`, 1) + "]",
		"negative credit":   "[" + strings.Replace(valid, `"creditsToday":1`, `"creditsToday":-1`, 1) + "]",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			q := NewQuotaBook(t.TempDir(), time.Hour)
			defer q.Close()
			write := func(s string) {
				if err := os.WriteFile(q.path, []byte(s), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(raw)
			if d, err := q.CheckServiceQuota(ctx, "openai"); err == nil || d.Allowed || !d.FailClosed {
				t.Error("damaged quota accepted")
			}
			if _, err := q.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "other"}); err == nil {
				t.Error("damaged evidence overwritten")
			}
			write("[" + valid + "]")
			if d, err := q.CheckServiceQuota(ctx, "openai"); err != nil || d.Allowed {
				t.Error("repaired exhausted meter not recovered")
			}
		})
	}
}

func TestQuotaSnapshotOutstandingCredits(t *testing.T) {
	q := NewQuotaBook(t.TempDir(), time.Hour)
	defer q.Close()
	if _, err := q.UpsertServiceQuota(t.Context(), ServiceQuotaRule{ServiceID: "helius", DailyCreditBudget: 100}); err != nil {
		t.Fatal(err)
	}
	held, _, finish, err := q.ReserveSolana("trade", "rpc", 0)
	if err != nil || held != 100 {
		t.Fatal("hold", held, err)
	}
	if err := q.FlushForBackup(); err == nil {
		t.Error("unreported delegated credits escaped backup")
	}
	finish(30, 1, 30)
	if err := q.FlushForBackup(); err != nil {
		t.Fatal(err)
	}
	if err := q.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := q.AdmitMarket("helius", "trade", "rpc", 71); err == nil {
		t.Error("snapshot restored consumed credits")
	}
}

func TestQuotaRestoreEvidence(t *testing.T) {
	now := time.Date(2026, 12, 30, 23, 59, 52, 0, time.UTC)
	live := ServiceQuotaRule{ServiceID: "openai", Category: "ai_provider", DayUTC: "2026-12-30", MonthUTC: "2026-12", SpentTodayUSD: 1, SpentMonthUSD: 2, RequestsToday: 3, CreditsToday: 4, MaxDailyUSD: 1, MaxRequestsPerMin: 3, PaidWindowUTC: []int64{now.Unix() - 12, now.Unix() - 3}}
	write := func(dir string, r ServiceQuotaRule) {
		raw, err := json.Marshal([]ServiceQuotaRule{r})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "service-quotas.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	dst, stage := t.TempDir(), t.TempDir()
	write(dst, live)
	check := func(name string, r ServiceQuotaRule, at time.Time, allow bool) {
		t.Helper()
		write(stage, r)
		err := CheckQuotaRestore(dst, stage, at)
		if (err == nil) != allow {
			t.Fatalf("%s allow=%v err=%v", name, allow, err)
		}
	}
	check("same", live, now, true)
	for name, change := range map[string]func(*ServiceQuotaRule){
		"other":          func(r *ServiceQuotaRule) { r.ServiceID = "google" },
		"daily":          func(r *ServiceQuotaRule) { r.SpentTodayUSD = 0 },
		"monthly":        func(r *ServiceQuotaRule) { r.SpentMonthUSD = 1 },
		"credits":        func(r *ServiceQuotaRule) { r.CreditsToday = 0 },
		"requests":       func(r *ServiceQuotaRule) { r.RequestsToday = 0 },
		"expired sooner": func(r *ServiceQuotaRule) { r.PaidWindowUTC = []int64{now.Unix() - 50, now.Unix() - 3} },
		"unset cap":      func(r *ServiceQuotaRule) { r.MaxDailyUSD = 0 },
	} {
		other := live
		change(&other)
		check(name, other, now, false)
	}
	empty := ServiceQuotaRule{ServiceID: "openai"}
	check("month still active", empty, now.Add(time.Hour), false)
	check("elapsed", empty, now.Add(48*time.Hour), true)
	other := live
	other.PaidWindowUTC = nil
	check("before expiry", other, now.Add(56*time.Second), false)
	check("after expiry", other, now.Add(57*time.Second), true)
}

// Read the durable snapshot without calling Close, Reload or backup, all of
// which would hide a missing settlement write by flushing it first.
func TestPaidSettlementColdRead(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	b := NewQuotaBook(dir, time.Hour)
	defer b.Close()
	m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	const id = "openai"
	rule := ServiceQuotaRule{ServiceID: id, Category: "ai_provider", MaxDailyUSD: 0.02, MaxMonthlyUSD: 0.02, DailyCreditBudget: 20000}
	if _, err := b.UpsertServiceQuota(ctx, rule); err != nil {
		t.Fatal(err)
	}
	first, err := b.reservePaid(ctx, id, m)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.reservePaid(ctx, id, m)
	if err != nil {
		t.Fatal(err)
	}
	second(Result{}, false)
	result := Result{ReportedModel: m.ID, InputTokens: 12, OutputTokens: 3, CostMicroUSD: 15}
	first(result, true)
	first(result, true)
	checkPaidSnapshot(t, dir, 10015, 10015, 2)
	cold := NewQuotaBook(dir, time.Hour)
	defer cold.Close()
	if _, err := cold.reservePaid(ctx, id, m); err == nil {
		t.Fatal("spent unresolved hold")
	}
	rule.MaxDailyUSD = 0.020015
	rule.MaxMonthlyUSD = 0.020015
	rule.DailyCreditBudget = 20015
	if _, err := cold.UpsertServiceQuota(ctx, rule); err != nil {
		t.Fatal(err)
	}
	third, err := cold.reservePaid(ctx, id, m)
	if err != nil {
		t.Fatal("confirmed credit not released at exact cap", err)
	}
	third(result, true)
	checkPaidSnapshot(t, dir, 10030, 10030, 3)
}

func checkPaidSnapshot(t *testing.T, dir string, micros, credits, requests int64) {
	t.Helper()
	cold := NewQuotaBook(dir, time.Hour)
	defer cold.Close()
	list, err := cold.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		if r.ServiceID != "openai" {
			continue
		}
		usd := float64(micros) / 1e6
		if r.SpentTodayUSD != usd || r.SpentMonthUSD != usd || r.CreditsToday != credits || r.RequestsToday != requests {
			t.Fatalf("cold daily=%g monthly=%g credits=%d requests=%d, want %g/%d/%d", r.SpentTodayUSD, r.SpentMonthUSD, r.CreditsToday, r.RequestsToday, usd, credits, requests)
		}
		return
	}
	t.Fatal("missing provider")
}

func TestPaidSettlementWriteFault(t *testing.T) {
	dir := t.TempDir()
	b := NewQuotaBook(dir, time.Hour)
	defer b.Close()
	m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	finish, err := b.reservePaid(t.Context(), "openai", m)
	if err != nil {
		t.Fatal(err)
	}
	tmp := b.path + ".tmp"
	if err = os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	finish(Result{ReportedModel: m.ID, InputTokens: 12, OutputTokens: 3, CostMicroUSD: 15}, true)
	checkPaidSnapshot(t, dir, 10000, 10000, 1)
	if !b.dirty || b.FlushForBackup() == nil {
		t.Fatal("write failure lost or exported")
	}
	if _, err = b.reservePaid(t.Context(), "openai", m); err == nil {
		t.Fatal("dispatched with failed storage")
	}
	if err = os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	if err = b.FlushForBackup(); err != nil {
		t.Fatal(err)
	}
	checkPaidSnapshot(t, dir, 15, 15, 1)
}

func BenchmarkPaidQuotaRoundTrip(b *testing.B) {
	book := NewQuotaBook(b.TempDir(), time.Hour)
	defer book.Close()
	if _, err := book.UpsertServiceQuota(b.Context(), ServiceQuotaRule{ServiceID: "openai", Category: "ai_provider", MaxDailyUSD: 1000}); err != nil {
		b.Fatal(err)
	}
	model := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	actual := Result{ReportedModel: model.ID, InputTokens: 12, OutputTokens: 3, CostMicroUSD: 15}
	for b.Loop() {
		finish, err := book.reservePaid(b.Context(), "openai", model)
		if err != nil {
			b.Fatal(err)
		}
		finish(actual, true)
	}
	info, err := os.Stat(book.path)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(info.Size()), "bytes/snapshot")
}

func TestPaidHoldVisibility(t *testing.T) {
	dir := t.TempDir()
	q := NewQuotaBook(dir, time.Hour)
	defer q.Close()
	m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	lost, err := q.reservePaid(t.Context(), "openai", m)
	if err != nil {
		t.Fatal(err)
	}
	known, err := q.reservePaid(t.Context(), "openai", m)
	if err != nil {
		t.Fatal(err)
	}
	lost(Result{}, false)
	known(Result{ReportedModel: m.ID, InputTokens: 12, OutputTokens: 3, CostMicroUSD: 15}, true)
	// Read the public JSON from a new instance before any close or export.
	cold := NewQuotaBook(dir, time.Hour)
	defer cold.Close()
	rows, err := cold.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ServiceID != "openai" {
			continue
		}
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err = json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if fields["heldRequestsMonth"] != float64(1) || fields["heldMonthMicroUsd"] != float64(10000) || fields["heldTodayMicroUsd"] != float64(10000) || r.SpentTodayUSD != 0.010015 {
			t.Fatal("cannot distinguish unresolved maximum from actual spend")
		}
		return
	}
	t.Fatal("missing provider")
}

func TestPaidHoldBillingWindows(t *testing.T) {
	now := time.Date(2026, 1, 30, 23, 59, 0, 0, time.UTC)
	before := ServiceQuotaRule{ServiceID: "openai", DayUTC: "2026-01-30", MonthUTC: "2026-01", SpentTodayUSD: 0.01, SpentMonthUSD: 0.05, RequestsToday: 2, HeldRequestsMonth: 3, HeldTodayMicroUSD: 50, HeldMonthMicroUSD: 100}
	current, stage := t.TempDir(), t.TempDir()
	write := func(dir string, r ServiceQuotaRule) {
		raw, err := json.Marshal([]ServiceQuotaRule{r})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "service-quotas.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(current, before)
	legacy := before
	legacy.HeldRequestsMonth, legacy.HeldTodayMicroUSD, legacy.HeldMonthMicroUSD = 0, 0, 0
	write(stage, legacy)
	if err := ValidateQuotaSnapshot(stage); err != nil {
		t.Fatal("legacy quota rejected", err)
	}
	if CheckQuotaRestore(current, stage, now) == nil || CheckQuotaRestore(current, stage, now.Add(2*time.Minute)) == nil {
		t.Fatal("equal spend masked disappearance of a hold")
	}
	if err := CheckQuotaRestore(current, stage, now.AddDate(0, 0, 2)); err != nil {
		t.Fatal("billing month did not reset", err)
	}
	refreshQuotaDay(&before, "2026-01-31")
	if before.HeldTodayMicroUSD != 0 || before.HeldMonthMicroUSD != 100 || before.HeldRequestsMonth != 3 {
		t.Fatal("midnight lost monthly evidence")
	}
	write(stage, before)
	if err := CheckQuotaRestore(current, stage, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, damage := range []func(*ServiceQuotaRule){
		func(r *ServiceQuotaRule) { r.HeldRequestsMonth = 0 },
		func(r *ServiceQuotaRule) { r.HeldMonthMicroUSD = 50001 },
		func(r *ServiceQuotaRule) { r.HeldTodayMicroUSD = 1 },
		func(r *ServiceQuotaRule) { r.HeldRequestsMonth = -1 },
	} {
		r := before
		damage(&r)
		write(stage, r)
		if ValidateQuotaSnapshot(stage) == nil {
			t.Fatal("accepted damaged holds")
		}
	}
}

func TestPaidHoldAtMaximum(t *testing.T) {
	dir := t.TempDir()
	q := NewQuotaBook(dir, time.Hour)
	defer q.Close()
	m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	f, err := q.reservePaid(t.Context(), "openai", m)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := q.UpsertServiceQuota(t.Context(), ServiceQuotaRule{ServiceID: "openai", Category: "ai_provider", Paused: true, HeldRequestsMonth: 2, HeldTodayMicroUSD: 1, HeldMonthMicroUSD: 1})
	if err != nil || saved.HeldRequestsMonth != 1 || saved.HeldTodayMicroUSD != 10000 || saved.HeldMonthMicroUSD != 10000 {
		t.Fatal("quota edit changed hold", err)
	}
	f(Result{InputTokens: 5904, OutputTokens: 4096, ReportedModel: m.ID, CostMicroUSD: 10000}, true)
	if err = q.Reload(); err != nil {
		t.Fatal(err)
	}
	rows, err := q.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ServiceID == "openai" {
			if !r.Paused || r.HeldRequestsMonth != 0 || r.HeldMonthMicroUSD != 0 || r.HeldTodayMicroUSD != 0 || r.SpentTodayUSD != 0.01 || r.CreditsToday != 10000 {
				t.Fatal("exact-bound charge did not settle")
			}
			return
		}
	}
	t.Fatal("provider missing")
}

func TestPaidResponseIdentity(t *testing.T) {
	dir := t.TempDir()
	b := NewQuotaBook(dir, time.Hour)
	defer b.Close()
	m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
	for _, id := range []string{"", "  ", "known"} {
		finish, err := b.reservePaid(t.Context(), "openai", m)
		if err != nil {
			t.Fatal(err)
		}
		attempt := paidAttempt{provider: "openai", model: m, finish: finish}
		if err := attempt.settle(Result{ResponseID: id, ReportedModel: m.ID, InputTokens: 12, OutputTokens: 3, CostMicroUSD: 15}, true); err != nil {
			t.Fatal(err)
		}
	}
	cold := NewQuotaBook(dir, time.Hour)
	defer cold.Close()
	rules, err := cold.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.ServiceID == "openai" && r.HeldRequestsMonth == 2 && r.HeldMonthMicroUSD == 20000 && r.HeldTodayMicroUSD == 20000 && r.SpentMonthUSD == 0.020015 && r.RequestsToday == 3 {
			return
		}
	}
	t.Fatal("anonymous receipt released a provider hold or identified receipt did not settle")
}

func TestPaidChargeRequiresTariff(t *testing.T) {
	usd := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Cached: 500_000, Output: 1_000_000}
	r := Result{ResponseID: "receipt", ReportedModel: usd.ID, InputTokens: 12, CachedTokens: 4, OutputTokens: 3, CostMicroUSD: 999}
	for _, tc := range []struct {
		name   string
		damage func(*CurrentModel)
	}{
		{"missing", func(m *CurrentModel) { m.Input = 0 }},
		{"different currency", func(m *CurrentModel) { m.Currency = "CNY" }},
		{"negative cached", func(m *CurrentModel) { m.Cached = -1 }},
		{"unsupported window", func(m *CurrentModel) { m.ContextTokens = 0 }},
		{"overflow", func(m *CurrentModel) { m.Output = 1 << 61 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := paidAttempt{provider: "openai", model: usd}
			tc.damage(&a.model)
			if cost := a.charge(r); cost != 0 {
				t.Fatalf("unverified cost=%d", cost)
			}
		})
	}
	a := paidAttempt{provider: "openai", model: usd}
	if cost := a.charge(r); cost != 13 {
		t.Fatalf("verified cost=%d", cost)
	}
}

func TestQuotaRestoreChargeMix(t *testing.T) {
	now := time.Date(2026, 12, 30, 23, 59, 52, 0, time.UTC)
	old := ServiceQuotaRule{ServiceID: "openai", DayUTC: "2026-12-30", MonthUTC: "2026-12", SpentTodayUSD: 0.000090, SpentMonthUSD: 0.000180, RequestsToday: 1}
	dst, stage := t.TempDir(), t.TempDir()
	write := func(dir string, r ServiceQuotaRule) {
		raw, err := json.Marshal([]ServiceQuotaRule{r})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "service-quotas.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(dst, old)
	next := old
	next.HeldRequestsMonth = 1
	next.HeldTodayMicroUSD = 12
	next.HeldMonthMicroUSD = 12
	write(stage, next)
	if CheckQuotaRestore(dst, stage, now) == nil {
		t.Error("hold replaced confirmed usage")
	}
	next.SpentMonthUSD = 0.000192
	write(stage, next)
	if CheckQuotaRestore(dst, stage, now) == nil {
		t.Error("today's confirmed usage disappeared despite higher month total")
	}
	next.SpentTodayUSD = 0.000102
	write(stage, next)
	if err := CheckQuotaRestore(dst, stage, now); err != nil {
		t.Fatal("valid added hold", err)
	}
	next.SpentTodayUSD = 0.000103
	write(stage, next)
	if CheckQuotaRestore(dst, stage, now) == nil {
		t.Error("today's spend replaced prior confirmed usage")
	}
	next.SpentMonthUSD = 0.000193
	write(stage, next)
	if err := CheckQuotaRestore(dst, stage, now); err != nil {
		t.Fatal("valid additional usage", err)
	}

	// Both non-held balances grow or stay equal. The hold itself moved.
	old.HeldRequestsMonth, old.HeldMonthMicroUSD = 1, 12
	write(dst, old)
	write(stage, next)
	if CheckQuotaRestore(dst, stage, now) == nil {
		t.Error("prior hold moved into today")
	}
	if err := CheckQuotaRestore(dst, stage, now.Add(time.Hour)); err != nil {
		t.Fatal("after midnight only monthly aggregates remain", err)
	}
}

func TestIndependentQuotaRecovery(t *testing.T) {
	// A fresh destination cannot compare against a previous quota file.
	for _, tc := range []struct {
		name      string
		month     float64
		priorHold int64
		valid     bool
	}{
		{"missing monthly usage", 0, 0, false},
		{"prior hold masks missing charge", 0.000100, 11, false},
		{"exact boundary", 0.000101, 11, true},
		{"one prior micro", 0.000102, 11, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			r := ServiceQuotaRule{ServiceID: "openai", DayUTC: "2026-01-30", MonthUTC: "2026-01", SpentTodayUSD: 0.000090, SpentMonthUSD: tc.month, RequestsToday: 1, HeldMonthMicroUSD: tc.priorHold}
			if tc.priorHold > 0 {
				r.HeldRequestsMonth = 1
			}
			raw, err := json.Marshal([]ServiceQuotaRule{r})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "service-quotas.json")
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err = ValidateQuotaSnapshot(dir); (err == nil) != tc.valid {
				t.Errorf("fresh validation: %v", err)
			}
			q := NewQuotaBook(dir, 0)
			defer q.Close()
			// A rollover must not erase the contradiction before checking evidence.
			if _, err = q.loadLocked(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)); (err == nil) != tc.valid {
				t.Errorf("cold rollover: %v", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != string(raw) {
				t.Fatal("recovery rewrote evidence")
			}
		})
	}
}

func TestPaidCapAfterUnknownPricing(t *testing.T) {
	for _, tc := range []string{"unpriced", "mixed", "priced"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			q := NewQuotaBook(dir, time.Hour)
			defer q.Close()
			ctx := t.Context()
			if _, err := q.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "openai", Category: "ai_provider"}); err != nil {
				t.Fatal(err)
			}
			m := CurrentModel{ID: "priced", ContextTokens: 5904, Input: 1_000_000, Output: 1_000_000}
			reserve := func(model CurrentModel) {
				finish, err := q.reservePaid(ctx, "openai", model)
				if err != nil {
					t.Fatal(err)
				}
				finish(Result{}, false)
			}
			if tc != "priced" {
				reserve(CurrentModel{ID: "unpriced", ContextTokens: 5904})
			} else {
				reserve(m)
			}
			if tc != "unpriced" {
				reserve(m)
			}
			if err := q.Reload(); err != nil {
				t.Fatal(err)
			}
			for _, policy := range []ServiceQuotaRule{{MaxMonthlyUSD: 1}, {MaxDailyUSD: 1}} {
				policy.ServiceID = "openai"
				if _, err := q.UpsertServiceQuota(ctx, policy); err != nil {
					t.Fatal(err)
				}
				if err := q.Reload(); err != nil {
					t.Fatal(err)
				}
				d, err := q.CheckServiceQuota(ctx, "openai")
				if err != nil || d.Allowed != (tc == "priced") {
					t.Errorf("preflight allowed=%v err=%v", d.Allowed, err)
				}
				finish, err := q.reservePaid(ctx, "openai", m)
				if finish != nil {
					finish(Result{}, false)
				}
				if (err == nil) != (tc == "priced") {
					t.Errorf("reserve err=%v", err)
				}
			}
		})
	}
}

func TestRestoreUnpricedHolds(t *testing.T) {
	now := time.Date(2026, 1, 30, 0, 0, 0, 0, time.UTC)
	dst, stage := t.TempDir(), t.TempDir()
	write := func(dir string, priced int64) {
		r := ServiceQuotaRule{ServiceID: "openai", DayUTC: "2026-01-30", MonthUTC: "2026-01", SpentTodayUSD: 0.01, SpentMonthUSD: 0.01, HeldMonthMicroUSD: 10000, HeldTodayMicroUSD: 10000, HeldRequestsMonth: 2, PricedHoldsMonth: priced, MaxDailyUSD: 1}
		raw, err := json.Marshal([]ServiceQuotaRule{r})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "service-quotas.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(dst, 1)
	for _, count := range []int64{-1, 0, 1, 2, 3} {
		write(stage, count)
		if err := CheckQuotaRestore(dst, stage, now); (err == nil) != (count == 1) {
			t.Errorf("priced count %d: %v", count, err)
		}
	}
	write(stage, 0)
	q := NewQuotaBook(stage, time.Hour)
	defer q.Close()
	rows, err := q.loadLocked(now)
	if err != nil {
		t.Fatal(err)
	}
	if q.decision(rows, "openai", "", "", now, 1).Allowed {
		t.Fatal("legacy aggregate proved both holds")
	}
	next := now.AddDate(0, 0, 2)
	rows, err = q.loadLocked(next)
	if err != nil || !q.decision(rows, "openai", "", "", next, 1).Allowed {
		t.Fatal("new month remained blocked", err)
	}
}

func TestRestoreUnpricedHoldCaps(t *testing.T) {
	dst, stage := t.TempDir(), t.TempDir()
	write := func(root string, r ServiceQuotaRule) {
		t.Helper()
		data, err := json.Marshal([]ServiceQuotaRule{r})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(root, "service-quotas.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	day := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	for _, daily := range []bool{true, false} {
		old := ServiceQuotaRule{ServiceID: "openai", DayUTC: "2026-01-15", MonthUTC: "2026-01", RequestsToday: 1, HeldRequestsMonth: 1}
		if daily {
			old.MaxDailyUSD = 1
		} else {
			old.MaxMonthlyUSD = 1
		}
		write(dst, old)
		for _, limit := range []float64{0, 0.5, 1, 2} {
			next := old
			if daily {
				next.MaxDailyUSD = limit
			} else {
				next.MaxMonthlyUSD = limit
			}
			write(stage, next)
			for _, now := range []time.Time{day, day.AddDate(0, 0, 1), day.AddDate(0, 1, 0)} {
				reject := now.Month() == day.Month() && (limit == 0 || limit > 1)
				if err := CheckQuotaRestore(dst, stage, now); (err != nil) != reject {
					t.Errorf("daily=%t limit=%g at %s reject=%t: %v", daily, limit, now.Format(time.DateOnly), reject, err)
				}
			}
		}
	}
}

func TestIndependentHoldDayIdentity(t *testing.T) {
	dir, empty := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "service-quotas.json"), []byte(`[{"serviceId":"openai"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "service-quotas.json")
	for _, tc := range []struct {
		name                 string
		holds, priced, today int64
		valid                bool
	}{
		{"legacy split", 1, 0, 5, false},
		{"priced split", 1, 1, 5, false},
		{"prior only", 1, 1, 0, true},
		{"today only", 1, 0, 12, true},
		{"two days", 2, 2, 5, true},
		{"legacy multiple", 2, 0, 5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := ServiceQuotaRule{ServiceID: "openai", DayUTC: "2026-01-30", MonthUTC: "2026-01", RequestsToday: 1, SpentTodayUSD: 0.000012, SpentMonthUSD: 0.000024, HeldTodayMicroUSD: tc.today, HeldMonthMicroUSD: 12, HeldRequestsMonth: tc.holds, PricedHoldsMonth: tc.priced}
			raw, err := json.Marshal([]ServiceQuotaRule{r})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err = ValidateQuotaSnapshot(dir); (err == nil) != tc.valid {
				t.Errorf("validation %v", err)
			}
			if err = CheckQuotaRestore(empty, dir, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)); (err == nil) != tc.valid {
				t.Errorf("restore after rollover %v", err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != string(raw) {
				t.Fatal("evidence changed")
			}
		})
	}
}

func TestIndependentFirstDayHolds(t *testing.T) {
	for _, tc := range []struct {
		name      string
		day       string
		heldToday int64
		valid     bool
	}{
		{"prior only", "2026-02-01", 0, false},
		{"partial today", "2026-02-01", 5, false},
		{"all today", "2026-02-01", 12, true},
		{"second day", "2026-02-02", 5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			r := ServiceQuotaRule{ServiceID: "openai", DayUTC: tc.day, MonthUTC: "2026-02", RequestsToday: 2, MaxDailyUSD: 0.000012,
				HeldTodayMicroUSD: tc.heldToday, HeldMonthMicroUSD: 12, HeldRequestsMonth: 2, PricedHoldsMonth: 2,
				SpentTodayUSD: float64(tc.heldToday) / 1e6, SpentMonthUSD: 0.000012}
			raw, err := json.Marshal([]ServiceQuotaRule{r})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "service-quotas.json")
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err = ValidateQuotaSnapshot(dir); (err == nil) != tc.valid {
				t.Errorf("validation: %v", err)
			}
			q := NewQuotaBook(dir, 0)
			_, err = q.loadLocked(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
			if (err == nil) != tc.valid {
				t.Errorf("cold rollover: %v", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != string(raw) {
				t.Fatal("recovery rewrote evidence")
			}
		})
	}
}

func TestPaperHoldsSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "service-quotas.json")
	for _, raw := range []string{"", `[{"serviceId":"demo","heldRequestsMonth":1}]`, `[{"serviceId":"demo"}]`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := CheckPaperHolds(dir); (err == nil) != (raw == `[{"serviceId":"demo"}]`) {
			t.Fatal("unexpected decision", err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != raw {
			t.Fatal("snapshot changed")
		}
	}
	if err := os.Rename(path, path+".copy"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".copy", path); err != nil {
		t.Skip(err)
	}
	if CheckPaperHolds(dir) == nil {
		t.Fatal("accepted redirected snapshot")
	}
}
