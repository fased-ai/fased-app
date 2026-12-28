package main

import (
	"bytes"
	"context"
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
	_ = cs.Close()

	// Seed a non-secret user JSON file to prove full coverage.
	if err := os.WriteFile(filepath.Join(srcData, "address-book.json"), []byte(`{"entries":[{"name":"alice"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	roles := []byte(`{"Instance":"synthetic","Roles":{"chat":{"connectionRef":"selected","model":"local"},"fast":{"ask":true},"deep":{"ask":true}}}`)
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

	// 4. Once signer is stopped, CLI `restore` writes signer-vault/custody.sqlite + re-seals master key + restores wallet!
	out.Reset()
	errOut.Reset()
	if err := cli.command("restore", []string{
		"--data-dir", dstData,
		"--signer-data-dir", dstSigner,
		"--from", archivePath,
		"--passphrase-file", passFile,
		"--force",
		"--json",
	}, &out, &errOut); err != nil {
		t.Fatalf("CLI restore failed: %v (stderr=%s)", err, errOut.String())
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
	ws, err := restoredCust.ListWallets(ctx)
	if err != nil || len(ws) != 1 || ws[0].PublicKey != w.PublicKey {
		t.Fatalf("restored custody wallet mismatch: %+v err=%v", ws, err)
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
	if got := locateCustodySQLite(data, missing); got != "" {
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
		if got := locateCustodySQLite(data, root); got != db {
			t.Errorf("valid signer %q not selected", root)
		}
	}
}
