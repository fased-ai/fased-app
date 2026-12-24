package portfolio

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestPortfolioPriceCoverage(t *testing.T) {
	now := time.Unix(1700000000, 0)
	r := SolanaSwapMarkersResponse{NetPosition: 2, CostBasisUSD: 30}
	r.mark(soltokens.TokenPrice{USDPrice: 40, UpdatedAt: now.Unix() - 300}, now)
	if r.PriceState != "current" || r.CurrentValueUSD != 80 || r.UnrealizedPnLUSD != 20 {
		t.Fatal(r)
	}
	for _, q := range []soltokens.TokenPrice{{USDPrice: 40, UpdatedAt: now.Unix() - 301}, {USDPrice: 40, UpdatedAt: now.Unix() + 1}, {USDPrice: 40}, {USDPrice: math.NaN(), UpdatedAt: now.Unix()}} {
		r.mark(q, now)
		if r.PriceState == "current" || r.PriceState == "" || r.CurrentValueUSD != 0 || r.UnrealizedPnLUSD != 0 {
			t.Fatal(r)
		}
	}
}

type walletHistory struct {
	custody.Backend
	rows []custody.OnchainTxRecord
}

func (w walletHistory) GetWallet(context.Context, string) (custody.WalletPublic, error) {
	a := custody.WalletPublic{ID: "w"}
	a.RPC.Cluster = "devnet"
	return a, nil
}
func (w walletHistory) ListLedgerEntries(context.Context, string, int, int64, string) ([]custody.LedgerEntry, error) {
	return nil, nil
}
func (w walletHistory) ListCachedWalletHistory(context.Context, string, int) ([]custody.OnchainTxRecord, error) {
	return w.rows, nil
}
func TestPortfolioFeeOnlyAndMissingHistory(t *testing.T) {
	tx := custody.OnchainTxRecord{Status: "failed", Cluster: "devnet", Signature: "fee", FeeLamports: 5000, OwnerPaidFee: true, BlockTime: 1700000000, OpeningSOL: "2", ClosingSOL: "1.999995", SOLDeltaLamports: -5000}
	w := walletHistory{rows: []custody.OnchainTxRecord{tx, tx}}
	src := Source{Custody: func() (custody.Backend, error) { return w, nil }, Tokens: func() (*soltokens.Engine, error) { return nil, nil }, Now: time.Now}
	r, e := src.BuildWalletSolanaPnL(t.Context(), "w")
	if e != nil || len(r.Accounting) != 1 || !r.Accounting[0].Reconciled || !r.Partial || r.ByMint[onchain.SOL].NetPosition != 1.999995 {
		t.Errorf("fee-only inventory: %+v err=%v", r, e)
	}
	tx.ClosingSOL = "1"
	w.rows = []custody.OnchainTxRecord{tx}
	r, e = src.BuildWalletSolanaPnL(t.Context(), "w")
	if e != nil || !r.Partial || r.Accounting[0].Reconciled {
		t.Error("conflicting balance proof reported as complete")
	}
	src.Custody = func() (custody.Backend, error) { return nil, context.Canceled }
	if r, e = src.BuildWalletSolanaPnL(t.Context(), "w"); e == nil && !r.Partial {
		t.Error("offline history reported as empty portfolio")
	}
}

func TestPortfolioRejectsMismatchedMint(t *testing.T) {
	now := time.Unix(1700000000, 0)
	r := SolanaSwapMarkersResponse{Mint: onchain.SOL, NetPosition: 1, CostBasisUSD: 10}
	r.mark(soltokens.TokenPrice{Mint: onchain.USDC, USDPrice: 1, UpdatedAt: now.Unix()}, now)
	if r.PriceState == "current" || r.UnrealizedPnLUSD != 0 {
		t.Fatal("quoted another asset")
	}
}

type scopedBalances struct{ network string }

func (b *scopedBalances) AgentPortfolio(_ context.Context, n string, _ bool, _ func(string) string) ([]map[string]any, int, error) {
	b.network = n
	return nil, 0, nil
}
func TestPortfolioSummaryScopes(t *testing.T) {
	s := Source{Now: time.Now, Tokens: func() (*soltokens.Engine, error) { t.Fatal("unexpected live price lookup"); return nil, nil }}
	b := new(scopedBalances)
	for _, network := range []string{"", "devnet", "testnet"} {
		result, err := s.Summary(t.Context(), network, b, network != "", func(string) string { return "" })
		if network == "" {
			network = "mainnet-beta"
		}
		if err != nil || b.network != network || result["networkFilter"] != network || result["signingEnabled"] != false || len(result["usdPrices"].(map[string]float64)) != 0 {
			t.Fatal(result, err)
		}
	}
	if _, err := s.Summary(t.Context(), "all", b, true, nil); err == nil {
		t.Error("accepted mixed scope")
	}
}

func TestPortfolioDevnetDoesNotRequestLivePrices(t *testing.T) {
	w := walletHistory{rows: []custody.OnchainTxRecord{{Signature: "x", Status: "confirmed", Cluster: "devnet", BlockTime: 1700000000, Direction: "in", SOLDeltaLamports: 1e9}}}
	s := Source{Now: time.Now, Custody: func() (custody.Backend, error) { return w, nil }, Tokens: func() (*soltokens.Engine, error) { t.Error("live source accessed for devnet"); return nil, nil }, Watch: func() ([]walletsvc.WatchedWallet, error) { return nil, nil }}
	h, err := s.BuildWalletSolanaPnL(t.Context(), "w")
	if err != nil || h.ByMint[onchain.SOL].NetPosition != 1 || !h.Partial {
		t.Fatal("missing inventory", err)
	}
	if _, err = s.SwapMarkers(t.Context(), "w", onchain.SOL, 5); err != nil {
		t.Fatal(err)
	}
}

func (walletHistory) ListWallets(context.Context) ([]custody.WalletPublic, error) {
	return nil, context.Canceled
}

func TestPortfolioUnavailableIsNotEmpty(t *testing.T) {
	s := Source{Now: time.Now}
	for _, backend := range []func() (custody.Backend, error){
		func() (custody.Backend, error) { return nil, context.Canceled },
		func() (custody.Backend, error) { return walletHistory{}, nil },
		func() (custody.Backend, error) { return nil, nil },
	} {
		funds := walletsvc.Service{Backend: backend}
		if v, err := s.Summary(t.Context(), "devnet", &funds, false, nil); err == nil || v != nil {
			t.Error("portfolio reported success", v)
		}
		if v, err := funds.AgentBalance(t.Context(), "", false, nil); err == nil || v != nil {
			t.Error("balance reported success", v)
		}
	}
}

func TestWatchMarkersRequireExactMint(t *testing.T) {
	other := onchain.USDC[:len(onchain.USDC)-1] + "V"
	s := Source{Watch: func() ([]walletsvc.WatchedWallet, error) {
		return []walletsvc.WatchedWallet{
			{Chain: "solana", Address: other, LastCheckedAt: 1},
			{Chain: "solana", LastEventSummary: "buy " + other, LastCheckedAt: 2},
			{Chain: "solana", LastEventSummary: "buy " + onchain.USDC + "1", LastCheckedAt: 3},
			{Chain: "solana", LastEventSummary: "buy (" + onchain.USDC + ")", LastCheckedAt: 4},
		}, nil
	}}
	r, err := s.SwapMarkers(t.Context(), "", onchain.USDC, 10)
	if err != nil || r.Count != 1 || r.Markers[0].Time != 4 {
		t.Fatal("foreign watch markers", r.Count, err)
	}
}

type portfolioList struct{ custody.Backend }

func (portfolioList) ListWallets(context.Context) ([]custody.WalletPublic, error) {
	list := make([]custody.WalletPublic, 12)
	for i := range list {
		list[i].ID = string(rune('a' + i))
		list[i].RPC.Cluster = "devnet"
	}
	list[10].RPC.Cluster = "testnet"
	return list, nil
}
func TestPortfolioBoundedViewReportsCoverage(t *testing.T) {
	s := Source{Now: time.Now}
	f := walletsvc.Service{Backend: func() (custody.Backend, error) { return portfolioList{}, nil }, Live: func() bool { return false }}
	v, err := s.Summary(t.Context(), "devnet", &f, false, nil)
	if err != nil || v["walletCount"] != 11 || v["partial"] != true || len(v["wallets"].([]map[string]any)) != 10 {
		t.Fatal("wallet count or coverage", v["walletCount"], v["partial"], err)
	}
}

func TestPortfolioReadRecovery(t *testing.T) {
	s := Source{Now: time.Now}
	var backend custody.Backend = walletHistory{}
	f := walletsvc.Service{Backend: func() (custody.Backend, error) { return backend, nil }, Live: func() bool { return false }}
	if _, err := s.Summary(t.Context(), "testnet", &f, false, nil); err != context.Canceled {
		t.Fatal(err)
	}
	backend = portfolioList{}
	for network, count := range map[string]int{"mainnet-beta": 0, "testnet": 1} {
		v, err := s.Summary(t.Context(), network, &f, false, nil)
		if err != nil || v["walletCount"] != count || v["partial"] != false {
			t.Fatal(v, err)
		}
	}
}

type summaryRows []map[string]any

func (r summaryRows) AgentPortfolio(context.Context, string, bool, func(string) string) ([]map[string]any, int, error) {
	return r, len(r), nil
}
func TestPortfolioSummaryCoverageAndIdentity(t *testing.T) {
	s := Source{Now: time.Now, Tokens: func() (*soltokens.Engine, error) { return nil, context.Canceled }}
	rows := summaryRows{{"network": "mainnet-beta", "tokens": []map[string]any{{"mint": "unlisted"}}}}
	v, err := s.Summary(t.Context(), "mainnet-beta", rows, true, func(string) string { return "" })
	if err != nil || v["partial"] != true || v["priceMarks"].(map[string]Mark)["unlisted"].PriceState != "missing" {
		t.Error("uncovered position reported as complete", v, err)
	}
	rows[0]["network"] = "devnet"
	if v, err = s.Summary(t.Context(), "mainnet-beta", rows, false, func(string) string { return "" }); err == nil || v != nil {
		t.Error("mixed scope accepted")
	}
}
func TestPortfolioConflictingEvidence(t *testing.T) {
	tx := custody.OnchainTxRecord{Status: "confirmed", Cluster: "devnet", Signature: "same", Direction: "in", BlockTime: 1700000000, SOLDeltaLamports: 1}
	other := tx
	other.SOLDeltaLamports++
	w := walletHistory{rows: []custody.OnchainTxRecord{tx, other}}
	s := Source{Now: time.Now, Custody: func() (custody.Backend, error) { return w, nil }, Watch: func() ([]walletsvc.WatchedWallet, error) { return nil, nil }}
	if v, err := s.BuildWalletSolanaPnL(t.Context(), "w"); err == nil && !v.Partial {
		t.Error("conflicting receipt looks like empty history")
	}
	if _, err := s.SwapMarkers(t.Context(), "w", onchain.SOL, 10); err == nil {
		t.Error("markers hid conflicting history")
	}
}

func TestPortfolioInvalidDeltaAndSlotOrder(t *testing.T) {
	buy := custody.OnchainTxRecord{Status: "confirmed", Cluster: "devnet", Signature: "z-buy", Direction: "swap", BlockTime: 1700000000, Slot: 700, TokenDeltas: []custody.OnchainTokenDelta{
		{Mint: onchain.SOL, DeltaHuman: "2", Opening: "0", Closing: "2"}, {Mint: onchain.USDC, DeltaHuman: "-10", Opening: "10", Closing: "0"},
	}}
	sell := buy
	sell.Signature, sell.Slot = "a-sell", 701
	sell.TokenDeltas = []custody.OnchainTokenDelta{{Mint: onchain.SOL, DeltaHuman: "-1", Opening: "2", Closing: "1"}, {Mint: onchain.USDC, DeltaHuman: "7", Opening: "0", Closing: "7"}}
	w := walletHistory{}
	s := Source{Now: time.Now, Custody: func() (custody.Backend, error) { return w, nil }, Tokens: func() (*soltokens.Engine, error) { return nil, nil }, Watch: func() ([]walletsvc.WatchedWallet, error) { return nil, nil }}
	older := sell
	older.Slot = 0
	for _, rows := range [][]custody.OnchainTxRecord{{sell, buy, sell}, {buy, sell, buy}, {older, buy, sell}, {sell, buy, older}} {
		w.rows = rows
		p, err := s.BuildWalletSolanaPnL(t.Context(), "w")
		v := p.ByMint[onchain.SOL]
		if err != nil || v.NetPosition != 1 || v.CostBasisUSD != 5 || v.RealizedPnLUSD != 2 {
			t.Errorf("same-second position %+v, err=%v", v, err)
		}
		if m, err := s.SwapMarkers(t.Context(), "w", onchain.SOL, 10); err != nil || len(m.Markers) != 2 || m.Markers[0].TxSignature != buy.Signature {
			t.Errorf("slot order lost: %+v %v", m.Markers, err)
		}
	}
	older.Slot = sell.Slot + 1
	w.rows = []custody.OnchainTxRecord{sell, older}
	if _, err := s.BuildWalletSolanaPnL(t.Context(), "w"); err == nil {
		t.Error("accepted conflicting slots for the same receipt")
	}
	sell.TokenDeltas[0].DeltaHuman = "bad"
	w.rows = []custody.OnchainTxRecord{buy, sell}
	if _, err := s.BuildWalletSolanaPnL(t.Context(), "w"); err == nil {
		t.Error("malformed sale omitted from PnL")
	}
	if _, err := s.SwapMarkers(t.Context(), "w", onchain.SOL, 10); err == nil {
		t.Error("malformed sale omitted from markers")
	}
}

func TestPortfolioDuplicateTransfer(t *testing.T) {
	d := custody.OnchainTokenDelta{Mint: "asset", DeltaHuman: "2", Opening: "0", Closing: "2"}
	tx := custody.OnchainTxRecord{Status: "confirmed", Cluster: "devnet", Direction: "in", Signature: "fund", BlockTime: 1700000000, TokenDeltas: []custody.OnchainTokenDelta{d, d}}
	w := walletHistory{rows: []custody.OnchainTxRecord{tx}}
	s := Source{Now: time.Now, Custody: func() (custody.Backend, error) { return w, nil }}
	if r, err := s.BuildWalletSolanaPnL(t.Context(), "w"); err == nil {
		t.Errorf("duplicate per-mint delta admitted: %+v", r.Accounting)
	}
	tx.TokenDeltas = tx.TokenDeltas[:1]
	w.rows = []custody.OnchainTxRecord{tx, tx}
	r, err := s.BuildWalletSolanaPnL(t.Context(), "w")
	if err != nil || len(r.Accounting) != 1 || r.Accounting[0].TransferIn != "2" || r.ByMint["asset"].NetPosition != 2 {
		t.Fatal("retry", r, err)
	}
}
func TestPortfolioMissingClosedBasis(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "close", Status: "confirmed", Cluster: "devnet", Direction: "swap", BlockTime: 1700000000, TokenDeltas: []custody.OnchainTokenDelta{{Mint: "asset", DeltaHuman: "-1", Opening: "1", Closing: "0"}, {Mint: onchain.USDC, DeltaHuman: "2", Opening: "0", Closing: "2"}}}
	tx2 := custody.OnchainTxRecord{Signature: "spend", Status: "confirmed", Cluster: "devnet", Direction: "out", BlockTime: 1700000001, TokenDeltas: []custody.OnchainTokenDelta{{Mint: onchain.USDC, DeltaHuman: "-2", Opening: "2", Closing: "0"}}}
	s := Source{Now: time.Now, Custody: func() (custody.Backend, error) { return walletHistory{rows: []custody.OnchainTxRecord{tx, tx2}}, nil }}
	if p, err := s.BuildWalletSolanaPnL(t.Context(), "w"); err != nil || !p.Partial || p.RealizedPnLUSD != 0 {
		t.Errorf("missing opening cost hidden after close: %+v %v", p, err)
	}
}

func TestPortfolioWorkspaceCoverage(t *testing.T) {
	s := Source{Now: time.Now, ActiveTasks: func(context.Context) (int, error) { return 3, nil }, PendingApprovals: func(context.Context) (int, error) { return 0, context.DeadlineExceeded }}
	v, err := s.Summary(t.Context(), "devnet", summaryRows{}, false, nil)
	if err != nil || v["activeTasks"] != 3 || v["pendingApprovals"] != nil || v["partial"] != true || v["signingEnabled"] != false {
		t.Fatal("unavailable approvals reported as zero", v, err)
	}
}

func TestPortfolioReorderedReceipt(t *testing.T) {
	a := custody.OnchainTokenDelta{Mint: "a", DeltaHuman: "2", Opening: "0", Closing: "2"}
	b := custody.OnchainTokenDelta{Mint: "b", DeltaHuman: "3", Opening: "0", Closing: "3"}
	tx := custody.OnchainTxRecord{Signature: "receipt", Status: "confirmed", Cluster: "devnet", Direction: "in", BlockTime: 1700000000, TokenDeltas: []custody.OnchainTokenDelta{a, b}}
	retry := tx
	retry.TokenDeltas = []custody.OnchainTokenDelta{b, a}
	src := Source{Now: time.Now, Custody: func() (custody.Backend, error) { return walletHistory{rows: []custody.OnchainTxRecord{tx, retry}}, nil }}
	got, err := src.BuildWalletSolanaPnL(t.Context(), "w")
	if err != nil || len(got.Accounting) != 2 || got.ByMint["a"].NetPosition != 2 || got.ByMint["b"].NetPosition != 3 {
		t.Errorf("reordered receipt: %+v %v", got, err)
	}
	retry.TokenDeltas[0].Closing = "4"
	if _, err = src.BuildWalletSolanaPnL(t.Context(), "w"); err == nil {
		t.Error("conflicting balance proof accepted")
	}
}
