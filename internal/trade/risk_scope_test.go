package trade

import (
	"context"
	"math"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestRiskEnvironmentIsolation(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(_ context.Context, r OrderRequest, _ float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "42", ExecutionNetwork: r.ExpectedNetwork, Immediate: true, FilledPrice: 100}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultRiskPolicy()
	p.MaxDailyNotionalUSD = 150
	p.MaxNotionalPerStoryUSD = 150
	p.MaxCorrelatedClusterExposureUSD = 150
	if _, err = s.UpdatePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	req := reservationOrder()
	req.ExecutionMode = "paper"
	req.AccountID = "paper"
	if _, err = s.SubmitOrder(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SubmitOrder(ctx, reservationOrder()); err != nil {
		t.Errorf("paper consumed Testnet allowance: %v", err)
	}
	if err = s.RecordExternalDailyLoss(ctx, ExternalLoss{Venue: "hyperliquid", Network: "testnet", Account: "one", Market: "BTC", OccurredMS: s.now().UnixMilli(), FillID: 1, LossE8: 600000000}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err = s.store.getPolicy(ctx)
	if err != nil || p.DailyNotionalUSD != 0 || p.DailyLossUSD != 0 {
		t.Errorf("non-live activity changed production counters: %+v %v", p, err)
	}
	if _, err = s.SubmitOrder(ctx, req); err == nil {
		t.Error("lost Paper limit on restart")
	}
	if _, err = s.SubmitOrder(ctx, reservationOrder()); err == nil {
		t.Error("lost Testnet limit on restart")
	}
}
func TestRiskDrawdownPersistence(t *testing.T) {
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if _, _, err = s.EvaluateDrawdown(ctx, 100, 0, nil); err != nil {
		t.Fatal(err)
	}
	status, _, err := s.EvaluateDrawdown(ctx, -5, 0, nil)
	if err != nil || status.DrawdownUSD != 105 || status.TotalEquityUSD != -5 {
		t.Errorf("liability lost: %+v %v", status, err)
	}
	if _, err = s.store.db.Exec(`CREATE TRIGGER deny_peak BEFORE UPDATE ON trade_policy BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReadDrawdown(ctx, 120, 0, nil); err != nil {
		t.Fatalf("read attempted policy write: %v", err)
	}
	if _, _, err = s.EvaluateDrawdown(ctx, 110, 0, nil); err == nil {
		t.Error("failed peak write reported success")
	}
}

func TestRiskPredictionPolicyAndRecovery(t *testing.T) {
	cfg := reservationConfig(t)
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	p := DefaultRiskPolicy()
	p.MaxOrderNotionalUSD = 110
	p.MaxDailyNotionalUSD = 150
	if _, err = s.UpdatePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	r := PredictionRisk{ID: "poly1", Account: "owner", Market: "x", Network: "137", Amount: 120}
	if err = s.ExecutePrediction(ctx, r, func(context.Context) (string, error) { t.Error("oversized prediction dispatched"); return "bad", nil }); err == nil {
		t.Error("missing per-order limit")
	}
	r.ID = "poly2"
	r.Amount = 100
	if err = s.ExecutePrediction(ctx, r, func(context.Context) (string, error) { return "", ErrExecutionUncertain }); err != ErrExecutionUncertain {
		t.Fatal(err)
	}
	s.Close()
	lookups := 0
	cfg.LookupPrediction = func(ctx context.Context, id string) (PredictionRisk, string, bool, error) {
		lookups++
		if id != r.ID {
			t.Fatal("unexpected prediction", id)
		}
		if lookups == 1 {
			return PredictionRisk{}, "", false, context.DeadlineExceeded
		}
		return r, "provider-id", true, nil
	}
	if failed, e := NewService(cfg); e == nil || failed != nil {
		t.Fatal("published service with failed recovery")
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if p, err := s.store.getPolicy(ctx); err != nil || lookups != 2 || p.DailyNotionalUSD != 100 {
		t.Fatal("startup did not recover the single pending prediction", lookups, p.DailyNotionalUSD, err)
	}
	for range 2 {
		if err = s.ReconcilePrediction(ctx, r, "provider-id"); err != nil {
			t.Fatal(err)
		}
	}
	p, err = s.store.getPolicy(ctx)
	if err != nil || p.DailyNotionalUSD != 100 {
		t.Errorf("expected exactly one charge after recovery, got %v %v", p.DailyNotionalUSD, err)
	}
	r.ID = "poly3"
	if err = s.ExecutePrediction(ctx, r, func(context.Context) (string, error) { t.Error("daily limit ignored"); return "bad", nil }); err == nil {
		t.Error("missing daily limit")
	}
}

func BenchmarkTaskExposure(b *testing.B) {
	svc, err := NewService(Config{DataDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer svc.Close()
	ctx := b.Context()
	for i := range 101 {
		if err := svc.store.savePaperPosition(ctx, PaperPosition{ID: strconv.Itoa(i), TaskID: "task", Venue: "hyperliquid", Symbol: "BTC", Status: "open", UnrealizedPnLUSD: -1}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, _, err := svc.TaskExposure(ctx, "task"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestStep312ExposureMarks(t *testing.T) {
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	pos := PaperPosition{ID: "one", TaskID: "A", Status: "open", UnrealizedPnLUSD: -1}
	for _, p := range []PaperPosition{pos, {ID: "two", TaskID: "B", Status: "open", UnrealizedPnLUSD: -75}, {ID: "three", TaskID: "A", Status: "closed", UnrealizedPnLUSD: -500}, {ID: "four", TaskID: "A", Status: "open", UnrealizedPnLUSD: 9}} {
		if err := s.store.savePaperPosition(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	pos.UnrealizedPnLUSD = -4
	s.watch = &paperWatchIndex{loaded: true, dirtyCount: 1, positions: []cachedPaperPos{{pos: pos, dirty: true}}}
	loss, capital, err := s.TaskExposure(ctx, "A")
	if err != nil || loss != 4 || capital <= 0 || s.watch.dirtyCount != 1 {
		t.Fatalf("filtered read %v %v %v", loss, capital, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.TaskExposure(canceled, "A"); err == nil {
		t.Error("canceled risk read succeeded")
	}
}

func TestK1DrawdownResetProjection(t *testing.T) {
	for _, tc := range []struct {
		name             string
		include          bool
		total, pnl, peak float64
	}{
		{"exclude gain", false, 110, 10, 100},
		{"exclude loss", false, 90, -10, 100},
		{"include gain", true, 110, 10, 110},
		{"include loss", true, 90, -10, 90},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			reservationClock(&cfg, func() time.Time { return time.Unix(1700000000, 0) })
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			p := DefaultRiskPolicy()
			p.DrawdownBreakerEnabled = true
			p.DrawdownIncludeUnrealized = tc.include
			if _, err = s.UpdatePolicy(ctx, p); err != nil {
				t.Fatal(err)
			}
			rows := []DrawdownVenueBreakdown{{Identity: "one", EquityUSD: tc.total, UnrealizedUSD: tc.pnl}}
			reset, err := s.ResetDrawdownBreaker(ctx, tc.total, tc.pnl, rows)
			if err != nil {
				t.Fatal(err)
			}
			if reset.TotalEquityUSD != tc.total || reset.UnrealizedPnLUSD != tc.pnl || reset.DailyPeakEquityUSD != tc.peak || reset.DrawdownUSD != 0 || reset.Tripped || !reflect.DeepEqual(reset.Venues, rows) {
				t.Errorf("reset peak=%v pnl=%v rows=%d", reset.DailyPeakEquityUSD, reset.UnrealizedPnLUSD, len(reset.Venues))
			}
			check := func(label string, got PortfolioDrawdownStatus, err error) {
				t.Helper()
				if err != nil || !reflect.DeepEqual(got, reset) {
					t.Errorf("%s after reset: peak=%v drawdown=%v tripped=%v err=%v", label, got.DailyPeakEquityUSD, got.DrawdownUSD, got.Tripped, err)
				}
			}
			read, err := s.ReadDrawdown(ctx, tc.total, tc.pnl, rows)
			check("read", read, err)
			eval, _, err := s.EvaluateDrawdown(ctx, tc.total, tc.pnl, rows)
			check("evaluate", eval, err)
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			read, err = s.ReadDrawdown(ctx, tc.total, tc.pnl, rows)
			check("reopen", read, err)
		})
	}
}

func TestK1DrawdownResetBoundaries(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Unix(1700000000, 0).UTC()
	reservationClock(&cfg, func() time.Time { return now })
	pauses := 0
	cfg.PauseTrading = func(context.Context, string) error { pauses++; return nil }
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := DefaultRiskPolicy()
	p.DrawdownBreakerEnabled = true
	p.DrawdownIncludeUnrealized = false
	if _, err = s.UpdatePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	first := []DrawdownVenueBreakdown{{Identity: "one"}}
	next := []DrawdownVenueBreakdown{{Identity: "two", UnrealizedUSD: 10}}
	if _, _, err = s.EvaluateDrawdown(ctx, 100, 0, first); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.EvaluateDrawdown(ctx, 110, 10, next); err == nil {
		t.Fatal("unexpected membership change")
	}
	if err = s.RecordExternalDailyLoss(ctx, ExternalLoss{Venue: "hyperliquid", Network: "mainnet", Account: "one", Market: "BTC", OccurredMS: now.UnixMilli(), FillID: 1, LossE8: 600000000}); err != nil {
		t.Fatal(err)
	}
	if _, trip, err := s.EvaluateDrawdown(ctx, 100, 0, first); err != nil || !trip || pauses != 1 {
		t.Fatalf("initial trip: %v %v", trip, err)
	}
	if got, err := s.ReadDrawdown(ctx, 100, 0, first); err != nil || !got.Tripped || got.SizingScale != 0 {
		t.Errorf("paused read: scale=%v err=%v", got.SizingScale, err)
	}
	if got, err := s.UpdatePolicy(ctx, p); err != nil || !got.DrawdownTripped || got.DrawdownSizingScale != 0 {
		t.Errorf("paused policy refresh: scale=%v err=%v", got.DrawdownSizingScale, err)
	}
	before, err := s.store.getPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range [][2]float64{{-1, -5}, {1, 2}, {math.NaN(), 0}, {1, math.Inf(1)}, {math.Inf(-1), 0}, {math.MaxFloat64, -math.MaxFloat64}} {
		if _, err := s.ResetDrawdownBreaker(ctx, v[0], v[1], next); err == nil {
			t.Errorf("accepted invalid valuation %v", v)
		}
	}
	for _, reject := range []string{"ABORT,'injected'", "IGNORE"} {
		if _, err = s.store.db.Exec("CREATE TRIGGER deny_reset BEFORE UPDATE ON trade_policy BEGIN SELECT RAISE(" + reject + "); END"); err != nil {
			t.Fatal(err)
		}
		if _, err = s.ResetDrawdownBreaker(ctx, 110, 10, next); err == nil {
			t.Errorf("reported rejected reset as successful for %s", reject)
		}
		if _, err = s.store.db.Exec("DROP TRIGGER deny_reset"); err != nil {
			t.Fatal(err)
		}
		if got, err := s.store.getPolicy(ctx); err != nil || !reflect.DeepEqual(got, before) {
			t.Fatal("rejected reset changed policy")
		}
	}
	reset, err := s.ResetDrawdownBreaker(ctx, 110, 10, next)
	if err != nil || reset.Tripped || reset.TrippedAt != 0 || reset.TrippedReason != "" || reset.SizingScale != 1 || reset.DailyRealizedLoss != 6 || reset.DrawdownUSD != 6 || pauses != 1 {
		t.Errorf("reset failed or applied actions: %+v %v", reset, err)
	}
	if read, err := s.ReadDrawdown(ctx, 110, 10, next); err != nil || !reflect.DeepEqual(read, reset) || pauses != 1 {
		t.Errorf("read changed reset status or enforced losses: %+v %v", read, err)
	}
	if _, err = s.ReadDrawdown(ctx, 100, 0, first); err == nil {
		t.Fatal("old membership still accepted")
	}
	if _, trip, err := s.EvaluateDrawdown(ctx, 110, 10, next); err != nil || !trip || pauses != 2 {
		t.Errorf("missed subsequent trip: %v %v", trip, err)
	}
	now = now.Add(24 * time.Hour)
	if r, err := s.ResetDrawdownBreaker(ctx, 110, 10, next); err != nil || r.Day != now.Format(time.DateOnly) || r.DailyRealizedLoss != 0 || r.DailyPeakEquityUSD != 100 || r.Tripped || pauses != 2 {
		t.Errorf("UTC reset: %+v %v", r, err)
	}
}

func TestK4DrawdownActionFallback(t *testing.T) {
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	for _, action := range []string{"", DrawdownActionHalveSizing} {
		p := DefaultRiskPolicy()
		p.DrawdownAction = action
		if err := s.store.savePolicy(ctx, p); err != nil {
			t.Fatal(err)
		}
		p.DrawdownAction = " "
		got, err := s.UpdatePolicy(ctx, p)
		if action == "" {
			action = DrawdownActionPauseAll
		}
		if err != nil || got.DrawdownAction != action {
			t.Fatalf("want %q, got %q, err=%v", action, got.DrawdownAction, err)
		}
	}
}

func TestExactTestnetLossLimit(t *testing.T) {
	for _, capUSD := range []float64{.00870001, .0087, .00869999} {
		cfg := reservationConfig(t)
		called := false
		cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
			called = true
			return LiveExecReceipt{VenueOrderID: "42", ExecutionNetwork: "testnet", Immediate: true, FilledPrice: 100}, nil
		}
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		p := DefaultRiskPolicy()
		p.MaxDailyLossUSD = capUSD
		if _, err = s.UpdatePolicy(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if err = s.RecordExternalDailyLoss(t.Context(), ExternalLoss{Venue: "hyperliquid", Network: "testnet", Account: "one", Market: "BTC", FillID: 1, OccurredMS: s.now().UnixMilli(), LossE8: 870000}); err != nil {
			t.Fatal(err)
		}
		_, err = s.SubmitOrder(t.Context(), reservationOrder())
		if called != (capUSD > .0087) || called != (err == nil) {
			t.Errorf("cap %.8f dispatched %v err %v", capUSD, called, err)
		}
		s.Close()
	}
}

func TestExactTestnetLegacyFeeUpgrade(t *testing.T) {
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	ev := ExternalLoss{Venue: "lighter", Network: "testnet", Account: "530", LocalAccount: "venue:lt", Market: "4096", FillID: 1, OccurredMS: s.now().UnixMilli(), LossE8: 870000}
	if err = s.RecordExternalDailyLoss(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.db.Exec(`UPDATE trade_loss_receipts SET gross_loss_e8=NULL;
 UPDATE trade_policy SET payload_json=json_set(payload_json,'$.simulation.lighterTestnet.dailyLossUsd',0.01,'$.simulation.lighterTestnet.carryE8',-130000)`); err != nil {
		t.Fatal(err)
	}
	p, err := s.store.getPolicy(ctx)
	if err != nil || p.Simulation.Lighter.DailyLossUSD != .0087 {
		t.Fatalf("legacy carry missing: %+v %v", p.Simulation, err)
	}
	ev.GrossLossE8 = 870000
	ev.LossE8 += 12345
	for range 2 {
		if err = s.RecordExternalDailyLoss(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	p, err = s.store.getPolicy(ctx)
	if err != nil || p.Simulation.Lighter.DailyLossUSD != .00882345 || p.Simulation.Lighter.CarryE8 != 0 {
		t.Fatalf("fee upgrade: %+v %v", p.Simulation, err)
	}
	ev.LossE8++
	if err = s.RecordExternalDailyLoss(ctx, ev); err == nil {
		t.Fatal("unexpected second revision")
	}
}

func TestLateRebatePreservesOtherLosses(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ev := ExternalLoss{Venue: "hyperliquid", Network: "testnet", LocalAccount: "venue:hl", Account: "owner", Market: "BTC", FillID: 1, OccurredMS: s.now().UnixMilli(), LossE8: 31, GrossLossE8: 25}
	if err := s.RecordExternalDailyLoss(ctx, ev); err != nil {
		t.Fatal(err)
	}
	other := ev
	other.FillID, other.PendingEntry = 2, true
	if err := s.RecordExternalDailyLoss(ctx, other); err != nil {
		t.Fatal(err)
	}
	corrected := other
	corrected.LossE8, corrected.PendingEntry = 0, false
	final, conflict, incomplete := corrected, corrected, corrected
	final.FillID = ev.FillID
	conflict.GrossLossE8++
	incomplete.PendingEntry = true
	for _, bad := range []ExternalLoss{final, conflict, incomplete} {
		if err := s.ReconcileDailyLoss(ctx, bad); err == nil {
			t.Fatal("invalid correction accepted")
		}
	}
	for _, update := range []ExternalLoss{corrected, other, corrected} {
		if err := s.ReconcileDailyLoss(ctx, update); err != nil {
			t.Fatal(err)
		}
		if _, loss, err := s.VenueUsage(ctx, ev.LocalAccount, ev.Network); err != nil || loss != .00000031 {
			t.Fatalf("account loss %.8f: %v", loss, err)
		}
		if p, err := s.store.getPolicy(ctx); err != nil || p.Simulation.Hyperliquid.DailyLossUSD != .00000031 {
			t.Fatalf("policy %+v: %v", p.Simulation, err)
		}
	}
}

func TestBlock3HistoricalFees(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.UnixMilli(1798500601835)
	reservationClock(&cfg, func() time.Time { return now })
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ev := ExternalLoss{Venue: "hyperliquid", Network: "testnet", Account: "user", LocalAccount: "venue:hl", Market: "BTC", FillID: 11, OccurredMS: now.UnixMilli(), LossE8: 1075000}
	if err = s.RecordExternalDailyLoss(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.db.Exec("UPDATE trade_loss_receipts SET gross_loss_e8=NULL"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(48 * time.Hour)
	today := ev
	today.FillID++
	today.OccurredMS = now.UnixMilli()
	today.LossE8 = 200
	if err = s.RecordExternalDailyLoss(ctx, today); err != nil {
		t.Fatal(err)
	}
	before, err := s.store.getPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ev.GrossLossE8 = ev.LossE8
	ev.LossE8 = 2177000
	check := func(want int64) {
		t.Helper()
		var old, day, count int64
		if err := s.store.db.QueryRow("SELECT (SELECT loss_e8 FROM trade_loss_receipts WHERE fill_id=11), (SELECT loss_e8 FROM trade_daily WHERE source='loss_receipts' AND day=?), (SELECT count(*) FROM trade_loss_receipts)", ev.OccurredMS/86400000*86400).Scan(&old, &day, &count); err != nil || old != want || day != want || count != 2 {
			t.Fatalf("history %d daily %d count %d want %d: %v", old, day, count, want, err)
		}
		if after, err := s.store.getPolicy(ctx); err != nil || !reflect.DeepEqual(after, before) {
			t.Fatal("changed current policy", err)
		}
	}
	for _, change := range []func(*ExternalLoss){func(x *ExternalLoss) { x.FillID = 33 }, func(x *ExternalLoss) { x.Network = "mainnet" }, func(x *ExternalLoss) { x.OccurredMS++ }, func(x *ExternalLoss) { x.GrossLossE8++ }, func(x *ExternalLoss) { x.PendingEntry = true }, func(x *ExternalLoss) { x.LocalAccount = "venue:other" }} {
		bad := ev
		change(&bad)
		_ = s.ReconcileDailyLoss(ctx, bad)
		check(1075000)
	}
	for range 2 {
		if err = s.ReconcileDailyLoss(ctx, ev); err != nil {
			t.Fatal(err)
		}
		check(2177000)
	}
}
