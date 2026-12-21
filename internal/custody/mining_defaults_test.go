package custody

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMiningDefaultsInheritPinnedNetwork(t *testing.T) {
	for _, network := range []string{"devnet", "mainnet-beta"} {
		t.Run(network, func(t *testing.T) {
			ctx := t.Context()
			s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			rpc, err := s.SetDefaultRPC(ctx, "https://api."+network+".solana.com", "", "owner")
			if err != nil || rpc.Cluster != network {
				t.Fatalf("network %s: %v", rpc.Cluster, err)
			}
			w, err := s.CreateNativeWalletWithOptions(ctx, NativeWalletCreateOptions{Name: "Ready", Role: RoleMining, ReadyDefaults: true, MaxPerTxLamports: 60000000})
			if err != nil {
				t.Fatal(err)
			}
			check := func(w WalletPublic) {
				m := w.Policy.Mining
				if m == nil || m.Cluster != network || m.AllowMainnet || m.AllowPasswordlessSessions || m.MaxSOLPerRoundLamport != w.Policy.SOLCap.MaxPerTxRaw {
					t.Errorf("inconsistent policy for %s on %s", w.Name, network)
					return
				}
				if network == "mainnet-beta" && (m.ProgramID != "" || m.AutoClaim || ValidateMiningPolicyForUpdate(m) == nil) {
					t.Error("unverified Mainnet enabled")
				}
				if network == "devnet" && (m.ProgramID == "" || ValidateMiningPolicyForUpdate(m) != nil) {
					t.Error("Devnet binding missing")
				}
			}
			check(w)
			if w.MiningConfigured() != (network == "devnet") || slices.Contains(w.Capabilities, "tasks") != (network == "devnet") {
				t.Fatal("unexpected readiness")
			}
			if network == "mainnet-beta" {
				frozen := w.Policy
				frozen.Frozen = true
				if _, err := s.UpdatePolicy(ctx, w.ID, frozen, false, w.Policy.PolicyHash, "owner"); err != nil {
					t.Fatal(err)
				}
				w, err = s.GetWallet(ctx, w.ID)
				if err != nil || !w.Policy.Frozen {
					t.Fatal("inactive wallet did not freeze")
				}
				changed := w.Policy
				changed.Mining.AllowSelfKeeper = true
				if _, err := s.UpdatePolicy(ctx, w.ID, changed, true, w.Policy.PolicyHash, "owner"); err == nil {
					t.Fatal("dormant policy accepted automatic execution")
				}
			}
			root, group, err := s.CreateNativeWalletCluster(ctx, "Pool", 2, RoleMining, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, member := range group {
				check(member)
				checkInactive(t, member)
			}
			child, err := s.DeriveNextClusterWallet(ctx, root, "Child", RoleMining, "", ClusterPolicyTemplate{MaxPerTxLamports: 100, MaxDailyLamports: 200})
			if err != nil {
				t.Fatal(err)
			}
			check(child)
			checkInactive(t, child)
			if child.Policy.Mining.MaxSOLPerRoundLamport != 100 || child.Policy.Mining.MaxDailySOLLamports != 200 {
				t.Fatal("template lost")
			}
			legacy, err := s.CreateNativeWallet(ctx, "Legacy", RoleMining, "")
			if err != nil {
				t.Fatal(err)
			}
			// Model the stored row produced before network binding was introduced.
			check(legacy)
			checkInactive(t, legacy)
			baseline := DefaultBaselinePolicy(RoleMining)
			raw, _ := json.Marshal(baseline)
			if _, err := s.db.ExecContext(ctx, `UPDATE wallets SET policy_json=?,policy_acknowledged=0 WHERE id=?`, string(raw), legacy.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.UpgradeLegacyUnconfiguredWallets(ctx); err != nil {
				t.Fatal(err)
			}
			upgraded, err := s.GetWallet(ctx, legacy.ID)
			if err != nil {
				t.Fatal(err)
			}
			check(upgraded)
			checkInactive(t, upgraded)
			if upgraded.PolicyAcknowledged || upgraded.Policy.Version != 2 {
				t.Fatal("invalid legacy migration")
			}
			if err := s.UpgradeLegacyUnconfiguredWallets(ctx); err != nil {
				t.Fatal(err)
			}
			twice, err := s.GetWallet(ctx, legacy.ID)
			if err != nil || twice.Policy.PolicyHash != upgraded.Policy.PolicyHash {
				t.Fatal("migration not idempotent")
			}
			kept, err := s.GetWallet(ctx, w.ID)
			if err != nil || kept.Policy.PolicyHash != w.Policy.PolicyHash {
				t.Fatal("changed configured wallet")
			}
		})
	}
}

func checkInactive(t *testing.T, w WalletPublic) {
	t.Helper()
	if w.MiningConfigured() || w.Policy.Mining == nil || w.Policy.Mining.AllowMainnet || w.Policy.Mining.AutoClaim || w.Policy.Mining.AllowPasswordlessSessions ||
		len(w.Policy.Operations) > 0 || w.Policy.AutoConfirmManual || w.Policy.ApprovalMode != ApprovalManualReview || slices.Contains(w.Capabilities, "tasks") {
		t.Fatalf("unexpected grant for %s", w.Name)
	}
}

func TestMiningCreationAndRecovery(t *testing.T) {
	for _, network := range []string{"devnet", "mainnet-beta"} {
		t.Run(network, func(t *testing.T) {
			ctx := t.Context()
			service := func() *Service {
				s, e := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { s.Close() })
				return s
			}
			s, restored := service(), service()
			rpc := "https://api." + network + ".solana.com"
			if _, err := s.CreateNativeWallet(ctx, "Missing", RoleMining, ""); err == nil {
				t.Fatal("missing default")
			}
			if _, _, err := s.CreateNativeWalletCluster(ctx, "Missing", 2, RoleMining, ""); err == nil {
				t.Fatal("missing group default")
			}
			w, err := s.CreateNativeWalletWithOptions(ctx, NativeWalletCreateOptions{Name: "Explicit", Role: RoleMining, PrimaryRPCURL: rpc, ReadyDefaults: true})
			if err != nil || w.Policy.Mining == nil || w.Policy.Mining.Cluster != network || w.MiningConfigured() != (network == "devnet") {
				t.Fatalf("explicit: %v", err)
			}
			root, group, err := s.CreateNativeWalletCluster(ctx, "Team", 1, RoleMining, rpc)
			if err != nil {
				t.Fatal(err)
			}
			checkInactive(t, group[0])
			if _, err := s.DeriveNextClusterWallet(ctx, root, "Missing", RoleMining, ""); err == nil {
				t.Fatal("missing child default")
			}
			child, err := s.DeriveNextClusterWallet(ctx, root, "Child", RoleMining, rpc)
			if err != nil {
				t.Fatal(err)
			}
			checkInactive(t, child)
			const pass = "isolated-recovery-fixture-only"
			key, _, err := s.ExportEncryptedRecovery(ctx, w.ID, pass, "owner")
			if err != nil {
				t.Fatal(err)
			}
			tree, _, err := s.ExportEncryptedHDRootRecovery(ctx, root, pass, "owner")
			if err != nil {
				t.Fatal(err)
			}
			pub, private, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			defer clear(private)
			var sequence [ed25519.PrivateKeySize]byte
			copy(sequence[:], private)
			raw, err := json.Marshal(sequence)
			clear(sequence[:])
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "test-wallet.json")
			if err := os.WriteFile(file, raw, 0600); err != nil {
				t.Fatal(err)
			}
			clear(raw)
			if _, err := restored.ImportSolanaKeypairFile(ctx, file, "Key", RoleMining, ""); err == nil {
				t.Fatal("key import without RPC")
			}
			if _, err := restored.ImportEncryptedRecovery(ctx, key, pass, "Restored", RoleMining, ""); err == nil {
				t.Fatal("restore without RPC")
			}
			if _, _, err := restored.ImportEncryptedHDRootRecovery(ctx, tree, pass, "Recovered", 2, RoleMining, ""); err == nil {
				t.Fatal("HD restore without RPC")
			}
			if got, err := restored.ListWallets(ctx); err != nil || len(got) != 0 {
				t.Fatal("failed import left wallets")
			}
			for _, url := range []string{"", rpc} {
				target := restored
				if url != "" {
					target = service()
				} else if _, err := target.SetDefaultRPC(ctx, rpc, "", "owner"); err != nil {
					t.Fatal(err)
				}
				imported, err := target.ImportSolanaKeypairFile(ctx, file, "Key", RoleMining, url)
				if err != nil {
					t.Fatal(err)
				}
				single, err := target.ImportEncryptedRecovery(ctx, key, pass, "Restored", RoleMining, url)
				if err != nil {
					t.Fatal(err)
				}
				_, children, err := target.ImportEncryptedHDRootRecovery(ctx, tree, pass, "Recovered", 2, RoleMining, url)
				if err != nil {
					t.Fatal(err)
				}
				if len(children) != 2 {
					t.Fatal("lost HD children")
				}
				for i, member := range append(children, single, imported) {
					checkInactive(t, member)
					if member.Policy.Mining.Cluster != network || member.RPC.UsingDefaultRPC != (url == "") || member.PublicKey != []string{group[0].PublicKey, child.PublicKey, w.PublicKey, Base58Encode(pub)}[i] {
						t.Fatal("import pin or identity changed")
					}
				}
			}
		})
	}
}

func TestMiningRPCChangesFailClosed(t *testing.T) {
	ctx := t.Context()
	const dev = "https://api.devnet.solana.com"
	const main = "https://api.mainnet-beta.solana.com"
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		genesis := SolanaMainnetGenesis
		if strings.Contains(r.URL.Hostname(), "devnet") {
			genesis = SolanaDevnetGenesis
		}
		return mockSolanaRPCTransport(genesis, "", 0, false).RoundTrip(r)
	})
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true, RPCTransport: transport})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SetDefaultRPC(ctx, dev, main, "owner"); err == nil || !strings.Contains(err.Error(), "disagrees") {
		t.Fatalf("mismatched backup: %v", err)
	}
	if _, err := s.SetDefaultRPC(ctx, dev, "", "owner"); err != nil {
		t.Fatal(err)
	}
	pending, _, err := s.resolveWalletCreateRPC(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.CreateNativeWallet(ctx, "Pinned", RoleMining, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDefaultRPC(ctx, main, "", "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("inherited switch: %v", err)
	}
	if _, err := s.SetWalletRPC(ctx, w.ID, main, "", "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("direct switch: %v", err)
	}
	if _, err := s.SetWalletRPC(ctx, w.ID, dev, "", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDefaultRPC(ctx, main, "", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetWalletRPC(ctx, w.ID, "", "", "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("reset: %v", err)
	}
	s.mu.Lock()
	err = s.checkCreateRPCLocked(ctx, RoleMining, pending)
	s.mu.Unlock()
	if err == nil {
		t.Fatal("stale creation allowed")
	}
	current, err := s.GetWallet(ctx, w.ID)
	if err != nil || current.RPC.Cluster != "devnet" || current.Policy.PolicyHash != w.Policy.PolicyHash {
		t.Fatal("pin changed")
	}
}

func TestRetiredWalletIDNeverReassigned(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true, RequireOwnerAuth: true, RPCTransport: multiEndpointMockTransport{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const ownerPass = "isolated-owner-fixture-2026"
	if err := s.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatal(err)
	}
	socket, err := StartSocketServerAt(s, filepath.Join(t.TempDir(), "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close(ctx)
	client, err := NewSocketClient(socket.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	const rpc = "https://api.devnet.solana.com"
	retire := func(w WalletPublic) {
		if _, err := s.DeleteWallet(ctx, w.ID); !errors.Is(err, ErrPolicyDenied) {
			t.Fatal("unbound removal accepted")
		}
		if _, _, err := s.ExportEncryptedRecovery(ctx, w.ID, "fixture-only-backup-confirmation", "owner"); err != nil {
			t.Fatal(err)
		}
		b, err := client.FetchBalance(ForRemovalBalance(ctx), w.ID)
		if err != nil || !b.RecoveryExported || b.RemovalDigest == "" {
			t.Fatalf("missing recovery proof %v", err)
		}
		if _, err := s.DeleteWallet(WithRemovalDigest(ctx, "stale"), w.ID); !errors.Is(err, ErrPolicyConflict) {
			t.Fatal("stale removal accepted")
		}
		bound := WithRemovalDigest(ctx, b.RemovalDigest)
		if _, err := client.DeleteWallet(bound, w.ID); !errors.Is(err, ErrOwnerAuthRequired) {
			t.Fatalf("digest without owner proof: %v", err)
		}
		proof, _, err := s.AuthorizeOwnerActionBound(ctx, ownerPass, "delete", w.ID, b.RemovalDigest)
		if err != nil {
			t.Fatal(err)
		}
		if deleted, err := client.DeleteWallet(WithOwnerProof(bound, proof), w.ID); err != nil || !deleted {
			t.Fatalf("retire: %v", err)
		}
	}
	old, err := s.CreateNativeWallet(ctx, "Miner", RoleMining, rpc)
	if err != nil {
		t.Fatal(err)
	}
	retire(old)
	replacement, err := s.CreateNativeWallet(ctx, "Miner", RoleMining, rpc)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.ID == old.ID || replacement.PublicKey == old.PublicKey {
		t.Error("new key inherited retired identity")
	}
	root, members, err := s.CreateNativeWalletCluster(ctx, "Group", 1, RoleMining, rpc)
	if err != nil {
		t.Fatal(err)
	}
	retire(members[0])
	next, err := s.DeriveNextClusterWallet(ctx, root, members[0].Name, RoleMining, rpc)
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == members[0].ID {
		t.Error("derived key inherited retired identity")
	}
	_, other, err := s.CreateNativeWalletCluster(ctx, "Group", 1, RoleMining, rpc)
	if err != nil {
		t.Fatal(err)
	}
	if other[0].ID == members[0].ID {
		t.Error("new cluster inherited retired identity")
	}
}

func TestWalletReviewNetworkChange(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true, AllowMainnetCustody: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SetDefaultRPC(ctx, OfficialDevnetRPC, "", "owner"); err != nil {
		t.Fatal(err)
	}
	source, err := s.CreateNativeWalletWithOptions(ctx, NativeWalletCreateOptions{Name: "Owner", Role: RoleTrading, ReadyDefaults: true})
	if err != nil {
		t.Fatal(err)
	}
	dest, err := s.CreateNativeWallet(ctx, "Savings", RoleVault, "")
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.PrepareReview(ctx, PrepareReviewRequest{WalletID: source.ID, Operation: "solana.nativeTransfer", Destination: dest.PublicKey, AmountRaw: 1000000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDefaultRPC(ctx, OfficialMainnetRPC, "", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecuteNativeReview(ctx, source.ID, rev.ID, "owner"); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("review must expire after network switch, got %v", err)
	}
}

func TestMiningLegacyPreservesRestrictedWallets(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, state := range []string{"draining", "archived", "frozen", "configured", "connections", "missing-default"} {
		t.Run(state, func(t *testing.T) {
			w, err := s.CreateNativeWallet(ctx, state, RoleMining, OfficialDevnetRPC)
			if err != nil {
				t.Fatal(err)
			}
			p := DefaultBaselinePolicy(RoleMining)
			c := DefaultConnections()
			rpc := w.RPC
			switch state {
			case "draining":
				p.Draining = true
			case "archived":
				p.Archived = true
			case "frozen":
				p.Frozen = true
			case "configured":
				p.MinReserveLamports = 1
			case "connections":
				c.SweepToWalletID = "vault"
			case "missing-default":
				rpc = WalletRPCStatus{UsingDefaultRPC: true}
			}
			p.PolicyHash = ComputePolicyHash(p)
			polRaw, _ := json.Marshal(p)
			conRaw, _ := json.Marshal(c)
			rpcRaw, _ := json.Marshal(rpc)
			if _, err := s.db.ExecContext(ctx, `UPDATE wallets SET policy_json=?,connections_json=?,rpc_status_json=? WHERE id=?`, string(polRaw), string(conRaw), string(rpcRaw), w.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.UpgradeLegacyUnconfiguredWallets(ctx); err != nil {
				t.Fatal(err)
			}
			kept, err := s.GetWallet(ctx, w.ID)
			if err != nil || kept.Policy.PolicyHash != p.PolicyHash || kept.Policy.Mining != nil || ComputeConnectionsHash(kept.Connections) != ComputeConnectionsHash(c) {
				t.Fatal("changed restricted wallet")
			}
		})
	}
}

func TestWalletRoleDefaults(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SetDefaultRPC(ctx, OfficialDevnetRPC, "", "owner"); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{RoleTrading, RoleAgent, RoleMining, RoleVault, RoleWatch, "unknown"} {
		t.Run(role, func(t *testing.T) {
			w, err := s.CreateNativeWalletWithOptions(ctx, NativeWalletCreateOptions{Role: role, ReadyDefaults: true, MaxPerTxLamports: 200, MaxDailyLamports: 100})
			if role == RoleWatch || role == "unknown" {
				if err == nil {
					t.Fatal("invalid signing role")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if w.Policy.SOLCap.MaxDailyRaw > 100 || w.Policy.SOLCap.MaxPerTxRaw > 100 {
				t.Fatal("raised the requested daily ceiling")
			}
			if w.Connections.AllowTradeBots != (role == RoleAgent) || (w.Policy.Mining != nil) != (role == RoleMining) {
				t.Fatal("unexpected authority")
			}
			if role == RoleVault && (w.Policy.AutoConfirmManual || w.Policy.ApprovalMode != ApprovalManualReview) {
				t.Fatal("automatic vault")
			}
			if role != RoleMining {
				return
			}
			for _, op := range []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap", "jupiter.triggerV1", DeFiOpWithdraw} {
				_, err := s.PrepareReview(ctx, PrepareReviewRequest{WalletID: w.ID, Operation: op, IsBotOrAuto: true, AllowBridgeDeposit: true, AmountRaw: 1, Destination: w.PublicKey})
				want := ErrRoleDenied
				// Retired operations fail the global operation allowlist before role evaluation.
				if op == DeFiOpWithdraw {
					want = ErrPolicyDenied
				}
				if !errors.Is(err, want) {
					t.Fatalf("%s expected %v, got %v", op, want, err)
				}
			}
		})
	}
}
