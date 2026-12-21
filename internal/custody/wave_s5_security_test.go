package custody

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaveS5GlobalFreezeAndSkillGrantAndBoundedAutoEnforcement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir:          t.TempDir(),
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	if err := svc.ConfigureOwnerAuth(ctx, "WaveS5OwnerPass!2026"); err != nil {
		t.Fatal(err)
	}
	sock, err := StartSocketServer(svc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.Close(context.Background()) })

	client, err := NewSocketClient(sock.SocketPath())
	if err != nil {
		t.Fatal(err)
	}

	w, err := svc.CreateNativeWallet(ctx, "WaveS5 Bot", RoleAgent, OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	destPub, _, _ := ed25519.GenerateKey(rand.Reader)
	destAddr := Base58Encode(destPub)

	pol := w.Policy
	pol.ApprovalMode = ApprovalBoundedAuto
	pol.AutoApproveMaxUSD = 10 // $10 cap; 0.1 SOL (~$25 conservative) must exceed it
	pol.DailyLossCapUSD = 200
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	pol.Destinations = []string{destAddr}
	pol.SOLCap.MaxPerTxRaw = 500_000_000
	pol.SOLCap.MaxDailyRaw = 1_000_000_000
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	w, err = svc.UpdateConnections(ctx, w.ID, WalletConnections{
		AllowTradeBots: true,
		AgentIDs:       []string{"agent-1"},
		SkillGrants: []SkillGrant{
			{SkillID: "empty-actions", Actions: []string{}, ScheduledAllowed: true},
			{SkillID: "manual-only", Actions: []string{"solana.nativeTransfer"}, ScheduledAllowed: false},
			{SkillID: "tight-usd", Actions: []string{"solana.nativeTransfer"}, MaxPerTxUSD: 5, ScheduledAllowed: true},
		},
	}, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// Empty SkillGrant.Actions MUST fail closed.
	if _, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "solana.nativeTransfer",
		Destination:  destAddr,
		AmountHuman:  "0.01",
		IsBotOrAuto:  true,
		SkillGrantID: "empty-actions",
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for empty SkillGrant.Actions, got %v", err)
	}

	// SkillGrant.ScheduledAllowed == false MUST fail closed in PrepareReview when IsBotOrAuto == true.
	if _, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "solana.nativeTransfer",
		Destination:  destAddr,
		AmountHuman:  "0.01",
		IsBotOrAuto:  true,
		SkillGrantID: "manual-only",
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for ScheduledAllowed=false, got %v", err)
	}

	// Review exceeding AutoApproveMaxUSD ($25 > $10) MUST require owner proof even in bounded_auto.
	overCapRev, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: destAddr,
		AmountHuman: "0.1",
		IsBotOrAuto: true,
		AgentID:     "agent-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ExecuteNativeReview(ctx, w.ID, overCapRev.ID, "agent:agent-1"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected ErrOwnerAuthRequired when EstimatedUSD exceeds AutoApproveMaxUSD, got %v", err)
	}

	// Post-prepare connection revocation invalidates in-flight review via ConnectionsHash.
	smallRev, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: destAddr,
		AmountHuman: "0.01", // $2.50 <= $10
		IsBotOrAuto: true,
		AgentID:     "agent-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateConnections(ctx, w.ID, WalletConnections{
		AllowTradeBots: true,
		AgentIDs:       []string{"agent-1"},
		AllowedVenues:  []string{"jupiter"}, // changed connections
	}, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ExecuteNativeReview(ctx, w.ID, smallRev.ID, "agent:agent-1"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected ErrOwnerAuthRequired when ConnectionsHash changed post-prepare, got %v", err)
	}

	// Global emergency freeze works immediately without proof, blocks PrepareReview, and requires owner proof to clear.
	gf, err := client.SetGlobalFreeze(ctx, true, "panic stop", "owner")
	if err != nil || !gf.Active {
		t.Fatalf("SetGlobalFreeze(true) failed: %+v err=%v", gf, err)
	}
	if _, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: destAddr,
		AmountHuman: "0.01",
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied while global freeze is active, got %v", err)
	}
	if _, err := client.SetGlobalFreeze(ctx, false, "try clear without proof", "owner"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected ErrOwnerAuthRequired when clearing global freeze without proof, got %v", err)
	}
	proof, _, err := client.AuthorizeOwnerAction(ctx, "WaveS5OwnerPass!2026", "unfreeze", "global")
	if err != nil {
		t.Fatal(err)
	}
	gfCleared, err := client.SetGlobalFreeze(WithOwnerProof(ctx, proof), false, "owner verified clear", "owner")
	if err != nil || gfCleared.Active {
		t.Fatalf("expected authorized SetGlobalFreeze(false) to clear freeze, got %+v err=%v", gfCleared, err)
	}
}

func TestAutoConfirmManualBoundedExecutionAndVaultGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir:          t.TempDir(),
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if err := svc.ConfigureOwnerAuth(ctx, "AutoConfirmOwner!2026"); err != nil {
		t.Fatal(err)
	}
	sock, err := StartSocketServer(svc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.Close(context.Background()) })
	client, err := NewSocketClient(sock.SocketPath())
	if err != nil {
		t.Fatal(err)
	}

	trader, err := svc.CreateNativeWallet(ctx, "Hot Trader", RoleTrading, OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := svc.CreateNativeWallet(ctx, "Soft Vault", RoleVault, OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	hwPub, _, _ := ed25519.GenerateKey(rand.Reader)
	hwVault, err := svc.AttachExternalWallet(ctx, CustodyHardware, "HW Vault", RoleVault, Base58Encode(hwPub), OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}

	// Enabling AutoConfirmManual is an authority expansion -> IsPolicyTighterOrEqual MUST return false.
	pol := trader.Policy
	pol.ApprovalMode = ApprovalBoundedAuto
	pol.AutoApproveMaxUSD = 50
	pol.AutoConfirmManual = true
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	pol.Destinations = []string{vault.PublicKey}
	pol.SOLCap.MaxPerTxRaw = 500_000_000
	pol.SOLCap.MaxDailyRaw = 1_000_000_000
	if IsPolicyTighterOrEqual(trader.Policy, pol) {
		t.Fatal("enabling AutoConfirmManual must NOT be considered tightening")
	}
	trader, err = svc.UpdatePolicy(ctx, trader.ID, pol, true, trader.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// Within AutoApproveMaxUSD (0.1 SOL ~= $25 <= $50): interactive owner click runs with ZERO owner proof.
	withinRev, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    trader.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountHuman: "0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Non-owner actor ("trade-bot") MUST STILL be rejected on a manual review even with AutoConfirmManual=true.
	if _, err := client.ExecuteNativeReview(ctx, trader.ID, withinRev.ID, "trade-bot"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected actor=trade-bot rejected on manual review even with AutoConfirmManual, got %v", err)
	}
	led, err := client.ExecuteNativeReview(ctx, trader.ID, withinRev.ID, "owner")
	if err != nil || led.State != LedgerConfirmed {
		t.Fatalf("expected zero-popup manual execute within AutoApproveMaxUSD to succeed, got state=%s err=%v", led.State, err)
	}

	// Over AutoApproveMaxUSD (0.3 SOL ~= $75 > $50): MUST still require owner proof!
	overRev, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    trader.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountHuman: "0.3",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ExecuteNativeReview(ctx, trader.ID, overRev.ID, "owner"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected over-cap manual execute to require owner proof, got %v", err)
	}

	// Hardware Vault ALWAYS clamps AutoConfirmManual to false.
	hwPol := hwVault.Policy
	hwPol.AutoConfirmManual = true
	hwUpdated, err := svc.UpdatePolicy(ctx, hwVault.ID, hwPol, true, hwVault.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if hwUpdated.Policy.AutoConfirmManual {
		t.Fatal("hardware vault must always clamp AutoConfirmManual=false")
	}

	// Software Vault ALSO clamps AutoConfirmManual to false and ALWAYS requires interactive owner proof.
	vPol := vault.Policy
	vPol.AutoConfirmManual = true
	vPol.Operations = []string{"solana.nativeTransfer"}
	vPol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	vPol.Destinations = []string{trader.PublicKey}
	vPol.SOLCap.MaxPerTxRaw = 500_000_000
	vPol.SOLCap.MaxDailyRaw = 1_000_000_000
	vault, err = svc.UpdatePolicy(ctx, vault.ID, vPol, true, vault.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if vault.Policy.ApprovalMode != ApprovalManualReview || vault.Policy.AutoConfirmManual {
		t.Fatalf("expected software vault ApprovalManualReview + AutoConfirmManual=false, got %+v", vault.Policy)
	}
	vRev, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    vault.ID,
		Operation:   "solana.nativeTransfer",
		Destination: trader.PublicKey,
		AmountHuman: "0.05",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ExecuteNativeReview(ctx, vault.ID, vRev.ID, "owner"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected software vault execute without owner proof to be rejected, got err=%v", err)
	}
	vProof, _, err := svc.AuthorizeOwnerActionBound(ctx, "AutoConfirmOwner!2026", "execute", vault.ID, vRev.TxDigest)
	if err != nil {
		t.Fatal(err)
	}
	vLed, err := client.ExecuteNativeReview(WithOwnerProof(ctx, vProof), vault.ID, vRev.ID, "owner")
	if err != nil || vLed.State != LedgerConfirmed {
		t.Fatalf("expected software vault execute with owner proof to succeed, got state=%s err=%v", vLed.State, err)
	}
}

func TestStep8ReviewDuringIO(t *testing.T) {
	for _, change := range []string{"unchanged", "freeze", "policy", "expired", "vault"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			fake := mockSolanaRPCTransport(SolanaDevnetGenesis, Base58Encode(bytes.Repeat([]byte{7}, 32)), 5_000_000_000, true)
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				data, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				req.Body = io.NopCloser(bytes.NewReader(data))
				var rpc struct{ Method string }
				if err = json.Unmarshal(data, &rpc); err != nil {
					return nil, err
				}
				if rpc.Method == "sendTransaction" {
					return nil, errors.New("unexpected broadcast")
				}
				if rpc.Method == "simulateTransaction" {
					once.Do(func() { close(entered) })
					select {
					case <-release:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
				}
				return fake.RoundTrip(req)
			})
			var clock atomic.Int64
			clock.Store(time.Now().Unix())
			svc, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, FixtureMode: true, RPCTransport: rt, Now: func() time.Time { return time.Unix(clock.Load(), 0) }})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			w, err := svc.CreateNativeWallet(ctx, "review", RoleTrading, "https://api.devnet.solana.com")
			if err != nil {
				t.Fatal(err)
			}
			dst := Base58Encode(bytes.Repeat([]byte{4}, 32))
			if change == "vault" {
				vault, err := svc.CreateNativeWallet(ctx, "emergency", RoleVault, "https://api.devnet.solana.com")
				if err != nil {
					t.Fatal(err)
				}
				dst = vault.PublicKey
			}
			p := w.Policy
			p.Operations = []string{"solana.nativeTransfer"}
			p.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
			p.Destinations = []string{dst}
			p.SOLCap.MaxPerTxRaw = 50_000_000
			p.SOLCap.MaxDailyRaw = 100_000_000
			if change == "expired" {
				p.ExpiresAt = clock.Load() + 60
			}
			w, err = svc.UpdatePolicy(ctx, w.ID, p, true, w.Policy.PolicyHash, "owner")
			if err != nil {
				t.Fatal(err)
			}
			type outcome struct {
				review WalletReview
				err    error
			}
			result := make(chan outcome, 1)
			go func() {
				r, e := svc.PrepareReview(ctx, PrepareReviewRequest{WalletID: w.ID, Operation: "solana.nativeTransfer", Destination: dst, AmountHuman: "0.01"})
				result <- outcome{r, e}
			}()
			select {
			case <-entered:
			case r := <-result:
				t.Fatalf("did not reach mock simulation: %v", r.err)
			case <-time.After(5 * time.Second):
				unblock()
				t.Fatal("simulation not reached")
			}
			writes := make(chan error, 1)
			go func() {
				var e error
				switch change {
				case "freeze", "vault":
					_, e = svc.SetGlobalFreeze(ctx, true, "offline check", "owner")
				case "policy":
					pol := w.Policy
					pol.SOLCap.MaxPerTxRaw = 20_000_000
					_, e = svc.UpdatePolicy(ctx, w.ID, pol, false, w.Policy.PolicyHash, "owner")
				case "expired":
					clock.Add(61)
				default:
					_, e = svc.SecurityStatus(ctx)
				}
				writes <- e
			}()
			select {
			case err = <-writes:
			case <-time.After(3 * time.Second):
				unblock()
				t.Fatal("policy or status operation waited for RPC")
			}
			unblock()
			r := <-result
			if err != nil {
				t.Fatal(err)
			}
			var count int
			if err = svc.db.QueryRow("SELECT count(*) FROM reviews WHERE wallet_id=?", w.ID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if change == "unchanged" {
				if r.err != nil || r.review.Status != ReviewStatusPrepared || !r.review.SimulationOK || count != 1 {
					t.Fatalf("valid unsigned review missing: %v, persisted=%d", r.err, count)
				}
				svc.mu.Lock()
				_, err = svc.recheckReviewAndWalletLocked(ctx, w.ID, r.review.ID, r.review.PolicyHash, r.review.ConnectionsHash)
				svc.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				// The second check must enforce the same deadline as admission.
				clock.Store(r.review.ExpiresAt)
				svc.mu.Lock()
				_, err = svc.recheckReviewAndWalletLocked(ctx, w.ID, r.review.ID, r.review.PolicyHash, r.review.ConnectionsHash)
				svc.mu.Unlock()
				if !errors.Is(err, ErrPolicyDenied) {
					t.Errorf("expired review survived reacquisition at deadline: %v", err)
				}
				return
			}
			expected := ErrPolicyDenied
			if change == "policy" {
				expected = ErrPolicyConflict
			}
			if !errors.Is(r.err, expected) || r.review.ID != "" || count != 0 {
				t.Errorf("review published across %s: err=%v persisted=%d", change, r.err, count)
			}
		})
	}
}

func TestStep8CompetingReservations(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	cfg := Config{DataDir: dir, FixtureMode: true, FastKDF: true}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	w, err := s.CreateNativeWallet(ctx, "reservation", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	reserve := func(commit bool) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		tx, e := s.db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if e = s.reserveMiningRoundTxLocked(ctx, tx, w.ID, "devnet", 42, 60, 100); e != nil {
			return e
		}
		if !commit {
			return tx.Rollback()
		}
		return tx.Commit()
	}
	if err = reserve(false); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { <-start; results <- reserve(true) }()
	}
	close(start)
	allowed, denied := 0, 0
	for i := 0; i < 2; i++ {
		switch e := <-results; {
		case e == nil:
			allowed++
		case errors.Is(e, ErrPolicyDenied):
			denied++
		default:
			t.Fatal(e)
		}
	}
	if allowed != 1 || denied != 1 {
		t.Fatalf("allowed=%d denied=%d", allowed, denied)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = reserve(true); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("lost cap on restart: %v", err)
	}
	var spent, reserved int64
	if err = s.db.QueryRow("SELECT spent_lamports,reserved_lamports FROM mining_round_usage WHERE wallet_id=? AND cluster='devnet' AND round_slot=42", w.ID).Scan(&spent, &reserved); err != nil || reserved != 60 || spent != 0 {
		t.Fatalf("spent=%d reserved=%d err=%v", spent, reserved, err)
	}
}
