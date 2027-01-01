package custody

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/vault"
)

const recoveryFixturePass = "synthetic-restore-only"
const recoveryFixtureRPC = "https://api.devnet.solana.com"

func recoveryFixture(t *testing.T) *Service {
	t.Helper()
	s, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRecoveryEncryptedIndividual(t *testing.T) {
	ctx := t.Context()
	f := newTransferFixture(t, false)
	if _, err := f.s.SetEVMFreeze(ctx, f.wallet.ID, true, "test", "owner"); err != nil {
		t.Fatal(err)
	}
	raw, _, err := f.s.ExportEVMEncryptedRecovery(ctx, f.wallet.ID, recoveryFixturePass, "owner")
	if err != nil {
		t.Fatal(err)
	}
	f.cfg.DataDir = t.TempDir()
	f.open(t)
	w, err := f.s.ImportEVMEncryptedRecovery(ctx, raw, recoveryFixturePass, "Restored", "", "https://test.rpc.example")
	if err != nil {
		t.Fatal(err)
	}
	f.open(t)
	w, err = f.s.GetEVMWallet(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := w.Policy
	if w.Address != f.wallet.Address || !p.Frozen || p.AllowAgents || p.ApprovalMode != ApprovalManualReview || p.MaxPerTxWei != "0" || p.MaxDailyWei != "0" {
		t.Error("EVM recovery changed identity or enabled spending")
	}
	f.wallet = w
	if _, err := f.send(ctx); err == nil || f.sends != 0 {
		t.Error("restored EVM key dispatched")
	}
}

func checkRecoveryFrozen(t *testing.T, w WalletPublic) {
	t.Helper()
	p := w.Policy
	if !p.Frozen || p.ApprovalMode != ApprovalManualReview || p.AutoConfirmManual || len(p.Operations)+len(p.Programs)+len(p.Destinations)+len(p.TokenCaps)+len(w.Connections.AgentIDs) != 0 || p.PolicyHash != ComputePolicyHash(p) {
		t.Errorf("restored %s has invalid restrictions", w.Role)
	}
}

func TestRecoveryClusterAllChildren(t *testing.T) {
	ctx := t.Context()
	s := recoveryFixture(t)
	id, ws, err := s.CreateNativeWalletCluster(ctx, "Synthetic", 3, RoleVault, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.DeriveNextClusterWallet(ctx, id, "Fourth", RoleTrading, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	ws = append(ws, child)
	raw, _, err := s.ExportEncryptedRecovery(ctx, child.ID, recoveryFixturePass, "owner")
	if err != nil {
		t.Fatal(err)
	}
	single, err := recoveryFixture(t).ImportEncryptedRecovery(ctx, raw, recoveryFixturePass, "Single", "", recoveryFixtureRPC)
	if err != nil || single.PublicKey != child.PublicKey {
		t.Fatal("single restore", err)
	}
	checkRecoveryFrozen(t, single)
	tree, _, err := s.ExportEncryptedHDRootRecovery(ctx, id, recoveryFixturePass, "owner")
	if err != nil {
		t.Fatal(err)
	}
	dst := recoveryFixture(t)
	rid, got, err := dst.ImportEncryptedHDRootRecovery(ctx, tree, recoveryFixturePass, "Destination", 2, RoleTrading, recoveryFixtureRPC)
	if err != nil || len(got) != len(ws) {
		t.Fatalf("restored %d of %d: %v", len(got), len(ws), err)
	}
	for i, w := range got {
		if w.Role != ws[i].Role || w.PublicKey != ws[i].PublicKey || w.DerivationPath != ws[i].DerivationPath {
			t.Errorf("identity or role mismatch at %d", i)
		}
		checkRecoveryFrozen(t, w)
	}
	next, err := dst.DeriveNextClusterWallet(ctx, rid, "Next", RoleVault, recoveryFixtureRPC)
	if err != nil || next.DerivationPath != FormatSolanaDerivationPath(4) {
		t.Fatal("incorrect continuation", err)
	}
}

func TestRecoveryLegacyCluster(t *testing.T) {
	pkg := HDRootRecoveryPackage{Version: 1, Format: "fased-hd-root-recovery-v1", RootID: "old", Name: "Legacy", NextIndex: 26, KDF: "argon2id", KDFTime: 1, KDFMemory: 1024, KDFThreads: 1, Salt: make([]byte, 16), Nonce: make([]byte, 12)}
	key := vault.DeriveKey(recoveryFixturePass, pkg.Salt, 1, 1024, 1)
	defer clear(key)
	seed := make([]byte, 64)
	var err error
	pkg.Ciphertext, err = vault.SealAESGCM(key, pkg.Nonce, seed, []byte("fased-hd-root-recovery-v1:v1:old:Legacy:26:argon2id:1:1024:1"))
	if err != nil {
		t.Fatal(err)
	}
	dst := recoveryFixture(t)
	restore := func(p HDRootRecoveryPackage) ([]WalletPublic, error) {
		raw, _ := json.Marshal(p)
		_, ws, e := dst.ImportEncryptedHDRootRecovery(t.Context(), raw, recoveryFixturePass, "Legacy", 2, RoleTrading, recoveryFixtureRPC)
		return ws, e
	}
	for _, mutate := range []func(*HDRootRecoveryPackage){func(p *HDRootRecoveryPackage) { p.NextIndex = 2 }, func(p *HDRootRecoveryPackage) { p.Version = 3 }, func(p *HDRootRecoveryPackage) { p.Format = "unknown" }} {
		bad := pkg
		mutate(&bad)
		if _, err := restore(bad); err == nil {
			t.Fatal("accepted invalid metadata")
		}
	}
	ws, err := restore(pkg)
	if err != nil || len(ws) != 26 {
		t.Fatalf("legacy restored %d: %v", len(ws), err)
	}
	for i, w := range ws {
		child, err := DeriveSLIP10Ed25519(seed, SolanaDerivationPath(uint32(i)))
		if err != nil {
			t.Fatal(err)
		}
		pub, priv := child.Ed25519KeyPair()
		clear(priv)
		child.Clear()
		if w.PublicKey != Base58Encode(pub) || w.Role != RoleVault {
			t.Fatal("legacy identity/role", i)
		}
		checkRecoveryFrozen(t, w)
	}
}

func TestRecoveryClusterRollbackAndUnknownRoles(t *testing.T) {
	ctx := t.Context()
	src := recoveryFixture(t)
	id, ws, err := src.CreateNativeWalletCluster(ctx, "Group", 2, RoleAgent, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	archive, _, err := src.ExportEncryptedHDRootRecovery(ctx, id, recoveryFixturePass, "owner")
	if err != nil {
		t.Fatal(err)
	}
	var pkg HDRootRecoveryPackage
	if err = json.Unmarshal(archive, &pkg); err != nil || pkg.Version != 2 {
		t.Fatal("expected v2", err)
	}
	key := vault.DeriveKey(recoveryFixturePass, pkg.Salt, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads)
	defer clear(key)
	dst := recoveryFixture(t)
	restore := func(raw []byte) ([]WalletPublic, error) {
		_, got, err := dst.ImportEncryptedHDRootRecovery(ctx, raw, recoveryFixturePass, "Recovery", 0, "", recoveryFixtureRPC)
		return got, err
	}
	for _, codes := range [][]byte{{255, 0}, {0}, {0, 0, 0}} {
		bad := pkg
		bad.Nonce, err = vault.RandomBytes(12)
		if err != nil {
			t.Fatal(err)
		}
		bad.Ciphertext, err = vault.SealAESGCM(key, bad.Nonce, append(make([]byte, 64), codes...), hdRootRecoveryAAD(bad))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(bad)
		if _, err = restore(raw); err == nil {
			t.Fatal("accepted invalid role metadata")
		}
	}
	if _, err = dst.db.Exec("CREATE TRIGGER interrupted BEFORE INSERT ON wallets WHEN (SELECT count(*) FROM wallets)=1 BEGIN SELECT RAISE(ABORT,'interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = restore(archive); err == nil {
		t.Fatal("import should fail at second wallet")
	}
	cfg := dst.cfg
	if err = dst.Close(); err != nil {
		t.Fatal(err)
	}
	dst, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	var n int
	if err = dst.db.QueryRow("SELECT (SELECT count(*) FROM hd_roots)+(SELECT count(*) FROM wallets)+(SELECT count(*) FROM wallet_keys)").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial recovery", n, err)
	}
	if _, err = dst.db.Exec("DROP TRIGGER interrupted"); err != nil {
		t.Fatal(err)
	}
	got, err := restore(archive)
	if err != nil || len(got) != 2 {
		t.Fatal("restart recovery", err)
	}
	for i, w := range got {
		if w.PublicKey != ws[i].PublicKey || w.Role != RoleAgent {
			t.Fatal("changed wallet", i)
		}
		checkRecoveryFrozen(t, w)
	}
}

func TestRecoveryExtendedClusterIPC(t *testing.T) {
	ctx := t.Context()
	source := recoveryFixture(t)
	id, original, err := source.CreateNativeWalletCluster(ctx, "Extended", 25, RoleTrading, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	extra, err := source.DeriveNextClusterWallet(ctx, id, "Beyond creation limit", RoleVault, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	original = append(original, extra)
	archive, _, err := source.ExportEncryptedHDRootRecovery(ctx, id, recoveryFixturePass, "owner")
	if err != nil {
		t.Fatal(err)
	}
	dst := recoveryFixture(t)
	if err := dst.ConfigureOwnerAuth(ctx, "SyntheticOwner1!"); err != nil {
		t.Fatal(err)
	}
	srv, err := StartSocketServer(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(ctx)
	cli, err := NewSocketClient(srv.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	proof, _, err := dst.AuthorizeOwnerAction(ctx, "SyntheticOwner1!", "restore", "*")
	if err != nil {
		t.Fatal(err)
	}
	rid, got, err := cli.ImportEncryptedHDRootRecovery(WithOwnerProof(ctx, proof), archive, recoveryFixturePass, "Extended", 25, RoleTrading, recoveryFixtureRPC)
	if err != nil || len(got) != 26 {
		t.Fatalf("recovered %d of 26: %v", len(got), err)
	}
	listed, err := cli.ListWallets(ctx)
	if err != nil || len(listed) != 26 {
		t.Fatal("incomplete inventory", len(listed), err)
	}
	byID := make(map[string]WalletPublic, len(listed))
	for _, w := range listed {
		byID[w.ID] = w
	}
	for i, w := range got {
		if !reflect.DeepEqual(w, byID[w.ID]) || w.HDRootID != rid || w.PublicKey != original[i].PublicKey || w.Role != original[i].Role || w.DerivationPath != original[i].DerivationPath {
			t.Fatalf("mismatched path %d", i)
		}
		checkRecoveryFrozen(t, w)
	}
}

func TestRecoveryClusterReplyBound(t *testing.T) {
	ctx := t.Context()
	source := recoveryFixture(t)
	id, _, err := source.CreateNativeWalletCluster(ctx, "Large", 2, RoleVault, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	dst := recoveryFixture(t)
	// Simulate the high-water mark of a large, now sparse legacy cluster.
	for _, n := range []int{10000, 10001} {
		if _, err = source.db.Exec("UPDATE hd_roots SET next_index=? WHERE id=?", n, id); err != nil {
			t.Fatal(err)
		}
		archive, _, err := source.ExportEncryptedHDRootRecovery(ctx, id, recoveryFixturePass, "owner")
		if n == 10001 {
			if err == nil {
				t.Fatal("accepted out of range derivation count")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = dst.importHDRoot(ctx, archive, recoveryFixturePass, "", recoveryFixtureRPC, false, nil)
		if err == nil || !strings.Contains(err.Error(), "response limit") {
			t.Fatalf("missing actionable response size error: %v", err)
		}
	}
	var n int
	if err = dst.db.QueryRow("SELECT (SELECT count(*) FROM hd_roots)+(SELECT count(*) FROM wallets)+(SELECT count(*) FROM wallet_keys)+(SELECT count(*) FROM audit_log)").Scan(&n); err != nil || n != 0 {
		t.Fatal("rejected import left state", n, err)
	}
}

func TestRecoveryExistingInventoryLimit(t *testing.T) {
	ctx := t.Context()
	src := recoveryFixture(t)
	id, _, err := src.CreateNativeWalletCluster(ctx, "Busy", 2, RoleVault, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	// A sparse archive still has to recover every previously derived address.
	if _, err := src.db.Exec("UPDATE hd_roots SET next_index=1024 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	raw, _, err := src.ExportEncryptedHDRootRecovery(ctx, id, recoveryFixturePass, "owner")
	if err != nil {
		t.Fatal(err)
	}
	dst := recoveryFixture(t)
	old, err := dst.CreateNativeWallet(ctx, "Existing", RoleVault, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	// Size the synthetic inventory without deriving thousands of unrelated keys.
	if _, err = dst.db.Exec("UPDATE wallets SET name=? WHERE id=?", strings.Repeat("x", 3<<20), old.ID); err != nil {
		t.Fatal(err)
	}
	restore := func() ([]WalletPublic, error) {
		_, ws, e := dst.importHDRoot(ctx, raw, recoveryFixturePass, "", recoveryFixtureRPC, false, nil)
		return ws, e
	}
	if _, err = restore(); err == nil || !strings.Contains(err.Error(), "response limit") {
		t.Fatal("combined inventory unchecked", err)
	}
	if _, err = dst.db.Exec("UPDATE wallets SET name=? WHERE id=?", old.Name, old.ID); err != nil {
		t.Fatal(err)
	}
	ws, err := restore()
	if err != nil || len(ws) != 1024 {
		t.Fatal("restore to smaller inventory", len(ws), err)
	}
	for i, w := range ws {
		if w.DerivationPath != FormatSolanaDerivationPath(uint32(i)) || w.Role != RoleVault {
			t.Fatal("missing or unsafe path", i)
		}
		checkRecoveryFrozen(t, w)
	}
}
