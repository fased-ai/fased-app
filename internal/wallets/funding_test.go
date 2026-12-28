package wallets

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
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
	w := custody.WalletPublic{ID: "id", PublicKey: "pk", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner}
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
	reviews int
	sent    int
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
	b.reviews++
	return custody.WalletReview{ID: "review", WalletID: "wrong"}, nil
}
func TestLockedSourcePrecedesReview(t *testing.T) {
	for _, kind := range []string{custody.CustodyHardware, custody.CustodyNativeSigner} {
		b := &transferProbe{}
		b.wallet = custody.WalletPublic{ID: "a", PublicKey: "pk", Role: custody.RoleVault, Custody: kind}
		b.wallet.RPC.Cluster = "mainnet-beta"
		s := Service{}
		if _, err := s.ManualProof(t.Context(), b, "a", "review", kind == custody.CustodyHardware); !errors.Is(err, custody.ErrPolicyDenied) || b.reviews != 0 {
			t.Errorf("%s locked source: %v, reads %d", kind, err, b.reviews)
		}
		b.wallet.RPC.Cluster = "devnet"
		if _, err := s.ManualProof(t.Context(), b, "a", "review", kind == custody.CustodyHardware); !errors.Is(err, custody.ErrPolicyConflict) || b.reviews != 1 {
			t.Errorf("%s foreign review: %v, reads %d", kind, err, b.reviews)
		}
	}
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
	if _, err := s.ManualProof(ctx, b, "a", "review", false); err == nil {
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
	alter    func(*custody.WalletReview)
}

func newSweepDispatch() *sweepDispatch {
	b := &sweepDispatch{plan: custody.SweepPlan{WalletID: "a", Eligible: true, Enabled: true, Destination: "vault", SweepLamports: 10}}
	b.wallet = custody.WalletPublic{ID: "a", PublicKey: "pk", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner}
	b.wallet.RPC.Configured, b.wallet.RPC.Cluster, b.wallet.RPC.GenesisHash = true, "devnet", "genesis"
	b.wallet.Policy.PolicyHash = "policy"
	b.plan.SourceBinding = tradeaccounts.WalletDigest(b.wallet)
	return b
}

func (b *sweepDispatch) PlanWalletSweep(context.Context, string) (custody.SweepPlan, error) {
	return b.plan, nil
}
func (b *sweepDispatch) PrepareReview(_ context.Context, in custody.PrepareReviewRequest) (custody.WalletReview, error) {
	b.prepared++
	rev := custody.WalletReview{ID: "r", WalletID: in.WalletID, SimulationOK: true, Operation: in.Operation, Destination: in.Destination, AmountRaw: in.AmountRaw, Mint: in.Mint, IsBotOrAuto: in.IsBotOrAuto, Role: b.wallet.Role, Custody: b.wallet.Custody, GenesisHash: b.wallet.RPC.GenesisHash, PolicyHash: b.wallet.Policy.PolicyHash, ConnectionsHash: custody.ComputeConnectionsHash(b.wallet.Connections), TxDigest: "digest"}
	if b.alter != nil {
		b.alter(&rev)
	}
	return rev, nil
}
func (b *sweepDispatch) ExecuteNativeReview(context.Context, string, string, string) (custody.LedgerEntry, error) {
	b.sent++
	return custody.LedgerEntry{ID: "l", WalletID: "a", ReviewID: "r", TxSignature: "sig", Cluster: "devnet", PolicyHash: "policy", State: custody.LedgerBroadcast}, nil
}
func TestWalletBoundarySweepGrantAndFinality(t *testing.T) {
	b := newSweepDispatch()
	s := Service{Stopped: func(context.Context) bool { return false }, Backend: func() (custody.Backend, error) { return b, nil }}
	_, err := s.RunSweep(t.Context(), b.plan, "task", func(context.Context) error { return custody.ErrPolicyDenied })
	if !errors.Is(err, custody.ErrPolicyDenied) || b.prepared != 1 || b.sent != 0 {
		t.Fatal("revoked during prepare", err, b.sent)
	}
	b.receipt = custody.LedgerEntry{ID: "l", WalletID: "a", ReviewID: "r", TxSignature: "different", Cluster: "devnet", PolicyHash: "policy", State: custody.LedgerConfirmed}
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
	s := Service{Dir: t.TempDir(), Fixture: func() bool { return true }, PublishWatch: func(_ context.Context, ev []WatchedWalletCheckEvent) {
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

func TestSweepReviewOwnership(t *testing.T) {
	b := newSweepDispatch()
	s := Service{Stopped: func(context.Context) bool { return false }, Backend: func() (custody.Backend, error) { return b, nil }}
	b.receipt = custody.LedgerEntry{ID: "l", WalletID: "a", ReviewID: "r", TxSignature: "sig", Cluster: "devnet", PolicyHash: "policy", State: custody.LedgerConfirmed}
	for name, alter := range map[string]func(*custody.WalletReview){
		"wallet":      func(r *custody.WalletReview) { r.WalletID = "other" },
		"recipient":   func(r *custody.WalletReview) { r.Destination = "other" },
		"amount":      func(r *custody.WalletReview) { r.AmountRaw++ },
		"operation":   func(r *custody.WalletReview) { r.Operation = "jupiter.swap" },
		"asset":       func(r *custody.WalletReview) { r.Mint = "other" },
		"authority":   func(r *custody.WalletReview) { r.IsBotOrAuto = !r.IsBotOrAuto },
		"policy":      func(r *custody.WalletReview) { r.PolicyHash = "changed" },
		"network":     func(r *custody.WalletReview) { r.GenesisHash = "other" },
		"review":      func(r *custody.WalletReview) { r.ID = "" },
		"connections": func(r *custody.WalletReview) { r.ConnectionsHash = "stale" },
		"digest":      func(r *custody.WalletReview) { r.TxDigest = "" },
	} {
		t.Run(name, func(t *testing.T) {
			b.alter = alter
			b.sent = 0
			if _, reviews, err := s.PrepareSweep(t.Context(), b, "a"); err == nil || len(reviews) != 0 {
				t.Error("manual returned mismatched review")
			}
			if _, err := s.RunSweep(t.Context(), b.plan, "task", func(context.Context) error { return nil }); err == nil || b.sent != 0 {
				t.Error("task submitted mismatched review")
			}
		})
	}
	b.alter = nil
	b.plan.TokenSweeps = []custody.SweepTokenItem{{Mint: "mint", AmountRaw: 4}}
	if _, reviews, err := s.PrepareSweep(t.Context(), b, "@wallet:a"); err != nil || len(reviews) != 2 || reviews[1].Mint != "mint" {
		t.Error("canonical manual sweep", err)
	}
	b.plan.TokenSweeps = nil
	b.sent = 0
	if _, err := s.RunSweep(t.Context(), b.plan, "task", func(context.Context) error { b.wallet.Policy.Frozen = true; return nil }); err == nil || b.sent != 0 {
		t.Error("late freeze reached dispatch")
	}
}

func TestC5ManualSource(t *testing.T) {
	b := newSweepDispatch()
	s := Service{}
	for _, kind := range []string{custody.CustodyHardware, custody.CustodyNativeSigner} {
		b.wallet.Custody = kind
		for _, alter := range []func(*custody.WalletReview){
			func(r *custody.WalletReview) { r.WalletID = "foreign" },
			func(r *custody.WalletReview) { r.ConnectionsHash = "stale" },
			func(r *custody.WalletReview) { r.IsBotOrAuto = true },
			func(r *custody.WalletReview) { r.TxDigest = "" },
			nil,
		} {
			b.alter = alter
			rev, err := s.ManualReview(t.Context(), b, "a", custody.PrepareReviewRequest{AmountRaw: 10})
			if (alter == nil) != (err == nil) || (err != nil && rev.ID != "") {
				t.Errorf("%s invalid manual review outcome: %v", kind, err)
			}
		}
	}
}

func TestC5ReconciliationEvidence(t *testing.T) {
	b := newSweepDispatch()
	s := Service{}
	valid := custody.LedgerEntry{ID: "l", WalletID: "a", ReviewID: "r", Cluster: "devnet", TxSignature: "sig", State: custody.LedgerConfirmed}
	for _, field := range []string{"review", "network", "signature", "valid"} {
		b.receipt = valid
		switch field {
		case "review":
			b.receipt.ReviewID = ""
		case "network":
			b.receipt.Cluster = ""
		case "signature":
			b.receipt.TxSignature = ""
		}
		loaded := false
		got, err := s.Reconcile(t.Context(), b, "a", "l", func() *trade.Service { loaded = true; return nil })
		if field == "valid" {
			if !loaded || err != nil || got.ID != "l" {
				t.Error("missing projection", err)
			}
		} else if loaded || !errors.Is(err, custody.ErrAmbiguousState) || got.ID != "" {
			t.Error("incomplete receipt reached projection", field)
		}
	}
}

type clusterFreezeProbe struct {
	custody.Backend
	rows  []custody.WalletPublic
	fail  string
	calls []string
}

func (b *clusterFreezeProbe) ListWallets(context.Context) ([]custody.WalletPublic, error) {
	return b.rows, nil
}
func (b *clusterFreezeProbe) SetFreeze(_ context.Context, id string, frozen bool, reason, actor string) (custody.WalletPublic, error) {
	b.calls = append(b.calls, id)
	if id == b.fail {
		return custody.WalletPublic{}, custody.ErrVaultLocked
	}
	for i := range b.rows {
		if b.rows[i].ID == id {
			b.rows[i].Policy.Frozen = frozen
			b.rows[i].Policy.FreezeReason = reason
			return b.rows[i], nil
		}
	}
	return custody.WalletPublic{}, custody.ErrWalletNotFound
}

func TestE6PartialFreezeAndReplacement(t *testing.T) {
	b := &clusterFreezeProbe{rows: []custody.WalletPublic{{ID: "a", HDRootID: "root"}, {ID: "b", HDRootID: "root"}}, fail: "b"}
	s := Service{Dir: t.TempDir(), Backend: func() (custody.Backend, error) { return b, nil }}
	c := WalletCluster{ID: "one", HDRootID: "root", WalletIDs: []string{"a", "b"}}
	save := func(c WalletCluster) {
		if err := s.saveWalletClustersLocked([]WalletCluster{c}); err != nil {
			t.Fatal(err)
		}
	}
	save(c)
	freeze := func() (WalletCluster, int, error) { return s.SetWalletClusterFreeze(t.Context(), c.ID, true, "hold") }
	if got, n, err := freeze(); !errors.Is(err, custody.ErrVaultLocked) || n != 1 || got.Frozen {
		t.Fatal(got, n, err)
	}
	b.fail = ""
	if got, n, err := freeze(); err != nil || n != 2 || !got.Frozen || len(b.calls) != 3 || b.calls[2] != "b" {
		t.Errorf("retry rewrote committed members: %v, %d, %v", b.calls, n, err)
	}
	c.HDRootID = "replacement"
	save(c)
	if _, _, err := freeze(); err == nil || len(b.calls) != 3 {
		t.Error("mutated wallets after root replacement")
	}
}

func TestE6BatchApprovalBinding(t *testing.T) {
	for _, tc := range []struct {
		route          string
		first, changed any
	}{
		{"batch/disperse", BatchDisperseRequest{TargetWalletIDs: []string{"a"}}, BatchDisperseRequest{TargetWalletIDs: []string{"b"}}},
		{"batch/swap", BatchSwapRequest{MaxPriorityFeeLamports: 1}, BatchSwapRequest{MaxPriorityFeeLamports: 2}},
	} {
		var p tradeexec.Preparations
		builds, calls := 0, 0
		run := func(req any, approved string) bool {
			_, ok, err := p.RunSigner(time.Now, "session", "execute-batch", "*", tc.route, req, func() (string, func(context.Context) (any, error), any, error) {
				builds++
				digest := "original"
				if builds > 1 {
					digest = "changed"
				}
				return digest, func(context.Context) (any, error) { calls++; return nil, nil }, nil, nil
			}, func(d string) (context.Context, bool) { return t.Context(), d == approved })
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}
		if run(tc.first, "") || run(tc.changed, "original") || calls != 0 || !run(tc.first, "original") || calls != 1 || builds != 2 {
			t.Fatal(tc.route, builds, calls)
		}
	}
}

func TestE6RegistrationAndCommitErrors(t *testing.T) {
	s := Service{Dir: t.TempDir(), Backend: func() (custody.Backend, error) { return &clusterFreezeProbe{}, nil }}
	calls := 0
	create := func(custody.Backend) (string, []custody.WalletPublic, error) {
		calls++
		return "root", []custody.WalletPublic{{ID: "a", Role: "trading"}, {ID: "b", Role: "trading"}}, nil
	}
	path := s.walletClustersPath()
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.registerCluster(t.Context(), WalletCluster{}, create); err == nil || calls != 0 {
		t.Fatal("signer invoked on unreadable metadata")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.registerCluster(t.Context(), WalletCluster{}, create)
	if !errors.Is(err, custody.ErrPolicyConflict) || calls != 0 {
		t.Fatal("signer invoked with blocked staging file")
	}
	c := WalletCluster{ID: "one", HDRootID: "root", WalletIDs: []string{"a", "b"}}
	if err = os.Remove(path + ".tmp"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.commitCluster(c, "third", false); !errors.Is(err, ErrClusterNotFound) {
		t.Fatal("missing cluster", err)
	}
	replacement := c
	replacement.HDRootID = "different"
	if err = s.saveWalletClustersLocked([]WalletCluster{replacement}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.commitCluster(c, "third", false); !errors.Is(err, custody.ErrPolicyConflict) {
		t.Fatal("replaced cluster", err)
	}
}

func TestE7ClusterRestartDoesNotReplayRegistration(t *testing.T) {
	dir := t.TempDir()
	open := func() *Service {
		return &Service{Dir: dir, Backend: func() (custody.Backend, error) { return &clusterFreezeProbe{}, nil }}
	}
	s := open()
	path := s.walletClustersPath()
	calls := 0
	create := func(custody.Backend) (string, []custody.WalletPublic, error) {
		calls++
		if calls == 1 {
			// Fail the final metadata replacement after the signer has committed.
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		return "root", []custody.WalletPublic{{ID: "a", Role: "trading"}, {ID: "b", Role: "trading"}}, nil
	}
	if c, rows, err := s.registerCluster(t.Context(), WalletCluster{}, create); err == nil || calls != 1 || len(rows) != 2 || c.HDRootID != "root" {
		t.Fatal("missing commit error", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	s = open()
	if _, _, err := s.registerCluster(t.Context(), WalletCluster{}, create); !errors.Is(err, custody.ErrPolicyConflict) || calls != 1 {
		t.Fatal("retried signer before reconciling registration", calls, err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListWalletClusters(t.Context())
	if err != nil || len(rows) != 1 || rows[0].HDRootID != "root" || len(rows[0].WalletIDs) != 2 {
		t.Fatal("missing pending cluster", err)
	}
}

func TestE7ClusterReplacedDuringRegistration(t *testing.T) {
	s := Service{Dir: t.TempDir(), Backend: func() (custody.Backend, error) { return &clusterFreezeProbe{}, nil }}
	_, _, err := s.registerCluster(t.Context(), WalletCluster{}, func(custody.Backend) (string, []custody.WalletPublic, error) {
		if err := os.WriteFile(s.walletClustersPath(), []byte(`[{"id":"replacement"}]`), 0600); err != nil {
			t.Fatal(err)
		}
		return "root", []custody.WalletPublic{{ID: "a", Role: "trading"}, {ID: "b", Role: "trading"}}, nil
	})
	rows, readErr := s.ListWalletClusters(t.Context())
	if !errors.Is(err, custody.ErrPolicyConflict) || readErr != nil || len(rows) != 1 || rows[0].ID != "replacement" {
		t.Fatal("overwrote replaced cluster data", err, readErr)
	}
}

func TestStageEAuditRegistrationReply(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{{"truncated", "{"}, {"wrong type", "[1]"}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			calls := 0
			create := func(custody.Backend) (string, []custody.WalletPublic, error) {
				calls++
				var reply struct{ RootID string }
				return "", nil, json.Unmarshal([]byte(tc.raw), &reply)
			}
			for i := 0; i < 2; i++ {
				s := Service{Dir: dir, Backend: func() (custody.Backend, error) { return &clusterFreezeProbe{}, nil }}
				_, _, err := s.registerCluster(t.Context(), WalletCluster{}, create)
				if err == nil || calls != 1 || i == 1 && !errors.Is(err, custody.ErrPolicyConflict) {
					t.Fatalf("attempt %d dispatched %d times: %v", i, calls, err)
				}
			}
		})
	}
}

func TestStageEAuditStagingReplacement(t *testing.T) {
	for _, reject := range []bool{false, true} {
		s := Service{Dir: t.TempDir(), Backend: func() (custody.Backend, error) { return &clusterFreezeProbe{}, nil }}
		path := s.walletClustersPath()
		staged := path + ".tmp"
		_, _, err := s.registerCluster(t.Context(), WalletCluster{}, func(custody.Backend) (string, []custody.WalletPublic, error) {
			if err := os.Rename(staged, staged+".prior"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(staged, []byte("replacement"), 0600); err != nil {
				t.Fatal(err)
			}
			if reject {
				return "", nil, custody.ErrRoleDenied
			}
			return "root", []custody.WalletPublic{{ID: "a", Role: "trading"}, {ID: "b", Role: "trading"}}, nil
		})
		got, readErr := os.ReadFile(staged)
		_, statErr := os.Stat(path)
		if err == nil || string(got) != "replacement" || !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("replacement lost (reject=%v): %v, %v", reject, err, readErr)
		}
	}
}

func TestH1WatchSelectionBeforeProbes(t *testing.T) {
	ctx := t.Context()
	reads, events := 0, 0
	s := Service{Dir: t.TempDir(), Fixture: func() bool { return true }, Tokens: func() (*soltokens.Engine, error) { reads++; return nil, errors.New("unrelated token read") }}
	s.PublishWatch = func(_ context.Context, ev []WatchedWalletCheckEvent) { events += len(ev) }
	a, err := s.AddWatchedWallet(ctx, WatchedWalletInput{Chain: "evm", Address: "0x1111111111111111111111111111111111111111", WatchReceive: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.AddWatchedWallet(ctx, WatchedWalletInput{Chain: "solana", Kind: "token", Address: onchain.USDC})
	if err != nil {
		t.Fatal(err)
	}
	reads = 0
	for _, ids := range [][]string{{}, {" "}, {a.ID, " "}, {a.ID, "missing"}} {
		if _, err := s.CheckWatchedWallets(ctx, ids); err == nil {
			t.Errorf("accepted %q", ids)
		}
	}
	if reads != 0 || events != 0 {
		t.Errorf("invalid selection made %d reads and %d events", reads, events)
	}
	reads = 0
	got, err := s.CheckWatchedWallets(ctx, []string{" " + a.ID, a.ID})
	if err != nil || reads != 0 || events != 1 || got.Checked != 1 || len(got.Items) != 2 {
		t.Fatalf("scoped probe: reads=%d events=%d checked=%d err=%v", reads, events, got.Checked, err)
	}
}

func TestH1WatchEditWhileChecking(t *testing.T) {
	ctx := t.Context()
	s := Service{Dir: t.TempDir(), Fixture: func() bool { return true }}
	w, err := s.AddWatchedWallet(ctx, WatchedWalletInput{Chain: "evm", Address: "0x1111111111111111111111111111111111111111", WatchReceive: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time {
		if _, err := s.UpdateWatchedWallet(ctx, w.ID, WatchedWalletPatch{Label: new("replacement"), AlertsEnabled: new(false)}); err != nil {
			t.Fatal(err)
		}
		return time.Unix(1720000000, 0)
	}
	s.PublishWatch = func(context.Context, []WatchedWalletCheckEvent) { t.Error("published a stale observation") }
	got, err := s.CheckWatchedWallets(ctx, []string{w.ID})
	if err != nil || got.Unavailable != 1 || len(got.Items) != 1 || got.Items[0].Label != "replacement" || got.Items[0].LastCheckedAt != 0 || len(got.Events) != 0 {
		t.Fatalf("stale result %+v %v", got, err)
	}
}

type changingSummary struct {
	balancesStub
	change func()
	reads  int
}

func (b *changingSummary) ReadWalletAccountsSlicedRPC(context.Context, string, []string, int, int) (custody.WalletAccountsRPCResult, error) {
	b.reads++
	b.change()
	return custody.WalletAccountsRPCResult{Cluster: b.wallet.RPC.Cluster, Lamports: []uint64{uint64(b.reads)}}, nil
}

func TestSummaryConcurrentWalletChange(t *testing.T) {
	for _, mode := range []string{"replace", "churn", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := Service{Fixture: func() bool { return false }, Tokens: func() (*soltokens.Engine, error) { return nil, nil }}
			b := &changingSummary{}
			b.wallet.ID, b.wallet.PublicKey = "old", "old-pk"
			b.wallet.RPC.Configured, b.wallet.RPC.Cluster = true, "devnet"
			b.change = func() {
				if b.reads == 1 || mode == "churn" {
					s.Invalidate(b.wallet.ID)
					b.wallet.ID, b.wallet.PublicKey = "new", "new-pk"
				}
				if mode == "cancel" {
					cancel()
				}
			}
			got, calls, err := s.Summary(ctx, b, false)
			if calls != b.reads {
				t.Fatal("lost batch accounting")
			}
			switch mode {
			case "replace":
				if err != nil || calls != 2 || len(got) != 1 || got["new"].Lamports != 2 || got["new"].PublicKey != "new-pk" {
					t.Fatal("expected only fresh wallet", calls, err)
				}
			case "churn":
				if !errors.Is(err, custody.ErrPolicyConflict) || got != nil || calls != 2 {
					t.Fatal("unbounded or stale result", calls, err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) || got != nil || calls != 1 {
					t.Fatal("cancelled refresh", calls, err)
				}
			}
		})
	}
}

func TestSummaryRefreshAfterFullBalance(t *testing.T) {
	w := custody.WalletPublic{ID: "wallet", PublicKey: "key"}
	w.RPC.Configured, w.RPC.Cluster = true, "devnet"
	b := balancesStub{wallet: w}
	s := Service{Fixture: func() bool { return false }, Tokens: func() (*soltokens.Engine, error) { return nil, nil }}
	full := custody.BalanceResult{WalletID: w.ID, PublicKey: w.PublicKey, Cluster: w.RPC.Cluster, Lamports: 1, Tokens: []custody.TokenBalance{{Mint: "kept", ValueUSD: 9}}}
	s.balances.save(0, w, full, false)
	expiry := s.balances.data[cacheKey{w.ID, false}].expires
	for _, force := range []bool{true, false} {
		rows, n, err := s.Summary(t.Context(), b, force)
		row := rows[w.ID]
		if err != nil || row.Lamports != 100 || len(row.Tokens) != 1 || row.TotalUSD != 9 || force != (n == 1) {
			t.Fatal("stale summary after refresh", force, row, n, err)
		}
	}
	if !expiry.Equal(s.balances.data[cacheKey{w.ID, false}].expires) || !expiry.Equal(s.balances.data[cacheKey{w.ID, true}].expires) {
		t.Fatal("refresh extended token lifetime")
	}
	full.Lamports = 200
	s.balances.save(0, w, full, false)
	rows, n, err := s.Summary(t.Context(), b, false)
	if err != nil || n != 0 || rows[w.ID].Lamports != 200 {
		t.Fatal("new full balance shadowed")
	}
}
