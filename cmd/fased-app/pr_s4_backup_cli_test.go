package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
)

type backupTestKeyring struct{}

func (backupTestKeyring) Key(context.Context, string, bool) ([]byte, error) {
	return bytes.Repeat([]byte{23}, 32), nil
}

func TestPRS4CLIFullEncryptedBackupVerifyRestoreAndLockGuard(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	cli := backupCLI{signer: custody.Config{KEKSource: backupTestKeyring{}, RequireOSKEK: true}}
	ctx := context.Background()
	srcData := filepath.Join(t.TempDir(), "src-data")
	srcSigner := filepath.Join(t.TempDir(), "src-signer")
	if err := core.EnsurePrivateDirectory(srcData); err != nil {
		t.Fatal(err)
	}
	if err := core.EnsurePrivateDirectory(srcSigner); err != nil {
		t.Fatal(err)
	}
	st, err := core.OpenStore(srcData)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	genesis := ownerSetupRoundTripper(func(r *http.Request) (*http.Response, error) {
		var req struct{ Method string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "getGenesisHash" {
			return nil, http.ErrNotSupported
		}
		body := `{"jsonrpc":"2.0","id":1,"result":"` + custody.SolanaDevnetGenesis + `"}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	cs, err := custody.NewService(custody.Config{DataDir: srcSigner, KEKSource: backupTestKeyring{}, RequireOSKEK: true, RPCTransport: genesis})
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeWallet(ctx, "CLITrader1", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	before, err := cs.VerifyAuditChain(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = cs.Close()

	sourceConfig, err := json.Marshal(serverConfig{SignerDataDir: srcSigner, DataDir: srcData})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(srcData, serverConfigFile), sourceConfig, 0600); err != nil {
		t.Fatal(err)
	}
	// Seed a non-secret user JSON file to prove full coverage.
	if err := os.WriteFile(filepath.Join(srcData, "address-book.json"), []byte(`{"entries":[{"name":"alice"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	instance := readCoreInstanceIDOffline(ctx, filepath.Join(srcData, "core.sqlite"))
	if instance == "" {
		t.Fatal("missing fixture instance")
	}
	roles := []byte(`{"Instance":"` + instance + `","Roles":{"chat":{"connectionRef":"selected","model":"local"},"fast":{"ask":true},"deep":{"ask":true}}}`)
	if err := os.WriteFile(filepath.Join(srcData, "ai-roles.json"), roles, 0600); err != nil {
		t.Fatal(err)
	}

	factor := filepath.Join(t.TempDir(), "signer.key")
	if err := cli.command("backup", []string{"signer-key", "--signer-data-dir", srcSigner, "--out", factor}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	// 1. CLI `backup --full --generate-recovery-key` writes .fasedbackup.
	archivePath := filepath.Join(t.TempDir(), "full-cli.fasedbackup")
	var out, errOut bytes.Buffer
	if err := cli.command("backup", []string{
		"--full",
		"--generate-recovery-key",
		"--data-dir", srcData,
		"--signer-data-dir", srcSigner,
		"--out", archivePath,
		"--json",
	}, &out, &errOut); err != nil {
		t.Fatalf("backup --full failed: %v (stderr=%s)", err, errOut.String())
	}
	var bkRes struct {
		SHA256               string `json:"sha256"`
		Format               string `json:"format"`
		CustodyVaultIncluded bool   `json:"custodyVaultIncluded"`
		RecoveryKey          string `json:"recoveryKey"`
	}
	if err := json.Unmarshal(out.Bytes(), &bkRes); err != nil {
		t.Fatal(err)
	}
	if bkRes.Format != "fased-backup/2" || !bkRes.CustodyVaultIncluded || len(strings.Fields(bkRes.RecoveryKey)) != 24 {
		t.Fatalf("unexpected backup --full result: %+v", bkRes)
	}

	passFile := filepath.Join(t.TempDir(), "pass.txt")
	if err := os.WriteFile(passFile, []byte(bkRes.RecoveryKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. CLI `backup verify` succeeds with 24-word recovery key.
	out.Reset()
	errOut.Reset()
	if err := cli.command("backup", []string{
		"verify",
		"--signer-data-dir", srcSigner,
		"--from", archivePath,
		"--passphrase-file", passFile,
		"--json",
	}, &out, &errOut); err != nil {
		t.Fatalf("backup verify failed: %v", err)
	}
	var vRes core.BackupVerifyResult
	if err := json.Unmarshal(out.Bytes(), &vRes); err != nil || !vRes.Valid || !vRes.CustodyIncluded {
		t.Fatalf("unexpected verify output: %+v err=%v", vRes, err)
	}

	var plain bytes.Buffer
	if err := cli.command("backup", []string{"verify", "--from", archivePath, "--passphrase-file", passFile, "--signer-data-dir", srcSigner}, &plain, io.Discard); err != nil || !strings.Contains(plain.String(), "lighter=0") {
		t.Fatal("missing Lighter inventory", err)
	}
	var review struct {
		Sum string `json:"archiveSha256"`
	}
	if err := json.Unmarshal(out.Bytes(), &review); err != nil || len(review.Sum) != 64 || review.Sum != bkRes.SHA256 {
		t.Errorf("verification did not identify exported bytes: %v", err)
	}

	// An exact 12-code-point file credential must survive CRLF handling.
	unicodeFile := filepath.Join(t.TempDir(), "unicode.txt")
	if err := os.WriteFile(unicodeFile, []byte(" 密钥abcdefghi\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	unicodeArchive := filepath.Join(t.TempDir(), "unicode.fasedbackup")
	if err := cli.command("backup", []string{"--full", "--passphrase-file", unicodeFile, "--data-dir", srcData, "--signer-data-dir", srcSigner, "--out", unicodeArchive}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_BACKUP_UNICODE", " 密钥abcdefghi")
	if err := cli.command("backup", []string{"verify", "--from", unicodeArchive, "--passphrase-env", "TEST_BACKUP_UNICODE", "--signer-data-dir", srcSigner}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	// 3. CLI `restore` refuses overwriting a live locked signer directory!
	dstData := filepath.Join(t.TempDir(), "dst-data")
	dstSigner := filepath.Join(t.TempDir(), "dst-signer")
	_ = core.EnsurePrivateDirectory(dstSigner)
	if err := cli.command("backup", []string{"verify", "--from", archivePath, "--passphrase-file", passFile, "--signer-data-dir", dstSigner}, io.Discard, io.Discard); err == nil {
		t.Fatal("verified without signer recovery key")
	}
	if err := cli.command("backup", []string{"signer-key", "--signer-data-dir", dstSigner, "--from", factor}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	liveSigner, err := custody.NewService(custody.Config{DataDir: dstSigner, KEKSource: backupTestKeyring{}, RequireOSKEK: true})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if err := cli.command("restore", []string{
		"--data-dir", dstData,
		"--signer-data-dir", dstSigner,
		"--from", archivePath,
		"--passphrase-file", passFile,
		"--json",
	}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "stop fased-signer") {
		_ = liveSigner.Close()
		t.Fatalf("expected active signer lock rejection, got %v", err)
	}
	_ = liveSigner.Close()

	for _, digest := range []string{"", bkRes.SHA256[:16], strings.Repeat("0", 64)} {
		err := cli.command("restore", []string{"--data-dir", dstData, "--signer-data-dir", dstSigner, "--from", archivePath, "--passphrase-file", passFile, "--force", "--expect-sha256", digest}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "archive SHA-256") {
			t.Errorf("expected digest refusal: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dstData, "core.sqlite")); !os.IsNotExist(err) {
			t.Fatal("changed destination on digest mismatch")
		}
	}
	dstConfig, err := json.Marshal(serverConfig{SignerDataDir: dstSigner, DataDir: dstData})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dstData, serverConfigFile), dstConfig, 0600); err != nil {
		t.Fatal(err)
	}
	// Backup and restore must agree on the sole signer path, even with --force.
	for _, entry := range []string{"", "signer-vault"} {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			t.Run(filepath.Join("other_layout"+suffix, entry), func(t *testing.T) {
				root := filepath.Join(t.TempDir(), "signer")
				target := filepath.Join(t.TempDir(), "app")
				if err := core.EnsurePrivateDirectory(root); err != nil {
					t.Fatal(err)
				}
				if err := cli.command("backup", []string{"signer-key", "--signer-data-dir", root, "--from", factor}, io.Discard, io.Discard); err != nil {
					t.Fatal(err)
				}
				other := filepath.Join(root, "custody.sqlite"+suffix)
				if err := os.WriteFile(other, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				err := cli.command("restore", []string{"--data-dir", target, "--signer-data-dir", filepath.Join(root, entry), "--from", archivePath, "--passphrase-file", passFile, "--force"}, io.Discard, io.Discard)
				if err == nil || !strings.Contains(err.Error(), "custody.sqlite") {
					t.Errorf("ambiguous destination not refused: %v", err)
				}
				if got, err := os.ReadFile(other); err != nil || string(got) != "keep" {
					t.Fatal("alternate signer changed")
				}
				for _, path := range []string{filepath.Join(target, "core.sqlite"), filepath.Join(root, "signer-vault", "custody.sqlite")} {
					if _, err := os.Lstat(path); !os.IsNotExist(err) {
						t.Error("installed into ambiguous destination", filepath.Base(path))
					}
				}
			})
		}
	}
	t.Run("empty_schema_4", func(t *testing.T) {
		// A stopped, initialized legacy signer has no live-policy columns,
		// transfer intents or Lighter tables. Exercise the CLI before any startup migration.
		dir := t.TempDir()
		root := filepath.Join(dir, "signer")
		if err := core.EnsurePrivateDirectory(root); err != nil {
			t.Fatal(err)
		}
		if err := cli.command("backup", []string{"signer-key", "--signer-data-dir", root, "--from", factor}, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		cfg := custody.Config{DataDir: root, KEKSource: backupTestKeyring{}, RequireOSKEK: true}
		empty, err := custody.NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err = empty.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, "signer-vault", "custody.sqlite")
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=rw")
		if err != nil {
			t.Fatal(err)
		}
		var latch bool
		err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('signer_meta') WHERE name='vault_lock')").Scan(&latch)
		if err == nil && latch {
			_, err = db.Exec("ALTER TABLE signer_meta DROP COLUMN vault_lock")
		}
		if err == nil {
			_, err = db.Exec(`DROP TABLE IF EXISTS evm_transfer_intents;
 DROP TABLE evm_token_daily_usage; DROP TABLE lighter_keys; DROP TABLE lighter_daily_usage;
 ALTER TABLE signer_meta DROP COLUMN mainnet_live_enabled;
 ALTER TABLE signer_meta DROP COLUMN mainnet_live_updated_at;
 PRAGMA user_version=4`)
		}
		if e := db.Close(); err != nil || e != nil {
			t.Fatal(err, e)
		}
		if err = cli.command("restore", []string{"--data-dir", filepath.Join(dir, "core"), "--signer-data-dir", root, "--from", archivePath, "--passphrase-file", passFile, "--expect-sha256", bkRes.SHA256, "--force"}, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		restored, err := custody.NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer restored.Close()
		if state, e := restored.GetGlobalFreeze(ctx); e != nil || !state.Active || state.UpdatedBy == custody.TradeStopActor {
			t.Fatal("signer not independently frozen", e)
		}
		if got, e := restored.ListWallets(ctx); e != nil || len(got) != 1 || got[0].PublicKey != w.PublicKey {
			t.Fatal("unexpected recovered inventory", e)
		}
	})
	// 4. Once signer is stopped, CLI `restore` writes signer-vault/custody.sqlite + re-seals master key + restores wallet!
	out.Reset()
	errOut.Reset()
	if err := cli.command("restore", []string{
		"--data-dir", dstData,
		"--signer-data-dir", filepath.Join(dstSigner, "signer-vault"),
		"--from", archivePath,
		"--passphrase-file", passFile,
		"--force", "--expect-sha256", bkRes.SHA256,
		"--json",
	}, &out, &errOut); err != nil {
		t.Fatalf("CLI restore failed: %v (stderr=%s)", err, errOut.String())
	}
	if got, err := selectedSignerDir(dstData, ""); err != nil || got != dstSigner {
		t.Error("subsequent backup uses wrong signer", err)
	}
	if raw, err := os.ReadFile(filepath.Join(dstData, serverConfigFile)); err != nil || !bytes.Equal(raw, dstConfig) {
		t.Error("destination host configuration replaced", err)
	}
	if _, err := os.Stat(filepath.Join(dstSigner, "signer-vault", "custody.sqlite")); err != nil {
		t.Fatalf("expected signer-vault/custody.sqlite on restored signer dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstData, "address-book.json")); err != nil {
		t.Fatalf("expected restored address-book.json: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dstData, "ai-roles.json")); err != nil || !bytes.Equal(got, roles) {
		t.Fatalf("AI preferences missing or changed after restore: %v", err)
	}
	restoredCust, err := custody.NewService(custody.Config{DataDir: dstSigner, KEKSource: backupTestKeyring{}, RequireOSKEK: true})
	if err != nil {
		t.Fatalf("reopen restored custody service: %v", err)
	}
	defer restoredCust.Close()
	if st, err := restoredCust.GetGlobalFreeze(ctx); err != nil || !st.Active || st.UpdatedBy == custody.TradeStopActor {
		t.Fatalf("CLI restore left signing enabled: %v", err)
	}
	if count, err := restoredCust.VerifyAuditChain(ctx); err != nil || count != before+1 {
		t.Fatalf("CLI restore audit count=%d, expected %d: %v", count, before+1, err)
	}
	ws, err := restoredCust.ListWallets(ctx)
	if err != nil || len(ws) != 1 || ws[0].PublicKey != w.PublicKey {
		t.Fatalf("restored custody wallet mismatch: %+v err=%v", ws, err)
	}

	// A new Core destination must not let --force erase a newer signer history.
	if err := restoredCust.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(t.TempDir(), "another-profile")
	if err := cli.command("restore", []string{"--data-dir", fresh, "--signer-data-dir", dstSigner,
		"--from", archivePath, "--passphrase-file", passFile, "--force"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "existing signer state") {
		t.Fatalf("expected signer history refusal, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(fresh, "core.sqlite")); !os.IsNotExist(err) {
		t.Fatal("Core replaced before signer rejection")
	}

	// 5. CLI `backup --zero-secrets` writes scrubbed archive without custody or secrets.
	zsPath := filepath.Join(t.TempDir(), "zero-secrets.tar.gz")
	out.Reset()
	errOut.Reset()
	if err := cli.command("backup", []string{
		"--zero-secrets",
		"--data-dir", srcData,
		"--out", zsPath,
		"--json",
	}, &out, &errOut); err != nil {
		t.Fatalf("backup --zero-secrets failed: %v", err)
	}
	var zsRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &zsRes); err != nil || zsRes["zeroSecrets"] != true || zsRes["custodyVaultIncluded"] != false {
		t.Fatalf("unexpected zero-secrets result: %+v err=%v", zsRes, err)
	}
}

func TestBackupHonorsExplicitSignerRoot(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	data := t.TempDir()
	if err := os.Chmod(data, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := core.OpenStore(data)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	missing := t.TempDir()
	cli := backupCLI{signer: custody.Config{KEKSource: backupTestKeyring{}, RequireOSKEK: true}}
	archive := filepath.Join(t.TempDir(), "wallet.fasedbackup")
	if err = cli.command("backup", []string{"--full", "--generate-recovery-key", "--data-dir", data, "--signer-data-dir", missing, "--out", archive}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "custody.sqlite") {
		t.Errorf("expected explicit missing signer to stop full backup, got %v", err)
	}
	if _, err = os.Stat(archive); !os.IsNotExist(err) {
		t.Error("published an archive without the requested signer")
	}
	vault := filepath.Join(data, "signer-vault")
	if err = os.MkdirAll(vault, 0700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(vault, "custody.sqlite")
	if err = os.WriteFile(db, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := locateCustodySQLite(data, missing); err != nil || got != "" {
		t.Error("explicit path fell back to unrelated signer")
	}
	raw, err := json.Marshal(serverConfig{SignerDataDir: missing})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(data, serverConfigFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := selectedSignerDir(data, ""); err != nil || got != missing {
		t.Fatal("configured signer was ignored", err)
	}
	if got, err := selectedSignerDir(data, vault); err != nil || got != vault {
		t.Fatal("explicit signer did not override configuration", err)
	}
	if err = cli.command("backup", []string{"--full", "--generate-recovery-key", "--data-dir", data, "--out", archive}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "custody.sqlite") {
		t.Fatalf("configured signer silently replaced: %v", err)
	}
	if err := cli.command("backup", []string{"--full", "--generate-recovery-key", "--data-dir", data, "--signer-data-dir", missing, "--include-custody=false", "--out", archive}, io.Discard, io.Discard); err != nil {
		t.Fatal("explicit app-only backup failed", err)
	}
	for _, root := range []string{data, vault, ""} {
		if got, err := locateCustodySQLite(data, root); err != nil || got != db {
			t.Errorf("valid signer %q not selected", root)
		}
	}
	if err := os.WriteFile(filepath.Join(data, "custody.sqlite"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := locateCustodySQLite(data, data); err == nil || got != "" {
		t.Fatal("ambiguous signer selected")
	}
	if got, err := locateCustodySQLite(data, vault); err != nil || got != db {
		t.Fatal("explicit vault not honored", err)
	}

}

func TestBackupSignerSelection(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	for _, tc := range []string{"missing", "orphan_wal", "orphan_shm", "orphan_journal", "invalid_main", "symlink", "filtered_missing", "filtered_omitted", "app_only"} {
		t.Run(tc, func(t *testing.T) {
			data := t.TempDir()
			if err := os.Chmod(data, 0700); err != nil {
				t.Fatal(err)
			}
			store, err := core.OpenStore(data)
			if err != nil {
				t.Fatal(err)
			}
			if err = store.Close(); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(data, "signer-vault")
			if err = os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "custody.sqlite")
			archive := filepath.Join(t.TempDir(), "out.fasedbackup")
			args := []string{"--full", "--generate-recovery-key", "--data-dir", data, "--out", archive}
			switch tc {
			case "orphan_wal", "orphan_shm", "orphan_journal":
				err = os.WriteFile(path+"-"+strings.TrimPrefix(tc, "orphan_"), []byte("sentinel"), 0600)
			case "invalid_main":
				err = os.Mkdir(path, 0700)
			case "symlink", "app_only":
				err = os.Symlink("absent", path)
			case "filtered_missing", "filtered_omitted":
				args = append(args, "--exclude-vault-keys")
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc == "app_only" || tc == "filtered_omitted" {
				args = append(args, "--include-custody=false")
			}
			cli := backupCLI{signer: custody.Config{KEKSource: backupTestKeyring{}, RequireOSKEK: true}}
			err = cli.command("backup", args, io.Discard, io.Discard)
			_, statErr := os.Stat(archive)
			if tc == "missing" || tc == "app_only" {
				if err != nil || statErr != nil {
					t.Fatal("app state backup failed", err, statErr)
				}
			} else if err == nil || !os.IsNotExist(statErr) {
				t.Fatalf("unsafe selection: err=%v archive=%v", err, statErr)
			}
		})
	}
}

func TestBackupSignerConfig(t *testing.T) {
	broken := t.TempDir()
	if err := os.Symlink("missing", filepath.Join(broken, serverConfigFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := selectedSignerDir(broken, ""); err == nil {
		t.Error("broken server config silently selected local signer")
	}
	dir := t.TempDir()
	for _, raw := range []string{`{"signerDataDir":`, `null`, `{"signerDataDir":null}`, `{"signerDataDir":7}`, `{"signerDataDir":"/first","SignerDataDir":"/second"}`, `{"signerDataDir":"relative"}`} {
		if err := os.WriteFile(filepath.Join(dir, serverConfigFile), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := selectedSignerDir(dir, ""); err == nil {
			t.Errorf("accepted ambiguous signer config %s", raw)
		}
		if got, err := selectedSignerDir(dir, dir); err != nil || got != dir {
			t.Fatal("explicit override", err)
		}
	}
}

func TestBackupOutputCollision(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	for _, mode := range []string{"--zero-secrets", "--full"} {
		t.Run(mode, func(t *testing.T) {
			data := filepath.Join(t.TempDir(), "data")
			s, err := core.OpenStore(data)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(data, "core.sqlite")
			before, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{mode, "--data-dir", data, "--out", dst}
			if mode == "--full" {
				args = append(args, "--generate-recovery-key")
			}
			cli := backupCLI{signer: custody.Config{KEKSource: backupTestKeyring{}, RequireOSKEK: true}}
			if err = cli.command("backup", args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "already exists") {
				t.Errorf("destination not refused: %v", err)
			}
			if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(before, got) {
				t.Fatal("source database changed", err)
			}
		})
	}
}

func TestBackupPublishCollision(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "backup")
	err := publishBackup(t.Context(), dst, func(w io.Writer) error {
		if _, err := io.WriteString(w, "second"); err != nil {
			return err
		}
		return os.WriteFile(dst, []byte("first"), 0600)
	})
	if err == nil {
		t.Error("two writers succeeded")
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "first" {
		t.Fatal("first result replaced", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("staging file retained", err)
	}
}
