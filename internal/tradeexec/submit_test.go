package tradeexec

import (
	"context"
	"errors"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestExecutionBoundaryHyperliquid(t *testing.T) {
	ctx := t.Context()
	i := venuecrypto.HyperliquidOrderIntent{Size: "2"}
	pol := venuecrypto.HyperliquidPolicy{VaultAddress: "vault"}
	calls := 0
	sign := func(ctx context.Context, id string, got venuecrypto.HyperliquidOrderIntent, p venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
		if id != "account" || p.VaultAddress != "vault" || got.Size != "2" {
			t.Fatal("incorrect signer binding")
		}
		return venuecrypto.HyperliquidSignedAction{}, nil
	}
	submit := func(ctx context.Context, got venuecrypto.HyperliquidOrderIntent, signed *venuecrypto.HyperliquidSignedAction, vault string) (hyperliquid.ExchangeSubmissionResult, error) {
		if vault != "vault" || signed == nil || got.Size != "2" {
			t.Fatal("incorrect provider binding")
		}
		calls++
		return hyperliquid.ExchangeSubmissionResult{}, context.DeadlineExceeded
	}
	_, err := DispatchHyperliquid(ctx, "account", i, pol, sign, submit, nil)
	if !errors.Is(err, trade.ErrExecutionUncertain) || calls != 1 {
		t.Fatalf("lost response %d %v", calls, err)
	}
	_, err = DispatchHyperliquid(ctx, "account", i, pol, sign, submit, &LeverageSync{Request: &custody.HyperliquidLeverageSync{}})
	if err == nil || calls != 1 {
		t.Fatal("missing leverage signature allowed")
	}
	res := hyperliquid.ExchangeSubmissionResult{State: "filled", OrderID: 12, FilledSize: "1", AvgPrice: "10"}
	r, err := HyperliquidReceipt(res, "2", 9, nil)
	if err != nil || r.Immediate || r.PartialQty != 1 || r.FilledPrice != 10 {
		t.Fatalf("partial: %+v %v", r, err)
	}
	res.FilledSize = "2"
	r, err = HyperliquidReceipt(res, "2", 9, nil)
	if err != nil || !r.Immediate {
		t.Fatal("full execution lost")
	}
	batch := venuecrypto.HyperliquidBatchOrderIntent{Orders: []venuecrypto.HyperliquidOrderIntent{i, i}}
	_, err = HyperliquidBatchReceipt(batch, hyperliquid.BatchOrderSubmissionResult{Statuses: []hyperliquid.ExchangeSubmissionResult{res, res}}, 9, nil)
	if !errors.Is(err, trade.ErrExecutionUncertain) {
		t.Fatal("duplicate leg ID accepted")
	}
}

type lighterProbe struct {
	LighterSigner
	hashes                []string
	resets, success, sent int
}

func (p *lighterProbe) SendTxBatch(context.Context, []uint8, []string) (lighter.SendTxBatchResult, error) {
	p.sent++
	return lighter.SendTxBatchResult{TxHashes: p.hashes}, nil
}
func (p *lighterProbe) SignLighterOrder(ctx context.Context, id string, i venuecrypto.LighterOrderIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error) {
	return venuecrypto.LighterSignedTx{TxInfoJSON: "fixture"}, nil
}
func (p *lighterProbe) SendTx(context.Context, uint8, string, bool) (lighter.SendTxResult, error) {
	return lighter.SendTxResult{Code: 21104}, errors.New("invalid nonce")
}
func (p *lighterProbe) ResetNonce(int64, uint8)                        { p.resets++ }
func (p *lighterProbe) RecordSubmittedNonce(_ int64, _ uint8, n int64) { p.success = int(n) }

func TestExecutionBoundaryLighter(t *testing.T) {
	probe := &lighterProbe{}
	d := LighterDispatch{Client: probe, Signer: probe, AccountID: "a"}
	i := []venuecrypto.LighterOrderIntent{{Nonce: 10, ClientOrderIndex: 21, OrderType: venuecrypto.LighterOrderTypeMarket}, {Nonce: 11, ClientOrderIndex: 22, OrderType: venuecrypto.LighterOrderTypeStopLoss}}
	r, err := LighterReceipt(i, "tx", false)
	if err != nil || r.Immediate || r.StopOrderID != "22" || r.VenueOrderID != "21" {
		t.Fatalf("bad acknowledgement %+v %v", r, err)
	}
	_, err = d.Order(t.Context(), i[0], venuecrypto.LighterPolicy{})
	if err == nil || errors.Is(err, trade.ErrExecutionUncertain) || probe.resets != 1 {
		t.Fatalf("nonce %v", err)
	}
	for _, hashes := range [][]string{nil, {"one"}, {"one", "one"}, {"one", ""}} {
		probe.hashes = hashes
		if _, err = d.BatchOrder(t.Context(), i, venuecrypto.LighterPolicy{}); !errors.Is(err, trade.ErrExecutionUncertain) || probe.success != 0 {
			t.Fatalf("batch %v %v", hashes, err)
		}
	}
	probe.hashes = []string{"one", "two"}
	if _, err = d.BatchOrder(t.Context(), i, venuecrypto.LighterPolicy{}); err != nil || probe.success != 11 {
		t.Fatalf("valid batch %v", err)
	}
	i[1].Nonce = 13
	if _, err = d.BatchOrder(t.Context(), i, venuecrypto.LighterPolicy{}); err == nil || probe.sent != 5 {
		t.Fatal("sent inconsistent batch")
	}
}

func TestExecutionBoundarySolana(t *testing.T) {
	led := custody.LedgerEntry{ID: "l", ReviewID: "r", WalletID: "w", Cluster: "devnet", Operation: "jupiter.swap", State: custody.LedgerBroadcast, TxSignature: "tx"}
	call := func(context.Context, string, string, string) (custody.LedgerEntry, error) { return led, nil }
	r, err := SubmitSwap(t.Context(), call, "w", "r", "owner", "devnet", trade.SwapBounds{Input: "USDC", Output: "TOKEN", Amount: "100", Minimum: "1.8"})
	if err != nil || r.Immediate || r.TxSignature != "tx" {
		t.Fatalf("broadcast %+v %v", r, err)
	}
	led.State = custody.LedgerConfirmed
	r, err = SubmitSwap(t.Context(), call, "w", "r", "owner", "devnet", trade.SwapBounds{Input: "USDC", Output: "TOKEN", Amount: "100", Minimum: "1.8"})
	if err != nil || r.Immediate || r.FilledPrice != 0 {
		t.Fatalf("signature substituted for measured fill %+v %v", r, err)
	}
	if _, err = SubmitSwap(t.Context(), call, "w", "r", "owner", "mainnet-beta", trade.SwapBounds{Input: "USDC", Output: "TOKEN", Amount: "100", Minimum: "1.8"}); !errors.Is(err, trade.ErrExecutionUncertain) {
		t.Error("wrong cluster accepted")
	}
	if _, err = ExecuteNative(t.Context(), call, "w", "other", "owner"); !errors.Is(err, trade.ErrExecutionUncertain) {
		t.Fatal("wrong review")
	}
	led.Operation = "unrelated.swap"
	if _, err = SubmitSwap(t.Context(), call, "w", "r", "owner", "devnet", *r.Swap); !errors.Is(err, trade.ErrExecutionUncertain) {
		t.Error("foreign operation accepted as Jupiter receipt")
	}

}

func TestExecutionBoundaryPredictionReplay(t *testing.T) {
	dir := t.TempDir()
	orders, err := predictions.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer orders.Close()
	risk, err := trade.NewService(trade.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer risk.Close()
	o := PredictionOrder{fixture: true, WalletID: "w", Address: "0x1111111111111111111111111111111111111111", Record: predictions.OrderRecord{MarketID: "x", NotionalUSD: 10, ExecutionMode: "live", StoryID: "s"}, Intent: venuecrypto.PolymarketOrderIntent{ChainID: 137}, Domain: venuecrypto.EIP712Domain{Name: "fixture", Version: "1", ChainID: big.NewInt(137), VerifyingContract: predictions.MainnetCTFExchange}}
	checks, signs, calls := 0, 0, 0
	check := func(context.Context, bool) error { checks++; return nil }
	sign := func(context.Context, string, custody.EVMSignTypedDataRequest, string) (custody.EVMSignedTypedData, error) {
		signs++
		return custody.EVMSignedTypedData{R: "1", S: "2", V: 27}, nil
	}
	send := func(context.Context, venuecrypto.PolymarketOrderIntent, string, string, *predictions.L2Credentials) (string, error) {
		calls++
		return "venue", nil
	}
	denied := o
	denied.Record.NotionalUSD = 1e12
	if _, err = denied.Execute(t.Context(), risk, check, sign, send, nil, orders); !errors.Is(err, trade.ErrRiskRejected) || signs != 0 || calls != 0 {
		t.Fatalf("signer reached before reservation: signs=%d submissions=%d err=%v", signs, calls, err)
	}
	// Revocation after signing stops submission and releases the unspent hold.
	revoked := 0
	revoke := func(context.Context, bool) error {
		if revoked > 0 {
			return custody.ErrPolicyDenied
		}
		return nil
	}
	revokedSign := func(context.Context, string, custody.EVMSignTypedDataRequest, string) (custody.EVMSignedTypedData, error) {
		revoked++
		return custody.EVMSignedTypedData{}, nil
	}
	if _, err = o.Execute(t.Context(), risk, revoke, revokedSign, send, nil, orders); !errors.Is(err, custody.ErrPolicyDenied) || calls != 0 || revoked != 1 {
		t.Fatalf("post-sign hold: revoked %d sent %d err %v", revoked, calls, err)
	}
	for i := 0; i < 2; i++ {
		rec, err := o.Execute(t.Context(), risk, check, sign, send, nil, orders)
		if err != nil || rec.VenueOrderID != "venue" || calls != 1 || signs != 1 || checks < 2 {
			t.Fatalf("attempt %d calls=%d sign=%d checks=%d err=%v", i, calls, signs, checks, err)
		}
	}
	altered := o
	altered.Record.MarketID = "other"
	if _, e := altered.Execute(t.Context(), risk, check, sign, send, nil, orders); !errors.Is(e, trade.ErrExecutionUncertain) || calls != 1 || signs != 1 {
		t.Fatal("conflicting market reused a saved prediction receipt", e, signs, calls)
	}

}

func TestExecutionBoundaryLighterClose(t *testing.T) {
	i := venuecrypto.LighterOrderIntent{AccountIndex: 141, ClientOrderIndex: 42, MarketIndex: 7, BaseAmount: 1500, SizeDecimals: 3, ReduceOnly: 1, IsAsk: 1}
	orig := trade.LiveExecReceipt{VenueOrderID: "42", TxSignature: "abc"}
	confirmed := lighter.ActiveOrder{OrderIndex: 99, ClientOrderIndex: 42, MarketID: 7, IsAsk: true, ReduceOnly: true, InitialBaseAmount: 1.5, FilledBaseAmount: 1.5, Status: "filled"}
	for _, test := range []string{"full", "partial", "wrongMarket", "wrongID", "duplicate", "wrongSide", "open", "notReduce"} {
		t.Run(test, func(t *testing.T) {
			read := func(_ context.Context, id int64, token string, _ int) ([]lighter.ActiveOrder, error) {
				if id != 141 || token != "scoped" {
					t.Fatal("incorrect history scope")
				}
				o := confirmed
				switch test {
				case "partial":
					o.FilledBaseAmount = 1
				case "wrongMarket":
					o.MarketID++
				case "wrongID":
					o.ClientOrderIndex++
				case "duplicate":
					return []lighter.ActiveOrder{o, o}, nil
				case "wrongSide":
					o.IsAsk = false
				case "open":
					o.Status = "open"
				case "notReduce":
					o.ReduceOnly = false
				}
				return []lighter.ActiveOrder{o}, nil
			}
			r := ConfirmLighter(t.Context(), orig, i, "scoped", read)
			if r.Immediate != (test == "full") || r.Immediate && r.VenueOrderID != "99" {
				t.Fatalf("bad confirmation %+v", r)
			}
		})
	}
}

func TestVenueClientScopeAndLifecycle(t *testing.T) {
	var p, other Clients
	defer other.Close()
	read, err := p.Hyperliquid("mainnet", false, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	live, err := p.Hyperliquid("mainnet", true, false, true, nil)
	if err != nil || live == read {
		t.Fatal("read and live client conflated", err)
	}
	if c, err := p.Hyperliquid("mainnet", true, false, false, nil); err == nil || c != nil {
		t.Fatal("cached execution client outlived grant")
	}
	if c, err := p.Hyperliquid("testnet", true, false, false, live); err == nil || c != nil {
		t.Fatal("network mismatch accepted")
	}
	main, err := p.Lighter("mainnet")
	if err != nil {
		t.Fatal(err)
	}
	test, err := p.Lighter("testnet")
	if err != nil || test == main {
		t.Fatal("network nonce caches shared", err)
	}
	separate, err := other.Lighter("mainnet")
	if err != nil || separate == main {
		t.Fatal("instance nonce caches shared", err)
	}
	p.Close()
	p.Close()
	if c, err := p.Lighter("testnet"); err == nil || c != nil {
		t.Fatal("closed Lighter pool reopened")
	}
	if c, err := p.Hyperliquid("mainnet", false, false, false, nil); err == nil || c != nil {
		t.Fatal("closed Hyperliquid pool reopened")
	}
}

func TestPreparedAccountBoundary(t *testing.T) {
	var first, second Preparations
	now := time.Unix(123, 0)
	entry := LighterL1{SessionHash: "session", AccountID: "one", Kind: "change_pubkey", Network: "testnet"}
	id := first.KeepL1(now, entry)
	for _, tc := range []struct {
		pool                            *Preparations
		session, account, network, kind string
	}{
		{&second, "session", "one", "testnet", "change_pubkey"},
		{&first, "session", "one", "mainnet", "change_pubkey"},
		{&first, "other", "one", "testnet", "change_pubkey"},
		{&first, "session", "two", "testnet", "change_pubkey"},
		{&first, "session", "one", "testnet", "approve_integrator"},
	} {
		if _, err := tc.pool.TakeL1(now, id, tc.session, tc.account, tc.network, tc.kind); err == nil {
			t.Error("foreign preparation consumed")
		}
	}
	take := func(ts time.Time) error {
		_, err := first.TakeL1(ts, id, "session", "one", "testnet", "change_pubkey")
		return err
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- take(now) }()
	}
	if a, b := <-results, <-results; (a == nil) == (b == nil) {
		t.Fatal("expected exactly one consumer")
	}
	id = first.KeepL1(now, entry)
	if take(now.Add(120*time.Second)) == nil {
		t.Fatal("expiry boundary accepted")
	}
	id = first.KeepL1(now, entry)
	first.Clear()
	if take(now) == nil {
		t.Fatal("detached preparation consumed")
	}
}

func TestVenueReviewSingleConsumer(t *testing.T) {
	now := time.Now()
	for _, venue := range []string{"hyperliquid", "lighter"} {
		t.Run(venue, func(t *testing.T) {
			var p Preparations
			prepare := func() OrderReview {
				if venue == "hyperliquid" {
					a := &HyperliquidAction{ID: "h", AccountID: "a", ExpiresAt: now.Add(time.Minute)}
					p.KeepHL(now, a)
					return a.Review()
				}
				a := &LighterAction{ID: "l", AccountID: "a", ExpiresAt: now.Add(time.Minute)}
				p.KeepLighter(now, a)
				return a.Review()
			}
			first := prepare()
			if _, err := p.BindOrder(t.Context(), now.Add(time.Minute), first); err == nil {
				t.Fatal("expiry accepted")
			}
			current := prepare()
			if _, err := p.BindOrder(t.Context(), now, first); err == nil {
				t.Fatal("displaced review consumed")
			}
			errs := make(chan error, 2)
			for range 2 {
				go func() { _, err := p.BindOrder(t.Context(), now, current); errs <- err }()
			}
			if a, b := <-errs, <-errs; (a == nil) == (b == nil) {
				t.Fatalf("expected one consumer, got %v and %v", a, b)
			}
			current = prepare()
			p.Clear()
			if _, err := p.BindOrder(t.Context(), now, current); err == nil {
				t.Fatal("review survived teardown")
			}
		})
	}
}
func TestVenueOperationIsolation(t *testing.T) {
	for _, network := range []string{"", "test", "paper", "unknown"} {
		if _, err := bridgeRequest(network, "15", false); err == nil {
			t.Errorf("deposit accepted %q", network)
		}
		if _, err := signWithdraw(network, "0x1111111111111111111111111111111111111111", "10", 1); err == nil {
			t.Errorf("withdraw accepted %q", network)
		}
	}
	main, err := bridgeRequest("mainnet", "15", false)
	if err != nil {
		t.Fatal(err)
	}
	test, err := bridgeRequest("testnet", "15", false)
	if err != nil || test.ChainID != 421614 || main.ChainID != 42161 || main.To == test.To || main.TokenContract == test.TokenContract {
		t.Fatal("bridge environments mixed", err)
	}
	for _, tc := range []struct {
		state     string
		uncertain bool
	}{{"rejected", false}, {"", true}, {"filled", true}} {
		_, err := HyperliquidReceipt(hyperliquid.ExchangeSubmissionResult{State: tc.state}, "1", 1, nil)
		if err == nil || errors.Is(err, trade.ErrExecutionUncertain) != tc.uncertain {
			t.Fatalf("unexpected receipt classification %s: %v", tc.state, err)
		}
	}
}

func TestFinancialBoundaryJupiterStopAfterReview(t *testing.T) {
	calls := 0
	s := SolanaExecution{VenueServices: &VenueServices{
		Closing: func() bool { return false }, IsGlobalKillActive: func(context.Context) bool { return true },
		CustodyBackend: func() (custody.Backend, error) { calls++; return nil, errors.New("should never open the signer") },
	}}
	_, err := s.ExecutePrepared(t.Context(), JupiterPlan{WalletID: "w", ReviewID: "r", Actor: "owner:jupiter-trigger-v1-create"})
	if calls != 0 || !errors.Is(err, ErrGlobalKillSwitchActive) {
		t.Fatalf("reached signer after stop: calls=%d err=%v", calls, err)
	}
}

func TestPredictionSyncScopeRestart(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	db, err := predictions.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	signer := "0x1111111111111111111111111111111111111111"
	rec := predictions.OrderRecord{ID: "local", WalletID: "one", Network: "polygon", ExecutionMode: "live", Status: "submitted_live", TokenID: "91", Side: "buy", VenueOrderID: "v", SignerAddress: signer, CreatedAt: 1}
	if _, err = db.SaveOrder(ctx, rec); err != nil {
		t.Fatal(err)
	}
	duplicate := rec
	duplicate.ID = "replayed"
	duplicate.Network = "mainnet"
	if _, err := db.SaveOrder(ctx, duplicate); err == nil {
		t.Error("one venue receipt created two live records")
	}
	for _, id := range []string{"other", "paper", "amoy"} {
		r := rec
		r.ID = id
		switch id {
		case "other":
			r.WalletID = "two"
		case "paper":
			r.ExecutionMode = "paper"
			r.Status = "filled_paper"
		case "amoy":
			r.Network = "amoy"
		}
		if _, err = db.SaveOrder(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = predictions.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	client := predictions.NewPolymarketClient(predictions.ClientConfig{FixtureMode: true})
	cred := predictions.L2Credentials{ChainID: 137, Address: signer}
	s := PredictionExecution{VenueServices: &VenueServices{LoadedOrExistingTradeService: func() *trade.Service { return nil }, ProviderFixture: func() bool { return true }}, Runtime: func() (*PredictionRuntime, error) { return &PredictionRuntime{Client: client, Store: db}, nil }, Credentials: func(string, uint64) (*predictions.L2Credentials, error) { return &cred, nil }}
	got, err := s.Sync(ctx, "one", "polygon")
	if err != nil || len(got.Orders) != 1 || got.Orders[0].ID != rec.ID || got.UpdatedCount != 0 {
		t.Errorf("sync scope: %v rows, %v", len(got.Orders), err)
	}
	cred.ChainID = 80002
	if _, err = s.Sync(ctx, "one", "polygon"); err == nil {
		t.Error("wrong network accepted")
	}
	cred.ChainID = 137
	cred.Address = "0x2222222222222222222222222222222222222222"
	if _, err = s.Sync(ctx, "one", "polygon"); err == nil {
		t.Error("wrong signer accepted")
	}
	if got, ok, err := db.GetOrder(ctx, rec.ID); err != nil || !ok || got.Status != "submitted_live" {
		t.Fatal("unknown order changed")
	}
	for _, o := range []predictions.LiveOpenOrder{{ID: "v", Status: "FILLED"}, {ID: "v", Status: "MATCHED", AssetID: "91", Side: "buy", OrigSize: "5", SizeMatched: "1"}, {ID: "v", Status: "FILLED", AssetID: "92", Side: "buy"}} {
		if status, _ := predictionProgress(rec, o); status != "" {
			t.Error("incomplete or mismatched fill accepted", o)
		}
	}
}

func TestVenueInjectedExecutionScope(t *testing.T) {
	var clients Clients
	defer clients.Close()
	read, err := hyperliquid.NewClient("testnet")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ProfileClient(venuecrypto.ExecutionProfileTestnet, read); err == nil {
		t.Error("read client accepted as testnet executor")
	}
	live, err := hyperliquid.NewCustodyMainnetExecutionClient()
	if err != nil {
		t.Fatal(err)
	}
	capped, err := hyperliquid.NewMainnetCappedExecutionClient()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		client       *hyperliquid.Client
		capped, live bool
	}{
		{read, false, false}, {live, false, false}, {live, true, false}, {capped, false, true},
	} {
		if c, e := clients.Hyperliquid(tc.client.Network(), true, tc.capped, tc.live, tc.client); e == nil || c != nil {
			t.Errorf("incompatible override accepted network=%s capped=%v live=%v", tc.client.Network(), tc.capped, tc.live)
		}
	}
	for _, tc := range []struct {
		client       *hyperliquid.Client
		capped, live bool
	}{{live, false, true}, {capped, true, false}} {
		if c, e := clients.Hyperliquid("mainnet", true, tc.capped, tc.live, tc.client); e != nil || c != tc.client {
			t.Fatal("matching client refused", e)
		}
	}
}

func TestFinancialBoundarySignerReview(t *testing.T) {
	var p Preparations
	now := time.Unix(1000, 0)
	ctx := t.Context()
	var builds, calls atomic.Int32
	run := func(wallet string, auth func(string) (context.Context, bool)) (any, bool, error) {
		return p.RunSigner(func() time.Time { return now }, "session", "evm-sign", wallet, "orders", 42, func() (string, func(context.Context) (any, error), any, error) {
			builds.Add(1)
			return wallet, func(context.Context) (any, error) { return calls.Add(1), nil }, nil, nil
		}, auth)
	}
	challenge := func(string) (context.Context, bool) { return nil, false }
	if _, ok, e := run("a", challenge); ok || e != nil {
		t.Fatal(ok, e)
	}
	if _, ok, e := run("b", challenge); ok || e != nil {
		t.Fatal(ok, e)
	}
	ready, release := make(chan bool, 2), make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, _, e := run("a", func(d string) (context.Context, bool) { ready <- d == "a"; <-release; return ctx, true })
			done <- e
		}()
	}
	if !<-ready || !<-ready {
		t.Fatal("wrong review")
	}
	close(release)
	a, b := <-done, <-done
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), errMissingReview) || calls.Load() != 1 || builds.Load() != 2 {
		t.Fatal(a, b, calls.Load(), builds.Load())
	}
	if _, _, e := run("b", func(string) (context.Context, bool) { now = now.Add(110 * time.Second); return ctx, true }); !errors.Is(e, errMissingReview) {
		t.Fatal(e)
	}
	if _, _, e := run("b", func(string) (context.Context, bool) { p.Clear(); return ctx, true }); !errors.Is(e, errMissingReview) || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
}

func TestE3PredictionPartialCancel(t *testing.T) {
	rec := predictions.OrderRecord{VenueOrderID: "venue", TokenID: "91", Side: "buy", Shares: 5, Status: "submitted_live"}
	o := predictions.LiveOpenOrder{ID: rec.VenueOrderID, AssetID: rec.TokenID, Side: rec.Side, OrigSize: "5.00"}
	for _, tc := range []struct{ prior, status, qty, want string }{
		{"", "LIVE", "0", ""}, {"", "LIVE", "1", "submitted_live"}, {"1", "LIVE", "1.00", ""}, {"1", "LIVE", "0.5", ""},
		{"", "CANCELED", "0", "cancelled"}, {"1", "CANCELED", "0", ""}, {"1", "CANCELLED", "1", "partially_filled_cancelled"},
		{"1", "CANCELLED", "", ""}, {"", "FILLED", "", ""}, {"1", "MATCHED", "4", ""}, {"1", "MATCHED", "5", "filled_live"},
		{"", "LIVE", "-1", ""}, {"", "FILLED", "6", ""}, {"", "FILLED", "5.00000001", ""},
	} {
		rec.MatchedShares = tc.prior
		o.Status, o.SizeMatched = tc.status, tc.qty
		status, amount := predictionProgress(rec, o)
		if status != tc.want || status != "" && amount != tc.qty {
			t.Errorf("%+v got %q %q", tc, status, amount)
		}
	}
	o.Status, o.SizeMatched = "MATCHED", "5"
	for _, mutate := range []func(*predictions.LiveOpenOrder){func(r *predictions.LiveOpenOrder) { r.ID = "other" }, func(r *predictions.LiveOpenOrder) { r.AssetID = "other" }, func(r *predictions.LiveOpenOrder) { r.Side = "sell" }, func(r *predictions.LiveOpenOrder) { r.OrigSize = "4"; r.SizeMatched = "4" }} {
		row := o
		mutate(&row)
		if got, _ := predictionProgress(rec, row); got != "" {
			t.Errorf("unrelated observation %+v", row)
		}
	}
}

func TestBlock3LighterInheritedProtection(t *testing.T) {
	m := lighter.MarketMeta{Symbol: "BTC", MarketID: 4096, SizeDecimals: 5, PriceDecimals: 1, MarkPrice: 48200, Status: "active"}
	q := trade.OrderRequest{Venue: "lighter", Symbol: "BTC", Side: "buy", Quantity: .0003, TargetPrice: 49535, StopPrice: 47360, Leverage: 1}
	legs := ProtectionBatch(q, q.Quantity, 48520, "limit", "ioc", "")
	var id int64
	prepare := func() (LighterBatch, error) {
		return legs.PrepareLighter(1798600000000, func(string) (lighter.MarketMeta, bool) { return m, true }, func() int64 { id++; return id }, func(trade.OrderRequest, float64) error { return nil })
	}
	b, e := prepare()
	if e != nil {
		t.Fatal(e)
	}
	if b.GroupType != venuecrypto.LighterGroupingOTOCO || len(b.Group) != 3 || b.Group[0].BaseAmount != 30 || b.Group[1].BaseAmount != 0 || b.Group[2].BaseAmount != 0 {
		t.Errorf("bad sizes %+v", b.Group)
	}
	native := NativeGroupedLegs(venuecrypto.LighterGroupedOrdersIntent{Orders: b.Group, GroupingType: b.GroupType}, m)
	if native[1].BaseAmount != 30 || native[2].BaseAmount != 30 {
		t.Error("review quantity lost")
	}
	legs.Orders[2].Quantity = .0002
	if _, e = prepare(); e == nil {
		t.Error("silently widened stop size")
	}
}
func TestBlock3HLGroupedAck(t *testing.T) {
	intent := venuecrypto.HyperliquidBatchOrderIntent{Grouping: "normalTpsl", Orders: []venuecrypto.HyperliquidOrderIntent{{Asset: "BTC", Size: "0.0003", IsBuy: true}, {Asset: "BTC", Size: "0.0003", ClientOrderID: "stop", ReduceOnly: true, Trigger: &venuecrypto.HyperliquidOrderTrigger{TriggerPrice: "47298", TPSL: "sl", IsMarket: true}}}}
	res := hyperliquid.BatchOrderSubmissionResult{Statuses: []hyperliquid.ExchangeSubmissionResult{{State: "filled", OrderID: 101, FilledSize: "0.0003", AvgPrice: "48275"}, {State: "pending"}}}
	order := hyperliquid.OpenOrder{ClientOrderID: "stop", OrderID: 105, Side: "A", Symbol: "BTC", Size: "0.00030", ReduceOnly: true, IsTrigger: true, TriggerPrice: "47298.0", OrderType: "Stop Market"}
	check := func(rows []hyperliquid.OpenOrder, want bool) {
		t.Helper()
		copyRes := res
		copyRes.Statuses = append([]hyperliquid.ExchangeSubmissionResult(nil), res.Statuses...)
		resolveHLTriggers(intent, copyRes, rows)
		r, err := HyperliquidBatchReceipt(intent, copyRes, 0, nil)
		if want && (err != nil || !r.Immediate || r.StopOrderID != "105" || r.VenueOrderID != "101") || !want && !errors.Is(err, trade.ErrExecutionUncertain) {
			t.Fatalf("receipt %+v %v", r, err)
		}
	}
	check(nil, false)
	check([]hyperliquid.OpenOrder{order}, true)
	for _, change := range []func(*hyperliquid.OpenOrder){func(o *hyperliquid.OpenOrder) { o.ClientOrderID = "other" }, func(o *hyperliquid.OpenOrder) { o.ReduceOnly = false }, func(o *hyperliquid.OpenOrder) { o.TriggerPrice = "2" }, func(o *hyperliquid.OpenOrder) { o.Size = "0.0002" }, func(o *hyperliquid.OpenOrder) { o.Symbol = "ETH" }, func(o *hyperliquid.OpenOrder) { o.Side = "B" }, func(o *hyperliquid.OpenOrder) { o.OrderType = "Take Profit Market" }} {
		bad := order
		change(&bad)
		check([]hyperliquid.OpenOrder{bad}, false)
	}
	check([]hyperliquid.OpenOrder{order, order}, false)
}
