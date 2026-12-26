package core

import (
	"encoding/json"
	"errors"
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
	task, err = eng.CreateTask(ctx, tasks.Task{ID: task.ID, Name: "Sweep", GoalDomain: tasks.GoalPortfolio, Constraints: tasks.TaskConstraints{MaxRuns: 1, MaxSpendUSD: 300}, Status: tasks.StatusDraft, ApprovalPolicy: tasks.ApprovalAuto, ExecutionBinding: tasks.ExecutionBinding{WalletHandle: source.Handle}, Attachments: tasks.TaskAttachments{StrategyID: "auto-sweep"}})
	if err != nil {
		t.Fatal(err)
	}
	task = activateFinancialFixture(t, eng, task.ID)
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

func TestC4SignerDiscovery(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	if s.hasNativeSigningWallet(ctx) {
		t.Fatal("empty profile reported a signer")
	}
	if _, err := os.Stat(filepath.Join(s.dir, "signer-vault", "custody.sqlite")); !os.IsNotExist(err) {
		t.Fatal("discovery initialized custody", err)
	}
	s.ConfigureCustodyUnavailable("unavailable test signer")
	if !s.hasNativeSigningWallet(ctx) {
		t.Error("configured signer outage treated as empty profile")
	}
}

func TestC4SignerRoleImmutable(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(ctx, "vault", custody.RoleVault, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	p := w.Policy
	p.Role = custody.RoleTrading
	if _, err = svc.UpdatePolicy(ctx, w.ID, p, true, w.Policy.PolicyHash, "owner"); !errors.Is(err, custody.ErrRoleDenied) {
		t.Errorf("wrong role result: %v", err)
	}
	got, err := svc.GetWallet(ctx, w.ID)
	if err != nil || got.Role != w.Role || got.Policy.PolicyHash != w.Policy.PolicyHash {
		t.Error("rejected edit changed wallet", err)
	}
}

func TestC4WatchLifecycleHTTP(t *testing.T) {
	ctx, s := t.Context(), fixtureStore(t)
	claimFixture(t, s)
	server, token, csrf := startV2HTTPTestServer(t, s)
	h := server.Config.Handler.(*HTTPHandler)
	call := func(method, path, body, proof string, want int) custody.WalletPublic {
		t.Helper()
		res := stage4ReqWithStepUp(h, method, server.URL, "/api/v1/wallets/"+path, body, token, server.URL, csrf, proof)
		var out struct {
			Wallet custody.WalletPublic `json:"wallet"`
		}
		if res.Code != want || json.Unmarshal(res.Body.Bytes(), &out) != nil {
			t.Fatalf("%s %s: status %d, want %d", method, path, res.Code, want)
		}
		return out.Wallet
	}
	w := call("POST", "attach", `{"custody":"watch_only","role":"watch","publicKey":"So11111111111111111111111111111111111111112","rpcUrl":"https://api.devnet.solana.com"}`, "", 200)
	if w.ID == "" || w.Role != custody.RoleWatch || s.hasNativeSigningWallet(ctx) {
		t.Fatal("watch mistaken for signer")
	}
	renamed := call("PATCH", w.ID, `{"name":"Observed"}`, "", 200)
	if renamed.Name != "Observed" || renamed.ID != w.ID || renamed.Policy.PolicyHash != w.Policy.PolicyHash {
		t.Fatal("rename changed wallet identity or policy")
	}
	call("PUT", w.ID+"/policy", `{"policy":{"role":"trading"}}`, "", 403)
	call("PUT", w.ID+"/policy", `{"policy":{"role":"watch"},"connections":{"allowTradeBots":true}}`, "", 403)
	call("GET", w.ID+"/removal-preflight", "", "", 200)
	archived := call("POST", w.ID+"/archive", "{}", "", 200)
	if !archived.Policy.Archived {
		t.Fatal("archive failed")
	}
	call("POST", w.ID+"/unarchive", "{}", "", 403)
	_, digest, needed := walletsvc.Reactivation(archived)
	if !needed || digest == "" {
		t.Fatal("missing reactivation proof")
	}
	proof, _, err := h.issueStepUpTokenBound(token, "policy", w.ID, digest, "")
	if err != nil {
		t.Fatal(err)
	}
	active := call("POST", w.ID+"/unarchive", "{}", proof, 200)
	if active.ID != w.ID || active.Policy.Archived || active.Role != custody.RoleWatch {
		t.Fatal("reactivation changed identity or role")
	}
	call("DELETE", w.ID, "{}", "", 403)
	proof, _, err = h.issueStepUpTokenBound(token, "delete", w.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	call("DELETE", w.ID, "{}", proof, 200)
	call("GET", w.ID+"/policy", "", "", 404)
}

func TestC6SignerSelection(t *testing.T) {
	s := fixtureStore(t)
	if s.liveCustodyEnabled() || s.custodySvc != nil {
		t.Fatal("cold probe initialized signer")
	}
	s.ConfigureCustodySocket("app-a")
	s.ConfigureCustodyOwnerSocket("owner-a")
	a, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.signerBackend(true)
	if err != nil || o == nil || a == o {
		t.Fatal("owner and app not isolated", err)
	}
	s.ConfigureCustodySocket("app-b")
	s.ConfigureCustodyOwnerSocket("owner-b")
	if next, err := s.custodyBackend(); err != nil || next == a {
		t.Error("stale app socket", err)
	}
	if next, err := s.signerBackend(true); err != nil || next == o {
		t.Error("stale owner socket", err)
	}
	s.ConfigureCustodyUnavailable("offline")
	if _, err := s.custodyBackend(); !errors.Is(err, custody.ErrProtectedKEKUnavailable) {
		t.Error("offline app socket still selected", err)
	}
	if _, err := s.signerBackend(true); !errors.Is(err, custody.ErrProtectedKEKUnavailable) {
		t.Error("offline owner socket still selected", err)
	}
	s.ConfigureCustodySocket("app-c")
	if next, err := s.custodyBackend(); err != nil || next == a || next == nil {
		t.Error("replacement unavailable", err)
	}
}

func TestC6LiveInvalidation(t *testing.T) {
	s := fixtureStore(t)
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetMainnetLiveEnabled(t.Context(), true, "owner"); err != nil || !s.liveCustodyEnabled() {
		t.Fatal("initial signer disabled", err)
	}
	s.ConfigureCustodyUnavailable("offline")
	if s.liveCustodyEnabled() {
		t.Error("stale live cache after signer loss")
	}
	s.ConfigureLiveCustody(true)
	if s.liveCustodyEnabled() {
		t.Error("CLI bypassed unavailable signer")
	}
	s.ConfigureCustodySocket(filepath.Join(t.TempDir(), "missing.sock"))
	if s.liveCustodyEnabled() {
		t.Error("missing replacement inherited live authority")
	}
}

func TestC6ConcurrentToggle(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = false
	ts, token, csrf := startV2HTTPTestServer(t, s)
	const pass = "C6-Local-Test-Pass!2026"
	if code, _ := doPR5G1Req(t, "POST", ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": pass}); code != 200 {
		t.Fatal(code)
	}
	start := make(chan struct{})
	done := make(chan int, 2)
	for _, body := range []string{`{"enabled":true}`, `{"enabled":false}`} {
		proof := mintPR5G1StepUp(t, ts.URL, token, csrf, pass, "custody-mainnet-toggle", "*", "")
		go func() {
			<-start
			done <- stage4ReqWithStepUp(ts.Config.Handler, "PUT", ts.URL, "/api/v1/security/mainnet-live", body, token, ts.URL, csrf, proof).Code
		}()
	}
	close(start)
	for range 2 {
		if code := <-done; code != 200 {
			t.Error("toggle", code)
		}
	}
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	sec, err := svc.SecurityStatus(t.Context())
	if err != nil || sec.MainnetLiveEnabled != s.liveCustodyEnabled() {
		t.Fatal("signer and cache diverged", err)
	}
}

func TestC6HostPolicyRefresh(t *testing.T) {
	s := fixtureStore(t)
	if _, err := s.custodyBackend(); err != nil {
		t.Fatal(err)
	}
	if s.liveCustodyEnabled() {
		t.Fatal("unexpected live default")
	}
	s.ConfigureLiveCustody(true)
	if !s.liveCustodyEnabled() {
		t.Error("cached denial hid host setting")
	}
	s.ConfigureForbidLiveCustody(true)
	if s.liveCustodyEnabled() {
		t.Error("forbidden host allowed live")
	}
	s.ConfigureForbidLiveCustody(false)
	s.ConfigureLiveCustody(false)
	if s.liveCustodyEnabled() {
		t.Error("cached CLI override survived removal")
	}
	for _, cli := range []bool{true, false} {
		access := walletsvc.Mainnet(custody.SecurityStatus{MainnetLiveForbidden: true}, cli, false)
		if access.Enabled || !access.Forbidden || access.Source != "forbidden" {
			t.Error("signer prohibition lost")
		}
	}
}
