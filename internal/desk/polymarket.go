package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/accounting"
)

// collectPolymarketJournalEntries converts closed Polymarket trade round-trips (FIFO per tokenId)
// and redeemable resolved positions into deduplicated JournalEntry rows.
func (s *Sources) collectPolymarketJournalEntries(ctx context.Context, nowMs int64) []JournalEntry {
	rt, err := s.Predictions()
	if err != nil || rt == nil {
		return nil
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return nil
	}
	targets, err := s.PredictionTargets(ctx, cs, "")
	if err != nil {
		return nil
	}
	var out []JournalEntry
	for _, target := range targets {
		qAddr := target.QueryAddress
		low := strings.ToLower(strings.TrimSpace(qAddr))
		trades, tErr := rt.FetchUserTrades(ctx, qAddr, 200)
		if tErr == nil && len(trades) > 0 {
			sort.SliceStable(trades, func(i, j int) bool { return trades[i].Timestamp < trades[j].Timestamp })
			lotsByToken := make(map[string]accounting.Lots)
			seen := map[string]bool{}
			for _, tr := range trades {
				tokKey := tr.TokenID
				if tokKey == "" {
					tokKey = tr.ConditionID + ":" + tr.Outcome
				}
				if tr.Size <= 0 || tr.Price <= 0 || tr.Price > 1 || tr.TransactionHash == "" || tr.Timestamp <= 0 {
					continue
				}
				key := fmt.Sprintf("%s|%s|%s|%s|%d|%g|%g", low, tokKey, tr.Side, tr.TransactionHash, tr.Timestamp, tr.Price, tr.Size)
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
				netPnL := match.Gross(tr.Price) - match.Fees
				outcome := classifyClosedOutcome(netPnL)
				sym := nonEmpty(tr.Slug, tr.Outcome)
				if len(sym) > 36 {
					sym = sym[:36]
				}
				sum := sha256.Sum256([]byte(key))
				out = append(out, JournalEntry{
					ID:         "poly_" + hex.EncodeToString(sum[:6]),
					CycleID:    "polymarket_roundtrip",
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
					PnLUSD:     math.Round(netPnL*100) / 100,
					SetupTag:   "polymarket",
					Reason:     nonEmpty(tr.Title, "Polymarket CLOB close"),
					CreatedAt:  openMs,
					ClosedAt:   tsMs,
					UpdatedAt:  tsMs,
				})
			}
		}
	}
	return out
}

// SyncPolymarketJournal imports settled Polymarket trade round-trips into desk_journal without duplicates.
func (s *Sources) SyncPolymarketJournal(ctx context.Context) (map[string]any, error) {
	svc, err := s.DeskService()
	if err != nil {
		return nil, err
	}
	entries := s.collectPolymarketJournalEntries(ctx, s.Now().UTC().UnixMilli())
	synced, skipped := svc.ingest(ctx, entries)
	return map[string]any{
		"synced":  synced,
		"skipped": skipped,
		"entries": entries,
	}, nil
}
