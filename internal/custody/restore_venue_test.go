package custody

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSignerRestoreVenueKeys(t *testing.T) {
	ctx := t.Context()
	src := recoveryFixture(t)
	for _, id := range []string{"primary", "other"} {
		if _, err := src.GenerateHyperliquidAgentKey(ctx, HyperliquidKeyRegisterRequest{AccountID: id, Network: "testnet"}); err != nil {
			t.Fatal(err)
		}
		if _, err := src.GenerateLighterAPIKey(ctx, LighterKeyRegisterRequest{AccountID: id, Network: "testnet", ApiKeyIndex: 3}); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"lighter_daily_usage", "hyperliquid_daily_usage"} {
		if _, err := src.db.ExecContext(ctx, "INSERT INTO "+table+" (account_id,day_utc,spent_micro_usd) VALUES('other','2026-01-01',1)"); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "snapshot.sqlite")
	if _, err := src.db.ExecContext(ctx, "VACUUM INTO ?", file); err != nil {
		t.Fatal(err)
	}
	master := bytes.Clone(src.masterKey)
	defer clear(master)
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := VerifyCustodySnapshotWithMasterKey(ctx, file, master)
	if err != nil || meta.HyperliquidKeys != 2 || meta.LighterKeys != 2 {
		t.Fatal("valid venue snapshot refused", err)
	}
	for name, stmt := range map[string]string{
		"hl missing":       "DELETE FROM hyperliquid_keys WHERE account_id='other'",
		"lt missing":       "DELETE FROM lighter_keys WHERE account_id='other'",
		"hl empty":         "UPDATE hyperliquid_keys SET key_ciphertext=x''",
		"hl wrong account": "UPDATE hyperliquid_keys SET account_id='moved'",
		"hl mismatch":      "UPDATE hyperliquid_keys SET agent_address=(SELECT agent_address FROM hyperliquid_keys WHERE account_id='other')",
		"lt damaged":       "UPDATE lighter_keys SET key_nonce=x'00'",
		"lt wrong account": "UPDATE lighter_keys SET account_id='moved'",
		"lt mismatch":      "UPDATE lighter_keys SET public_key_hex=(SELECT public_key_hex FROM lighter_keys WHERE account_id='other')",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cold.sqlite")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
			if err != nil {
				t.Fatal(err)
			}
			if name != "hl missing" && name != "lt missing" {
				stmt += " WHERE account_id='primary'"
			}
			res, err := db.ExecContext(ctx, stmt)
			if e := db.Close(); err != nil || e != nil {
				t.Fatal(err, e)
			}
			if count, err := res.RowsAffected(); err != nil || count != 1 {
				t.Fatal(count, err)
			}
			if _, err := VerifyCustodySnapshotWithMasterKey(ctx, path, master); err == nil {
				t.Error("accepted damaged venue credentials")
			}
		})
	}
}
