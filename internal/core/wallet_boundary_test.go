package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestWalletFundingBoundaries(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	create := func(cluster string) custody.WalletPublic {
		w, e := svc.CreateNativeWallet(ctx, cluster, custody.RoleTrading, "https://api."+cluster+".solana.com")
		if e != nil {
			t.Fatal(e)
		}
		return w
	}
	src, dst := create("devnet"), create("mainnet-beta")
	if _, err = s.funds.RunBatchDisperse(ctx, walletsvc.BatchDisperseRequest{SourceWalletID: src.ID, TargetWalletIDs: []string{dst.ID}, TotalSol: "0.25", DryRun: true}); err == nil {
		t.Error("cross-network funding allowed")
	}
	if _, err = s.funds.RunBatchConsolidate(ctx, walletsvc.BatchConsolidateRequest{SourceWalletIDs: []string{src.ID}, DestinationVault: "@wallet:" + dst.ID, DryRun: true}); err == nil {
		t.Error("cross-network consolidation allowed")
	}
	if err = os.WriteFile(filepath.Join(s.dir, "wallet-clusters.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.funds.ListWalletClusters(ctx); err == nil {
		t.Error("corrupt membership presented as empty")
	}
}

func TestWalletTaskSweep(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	source, err := svc.CreateNativeWallet(ctx, "hot", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	dest, err := svc.CreateNativeWallet(ctx, "cold", custody.RoleVault, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	p := source.Policy
	p.ApprovalMode = custody.ApprovalBoundedAuto
	p.Operations = []string{"solana.nativeTransfer"}
	p.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget}
	p.Destinations = []string{dest.PublicKey}
	p.SOLCap = custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 2000000000, MaxDailyRaw: 5000000000}
	p.Sweep = &custody.SweepPolicy{Enabled: true, Destination: dest.Handle, KeepReserveLamports: 500000000, SweepPercent: 50}
	if _, err = svc.UpdatePolicy(ctx, source.ID, p, true, p.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	task := tasks.Task{ID: "task-wallet", ApprovalPolicy: tasks.ApprovalManual}
	check := func(action string, count int) {
		t.Helper()
		out, e := s.workflows().Sweep(ctx, source.ID, task)
		if e != nil || out.ActionTaken != action {
			t.Fatal(action, e, out.DecisionSummary)
		}
		_, ledger, _, e := svc.ListActivity(ctx, source.ID)
		if e != nil || len(ledger) != count {
			t.Fatal("unexpected debit count", len(ledger), e)
		}
		if count > 0 && (ledger[0].Destination != dest.PublicKey || ledger[0].AmountRaw > 1000000000) {
			t.Fatal("incorrect sweep scope")
		}
	}
	check("wallet_auto_sweep_preview", 0)
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	task, err = eng.CreateTask(ctx, tasks.Task{ID: task.ID, Name: "Sweep", GoalDomain: tasks.GoalPortfolio, Status: tasks.StatusActive, ApprovalPolicy: tasks.ApprovalAuto, ExecutionBinding: tasks.ExecutionBinding{WalletHandle: source.Handle}, Attachments: tasks.TaskAttachments{StrategyID: "auto-sweep"}})
	if err != nil {
		t.Fatal(err)
	}
	check("wallet_auto_sweep", 1)
}

func TestWalletRecipientAndFundingRecovery(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	const a = "So11111111111111111111111111111111111111112"
	const b = "so11111111111111111111111111111111111111112"
	if _, err := s.funds.UpsertAddressBookEntry(ctx, walletsvc.AddressBookEntry{Label: "vault", Address: a, Verified: true}); err != nil {
		t.Fatal(err)
	}
	got, err := s.funds.CheckAddressPoisoning(ctx, b)
	if err != nil || got.Known || !got.IsSpoof {
		t.Error("different Solana key trusted", got, err)
	}
	if _, err := s.funds.UpsertAddressBookEntry(ctx, walletsvc.AddressBookEntry{Label: "other", Address: b}); err != nil {
		t.Fatal(err)
	}
	if list, err := s.funds.ListAddressBook(ctx); err != nil || len(list) != 2 {
		t.Error("recipient overwritten", list, err)
	}
	path := filepath.Join(s.dir, "address-book.json")
	if err = os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.funds.UpsertAddressBookEntry(ctx, walletsvc.AddressBookEntry{Label: "new", Address: a}); err == nil {
		t.Error("corrupt address book overwritten")
	}
	cfg := walletsvc.PolymarketWalletConfig{WalletID: "w", SignatureType: 2, FunderAddress: "0x2222222222222222222222222222222222222222"}
	if _, err = s.funds.SavePolymarketWalletConfig(cfg); err != nil {
		t.Fatal(err)
	}
	write := s.funds.WritePrivate
	s.funds.WritePrivate = func(string, any) error { return os.ErrPermission }
	if _, err = s.funds.SavePolymarketWalletConfig(walletsvc.PolymarketWalletConfig{WalletID: "w"}); err == nil {
		t.Error("failed funding write reported success")
	}
	s.funds.WritePrivate = write
	dir := s.dir
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, dir)
	if saved, e := s.funds.GetPolymarketWalletConfig("w"); e != nil || saved.FunderAddress != cfg.FunderAddress {
		t.Fatal(saved, e)
	}
	path = filepath.Join(dir, "predictions", "wallet-config.json")
	for _, raw := range []string{"", `{"version":1,"entries":{"w":{"walletId":"other","signatureType":2}}}`, `{"version":1,"entries":{"w":{"walletId":"w","signatureType":2,"funderAddress":"bad"}}}`} {
		if err = os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = s.funds.GetPolymarketWalletConfig("w"); err == nil {
			t.Error("invalid funding accepted", raw)
		}
	}
}

func TestWalletSignerDiscovery(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.setStage4Runtime(ctx, &stage4Runtime{profile: venuecrypto.ExecutionProfileTestnet}); err != nil {
		t.Fatal(err)
	}
	defer s.clearStage4Runtime()
	if _, err = cs.CreateNativeWallet(ctx, "cold", custody.RoleVault, custody.OfficialDevnetRPC); err != nil {
		t.Fatal(err)
	}
	if v := s.executionStatus(ctx); v.SolanaDevnetReady || v.SignerTestnetActive || v.SignerPublicKey != "" || v.FinancialExecution {
		t.Error("manual Vault reported as trading signer")
	}
	w, err := cs.CreateNativeWallet(ctx, "trade", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	if v := s.executionStatus(ctx); v.SolanaDevnetReady || v.FinancialExecution {
		t.Error("trading role without a connection grant reported ready")
	}
	if _, err = cs.UpdateConnections(ctx, w.ID, custody.ReadyConnectionsForRole(w.Role), "owner"); err != nil {
		t.Fatal(err)
	}
	if v := s.executionStatus(ctx); !v.SolanaDevnetReady || v.SignerPublicKey != w.PublicKey {
		t.Error("devnet signer not selected")
	}
	if _, err = cs.UpdateConnections(ctx, w.ID, custody.DefaultConnections(), "owner"); err != nil {
		t.Fatal(err)
	}
	if v := s.executionStatus(ctx); v.SolanaDevnetReady || v.FinancialExecution {
		t.Error("revoked trading permission still advertised")
	}
}
