package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"

	"github.com/fased-ai/fased-app/internal/accounting"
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
	entries := MatchLighterRoundTrips(rec.ID, rec.Network, rec.LighterAccountIndex, tradeexec.LighterJournal(trades, rec.LighterAccountIndex, symByMarket, nowMs))
	s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
	n, missed, _ := svc.ingest(ctx, entries)
	return n, missed
}

func MatchLighterRoundTrips(venueID, network string, accountIndex int64, fills []tradeexec.JournalFill) []JournalEntry {
	mode := journalMode(network)
	if len(fills) == 0 || mode != "live" && mode != "testnet" {
		return nil
	}
	lots := make(map[int64]accounting.Lots)
	out := make([]JournalEntry, 0, len(fills)/2)
	for _, tr := range fills {
		px, tsMs := tr.Price, tr.AtMS
		book := lots[tr.MarketID]
		match := book.Apply(tr.Side, tr.Size, px, tr.FeeUSD, tsMs, true)
		lots[tr.MarketID] = book
		if match.Quantity > 0 {
			closedQty, avgEntry, totalFee, openTimeMs, closedSide := match.Quantity, match.Entry, match.Fees, match.OpenedMS, match.Side
			netPnL := match.Gross(px) - totalFee
			if openTimeMs <= 0 {
				openTimeMs = tsMs
			}
			hashIn := fmt.Sprintf("lt|%s|%s|%d|%d|%d", mode, venueID, accountIndex, tr.MarketID, tr.TradeID)
			sum := sha256.Sum256([]byte(hashIn))
			id := "lt_" + hex.EncodeToString(sum[:12])
			out = append(out, closedVenueEntry(JournalEntry{
				ID:       id,
				CycleID:  "lighter_sync",
				TicketID: strconv.FormatInt(tr.TradeID, 10),
				Seat:     SeatID("lighter"),
				Venue:    marketdata.VenueLighter,
				ScriptID: "lighter-exec",
				Side:     closedSide,
				SetupTag: "lighter",
				Reason:   "Lighter L2 matched round-trip",
			}, tr, mode, avgEntry, closedQty, totalFee, openTimeMs, netPnL))
		}
	}
	return out
}
