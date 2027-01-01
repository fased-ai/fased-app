package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/accounting"
)

// The public fills identify gross proceeds but do not establish actual fees.
const polymarketNet = "polymarket_verified_net"
const polymarketRoundTrip = "polymarket_roundtrip"

// collectPolymarketJournalEntries converts closed Polymarket trade round-trips (FIFO per tokenId)
// into deduplicated rows only after all requested histories are available.
func (s *Sources) collectPolymarketJournalEntries(ctx context.Context) ([]JournalEntry, error) {
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return nil, errors.New("Polymarket wallet history unavailable")
	}
	targets, err := s.PredictionTargets(ctx, cs, "")
	if err != nil || len(targets) == 0 {
		return nil, err
	}
	read, err := s.Predictions()
	if err != nil || read == nil {
		return nil, errors.New("Polymarket trade history unavailable")
	}
	var out []JournalEntry
	for _, target := range targets {
		qAddr := target.QueryAddress
		low := strings.ToLower(strings.TrimSpace(qAddr))
		trades, tErr := read(ctx, qAddr, 200)
		if tErr != nil {
			return nil, errors.New("Polymarket trade history incomplete")
		}

		sort.SliceStable(trades, func(i, j int) bool { return trades[i].Timestamp < trades[j].Timestamp })
		lotsByToken := make(map[string]accounting.Lots)
		unknown := make(map[string]accounting.Lots)
		remainder := make(map[string]float64)
		seen := map[string]int{}
		for i, tr := range trades {
			tokKey := tr.TokenID
			// Preserve existing import IDs while using the original precision for FIFO.
			key := fmt.Sprintf("%s|%s|%s|%s|%d|%g|%g", low, tokKey, tr.Side, tr.TransactionHash, tr.Timestamp, math.Round(tr.Price*1e4)/1e4, math.Round(tr.Size*1e4)/1e4)
			// Hex case can change across pages. Never choose between two legacy
			// import IDs for the same fill based on cursor order.
			identity := strings.ToLower(key)
			if prior, ok := seen[identity]; ok {
				// A rounded import ID cannot decide between conflicting fills.
				prev := trades[prior]
				a, b := prev.FeeMicros, tr.FeeMicros
				if prev.TransactionHash != tr.TransactionHash || prev.Price != tr.Price || prev.Size != tr.Size || !strings.EqualFold(prev.ConditionID, tr.ConditionID) ||
					(a == nil) != (b == nil) || (a != nil && *a != *b) {
					return nil, errors.New("conflicting Polymarket fill history")
				}
				continue
			}
			seen[identity] = i
			tsMs := tr.Timestamp * 1000
			book := lotsByToken[tokKey]
			// Track unknown costs through the same FIFO splits as known fees.
			var fee, missing float64
			if tr.FeeMicros == nil {
				missing = tr.Size
			} else {
				fee = float64(*tr.FeeMicros)
			}
			mask := unknown[tokKey]
			unpriced := mask.Apply(tr.Side, tr.Size, tr.Price, missing, tsMs, false)
			unknown[tokKey] = mask
			match := book.Apply(tr.Side, tr.Size, tr.Price, fee, tsMs, false)
			lotsByToken[tokKey] = book
			if match.Quantity == 0 || match.Remaining > 1e-9 {
				continue
			}
			matched, entryPx, openMs := match.Quantity, match.Entry, match.OpenedMS
			gross := match.Gross(tr.Price)
			cycle, reason := polymarketRoundTrip, "Gross, fees unavailable · "
			pnl, paid := math.Round(gross*100)/100, 0.0
			outcome := classifyClosedOutcome(gross)
			if unpriced.Fees == 0 {
				cycle, reason = polymarketNet, "Net of exchange fees · "
				alloc := match.Fees + remainder[tokKey]
				paid = math.Round(alloc) / 1e6
				remainder[tokKey] = alloc - math.Round(alloc)
				pnl = (math.Round(gross*1e6) - math.Round(alloc)) / 1e6
				outcome = classifyClosedOutcome(pnl * 1e6)
			} else {
				delete(remainder, tokKey)
			}
			sym := nonEmpty(tr.Slug, tr.Outcome)
			if len(sym) > 36 {
				sym = sym[:36]
			}
			sum := sha256.Sum256([]byte(key))
			out = append(out, JournalEntry{
				ID:         "poly_" + hex.EncodeToString(sum[:6]),
				CycleID:    cycle,
				FeeUSD:     paid,
				Seat:       SeatID("polymarket"),
				Source:     "polymarket",
				Venue:      "polymarket",
				Symbol:     strings.ToUpper(sym) + " (" + strings.ToUpper(tr.Outcome) + ")",
				ScriptID:   "polymarket-clob",
				Side:       "BUY",
				Mode:       "live",
				Outcome:    outcome,
				Score:      8.0,
				EntryPrice: math.Round(entryPx*10000) / 10000,
				ExitPrice:  tr.Price,
				Quantity:   math.Round(matched*10000) / 10000,
				PnLUSD:     pnl,
				SetupTag:   "polymarket",
				Reason:     reason + nonEmpty(tr.Title, "Polymarket CLOB close"),
				CreatedAt:  openMs,
				ClosedAt:   tsMs,
				UpdatedAt:  tsMs,
			})
		}
	}
	return out, nil
}

// SyncPolymarketJournal imports settled Polymarket trade round-trips into desk_journal without duplicates.
func (s *Sources) SyncPolymarketJournal(ctx context.Context) (map[string]any, error) {
	svc, err := s.DeskService()
	if err != nil {
		return nil, err
	}
	entries, err := s.collectPolymarketJournalEntries(ctx)
	if err != nil {
		return nil, err
	}
	synced, skipped, err := svc.ingest(ctx, entries)
	if err != nil {
		return nil, err
	}
	missing := false
	for _, j := range entries {
		missing = missing || j.CycleID == polymarketRoundTrip
	}
	return map[string]any{
		"feesUnavailable": missing,
		"synced":          synced,
		"skipped":         skipped,
		"entries":         entries,
	}, nil
}
