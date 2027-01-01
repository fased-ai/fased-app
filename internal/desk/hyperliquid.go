package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func (s *Sources) SyncHyperliquidAddressJournal(ctx context.Context, network, userAddr, accountID string) error {
	if s == nil || strings.TrimSpace(userAddr) == "" {
		return nil
	}
	svc, err := s.DeskService()
	if err != nil {
		return err
	}
	if svc == nil {
		return errors.New("journal unavailable")
	}
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" && netName != "mainnet" {
		return errors.New("invalid Hyperliquid journal network")
	}
	nowMs := s.Now().UTC().UnixMilli()
	// A stream must reconcile its exact account. The address-only fallback
	// below imports Journal rows without verifying the risk ledger.
	if accountID != "" {
		_, _, err := s.syncHyperliquidVenueAccountToJournal(ctx, svc, accountID, netName, nowMs, userAddr)
		return err
	}
	// Match against configured HL venue accounts first so IDs stay consistent with manual sync.
	if venues, vErr := s.Accounts.List(); vErr == nil {
		for _, v := range venues {
			if !strings.EqualFold(v.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(v.Venue, marketdata.VenueHyperliquidTestnet) {
				continue
			}
			vNet := strings.ToLower(strings.TrimSpace(v.Network))

			if vNet != netName {
				continue
			}
			if strings.EqualFold(v.MainAddress, userAddr) || strings.EqualFold(v.VaultAddress, userAddr) || strings.EqualFold(v.AgentAddress, userAddr) {
				_, _, err := s.syncHyperliquidVenueAccountToJournal(ctx, svc, v.ID, netName, nowMs, "")
				return err
			}
		}
	}
	fills, spotNames, fErr := s.Hl.AddressFills(ctx, netName, userAddr, nowMs)
	if fErr != nil || len(fills) == 0 {
		return fErr
	}
	entries := MatchHyperliquidRoundTrips(strings.ToLower(userAddr), netName, tradeexec.HyperliquidJournal(fills, spotNames, nowMs))
	s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
	_, _, err = svc.ingest(ctx, entries)
	return err
}

func (s *Sources) syncHyperliquidVenueAccountToJournal(ctx context.Context, svc *Service, venueID, network string, nowMs int64, requiredAddress string) (int, int, error) {
	synced, skipped := 0, 0
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" && netName != "mainnet" {
		return 0, 1, errors.New("invalid Hyperliquid journal network")
	}
	var writeErr error
	upsertBatch := func(entries []JournalEntry) {
		s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
		n, missed, err := svc.ingest(ctx, entries)
		if writeErr == nil {
			writeErr = err
		}
		synced += n
		skipped += missed
	}

	if s.Fixture(netName) {
		fills, fErr := tradeexec.ReadFills(ctx, s.Hl, s.Lt, venueID, "")
		if fErr != nil {
			return 0, 1, fErr
		}
		if len(fills) > 0 {
			upsertBatch(MatchHyperliquidRoundTrips(venueID, netName, tradeexec.HyperliquidJournal(fills, nil, nowMs)))
		}
		return synced, skipped, writeErr
	}

	rec, rErr := s.Accounts.Lookup(venueID)
	if rErr != nil || rec.AccountType != "hyperliquid_api" {
		return 0, 0, errors.New("Hyperliquid account unavailable")
	}
	if rec.Network != netName {
		return 0, 1, errors.New("Hyperliquid account network mismatch")
	}
	ts, err := s.TradeService()
	if err != nil {
		return 0, 1, err
	}
	if ts == nil {
		return 0, 1, errors.New("trade service unavailable")
	}
	err = s.Hl.VisitAccountFills(ctx, rec, nowMs, ts, requiredAddress, func(scope string, rows []tradeexec.JournalFill, missed int) {
		if missed != 0 {
			skipped += missed
			return
		}
		upsertBatch(MatchHyperliquidRoundTrips(scope, netName, rows))
	})
	if err != nil {
		skipped++
	}
	return synced, skipped, errors.Join(err, writeErr)
}

const hlNet = "hl_verified_net"
const hlUnresolved = "hl_unresolved"

func MatchHyperliquidRoundTrips(venueID, network string, fills []tradeexec.JournalFill) []JournalEntry {
	uncertain := map[string]bool{}
	openLots := map[string]accounting.AverageLot{}
	spotLots := map[string]accounting.Lots{}
	out := make([]JournalEntry, 0, len(fills))
	mode := journalMode(network)
	if mode != "live" && mode != "testnet" {
		return nil
	}

	for _, f := range fills {
		rawCoin, tsMs := f.Instrument, f.AtMS
		px, sz, feeUSD, closedPnL := f.Price, f.Size, f.FeeUSD, f.ClosedPnL
		if f.Spot {
			book := spotLots[rawCoin]
			match := book.Apply(f.Side, sz, px, feeUSD, tsMs, false)
			spotLots[rawCoin] = book
			if f.Side == "BUY" {
				continue
			}
			closedQty, entryPx, openMs, totalFee := match.Quantity, match.Entry, match.OpenedMS, match.Fees
			grossPnL := match.Gross(px)
			if match.Remaining > 1e-12 {
				// Without a complete opening, only a venue-reported result is usable.
				if math.Abs(closedPnL) <= 1e-6 {
					continue
				}
				closedQty, entryPx, openMs, grossPnL = sz, px-closedPnL/sz, tsMs, closedPnL
				totalFee += feeUSD * (match.Remaining / sz)
			}
			if closedQty <= 0 || entryPx <= 0 {
				continue
			}
			netPnL := grossPnL - totalFee
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|spot|%s|%d|%d", network, venueID, rawCoin, f.OrderID, f.TradeID)))
			out = append(out, closedVenueEntry(JournalEntry{
				ID:       "hlsp_" + hex.EncodeToString(sum[:6]),
				CycleID:  "hl_spot_roundtrip",
				Seat:     SeatID("hyperliquid"),
				Venue:    "hyperliquid",
				ScriptID: "hyperliquid-spot",
				Side:     "BUY",
				SetupTag: "hyperliquid-spot",
				Reason:   nonEmpty(f.Reason, "Hyperliquid spot close"),
			}, f, mode, entryPx, closedQty, totalFee, openMs, netPnL))
			continue
		}

		posSide, isOpen, isClose, isFlip := f.Side, f.Open, f.Close, f.Flip
		lot := openLots[rawCoin]
		if isOpen && !isFlip {
			uncertain[rawCoin] = uncertain[rawCoin] || !f.VerifiedPerp
			lot.Open(posSide, sz, px, feeUSD, tsMs)
			openLots[rawCoin] = lot
			continue
		}
		if isClose {
			match := lot.Close(posSide, sz, px, feeUSD, tsMs, isFlip)
			openLots[rawCoin] = lot
			verified := f.VerifiedPerp && !uncertain[rawCoin] && match.Quantity > 0 && (match.Remaining == 0 || isFlip)
			if lot == (accounting.AverageLot{}) {
				delete(uncertain, rawCoin)
			} else if isFlip && match.Remaining > 0 {
				uncertain[rawCoin] = !f.VerifiedPerp
			}
			closedQty, entryPx, openMs, totalFee := sz, px, tsMs, feeUSD
			if match.Quantity > 0 {
				entryPx, openMs, totalFee = match.Entry, match.OpenedMS, match.Fees
				if isFlip {
					closedQty = match.Quantity
				} else {
					totalFee += feeUSD * (match.Remaining / sz)
				}
			} else if math.Abs(closedPnL) > 1e-6 {
				// Reconstruct entry price when position opened prior to fills fetch window.
				if posSide == "BUY" {
					cand := px - (closedPnL / closedQty)
					if cand > 0 {
						entryPx = cand
					}
				} else {
					cand := px + (closedPnL / closedQty)
					if cand > 0 {
						entryPx = cand
					}
				}
			}

			cycle := hlNet
			if !verified {
				cycle = hlUnresolved
				totalFee = 0
				f.Reason = "Gross, opening or fees unverified · " + f.Reason
			}
			netPnL := closedPnL - totalFee
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%d|%d", network, venueID, rawCoin, posSide, f.OrderID, f.TradeID)))
			id := "hlrt_" + hex.EncodeToString(sum[:6])
			out = append(out, closedVenueEntry(JournalEntry{
				ID:       id,
				CycleID:  cycle,
				Seat:     SeatID("hyperliquid"),
				Venue:    "hyperliquid",
				ScriptID: "hyperliquid-perp",
				Side:     posSide,
				SetupTag: "hyperliquid",
				Reason:   nonEmpty(f.Reason, "Hyperliquid round-trip"),
			}, f, mode, entryPx, closedQty, totalFee, openMs, netPnL))
		}
	}
	return out
}
