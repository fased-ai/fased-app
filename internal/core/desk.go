package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
)

func (s *Store) deskService() (*desk.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.deskMu.Lock()
	if s.deskSvc != nil {
		svc := s.deskSvc
		s.deskMu.Unlock()
		return svc, nil
	}
	svc, err := desk.NewService(desk.Config{
		DataDir: s.dir,
		Now:     s.now,
	})
	if err != nil {
		s.deskMu.Unlock()
		return nil, err
	}
	s.deskSvc = svc
	s.deskMu.Unlock()
	return svc, nil
}

func (h *HTTPHandler) deskAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "desk", 180) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.deskService()
	if err != nil {
		writeError(w, 500, "journal service unavailable")
		return
	}

	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/desk/"), "/")
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	switch {
	case rel == "journal":
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 100, 500)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			items, err := svc.ListJournalFiltered(ctx, desk.JournalFilter{
				Symbol:  q.Get("symbol"),
				Outcome: q.Get("outcome"),
				Source:  q.Get("source"),
				Tag:     q.Get("tag"),
				Limit:   limit,
			})
			if err != nil {
				writeError(w, 500, "trade journal unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"journal": items, "count": len(items)})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in desk.JournalCreateInput
			if !httpapi.DecodeStrictJSON(w, r, 1024*1024, &in) {
				return
			}
			entry, err := svc.CreateJournalEntry(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 201, map[string]any{"entry": entry})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "journal/import":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in desk.JournalImportInput
		if !httpapi.DecodeStrictJSON(w, r, 1024*1024, &in) {
			return
		}
		res, iErr := svc.ImportJournalCSV(ctx, in)
		if iErr != nil {
			writeError(w, 400, iErr.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "journal/sync":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		syncRes, sErr := h.store.syncUnifiedJournal(ctx, svc)
		if sErr != nil {
			writeError(w, 500, sErr.Error())
			return
		}
		writeJSON(w, 200, syncRes)

	case strings.HasPrefix(rel, "journal/") && !strings.Contains(strings.TrimPrefix(rel, "journal/"), "/"):
		id := strings.TrimPrefix(rel, "journal/")
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in desk.JournalAnnotateInput
			if !httpapi.DecodeStrictJSON(w, r, 1024*1024, &in) {
				return
			}
			updated, uErr := svc.AnnotateJournalEntry(ctx, id, in)
			if uErr != nil {
				if errors.Is(uErr, desk.ErrNotFound) {
					writeError(w, 404, "journal entry not found")
					return
				}
				writeError(w, 400, uErr.Error())
				return
			}
			writeJSON(w, 200, updated)
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			if dErr := svc.DeleteJournalEntry(ctx, id); dErr != nil {
				if errors.Is(dErr, desk.ErrNotFound) {
					writeError(w, 404, "journal entry not found")
					return
				}
				writeError(w, 400, dErr.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "lessons":
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 50, 100)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			items, err := svc.ListLessons(ctx, limit)
			if err != nil {
				writeError(w, 500, "trading lessons unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"lessons": items, "count": len(items)})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in desk.LessonInput
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			saved, err := svc.SaveLesson(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "lessons/") && !strings.Contains(strings.TrimPrefix(rel, "lessons/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "lessons/")
		deleted, err := svc.DeleteLesson(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "lesson not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	default:
		writeError(w, 404, "unknown journal operation")
	}
}

func toolListDeskJournal(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Symbol  string `json:"symbol"`
		Outcome string `json:"outcome"`
		Limit   int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.deskService()
	if err != nil {
		return nil, err
	}
	items, err := svc.ListJournal(ctx, args.Symbol, args.Outcome, args.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"journal": items, "count": len(items)}, nil
}

func toolListDeskLessons(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Limit int `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	svc, err := s.deskService()
	if err != nil {
		return nil, err
	}
	items, err := svc.ListLessons(ctx, args.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"lessons": items, "count": len(items)}, nil
}

func (s *Store) syncUnifiedJournal(ctx context.Context, svc *desk.Service) (map[string]any, error) {
	if s == nil || svc == nil {
		return nil, errors.New("journal service unavailable")
	}
	nowMs := s.now().UTC().UnixMilli()
	synced := 0
	skipped := 0

	// 1. Sync filled/completed Trade Engine plans + closed unified paper positions.
	if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
			for _, pos := range snap.PaperPositions {
				if pos.Status == "open" || pos.Quantity <= 0 {
					continue
				}
				netPnL := pos.RealizedPnLUSD - pos.FeesUSD + pos.FundingUSD
				riskUSD := math.Max(1.0, pos.EntryPrice*pos.Quantity*0.02)
				if pos.StopPrice > 0 && pos.EntryPrice > 0 {
					riskUSD = math.Max(1.0, math.Abs(pos.EntryPrice-pos.StopPrice)*pos.Quantity)
				}
				pnlR := 0.0
				if riskUSD > 0 {
					pnlR = netPnL / riskUSD
				}
				outcome := desk.OutcomeClosedFlat
				if netPnL > 0.0001 {
					outcome = desk.OutcomeClosedWin
				} else if netPnL < -0.0001 {
					outcome = desk.OutcomeClosedLoss
				}
				createdMs := pos.OpenedAt
				if createdMs > 0 && createdMs < 1_000_000_000_000 {
					createdMs *= 1000
				}
				if createdMs <= 0 {
					createdMs = nowMs
				}
				updatedMs := pos.ClosedAt
				if updatedMs <= 0 {
					updatedMs = pos.UpdatedAt
				}
				if updatedMs > 0 && updatedMs < 1_000_000_000_000 {
					updatedMs *= 1000
				}
				if updatedMs <= 0 {
					updatedMs = nowMs
				}
				reason := "Paper position closed"
				if pos.Status == "liquidated" {
					reason = "Paper position liquidated"
				}
				inserted, uErr := svc.UpsertExternalJournalEntry(ctx, desk.JournalEntry{
					ID:           "paper_" + pos.ID,
					CycleID:      "paper_engine",
					TicketID:     pos.ID,
					Seat:         desk.SeatID("paper"),
					Source:       "paper",
					Venue:        pos.Venue,
					Symbol:       strings.ToUpper(pos.Symbol),
					ScriptID:     "paper",
					Side:         strings.ToUpper(pos.Side),
					Mode:         "paper",
					Outcome:      outcome,
					Score:        8.0,
					EntryPrice:   pos.EntryPrice,
					StopPrice:    pos.StopPrice,
					TargetPrice:  pos.TargetPrice,
					ExitPrice:    pos.MarkPrice,
					Quantity:     pos.Quantity,
					RiskUSD:      riskUSD,
					FeeUSD:       pos.FeesUSD,
					PnLUSD:       netPnL,
					PnLR:         pnlR,
					ExpectedAvgR: pnlR,
					SetupTag:     "paper",
					Reason:       reason,
					CreatedAt:    createdMs,
					ClosedAt:     updatedMs,
					UpdatedAt:    updatedMs,
				})
				if uErr != nil {
					skipped++
				} else if inserted {
					synced++
				} else {
					skipped++
				}
			}

			for _, p := range snap.Plans {
				// Avoid paper duplicates (already recorded cleanly via closed PaperPositions) and HL/Solana dupes (synced below).
				if p.Simulated || strings.EqualFold(p.ExecutionMode, trade.ExecutionModePaper) {
					continue
				}
				if strings.EqualFold(p.Venue, marketdata.VenueHyperliquid) || strings.EqualFold(p.Venue, marketdata.VenueSolana) {
					continue
				}
				if p.Status != trade.StatusFilled && p.Status != trade.StatusCompleted && p.Status != trade.StatusTriggered && p.FilledQty <= 0 {
					continue
				}
				src := "trade"
				entryPx := p.AvgFillPrice
				if entryPx <= 0 {
					entryPx = p.EntryPrice
				}
				qty := p.FilledQty
				if qty <= 0 {
					qty = p.Quantity
				}
				riskUSD := math.Abs(entryPx-p.StopPrice) * qty
				if riskUSD == 0 && entryPx > 0 && qty > 0 {
					riskUSD = math.Max(1.0, entryPx*qty*0.02)
				}
				pnl := p.RealizedPnLUSD - p.FeeUSD
				pnlR := 0.0
				if riskUSD > 0 && math.Abs(pnl) > 0 {
					pnlR = pnl / riskUSD
				}
				outcome := desk.OutcomeClosedFlat
				if pnl > 0.0001 {
					outcome = desk.OutcomeClosedWin
				} else if pnl < -0.0001 {
					outcome = desk.OutcomeClosedLoss
				}
				createdMs := p.CreatedAt
				if createdMs > 0 && createdMs < 1_000_000_000_000 {
					createdMs *= 1000
				}
				if createdMs <= 0 {
					createdMs = nowMs
				}
				updatedMs := p.UpdatedAt
				if updatedMs > 0 && updatedMs < 1_000_000_000_000 {
					updatedMs *= 1000
				}
				if updatedMs <= 0 {
					updatedMs = nowMs
				}
				setup := p.Strategy
				if setup == "" {
					setup = "trade"
				}
				inserted, uErr := svc.UpsertExternalJournalEntry(ctx, desk.JournalEntry{
					ID:           "trd_" + p.ID,
					CycleID:      nonEmpty(p.BotID, "trade_sync"),
					TicketID:     p.ID,
					Seat:         desk.SeatID(src),
					Source:       src,
					Venue:        p.Venue,
					Symbol:       strings.ToUpper(p.Symbol),
					ScriptID:     setup,
					Side:         strings.ToUpper(p.Side),
					Mode:         nonEmpty(p.ExecutionMode, "live"),
					Outcome:      outcome,
					Score:        8.0,
					EntryPrice:   entryPx,
					StopPrice:    p.StopPrice,
					TargetPrice:  p.TargetPrice,
					ExitPrice:    entryPx,
					Quantity:     qty,
					RiskUSD:      riskUSD,
					FeeUSD:       p.FeeUSD,
					PnLUSD:       pnl,
					PnLR:         pnlR,
					ExpectedAvgR: pnlR,
					SetupTag:     setup,
					Reason:       nonEmpty(p.AgentNote, strings.ToUpper(p.Strategy)),
					CreatedAt:    createdMs,
					ClosedAt:     updatedMs,
					UpdatedAt:    updatedMs,
				})
				if uErr != nil {
					skipped++
				} else if inserted {
					synced++
				} else {
					skipped++
				}
			}
		}
	}

	// 2. Sync round-trip matched Hyperliquid fills (true fee-adjusted Net PnL + accurate LONG/SHORT side).
	if venues, vErr := s.ListVenueAccounts(ctx); vErr == nil {
		for _, v := range venues {
			if !strings.EqualFold(v.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(v.Venue, marketdata.VenueHyperliquidTestnet) {
				continue
			}
			fills, fErr := s.FetchVenueAccountFills(ctx, v.ID)
			if fErr != nil || len(fills) == 0 {
				continue
			}
			entries := matchHyperliquidRoundTrips(v.ID, v.Network, fills, nowMs)
			for _, je := range entries {
				inserted, uErr := svc.UpsertExternalJournalEntry(ctx, je)
				if uErr != nil {
					skipped++
				} else if inserted {
					synced++
				} else {
					skipped++
				}
			}
		}
	}

	// 3. Sync confirmed on-chain Solana DEX swaps from zero-RPC Custody V2 ledger & tx_cache.
	solEntries := s.collectSolanaSwapJournalEntries(ctx, nowMs)
	for _, je := range solEntries {
		inserted, uErr := svc.UpsertExternalJournalEntry(ctx, je)
		if uErr != nil {
			skipped++
		} else if inserted {
			synced++
		} else {
			skipped++
		}
	}

	items, err := svc.ListJournalFiltered(ctx, desk.JournalFilter{Limit: 250})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"synced":  synced,
		"skipped": skipped,
		"total":   len(items),
		"journal": items,
	}, nil
}

type hlPositionLot struct {
	side        string // "BUY" | "SELL"
	qty         float64
	avgEntryPx  float64
	entryFeeUSD float64
	openTimeMs  int64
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

func matchHyperliquidRoundTrips(venueID, network string, fills []hyperliquid.UserFill, nowMs int64) []desk.JournalEntry {
	sorted := append([]hyperliquid.UserFill(nil), fills...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Time != sorted[j].Time {
			return sorted[i].Time < sorted[j].Time
		}
		return sorted[i].Oid < sorted[j].Oid
	})

	openLots := map[string]*hlPositionLot{}
	out := make([]desk.JournalEntry, 0, len(sorted))
	mode := nonEmpty(strings.TrimSpace(network), "mainnet")

	for _, f := range sorted {
		coin := strings.ToUpper(strings.TrimSpace(f.Coin))
		if coin == "" {
			continue
		}
		px, _ := strconv.ParseFloat(strings.TrimSpace(f.Px), 64)
		sz, _ := strconv.ParseFloat(strings.TrimSpace(f.Sz), 64)
		closedPnL, _ := strconv.ParseFloat(strings.TrimSpace(f.ClosedPnl), 64)
		fee, _ := strconv.ParseFloat(strings.TrimSpace(f.Fee), 64)
		sz = math.Abs(sz)
		if px <= 0 || sz <= 0 {
			continue
		}
		tsMs := f.Time
		if tsMs <= 0 {
			tsMs = nowMs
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

		lot := openLots[coin]
		if isOpen && !isFlip {
			if lot == nil || lot.side != posSide || lot.qty <= 1e-12 {
				openLots[coin] = &hlPositionLot{
					side:        posSide,
					qty:         sz,
					avgEntryPx:  px,
					entryFeeUSD: fee,
					openTimeMs:  tsMs,
				}
			} else {
				totalQty := lot.qty + sz
				lot.avgEntryPx = (lot.avgEntryPx*lot.qty + px*sz) / totalQty
				lot.qty = totalQty
				lot.entryFeeUSD += fee
			}
			continue
		}

		if isClose {
			closedQty := sz
			entryPx := px
			allocEntryFee := 0.0
			openMs := tsMs

			if lot != nil && lot.qty > 1e-12 {
				take := sz
				if isFlip && take > lot.qty {
					take = lot.qty
				}
				closedQty = take
				entryPx = lot.avgEntryPx
				openMs = lot.openTimeMs
				frac := math.Min(1.0, take/lot.qty)
				allocEntryFee = lot.entryFeeUSD * frac
				lot.qty -= take
				lot.entryFeeUSD -= allocEntryFee
				if lot.qty <= 1e-9 {
					delete(openLots, coin)
				}
				if isFlip && sz > take+1e-9 {
					rem := sz - take
					newSide := "SELL"
					if posSide == "SELL" {
						newSide = "BUY"
					}
					openLots[coin] = &hlPositionLot{
						side:        newSide,
						qty:         rem,
						avgEntryPx:  px,
						entryFeeUSD: fee * (rem / sz),
						openTimeMs:  tsMs,
					}
					fee *= (take / sz)
				}
			} else if closedQty > 0 && math.Abs(closedPnL) > 1e-6 {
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

			totalFee := allocEntryFee + fee // Signed: positive = fee paid, negative = maker rebate.
			netPnL := closedPnL - totalFee
			riskUSD := math.Max(1.0, entryPx*closedQty*0.02)
			pnlR := netPnL / riskUSD
			outcome := desk.OutcomeClosedFlat
			if netPnL > 0.0001 {
				outcome = desk.OutcomeClosedWin
			} else if netPnL < -0.0001 {
				outcome = desk.OutcomeClosedLoss
			}
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%d|%.8f", venueID, coin, posSide, tsMs, f.Oid, closedQty)))
			id := "hlrt_" + hex.EncodeToString(sum[:6])
			out = append(out, desk.JournalEntry{
				ID:           id,
				CycleID:      "hl_roundtrip",
				Seat:         desk.SeatID("hyperliquid"),
				Source:       "hyperliquid",
				Venue:        "hyperliquid",
				Symbol:       coin,
				ScriptID:     "hyperliquid-perp",
				Side:         posSide,
				Mode:         mode,
				Outcome:      outcome,
				Score:        8.0,
				EntryPrice:   entryPx,
				ExitPrice:    px,
				Quantity:     closedQty,
				RiskUSD:      riskUSD,
				FeeUSD:       math.Round(totalFee*10000) / 10000,
				PnLUSD:       math.Round(netPnL*10000) / 10000,
				PnLR:         math.Round(pnlR*100) / 100,
				ExpectedAvgR: math.Round(pnlR*100) / 100,
				SetupTag:     "hyperliquid",
				Reason:       nonEmpty(strings.TrimSpace(f.Dir), "Hyperliquid round-trip"),
				CreatedAt:    openMs,
				ClosedAt:     tsMs,
				UpdatedAt:    tsMs,
			})
		}
	}
	return out
}

func (s *Store) collectSolanaSwapJournalEntries(ctx context.Context, nowMs int64) []desk.JournalEntry {
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return nil
	}
	wallets, err := cs.ListWallets(ctx)
	if err != nil || len(wallets) == 0 {
		return nil
	}

	var out []desk.JournalEntry
	for _, w := range wallets {
		ledger, lErr := cs.ListLedgerEntries(ctx, w.ID, 500, 0, "")
		if lErr != nil {
			continue
		}
		cachedTxs, _ := cs.ListCachedWalletHistory(ctx, w.ID, 500)
		mintSet := map[string]bool{}
		for _, e := range ledger {
			if e.State != custody.LedgerConfirmed {
				continue
			}
			opLower := strings.ToLower(strings.TrimSpace(e.Operation))
			if !strings.Contains(opLower, "swap") && e.Operation != "jupiter.triggerV1" && e.Operation != "jupiter.recurringV1" {
				continue
			}
			if m := strings.TrimSpace(e.Mint); m != "" && !isSolanaStableMint(m) {
				mintSet[m] = true
			}
			if m := strings.TrimSpace(e.OutputMint); m != "" && !isSolanaStableMint(m) {
				mintSet[m] = true
			}
		}
		for _, rec := range cachedTxs {
			if rec.Status != "confirmed" || rec.Direction != "swap" {
				continue
			}
			for _, td := range rec.TokenDeltas {
				if m := strings.TrimSpace(td.Mint); m != "" && !isSolanaStableMint(m) {
					mintSet[m] = true
				}
			}
		}
		if len(mintSet) == 0 {
			continue
		}
		mints := make([]string, 0, len(mintSet))
		for m := range mintSet {
			mints = append(mints, m)
		}
		sort.Strings(mints)
		var metas map[string]soltokens.TokenMeta
		if eng, eErr := s.solTokens(); eErr == nil && eng != nil {
			metas = eng.LookupMints(ctx, mints, nil)
		}

		for _, mint := range mints {
			var dec uint8 = 6
			sym := shortMintLabel(mint)
			if mint == onchain.SOL {
				dec = 9
				sym = "SOL"
			}
			if m, ok := metas[mint]; ok {
				if m.Decimals > 0 {
					dec = m.Decimals
				}
				if m.Symbol != "" {
					sym = strings.ToUpper(m.Symbol)
				}
			}
			calc := computeConfirmedSolanaMarkers(mint, w.ID, dec, ledger, cachedTxs, 0)
			if len(calc.Markers) == 0 {
				continue
			}
			markers := append([]SolanaSwapMarker(nil), calc.Markers...)
			sort.SliceStable(markers, func(i, j int) bool {
				return markers[i].Time < markers[j].Time
			})
			var invQty, invCostUSD float64
			for _, mk := range markers {
				if mk.AmountToken <= 0 {
					continue
				}
				tsMs := mk.Time * 1000
				if mk.Time > 1_000_000_000_000 {
					tsMs = mk.Time
				}
				if tsMs <= 0 {
					tsMs = nowMs
				}
				if mk.Side == "buy" {
					invQty += mk.AmountToken
					invCostUSD += mk.ValueUSD
					continue
				}
				// Confirmed sell against running average cost basis emits a realized Solana swap trade.
				avgEntryPx := mk.PriceUSD
				if invQty > 1e-12 && invCostUSD > 0 {
					avgCost := invCostUSD / invQty
					if avgCost > 0 {
						avgEntryPx = avgCost
					}
					sellQty := math.Min(mk.AmountToken, invQty)
					invQty -= sellQty
					invCostUSD -= avgCost * sellQty
					if invQty <= 1e-12 {
						invQty, invCostUSD = 0, 0
					}
				}
				exitPx := mk.PriceUSD
				if exitPx <= 0 && mk.ValueUSD > 0 && mk.AmountToken > 0 {
					exitPx = mk.ValueUSD / mk.AmountToken
				}
				pnlUSD := (exitPx - avgEntryPx) * mk.AmountToken
				outcome := desk.OutcomeClosedFlat
				if pnlUSD > 0.0001 {
					outcome = desk.OutcomeClosedWin
				} else if pnlUSD < -0.0001 {
					outcome = desk.OutcomeClosedLoss
				}
				riskUSD := math.Max(1.0, avgEntryPx*mk.AmountToken*0.05)
				pnlR := pnlUSD / riskUSD
				sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%.8f", w.ID, mint, mk.TxSignature, mk.Time, mk.AmountToken)))
				out = append(out, desk.JournalEntry{
					ID:           "sol_" + hex.EncodeToString(sum[:6]),
					CycleID:      "solana_swaps",
					TicketID:     mk.TxSignature,
					Seat:         desk.SeatID("solana"),
					Source:       "solana",
					Venue:        "solana",
					Symbol:       sym,
					ScriptID:     nonEmpty(mk.Source, "jupiter-swap"),
					Side:         "BUY",
					Mode:         "live",
					Outcome:      outcome,
					Score:        8.0,
					EntryPrice:   avgEntryPx,
					ExitPrice:    exitPx,
					Quantity:     mk.AmountToken,
					RiskUSD:      riskUSD,
					PnLUSD:       math.Round(pnlUSD*10000) / 10000,
					PnLR:         math.Round(pnlR*100) / 100,
					ExpectedAvgR: math.Round(pnlR*100) / 100,
					SetupTag:     "solana-swap",
					Reason:       "On-chain Solana swap close",
					CreatedAt:    tsMs,
					ClosedAt:     tsMs,
					UpdatedAt:    tsMs,
				})
			}
		}
	}
	return out
}

func shortMintLabel(mint string) string {
	m := strings.TrimSpace(mint)
	if len(m) <= 8 {
		return strings.ToUpper(m)
	}
	return m[:4] + "…" + m[len(m)-4:]
}
