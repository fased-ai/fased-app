package custody

import "testing"

func retiredIDFixture(t *testing.T) *Service {
	t.Helper()
	dst := recoveryFixture(t)
	dst.mu.Lock()
	defer dst.mu.Unlock()
	if err := dst.appendAuditLocked(t.Context(), "1-restored", "wallet_removed", "owner", "reserved identity", ""); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestHDRecoveryAuditAtomic(t *testing.T) {
	ctx := t.Context()
	raw := extendedArchive(t, 6)
	for _, tc := range []struct{ name, change string }{
		{"truncated", "DELETE FROM audit_log"},
		{"changed anchor", "UPDATE signer_meta SET audit_anchor_mac='bad'"},
		{"lost audit", "CREATE TRIGGER lost BEFORE INSERT ON audit_log BEGIN SELECT RAISE(IGNORE); END"},
		{"lost anchor", "CREATE TRIGGER lost BEFORE UPDATE OF audit_count ON signer_meta BEGIN SELECT RAISE(IGNORE); END"},
		{"lost key", "CREATE TRIGGER lost BEFORE INSERT ON wallet_keys BEGIN SELECT RAISE(IGNORE); END"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := retiredIDFixture(t)
			var err error
			if _, err = dst.db.Exec(tc.change); err != nil {
				t.Fatal(err)
			}
			if _, _, err = dst.ImportEncryptedHDRootRecovery(ctx, raw, recoveryFixturePass, "Restored", 0, "", recoveryFixtureRPC); err == nil {
				t.Error("restore accepted incomplete evidence")
			}
			var n int
			if err = dst.db.QueryRow("SELECT (SELECT count(*) FROM hd_roots)+(SELECT count(*) FROM wallets)+(SELECT count(*) FROM wallet_keys)+(SELECT count(*) FROM audit_log WHERE wallet_id!='1-restored')").Scan(&n); err != nil || n != 0 {
				t.Fatal("partial import survived", n, err)
			}
		})
	}
	dst := retiredIDFixture(t)
	_, rows, err := dst.ImportEncryptedHDRootRecovery(ctx, raw, recoveryFixturePass, "Restored", 0, "", recoveryFixtureRPC)
	if err != nil || len(rows) != 6 || rows[0].ID != "1-restored-2" {
		t.Fatal("retired identity reused", err)
	}
	if n, err := dst.VerifyAuditChain(ctx); err != nil || n != 7 {
		t.Fatal("audit chain", n, err)
	}
}

func TestHDRecoveryPartialBatchRollback(t *testing.T) {
	ctx := t.Context()
	dst := retiredIDFixture(t)
	raw := extendedArchive(t, 65)
	if _, err := dst.db.Exec(`CREATE TRIGGER stop_last BEFORE INSERT ON audit_log
 WHEN NEW.wallet_id='65-restored' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dst.ImportEncryptedHDRootRecovery(ctx, raw, recoveryFixturePass, "Restored", 0, "", recoveryFixtureRPC); err == nil {
		t.Fatal("missing final audit entry accepted")
	}
	cfg := dst.cfg
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if n, err := reopened.VerifyAuditChain(ctx); err != nil || n != 1 {
		t.Fatal("previous chain changed", n, err)
	}
	var n int
	if err := reopened.db.QueryRow("SELECT (SELECT count(*) FROM hd_roots)+(SELECT count(*) FROM wallets)+(SELECT count(*) FROM wallet_keys)").Scan(&n); err != nil || n != 0 {
		t.Fatal("first batch survived rollback", n, err)
	}
}
