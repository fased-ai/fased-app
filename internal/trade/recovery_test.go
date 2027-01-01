package trade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
)

func TestLinkedTriggerRecovery(t *testing.T) {
	for _, tc := range []struct{ kind, leg string }{
		{TriggerKindOTOCO, "entry"}, {TriggerKindLadder, "ladder_rung_1_of_2"}, {TriggerKindGrid, "grid_buy_L1"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			svc, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			tr := SolanaTrigger{ID: "tr", Kind: tc.kind, Engine: TriggerEngineLocal, WalletID: "w", Cluster: "devnet", LastTxSignature: "sig", Status: TriggerStatusPaused, TriggeredLeg: tc.leg, InputMint: "A", OutputMint: "B", AmountHuman: "10", InputDecimals: 6, OutputDecimals: 6, LastGridIndex: 2, GridLevels: 4, LadderRungs: []TriggerRung{{AllocationPct: 50}, {AllocationPct: 50}}}
			if err = svc.store.saveSolanaTrigger(ctx, tr); err != nil {
				t.Fatal(err)
			}
			if err = svc.store.riskWrite(ctx, func(tx *sql.Tx) error { return claimAttempt(ctx, tx, "trigger:tr", "w", "solana", "B", "trigger", 1) }); err != nil {
				t.Fatal(err)
			}
			proof := CustodyReceipt{Wallet: "w", Cluster: "devnet", Entry: "entry", Signature: "sig", Status: StatusFilled}
			if err = svc.ReconcileCustody(ctx, proof); !errors.Is(err, ErrExecutionUncertain) {
				t.Fatal("accepted finality alone", err)
			}
			amt := "10"
			if tc.kind == TriggerKindLadder {
				amt = "5"
			}
			effect := Effect{Ref: VenueOrderRef{Venue: "solana", AccountID: "wallet:w", OrderID: "sig", Network: "devnet"}, ID: "sig", AtMS: 1700000000000, Postings: []Posting{{Asset: "A", Units: amt, From: "wallet:w", To: "chain"}, {Asset: "B", Units: "0.123456", From: "chain", To: "wallet:w"}}}
			wrong := effect
			wrong.Ref.Network = "mainnet-beta"
			if err = svc.RecordEffects(ctx, []Effect{wrong}); err != nil {
				t.Fatal(err)
			}
			if err = svc.ReconcileCustody(ctx, proof); !errors.Is(err, ErrExecutionUncertain) {
				t.Fatal("used wrong network", err)
			}
			bad := proof
			bad.Status = StatusCancelled
			if err = svc.ReconcileCustody(ctx, bad); !errors.Is(err, ErrExecutionUncertain) {
				t.Fatal("contradictory receipt released the hold", err)
			}
			// Interrupt the transaction between recording the balance evidence and
			// updating the trigger. Restart must use both saved facts without another RPC.
			if _, err = svc.store.db.Exec(`CREATE TRIGGER interrupt BEFORE UPDATE ON solana_triggers BEGIN SELECT RAISE(ABORT,'interrupted');END`); err != nil {
				t.Fatal(err)
			}
			if err = svc.RecordEffects(ctx, []Effect{effect}); err == nil {
				t.Fatal("fault did not interrupt settlement")
			}
			if _, err = svc.store.db.Exec("DROP TRIGGER interrupt"); err != nil {
				t.Fatal(err)
			}
			if n, err := svc.store.outstanding(ctx); err != nil || n != 1 {
				t.Fatal("hold missing after write fault", n, err)
			}
			svc.Close()
			svc, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			if n, err := svc.store.outstanding(ctx); err != nil || n != 0 {
				t.Errorf("restart did not finish saved terminal evidence %d %v", n, err)
			}
			for range 2 {
				if err = svc.ReconcileCustody(ctx, proof); err != nil {
					t.Fatal(err)
				}
			}
			got, err := svc.GetSolanaTrigger(ctx, "tr")
			if err != nil || got.Status != TriggerStatusPaused {
				t.Fatal("auto-rearmed", got.Status, err)
			}
			switch tc.kind {
			case TriggerKindLadder:
				if !got.LadderRungs[0].Filled || got.LadderRungs[1].Filled || got.LadderRungs[0].TxSignature != "sig" {
					t.Fatal(got.LadderRungs)
				}
			case TriggerKindGrid:
				if got.LastGridIndex != 1 || got.ExecutedSlices != 1 || got.FilledOutputAmountHuman != "0.123456" {
					t.Fatal(got)
				}
			case TriggerKindOTOCO:
				if got.FilledOutputAmountHuman != "0.123456" {
					t.Fatal(got)
				}
			}
			if n, err := svc.store.outstanding(ctx); err != nil || n != 0 {
				t.Fatal("reservation", n, err)
			}
			if tc.kind == TriggerKindOTOCO {
				st := TriggerStatusActive
				got, err = svc.UpdateSolanaTrigger(ctx, "tr", UpdateSolanaTriggerRequest{Status: &st})
				if err != nil || got.Status != TriggerStatusArmedExit {
					t.Fatal(got.Status, err)
				}
			}
		})
	}
}

func TestLinkedPartialExitRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	var seen []string
	cfg.OnVerifiedFill = func(_ context.Context, e Effect) bool { seen = append(seen, e.ID); return true }
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := OrderPlan{ID: "p", Venue: "hyperliquid", Symbol: "BTC", AccountID: "venue:w", ExecutionNetwork: "testnet", ExecutionMode: ExecutionModeLive, Strategy: StrategyBracket, Status: StatusActive, Side: SideBuy, VenueOrderID: "10", StopOrderID: "11", Quantity: 2, FilledQty: 2, TakeProfitLegs: []TakeProfitLeg{{SizePct: 50, VenueOrderID: "12"}, {SizePct: 50, VenueOrderID: "13"}}}
	if err = svc.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	fill := Effect{Ref: p.VenueOrderRef("12"), ID: "a", Side: SideSell, Quantity: "0.4", Price: "91", AtMS: 1700000000000}
	if err = svc.ReconcileFills(ctx, []Effect{fill}); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	svc, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	other := fill
	other.ID = "b"
	other.Quantity = "0.6"
	other.AtMS++
	for range 2 {
		if err = svc.ReconcileFills(ctx, []Effect{fill, other}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.store.getPlan(ctx, p.ID)
	if err != nil || got.Status != StatusActive || !got.TakeProfitLegs[0].Triggered || got.TakeProfitLegs[1].Triggered || got.FilledQty != 2 || len(seen) != 2 {
		t.Fatal(got.Status, got.TakeProfitLegs, got.FilledQty, seen, err)
	}
}

func TestFillDowntimeReplay(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "12", ExecutionNetwork: "testnet"}, nil
	}
	cfg.OnVerifiedFill = func(context.Context, Effect) bool { return false }
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.SubmitOrder(ctx, reservationOrder())
	if err != nil {
		t.Fatal(err)
	}
	f := Effect{ID: "a", Ref: p.VenueOrderRef("12"), Side: SideBuy, Price: "100", Quantity: "1", AtMS: svc.now().UnixMilli()}
	if err = svc.ReconcileFills(ctx, []Effect{f}); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	var seen int
	cfg.OnVerifiedFill = func(context.Context, Effect) bool { seen++; return true }
	for range 2 {
		svc, err = NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		svc.Close()
	}
	if seen != 1 {
		t.Fatal("pending delivery count", seen)
	}
}

func BenchmarkPendingFillRestartPage(b *testing.B) {
	svc, err := NewService(Config{DataDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer svc.Close()
	var events []Effect
	for i := 1; i <= 100; i++ {
		ref := VenueOrderRef{Venue: "hyperliquid", Network: "testnet", Symbol: "BTC", OrderID: strconv.Itoa(i), AccountID: "venue:one"}
		events = append(events, Effect{Ref: ref, ID: ref.OrderID, Side: SideBuy, Price: "99", Quantity: "1", AtMS: 1700000000000})
	}
	if err = svc.RecordEffects(b.Context(), events); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := svc.RecoverPendingFills(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

func TestStep312MissedPaper(t *testing.T) {
	ctx := t.Context()
	var seen []PaperFill
	ready := false
	cfg := Config{DataDir: t.TempDir(), OnPaperFill: func(_ context.Context, f PaperFill) error {
		if !ready {
			return errors.New("unattached")
		}
		seen = append(seen, f)
		return nil
	}}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	f := PaperFill{ID: "pf-missed", CreatedAt: 1700000000}
	if err = s.store.appendPaperFill(ctx, f, true, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// A task can accept before the delivery marker commits. Retrying must
	// preserve the receipt identity, never reconstruct execution authority.
	if _, err = s.store.db.Exec("CREATE TRIGGER refuse_ack BEFORE UPDATE OF task_pending ON paper_fills BEGIN SELECT RAISE(ABORT,'write failed'); END"); err != nil {
		t.Fatal(err)
	}
	ready = true
	if err = s.RecoverPendingFills(ctx); err == nil || len(seen) != 1 || !seen[0].Recovered || seen[0].ID != f.ID {
		t.Fatal("lost unacknowledged receipt", err, seen)
	}
	if _, err = s.store.db.Exec("DROP TRIGGER refuse_ack"); err != nil {
		t.Fatal(err)
	}
	seen = nil

	if err = s.RecoverPendingFills(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.RecoverPendingFills(ctx); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || !seen[0].Recovered || seen[0].ID != f.ID || seen[0].CreatedAt != f.CreatedAt {
		t.Fatalf("missed paper receipt on restart: %+v", seen)
	}
}

func TestStep312PaperHistoryMigration(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.store.appendPaperFill(ctx, PaperFill{ID: "pf-legacy", CreatedAt: 1700000000}, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.db.Exec("DROP INDEX paper_pending; ALTER TABLE paper_fills DROP COLUMN task_pending; ALTER TABLE paper_fills DROP COLUMN pending_close"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.OnPaperFill = func(context.Context, PaperFill) error { t.Fatal("replayed legacy paper history"); return nil }
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fills, err := s.store.listPaperFills(ctx, 5)
	if err != nil || len(fills) != 1 || fills[0].ID != "pf-legacy" {
		t.Fatal("lost paper history", err, fills)
	}
}

// Measure the indexed lookup and commit separately from the task runner.
func BenchmarkPendingPaperAck(b *testing.B) {
	s, err := NewService(Config{DataDir: b.TempDir(), OnPaperFill: func(context.Context, PaperFill) error { return nil }})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	ctx := b.Context()
	if err = s.store.appendPaperFill(ctx, PaperFill{ID: "pf-bench", CreatedAt: 1700000000}, false, nil); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		if _, err = s.store.db.ExecContext(ctx, "UPDATE paper_fills SET task_pending=1 WHERE id='pf-bench'"); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err = s.RecoverPendingFills(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func TestBlock3CancelPartialAndLateFill(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	calls := []string{}
	cfg.LiveCanceler = func(_ context.Context, p OrderPlan) error { calls = append(calls, p.VenueOrderID); return nil }
	cfg.OnVerifiedFill = func(context.Context, Effect) bool { return true }
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := stopTestPlan()
	p.Strategy, p.Side, p.Quantity = StrategyBracket, SideBuy, 1
	p.VenueOrderIDs = []string{"1", "2", "3"}
	p.StopOrderID = "2"
	p.TakeProfitLegs = []TakeProfitLeg{{VenueOrderID: "3", SizePct: 100}}
	if err = s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	fill := Effect{ID: "first", Ref: p.VenueOrderRef("1"), Side: SideBuy, Quantity: "0.25", Price: "100", AtMS: s.now().UnixMilli()}
	if err = s.ReconcileFills(ctx, []Effect{fill}); err != nil {
		t.Fatal(err)
	}
	got, err := s.CancelPlan(ctx, p.ID)
	if err != nil || got.FilledQty != 0.25 || len(calls) != 1 || calls[0] != "1" {
		t.Errorf("cancel %v, filled %v, err %v", calls, got.FilledQty, err)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fill.ID = "late"
	fill.AtMS++
	if err = s.ReconcileFills(ctx, []Effect{fill, fill}); err != nil {
		t.Fatal(err)
	}
	got, err = s.store.getPlan(ctx, p.ID)
	if err != nil || got.FilledQty != 0.5 || got.Status != StatusCancelled {
		t.Fatalf("late fill %v %v %v", got.FilledQty, got.Status, err)
	}
	fill.ID, fill.Side, fill.Quantity, fill.Ref = "tp", SideSell, "0.10", p.VenueOrderRef("3")
	if err = s.ReconcileFills(ctx, []Effect{fill, fill}); err != nil {
		t.Fatal(err)
	}
	got, err = s.store.getPlan(ctx, p.ID)
	var proof struct{ ChildFills map[string]float64 }
	data, _ := json.Marshal(got)
	if err != nil || json.Unmarshal(data, &proof) != nil || proof.ChildFills["3"] != 0.1 || got.FilledQty != .5 {
		t.Errorf("missing child evidence: %v %v", proof, err)
	}
}

func TestBlock3TriggerLinks(t *testing.T) {
	for _, v := range []string{"hyperliquid", "lighter"} {
		t.Run(v, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			delivered := 0
			cfg.OnVerifiedFill = func(context.Context, Effect) bool { delivered++; return true }
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			p := stopTestPlan()
			p.Strategy, p.Venue, p.Status, p.Side, p.Quantity, p.FilledQty = StrategyLimit, v, StatusFilled, SideBuy, 1, 1
			p.StopPrice, p.TargetPrice, p.StopOrderID = 90, 110, "2"
			p.CreatedAt = s.now().Unix() - 15
			p.VenueOrderIDs = []string{"1", "2", "3"}
			oid := "3"
			if v == "lighter" {
				p.VenueAccountIndex = 530
				oid = "9"
			}
			if err = s.store.savePlan(ctx, p); err != nil {
				t.Fatal(err)
			}
			ev := Effect{ID: "tp", Ref: p.VenueOrderRef(oid), Side: SideSell, Quantity: "1", Price: "109", AtMS: s.now().UnixMilli()}
			if err = s.ReconcileFills(ctx, []Effect{ev}); err != nil {
				t.Fatal(err)
			}
			reduce := true
			r := VenueReceipt{ExitKind: "tp", TriggerPrice: 110, Ref: ev.Ref, ClientID: "3", Side: SideSell, Quantity: 1, Filled: 1, Status: StatusFilled, ReduceOnly: &reduce, At: s.now().Unix(), CreatedAt: p.CreatedAt}
			for _, change := range []func(*VenueReceipt){func(r *VenueReceipt) { r.Ref.AccountID = "other" }, func(r *VenueReceipt) { r.Side = SideBuy }, func(r *VenueReceipt) { r.Quantity = 2 }, func(r *VenueReceipt) { r.ReduceOnly = nil }, func(r *VenueReceipt) { r.TriggerPrice++ }, func(r *VenueReceipt) { r.ExitKind = "sl" }} {
				bad := r
				change(&bad)
				s.ReconcileVenueReceipt(ctx, bad)
			}
			if delivered != 0 {
				t.Fatal("wrong receipt delivered")
			}
			s.ReconcileVenueReceipt(ctx, r)
			s.ReconcileVenueReceipt(ctx, r)
			got, err := s.store.getPlan(ctx, p.ID)
			if err != nil || delivered != 1 || got.ChildFills[oid] != 1 || got.VenueOrderID != "1" || got.FilledQty != 1 {
				t.Fatalf("linked=%v delivered=%d error=%v", got.ChildFills, delivered, err)
			}
		})
	}
}

func TestBlock3SingleTargetEntry(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	delivered := 0
	cfg.OnVerifiedFill = func(context.Context, Effect) bool { delivered++; return true }
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := stopTestPlan()
	p.Strategy, p.Venue, p.Side, p.Quantity, p.EntryPrice, p.TargetPrice, p.VenueAccountIndex = StrategyLimit, "lighter", SideBuy, 1, 100, 110, 530
	p.CreatedAt = s.now().Unix()
	p.VenueOrderIDs = []string{"1", "2", "3", "9"}
	p.VenueOrderID, p.ClientOrderID, p.StopOrderID = "9", "1", "2"
	p.ReplacedOrderIDs = map[string]string{"1": "9"}
	p.TakeProfitLegs = []TakeProfitLeg{{Price: 110, SizePct: 100, VenueOrderID: "3"}}
	p.PendingQty, p.PendingSide = 1, SideBuy
	r := VenueReceipt{Ref: p.VenueOrderRef("9"), Side: SideBuy, Status: StatusFilled, Filled: 1}
	_, ok := p.applyObservation(r, p.CreatedAt)
	if !ok || p.VenueOrderID != "9" || p.Status != StatusFilled {
		t.Errorf("single target stranded parent %q %s", p.VenueOrderID, p.Status)
	}
	p.Status, p.VenueOrderID = StatusActive, ""
	if err := s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	e := Effect{ID: "entry", Ref: r.Ref, Side: SideBuy, Quantity: "1", Price: "99", AtMS: (p.CreatedAt - 3) * 1000}
	if err := s.ReconcileFills(ctx, []Effect{e}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverPendingFills(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := s.store.getPlan(ctx, p.ID)
	if err != nil || got.Status != StatusFilled || got.VenueOrderID != "9" || delivered != 1 || got.AvgFillPrice != 99 || got.ReceiptVolume != 100 {
		t.Fatalf("replay %s order=%q delivered=%d avg=%v volume=%v err=%v", got.Status, got.VenueOrderID, delivered, got.AvgFillPrice, got.ReceiptVolume, err)
	}
}

func TestBlock3ProtectedReceiptDirection(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := stopTestPlan()
	p.Strategy, p.Venue, p.Side, p.Quantity, p.VenueAccountIndex = StrategyLimit, "lighter", SideBuy, 1, 530
	p.VenueOrderIDs = []string{"1", "2", "3"}
	p.StopOrderID = "2"
	p.TakeProfitLegs = []TakeProfitLeg{{Price: 110, SizePct: 100, VenueOrderID: "3"}}
	if err := s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"2", "3", "1"} {
		reduce := id == "1"
		side := SideSell
		if reduce {
			side = SideBuy
		}
		r := VenueReceipt{Ref: p.VenueOrderRef(id), Side: side, Quantity: 1, Filled: 1, Status: StatusFilled, ReduceOnly: &reduce}
		if s.ReconcileVenueReceipt(ctx, r) != 0 {
			t.Errorf("leg %s accepted conflicting reduce-only flag", id)
		}
		if id != "1" {
			reduce = true
			r.Side = SideBuy
			if s.ReconcileVenueReceipt(ctx, r) != 0 {
				t.Errorf("exit %s accepted the opening side", id)
			}
		}
	}
	got, err := s.store.getPlan(ctx, p.ID)
	if err != nil || got.Status != StatusActive || got.FilledQty != 0 {
		t.Fatal("conflicting receipts changed plan", err)
	}
	reduce := false
	if s.ReconcileVenueReceipt(ctx, VenueReceipt{Ref: p.VenueOrderRef("1"), Side: SideBuy, Quantity: 1, Filled: 1, Status: StatusFilled, ReduceOnly: &reduce}) != 1 {
		t.Fatal("valid protected entry refused")
	}
	p.ID = "second"
	if err := s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	reduce = true
	if s.ReconcileVenueReceipt(ctx, VenueReceipt{Ref: p.VenueOrderRef("2"), Side: SideSell, Quantity: 1, Status: StatusCancelled, ReduceOnly: &reduce}) != 1 {
		t.Fatal("valid protective cancellation refused")
	}
}

func TestReviewedPaperHistoryNeverDispatches(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "12", ExecutionNetwork: "testnet"}, nil
	}
	cfg.OnVerifiedFill = func(context.Context, Effect) bool { t.Fatal("historical delivery"); return true }
	cfg.ReviewedHistory = PaperHistory{orders: map[string]bool{"12": true}}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	p, err := svc.SubmitOrder(ctx, reservationOrder())
	if err != nil {
		t.Fatal(err)
	}
	f := Effect{ID: "a", Ref: p.VenueOrderRef("12"), Side: SideBuy, Price: "100", Quantity: "1", AtMS: svc.now().UnixMilli()}
	if err = svc.RecordEffects(ctx, []Effect{f}); err != nil {
		t.Fatal(err)
	}
	if err = svc.RecoverPendingFills(ctx); err != nil {
		t.Fatal(err)
	}
	if err = svc.replayOrderFills(ctx, f.Ref, false); err != ErrExecutionUncertain {
		t.Fatal(err)
	}
	var count int
	if err = svc.store.db.QueryRow("SELECT count(*) FROM trade_effects WHERE delivered=0").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
