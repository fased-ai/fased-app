package core

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestUpdateStatusObservationsNeverGrantAuthority(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	view := s.ReadUpdateStatus(t.Context())
	if view.State != "not-configured" || view.Core.Phase != "idle" || view.Signer.State != "not-configured" || view.Signer.Locked != nil {
		t.Fatal(view)
	}
}

func TestUpdateStatusHTTPAuthenticatedReadOnlyAndRedacted(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	token := claimFixture(t, s)
	h, e := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		method, token string
		code          int
	}{{"GET", "", 401}, {"GET", token, 200}, {"POST", token, 405}, {"PUT", token, 405}, {"DELETE", token, 405}} {
		r := httptest.NewRequest(tc.method, "http://127.0.0.1:7331/api/v1/updates/status", nil)
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatal(tc.method, w.Code, w.Body.String())
		}
		if tc.code == 200 {
			for _, secret := range []string{"password", "sessionToken", "anchor", "authority", "manifestSha256", "snapshot", "publicKey", "reservedSequenceFloor", "installedSequence"} {
				if strings.Contains(w.Body.String(), secret) {
					t.Fatal("status leaked", secret, w.Body.String())
				}
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("cacheable status")
			}
		}
	}
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7331/api/v1/updates/status", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Origin", "https://foreign.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestUpdateStatusLiveCustodySocketAvailableAndUnavailable(t *testing.T) {
	t.Parallel()
	// 1. Configured custody socket that is unreachable reports "unavailable" (not "not-configured").
	sDead := fixtureStore(t)
	sDead.ConfigureCustodySocket(filepath.Join(t.TempDir(), "missing.sock"))
	deadView := sDead.ReadUpdateStatus(t.Context())
	if deadView.State != "unavailable" || deadView.Signer.State != "unavailable" || deadView.Signer.Locked != nil {
		t.Fatalf("expected unavailable status for dead socket, got %+v", deadView)
	}

	// 2. Live isolated custody daemon reports "available" with real vault lock and update-hold state.
	signerDir := t.TempDir()
	signerSvc, err := custody.NewService(custody.Config{
		DataDir:     signerDir,
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })
	sockPath := filepath.Join(signerDir, "app.sock")
	sockSrv, err := custody.StartSocketServerAt(signerSvc, sockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = sockSrv.Close(t.Context()) })

	sLive := fixtureStore(t)
	sLive.ConfigureCustodySocket(sockPath)
	liveView := sLive.ReadUpdateStatus(t.Context())
	if liveView.State != "observed" || liveView.Signer.State != "available" {
		t.Fatalf("expected observed/available for live signer, got %+v", liveView)
	}
	if liveView.Signer.Locked == nil || *liveView.Signer.Locked {
		t.Fatalf("expected unlocked vault initially, got %+v", liveView.Signer)
	}
	if liveView.Signer.UpdateHeld == nil || *liveView.Signer.UpdateHeld {
		t.Fatalf("expected updateHeld=false initially, got %+v", liveView.Signer)
	}
	if liveView.Signer.RecoveryRequired == nil || *liveView.Signer.RecoveryRequired {
		t.Fatalf("expected recoveryRequired=false initially, got %+v", liveView.Signer)
	}
	if liveView.WalletSigner || liveView.FinancialExecution || liveView.AutomaticUpdates {
		t.Fatalf("expected read-only authority flags false, got %+v", liveView)
	}

	// A pending transfer must hold the updater through the signer socket.
	db, err := sql.Open("sqlite", filepath.Join(signerSvc.Dir(), "custody.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO evm_ledger (id,wallet_id,chain_id,tx_hash,to_address,asset_symbol,amount_raw,kind,state,created_at) VALUES ('receipt','wallet',1,'hash','destination','ETH','1','native_transfer','unknown',1)"); err != nil {
		t.Fatal(err)
	}
	pending := sLive.ReadUpdateStatus(t.Context())
	if pending.State != "signer-held" || pending.Signer.UpdateHeld == nil || !*pending.Signer.UpdateHeld {
		t.Errorf("unresolved transfer allowed update: %s", pending.State)
	}
	if _, err := db.Exec("UPDATE evm_ledger SET state='confirmed' WHERE id='receipt'"); err != nil {
		t.Fatal(err)
	}
	if settled := sLive.ReadUpdateStatus(t.Context()); settled.State != "observed" {
		t.Fatalf("unexpected state after settlement: %s", settled.State)
	}

	// 3. In-flight mining execution reports signer-held.
	doneMining := sLive.trackMiningExecution()
	heldView := sLive.ReadUpdateStatus(t.Context())
	doneMining()
	if heldView.State != "signer-held" || heldView.Signer.UpdateHeld == nil || !*heldView.Signer.UpdateHeld {
		t.Fatalf("expected signer-held while mining tx in flight, got %+v", heldView)
	}

	// 4. Locking the vault flips Signer.Locked to true.
	svc, err := sLive.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	if _, err := svc.LockVault(t.Context(), "test-lock", "owner"); err != nil {
		t.Fatalf("LockVault: %v", err)
	}
	lockedView := sLive.ReadUpdateStatus(t.Context())
	if lockedView.Signer.Locked == nil || !*lockedView.Signer.Locked {
		t.Fatalf("expected locked vault status after LockVault, got %+v", lockedView.Signer)
	}
}
