package wallets

import (
	"context"
	"errors"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

type removalBackend struct {
	balancesStub
	deletes, writes int
	expected        string
}

func (b *removalBackend) DeleteWallet(_ context.Context, id string) (bool, error) {
	b.deletes++
	if id != b.wallet.ID {
		return false, custody.ErrWalletNotFound
	}
	return true, nil
}

func (b *removalBackend) UpdatePolicy(_ context.Context, id string, p custody.WalletPolicy, loosen bool, revision, actor string) (custody.WalletPublic, error) {
	b.writes++
	if id != b.wallet.ID || revision != b.expected || loosen || actor != "owner" {
		return custody.WalletPublic{}, custody.ErrPolicyConflict
	}
	w := b.wallet
	w.Policy = p
	return w, nil
}

func TestRemovalDecision(t *testing.T) {
	w := custody.WalletPublic{ID: "vault", Role: custody.RoleVault, Custody: custody.CustodyNativeSigner, PublicKey: "pk"}
	w.Policy.PolicyHash = "r1"
	w.RPC.Configured = true
	w.RPC.Cluster = "devnet"
	valid := custody.BalanceResult{WalletID: w.ID, PublicKey: w.PublicKey, Cluster: w.RPC.Cluster, RemovalVerified: true, RecoveryExported: true, RemovalDigest: "fresh"}
	for _, tc := range []struct {
		name   string
		change func(*custody.BalanceResult)
		digest string
		ack    bool
		code   string
	}{
		{"unverified", func(b *custody.BalanceResult) { b.RemovalVerified = false }, "fresh", true, "wallet_balance_unverified"},
		{"foreign", func(b *custody.BalanceResult) { b.WalletID = "another" }, "fresh", true, "wallet_balance_unverified"},
		{"no recovery", func(b *custody.BalanceResult) { b.RecoveryExported = false }, "fresh", true, "wallet_removal_stale"},
		{"stale", nil, "old", true, "wallet_removal_stale"},
		{"dust", func(b *custody.BalanceResult) { b.Lamports = 50000 }, "fresh", false, ""},
		{"funded", func(b *custody.BalanceResult) { b.Lamports = 50001 }, "fresh", false, "wallet_funded_blocked"},
		{"tokens", func(b *custody.BalanceResult) { b.Tokens = []custody.TokenBalance{{AmountRaw: 1}} }, "fresh", false, "wallet_funded_blocked"},
		{"confirmed", func(b *custody.BalanceResult) { b.Lamports = 50001 }, "fresh", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &removalBackend{balancesStub: balancesStub{wallet: w, balance: valid}, expected: "r1"}
			if tc.change != nil {
				tc.change(&b.balance)
			}
			r := CheckRemoval(t.Context(), b, w, Obligations{})
			if !r.CanArchive() {
				t.Fatal("archive must not require a verified balance or backup")
			}
			deleted, err := r.Delete(t.Context(), tc.digest, tc.ack)
			if tc.code != "" {
				var conflict *RemovalConflict
				if deleted || b.deletes != 0 || !errors.As(err, &conflict) || conflict.Code != tc.code {
					t.Fatalf("deleted=%t calls=%d err=%v", deleted, b.deletes, err)
				}
			} else if err != nil || !deleted || b.deletes != 1 {
				t.Fatalf("calls=%d err=%v", b.deletes, err)
			}
		})
	}
}

func TestRemovalObligationScope(t *testing.T) {
	w := custody.WalletPublic{ID: "one", Custody: custody.CustodyWatch, Role: custody.RoleMining}
	w.Policy.PolicyHash = "r1"
	b := &removalBackend{balancesStub: balancesStub{wallet: w}, expected: "r1"}
	clear := Obligations{WalletID: w.ID, CanArchive: true, TasksVerified: true}
	for _, o := range []Obligations{
		{},
		{WalletID: "two", CanArchive: true, TasksVerified: true},
		{WalletID: w.ID, TasksVerified: true},
		{WalletID: w.ID, CanArchive: true},
		{WalletID: w.ID, CanArchive: true, TasksVerified: true, ActiveTasks: 1},
		{WalletID: w.ID, CanArchive: true, TasksVerified: true, BlockingReasons: []string{"pending"}},
	} {
		r := CheckRemoval(t.Context(), b, w, o)
		if r.CanArchive() || r.CanDelete() {
			t.Fatalf("cleared %+v", o)
		}
		if _, err := r.Archive(t.Context()); err == nil {
			t.Fatal("archive permitted")
		}
		if _, err := r.Delete(t.Context(), "", true); err == nil {
			t.Fatal("deletion permitted")
		}
	}
	if b.deletes != 0 || b.writes != 0 {
		t.Fatal("blocked command reached signer")
	}
	r := CheckRemoval(t.Context(), b, w, clear)
	b.expected = "r2"
	if _, err := r.Archive(t.Context()); !errors.Is(err, custody.ErrPolicyConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	b.expected = "r1"
	if got, err := r.Archive(t.Context()); err != nil || !got.Policy.Archived {
		t.Fatalf("archive: %v", err)
	}
	w.Role = custody.RoleWatch
	r = CheckRemoval(t.Context(), b, w, Obligations{})
	if !r.CanDelete() {
		t.Fatal("watch entry requires native proof")
	}
	if ok, err := r.Delete(t.Context(), "", false); !ok || err != nil || b.deletes != 1 {
		t.Fatalf("watch deletion: %v", err)
	}
}

// A tightening operation still has to use the revision shown at preflight.
func TestRemovalStaleArchiveAtSigner(t *testing.T) {
	ctx := t.Context()
	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	w, err := svc.CreateNativeWallet(ctx, "Vault", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	stale := CheckRemoval(ctx, svc, w, Obligations{})
	missing := w.Policy
	missing.Archived = true
	if _, err := svc.UpdatePolicy(ctx, w.ID, missing, false, "", "owner"); !errors.Is(err, custody.ErrPolicyConflict) {
		t.Fatalf("missing archive revision: %v", err)
	}
	current, err := svc.UpdatePolicy(ctx, w.ID, w.Policy, false, w.Policy.PolicyHash, "owner")
	if err != nil || current.Policy.PolicyHash == w.Policy.PolicyHash {
		t.Fatalf("advance revision: %v", err)
	}
	if _, err := stale.Archive(ctx); !errors.Is(err, custody.ErrPolicyConflict) {
		t.Fatalf("expected stale archive to be rejected, got %v", err)
	}
	got, err := svc.GetWallet(ctx, w.ID)
	if err != nil || got.Policy.Archived || got.Policy.PolicyHash != current.Policy.PolicyHash {
		t.Fatalf("stale archive changed policy: %v", err)
	}
	archived, err := CheckRemoval(ctx, svc, got, Obligations{}).Archive(ctx)
	if err != nil || !archived.Policy.Archived {
		t.Fatalf("current revision rejected: %v", err)
	}
}

type lockedRemoval struct{ removalBackend }

func (*lockedRemoval) FetchBalance(context.Context, string) (custody.BalanceResult, error) {
	return custody.BalanceResult{}, custody.ErrVaultLocked
}

func TestRemovalLockedAndResume(t *testing.T) {
	w := custody.WalletPublic{ID: "vault", Role: custody.RoleVault, Custody: custody.CustodyNativeSigner}
	w.RPC.Configured = true
	locked := &lockedRemoval{}
	r := CheckRemoval(t.Context(), locked, w, Obligations{})
	if !r.CanArchive() || r.CanDelete() {
		t.Fatal("locked balance is not a verified zero")
	}
	if _, err := r.Delete(t.Context(), "", true); err == nil || locked.deletes != 0 {
		t.Fatal("locked deletion reached signer")
	}
	w.Role = custody.RoleMining
	w.Policy.Draining = true
	resume, ok := Reactivate.Change(w)
	digest, err := resume.SettingsProof(w)
	if !ok || err != nil || digest == "" || digest != custody.PolicyProof(w, resume.Policy, nil) {
		t.Fatalf("Resume must still require the scoped owner proof: %v", err)
	}
}
