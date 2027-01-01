package trade

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestA7FlowDrawdown(t *testing.T) {
	for _, tc := range []struct {
		name      string
		total, dd float64
		trip      bool
		from, to  string
		amount    int64
	}{
		{"withdraw", 9000, 0, false, "a", "", 1000},
		{"deposit-loss", 11000, 1000, true, "", "a", 2000},
		{"internal", 10000, 0, false, "a", "b", 2000},
		{"transfer-fee", 9999, 1, false, "a", "b", 2000},
		{"trading-loss", 9000, 1000, true, "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			now := time.Unix(1700000000, 0).UTC()
			reservationClock(&cfg, func() time.Time { return now })
			s, e := NewService(cfg)
			if e != nil {
				t.Fatal(e)
			}
			p := DefaultRiskPolicy()
			p.DrawdownBreakerEnabled = true
			if _, e = s.UpdatePolicy(ctx, p); e != nil {
				t.Fatal(e)
			}
			rows := []DrawdownVenueBreakdown{{Identity: "a", Mode: "live", EquityUSD: 6000}, {Identity: "b", Mode: "live", EquityUSD: 4000}}
			stamp := func() {
				for i := range rows {
					v := &rows[i]
					v.AsOfMS = now.UnixMilli()
					v.Capital = &CapitalLedger{Identity: v.Identity, ThroughMS: v.AsOfMS, Day: now.Format(time.DateOnly), Complete: true}
				}
			}
			stamp()
			if _, _, e = s.EvaluateDrawdown(ctx, 10000, 0, rows); e != nil {
				t.Fatal(e)
			}
			now = now.Add(time.Second)
			stamp()
			rows[0].EquityUSD = tc.total - 4000
			if tc.amount > 0 {
				f := CapitalFlow{ID: "op", AtMS: now.UnixMilli(), From: tc.from, To: tc.to, AmountE8: tc.amount * 1e8}
				rows[0].Capital.Flows = []CapitalFlow{f, f}
				if tc.to == "b" {
					rows[1].Capital.Flows = []CapitalFlow{f}
					rows[0].EquityUSD -= 2000
					rows[1].EquityUSD += 2000
				}
			}
			read, e := s.ReadDrawdown(ctx, tc.total, 0, rows)
			if e != nil || read.DrawdownUSD != tc.dd {
				t.Fatal(read, e)
			}
			got, trip, e := s.EvaluateDrawdown(ctx, tc.total, 0, rows)
			if e != nil || trip != tc.trip || got.TotalEquityUSD != tc.total || got.DrawdownUSD != tc.dd || got.DrawdownPct != tc.dd/100 {
				t.Fatal(got, trip, e)
			}
			if _, e = s.UpdatePolicy(ctx, p); e != nil {
				t.Fatal(e)
			}
			s.Close()
			s, e = NewService(cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			if g, e := s.ReadDrawdown(ctx, tc.total, 0, rows); e != nil || g.DrawdownUSD != tc.dd || g.Tripped != tc.trip {
				t.Fatal(g, e)
			}
			if tc.amount > 0 {
				saved := rows[0].Capital.Flows
				rows[0].Capital.Flows = nil
				if _, _, e = s.EvaluateDrawdown(ctx, tc.total, 0, rows); !errors.Is(e, ErrCapitalEvidence) {
					t.Fatal("missing receipt", e)
				}
				rows[0].Capital.Flows = saved
			}
			if g, e := s.ResetDrawdownBreaker(ctx, tc.total, 0, rows); e != nil || g.DrawdownUSD != 0 || g.Tripped || g.DailyPeakEquityUSD != tc.total {
				t.Fatal(g, e)
			}
		})
	}
}

func TestA7FlowEvidence(t *testing.T) {
	n := time.Unix(1700000000, 0).UTC()
	p := DefaultRiskPolicy()
	a := CapitalFlow{ID: "a", To: "one", AtMS: n.UnixMilli(), AmountE8: 100}
	b := CapitalFlow{ID: "b", From: "one", AtMS: n.UnixMilli(), AmountE8: 20}
	v := DrawdownVenueBreakdown{Identity: "one", Mode: "live", AsOfMS: n.UnixMilli(), Capital: &CapitalLedger{Identity: "one", Day: n.Format(time.DateOnly), ThroughMS: n.UnixMilli(), Complete: true, Flows: []CapitalFlow{a, b}}}
	check := func(v DrawdownVenueBreakdown) error {
		_, _, _, e := p.projectDrawdown(n, 0, 0, []DrawdownVenueBreakdown{v}, DrawdownEvaluate)
		return e
	}
	if e := check(v); e != nil {
		t.Fatal(e)
	}
	v.Capital.Flows = []CapitalFlow{b, a, a}
	if e := check(v); e != nil {
		t.Fatal(e)
	}
	for _, mut := range []func(*DrawdownVenueBreakdown){
		func(x *DrawdownVenueBreakdown) { x.Capital.Complete = false },
		func(x *DrawdownVenueBreakdown) { x.Capital.Flows[0].AmountE8++ },
		func(x *DrawdownVenueBreakdown) { x.Capital.Flows[0].To = "two" },
		func(x *DrawdownVenueBreakdown) { x.EquityUSD = math.NaN() },
		func(x *DrawdownVenueBreakdown) { x.AsOfMS--; x.Capital.ThroughMS-- },
		func(x *DrawdownVenueBreakdown) {
			x.Identity = "other"
			x.Capital.Identity = x.Identity
			x.Capital.Flows = nil
		},
	} {
		w := v
		l := *v.Capital
		l.Flows = []CapitalFlow{a, b}
		w.Capital = &l
		mut(&w)
		if e := check(w); e == nil {
			t.Errorf("accepted %+v", w)
		}
	}
	p.DailyLossUSD = 42
	if g, _, _, e := p.projectDrawdown(n, 0, 0, []DrawdownVenueBreakdown{v}, DrawdownEvaluate); e != nil || g.DrawdownUSD != 42 {
		t.Fatal(g, e)
	}
}

// An ordinary stream refresh carries no principal ledger. Even within the
// freshness window a pre-midnight balance cannot anchor today's peak.
func TestA7OrdinaryRefreshAcrossMidnight(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Date(2026, 1, 1, 23, 59, 59, 0, time.UTC)
	reservationClock(&cfg, func() time.Time { return now })
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := DefaultRiskPolicy()
	p.DrawdownBreakerEnabled = true
	if _, err = s.UpdatePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	rows := []DrawdownVenueBreakdown{
		{Identity: "a", Mode: "live", AsOfMS: now.UnixMilli(), EquityUSD: 6000},
		{Identity: "b", Mode: "live", AsOfMS: now.UnixMilli(), EquityUSD: 4000},
	}
	if _, _, err = s.EvaluateDrawdown(ctx, 10000, 0, rows); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	rows[0].AsOfMS = now.UnixMilli()
	if _, err = s.ReadDrawdown(ctx, 10000, 0, rows); err == nil {
		t.Error("read accepted mixed UTC days")
	}
	if _, _, err = s.EvaluateDrawdown(ctx, 10000, 0, rows); err == nil {
		t.Error("evaluation accepted yesterday's peak")
	}
	if _, err = s.ResetDrawdownBreaker(ctx, 10000, 0, rows); err == nil {
		t.Error("reset accepted yesterday's peak")
	}
	rows[1].AsOfMS = now.UnixMilli()
	rows[1].EquityUSD = 3000
	got, trip, err := s.EvaluateDrawdown(ctx, 9000, 0, rows)
	if err != nil || trip || got.Tripped || got.DailyPeakEquityUSD != 9000 || got.DrawdownUSD != 0 || got.FlowAdjusted || got.NetCapitalUSD != 0 {
		t.Fatalf("first complete refresh %+v err=%v", got, err)
	}
	now = now.Add(time.Second)
	rows[1].AsOfMS = now.UnixMilli()
	rows[1].EquityUSD = 2000
	got, trip, err = s.EvaluateDrawdown(ctx, 8000, 0, rows)
	if err != nil || !trip || got.DrawdownUSD != 1000 || got.FlowAdjusted || got.NetCapitalUSD != 0 {
		t.Fatalf("unexplained decline %+v err=%v", got, err)
	}
}
