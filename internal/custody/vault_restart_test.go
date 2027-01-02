package custody

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

const a6Password = "fixture-only-owner-secret"

func a6Open(t *testing.T, c Config) *Service {
	t.Helper()
	s, err := NewService(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func a6Config(t *testing.T) Config {
	return Config{RPCTransport: mockSolanaRPCTransport(SolanaDevnetGenesis, "", 0, false), DataDir: t.TempDir(), FastKDF: true, DaemonMode: true, KEKSource: m31KEKSource{key: make([]byte, 32)}}
}
func TestA6VaultRestart(t *testing.T) {
	for _, reason := range []string{"manual", "idle_timeout"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			cfg := a6Config(t)
			var delta atomic.Int64
			start := time.Now()
			cfg.Now = func() time.Time { return start.Add(time.Duration(delta.Load())) }
			s := a6Open(t, cfg)
			if err := s.ConfigureOwnerAuth(ctx, a6Password); err != nil {
				t.Fatal(err)
			}
			if _, e := s.SetIdleLockMinutes(ctx, 1, "owner"); e != nil {
				t.Fatal(e)
			}
			if reason == "manual" {
				if _, e := s.LockVault(ctx, reason, "owner"); e != nil {
					t.Fatal(e)
				}
			} else {
				delta.Store(int64(time.Minute))
			}
			before, e := s.GetVaultLockStatus(ctx)
			if e != nil || !before.Locked {
				t.Fatal(before, e)
			}
			if e = s.Close(); e != nil {
				t.Fatal(e)
			}
			s = a6Open(t, cfg)
			st, e := s.GetVaultLockStatus(ctx)
			if e != nil || !st.Locked || st.LockedAt != before.LockedAt || st.LockedReason != reason || len(s.masterKey) != 0 || !s.rpcCacheBlocked.Load() {
				t.Fatal("locked state lost on restart", st, e)
			}
			if _, e = s.CreateNativeWallet(ctx, "Blocked", RoleTrading, "https://api.devnet.solana.com"); !errors.Is(e, ErrVaultLocked) {
				t.Fatal(e)
			}
			if _, e = s.UnlockVault(ctx, "invalid-password"); e == nil {
				t.Fatal("wrong password")
			}
			if st, e = s.UnlockVault(ctx, a6Password); e != nil || st.Locked {
				t.Fatal(st, e)
			}
			if _, e = s.VerifyAuditChain(ctx); e != nil {
				t.Fatal(e)
			}
		})
	}
}
func TestA6UnlockReceipt(t *testing.T) {
	ctx := t.Context()
	s := a6Open(t, a6Config(t))
	if e := s.ConfigureOwnerAuth(ctx, a6Password); e != nil {
		t.Fatal(e)
	}
	if _, e := s.LockVault(ctx, "manual", "owner"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.db.Exec("CREATE TRIGGER block_receipt BEFORE INSERT ON audit_log BEGIN SELECT RAISE(IGNORE); END"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.UnlockVault(ctx, a6Password); e == nil || len(s.masterKey) != 0 || !s.rpcCacheBlocked.Load() {
		t.Fatal("unaudited unlock", e)
	}
	if _, e := s.SetIdleLockMinutes(ctx, 0, "owner"); e == nil {
		t.Fatal("unaudited policy change")
	}
}

type a6Gate struct {
	m31KEKSource
	wait             atomic.Bool
	entered, release chan struct{}
}

func (g *a6Gate) Key(ctx context.Context, dir string, create bool) ([]byte, error) {
	if g.wait.Swap(false) {
		close(g.entered)
		select {
		case <-g.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return g.m31KEKSource.Key(ctx, dir, create)
}
func TestA6RelockDuringUnwrap(t *testing.T) {
	ctx := t.Context()
	cfg := a6Config(t)
	g := &a6Gate{m31KEKSource: cfg.KEKSource.(m31KEKSource), entered: make(chan struct{}), release: make(chan struct{})}
	cfg.KEKSource = g
	s := a6Open(t, cfg)
	if e := s.ConfigureOwnerAuth(ctx, a6Password); e != nil {
		t.Fatal(e)
	}
	if _, e := s.LockVault(ctx, "manual", "owner"); e != nil {
		t.Fatal(e)
	}
	g.wait.Store(true)
	done := make(chan error, 1)
	go func() { _, e := s.UnlockVault(ctx, a6Password); done <- e }()
	select {
	case <-g.entered:
	case e := <-done:
		t.Fatal("no unwrap", e)
	case <-time.After(5 * time.Second):
		t.Fatal("blocked")
	}
	_, e := s.LockVault(ctx, "manual", "owner")
	close(g.release)
	if err := <-done; err == nil || e != nil || len(s.masterKey) != 0 {
		t.Fatal("late unlock", e, err)
	}
}

func TestA6ApprovalRollback(t *testing.T) {
	var delta atomic.Int64
	start := time.Now()
	cfg := a6Config(t)
	cfg.Now = func() time.Time { return start.Add(time.Duration(delta.Load())) }
	s := a6Open(t, cfg)
	proof, _, e := s.mintOwnerProof("vault-unlock", "*", "")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.storePasskeyChallenge("register", passkeyChallengeEntry{kind: "register", ownerProofVerified: true, expiresAt: start.Add(passkeyChallengeTTL)}); e != nil {
		t.Fatal(e)
	}
	delta.Store(int64(2 * (ownerProofTTL + passkeyChallengeTTL)))
	if s.hasAuthorizedPasskeyRegisterChallenge("register") {
		t.Fatal("expired challenge")
	}
	delta.Store(int64(time.Second))
	if s.hasAuthorizedPasskeyRegisterChallenge("register") {
		t.Error("restored challenge")
	}
	if e = s.ConsumeOwnerProof("vault-unlock", "*", proof); e == nil {
		t.Error("restored proof")
	}
}
func TestA6WalletUnfreezeFault(t *testing.T) {
	ctx := t.Context()
	for _, table := range []string{"wallets", "evm_wallets"} {
		t.Run(table, func(t *testing.T) {
			s := a6Open(t, a6Config(t))
			var change func(bool) error
			var frozen func() bool
			if table == "wallets" {
				w, e := s.CreateNativeWallet(ctx, "Sol", RoleTrading, "https://api.devnet.solana.com")
				if e != nil {
					t.Fatal(e)
				}
				change = func(on bool) error { _, e := s.SetFreeze(ctx, w.ID, on, "test", "owner"); return e }
				frozen = func() bool {
					x, e := s.GetWallet(ctx, w.ID)
					if e != nil {
						t.Fatal(e)
					}
					return x.Policy.Frozen
				}
			} else {
				w, e := s.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "EVM", Role: EVMRoleTrading})
				if e != nil {
					t.Fatal(e)
				}
				change = func(on bool) error { _, e := s.SetEVMFreeze(ctx, w.ID, on, "test", "owner"); return e }
				frozen = func() bool {
					x, e := s.GetEVMWallet(ctx, w.ID)
					if e != nil {
						t.Fatal(e)
					}
					return x.Policy.Frozen
				}
			}
			if e := change(true); e != nil {
				t.Fatal(e)
			}
			if _, e := s.db.Exec("CREATE TRIGGER skip_write BEFORE UPDATE ON " + table + " BEGIN SELECT RAISE(IGNORE); END"); e != nil {
				t.Fatal(e)
			}
			if e := change(false); e == nil || !frozen() {
				t.Error("ignored policy write", e)
			}
			if _, e := s.db.Exec("DROP TRIGGER skip_write; CREATE TRIGGER block_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT,'disk full'); END"); e != nil {
				t.Fatal(e)
			}
			if e := change(false); e == nil || !frozen() {
				t.Error("missing release receipt", e)
			}
			if _, e := s.db.Exec("DROP TRIGGER block_audit"); e != nil {
				t.Fatal(e)
			}
			if e := change(false); e != nil || frozen() {
				t.Fatal("release", e)
			}
			if _, e := s.db.Exec("CREATE TRIGGER skip_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(IGNORE); END"); e != nil {
				t.Fatal(e)
			}
			if e := change(true); e == nil || !frozen() {
				t.Fatal("restriction did not survive missing receipt", e)
			}
		})
	}
}

func TestA6ReadsDoNotExtendIdle(t *testing.T) {
	for _, label := range []string{"custody-evm-rpc:default:primary", "custody-rpc:default"} {
		t.Run(label, func(t *testing.T) {
			ctx := t.Context()
			cfg := a6Config(t)
			cfg.IdleLockTimeout = time.Minute
			var delta atomic.Int64
			start := time.Now()
			cfg.Now = func() time.Time { return start.Add(time.Duration(delta.Load())) }
			s := a6Open(t, cfg)
			s.mu.Lock()
			nonce, cipher, e := s.sealBytes(label, []byte("fixture"))
			s.mu.Unlock()
			if e != nil {
				t.Fatal(e)
			}
			delta.Store(int64(time.Second * 45))
			s.mu.Lock()
			_, e = s.openBytes(label, nonce, cipher)
			s.mu.Unlock()
			if e != nil {
				t.Fatal(e)
			}
			delta.Store(int64(time.Minute))
			if st, e := s.GetVaultLockStatus(ctx); e != nil || !st.Locked {
				t.Fatal("poll extended idle", st, e)
			}
		})
	}
}
func TestA6LockedWithoutOwner(t *testing.T) {
	ctx := t.Context()
	cfg := a6Config(t)
	s := a6Open(t, cfg)
	if _, e := s.LockVault(ctx, "manual", "owner"); e != nil {
		t.Fatal(e)
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s = a6Open(t, cfg)
	if _, e := s.UnlockVault(ctx, ""); !errors.Is(e, ErrOwnerAuthRequired) {
		t.Fatal("ownerless unlock", e)
	}
}
func TestA6LockAuditFault(t *testing.T) {
	ctx := t.Context()
	cfg := a6Config(t)
	s := a6Open(t, cfg)
	if e := s.ConfigureOwnerAuth(ctx, a6Password); e != nil {
		t.Fatal(e)
	}
	if _, e := s.db.Exec("CREATE TRIGGER skip_receipt BEFORE INSERT ON audit_log BEGIN SELECT RAISE(IGNORE); END"); e != nil {
		t.Fatal(e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if st, e := s.LockVault(cancelled, "manual", "owner"); e == nil || !st.Locked {
		t.Fatal(st, e)
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s = a6Open(t, cfg)
	if st, e := s.GetVaultLockStatus(ctx); e != nil || !st.Locked {
		t.Fatal(st, e)
	}
	if _, e := s.db.Exec("DROP TRIGGER skip_receipt;UPDATE signer_meta SET vault_lock='invalid'"); e != nil {
		t.Fatal(e)
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	if x, e := NewService(cfg); e == nil {
		x.Close()
		t.Fatal("corrupt latch opened")
	}
}

func TestA6ClientReconnect(t *testing.T) {
	ctx, cfg := t.Context(), a6Config(t)
	s := a6Open(t, cfg)
	if err := s.ConfigureOwnerAuth(ctx, a6Password); err != nil {
		t.Fatal(err)
	}
	server, owner := pageSocket(t, s)
	defer server.Close(context.Background())
	defer owner.Close()
	reader, err := NewSocketClient(server.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if st, err := reader.GetVaultLockStatus(ctx); err != nil || st.Locked {
		t.Fatal(st, err)
	}
	before, err := owner.LockVault(ctx, "manual", "owner")
	if err != nil || !before.Locked {
		t.Fatal(before, err)
	}
	check := func(c *SocketClient) {
		t.Helper()
		st, err := c.GetVaultLockStatus(ctx)
		if err != nil || !st.Locked || st.LockedAt != before.LockedAt || st.LockedReason != before.LockedReason {
			t.Fatal(st, err)
		}
		if _, err := c.CreateNativeWallet(ctx, "blocked", RoleTrading, "https://api.devnet.solana.com"); !errors.Is(err, ErrVaultLocked) {
			t.Fatal("expected locked vault", err)
		}
	}
	check(reader)
	if err := server.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.GetVaultLockStatus(ctx); err == nil {
		t.Fatal("disconnected client reported status")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, fresh := pageSocket(t, a6Open(t, cfg))
	defer restarted.Close(context.Background())
	defer fresh.Close()
	check(reader)
	check(fresh)
}
