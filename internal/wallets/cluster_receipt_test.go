//go:build !windows

package wallets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

type receiptProbe struct {
	custody.Backend
	crash  string
	change string
	calls  atomic.Int32
}

func (p *receiptProbe) ImportEncryptedHDRootRecovery(ctx context.Context, raw []byte, pass, name string, n int, role, rpc string) (string, []custody.WalletPublic, error) {
	p.calls.Add(1)
	if p.crash == "before" {
		os.Exit(77)
	}
	if p.crash == "after" {
		ctx = custody.WithHDRecoveryReceipt(ctx, func(string, string, []string) error { os.Exit(77); return nil })
		return p.Backend.ImportEncryptedHDRootRecovery(ctx, raw, pass, name, n, role, rpc)
	}
	return "", nil, errors.New("unexpected replay")
}
func (p *receiptProbe) VerifyAuditChain(ctx context.Context) (int, error) {
	if p.change == "audit" {
		return 0, errors.New("audit unavailable")
	}
	return p.Backend.VerifyAuditChain(ctx)
}

func (p *receiptProbe) ListWallets(ctx context.Context) ([]custody.WalletPublic, error) {
	w, err := p.Backend.ListWallets(ctx)
	if err != nil || len(w) < 2 {
		return w, err
	}
	switch p.change {
	case "unavailable":
		return nil, errors.New("offline")
	case "partial":
		return w[:1], nil
	case "address":
		w[0].PublicKey = "changed"
	case "role":
		w[0].Role = "other"
	case "order":
		w[0].DerivationPath, w[1].DerivationPath = w[1].DerivationPath, w[0].DerivationPath
	case "duplicate":
		w = append(w, w[0])
	case "unfrozen":
		w[0].Policy.Frozen = false
	case "root":
		w[0].HDRootID = "other"
	}
	return w, nil
}

func TestClusterReceiptCrash(t *testing.T) {
	const password = "synthetic-only-cluster-pass"
	const env = "FASED_TEST_HD_CRASH_DIR"
	ctx := t.Context()
	signer := func(dir string) *custody.Service {
		s, err := custody.NewService(custody.Config{DataDir: dir, FastKDF: true, FixtureMode: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	open := func(dir string, p *receiptProbe) *Service {
		return &Service{Dir: dir, Backend: func() (custody.Backend, error) { return p, nil }}
	}
	if dir := os.Getenv(env); dir != "" {
		src := signer(filepath.Join(dir, "src"))
		root, _, err := src.CreateNativeWalletCluster(ctx, "fixture", 2, custody.RoleAgent, custody.OfficialDevnetRPC)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = src.DeriveNextClusterWallet(ctx, root, "third", custody.RoleTrading, custody.OfficialDevnetRPC); err != nil {
			t.Fatal(err)
		}
		raw, _, err := src.ExportEncryptedHDRootRecovery(ctx, root, password, "owner")
		if err != nil {
			t.Fatal(err)
		}
		dst := signer(filepath.Join(dir, "dst"))
		srv, err := custody.StartSocketServer(dst)
		if err != nil {
			t.Fatal(err)
		}
		cli, err := custody.NewSocketClient(srv.SocketPath())
		if err != nil {
			t.Fatal(err)
		}
		if err = dst.ConfigureOwnerAuth(ctx, "SyntheticOwner1!"); err != nil {
			t.Fatal(err)
		}
		preview, err := dst.PreviewEncryptedHDRootRecovery(ctx, raw, password)
		if err != nil {
			t.Fatal(err)
		}
		proof, _, err := dst.AuthorizeOwnerAction(ctx, "SyntheticOwner1!", "restore", "*")
		if err != nil {
			t.Fatal(err)
		}
		p := &receiptProbe{Backend: cli, crash: os.Getenv("FASED_TEST_HD_EDGE")}
		approved := custody.WithOwnerProof(ctx, proof)
		approved = WithRecoveryEvidence(approved, RecoveryMembers(preview))
		_, _, err = open(dir, p).ImportWalletClusterHDRootRecovery(approved, raw, password, "Recovered", 0, "", custody.OfficialDevnetRPC)
		t.Fatal("failed to interrupt", err)
	}
	for _, edge := range []string{"before", "after"} {
		t.Run(edge, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClusterReceiptCrash$")
			cmd.Env = append(os.Environ(), env+"="+dir, "FASED_TEST_HD_EDGE="+edge)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 77 {
				t.Fatalf("child %v %s", err, out)
			}
			p := &receiptProbe{Backend: signer(filepath.Join(dir, "dst"))}
			s := open(dir, p)
			marker := s.walletClustersPath() + ".tmp"
			raw, err := os.ReadFile(marker)
			if err != nil || len(raw) == 0 || bytes.Contains(raw, []byte(password)) || bytes.Contains(raw, []byte("ciphertext")) {
				t.Fatal("missing or unsafe pending evidence", err)
			}
			for _, change := range []string{"audit", "unavailable", "partial", "address", "role", "order", "duplicate", "unfrozen", "root"} {
				p.change = change
				rows, _ := s.ListWalletClusters(ctx)
				prior, e := os.ReadFile(marker)
				if len(rows) != 0 || e != nil || !bytes.Equal(prior, raw) {
					t.Fatal("accepted changed evidence", change)
				}
			}
			p.change = ""
			if edge == "before" {
				rows, _ := s.ListWalletClusters(ctx)
				if len(rows) != 0 {
					t.Fatal("invented registration")
				}
				if _, _, err := s.ImportWalletClusterHDRootRecovery(ctx, []byte("{}"), password, "test", 0, "", ""); err == nil || p.calls.Load() != 0 {
					t.Fatal("retried uncertain import")
				}
				return
			}
			var pending pendingRecovery
			if err = json.Unmarshal(raw, &pending); err != nil {
				t.Fatal(err)
			}
			retry := WithRecoveryEvidence(ctx, pending.Members)
			var wg sync.WaitGroup
			for range 4 {
				wg.Go(func() { _, _ = s.ListWalletClusters(ctx) })
				wg.Go(func() {
					if _, _, e := s.ImportWalletClusterHDRootRecovery(retry, []byte("{}"), password, "test", 0, "", ""); !errors.Is(e, custody.ErrPolicyConflict) {
						t.Error("retry", e)
					}
				})
			}
			wg.Wait()
			rows, err := open(dir, p).ListWalletClusters(ctx)
			if err != nil || len(rows) != 1 || len(rows[0].WalletIDs) != 3 || !rows[0].Frozen || rows[0].Role != custody.RoleAgent || rows[0].Name != "Recovered" || p.calls.Load() != 0 {
				t.Fatal("missing registration or replay", err)
			}
			if _, err = os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("pending after recovery")
			}
			// Simulate termination after publishing metadata, before unlinking the intent.
			if err = os.WriteFile(marker, raw, 0600); err != nil {
				t.Fatal(err)
			}
			again, err := open(dir, p).ListWalletClusters(ctx)
			if err != nil || len(again) != 1 || again[0].ID != rows[0].ID || p.calls.Load() != 0 {
				t.Fatal("republished cluster", err)
			}
			if _, err = os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("marker retained after durable publish")
			}
			for i, id := range rows[0].WalletIDs {
				w, err := p.GetWallet(ctx, id)
				if err != nil || w.HDRootID != rows[0].HDRootID || w.DerivationPath != custody.FormatSolanaDerivationPath(uint32(i)) || !w.Policy.Frozen {
					t.Fatal("invalid member", i, err)
				}
			}
		})
	}
}
