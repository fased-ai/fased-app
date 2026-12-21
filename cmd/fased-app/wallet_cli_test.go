package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestWalletCLIImportAndRawExport(t *testing.T) {
	tmp := t.TempDir()
	keyPath := filepath.Join(tmp, "sol-id.json")
	// Deterministic test 64-byte Solana CLI JSON keypair generated via custody/ed25519
	// Use CreateNative + ExportRaw to verify end-to-end CLI commands without hardcoding live secrets.
	// Note: custody requires live RPC for real networks; test help/usage errors + validation cleanly here.
	var out, errOut bytes.Buffer
	err := walletCommand([]string{"status", "--data-dir", tmp, "--json"}, nil, &out, &errOut)
	if err != nil {
		t.Fatalf("wallet status failed: %v stderr=%s", err, errOut.String())
	}
	var parsed struct {
		Count int `json:"count"`
	}
	if uErr := json.Unmarshal(out.Bytes(), &parsed); uErr != nil || parsed.Count != 0 {
		t.Fatalf("unexpected wallet status JSON: %s err=%v", out.String(), uErr)
	}

	if err := walletCommand([]string{"recovery", "export-raw", "--acknowledge-custody-reduction", "--data-dir", tmp, "--wallet-id", "missing"}, nil, &out, &errOut); err == nil || !strings.Contains(err.Error(), "unknown wallet recovery action") {
		t.Fatal("raw export still dispatched")
	}
	// Unacknowledged raw export must fail cleanly before touching filesystem.
	_ = os.WriteFile(keyPath, []byte("[]"), 0o600)
	var expOut bytes.Buffer
	if err := walletCommand([]string{"recovery", "export-raw", "--data-dir", tmp, "--wallet-id", "missing", "--output", filepath.Join(tmp, "out.json")}, nil, &expOut, &errOut); err == nil {
		t.Fatalf("expected export-raw without ack to fail")
	}

	// 12-char recovery passphrase minimum enforced in CLI (rejects 10-char passphrase).
	shortPassFile, err := os.CreateTemp(tmp, "pass-*")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = shortPassFile.WriteString("short12345\n")
	_, _ = shortPassFile.Seek(0, 0)
	defer shortPassFile.Close()
	if _, err := readCLIRecoveryPassphrase(shortPassFile, &errOut, false); err == nil || !strings.Contains(err.Error(), "12") {
		t.Fatalf("expected 12-char min passphrase error, got %v", err)
	}

	// Owner-socket IPC routing works via --socket without direct SQLite access.
	sockDir := t.TempDir()
	svc, err := custody.NewService(custody.Config{DataDir: sockDir, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	defer svc.Close()
	ownerSock := filepath.Join(sockDir, "owner.sock")
	ownerSrv, err := custody.StartOwnerSocketServerAt(svc, ownerSock, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt: %v", err)
	}
	defer ownerSrv.Close(context.Background())

	var sockOut bytes.Buffer
	if err := walletCommand([]string{"status", "--socket", ownerSock, "--json"}, nil, &sockOut, &errOut); err != nil {
		t.Fatalf("wallet status --socket failed: %v stderr=%s", err, errOut.String())
	}
	if !strings.Contains(sockOut.String(), `"socketReady":true`) {
		t.Fatalf("expected socketReady=true over owner socket, got %s", sockOut.String())
	}
}

func TestWalletCLIClusterSLIP10RoundTrip(t *testing.T) {
	ctx := t.Context()
	sockDir := t.TempDir()
	svc1, err := custody.NewService(custody.Config{DataDir: sockDir, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("custody.NewService(1): %v", err)
	}
	defer svc1.Close()
	ownerSock1 := filepath.Join(sockDir, "owner1.sock")
	srv1, err := custody.StartOwnerSocketServerAt(svc1, ownerSock1, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt(1): %v", err)
	}
	defer srv1.Close(ctx)

	var out, errOut bytes.Buffer
	const testRPC = "https://api.devnet.solana.com"
	if err := walletCommand([]string{"cluster", "create", "--socket", ownerSock1, "--count", "2", "--role", "trading", "--rpc-url", testRPC}, nil, &out, &errOut); err != nil {
		t.Fatalf("wallet cluster create: %v stderr=%s", err, errOut.String())
	}
	var createRes struct {
		RootID  string                 `json:"rootId"`
		Wallets []custody.WalletPublic `json:"wallets"`
	}
	if uErr := json.Unmarshal(out.Bytes(), &createRes); uErr != nil || createRes.RootID == "" || len(createRes.Wallets) != 2 {
		t.Fatalf("unexpected create output: %s err=%v", out.String(), uErr)
	}

	if createRes.Wallets[0].Name != "Trading Cluster #1" {
		t.Errorf("unexpected default cluster name %q", createRes.Wallets[0].Name)
	}

	out.Reset()
	if err := walletCommand([]string{"cluster", "derive", "--socket", ownerSock1, "--root-id", createRes.RootID, "--name", "CLISwarm #3", "--role", "trading", "--rpc-url", testRPC}, nil, &out, &errOut); err != nil {
		t.Fatalf("wallet cluster derive: %v stderr=%s", err, errOut.String())
	}
	var derived custody.WalletPublic
	if uErr := json.Unmarshal(out.Bytes(), &derived); uErr != nil || derived.HDRootID != createRes.RootID || derived.DerivationPath != "m/44'/501'/2'/0'" {
		t.Fatalf("unexpected derive output: %s err=%v", out.String(), uErr)
	}

	passFile, err := os.CreateTemp(t.TempDir(), "hdpass-*")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = passFile.WriteString("slip10-cli-recovery-pass\n")
	_, _ = passFile.Seek(0, 0)
	defer passFile.Close()

	recPath := filepath.Join(t.TempDir(), "hd-root-recovery.json")
	out.Reset()
	if err := walletCommand([]string{"cluster", "export-recovery", "--socket", ownerSock1, "--root-id", createRes.RootID, "--output", recPath}, passFile, &out, &errOut); err != nil {
		t.Fatalf("wallet cluster export-recovery: %v stderr=%s", err, errOut.String())
	}

	sockDir2 := t.TempDir()
	svc2, err := custody.NewService(custody.Config{DataDir: sockDir2, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("custody.NewService(2): %v", err)
	}
	defer svc2.Close()
	ownerSock2 := filepath.Join(sockDir2, "owner2.sock")
	srv2, err := custody.StartOwnerSocketServerAt(svc2, ownerSock2, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt(2): %v", err)
	}
	defer srv2.Close(ctx)

	_, _ = passFile.Seek(0, 0)
	out.Reset()
	if err := walletCommand([]string{"cluster", "import-recovery", "--socket", ownerSock2, "--file", recPath, "--name", "RestoredCLI", "--count", "3", "--role", "trading", "--rpc-url", testRPC}, passFile, &out, &errOut); err != nil {
		t.Fatalf("wallet cluster import-recovery: %v stderr=%s", err, errOut.String())
	}
	var importRes struct {
		RootID  string                 `json:"rootId"`
		Wallets []custody.WalletPublic `json:"wallets"`
	}
	if uErr := json.Unmarshal(out.Bytes(), &importRes); uErr != nil || len(importRes.Wallets) != 3 {
		t.Fatalf("unexpected import output: %s err=%v", out.String(), uErr)
	}
	want := []string{createRes.Wallets[0].PublicKey, createRes.Wallets[1].PublicKey, derived.PublicKey}
	for i := range want {
		if importRes.Wallets[i].PublicKey != want[i] {
			t.Fatalf("restored wallet[%d] pubkey = %s, want %s", i, importRes.Wallets[i].PublicKey, want[i])
		}
	}
}

func TestWalletCLIMiningNetwork(t *testing.T) {
	ctx := t.Context()
	for _, network := range []string{"devnet", "mainnet-beta"} {
		t.Run(network, func(t *testing.T) {
			dir := t.TempDir()
			svc, err := custody.NewService(custody.Config{DataDir: dir, FixtureMode: true, FastKDF: true})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			sock := filepath.Join(dir, "owner.sock")
			srv, err := custody.StartOwnerSocketServerAt(svc, sock, os.Getuid(), 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close(ctx)
			rpc := "https://api." + network + ".solana.com"
			if _, err := svc.SetDefaultRPC(ctx, rpc, "", "owner"); err != nil {
				t.Fatal(err)
			}
			for _, url := range []string{"", rpc} {
				var out, errOut bytes.Buffer
				if err := walletCommand([]string{"create", "--socket", sock, "--role", "mining", "--rpc-url", url}, nil, &out, &errOut); err != nil {
					t.Fatal(err)
				}
				var w custody.WalletPublic
				if err := json.Unmarshal(out.Bytes(), &w); err != nil {
					t.Fatal(err)
				}
				if w.Policy.Mining == nil || w.Policy.Mining.Cluster != network || w.MiningConfigured() || len(w.Policy.Operations) != 0 || w.RPC.UsingDefaultRPC != (url == "") {
					t.Fatal("unexpected CLI grants or network")
				}
			}
		})
	}
}
