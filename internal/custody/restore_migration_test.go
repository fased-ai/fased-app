package custody

import (
	"strings"
	"testing"
)

func TestSignerRestoreMigrationFailures(t *testing.T) {
	for _, tc := range []struct{ stage, fault, repair string }{
		{"lighter_keys", "DROP TABLE lighter_keys; CREATE INDEX lighter_keys ON signer_meta(id)", "DROP INDEX lighter_keys"},
		{"lighter_daily_usage", "DROP TABLE lighter_daily_usage; CREATE INDEX lighter_daily_usage ON signer_meta(id)", "DROP INDEX lighter_daily_usage"},
		{"user_version", "PRAGMA query_only=ON", "PRAGMA query_only=OFF"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			s := recoveryFixture(t)
			ctx := t.Context()
			s.mu.Lock()
			defer s.mu.Unlock()
			s.db.SetMaxOpenConns(1)
			exec := func(stmt string) {
				t.Helper()
				if _, err := s.db.ExecContext(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			exec("PRAGMA user_version=4; " + tc.fault)
			err := s.initSignerMetaLocked(ctx)
			if err == nil || !strings.Contains(err.Error(), tc.stage) {
				t.Errorf("expected failure at %s, got %v", tc.stage, err)
			}
			if v, err := signerSchema(ctx, s.db); err != nil || v != 4 {
				t.Errorf("failed migration version %d, err %v", v, err)
			}
			exec(tc.repair)
			if err := s.initSignerMetaLocked(ctx); err != nil {
				t.Fatal(err)
			}
			if v, err := signerSchema(ctx, s.db); err != nil || v != 5 {
				t.Fatalf("repaired migration version %d, err %v", v, err)
			}
			if _, err := s.db.ExecContext(ctx, "SELECT account_id FROM lighter_keys UNION ALL SELECT account_id FROM lighter_daily_usage"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
