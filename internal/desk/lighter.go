package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func (s *Sources) SyncLighterVenueAccountToJournal(ctx context.Context, svc *Service, rec tradeaccounts.Record, nowMs int64) (int, int) {
	if s == nil || svc == nil || rec.AccountType != "lighter_api" || rec.LighterAccountIndex <= 0 {
		return 0, 0
	}
	trades, symByMarket, err := s.Lt.AccountTrades(ctx, rec)
	if err != nil {
		return 0, 1
	}
	if len(trades) == 0 {
		return 0, 0
	}
	ts, err := s.TradeService()
	if err != nil || tradeexec.ReconcileLighterFills(ctx, ts, rec.ID, rec.Network, rec.LighterAccountIndex, trades, symByMarket) != nil {
		return 0, len(trades)
	}
	entries := MatchLighterRoundTrips(rec.ID, rec.Network, rec.LighterAccountIndex, trades, symByMarket, nowMs)
	s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
	return svc.ingest(ctx, entries)
}

func MatchLighterRoundTrips(venueID, network string, accountIndex int64, rawTrades []lighter.AccountTrade, symByMarket map[int64]string, nowMs int64) []JournalEntry {
	if len(rawTrades) == 0 {
		return nil
	}
	ordered := make([]lighter.AccountTrade, len(rawTrades))
	copy(ordered, rawTrades)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].TimestampMs != ordered[j].TimestampMs {
			return ordered[i].TimestampMs < ordered[j].TimestampMs
		}
		return ordered[i].TradeID < ordered[j].TradeID
	})

	lots := make(map[int64]accounting.Lots)
	out := make([]JournalEntry, 0, len(ordered)/2)
	mode := journalMode(network)
	if mode != "live" && mode != "testnet" {
		return nil
	}
	seenTrades := map[[2]int64]bool{}
	for _, tr := range ordered {
		key := [2]int64{tr.MarketID, tr.TradeID}
		if tr.TradeID > 0 && seenTrades[key] {
			continue
		}
		seenTrades[key] = true
		px := tr.Price
		sz := tr.Size
		if px <= 0 || sz <= 0 || math.IsNaN(px) || math.IsNaN(sz) {
			continue
		}
		sym := strings.ToUpper(strings.TrimSpace(tr.Symbol))
		if sym == "" {
			sym = strings.ToUpper(strings.TrimSpace(symByMarket[tr.MarketID]))
		}
		if sym == "" {
			sym = fmt.Sprintf("MKT-%d", tr.MarketID)
		}
		tradeSide, feeUSD := tradeexec.LighterJournalSide(tr, accountIndex)
		if tradeSide == "" {
			continue
		}

		tsMs := tr.TimestampMs
		if tsMs > 0 && tsMs < 1_000_000_000_000 {
			tsMs *= 1000
		}
		if tsMs <= 0 {
			tsMs = nowMs
		}

		book := lots[tr.MarketID]
		match := book.Apply(tradeSide, sz, px, feeUSD, tsMs, true)
		lots[tr.MarketID] = book
		if match.Quantity > 0 {
			closedQty, avgEntry, totalFee, openTimeMs, closedSide := match.Quantity, match.Entry, match.Fees, match.OpenedMS, match.Side
			var grossPnL float64
			if closedSide == "BUY" {
				grossPnL = (px - avgEntry) * closedQty
			} else {
				grossPnL = (avgEntry - px) * closedQty
			}
			netPnL := grossPnL - totalFee
			outcome := classifyClosedOutcome(netPnL)
			if openTimeMs <= 0 {
				openTimeMs = tsMs
			}
			hashIn := fmt.Sprintf("lt|%s|%s|%d|%d|%d", mode, venueID, accountIndex, tr.MarketID, tr.TradeID)
			sum := sha256.Sum256([]byte(hashIn))
			id := "lt_" + hex.EncodeToString(sum[:12])
			out = append(out, JournalEntry{
				ID:         id,
				CycleID:    "lighter_sync",
				TicketID:   strconv.FormatInt(tr.TradeID, 10),
				Seat:       SeatID("lighter"),
				Source:     "lighter",
				Venue:      marketdata.VenueLighter,
				Symbol:     sym,
				ScriptID:   "lighter-exec",
				Side:       closedSide,
				Mode:       mode,
				Outcome:    outcome,
				Score:      8.0,
				EntryPrice: avgEntry,
				ExitPrice:  px,
				Quantity:   closedQty,
				FeeUSD:     math.Round(totalFee*10000) / 10000,
				PnLUSD:     math.Round(netPnL*10000) / 10000,
				SetupTag:   "lighter",
				Reason:     "Lighter L2 matched round-trip",
				CreatedAt:  openTimeMs,
				ClosedAt:   tsMs,
				UpdatedAt:  tsMs,
			})
		}

	}
	return out
}
