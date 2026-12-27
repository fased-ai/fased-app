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
	rt, err := s.Predictions()
	if err != nil || rt == nil {
		return nil, errors.New("Polymarket trade history unavailable")
	}
	var out []JournalEntry
	for _, target := range targets {
		qAddr := target.QueryAddress
		low := strings.ToLower(strings.TrimSpace(qAddr))
		trades, tErr := rt.FetchUserTrades(ctx, qAddr, 200)
		if tErr != nil {
			return nil, errors.New("Polymarket trade history incomplete")
		}

		sort.SliceStable(trades, func(i, j int) bool { return trades[i].Timestamp < trades[j].Timestamp })
		lotsByToken := make(map[string]accounting.Lots)
		seen := map[string]bool{}
		for _, tr := range trades {
			tokKey := tr.TokenID
			// Preserve existing import IDs while using the original precision for FIFO.
			key := fmt.Sprintf("%s|%s|%s|%s|%d|%g|%g", low, tokKey, tr.Side, tr.TransactionHash, tr.Timestamp, math.Round(tr.Price*1e4)/1e4, math.Round(tr.Size*1e4)/1e4)
			if seen[key] {
				continue
			}
			seen[key] = true
			tsMs := tr.Timestamp * 1000
			book := lotsByToken[tokKey]
			match := book.Apply(tr.Side, tr.Size, tr.Price, 0, tsMs, false)
			lotsByToken[tokKey] = book
			if match.Quantity == 0 || match.Remaining > 1e-9 {
				continue
			}
			matched, entryPx, openMs := match.Quantity, match.Entry, match.OpenedMS
			gross := match.Gross(tr.Price)
			outcome := classifyClosedOutcome(gross)
			sym := nonEmpty(tr.Slug, tr.Outcome)
			if len(sym) > 36 {
				sym = sym[:36]
			}
			sum := sha256.Sum256([]byte(key))
			out = append(out, JournalEntry{
				ID:         "poly_" + hex.EncodeToString(sum[:6]),
				CycleID:    polymarketRoundTrip,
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
				PnLUSD:     math.Round(gross*100) / 100,
				SetupTag:   "polymarket",
				Reason:     "Gross, fees unavailable · " + nonEmpty(tr.Title, "Polymarket CLOB close"),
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
	return map[string]any{
		"feesUnavailable": len(entries) > 0,
		"synced":          synced,
		"skipped":         skipped,
		"entries":         entries,
	}, nil
}
