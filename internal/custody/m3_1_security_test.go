package custody

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

type m31KEKSource struct {
	key []byte
	err error
}

func (s m31KEKSource) Key(_ context.Context, _ string, _ bool) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := make([]byte, len(s.key))
	copy(out, s.key)
	return out, nil
}

func TestDaemonModeRefusesPlaintextDevKEKByDefault(t *testing.T) {
	t.Parallel()

	// 1. DaemonMode without OS KEK and without AllowInsecureDevKEK MUST fail closed.
	dir := t.TempDir()
	_, err := NewService(Config{
		DataDir:    dir,
		DaemonMode: true,
		FastKDF:    true,
		KEKSource:  m31KEKSource{err: errors.New("keyring locked")},
	})
	if !errors.Is(err, ErrProtectedKEKUnavailable) {
		t.Fatalf("expected ErrProtectedKEKUnavailable in DaemonMode without OS KEK, got %v", err)
	}
	if _, stErr := os.Stat(filepath.Join(dir, vaultDirName, masterKeyName)); !errors.Is(stErr, os.ErrNotExist) {
		t.Fatalf("expected no plaintext master key file to be created, got err=%v", stErr)
	}

	// 2. Providing a valid KEKSource allows DaemonMode to seal signer-master.key.sealed cleanly.
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	svcKEK, err := NewService(Config{
		DataDir:    dir,
		DaemonMode: true,
		FastKDF:    true,
		KEKSource:  m31KEKSource{key: kek},
	})
	if err != nil {
		t.Fatalf("DaemonMode with valid KEKSource failed: %v", err)
	}
	sec, _ := svcKEK.SecurityStatus(t.Context())
	_ = svcKEK.Close()
	if sec.KEKProtection != KEKOSKeychain {
		t.Fatalf("expected KEKProtection=%s, got %s", KEKOSKeychain, sec.KEKProtection)
	}
	if _, stErr := os.Stat(filepath.Join(dir, vaultDirName, sealedMasterKeyName)); stErr != nil {
		t.Fatalf("expected sealed envelope %s, got %v", sealedMasterKeyName, stErr)
	}

	// 3. Explicit AllowInsecureDevKEK opts headless dev/CI testing into file-dev-only fallback.
	devDir := t.TempDir()
	svcDev, err := NewService(Config{
		DataDir:             devDir,
		DaemonMode:          true,
		AllowInsecureDevKEK: true,
		FastKDF:             true,
		KEKSource:           m31KEKSource{err: errors.New("keyring unavailable")},
	})
	if err != nil {
		t.Fatalf("DaemonMode with AllowInsecureDevKEK=true failed: %v", err)
	}
	devSec, _ := svcDev.SecurityStatus(t.Context())
	_ = svcDev.Close()
	if devSec.KEKProtection != KEKFileDevOnly {
		t.Fatalf("expected KEKProtection=%s with AllowInsecureDevKEK, got %s", KEKFileDevOnly, devSec.KEKProtection)
	}
}

func TestMainnetCustodyBlockedConsistently(t *testing.T) {
	t.Parallel()

	mainnetWallet := WalletPublic{
		Custody: CustodyNativeSigner,
		RPC:     WalletRPCStatus{Cluster: "mainnet-beta"},
	}
	devnetWallet := WalletPublic{
		Custody: CustodyNativeSigner,
		RPC:     WalletRPCStatus{Cluster: "devnet"},
	}

	// Non-daemon (in-process) service with AllowMainnetCustody=false MUST block mainnet transfers & DeFi.
	inProcBlocked, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer inProcBlocked.Close()
	if !inProcBlocked.mainnetCustodyBlocked(mainnetWallet, "solana.nativeTransfer") {
		t.Fatal("expected non-daemon Service with AllowMainnetCustody=false to block mainnet nativeTransfer")
	}
	if !inProcBlocked.mainnetCustodyBlocked(mainnetWallet, DeFiOpDeposit) {
		t.Fatal("expected non-daemon Service with AllowMainnetCustody=false to block mainnet DeFi")
	}
	if inProcBlocked.mainnetCustodyBlocked(devnetWallet, "solana.nativeTransfer") {
		t.Fatal("expected devnet wallet not to be blocked by mainnet gate")
	}
	if inProcBlocked.mainnetCustodyBlocked(mainnetWallet, MiningOpCommit) {
		t.Fatal("expected WEN mining op exemption to remain intact")
	}

	// AllowMainnetCustody=true unlocks mainnet signing consistently.
	inProcAllowed, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, AllowMainnetCustody: true})
	if err != nil {
		t.Fatal(err)
	}
	defer inProcAllowed.Close()
	if inProcAllowed.mainnetCustodyBlocked(mainnetWallet, "solana.nativeTransfer") {
		t.Fatal("expected AllowMainnetCustody=true to permit mainnet signing")
	}
}

func TestVaultLockUnlockAndIdleAutoLockZeroizesMasterKey(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	bh := Base58Encode([]byte{9, 8, 7, 6, 5, 4, 3, 2, 1, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})
	rt := mockSolanaRPCTransport(SolanaDevnetGenesis, bh, 2_000_000_000, false)

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		DaemonMode:   true,
		FastKDF:      true,
		KEKSource:    m31KEKSource{key: kek},
		RPCTransport: rt,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	if err := svc.ConfigureOwnerAuth(ctx, "vault-owner-pass-2026"); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}
	w, err := svc.CreateNativeWallet(ctx, "Vaulted Trader", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}

	sockSrv, err := StartSocketServer(svc)
	if err != nil {
		t.Fatalf("StartSocketServer: %v", err)
	}
	defer sockSrv.Close(context.Background())

	cli, err := NewSocketClient(sockSrv.SocketPath())
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	defer cli.Close()

	// 1. Lock vault via IPC; masterKey MUST be zeroized/cleared and signing operations fail with ErrVaultLocked.
	lockSt, err := cli.LockVault(ctx, "manual_test", "owner")
	if err != nil {
		t.Fatalf("LockVault: %v", err)
	}
	if !lockSt.Locked {
		t.Fatalf("expected Locked=true after LockVault")
	}
	svc.mu.Lock()
	mkLen := len(svc.masterKey)
	svc.mu.Unlock()
	if mkLen != 0 {
		t.Fatalf("expected svc.masterKey to be cleared on LockVault, got len=%d", mkLen)
	}
	if sec, sErr := cli.SecurityStatus(ctx); sErr != nil || !sec.VaultLocked {
		t.Fatalf("expected SecurityStatus.VaultLocked=true, got %+v err=%v", sec, sErr)
	}

	// Read-only public wallet listing still succeeds when locked.
	if list, lErr := cli.ListWallets(ctx); lErr != nil || len(list) != 1 {
		t.Fatalf("expected public ListWallets to remain available while locked, len=%d err=%v", len(list), lErr)
	}

	// Private backup/create/RPC unseal MUST fail closed with ErrVaultLocked.
	expProof, _, err := cli.AuthorizeOwnerAction(ctx, "vault-owner-pass-2026", "backup", w.ID)
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction backup: %v", err)
	}
	if _, _, bErr := cli.ExportEncryptedRecovery(WithOwnerProof(ctx, expProof), w.ID, "backup-secret-pass-2026", "owner"); !errors.Is(bErr, ErrVaultLocked) {
		t.Fatalf("expected ErrVaultLocked on ExportEncryptedRecovery while locked, got %v", bErr)
	}
	if _, createErr := cli.CreateNativeWallet(ctx, "Blocked While Locked", RoleTrading, "https://api.devnet.solana.com"); !errors.Is(createErr, ErrVaultLocked) {
		t.Fatalf("expected ErrVaultLocked on CreateNativeWallet while locked, got %v", createErr)
	}
	if _, balErr := cli.FetchBalance(ctx, w.ID); !errors.Is(balErr, ErrVaultLocked) {
		t.Fatalf("expected ErrVaultLocked on encrypted-RPC FetchBalance while locked, got %v", balErr)
	}

	// 2. Wrong password on UnlockVault fails with ErrWrongPassword and leaves vault locked.
	if _, uErr := cli.UnlockVault(ctx, "wrong-owner-password"); !errors.Is(uErr, ErrWrongPassword) {
		t.Fatalf("expected ErrWrongPassword on UnlockVault with bad password, got %v", uErr)
	}
	if st, _ := cli.GetVaultLockStatus(ctx); !st.Locked {
		t.Fatal("expected vault to stay locked after failed UnlockVault")
	}

	// 3. Correct owner password unlocks vault and restores signing/RPC access.
	unlockSt, err := cli.UnlockVault(ctx, "vault-owner-pass-2026")
	if err != nil {
		t.Fatalf("UnlockVault with valid password failed: %v", err)
	}
	if unlockSt.Locked {
		t.Fatalf("expected Locked=false after UnlockVault")
	}
	if _, balErr := cli.FetchBalance(ctx, w.ID); balErr != nil {
		t.Fatalf("expected FetchBalance to succeed after UnlockVault, got %v", balErr)
	}

	// 4. Configure idle auto-lock minutes via IPC step-up.
	polProof, _, err := cli.AuthorizeOwnerAction(ctx, "vault-owner-pass-2026", "vault-policy", "*")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction vault-policy: %v", err)
	}
	polSt, err := cli.SetIdleLockMinutes(WithOwnerProof(ctx, polProof), 15, "owner")
	if err != nil {
		t.Fatalf("SetIdleLockMinutes: %v", err)
	}
	if polSt.IdleLockMinutes != 15 {
		t.Fatalf("expected IdleLockMinutes=15, got %d", polSt.IdleLockMinutes)
	}

	// 5. Dedicated background idle-lock timeout proactively zeroizes masterKey with zero incoming requests.
	idleSvc, err := NewService(Config{
		DataDir:             t.TempDir(),
		FastKDF:             true,
		IdleLockTimeout:     100 * time.Millisecond,
		AllowInsecureDevKEK: true,
	})
	if err != nil {
		t.Fatalf("idle NewService: %v", err)
	}
	defer idleSvc.Close()

	deadline := time.Now().Add(2 * time.Second)
	for {
		st, stErr := idleSvc.GetVaultLockStatus(ctx)
		if stErr == nil && st.Locked && strings.Contains(st.LockedReason, "idle") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected background idle auto-lock within 2s (os=%s), last=%+v", runtime.GOOS, st)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestReleaseBuildRejectsDevKEKFixtureRPCAndSymlinkSealedKey(t *testing.T) {
	origRel := onchain.FasedReleaseBuild
	onchain.FasedReleaseBuild = "true"
	t.Cleanup(func() { onchain.FasedReleaseBuild = origRel })

	dir := t.TempDir()
	var out, errOut bytes.Buffer
	if err := RunDaemon([]string{"--data-dir", dir, "--allow-insecure-dev-kek"}, dir, &out, &errOut); err == nil || !strings.Contains(err.Error(), "--allow-insecure-dev-kek is disabled") {
		t.Fatalf("expected release build to reject --allow-insecure-dev-kek, got %v", err)
	}
	if err := RunDaemon([]string{"--data-dir", dir, "--fixture-rpc"}, dir, &out, &errOut); err == nil || !strings.Contains(err.Error(), "--fixture-rpc is disabled") {
		t.Fatalf("expected release build to reject --fixture-rpc, got %v", err)
	}

	if runtime.GOOS != "windows" {
		vaultDir := filepath.Join(dir, vaultDirName)
		if err := os.MkdirAll(vaultDir, 0o700); err != nil {
			t.Fatal(err)
		}
		targetFile := filepath.Join(t.TempDir(), "fake-sealed")
		if err := os.WriteFile(targetFile, []byte(`{"version":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetFile, filepath.Join(vaultDir, sealedMasterKeyName)); err != nil {
			t.Fatal(err)
		}
		kek := make([]byte, 32)
		if _, _, err := loadMasterKeyWithKEK(t.Context(), vaultDir, Config{
			DataDir:    dir,
			DaemonMode: true,
			KEKSource:  m31KEKSource{key: kek},
		}, false); err == nil || (!strings.Contains(err.Error(), "symbolic link") && !strings.Contains(err.Error(), "symlink")) {
			t.Fatalf("expected symlinked sealed master key to be rejected, got %v", err)
		}
	}
}

func TestListenCustodyTransportPreservesGroupSharedDirOverOwnerSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions apply to unix targets")
	}
	baseDir, err := os.MkdirTemp("", "csock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })

	sharedDir := filepath.Join(baseDir, "signer")
	appSock := filepath.Join(sharedDir, "app.sock")
	ownerSock := filepath.Join(sharedDir, "owner.sock")

	// Simulate hardened systemd layout: app.sock sets group-shared 0750, then owner.sock binds with socketGID=-1.
	ln1, _, err := listenCustodyTransport(appSock, os.Getuid(), 0o660, os.Getgid())
	if err != nil {
		t.Fatalf("listen app.sock: %v", err)
	}
	defer ln1.Close()

	ln2, _, err := listenCustodyTransport(ownerSock, os.Getuid(), 0o600, -1)
	if err != nil {
		t.Fatalf("listen owner.sock: %v", err)
	}
	defer ln2.Close()

	st, err := os.Stat(sharedDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != 0o750 {
		t.Fatalf("shared socket dir perm = %04o, want 0750 (owner.sock must not clobber group-shared dir to 0700)", perm)
	}

	// Standalone loose directory (e.g. 0755) with socketGID=-1 MUST still tighten to 0700.
	looseDir := filepath.Join(baseDir, "loose")
	if err := os.MkdirAll(looseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ln3, _, err := listenCustodyTransport(filepath.Join(looseDir, "app.sock"), os.Getuid(), 0o600, -1)
	if err != nil {
		t.Fatalf("listen loose app.sock: %v", err)
	}
	defer ln3.Close()
	stLoose, err := os.Stat(looseDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := stLoose.Mode().Perm(); perm != 0o700 {
		t.Fatalf("loose socket dir perm = %04o, want 0700", perm)
	}
}

func TestReleaseOfflineSignerRestoreRequiresProtection(t *testing.T) {
	orig := onchain.FasedReleaseBuild
	onchain.FasedReleaseBuild = "true"
	t.Cleanup(func() { onchain.FasedReleaseBuild = orig })
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	ctx, dir := t.Context(), t.TempDir()
	cfg := Config{AllowInsecureDevKEK: true, KEKSource: m31KEKSource{err: errors.New("locked keyring")}}
	master := bytes.Repeat([]byte{5}, 32)
	if _, err := ResealMasterKey(ctx, dir, cfg, master); !errors.Is(err, ErrProtectedKEKUnavailable) {
		t.Errorf("unprotected restore accepted: %v", err)
	}
	path := filepath.Join(dir, vaultDirName, masterKeyName)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("raw signer key written")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, master, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadMasterKeyFromDir(ctx, dir, cfg); !errors.Is(err, ErrProtectedKEKUnavailable) {
		t.Errorf("unprotected backup accepted: %v", err)
	}
	cfg.KEKSource = m31KEKSource{key: bytes.Repeat([]byte{3}, 32)}
	if method, err := ResealMasterKey(ctx, dir, cfg, master); err != nil || method != KEKOSKeychain {
		t.Fatalf("protected restore: %v %s", err, method)
	}
	if got, _, err := LoadMasterKeyFromDir(ctx, dir, cfg); err != nil || !bytes.Equal(master, got) {
		t.Fatalf("protected read failed: %v", err)
	}
}
