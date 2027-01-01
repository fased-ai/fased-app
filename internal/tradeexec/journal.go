package tradeexec

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
)

// JournalFill is a display and lot-matching projection. Ledger effects continue
// to use the original venue decimals and independently validated account scope.
type JournalFill struct {
	VerifiedPerp                     bool `json:"-"`
	Instrument, Symbol, Side, Reason string
	MarketID, TradeID, AtMS          int64
	OrderID                          uint64
	Price, Size, FeeUSD, ClosedPnL   float64
	Spot, Open, Close, Flip          bool
}

// Sort indices instead of copying the venue's wire records. Duplicate IDs are
// scoped to the instrument. Missing IDs are never evidence of a replay.
func journalRows[T any, K comparable](batch []T, less func(a, b T) bool, key func(T) (K, bool), project func(T) (JournalFill, bool)) []JournalFill {
	order := make([]int, len(batch))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return less(batch[order[i]], batch[order[j]]) })
	seen := make(map[K]int)
	rows := make([]JournalFill, 0, len(batch))
	for _, i := range order {
		raw := batch[i]
		id, identified := key(raw)
		if pos, duplicate := seen[id]; identified && duplicate {
			// A conflicting duplicate cannot certify the fee of the first observation.
			if prior := &rows[pos]; prior.VerifiedPerp {
				if next, ok := project(raw); !ok || next != *prior {
					prior.VerifiedPerp = false
				}
			}
			continue
		}
		f, ok := project(raw)
		if !ok || f.Price <= 0 || f.Size <= 0 {
			continue
		}
		total := f.Price + f.Size + f.FeeUSD + f.ClosedPnL
		if !math.IsInf(total, 0) && !math.IsNaN(total) {
			if identified {
				seen[id] = len(rows)
			}
			rows = append(rows, f)
		}
	}
	return rows
}

func LighterJournal(batch []lighter.AccountTrade, index int64, names map[int64]string, nowMs int64) []JournalFill {
	return journalRows(batch, func(a, b lighter.AccountTrade) bool {
		if a.TimestampMs != b.TimestampMs {
			return a.TimestampMs < b.TimestampMs
		}
		return a.TradeID < b.TradeID
	}, func(t lighter.AccountTrade) ([2]int64, bool) { return [2]int64{t.MarketID, t.TradeID}, t.TradeID > 0 },
		func(t lighter.AccountTrade) (JournalFill, bool) {
			side, fee := lighterJournalSide(t, index)
			sym := strings.ToUpper(strings.TrimSpace(lighterInstrument(strings.TrimSpace(t.Symbol), names[t.MarketID])))
			if sym == "" {
				sym = fmt.Sprintf("MKT-%d", t.MarketID)
			}
			at := t.TimestampMs
			if at > 0 && at < 1_000_000_000_000 {
				at *= 1000
			}
			if at <= 0 {
				at = nowMs
			}
			return JournalFill{TradeID: t.TradeID, MarketID: t.MarketID, Symbol: sym, AtMS: at, Price: t.Price, Size: t.Size, Side: side, FeeUSD: fee}, side != ""
		})
}

func isUSDQuoteToken(token string) bool {
	t := strings.ToUpper(strings.TrimSpace(token))
	return t == "" || t == "USDC" || t == "USDT" || t == "USD" || t == "USDE" || t == "USDH"
}

func resolveHyperliquidFillFeeUSD(f hyperliquid.UserFill, px float64) float64 {
	fee, _ := strconv.ParseFloat(strings.TrimSpace(f.Fee), 64)
	if fee == 0 || math.IsNaN(fee) || math.IsInf(fee, 0) {
		return 0
	}
	if !isUSDQuoteToken(f.FeeToken) && px > 0 {
		return fee * px
	}
	return fee
}

func isHyperliquidSpotFill(f hyperliquid.UserFill, resolvedCoin string) bool {
	dir := strings.ToLower(strings.TrimSpace(f.Dir))
	if dir == "buy" || dir == "sell" {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(f.Coin), "@") || strings.Contains(resolvedCoin, "/")
}

func resolveHyperliquidFillAction(f hyperliquid.UserFill) (posSide string, isOpen, isClose, isFlip bool) {
	dir := strings.ToLower(strings.TrimSpace(f.Dir))
	switch {
	case strings.Contains(dir, "long > short"):
		return "BUY", true, true, true
	case strings.Contains(dir, "short > long"):
		return "SELL", true, true, true
	case strings.Contains(dir, "open long"):
		return "BUY", true, false, false
	case strings.Contains(dir, "close long"):
		return "BUY", false, true, false
	case strings.Contains(dir, "open short"):
		return "SELL", true, false, false
	case strings.Contains(dir, "close short"):
		return "SELL", false, true, false
	default:
		if strings.EqualFold(strings.TrimSpace(f.Side), "A") {
			return "SELL", true, false, false
		}
		return "BUY", true, false, false
	}
}

func HyperliquidJournal(batch []hyperliquid.UserFill, names map[string]string, nowMs int64) []JournalFill {
	type identity struct {
		coin  string
		order uint64
		trade int64
	}
	return journalRows(batch, func(a, b hyperliquid.UserFill) bool {
		if a.Time != b.Time {
			return a.Time < b.Time
		}
		if a.Tid != b.Tid {
			return a.Tid < b.Tid
		}
		return a.Oid < b.Oid
	}, func(f hyperliquid.UserFill) (identity, bool) { return identity{f.Coin, f.Oid, f.Tid}, f.Tid > 0 },
		func(f hyperliquid.UserFill) (JournalFill, bool) {
			code, symbol := hyperliquidInstrument(f.Coin, names)
			if code == "" {
				return JournalFill{}, false
			}
			px, _ := strconv.ParseFloat(strings.TrimSpace(f.Px), 64)
			sz, _ := strconv.ParseFloat(strings.TrimSpace(f.Sz), 64)
			pnl, pnlErr := strconv.ParseFloat(strings.TrimSpace(f.ClosedPnl), 64)
			row := JournalFill{Instrument: code, Symbol: symbol, Price: px, Size: math.Abs(sz), ClosedPnL: pnl, FeeUSD: resolveHyperliquidFillFeeUSD(f, px), AtMS: f.Time, OrderID: f.Oid, TradeID: f.Tid, Reason: strings.TrimSpace(f.Dir)}
			if row.AtMS <= 0 {
				row.AtMS = nowMs
			}
			if isHyperliquidSpotFill(f, symbol) {
				row.Spot = true
				row.Side = "SELL"
				dir := strings.ToLower(row.Reason)
				if dir == "buy" || dir != "sell" && strings.EqualFold(strings.TrimSpace(f.Side), "B") {
					row.Side = "BUY"
				}
			} else {
				row.Side, row.Open, row.Close, row.Flip = resolveHyperliquidFillAction(f)
				fee, feeErr := strconv.ParseFloat(strings.TrimSpace(f.Fee), 64)
				row.VerifiedPerp = f.Time > 0 && f.Tid > 0 && f.Oid != 0 && feeErr == nil &&
					!math.IsNaN(fee) && !math.IsInf(fee, 0) && strings.TrimSpace(f.FeeToken) != "" && isUSDQuoteToken(f.FeeToken)
				if math.IsNaN(pnl) || math.IsInf(pnl, 0) || pnlErr != nil {
					if row.Close {
						return JournalFill{}, false
					}
					row.ClosedPnL = 0
				}
				if !row.Close && math.Abs(pnl) > 1e-6 {
					row.Close = true
					row.Side = "BUY"
					if strings.EqualFold(f.Side, "B") {
						row.Side = "SELL"
					}
				}
			}
			return row, true
		})
}
