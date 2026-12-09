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
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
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
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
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
		if r.Method != http.MethodPatch {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimPrefix(rel, "journal/")
		var in desk.JournalAnnotateInput
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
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
				if p.Status != trade.StatusFilled && p.Status != trade.StatusCompleted && p.Status != trade.StatusTriggered && p.FilledQty <= 0 {
					continue
				}
				src := "trade"
				if strings.EqualFold(p.Venue, marketdata.VenueSolana) {
					src = "solana"
				} else if p.Simulated || strings.EqualFold(p.ExecutionMode, trade.ExecutionModePaper) {
					src = "paper"
				}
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
				pnl := p.RealizedPnLUSD
				if math.Abs(pnl) < 1e-6 && math.Abs(p.UnrealizedPnLUSD) > 1e-6 {
					pnl = p.UnrealizedPnLUSD
				}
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
					Mode:         nonEmpty(p.ExecutionMode, "paper"),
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

	// 2. Sync recent Hyperliquid fills from configured Hyperliquid API accounts (best-effort).
	if venues, vErr := s.ListVenueAccounts(ctx); vErr == nil {
		for _, v := range venues {
			if !strings.EqualFold(v.Venue, marketdata.VenueHyperliquid) {
				continue
			}
			fills, fErr := s.FetchVenueAccountFills(ctx, v.ID)
			if fErr != nil || len(fills) == 0 {
				continue
			}
			for _, f := range fills {
				px, _ := strconv.ParseFloat(strings.TrimSpace(f.Px), 64)
				sz, _ := strconv.ParseFloat(strings.TrimSpace(f.Sz), 64)
				pnl, _ := strconv.ParseFloat(strings.TrimSpace(f.ClosedPnl), 64)
				fee, _ := strconv.ParseFloat(strings.TrimSpace(f.Fee), 64)
				sz = math.Abs(sz)
				fee = math.Abs(fee)
				side := "BUY"
				if strings.EqualFold(f.Side, "A") || strings.Contains(strings.ToLower(f.Dir), "short") || strings.Contains(strings.ToLower(f.Dir), "sell") {
					side = "SELL"
				}
				outcome := desk.OutcomeClosedFlat
				if pnl > 0.0001 {
					outcome = desk.OutcomeClosedWin
				} else if pnl < -0.0001 {
					outcome = desk.OutcomeClosedLoss
				}
				riskUSD := math.Max(1.0, px*sz*0.02)
				pnlR := 0.0
				if riskUSD > 0 && math.Abs(pnl) > 0 {
					pnlR = pnl / riskUSD
				}
				sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%s|%s|%d", v.ID, f.Coin, f.Time, f.Px, f.Sz, f.Oid)))
				fillID := "hl_" + hex.EncodeToString(sum[:6])
				tsMs := f.Time
				if tsMs <= 0 {
					tsMs = nowMs
				}
				inserted, uErr := svc.UpsertExternalJournalEntry(ctx, desk.JournalEntry{
					ID:           fillID,
					CycleID:      "hl_fills",
					Seat:         desk.SeatID("hyperliquid"),
					Source:       "hyperliquid",
					Venue:        "hyperliquid",
					Symbol:       strings.ToUpper(strings.TrimSpace(f.Coin)),
					ScriptID:     "hyperliquid-fill",
					Side:         side,
					Mode:         nonEmpty(v.Network, "mainnet"),
					Outcome:      outcome,
					Score:        8.0,
					EntryPrice:   px,
					ExitPrice:    px,
					Quantity:     sz,
					RiskUSD:      riskUSD,
					FeeUSD:       fee,
					PnLUSD:       pnl,
					PnLR:         pnlR,
					ExpectedAvgR: pnlR,
					SetupTag:     "hyperliquid-fill",
					Reason:       nonEmpty(f.Dir, "Hyperliquid fill"),
					CreatedAt:    tsMs,
					UpdatedAt:    nowMs,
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
