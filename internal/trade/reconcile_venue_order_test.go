package trade

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func TestReconcileLiveVenueOrderTerminalAndModify(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		LiveExecutor: func(_ context.Context, _ OrderRequest, refPrice float64) (LiveExecReceipt, error) {
			return LiveExecReceipt{ExecutionNetwork: "mainnet", VenueOrderID: "99001122", FilledPrice: refPrice, Immediate: false}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	plan, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:         "hyperliquid",
		Symbol:        "BTC",
		Side:          SideBuy,
		Strategy:      StrategyLimit,
		Quantity:      0.001,
		EntryPrice:    45000,
		ExecutionMode: ExecutionModeLive,
		AccountID:     "venue:ven_test",
	})
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if plan.Status != StatusActive || plan.VenueOrderID != "99001122" {
		t.Fatalf("unexpected initial plan: %+v", plan)
	}

	if n := svc.SyncVenueOrderModified(ctx, plan.VenueOrderRef("99001122"), "99001199", 45500, 0.0012); n != 1 {
		t.Fatalf("expected 1 modified plan, got %d", n)
	}
	snap, err := svc.GetSnapshot(ctx)
	if err != nil || len(snap.Plans) != 1 || snap.Plans[0].VenueOrderID != "99001199" || snap.Plans[0].EntryPrice != 45500 {
		t.Fatalf("unexpected plan after SyncVenueOrderModified: %+v err=%v", snap.Plans, err)
	}

	if n := svc.MarkVenueOrderTerminal(ctx, plan.VenueOrderRef("99001199"), StatusCancelled); n != 1 {
		t.Fatalf("expected 1 cancelled plan, got %d", n)
	}
	snap, _ = svc.GetSnapshot(ctx)
	if snap.Plans[0].Status != StatusCancelled {
		t.Fatalf("expected plan status cancelled, got %q", snap.Plans[0].Status)
	}
}

func TestVenueOrderIdentity(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	open := func() *Service {
		s, err := NewService(Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	svc := open()
	defer func() { _ = svc.Close() }()
	plan := func(id, oid string) OrderPlan {
		return OrderPlan{ExecutionNetwork: "mainnet", ID: id, Venue: "hyperliquid", MarketVenue: "hyperliquid", Symbol: "BTC", AccountID: "venue:A", Strategy: StrategyLimit, Side: SideBuy, Status: StatusActive, ExecutionMode: ExecutionModeLive, VenueOrderID: oid, VenueOrderIDs: []string{oid}, EntryPrice: 100, Quantity: 3, UpdatedAt: 1}
	}
	save := func(t *testing.T, p OrderPlan) {
		t.Helper()
		if err := svc.store.savePlan(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	read := func(t *testing.T, id string) OrderPlan {
		t.Helper()
		p, err := svc.store.getPlan(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for i, tc := range []struct {
		name   string
		change func(*OrderPlan)
	}{
		{"other account", func(p *OrderPlan) { p.AccountID = "venue:B" }},
		{"same account other network", func(p *OrderPlan) { p.ExecutionNetwork = "testnet" }},
		{"other venue", func(p *OrderPlan) { p.Venue = "lighter"; p.MarketVenue = "lighter" }},
		{"other subaccount", func(p *OrderPlan) { p.VaultAddress = "0x1111111111111111111111111111111111111111" }},
		{"other market", func(p *OrderPlan) { p.Symbol = "ETH" }},
		{"ambiguous", func(p *OrderPlan) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oid := fmt.Sprint(42 + i)
			a, b := plan("a"+oid, oid), plan("b"+oid, oid)
			tc.change(&b)
			save(t, a)
			save(t, b)
			if n := svc.SyncVenueOrderModified(ctx, VenueOrderRef{OrderID: oid}, "new"+oid, 101, 2); n != 0 {
				t.Errorf("unbound modify changed %d plans", n)
			}
			if !reflect.DeepEqual(read(t, a.ID), a) || !reflect.DeepEqual(read(t, b.ID), b) {
				t.Error("ambiguous modify mutated storage")
			}
			save(t, a)
			save(t, b)
			if n := svc.MarkVenueOrderTerminal(ctx, VenueOrderRef{OrderID: oid}, StatusFilled); n != 0 {
				t.Errorf("unbound fill changed %d plans", n)
			}
			if !reflect.DeepEqual(read(t, a.ID), a) || !reflect.DeepEqual(read(t, b.ID), b) {
				t.Error("ambiguous fill mutated storage")
			}
			ref := a.VenueOrderRef(oid)
			if tc.name == "ambiguous" {
				if svc.SyncVenueOrderModified(ctx, ref, "new"+oid, 101, 2) != 0 || svc.MarkVenueOrderTerminal(ctx, ref, StatusFilled) != 0 || !reflect.DeepEqual(read(t, a.ID), a) || !reflect.DeepEqual(read(t, b.ID), b) {
					t.Fatal("duplicate identity mutated storage")
				}
				return
			}
			if svc.SyncVenueOrderModified(ctx, ref, "new"+oid, 101, 2) != 1 || svc.MarkVenueOrderTerminal(ctx, a.VenueOrderRef("new"+oid), StatusFilled) != 1 {
				t.Fatal("scoped events missed target")
			}
			if read(t, a.ID).Status != StatusFilled || !reflect.DeepEqual(read(t, b.ID), b) {
				t.Fatal("scoped events crossed identity")
			}

		})
	}
	t.Run("repeated modify and stale events after restart", func(t *testing.T) {
		p := plan("replace", "71")
		p.FilledQty = 1
		save(t, p)
		if svc.SyncVenueOrderModified(ctx, p.VenueOrderRef("71"), "72", 102, 2) != 1 || svc.SyncVenueOrderModified(ctx, p.VenueOrderRef("72"), "73", 104, 2) != 1 {
			t.Fatal("replacement failed")
		}
		if err := svc.Close(); err != nil {
			t.Fatal(err)
		}
		svc = open()
		before := read(t, p.ID)
		if !slices.Equal(uniquePlanVenueOrderIDs(before), []string{"73"}) {
			t.Error("replaced IDs still eligible for cancellation")
		}
		if !slices.Contains(before.VenueOrderIDs, "71") || !slices.Contains(before.VenueOrderIDs, "72") || before.VenueOrderID != "73" || before.FilledQty != 1 {
			t.Errorf("lost identity or partial fill: %v %v", before.VenueOrderIDs, before.FilledQty)
		}
		if svc.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("71"), StatusCancelled) != 0 || svc.SyncVenueOrderModified(ctx, p.VenueOrderRef("72"), "73", 102, 3) != 0 || !reflect.DeepEqual(before, read(t, p.ID)) {
			t.Error("stale event mutated replacement")
		}
	})
	t.Run("modify only the second take profit", func(t *testing.T) {
		p := plan("legs", "81")
		p.StopOrderID = "83"
		p.VenueOrderIDs = []string{"81", "82", "83"}
		p.TakeProfitLegs = []TakeProfitLeg{{VenueOrderID: "81", Price: 110, SizePct: 50}, {VenueOrderID: "82", Price: 120, SizePct: 50}}
		save(t, p)
		if svc.SyncVenueOrderModified(ctx, p.VenueOrderRef("82"), "84", 123, 1.5) != 1 {
			t.Fatal("modify missed leg")
		}
		got := read(t, p.ID)
		if got.TakeProfitLegs[1].VenueOrderID != "84" || got.TakeProfitLegs[1].Price != 123 || got.EntryPrice != 100 || got.Quantity != 3 || got.StopOrderID != "83" || got.TakeProfitLegs[0] != p.TakeProfitLegs[0] {
			t.Errorf("wrong leg or parent changed: %+v", got.TakeProfitLegs)
		}
		if svc.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("82"), StatusFilled) != 0 || svc.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("84"), StatusFilled) != 1 || svc.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("84"), StatusFilled) != 0 {
			t.Error("replacement fill must apply exactly once")
		}
	})
	t.Run("ambiguous legs", func(t *testing.T) {
		p := plan("duplicate", "91")
		p.TakeProfitLegs = []TakeProfitLeg{{VenueOrderID: "91"}, {VenueOrderID: "91"}}
		save(t, p)
		if svc.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("91"), StatusFilled) != 0 || !reflect.DeepEqual(read(t, p.ID), p) {
			t.Fatal("duplicate leg ID must fail closed")
		}
	})
	t.Run("missing network and simulated orders", func(t *testing.T) {
		p := plan("unbound", "96")
		p.ExecutionNetwork = ""
		save(t, p)
		ref := p.VenueOrderRef("96")
		ref.Network = "mainnet"
		if svc.MarkVenueOrderTerminal(ctx, ref, StatusFilled) != 0 {
			t.Fatal("chart feed must not substitute for execution network")
		}
		p.ExecutionNetwork = "mainnet"
		p.Simulated = true
		save(t, p)
		if svc.MarkVenueOrderTerminal(ctx, ref, StatusFilled) != 0 || !reflect.DeepEqual(p, read(t, p.ID)) {
			t.Fatal("paper plan was mutated")
		}
	})
	t.Run("replacement collision with another active order", func(t *testing.T) {
		p := plan("from", "97")
		other := plan("to", "98")
		save(t, p)
		save(t, other)
		if svc.SyncVenueOrderModified(ctx, p.VenueOrderRef("97"), "98", 150, 1) != 0 || !reflect.DeepEqual(read(t, p.ID), p) || !reflect.DeepEqual(read(t, other.ID), other) {
			t.Fatal("replacement collided with another order")
		}
	})
	t.Run("Lighter account index", func(t *testing.T) {
		a, b := plan("lt1", "99"), plan("lt2", "99")
		a.Venue = "lighter"
		b.Venue = "lighter"
		a.VenueAccountIndex = 1
		b.VenueAccountIndex = 2
		save(t, a)
		save(t, b)
		if svc.MarkVenueOrderTerminal(ctx, b.VenueOrderRef("99"), StatusCancelled) != 1 || read(t, b.ID).Status != StatusCancelled || !reflect.DeepEqual(read(t, a.ID), a) {
			t.Fatal("cancellation crossed account index")
		}
	})
	t.Run("plan 201", func(t *testing.T) {
		p := plan("oldest", "1000")
		save(t, p)
		for i := 1; i <= 200; i++ {
			q := plan(fmt.Sprint("later", i), fmt.Sprint(1000+i))
			q.UpdatedAt = int64(i + 1)
			save(t, q)
		}
		if svc.SyncVenueOrderModified(ctx, p.VenueOrderRef("1000"), "1201", 102, 2) != 1 {
			t.Error("modify missed plan outside display page")
		}
		if svc.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("1201"), StatusFilled) != 1 || read(t, p.ID).Status != StatusFilled {
			t.Error("fill missed plan outside display page")
		}
	})
}
