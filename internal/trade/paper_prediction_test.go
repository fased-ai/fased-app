package trade

import (
	"fmt"
	"sync"
	"testing"
)

func TestA5PaperLedger(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { s.Close() }()
	if _, e = s.ResetPaperAccount(ctx, 100); e != nil {
		t.Fatal(e)
	}
	buy := PaperPrediction{ID: "buy1", Terms: "a", Market: "a", Token: "1", Outcome: "YES", Side: "buy", Shares: 100000000, Cost: 60000000, Fee: 10000, Receipt: `{"id":"buy1"}`}
	if _, e = s.store.db.Exec("CREATE TRIGGER fail BEFORE UPDATE ON paper_account BEGIN SELECT RAISE(IGNORE); END"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.PostPaperPrediction(ctx, buy); e == nil {
		t.Fatal("cash write ignored")
	}
	if _, e = s.store.db.Exec("DROP TRIGGER fail"); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	results := make(chan PaperPrediction, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := buy
			p.ID = fmt.Sprint("buy", i)
			p.Receipt = fmt.Sprintf(`{"id":%q}`, p.ID)
			if _, e := s.PostPaperPrediction(ctx, p); e == nil {
				results <- p
			}
		}()
	}
	wg.Wait()
	close(results)
	if len(results) != 1 {
		t.Fatal("concurrent cash claims", len(results))
	}
	filled := <-results
	s.Close()
	s, e = NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	if raw, e := s.PostPaperPrediction(ctx, filled); e != nil || raw != filled.Receipt {
		t.Fatal(raw, e)
	}
	bad := filled
	bad.Terms = "b"
	if _, e = s.PostPaperPrediction(ctx, bad); e == nil {
		t.Fatal("reused changed terms")
	}
	check := func(want float64) {
		t.Helper()
		st, e := s.PaperStatement(ctx)
		if e != nil || st.Closing != want || st.Calculated != want || len(st.Issues) > 0 {
			t.Fatalf("%+v %v", st, e)
		}
	}
	check(39.99)
	sell := filled
	sell.ID = "sale"
	sell.Side = "sell"
	sell.Receipt = `{"id":"sale"}`
	sell.Token = "2"
	sell.Shares = 50000000
	sell.Cost = 35000000
	if _, e = s.PostPaperPrediction(ctx, sell); e == nil {
		t.Fatal("sold unrelated token")
	}
	sell.Token = "1"
	sell.Market = "other"
	if _, e = s.PostPaperPrediction(ctx, sell); e == nil {
		t.Fatal("sold unrelated market")
	}
	sell.Market = "a"
	if _, e = s.PostPaperPrediction(ctx, sell); e != nil {
		t.Fatal(e)
	}
	check(74.98)
	if _, e = s.ResetPaperAccount(ctx, 100); e != nil {
		t.Fatal(e)
	}
	check(100)
	sell.ID = "again"
	sell.Receipt = `{"id":"again"}`
	if _, e = s.PostPaperPrediction(ctx, sell); e == nil {
		t.Fatal("sold pre-reset inventory")
	}
	if _, e = s.PostPaperPrediction(ctx, filled); e == nil {
		t.Fatal("replayed old intent after reset")
	}
	check(100)
}

func TestA5PaperResetSkippedRetirement(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	open := func() *Service {
		t.Helper()
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	if _, err := s.ResetPaperAccount(ctx, 200); err != nil {
		t.Fatal(err)
	}
	buy := PaperPrediction{Terms: "terms", Market: "a", Token: "1", Outcome: "YES", Side: "buy", Shares: 100000000, Cost: 60000000, Fee: 10000}
	for _, id := range []string{"first", "second"} {
		buy.ID = id
		buy.Receipt = fmt.Sprintf(`{"id":%q}`, id)
		if _, err := s.PostPaperPrediction(ctx, buy); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.store.db.ExecContext(ctx, `CREATE TRIGGER skip_retirement BEFORE UPDATE OF retired ON paper_predictions
 WHEN OLD.id='second' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetPaperAccount(ctx, 300); err == nil {
		t.Error("reset accepted incomplete retirement")
	}
	check := func(want float64, n int) {
		t.Helper()
		st, err := s.PaperStatement(ctx)
		if err != nil || st.Closing != want || st.Calculated != want || len(st.Rows) != n || len(st.Issues) != 0 {
			t.Fatalf("unexpected statement %+v err=%v", st, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	check(79.98, 2)
	for _, id := range []string{"first", "second"} {
		if got, err := s.PaperPredictionReceipt(ctx, id, buy.Terms); err != nil || got != fmt.Sprintf(`{"id":%q}`, id) {
			t.Fatalf("lost receipt %s: %v", id, err)
		}
	}
	if _, err := s.store.db.ExecContext(ctx, "DROP TRIGGER skip_retirement"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetPaperAccount(ctx, 300); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	if _, err := s.PostPaperPrediction(ctx, buy); err == nil {
		t.Fatal("retired intent replayed")
	}
	sell := buy
	sell.ID, sell.Side, sell.Receipt = "sale", "sell", `{"id":"sale"}`
	if _, err := s.PostPaperPrediction(ctx, sell); err == nil {
		t.Fatal("sold retired inventory")
	}
	check(300, 0)
}

func TestA5PaperResetSkippedDelete(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.ResetPaperAccount(ctx, 200); err != nil {
		t.Fatal(err)
	}
	capital := 250.
	if _, err = s.UpdatePaperAccount(ctx, PaperAccountUpdate{InitialCapitalUSD: &capital}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.db.ExecContext(ctx, `CREATE TRIGGER skip_delete BEFORE DELETE ON paper_capital_changes
 WHEN OLD.capital=250 BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ResetPaperAccount(ctx, 300); err == nil {
		t.Error("accepted retained capital change")
	}
	st, err := s.PaperStatement(ctx)
	if err != nil || st.Closing != 250 || st.Calculated != 250 || len(st.Rows) != 1 || st.Rows[0].Cash != 50 {
		t.Fatalf("reset failed to roll back %+v err=%v", st, err)
	}
	if _, err = s.store.db.ExecContext(ctx, "DROP TRIGGER skip_delete"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ResetPaperAccount(ctx, 300); err != nil {
		t.Fatal(err)
	}
	st, err = s.PaperStatement(ctx)
	if err != nil || st.Closing != 300 || st.Calculated != 300 || len(st.Rows) != 0 {
		t.Fatalf("retry failed %+v err=%v", st, err)
	}
}

func TestA5PaperPostingReadback(t *testing.T) {
	for name, mutation := range map[string]string{
		"missing": "DELETE FROM paper_predictions WHERE id=NEW.id",
		"receipt": "UPDATE paper_predictions SET receipt='{}' WHERE id=NEW.id",
		"shares":  "UPDATE paper_predictions SET shares=shares+1 WHERE id=NEW.id",
		"basis":   "UPDATE paper_predictions SET basis_delta=0 WHERE id=NEW.id",
		"retired": "UPDATE paper_predictions SET retired=1 WHERE id=NEW.id",
		"cash":    "UPDATE paper_account SET cash_usd=cash_usd+1 WHERE id=1",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cfg := t.Context(), reservationConfig(t)
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { s.Close() }()
			if _, err = s.ResetPaperAccount(ctx, 100); err != nil {
				t.Fatal(err)
			}
			when := "AFTER INSERT ON paper_predictions"
			if name == "cash" {
				when = "AFTER UPDATE OF cash_usd ON paper_account WHEN NEW.cash_usd < 90 AND OLD.cash_usd=100"
			}
			if _, err = s.store.db.Exec("CREATE TRIGGER damage " + when + " BEGIN " + mutation + "; END"); err != nil {
				t.Fatal(err)
			}
			p := PaperPrediction{ID: "one", Terms: "terms", Market: "m", Token: "1", Outcome: "YES", Side: "buy", Shares: 100000000, Cost: 60000000, Fee: 10000, Receipt: `{"id":"one"}`}
			if _, err = s.PostPaperPrediction(ctx, p); err == nil {
				t.Error("accepted damaged posting")
			}
			s.Close()
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if raw, err := s.PaperPredictionReceipt(ctx, p.ID, p.Terms); err != nil || raw != "" {
				t.Fatalf("receipt survived rollback: %q %v", raw, err)
			}
			if st, err := s.PaperStatement(ctx); err != nil || st.Closing != 100 || st.Calculated != 100 || len(st.Issues) != 0 {
				t.Fatalf("cash after reopen %v %v", st.Closing, err)
			}
			if _, err = s.store.db.Exec("DROP TRIGGER damage"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if raw, err := s.PostPaperPrediction(ctx, p); err != nil || raw != p.Receipt {
					t.Fatal(raw, err)
				}
			}
			if st, err := s.PaperStatement(ctx); err != nil || st.Closing != 39.99 || st.Calculated != 39.99 || len(st.Issues) != 0 {
				t.Fatalf("cash after retry %v %v", st.Closing, err)
			}
		})
	}
}
