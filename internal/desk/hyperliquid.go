package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func (s *Sources) SyncHyperliquidAddressJournal(ctx context.Context, network, userAddr string) error {
	if s == nil || strings.TrimSpace(userAddr) == "" {
		return nil
	}
	svc, err := s.DeskService()
	if err != nil || svc == nil {
		return err
	}
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" && netName != "mainnet" {
		return errors.New("invalid Hyperliquid journal network")
	}
	nowMs := s.Now().UTC().UnixMilli()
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
				s.syncHyperliquidVenueAccountToJournal(ctx, svc, v.ID, netName, nowMs)
				return nil
			}
		}
	}
	fills, spotNames, fErr := s.Hl.AddressFills(ctx, netName, userAddr, nowMs)
	if fErr != nil || len(fills) == 0 {
		return fErr
	}
	entries := MatchHyperliquidRoundTrips(strings.ToLower(userAddr), netName, fills, spotNames, nowMs)
	s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
	for _, je := range entries {
		_, _ = svc.UpsertExternalJournalEntry(ctx, je)
	}
	return nil
}

func (s *Sources) syncHyperliquidVenueAccountToJournal(ctx context.Context, svc *Service, venueID, network string, nowMs int64) (int, int) {
	synced, skipped := 0, 0
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" && netName != "mainnet" {
		return 0, 1
	}
	upsertBatch := func(entries []JournalEntry) {
		s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
		n, missed := svc.ingest(ctx, entries)
		synced += n
		skipped += missed
	}

	if s.Fixture(netName) {
		fills, fErr := s.FetchVenueAccountFills(ctx, venueID)
		if fErr == nil && len(fills) > 0 {
			upsertBatch(MatchHyperliquidRoundTrips(venueID, netName, fills, nil, nowMs))
		}
		return synced, skipped
	}

	rec, rErr := s.Accounts.Lookup(venueID)
	if rErr != nil || rec.AccountType != "hyperliquid_api" {
		return 0, 0
	}
	if rec.Network != netName {
		return 0, 1
	}
	ts, err := s.TradeService()
	if err != nil {
		return 0, 1
	}
	err = s.Hl.VisitAccountFills(ctx, rec, nowMs, func(ref trade.VenueOrderRef, scope string, fills []hyperliquid.UserFill, names map[string]string) bool {
		if e := tradeexec.ReconcileHLFills(ctx, ts, ref, fills, names); e != nil {
			skipped += len(fills)
			return false
		}
		upsertBatch(MatchHyperliquidRoundTrips(scope, netName, fills, names, nowMs))
		return true
	})
	if err != nil {
		skipped++
	}
	return synced, skipped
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

func MatchHyperliquidRoundTrips(venueID, network string, fills []hyperliquid.UserFill, spotNames map[string]string, nowMs int64) []JournalEntry {
	sorted := append([]hyperliquid.UserFill(nil), fills...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Time != sorted[j].Time {
			return sorted[i].Time < sorted[j].Time
		}
		if sorted[i].Tid != sorted[j].Tid {
			return sorted[i].Tid < sorted[j].Tid
		}
		return sorted[i].Oid < sorted[j].Oid
	})

	openLots := map[string]accounting.AverageLot{}
	spotLots := map[string]accounting.Lots{}
	out := make([]JournalEntry, 0, len(sorted))
	mode := journalMode(network)
	if mode != "live" && mode != "testnet" {
		return nil
	}

	seenFills := map[string]bool{}
	for _, f := range sorted {
		key := fmt.Sprintf("%s|%d|%d", f.Coin, f.Oid, f.Tid)
		if f.Tid > 0 && seenFills[key] {
			continue
		}
		seenFills[key] = true
		rawCoin := strings.ToUpper(strings.TrimSpace(f.Coin))
		if rawCoin == "" {
			continue
		}
		coin := rawCoin
		if mapped, ok := spotNames[rawCoin]; ok && mapped != "" {
			coin = mapped
		}
		px, _ := strconv.ParseFloat(strings.TrimSpace(f.Px), 64)
		sz, _ := strconv.ParseFloat(strings.TrimSpace(f.Sz), 64)
		closedPnL, _ := strconv.ParseFloat(strings.TrimSpace(f.ClosedPnl), 64)
		feeUSD := resolveHyperliquidFillFeeUSD(f, px)
		sz = math.Abs(sz)
		if px <= 0 || sz <= 0 || math.IsNaN(px+sz+feeUSD+closedPnL) || math.IsInf(px+sz+feeUSD+closedPnL, 0) {
			continue
		}
		tsMs := f.Time
		if tsMs <= 0 {
			tsMs = nowMs
		}

		// Handle Hyperliquid Spot FIFO round-trips (Dir: "Buy" / "Sell" or "@<idx>" / "BASE/USDC").
		if isHyperliquidSpotFill(f, coin) {
			dirLower := strings.ToLower(strings.TrimSpace(f.Dir))
			isBuy := dirLower == "buy" || (dirLower != "sell" && strings.EqualFold(strings.TrimSpace(f.Side), "B"))
			side := "SELL"
			if isBuy {
				side = "BUY"
			}
			book := spotLots[rawCoin]
			match := book.Apply(side, sz, px, feeUSD, tsMs, false)
			spotLots[rawCoin] = book
			if isBuy {
				continue
			}
			closedQty, entryPx, openMs, totalFee := match.Quantity, match.Entry, match.OpenedMS, match.Fees
			grossPnL := (px - entryPx) * closedQty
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
			outcome := classifyClosedOutcome(netPnL)
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|spot|%s|%d|%d", network, venueID, rawCoin, f.Oid, f.Tid)))
			out = append(out, JournalEntry{
				ID:         "hlsp_" + hex.EncodeToString(sum[:6]),
				CycleID:    "hl_spot_roundtrip",
				Seat:       SeatID("hyperliquid"),
				Source:     "hyperliquid",
				Venue:      "hyperliquid",
				Symbol:     coin,
				ScriptID:   "hyperliquid-spot",
				Side:       "BUY",
				Mode:       mode,
				Outcome:    outcome,
				Score:      8.0,
				EntryPrice: entryPx,
				ExitPrice:  px,
				Quantity:   closedQty,
				FeeUSD:     math.Round(totalFee*10000) / 10000,
				PnLUSD:     math.Round(netPnL*10000) / 10000,
				SetupTag:   "hyperliquid-spot",
				Reason:     nonEmpty(strings.TrimSpace(f.Dir), "Hyperliquid spot close"),
				CreatedAt:  openMs,
				ClosedAt:   tsMs,
				UpdatedAt:  tsMs,
			})
			continue
		}

		posSide, isOpen, isClose, isFlip := resolveHyperliquidFillAction(f)
		// Fallback check: non-zero ClosedPnl implies close even if Dir omitted.
		if !isClose && math.Abs(closedPnL) > 1e-6 {
			isClose = true
			if strings.EqualFold(f.Side, "B") {
				posSide = "SELL" // Bid closes Short
			} else {
				posSide = "BUY" // Ask closes Long
			}
		}

		lot := openLots[rawCoin]
		if isOpen && !isFlip {
			lot.Open(posSide, sz, px, feeUSD, tsMs)
			openLots[rawCoin] = lot
			continue
		}
		if isClose {
			match := lot.Close(posSide, sz, px, feeUSD, tsMs, isFlip)
			openLots[rawCoin] = lot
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

			netPnL := closedPnL - totalFee
			outcome := classifyClosedOutcome(netPnL)
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%d|%d", network, venueID, rawCoin, posSide, f.Oid, f.Tid)))
			id := "hlrt_" + hex.EncodeToString(sum[:6])
			out = append(out, JournalEntry{
				ID:         id,
				CycleID:    "hl_roundtrip",
				Seat:       SeatID("hyperliquid"),
				Source:     "hyperliquid",
				Venue:      "hyperliquid",
				Symbol:     coin,
				ScriptID:   "hyperliquid-perp",
				Side:       posSide,
				Mode:       mode,
				Outcome:    outcome,
				Score:      8.0,
				EntryPrice: entryPx,
				ExitPrice:  px,
				Quantity:   closedQty,
				FeeUSD:     math.Round(totalFee*10000) / 10000,
				PnLUSD:     math.Round(netPnL*10000) / 10000,
				SetupTag:   "hyperliquid",
				Reason:     nonEmpty(strings.TrimSpace(f.Dir), "Hyperliquid round-trip"),
				CreatedAt:  openMs,
				ClosedAt:   tsMs,
				UpdatedAt:  tsMs,
			})
		}
	}
	return out
}
