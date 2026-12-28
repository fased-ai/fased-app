package accounting

import (
	"context"
	"errors"
	"maps"
	"math/big"
	"slices"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
)

// ReadWallet uses a single bounded cache window for Journal and portfolio.
// Callers receive no signer, execution or reconciliation capability.
func ReadWallet(ctx context.Context, src interface {
	ListLedgerEntries(context.Context, string, int, int64, string) ([]custody.LedgerEntry, error)
	ListCachedWalletHistory(context.Context, string, int) ([]custody.OnchainTxRecord, error)
}, w custody.WalletPublic) (WalletWindow, []custody.LedgerEntry, error) {
	if w.ID == "" || w.RPC.Cluster == "" {
		return WalletWindow{}, nil, errors.New("wallet history requires an account and network")
	}
	ledger, err := src.ListLedgerEntries(ctx, w.ID, 500, 0, "")
	if err != nil {
		return WalletWindow{}, nil, err
	}
	history, err := src.ListCachedWalletHistory(ctx, w.ID, 500)
	if err != nil {
		return WalletWindow{}, nil, err
	}
	window, err := NewWalletWindow(w.ID, w.RPC.Cluster, ledger, history)
	if err != nil {
		return WalletWindow{}, nil, err
	}
	for _, row := range window.rows {
		if row.AtMS <= 0 {
			return WalletWindow{}, nil, errors.New("wallet receipt lacks timestamp")
		}
	}
	return window, ledger, nil
}

// WalletEffects uses signed balance differences from one scoped cache read.
// A signer quote is never a measured output. The chain fee is already in
// the system-account delta, so separate it only with payer evidence.
func WalletEffects(wallet, cluster string, ledger []custody.LedgerEntry, cache []custody.OnchainTxRecord) []trade.Effect {
	window, _ := NewWalletWindow(wallet, cluster, ledger, cache)
	return window.rows
}

// validateDeltas enforces the receipt contract. Custody aggregates all token
// accounts for a mint before reporting an owner balance change.
func validateDeltas(deltas []custody.OnchainTokenDelta) error {
	seen := make(map[string]bool, len(deltas))
	for _, d := range deltas {
		if d.Mint == "" || seen[d.Mint] {
			return errors.New("missing or repeated mint in wallet receipt")
		}
		if _, ok := trade.Decimal(strings.TrimSpace(d.DeltaHuman)); !ok {
			return errors.New("invalid wallet token delta")
		}
		seen[d.Mint] = true
	}
	return nil
}

// NewWalletWindow validates and deduplicates receipts for a single wallet.
// Callers that already paged a report can use the same postings as ReadWallet.
func NewWalletWindow(wallet, cluster string, ledger []custody.LedgerEntry, cache []custody.OnchainTxRecord) (WalletWindow, error) {
	if wallet == "" {
		return WalletWindow{}, nil
	}
	entries := map[string]custody.LedgerEntry{}
	for _, e := range ledger {
		if e.WalletID != wallet || cluster != "" && e.Cluster != "" && e.Cluster != cluster || e.TxSignature == "" || e.State != custody.LedgerConfirmed || !strings.Contains(strings.ToLower(e.Operation), "swap") {
			continue
		}
		entries[e.TxSignature] = e
	}

	var out []trade.Effect
	for _, tx := range cache {
		sig := strings.TrimSpace(tx.Signature)
		failed := tx.Status == "failed"
		if sig == "" || !failed && (tx.Status != "confirmed" || tx.Error != "") || failed && (!tx.OwnerPaidFee || tx.FeeLamports == 0) {
			continue
		}
		e, owned := entries[sig]
		kind := ""
		if failed {
			kind = "fee"
		} else if !owned && tx.Direction != "swap" {
			switch tx.Direction {
			case "in", "out":
				kind = "transfer"
			case "self", "contract":
				kind = "other"
			default:
				continue
			}
		}

		network := tx.Cluster
		if network == "" {
			network = e.Cluster
		}
		// A wallet may have switched networks since an unscoped row was cached.
		if network == "" || cluster != "" && network != cluster || e.Cluster != "" && network != e.Cluster {
			continue
		}

		at := tx.BlockTime
		if at == 0 {
			at = e.CreatedAt
		}
		if at < 1e12 {
			at *= 1000
		}
		acct := "wallet:" + wallet
		effect := trade.Effect{Kind: kind, ID: sig, Ref: trade.VenueOrderRef{Venue: "solana", Network: network, AccountID: acct, OrderID: sig}, AtMS: at, Slot: tx.Slot}
		add := func(asset, delta, other string) bool { return post(&effect, asset, delta, other, acct) }
		if tx.OpeningSOL != "" && tx.ClosingSOL != "" {
			effect.Balances = append(effect.Balances, trade.BalanceProof{Asset: onchain.SOL, Opening: tx.OpeningSOL, Closing: tx.ClosingSOL})
		}
		// Opposite legs share the same clearing account across scoped wallet reads.
		other := "chain"
		if kind == "transfer" {
			other = "transfer:" + network + ":" + sig
		}
		if failed {
			tx.TokenDeltas = nil
		}
		if err := validateDeltas(tx.TokenDeltas); err != nil {
			return WalletWindow{}, err
		}
		for _, d := range tx.TokenDeltas {
			if d.Opening != "" && d.Closing != "" {
				effect.Balances = append(effect.Balances, trade.BalanceProof{Asset: d.Mint, Opening: d.Opening, Closing: d.Closing})
			}
			if !add(d.Mint, d.DeltaHuman, other) {
				return WalletWindow{}, errors.New("invalid wallet token delta")
			}
		}
		sol := big.NewInt(tx.SOLDeltaLamports)
		if tx.OwnerPaidFee && tx.FeeLamports > 0 {
			sol.Add(sol, new(big.Int).SetUint64(tx.FeeLamports))
			add(onchain.SOL, "-"+custody.FormatRawAmount(tx.FeeLamports, 9), "fee")
		}
		if !failed && sol.Sign() != 0 {
			sign := ""
			if sol.Sign() < 0 {
				sign = "-"
			}
			if !sol.Abs(sol).IsUint64() {
				return WalletWindow{}, errors.New("wallet SOL delta exceeds range")
			}
			add(onchain.SOL, sign+custody.FormatRawAmount(sol.Uint64(), 9), other)
		}
		if len(effect.Postings) == 0 {
			continue
		}
		// RPCs may enumerate the same balances in different orders on retry.
		sort.Slice(effect.Balances, func(i, j int) bool { return effect.Balances[i].Asset < effect.Balances[j].Asset })
		sort.Slice(effect.Postings, func(i, j int) bool { return effect.Postings[i].Asset < effect.Postings[j].Asset })
		out = append(out, effect)
	}
	return orderedWindow(out)
}

// Post records a debit to the owner. Negative amounts reverse the direction.
func Post(e *trade.Effect, asset, units, other string) { post(e, asset, units, e.Ref.AccountID, other) }

func post(e *trade.Effect, asset, units, from, to string) bool {
	units = strings.TrimSpace(units)
	amount, ok := trade.Decimal(units)
	if !ok || asset == "" {
		return false
	}
	if amount.Sign() == 0 {
		return true
	}
	if amount.Sign() < 0 {
		from, to = to, from
	}
	e.Postings = append(e.Postings, trade.Posting{Asset: asset, Units: strings.TrimLeft(units, "+-"), From: from, To: to})
	return true
}

// WalletMovement contains display values derived from exact postings.
type WalletMovement struct {
	Wallet, Network, Signature, Side         string
	AtMS                                     int64
	Quantity, ValueUSD, CostUSD, RealizedUSD float64
	OpenedMS                                 int64
	BasisKnown                               bool
}

type WalletPosition struct {
	MissingBasis                                                      bool
	Inventory                                                         []WalletMovement
	Movements                                                         []WalletMovement
	TotalBought, TotalSold, NetPosition, CostBasisUSD, RealizedPnLUSD float64
}

// CombineWallets reuses a single verified history. Cross-wallet reads
// must reconcile fill identities and order before computing cost basis.
func CombineWallets(windows []WalletWindow) (WalletWindow, error) {
	if len(windows) == 1 {
		return windows[0], nil
	}
	var rows []trade.Effect
	for _, w := range windows {
		rows = append(rows, w.rows...)
	}
	return orderedWindow(rows)
}

// WalletBasis calculates average cost within one wallet and network first.
// An unpriced acquisition leaves the open position unpriced until exhausted.
func WalletBasis(canonMint, wallet string, effects []trade.Effect) WalletPosition {
	window, _ := orderedWindow(effects)
	return window.Basis(canonMint, wallet)
}

func (w WalletWindow) Basis(canonMint, wallet string) WalletPosition {
	var out WalletPosition
	type pool struct {
		qty, cost big.Rat
		unknown   bool
		openedMS  int64
	}
	var network string
	pools := map[string]*pool{}
	var realized, bought, sold big.Rat
	for _, e := range w.rows {
		if e.Ref.Venue != "solana" || e.Ref.Network == "" || wallet != "" && !strings.EqualFold(wallet, "all") && e.Ref.AccountID != "wallet:"+wallet {
			continue
		}
		if network != "" && network != e.Ref.Network {
			return WalletPosition{}
		}
		network = e.Ref.Network
		id := strings.TrimPrefix(e.Ref.AccountID, "wallet:")
		p := pools[id]
		if p == nil {
			p = &pool{}
			pools[id] = p
		}
		m := WalletMovement{Wallet: id, Network: network, Signature: e.ID, AtMS: e.AtMS}
		for _, proof := range e.Balances {
			if proof.Asset != canonMint {
				continue
			}
			if open, ok := trade.Decimal(proof.Opening); ok && open.Sign() >= 0 && open.Cmp(&p.qty) != 0 {
				*p = pool{unknown: open.Sign() > 0}
				p.qty.Set(open)
				m.Side = "opening"
				m.Quantity, _ = open.Float64()
				out.Inventory = append(out.Inventory, m)
			}
		}
		var qty, stable, fee big.Rat
		other := false
		for _, leg := range e.Postings {
			v, ok := trade.Decimal(leg.Units)
			if !ok || v.Sign() <= 0 || (leg.From == e.Ref.AccountID) == (leg.To == e.Ref.AccountID) {
				return WalletPosition{}
			}
			if leg.To == "fee" {
				if leg.Asset == canonMint {
					fee.Add(&fee, v)
				}
				continue
			}
			if leg.From == e.Ref.AccountID {
				v.Neg(v)
			}
			switch leg.Asset {
			case canonMint:
				qty.Add(&qty, v)
			case onchain.USDC, onchain.USDT:
				stable.Add(&stable, v)
			default:
				other = true
			}
		}
		// Retain exact units and proportional cost until the presentation boundary.
		consume := func(n *big.Rat) *big.Rat {
			if p.qty.Sign() == 0 {
				return nil
			}
			if n.Cmp(&p.qty) > 0 {
				*p = pool{}
				return nil
			}
			cost := new(big.Rat).Mul(&p.cost, n)
			cost.Quo(cost, &p.qty)
			known := !p.unknown
			p.cost.Sub(&p.cost, cost)
			p.qty.Sub(&p.qty, n)
			if p.qty.Sign() == 0 {
				*p = pool{}
			}
			if !known {
				return nil
			}
			return cost
		}
		if qty.Sign() != 0 {
			swap := e.Kind == "" || e.Kind == "swap"
			priced := swap && !other && qty.Sign()*stable.Sign() < 0
			units := new(big.Rat).Abs(&qty)
			m.Quantity, _ = units.Float64()
			if priced {
				stable.Abs(&stable)
				m.ValueUSD, _ = stable.Float64()
			}
			if qty.Sign() > 0 {
				m.Side = "in"
				if swap {
					m.Side = "buy"
					bought.Add(&bought, units)
				}
				if p.qty.Sign() == 0 {
					p.openedMS = e.AtMS
				}
				p.qty.Add(&p.qty, units)
				if priced {
					p.cost.Add(&p.cost, &stable)
				} else {
					p.unknown = true
				}
			} else {
				m.Side = "out"
				if swap {
					m.Side = "sell"
					sold.Add(&sold, units)
				}
				opened := p.openedMS
				if cost := consume(units); priced && cost != nil {
					m.OpenedMS = opened
					m.BasisKnown = true
					m.CostUSD, _ = cost.Float64()
					profit := stable.Sub(&stable, cost)
					m.RealizedUSD, _ = profit.Float64()
					realized.Add(&realized, profit)
				} else if swap && canonMint != onchain.USDC && canonMint != onchain.USDT {
					out.MissingBasis = true
				}
			}
			out.Inventory = append(out.Inventory, m)
			if swap {
				out.Movements = append(out.Movements, m)
			}
		}
		if fee.Sign() > 0 {
			amount, _ := fee.Float64()
			out.Inventory = append(out.Inventory, WalletMovement{Wallet: id, Network: network, Signature: e.ID, AtMS: e.AtMS, Side: "fee", Quantity: amount})
			consume(&fee)
		}
	}
	var cost, qty big.Rat
	incomplete := false
	for _, p := range pools {
		qty.Add(&qty, &p.qty)
		cost.Add(&cost, &p.cost)
		incomplete = incomplete || p.unknown
	}
	out.NetPosition, _ = qty.Float64()
	out.TotalBought, _ = bought.Float64()
	out.TotalSold, _ = sold.Float64()
	out.RealizedPnLUSD, _ = realized.Float64()
	if qty.Sign() > 0 && !incomplete {
		out.CostBasisUSD, _ = cost.Quo(&cost, &qty).Float64()
	}
	return out
}

// Effects returns the ordered evidence for explicit Journal sync or aggregation.
func (w WalletWindow) Effects() []trade.Effect { return w.rows }

// SwapAssets excludes settlement currencies and fee-only legs from Journal closes.
func (w WalletWindow) SwapAssets() []string {
	assets := map[string]bool{}
	for _, e := range w.rows {
		if e.Kind != "" && e.Kind != "swap" {
			continue
		}
		for _, leg := range e.Postings {
			if leg.To != "fee" && leg.Asset != onchain.USDC && leg.Asset != onchain.USDT {
				assets[leg.Asset] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(assets))
}
