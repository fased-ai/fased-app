package custody

import "testing"

func TestSweepReserveBoundary(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	w, err := s.CreateNativeWallet(ctx, "Trader", RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	dest, err := s.CreateNativeWallet(ctx, "Cold", RoleVault, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, reserve := range []uint64{2500000000, ^uint64(0)} {
		p := w.Policy
		p.Sweep = &SweepPolicy{Enabled: true, Destination: dest.Handle, KeepReserveLamports: reserve, SweepPercent: 100, SweepTokens: true}
		w, err = s.UpdatePolicy(ctx, w.ID, p, true, w.Policy.PolicyHash, "owner")
		if err != nil {
			t.Fatal(err)
		}
		plan, err := s.PlanWalletSweep(ctx, w.ID)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Eligible || plan.SweepLamports != 0 || len(plan.TokenSweeps) != 0 {
			t.Errorf("reserve %d left no room for fees: %d native, %d tokens", reserve, plan.SweepLamports, len(plan.TokenSweeps))
		}
	}
}

func TestWalletSweepNetworkAndHold(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	create := func(name, role, rpc string) WalletPublic {
		w, e := s.CreateNativeWallet(ctx, name, role, rpc)
		if e != nil {
			t.Fatal(e)
		}
		return w
	}
	w := create("source", RoleTrading, OfficialDevnetRPC)
	main := create("main", RoleVault, OfficialMainnetRPC)
	dest := create("destination", RoleVault, OfficialDevnetRPC)
	configure := func(d WalletPublic) {
		p := w.Policy
		p.Sweep = &SweepPolicy{Enabled: true, Destination: d.Handle, SweepPercent: 50}
		w, err = s.UpdatePolicy(ctx, w.ID, p, true, w.Policy.PolicyHash, "owner")
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(reason string, want bool) {
		plan, e := s.PlanWalletSweep(ctx, w.ID)
		if (e == nil && plan.Eligible) != want {
			t.Errorf("%s eligible=%v err=%v", reason, plan.Eligible, e)
		}
	}
	configure(main)
	check("cross-network sweep", false)
	configure(dest)
	check("eligible", true)
	_, err = s.db.ExecContext(ctx, `INSERT INTO ledger(id,review_id,wallet_id,cluster,state,payload_json,created_at,updated_at) VALUES ('test','rev',?,?,?,'{}',1,1)`, w.ID, w.RPC.Cluster, LedgerUnknown)
	if err != nil {
		t.Fatal(err)
	}
	check("unknown ledger", false)
	if _, err = s.db.ExecContext(ctx, "UPDATE ledger SET state=? WHERE id='test'", LedgerConfirmed); err != nil {
		t.Fatal(err)
	}
	check("settled", true)
}

func TestWalletFundingReviewRechecksReceiver(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	src, err := s.CreateNativeWallet(ctx, "from", RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := s.CreateNativeWallet(ctx, "to", RoleVault, OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	p := src.Policy
	p.Operations = []string{"solana.nativeTransfer"}
	p.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	p.Destinations = []string{dst.PublicKey}
	p.SOLCap = AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 500000000, MaxDailyRaw: 1000000000}
	if _, err = s.UpdatePolicy(ctx, src.ID, p, true, p.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	review, err := s.PrepareReview(ctx, PrepareReviewRequest{WalletID: src.ID, Operation: "solana.nativeTransfer", Destination: dst.Handle, AmountHuman: "0.2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetWalletRPC(ctx, dst.ID, OfficialMainnetRPC, "", "owner"); err != nil {
		t.Fatal(err)
	}
	entry, err := s.ExecuteNativeReview(ctx, src.ID, review.ID, "owner")
	if err == nil || entry.ID != "" {
		t.Fatal("stale recipient network reached signer dispatch")
	}
}
