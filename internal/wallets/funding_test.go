package wallets

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// Reads cannot use a new chain's token values, mutate cached observations,
// or dispatch a transfer. Unexpected calls through the embedded backend panic.
type balancesStub struct {
	custody.Backend
	wallet  custody.WalletPublic
	balance custody.BalanceResult
}

func (b balancesStub) GetWallet(context.Context, string) (custody.WalletPublic, error) {
	return b.wallet, nil
}

func (b balancesStub) ListWallets(context.Context) ([]custody.WalletPublic, error) {
	return []custody.WalletPublic{b.wallet}, nil
}

func (b balancesStub) FetchBalance(context.Context, string) (custody.BalanceResult, error) {
	return b.balance, nil
}

func (b balancesStub) ReadWalletAccountsSlicedRPC(context.Context, string, []string, int, int) (custody.WalletAccountsRPCResult, error) {
	return custody.WalletAccountsRPCResult{Cluster: b.wallet.RPC.Cluster, Lamports: []uint64{100}}, nil
}

func TestWalletSummaryScope(t *testing.T) {
	w := custody.WalletPublic{ID: "id", PublicKey: "pk", Role: custody.RoleWatch, Custody: custody.CustodyWatch}
	w.RPC.Configured = true
	w.RPC.Cluster = "devnet"
	b := balancesStub{wallet: w, balance: custody.BalanceResult{WalletID: w.ID, PublicKey: w.PublicKey, Cluster: "mainnet-beta", Tokens: []custody.TokenBalance{{Mint: "other", ValueUSD: 50}}}}
	s := Service{Fixture: func() bool { return false }, Tokens: func() (*soltokens.Engine, error) { return nil, nil }}
	if _, err := s.Balance(t.Context(), b, w.ID, true); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatal("accepted network mismatch", err)
	}
	s.balances.save(0, w, b.balance, false)
	for _, force := range []bool{true, false} {
		out, calls, err := s.Summary(t.Context(), b, force)
		got := out[w.ID]
		if err != nil || got.Lamports != 100 || len(got.Tokens) != 0 || got.TotalUSD != 0 || force != (calls == 1) {
			t.Fatal("summary leaked stale valuation or ignored TTL", got, calls, err)
		}
	}
	if _, ok := s.balances.get(w, false); ok {
		t.Fatal("summary populated full balance")
	}
	if _, err := TriggerWallet(t.Context(), b, w.ID); !errors.Is(err, custody.ErrRoleDenied) {
		t.Fatal("watch triggered", err)
	}
	w.Role = custody.RoleVault
	w.Custody = custody.CustodyNativeSigner
	b.wallet = w
	if _, err := TriggerWallet(t.Context(), b, w.ID); !errors.Is(err, custody.ErrRoleDenied) {
		t.Fatal("vault triggered", err)
	}
	if _, err := s.ManualReview(t.Context(), b, w.ID, custody.PrepareReviewRequest{SkillGrantID: "auto"}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatal(err)
	}
	if _, err := s.ManualReview(t.Context(), b, w.ID, custody.PrepareReviewRequest{Operation: "solana.batchNativeTransfer", BatchTransfers: []custody.BatchTransferInput{{AmountRaw: ^uint64(0)}, {AmountRaw: 1}}}); err == nil {
		t.Fatal("overflow accepted")
	}
}

func TestWalletQuoteScope(t *testing.T) {
	var s, other Service
	k := quoteKey{"bridge", "devnet|pk", "SOL|relay|1", "Chain:Case", "deposit"}
	s.quotes.record(k)
	for _, v := range []quoteKey{{"bridge", "mainnet-beta|pk", k.terms, k.recipient, k.deposit}, {"bridge", k.source, k.terms, "Chain:case", k.deposit}, {"private", k.source, k.terms, k.recipient, k.deposit}} {
		if s.quotes.check(v, true) {
			t.Fatal("wrong scope authorized")
		}
	}
	if other.quotes.check(k, true) {
		t.Fatal("cross-workspace quote")
	}
	var wg sync.WaitGroup
	var used atomic.Int32
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.quotes.check(k, true) {
				used.Add(1)
			}
		}()
	}
	wg.Wait()
	if used.Load() != 1 {
		t.Fatalf("consumed %d times", used.Load())
	}
	s.quotes.record(k)
	s.Reset()
	if s.quotes.check(k, false) {
		t.Fatal("quote survived reset")
	}
	s.quotes.expiry[k] = time.Now().Add(-time.Second)
	if s.quotes.check(k, true) {
		t.Fatal("expired quote")
	}
}

func TestWalletReadOnlySelection(t *testing.T) {
	list := []custody.WalletPublic{{ID: "one", Name: "Desk"}, {ID: "two", Name: "desk"}}
	if _, err := SelectReadOnly(list, "desk"); err == nil {
		t.Fatal("ambiguous label")
	}
	if got, err := SelectReadOnly(list, "two"); err != nil || got.ID != "two" {
		t.Fatal(got, err)
	}
	if _, err := SelectReadOnly(list, "missing"); err == nil {
		t.Fatal("missing ID fell back to default")
	}
	if spendable(10, ^uint64(0), 1) != 0 || spendable(10, 8, 3) != 0 || spendable(10, 8, 1) != 1 {
		t.Fatal("funding arithmetic")
	}
}

func TestPublicScopeRetiredActorCannotSkipStop(t *testing.T) {

	svc := Service{Stopped: func(context.Context) bool { return true }, Fixture: func() bool { t.Fatal("retired actor bypassed stop"); return true }}
	if _, err := svc.dispatch(t.Context(), nil, "wallet", "review", "owner-panic-evacuate", nil, nil); err == nil {
		t.Fatal("retired actor bypassed stop")
	}
}

type evmReadStub struct {
	custody.Backend
	wallet custody.EVMWalletPublic
	result custody.EVMBalanceResult
	onRead func()
}

func (b evmReadStub) GetEVMWallet(context.Context, string) (custody.EVMWalletPublic, error) {
	return b.wallet, nil
}
func (b evmReadStub) FetchEVMBalance(context.Context, string, []string) (custody.EVMBalanceResult, error) {
	if b.onRead != nil {
		b.onRead()
	}
	return b.result, nil
}

func TestWalletEVMBalanceScope(t *testing.T) {
	w := custody.EVMWalletPublic{ID: "watch", Address: "0xabc", Role: custody.EVMRoleWatch, Custody: custody.EVMCustodyWatchOnly}
	w.RPC.ChainID = 137
	w.RPC.Configured = true
	w.RPC.NetworkName = "Polygon"
	good := custody.EVMBalanceResult{WalletID: w.ID, Address: "0xABC", ChainID: 137, NetworkName: "Polygon", BalanceWei: "50"}
	s := Service{EVMQuota: func() error { return nil }, EVMUsage: func(string, string, int64) {}}
	b := evmReadStub{wallet: w, result: good, onRead: func() { s.Invalidate(w.ID) }}
	if got, err := s.EVMBalance(t.Context(), b, w.ID, nil); err == nil || got.BalanceWei != "" {
		t.Error("invalidated EVM balance returned")
	}
	for _, k := range []string{"watch", "wallet", "address", "chain", "network", "unpinned"} {
		t.Run(k, func(t *testing.T) {
			b := evmReadStub{wallet: w, result: good}
			switch k {
			case "wallet":
				b.result.WalletID = "other"
			case "address":
				b.result.Address = "0xdef"
			case "chain":
				b.result.ChainID = 1
			case "network":
				b.result.NetworkName = "Ethereum"
			case "unpinned":
				b.wallet.RPC.ChainID = 0
			}
			got, err := s.EVMBalance(t.Context(), b, w.ID, nil)
			if k == "watch" {
				if err != nil || got.BalanceWei != "50" {
					t.Fatal(got, err)
				}
			} else if !errors.Is(err, custody.ErrPolicyDenied) || got.BalanceWei != "" {
				t.Fatal("unverified wallet balance returned", err)
			}
		})
	}
}

func TestWalletFundingEligibility(t *testing.T) {
	for _, k := range []string{"trading", "vault", "watch", "archived", "frozen", "draining", "unknown", "missing-network"} {
		t.Run(k, func(t *testing.T) {
			w := custody.WalletPublic{ID: "src", PublicKey: "pk", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner}
			w.RPC.Cluster = "devnet"
			switch k {
			case "watch":
				w.Role = custody.RoleWatch
			case "vault":
				w.Role = custody.RoleVault
			case "archived":
				w.Policy.Archived = true
			case "frozen":
				w.Policy.Frozen = true
			case "draining":
				w.Policy.Draining = true
			case "unknown":
				w.Role = "other"
			case "missing-network":
				w.RPC.Cluster = ""
			}
			s := Service{Backend: func() (custody.Backend, error) { return balancesStub{wallet: w}, nil }, Stopped: func(context.Context) bool { return false }, Fixture: func() bool { return true }}
			if _, _, err := s.bridgeSource(t.Context(), w.ID); (err == nil) != (k == "trading") {
				t.Errorf("bridge source: %v", err)
			}
			if batchSource(w) != (k == "trading") {
				t.Error("incorrect batch authority")
			}
		})
	}
}

func TestWalletAgentBalanceUsesVerifiedSnapshot(t *testing.T) {
	w := custody.WalletPublic{ID: "watch", PublicKey: "public", Role: custody.RoleWatch, Custody: custody.CustodyWatch}
	w.RPC.Cluster = "devnet"
	b := balancesStub{wallet: w, balance: custody.BalanceResult{WalletID: w.ID, PublicKey: w.PublicKey, Cluster: w.RPC.Cluster, Lamports: 25}}
	s := Service{Backend: func() (custody.Backend, error) { return b, nil }, Live: func() bool { return false }, Tokens: func() (*soltokens.Engine, error) { return nil, nil }}
	symbol := func(string) string { return "" }
	view, err := s.AgentBalance(t.Context(), w.ID, true, symbol)
	if err != nil || view["lamports"] != "25" || view["watchOnly"] != true || view["signingEnabled"] != false {
		t.Fatal(view, err)
	}
	b.balance.Cluster = "mainnet-beta"
	if rows, _, err := s.AgentPortfolio(t.Context(), "devnet", true, symbol); err != nil || len(rows) != 1 || rows[0]["lamports"] != "25" {
		t.Fatal(rows)
	}
	s.Invalidate(w.ID)
	if _, err = s.AgentBalance(t.Context(), w.ID, true, symbol); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatal("foreign balance accepted after invalidation", err)
	}
	if rows, _, err := s.AgentPortfolio(t.Context(), "mainnet-beta", true, symbol); err != nil || len(rows) != 0 {
		t.Fatal("ignored network filter")
	}
}

func TestWalletTypedDataAuthority(t *testing.T) {
	w := custody.EVMWalletPublic{ID: "w", Address: "0xabc", Custody: custody.EVMCustodyNativeSigner}
	for _, role := range []string{custody.EVMRoleWatch, custody.EVMRoleVault, custody.EVMRoleTrading} {
		w.Role = role
		stops := 0
		s := Service{Stopped: func(context.Context) bool { stops++; return stops == 2 }}
		_, err := s.SignTypedData(t.Context(), evmReadStub{wallet: w}, w.ID, custody.EVMSignTypedDataRequest{})
		if err == nil || (role != custody.EVMRoleTrading && !errors.Is(err, custody.ErrRoleDenied)) {
			t.Fatal("signature authority", role, err)
		}
	}
}

func TestWalletRemovalFreshProof(t *testing.T) {
	w := custody.WalletPublic{ID: "id", PublicKey: "pk", Custody: custody.CustodyNativeSigner}
	w.RPC.Configured = true
	w.RPC.Cluster = "devnet"
	b := balancesStub{wallet: w, balance: custody.BalanceResult{WalletID: w.ID, PublicKey: w.PublicKey, Cluster: w.RPC.Cluster, RemovalVerified: true, Tokens: []custody.TokenBalance{{AmountRaw: 0}, {AmountRaw: 1}}}}
	if got := CheckRemoval(t.Context(), b, w, Obligations{}); got.TokenCount != 1 || len(got.DeleteBlockingReasons) != 2 {
		t.Fatal(got.TokenCount, got.DeleteBlockingReasons)
	}
	b.balance.RecoveryExported = true
	b.balance.RemovalDigest = "proof"
	b.balance.Tokens = nil
	if got := CheckRemoval(t.Context(), b, w, Obligations{}); !got.BalanceVerified || !got.CanDelete() {
		t.Fatal(got.DeleteBlockingReasons)
	}
	b.balance.Cluster = "mainnet-beta"
	if got := CheckRemoval(t.Context(), b, w, Obligations{}); got.BalanceVerified || got.RemovalDigest != "" || got.CanDelete() {
		t.Fatal("foreign removal proof accepted")
	}
}

func TestWatchAddressIdentityAfterReload(t *testing.T) {
	const a = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	const b = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1V"
	for _, batch := range []bool{false, true} {
		s := Service{Dir: t.TempDir()}
		if _, err := s.AddWatchedWallet(t.Context(), WatchedWalletInput{Address: a}); err != nil {
			t.Fatal(err)
		}
		s = Service{Dir: s.Dir}
		if batch {
			r, err := s.BatchImportWatchedWallets(t.Context(), WatchedWalletBatchRequest{RawText: a + "\n" + b + "\n" + b})
			if err != nil || r.Added != 1 || r.Skipped != 2 {
				t.Errorf("batch identity: %+v %v", r, err)
			}
		} else if _, err := s.AddWatchedWallet(t.Context(), WatchedWalletInput{Address: b}); err != nil {
			t.Error("distinct address rejected", err)
		}
	}
}

func TestWatchHexIdentityPreserved(t *testing.T) {
	const addr = "0xabcdefabcdefabcdefabcdefabcdefabcdefabcd"
	s := Service{Dir: t.TempDir()}
	r, err := s.BatchImportWatchedWallets(t.Context(), WatchedWalletBatchRequest{RawText: addr + "\n0xABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCD"})
	if err != nil || r.Added != 1 || r.Skipped != 1 || len(r.Errors) != 0 {
		t.Fatal(r, err)
	}
}

type transferProbe struct {
	balancesStub
	sent int
}

func (b *transferProbe) ExecuteNativeReview(context.Context, string, string, string) (custody.LedgerEntry, error) {
	b.sent++
	return custody.LedgerEntry{}, nil
}
func (b *transferProbe) SubmitHardwareSignedReview(context.Context, string, string, string, string) (custody.LedgerEntry, error) {
	b.sent++
	return custody.LedgerEntry{}, nil
}
func (b *transferProbe) GetReview(context.Context, string, string) (custody.WalletReview, error) {
	return custody.WalletReview{ID: "review", WalletID: "wrong"}, nil
}
func TestWalletDispatchScope(t *testing.T) {
	ctx := t.Context()
	w := custody.WalletPublic{ID: "a", PublicKey: "pk", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner}
	w.RPC.Cluster = "devnet"
	b := &transferProbe{balancesStub: balancesStub{wallet: w, balance: custody.BalanceResult{WalletID: w.ID, PublicKey: w.PublicKey, Cluster: w.RPC.Cluster, Lamports: 55}}}
	s := Service{Fixture: func() bool { return false }, Live: func() bool { return false }, Stopped: func(context.Context) bool { return false }, Tokens: func() (*soltokens.Engine, error) { return nil, nil }}
	if _, err := s.Balance(ctx, b, "wrong", true); err == nil {
		t.Error("different wallet returned")
	}
	if _, err := s.Balance(ctx, b, "a", true); err != nil {
		t.Fatal(err)
	}
	b.wallet.RPC.GenesisHash = "other"
	b.balance.Lamports = 66
	if got, err := s.Balance(ctx, b, "a", false); err != nil || got.Lamports != 66 {
		t.Error("cross-genesis cache", got.Lamports, err)
	}
	if _, _, err := s.ExecutionReview(ctx, b, "a", "review"); err == nil {
		t.Error("foreign review returned")
	}
	for _, hw := range []bool{false, true} {
		calls := 0
		s.Stopped = func(context.Context) bool { calls++; return calls > 1 }
		if hw {
			b.wallet.Custody = custody.CustodyHardware
			_, _ = s.SubmitManual(ctx, b, "a", "review", new("signed"))
		} else {
			_, _ = s.SubmitManual(ctx, b, "a", "review", nil)
		}
	}
	if b.sent != 0 {
		t.Error("late stop reached signer", b.sent)
	}
}

func TestWalletFundingDocumentFailClosed(t *testing.T) {
	for _, raw := range []string{"null", "{}", `{"version":1}`, `{"entries":{}}`} {
		s := Service{ReadPrivate: func(string) ([]byte, error) { return []byte(raw), nil }}
		if _, err := s.PredictionFunding("w"); err == nil {
			t.Errorf("missing funding structure accepted %s", raw)
		}
		if raw == "null" {
			if _, err := s.ListAddressBook(t.Context()); err == nil {
				t.Error("null address book accepted")
			}
		}
	}
}

type sweepProbe struct {
	custody.Backend
	current custody.SweepPlan
}

func (b sweepProbe) PlanWalletSweep(context.Context, string) (custody.SweepPlan, error) {
	return b.current, nil
}
func TestWalletSweepChangedBeforeDispatch(t *testing.T) {
	plan := custody.SweepPlan{WalletID: "id", Eligible: true, Enabled: true, Destination: "vault", SweepLamports: 10}
	b := sweepProbe{current: plan}
	s := Service{Backend: func() (custody.Backend, error) { return b, nil }}
	for _, change := range []string{"amount", "recipient", "token", "hold", "disabled", "reserve"} {
		b.current = plan
		switch change {
		case "amount":
			b.current.SweepLamports--
		case "recipient":
			b.current.Destination = "other"
		case "token":
			b.current.TokenSweeps = []custody.SweepTokenItem{{Mint: "other", AmountRaw: 1}}
		case "disabled":
			b.current.Enabled = false
		case "reserve":
			b.current.ReserveLamports++
		case "hold":
			b.current.Eligible = false
		}
		if sent, err := s.RunSweep(t.Context(), plan, "task", func(context.Context) error { return nil }); !errors.Is(err, custody.ErrPolicyConflict) || len(sent) != 0 {
			t.Error(change, sent, err)
		}
	}
}

func TestBatchSwapUsesExactSpendableUnits(t *testing.T) {
	w := custody.WalletPublic{ID: "id", PublicKey: "pk", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner}
	w.RPC.Cluster = "devnet"
	b := balancesStub{wallet: w, balance: custody.BalanceResult{WalletID: w.ID, PublicKey: w.PublicKey, Cluster: w.RPC.Cluster}}
	var got tradeexec.JupiterSwapQuoteRequest
	s := Service{
		Backend: func() (custody.Backend, error) { return b, nil },
		QuoteSwap: func(_ context.Context, _ string, q tradeexec.JupiterSwapQuoteRequest) (tradeexec.JupiterSwapQuoteResponse, error) {
			got = q
			return tradeexec.JupiterSwapQuoteResponse{}, nil
		},
	}
	other := custody.TokenBalance{Mint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1V", Decimals: 6, AmountRaw: 999000000, AmountHuman: "999"}
	exact := custody.TokenBalance{Mint: onchain.USDC, Decimals: 6, AmountRaw: 3000003, AmountHuman: "3.000003"}
	for _, tc := range []struct {
		name              string
		tokens            []custody.TokenBalance
		lamports, reserve uint64
		percent           float64
		raw               uint64
		want              string
	}{
		{"wrong mint", []custody.TokenBalance{other}, 0, 0, 100, 0, ""},
		{"duplicate proof", []custody.TokenBalance{exact, exact}, 0, 0, 100, 0, ""},
		{"unverified display", []custody.TokenBalance{{Mint: onchain.USDC, AmountHuman: "15", Decimals: 6}}, 0, 0, 100, 0, ""},
		{"unsupported precision", []custody.TokenBalance{{Mint: onchain.USDC, AmountRaw: 100, AmountHuman: "1", Decimals: 64}}, 0, 0, 100, 0, ""},
		{"exact mint", []custody.TokenBalance{other, exact}, 0, 0, 100, 3000003, "3.000003"},
		{"floor", []custody.TokenBalance{exact}, 0, 0, 50, 1500001, "1.500001"},
		{"reserve", nil, 8000999, 8000000, 100, 999, "0.000000999"},
		{"subunit", nil, 5000001, 0, 50, 0, ""},
		{"decimal percent", nil, 5010000, 0, 0.29, 29, "0.000000029"},
		{"large", nil, ^uint64(0), 0, 100, ^uint64(0) - 5000000, "18446744073.704551615"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b.wallet.Policy.MinReserveLamports = tc.reserve
			b.balance.Lamports, b.balance.Tokens = tc.lamports, tc.tokens
			got = tradeexec.JupiterSwapQuoteRequest{}
			in, out := onchain.SOL, onchain.USDC
			if tc.tokens != nil {
				in, out = out, in
			}
			_, items, exec, resp, err := s.PrepareBatchSolanaSwap(t.Context(), BatchSwapRequest{WalletIDs: []string{w.ID, w.ID}, InputMint: in, OutputMint: out, AmountMode: "percent", Percent: tc.percent, DryRun: true})
			if err != nil || len(items) != 0 || exec != nil || len(resp.Results) != 1 {
				t.Fatalf("dry run: %+v %v", resp, err)
			}
			if tc.raw == 0 {
				if resp.Skipped != 1 || got.InputMint != "" {
					t.Fatalf("unexpected quote for %s", got.AmountHuman)
				}
			} else if resp.Quoted != 1 || got.AmountRaw != tc.raw || got.AmountHuman != tc.want || resp.Results[0].AmountHuman != tc.want || got.PrepareReview {
				t.Fatalf("quoted %d / %q, want %d / %q", got.AmountRaw, got.AmountHuman, tc.raw, tc.want)
			}
		})
	}
}

func TestWalletLifecycleBindsRevision(t *testing.T) {
	w := custody.WalletPublic{Role: custody.RoleMining, Policy: custody.WalletPolicy{PolicyHash: "revision"}}
	for _, op := range []Lifecycle{Drain, Archive, Reactivate} {
		next, ok := op.Change(w)
		if !ok || next.ExpectedPolicyHash != "revision" || next.ConfirmLoosen != (op == Reactivate) || next.Policy.Archived != (op == Archive) || next.Policy.Draining != (op == Drain) {
			t.Fatalf("bad change for %d", op)
		}
		w.Policy = next.Policy
		if _, changed := op.Change(w); changed {
			t.Fatalf("repeated transition %d", op)
		}
	}
	if _, ok := Drain.Change(custody.WalletPublic{Role: custody.RoleVault}); ok {
		t.Fatal("Vault accepted drain")
	}
}

type portfolioWallets struct {
	custody.Backend
	list []custody.WalletPublic
}

func (p portfolioWallets) ListWallets(context.Context) ([]custody.WalletPublic, error) {
	return p.list, nil
}

func TestAgentPortfolioAddressScope(t *testing.T) {
	w := custody.WalletPublic{ID: "watch", PublicKey: "key", Role: custody.RoleWatch, Custody: custody.CustodyWatch}
	w.RPC.Cluster = "devnet"
	owned, archived, watch, other := w, w, w, w
	owned.ID, owned.Role, owned.Custody = "owned", custody.RoleTrading, custody.CustodyNativeSigner
	archived.ID, archived.PublicKey, archived.Policy.Archived = "old", "old", true
	watch.ID, watch.PublicKey = "visible", "Key"
	other.ID, other.RPC.Cluster = "other", "mainnet-beta"
	b := portfolioWallets{list: []custody.WalletPublic{w, archived, owned, watch, other}}
	if a := AggregateWallets(b.list, OwnedWallets); len(a) != 1 || a[0].ID != owned.ID {
		t.Fatal("watch or archived wallet in owned holdings", a)
	}
	if a := AggregateWallets(b.list, MainnetSigners); len(a) != 0 {
		t.Fatal("non-mainnet signer in production markers", a)
	}
	if a := AggregateWallets(b.list, observedWallets); len(a) != 3 {
		t.Fatal("conflated networks or counted aliases", a)
	}
	s := Service{Backend: func() (custody.Backend, error) { return b, nil }, Live: func() bool { return true }}
	rows, n, err := s.AgentPortfolio(t.Context(), "devnet", false, nil)
	if err != nil || n != 2 || len(rows) != 2 || rows[0]["accountId"] != "owned" || rows[0]["watchOnly"] != false || rows[1]["watchOnly"] != true || rows[0]["signingEnabled"] != false {
		t.Error(rows, n, err)
	}
	if v, err := s.AgentBalance(t.Context(), w.ID, false, nil); err != nil || v["watchOnly"] != true || v["signingEnabled"] != false {
		t.Error(v, err)
	}
}

func TestAgentPortfolioIncompleteObservation(t *testing.T) {
	w := custody.WalletPublic{ID: "known"}
	w.RPC.Cluster = "testnet"
	b := portfolioWallets{list: []custody.WalletPublic{w}}
	s := Service{Backend: func() (custody.Backend, error) { return b, nil }}
	rows, n, err := s.AgentPortfolio(t.Context(), "testnet", true, nil)
	if err != nil || n != 1 || len(rows) != 1 || rows[0]["status"] != "locked_or_unavailable" || rows[0]["signingEnabled"] != false {
		t.Errorf("missing address should be unavailable without any RPC: %v %d %v", rows, n, err)
	}
}

type boundaryProbe struct {
	transferProbe
	receipt custody.LedgerEntry
	onRead  func()
}

func (b *boundaryProbe) FetchBalance(context.Context, string) (custody.BalanceResult, error) {
	b.onRead()
	return b.balance, nil
}

func (b *boundaryProbe) ReconcileLedgerEntry(context.Context, string, string) (custody.LedgerEntry, error) {
	return b.receipt, nil
}

func TestWalletBoundaryIdentity(t *testing.T) {
	w := custody.WalletPublic{ID: "a", PublicKey: "pk", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner}
	w.RPC.Cluster = "devnet"
	other := w
	other.ID = "b"
	s := Service{Tokens: func() (*soltokens.Engine, error) { return nil, nil }}
	if _, err := destination(w.PublicKey, []custody.WalletPublic{w, other}); err == nil {
		t.Error("ambiguous raw destination used")
	}
	if matchesSelector("@wallet:a", "b", "@wallet:a") {
		t.Error("handle overrides canonical id")
	}
	if _, err := SelectReadOnly([]custody.WalletPublic{w, w}, "a"); err == nil {
		t.Error("ambiguous ID accepted")
	}
	for _, ids := range [][]string{{"a", "gone"}, {"a", "b"}} {
		if _, err := s.ResolveTargetWallets(t.Context(), "", ids, []custody.WalletPublic{w, other}); err == nil {
			t.Error("stale or aliased funding selection accepted", ids)
		}
	}
	b := &boundaryProbe{onRead: func() { s.Invalidate("a") }}
	b.wallet = w
	b.balance = custody.BalanceResult{WalletID: "a", Cluster: "devnet", PublicKey: "pk", Lamports: 12}
	if bal, err := s.Balance(t.Context(), b, "a", true); err == nil || bal.Lamports != 0 {
		t.Error("invalidated read escaped", err)
	}
	b.onRead = func() {}
	if bal, err := s.Balance(t.Context(), b, "a", false); err != nil || bal.Lamports != 12 {
		t.Fatal("fresh retry", err)
	}
}

func TestWalletBoundaryDispatch(t *testing.T) {
	b := &boundaryProbe{}
	b.wallet = custody.WalletPublic{ID: "a", PublicKey: "pk", Role: "unknown", Custody: custody.CustodyNativeSigner}
	b.wallet.RPC.Cluster = "devnet"
	s := Service{Stopped: func(context.Context) bool { return false }}
	for _, err := range []error{nil, custody.ErrAmbiguousState, custody.ErrRoleDenied} {
		status, _ := batchStatus(err)
		if (status == "executed") != (err == nil) || (status == "pending") != errors.Is(err, custody.ErrAmbiguousState) {
			t.Error("receipt status", status, err)
		}
	}
	if _, err := s.SubmitManual(t.Context(), b, "a", "r", nil); err == nil || b.sent != 0 {
		t.Error("unknown role reached signer")
	}
	b.wallet.Role = custody.RoleTrading
	if _, err := s.SubmitManual(t.Context(), b, "a", "r", nil); !errors.Is(err, custody.ErrAmbiguousState) {
		t.Error("empty native receipt accepted", err)
	}
	b.wallet.Custody = custody.CustodyHardware
	if _, err := s.SubmitManual(t.Context(), b, "a", "r", new("signed")); !errors.Is(err, custody.ErrAmbiguousState) {
		t.Error("empty hardware receipt accepted", err)
	}
	entry := custody.LedgerEntry{ID: "led", ReviewID: "r", WalletID: "a", TxSignature: "sig", Cluster: "devnet", State: custody.LedgerBroadcast}
	for _, field := range []string{"wallet", "review", "signature", "ledger", "network", "policy", "valid"} {
		b.receipt = entry
		b.receipt.State = custody.LedgerConfirmed
		switch field {
		case "wallet":
			b.receipt.WalletID = "other"
		case "review":
			b.receipt.ReviewID = "other"
		case "signature":
			b.receipt.TxSignature = "other"
		case "ledger":
			b.receipt.ID = "other"
		case "network":
			b.receipt.Cluster = "other"
		case "policy":
			b.receipt.PolicyHash = "other"
		}
		got := waitCustodyLedgerTerminal(t.Context(), b, "a", entry, time.Second)
		if (got.State == custody.LedgerConfirmed) != (field == "valid") {
			t.Error("wrong terminal receipt", field)
		}
	}
}

func TestWalletBoundaryUnpricedSOL(t *testing.T) {
	s := Service{Tokens: func() (*soltokens.Engine, error) { return nil, nil }, Fixture: func() bool { return false }}
	if got := s.EstimateSolanaBridgeInputUSD(t.Context(), "SOL", 1); got != 0 {
		t.Fatalf("missing price became $%g", got)
	}
}

type sweepDispatch struct {
	boundaryProbe
	plan     custody.SweepPlan
	prepared int
}

func (b *sweepDispatch) PlanWalletSweep(context.Context, string) (custody.SweepPlan, error) {
	return b.plan, nil
}
func (b *sweepDispatch) PrepareReview(_ context.Context, in custody.PrepareReviewRequest) (custody.WalletReview, error) {
	b.prepared++
	return custody.WalletReview{ID: "r", WalletID: in.WalletID, SimulationOK: true, Operation: in.Operation, Destination: in.Destination, AmountRaw: in.AmountRaw}, nil
}
func (b *sweepDispatch) ExecuteNativeReview(context.Context, string, string, string) (custody.LedgerEntry, error) {
	b.sent++
	return custody.LedgerEntry{ID: "l", WalletID: "a", ReviewID: "r", TxSignature: "sig", Cluster: "devnet", State: custody.LedgerBroadcast}, nil
}
func TestWalletBoundarySweepGrantAndFinality(t *testing.T) {
	b := &sweepDispatch{plan: custody.SweepPlan{WalletID: "a", Eligible: true, Enabled: true, Destination: "vault", SweepLamports: 10}}
	b.wallet = custody.WalletPublic{ID: "a", PublicKey: "pk", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner}
	b.wallet.RPC.Cluster = "devnet"
	s := Service{Stopped: func(context.Context) bool { return false }, Backend: func() (custody.Backend, error) { return b, nil }}
	_, err := s.RunSweep(t.Context(), b.plan, "task", func(context.Context) error { return custody.ErrPolicyDenied })
	if !errors.Is(err, custody.ErrPolicyDenied) || b.prepared != 1 || b.sent != 0 {
		t.Fatal("revoked during prepare", err, b.sent)
	}
	b.receipt = custody.LedgerEntry{ID: "l", WalletID: "a", ReviewID: "r", TxSignature: "different", Cluster: "devnet", State: custody.LedgerConfirmed}
	allow := func(context.Context) error { return nil }
	if sent, err := s.RunSweep(t.Context(), b.plan, "task", allow); !errors.Is(err, custody.ErrAmbiguousState) || len(sent) != 0 || b.sent != 1 {
		t.Fatal("unproven final leg", sent, err, b.sent)
	}
	b.receipt.WalletID = "other"
	if entry, err := s.Reconcile(t.Context(), b, "a", "l", nil); !errors.Is(err, custody.ErrAmbiguousState) || entry.ID != "" || b.sent != 1 {
		t.Fatal("foreign reconciliation", entry, err)
	}
	b.receipt.WalletID = "a"
	b.receipt.TxSignature = "sig"
	b.sent = 0
	if sent, err := s.RunSweep(t.Context(), b.plan, "task", allow); err != nil || len(sent) != 1 || sent[0] != "sig" || b.sent != 1 {
		t.Fatal("matching final leg", sent, err, b.sent)
	}
}

func TestStep312WatchCommit(t *testing.T) {
	ctx := t.Context()
	var deliveries atomic.Int32
	s := Service{Dir: t.TempDir(), Fixture: func() bool { return true }, PublishWatch: func(_ context.Context, _ []WatchedWallet, ev []WatchedWalletCheckEvent) {
		deliveries.Add(int32(len(ev)))
	}}
	_, err := s.AddWatchedWallet(ctx, WatchedWalletInput{Chain: "evm", Address: "0x1111111111111111111111111111111111111111", WatchReceive: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	tmp := s.watchedWalletsPath() + ".tmp"
	if err = os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CheckWatchedWallets(ctx, nil); err == nil || deliveries.Load() != 0 {
		t.Error("reported an unsaved observation")
	}
	if err = os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = s.CheckWatchedWallets(c, nil); !errors.Is(err, context.Canceled) || deliveries.Load() != 0 {
		t.Error("committed a canceled observation")
	}
	var ready sync.WaitGroup
	ready.Add(2)
	s.Now = func() time.Time { ready.Done(); ready.Wait(); return time.Unix(1720000000, 0) }
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if _, err := s.CheckWatchedWallets(ctx, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := deliveries.Load(); got != 1 {
		t.Fatalf("two probes of one snapshot delivered %d events", got)
	}
}
