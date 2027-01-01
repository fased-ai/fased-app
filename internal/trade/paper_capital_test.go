package trade

import (
	"testing"
)

func TestA7PostedPaperCapital(t *testing.T) {
	for name, fault := range map[string]string{
		"ignored":   "BEFORE INSERT ON paper_capital_changes BEGIN SELECT RAISE(IGNORE); END",
		"duplicate": "AFTER INSERT ON paper_capital_changes BEGIN INSERT INTO paper_capital_changes(created_at,previous,capital) VALUES(NEW.created_at,NEW.previous,NEW.capital); END",
		"changed":   "AFTER INSERT ON paper_capital_changes BEGIN UPDATE paper_capital_changes SET capital=NEW.capital+1 WHERE id=NEW.id; END",
		"cash":      "AFTER INSERT ON paper_capital_changes BEGIN UPDATE paper_account SET cash_usd=cash_usd+1; END",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if s != nil {
					s.Close()
				}
			}()
			before, err := s.store.getPaperAccount(ctx)
			if err != nil {
				t.Fatal(err)
			}
			change := before.InitialCapitalUSD + 25.000001
			upd := PaperAccountUpdate{InitialCapitalUSD: &change}
			if _, err = s.store.db.ExecContext(ctx, "CREATE TRIGGER fault "+fault); err != nil {
				t.Fatal(err)
			}
			if _, err = s.UpdatePaperAccount(ctx, upd); err == nil {
				t.Error("accepted inconsistent principal receipt")
			}
			if _, err = s.store.db.ExecContext(ctx, "DROP TRIGGER fault"); err != nil {
				t.Fatal(err)
			}
			reopen := func() {
				t.Helper()
				if err = s.Close(); err != nil {
					t.Fatal(err)
				}
				s, err = NewService(cfg)
				if err != nil {
					t.Fatal(err)
				}
			}
			reopen()
			statement, err := s.PaperStatement(ctx)
			if err != nil || statement.Closing != before.CashUSD || len(statement.Rows) != 0 {
				t.Fatal("partial posting survived", statement, err)
			}
			if _, err = s.UpdatePaperAccount(ctx, upd); err != nil {
				t.Fatal(err)
			}
			reopen()
			if _, err = s.UpdatePaperAccount(ctx, upd); err != nil {
				t.Fatal(err)
			}
			change = before.InitialCapitalUSD - 5
			if _, err = s.UpdatePaperAccount(ctx, upd); err != nil {
				t.Fatal(err)
			}
			reopen()
			statement, err = s.PaperStatement(ctx)
			if err != nil || statement.Closing != before.CashUSD-5 || len(statement.Issues) != 0 || len(statement.Rows) != 2 || statement.Rows[0].Cash != 25.000001 || statement.Rows[1].Cash != -30.000001 {
				t.Fatal(statement, err)
			}
		})
	}
}
