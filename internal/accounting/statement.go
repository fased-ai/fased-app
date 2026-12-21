package accounting

import (
	"errors"
	"math/big"
	"reflect"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/trade"
)

// AssetStatement reconciles the observed transaction window. Token values
// describe the accounts touched, not a snapshot of every account for a mint.
type AssetStatement struct {
	Network     string `json:"network"`
	Wallet      string `json:"wallet"`
	Asset       string `json:"asset"`
	Opening     string `json:"opening,omitempty"`
	Closing     string `json:"closing,omitempty"`
	TransferIn  string `json:"transferIn"`
	TransferOut string `json:"transferOut"`
	Fees        string `json:"fees"`
	Net         string `json:"net"`
	Reconciled  bool   `json:"reconciled"`
}

// WalletWindow orders and checks scoped observations once for every asset view.
type WalletWindow struct{ rows []trade.Effect }

func orderedWindow(effects []trade.Effect) (WalletWindow, error) {
	rows := make([]trade.Effect, 0, len(effects))
	seen := make(map[string]int, len(effects))
	for _, e := range effects {
		if e.ID == "" {
			continue
		}
		key := e.Key()
		if n, ok := seen[key]; ok {
			// An older copy may lack the slot. Two known slots must agree.
			if rows[n].Slot == 0 {
				rows[n].Slot = e.Slot
			} else if e.Slot == 0 {
				e.Slot = rows[n].Slot
			}
			// Two incompatible observations of one fill cannot establish basis.
			if !reflect.DeepEqual(rows[n], e) {
				return WalletWindow{}, errors.New("conflicting wallet receipt evidence")
			}
			continue
		}
		seen[key] = len(rows)
		rows = append(rows, e)
	}

	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].AtMS != rows[j].AtMS {
			return rows[i].AtMS < rows[j].AtMS
		}
		if rows[i].Slot != rows[j].Slot {
			return rows[i].Slot < rows[j].Slot
		}
		return rows[i].ID < rows[j].ID
	})
	return WalletWindow{rows}, nil
}

// Units remain decimal strings throughout the public statement. No opening
// can be derived from a quote, a current price or an absent predecessor.
func WalletStatement(effects []trade.Effect) []AssetStatement {
	window, _ := orderedWindow(effects)
	return window.Statement()
}

func (w WalletWindow) Statement() []AssetStatement {
	type balance struct {
		row                        AssetStatement
		inflow, outflow, fees, net big.Rat
		scale                      int
	}
	type key struct{ wallet, network, asset string }
	balances := map[key]*balance{}
	var keys []key

	for _, e := range w.rows {
		if e.Ref.Venue != "solana" {
			continue
		}

		changes := map[string]*big.Rat{}
		for _, leg := range e.Postings {
			k := key{e.Ref.AccountID, e.Ref.Network, leg.Asset}
			b := balances[k]
			if b == nil {
				b = &balance{row: AssetStatement{Network: k.network, Wallet: k.wallet, Asset: k.asset, Reconciled: true}}
				balances[k] = b
				keys = append(keys, k)
			}
			n, ok := trade.Decimal(leg.Units)
			if !ok || n.Sign() <= 0 || (leg.From == k.wallet) == (leg.To == k.wallet) {
				b.row.Reconciled = false
				continue
			}
			b.scale = max(b.scale, len(leg.Units))
			if leg.To == "fee" {
				b.fees.Add(&b.fees, n)
			} else if e.Kind == "transfer" {
				if leg.From == k.wallet {
					b.outflow.Add(&b.outflow, n)
				} else {
					b.inflow.Add(&b.inflow, n)
				}
			}
			if leg.From == k.wallet {
				n.Neg(n)
			}
			if changes[k.asset] == nil {
				changes[k.asset] = new(big.Rat)
			}
			changes[k.asset].Add(changes[k.asset], n)
		}
		for asset, delta := range changes {
			b := balances[key{e.Ref.AccountID, e.Ref.Network, asset}]
			b.net.Add(&b.net, delta)
			var before, after string
			for _, p := range e.Balances {
				if p.Asset == asset {
					if before != "" {
						b.row.Reconciled = false
					}
					before = p.Opening
					after = p.Closing
				}
			}
			open, ok := trade.Decimal(before)
			close, valid := trade.Decimal(after)
			if !ok || !valid || open.Sign() < 0 || close.Sign() < 0 {
				b.row.Reconciled = false
				b.row.Closing = ""
				continue
			}
			if b.row.Opening == "" && b.row.Reconciled {
				b.row.Opening = before
			}
			if prev, yes := trade.Decimal(b.row.Closing); yes && prev.Cmp(open) != 0 {
				b.row.Reconciled = false
			}
			if open.Add(open, delta).Cmp(close) != 0 {
				b.row.Reconciled = false
			}
			b.row.Closing = after
		}
	}
	result := make([]AssetStatement, 0, len(keys))
	for _, k := range keys {
		b := balances[k]
		b.row.Net = decimalUnits(&b.net, b.scale)
		b.row.Fees = decimalUnits(&b.fees, b.scale)
		b.row.TransferIn = decimalUnits(&b.inflow, b.scale)
		b.row.TransferOut = decimalUnits(&b.outflow, b.scale)
		result = append(result, b.row)
	}
	return result
}

func decimalUnits(n *big.Rat, scale int) string {
	if n.IsInt() {
		return n.Num().String()
	}
	return strings.TrimRight(strings.TrimRight(n.FloatString(scale), "0"), ".")
}

// InternalTransfers is scoped to one network per report. Subtract matched
// units only, preserving unrelated receipts of the same asset and signature.
type InternalTransfers map[[3]string]*big.Rat

func (t InternalTransfers) Record(sig, destination, mint, units string) error {
	n, ok := trade.Decimal(units)
	if !ok || n.Sign() <= 0 || mint == "" {
		return errors.New("invalid internal transfer quantity or asset")
	}
	key := [3]string{sig, destination, mint}
	if prev := t[key]; prev != nil {
		n.Add(n, prev)
	}
	t[key] = n
	return nil
}

func (t InternalTransfers) External(sig, destination, mint, units string) string {
	n, ok := trade.Decimal(units)
	if !ok || n.Sign() <= 0 {
		return ""
	}
	key := [3]string{sig, destination, mint}
	if own := t[key]; own != nil {
		if own.Cmp(n) >= 0 {
			own.Sub(own, n)
			return ""
		}
		n.Sub(n, own)
		delete(t, key)
		return decimalUnits(n, max(len(units), own.Denom().BitLen()))
	}
	return units
}
