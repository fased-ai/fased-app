package custody

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/vault"
)

// Use a sparse high-water mark so the test exercises the real exporter
// without performing thousands of unrelated wallet-create transactions.
func extendedArchive(t *testing.T, n int) []byte {
	t.Helper()
	ctx := t.Context()
	s := recoveryFixture(t)
	id, _, err := s.CreateNativeWalletCluster(ctx, "Long cluster", 2, RoleAgent, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE hd_roots SET next_index=? WHERE id=?", n-1, id); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DeriveNextClusterWallet(ctx, id, "Final", RoleTrading, recoveryFixtureRPC); err != nil {
		t.Fatal(err)
	}
	raw, _, err := s.ExportEncryptedHDRootRecovery(ctx, id, recoveryFixturePass, "owner")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func pageSocket(t *testing.T, svc *Service) (*SocketServer, *SocketClient) {
	t.Helper()
	srv, err := StartSocketServer(svc)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := NewSocketClient(srv.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	return srv, cli
}

func restoreProof(t *testing.T, s *Service) context.Context {
	t.Helper()
	if err := s.ConfigureOwnerAuth(t.Context(), "SyntheticOwner1!"); err != nil {
		t.Fatal(err)
	}
	proof, _, err := s.AuthorizeOwnerAction(t.Context(), "SyntheticOwner1!", "restore", "*")
	if err != nil {
		t.Fatal(err)
	}
	return WithOwnerProof(t.Context(), proof)
}

func TestWalletPagesColdRestart(t *testing.T) {
	exerciseWalletPages(t, 600)
}

func exerciseWalletPages(t *testing.T, count int) {
	ctx := t.Context()
	archive := extendedArchive(t, count)
	dst := recoveryFixture(t)
	srv, cli := pageSocket(t, dst)
	defer srv.Close(ctx)
	reads, writes, maxSize := 0, 0, 0
	observe := func(c *SocketClient) {
		tr := c.client.Transport
		c.client.Transport = p0RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPost {
				writes++
			} else {
				reads++
				if req.Header.Get(ownerProofHeader) != "" {
					t.Error("proof sent again")
				}
			}
			started := time.Now()
			res, err := tr.RoundTrip(req)
			if req.Method == http.MethodPost {
				t.Logf("import acknowledgement %s", time.Since(started))
			}
			if err != nil {
				return nil, err
			}
			raw, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
			res.Body.Close()
			if err != nil {
				return nil, err
			}
			maxSize = max(maxSize, len(raw))
			if len(raw) > 4<<20 {
				t.Fatal("reply over limit")
			}
			res.Body = io.NopCloser(bytes.NewReader(raw))
			return res, nil
		})
	}
	observe(cli)
	var savedRoot string
	var savedIDs []string
	approved := WithHDRecoveryReceipt(restoreProof(t, dst), func(root, role string, ids []string) error {
		if reads != 0 || savedRoot != "" || len(ids) != count || role != RoleAgent {
			t.Fatal("invalid membership receipt")
		}
		savedRoot, savedIDs = root, ids
		return nil
	})
	start := time.Now()
	id, rows, err := cli.ImportEncryptedHDRootRecovery(approved, archive, recoveryFixturePass, "A very long restored cluster name", 2, RoleTrading, recoveryFixtureRPC)
	if err != nil || len(rows) != count || id == "" || id != savedRoot {
		t.Fatalf("restored %d/%d: %v", len(rows), count, err)
	}
	if reads < 2 || writes != 1 {
		t.Fatal("unexpected dispatch count", reads, writes)
	}
	t.Logf("read %d restored wallets in %s including import", len(rows), time.Since(start))
	var pkg HDRootRecoveryPackage
	if err = json.Unmarshal(archive, &pkg); err != nil {
		t.Fatal(err)
	}
	key := vault.DeriveKey(recoveryFixturePass, pkg.Salt, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads)
	defer clear(key)
	payload, err := vault.OpenAESGCM(key, pkg.Nonce, pkg.Ciphertext, hdRootRecoveryAAD(pkg))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(payload)
	expected := make(map[string]string, len(rows))
	for i, w := range rows {
		child, err := DeriveSLIP10Ed25519(payload[:64], SolanaDerivationPath(uint32(i)))
		if err != nil {
			t.Fatal(err)
		}
		pub, priv := child.Ed25519KeyPair()
		clear(priv)
		child.Clear()
		role := RoleVault
		if i < 2 {
			role = RoleAgent
		} else if i == count-1 {
			role = RoleTrading
		}
		if savedIDs[i] != w.ID || w.PublicKey != Base58Encode(pub) || w.Role != role || w.HDRootID != id || w.DerivationPath != FormatSolanaDerivationPath(uint32(i)) || expected[w.ID] != "" {
			t.Fatal("wallet mismatch", i)
		}
		checkRecoveryFrozen(t, w)
		expected[w.ID] = w.PublicKey
	}
	t.Logf("verified %d derived addresses, restarting signer", len(expected))
	if err = srv.Close(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := dst.cfg
	if err = dst.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	srv2, cli2 := pageSocket(t, reopened)
	defer srv2.Close(ctx)
	observe(cli2)
	before := reads
	list, err := cli2.ListWallets(ctx)
	if err != nil || len(list) != count || reads-before < 2 || writes != 1 {
		t.Fatalf("inventory after restart %d: %v", len(list), err)
	}
	for _, w := range list {
		if expected[w.ID] != w.PublicKey || w.HDRootID != id {
			t.Fatal("changed wallet after restart", w.ID)
		}
		delete(expected, w.ID)
		checkRecoveryFrozen(t, w)
	}
	if len(expected) != 0 {
		t.Fatal("incomplete inventory")
	}
	n, err := reopened.VerifyAuditChain(ctx)
	if err != nil || n < count {
		t.Fatal("audit", n, err)
	}
	t.Logf("writes=%d restore pages=%d restart pages=%d largest reply=%d audited=%d", writes, before, reads-before, maxSize, n)
}

func TestWalletPagesInterrupted(t *testing.T) {
	ctx := t.Context()
	archive := extendedArchive(t, 600)
	dst := recoveryFixture(t)
	srv, cli := pageSocket(t, dst)
	defer srv.Close(ctx)
	tr := cli.client.Transport
	reads, posts := 0, 0
	cli.client.Transport = p0RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == "POST" {
			posts++
		} else {
			reads++
			if reads == 2 {
				return nil, io.ErrUnexpectedEOF
			}
		}
		return tr.RoundTrip(req)
	})
	root, rows, err := cli.ImportEncryptedHDRootRecovery(restoreProof(t, dst), archive, recoveryFixturePass, "Synthetic", 0, "", recoveryFixtureRPC)
	if !errors.Is(err, ErrAmbiguousState) || root == "" || len(rows) != 0 || posts != 1 {
		t.Fatal("partial or repeated import", len(rows), posts, err)
	}
	if err = srv.Close(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := dst.cfg
	if err = dst.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	srv2, cli2 := pageSocket(t, s)
	defer srv2.Close(ctx)
	list, err := cli2.ListWallets(ctx)
	if err != nil || len(list) != 600 {
		t.Fatal("incomplete restart", len(list), err)
	}
	for _, w := range list {
		if w.HDRootID != root {
			t.Fatal("unexpected root")
		}
		checkRecoveryFrozen(t, w)
	}
	var n int
	if err = s.db.QueryRow("SELECT count(*) FROM audit_log WHERE payload_json LIKE '%owner-cluster-restore%'").Scan(&n); err != nil || n != 600 {
		t.Fatal("audit duplicated", n, err)
	}
}

func TestWalletPagesRejectBrokenContinuation(t *testing.T) {
	for _, tc := range []string{"revision", "root", "offset", "total", "repeated", "empty", "wrong path", "unfrozen", "wrong member"} {
		t.Run(tc, func(t *testing.T) {
			calls := 0
			c := SocketClient{client: &http.Client{Transport: p0RoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if calls > 1 || r.Method != "GET" {
					t.Fatal("unexpected dispatch", calls)
				}
				id := []string{"a", "b"}[calls]
				p := walletPage{RootID: "root", Total: 2, Revision: "snapshot", Offset: calls, Wallets: []WalletPublic{{ID: id, HDRootID: "root", DerivationPath: FormatSolanaDerivationPath(uint32(calls)), Policy: WalletPolicy{Frozen: true}}}}
				calls++
				if calls == 2 {
					switch tc {
					case "revision":
						p.Revision = "changed"
					case "root":
						p.RootID = "other"
					case "offset":
						p.Offset = 0
					case "total":
						p.Total = 1
					case "repeated":
						p.Wallets[0].ID = "a"
					case "empty":
						p.Wallets = nil
					case "wrong path":
						p.Wallets[0].DerivationPath = FormatSolanaDerivationPath(0)
					case "unfrozen":
						p.Wallets[0].Policy.Frozen = false
					case "wrong member":
						p.Wallets[0].ID = "other"
					}
				}
				raw, _ := json.Marshal(p)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			})}}
			if rows, err := c.readWalletPages(t.Context(), "root", []string{"a", "b"}); !errors.Is(err, ErrPolicyConflict) || len(rows) != 0 || calls != 2 {
				t.Fatal("accepted partial result", err, calls)
			}
		})
	}
}

func TestWalletPagesLegacySocket(t *testing.T) {
	ctx := t.Context()
	raw := extendedArchive(t, 3)
	dst := recoveryFixture(t)
	srv, cli := pageSocket(t, dst)
	defer srv.Close(ctx)
	var reply recoveryReceipt
	if err := cli.do(restoreProof(t, dst), "POST", "/v1/wallets/clusters/import-recovery", map[string]any{"archive": json.RawMessage(raw), "passphrase": recoveryFixturePass, "primaryRpcUrl": recoveryFixtureRPC}, &reply); err != nil || len(reply.Wallets) != 3 {
		t.Fatal("legacy import", err)
	}
	var old []WalletPublic
	if err := cli.do(ctx, "GET", "/v1/wallets", nil, &old); err != nil || len(old) != 3 {
		t.Fatal("legacy list", err)
	}
	for _, w := range old {
		checkRecoveryFrozen(t, w)
	}
	// A previous signer ignores query parameters and returns one JSON list.
	tr := cli.client.Transport
	cli.client.Transport = p0RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		req := r.Clone(r.Context())
		req.URL.RawQuery = ""
		return tr.RoundTrip(req)
	})
	if rows, err := cli.ListWallets(ctx); err != nil || len(rows) != 3 {
		t.Fatal("legacy signer response", err)
	}
}

func TestRecoveryAddressPreview(t *testing.T) {
	ctx := t.Context()
	archive := extendedArchive(t, 26)
	dst := recoveryFixture(t)
	server, cli := pageSocket(t, dst)
	defer server.Close(ctx)
	defer cli.Close()
	approved := restoreProof(t, dst)
	preview := func(ctx context.Context, pass string) ([]HDRecoveryAddress, error) {
		return cli.PreviewEncryptedHDRootRecovery(ctx, archive, pass)
	}
	if _, err := preview(ctx, recoveryFixturePass); err == nil {
		t.Fatal("preview without proof")
	}
	grant := func() context.Context {
		p, _, err := dst.AuthorizeOwnerAction(ctx, "SyntheticOwner1!", "restore-preview", "*")
		if err != nil {
			t.Fatal(err)
		}
		return WithOwnerProof(ctx, p)
	}
	if _, err := preview(grant(), "wrong"); err == nil {
		t.Fatal("wrong archive password")
	}
	authorized := grant()
	rows, err := preview(authorized, recoveryFixturePass)
	if err != nil || len(rows) != 26 {
		t.Fatalf("preview got %d rows: %v", len(rows), err)
	}
	if _, err = preview(authorized, recoveryFixturePass); err == nil {
		t.Fatal("consumed preview proof reused")
	}
	if ws, err := dst.ListWallets(ctx); err != nil || len(ws) != 0 {
		t.Fatal("preview wrote wallets", err)
	}
	var roots int
	if err := dst.db.QueryRow("SELECT COUNT(*) FROM hd_roots").Scan(&roots); err != nil || roots != 0 {
		t.Fatal("preview wrote root")
	}
	if _, _, err := cli.ImportEncryptedHDRootRecovery(grant(), archive, recoveryFixturePass, "Preview", 0, "", recoveryFixtureRPC); err == nil {
		t.Fatal("preview proof authorized import")
	}
	_, ws, err := cli.ImportEncryptedHDRootRecovery(approved, archive, recoveryFixturePass, "Preview", 0, "", recoveryFixtureRPC)
	if err != nil || len(ws) != len(rows) {
		t.Fatal("import", err)
	}
	for i, w := range ws {
		if w.PublicKey != rows[i].Address || w.Role != rows[i].Role || !w.Policy.Frozen {
			t.Fatalf("preview mismatch at %d", i)
		}
	}
}
