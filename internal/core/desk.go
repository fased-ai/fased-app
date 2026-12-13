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
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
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
			limit, err := queryPositiveInt(q.Get("limit"), 250, 2500)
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

	case rel == "ideas":
		switch r.Method {
		case http.MethodGet:
			limit, err := queryPositiveInt(q.Get("limit"), 100, 500)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			items, err := svc.ListIdeas(ctx, q.Get("status"), q.Get("symbol"), limit)
			if err != nil {
				writeError(w, 500, "trade ideas unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"ideas": items, "count": len(items)})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in desk.IdeaInput
			if !httpapi.DecodeStrictJSON(w, r, 1024*1024, &in) {
				return
			}
			saved, err := svc.SaveIdea(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, saved)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "ideas/") && !strings.Contains(strings.TrimPrefix(rel, "ideas/"), "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "ideas/")
		deleted, err := svc.DeleteIdea(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "idea not found")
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

	// 1. Sync filled/completed Trade Engine plans + all closed unified paper positions (up to 2500, no 100-row snapshot truncation).
	if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
		if paperPositions, pErr := ts.ListPaperPositions(ctx, "", 2500); pErr == nil {
			for _, pos := range paperPositions {
				if pos.Status == "open" || pos.Quantity <= 0 {
					continue
				}
				netPnL := pos.RealizedPnLUSD - pos.FeesUSD + pos.FundingUSD
				stopPx := pos.InitialStopPrice
				if stopPx <= 0 {
					stopPx = pos.StopPrice
				}
				initialRiskUSD := pos.InitialRiskUSD
				if initialRiskUSD <= 0 && stopPx > 0 && pos.EntryPrice > 0 {
					initialRiskUSD = math.Abs(pos.EntryPrice-stopPx) * pos.Quantity
				}
				initialRiskUSD = math.Round(initialRiskUSD*100) / 100
				pnlR := 0.0
				if initialRiskUSD > 0 {
					pnlR = math.Round((netPnL/initialRiskUSD)*100) / 100
				}
				maeUSD, mfeUSD := trade.PaperPositionExcursionUSD(pos, pos.Quantity)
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
				venue := strings.TrimSpace(pos.Venue)
				if venue == "" || strings.EqualFold(venue, "paper") {
					venue = marketdata.VenueHyperliquid
				}
				sym := strings.TrimSpace(pos.Symbol)
				if !strings.EqualFold(venue, marketdata.VenueSolana) {
					sym = strings.ToUpper(sym)
				}
				reason := "Paper position closed"
				if pos.Status == "liquidated" {
					reason = "Paper position liquidated"
				}
				inserted, uErr := svc.UpsertExternalJournalEntry(ctx, desk.JournalEntry{
					ID:             "paper_" + pos.ID,
					CycleID:        "paper_engine",
					TicketID:       pos.ID,
					Seat:           desk.SeatID("paper"),
					Source:         "paper",
					Venue:          venue,
					Symbol:         sym,
					ScriptID:       "paper",
					Side:           strings.ToUpper(pos.Side),
					Mode:           "paper",
					Outcome:        outcome,
					Score:          8.0,
					EntryPrice:     pos.EntryPrice,
					StopPrice:      stopPx,
					TargetPrice:    pos.TargetPrice,
					ExitPrice:      pos.MarkPrice,
					Quantity:       pos.Quantity,
					InitialRiskUSD: initialRiskUSD,
					RiskUSD:        initialRiskUSD,
					FeeUSD:         pos.FeesUSD,
					PnLUSD:         math.Round(netPnL*100) / 100,
					PnLR:           pnlR,
					MAEUSD:         maeUSD,
					MFEUSD:         mfeUSD,
					ExpectedAvgR:   pnlR,
					SetupTag:       "paper",
					Reason:         reason,
					CreatedAt:      createdMs,
					ClosedAt:       updatedMs,
					UpdatedAt:      updatedMs,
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

		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
			for _, p := range snap.Plans {
				// Avoid paper duplicates (already recorded cleanly via closed PaperPositions) and HL/Solana dupes (synced below).
				if p.Simulated || strings.EqualFold(p.ExecutionMode, trade.ExecutionModePaper) {
					continue
				}
				if strings.EqualFold(p.Venue, marketdata.VenueHyperliquid) || strings.EqualFold(p.Venue, marketdata.VenueHyperliquidTestnet) || strings.EqualFold(p.Venue, marketdata.VenueLighter) || strings.EqualFold(p.Venue, marketdata.VenueLighterTestnet) || strings.EqualFold(p.Venue, marketdata.VenueSolana) {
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
				initialRiskUSD := 0.0
				if p.StopPrice > 0 && entryPx > 0 && qty > 0 {
					initialRiskUSD = math.Round(math.Abs(entryPx-p.StopPrice)*qty*100) / 100
				}
				pnl := p.RealizedPnLUSD - p.FeeUSD
				pnlR := 0.0
				if initialRiskUSD > 0 {
					pnlR = math.Round((pnl/initialRiskUSD)*100) / 100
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
					ID:             "trd_" + p.ID,
					CycleID:        nonEmpty(p.BotID, "trade_sync"),
					TicketID:       p.ID,
					Seat:           desk.SeatID(src),
					Source:         src,
					Venue:          p.Venue,
					Symbol:         strings.ToUpper(p.Symbol),
					ScriptID:       setup,
					Side:           strings.ToUpper(p.Side),
					Mode:           nonEmpty(p.ExecutionMode, "live"),
					Outcome:        outcome,
					Score:          8.0,
					EntryPrice:     entryPx,
					StopPrice:      p.StopPrice,
					TargetPrice:    p.TargetPrice,
					Quantity:       qty,
					InitialRiskUSD: initialRiskUSD,
					RiskUSD:        initialRiskUSD,
					FeeUSD:         p.FeeUSD,
					PnLUSD:         math.Round(pnl*100) / 100,
					PnLR:           pnlR,
					ExpectedAvgR:   pnlR,
					SetupTag:       setup,
					Reason:         nonEmpty(p.AgentNote, strings.ToUpper(p.Strategy)),
					CreatedAt:      createdMs,
					ClosedAt:       updatedMs,
					UpdatedAt:      updatedMs,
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

	// 2. Sync round-trip matched Hyperliquid & Lighter fills (Mainnet + Testnet, FIFO Perp + Spot, candle MAE/MFE).
	if venues, vErr := s.ListVenueAccounts(ctx); vErr == nil {
		for _, v := range venues {
			if strings.EqualFold(v.Venue, marketdata.VenueHyperliquid) || strings.EqualFold(v.Venue, marketdata.VenueHyperliquidTestnet) {
				hlSynced, hlSkipped := s.syncHyperliquidVenueAccountToJournal(ctx, svc, v.ID, v.Network, nowMs)
				synced += hlSynced
				skipped += hlSkipped
				continue
			}
			if strings.EqualFold(v.Venue, marketdata.VenueLighter) || strings.EqualFold(v.Venue, marketdata.VenueLighterTestnet) || v.AccountType == "lighter_api" {
				if rec, rErr := s.loadVenueAccountRecord(v.ID); rErr == nil {
					ltSynced, ltSkipped := s.syncLighterVenueAccountToJournal(ctx, svc, rec, nowMs)
					synced += ltSynced
					skipped += ltSkipped
				}
			}
		}
	}

	// 3. Sync confirmed on-chain Solana DEX swaps (FIFO buy-lot timestamps, real lamport fees, candle MAE/MFE).
	solEntries, solMintByID := s.collectSolanaSwapJournalEntries(ctx, nowMs)
	s.enrichJournalEntriesWithCandleExcursion(ctx, solEntries, solMintByID)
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

	// 4. Sync Polymarket CLOB V2 closed trade round-trips (Data API v2 FIFO matched per tokenId).
	for _, je := range s.collectPolymarketJournalEntries(ctx, nowMs) {
		inserted, uErr := svc.UpsertExternalJournalEntry(ctx, je)
		if uErr != nil || !inserted {
			skipped++
		} else {
			synced++
		}
	}

	items, err := svc.ListJournalFiltered(ctx, desk.JournalFilter{Limit: 2500})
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

func (s *Store) syncHyperliquidAddressJournal(ctx context.Context, network, userAddr string) error {
	if s == nil || strings.TrimSpace(userAddr) == "" {
		return nil
	}
	svc, err := s.deskService()
	if err != nil || svc == nil {
		return err
	}
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" {
		netName = "mainnet"
	}
	nowMs := s.now().UTC().UnixMilli()
	// Match against configured HL venue accounts first so IDs stay consistent with manual sync.
	if venues, vErr := s.ListVenueAccounts(ctx); vErr == nil {
		for _, v := range venues {
			if !strings.EqualFold(v.Venue, marketdata.VenueHyperliquid) && !strings.EqualFold(v.Venue, marketdata.VenueHyperliquidTestnet) {
				continue
			}
			vNet := strings.ToLower(strings.TrimSpace(v.Network))
			if vNet != "testnet" {
				vNet = "mainnet"
			}
			if vNet != netName {
				continue
			}
			if strings.EqualFold(v.MainAddress, userAddr) || strings.EqualFold(v.VaultAddress, userAddr) || strings.EqualFold(v.AgentAddress, userAddr) {
				s.syncHyperliquidVenueAccountToJournal(ctx, svc, v.ID, netName, nowMs)
				return nil
			}
		}
	}
	cli, cErr := s.hyperliquidInfoClient(netName)
	if cErr != nil || cli == nil {
		return cErr
	}
	startMs := nowMs - 180*24*int64(time.Hour/time.Millisecond)
	fills, fErr := cli.FetchUserFillsByTime(ctx, userAddr, startMs, 0)
	if fErr != nil || len(fills) == 0 {
		fills, fErr = cli.FetchUserFills(ctx, userAddr)
		if fErr != nil || len(fills) == 0 {
			return fErr
		}
	}
	spotNames := loadHyperliquidSpotNames(ctx, cli)
	entries := matchHyperliquidRoundTrips(strings.ToLower(userAddr), netName, fills, spotNames, nowMs)
	s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
	for _, je := range entries {
		_, _ = svc.UpsertExternalJournalEntry(ctx, je)
	}
	return nil
}

func loadHyperliquidSpotNames(ctx context.Context, cli *hyperliquid.Client) map[string]string {
	if cli == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	snap, err := cli.FetchAllMarkets(cctx)
	if err != nil {
		return nil
	}
	out := make(map[string]string, 64)
	for _, m := range snap.Markets {
		if m.IsSpot && strings.TrimSpace(m.CoinID) != "" && strings.TrimSpace(m.Symbol) != "" {
			out[strings.ToUpper(strings.TrimSpace(m.CoinID))] = strings.ToUpper(strings.TrimSpace(m.Symbol))
		}
	}
	return out
}

func (s *Store) syncHyperliquidVenueAccountToJournal(ctx context.Context, svc *desk.Service, venueID, network string, nowMs int64) (int, int) {
	synced, skipped := 0, 0
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" {
		netName = "mainnet"
	}
	upsertBatch := func(entries []desk.JournalEntry) {
		s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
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

	if s.providerFixture && s.stage4HyperliquidClient(netName) == nil {
		fills, fErr := s.FetchVenueAccountFills(ctx, venueID)
		if fErr == nil && len(fills) > 0 {
			upsertBatch(matchHyperliquidRoundTrips(venueID, netName, fills, nil, nowMs))
		}
		return synced, skipped
	}

	rec, rErr := s.loadVenueAccountRecord(venueID)
	if rErr != nil || rec.AccountType != "hyperliquid_api" {
		return 0, 0
	}
	queryAddr, qErr := s.resolveHyperliquidReadAddress(ctx, rec, "")
	if qErr != nil {
		return 0, 0
	}
	cli, cErr := s.hyperliquidInfoClient(netName)
	if cErr != nil || cli == nil {
		return 0, 0
	}
	spotNames := loadHyperliquidSpotNames(ctx, cli)
	startMs := nowMs - 180*24*int64(time.Hour/time.Millisecond)

	fetchAddrFills := func(addr string) []hyperliquid.UserFill {
		fills, fErr := cli.FetchUserFillsByTime(ctx, addr, startMs, 0)
		if fErr != nil {
			fills, fErr = cli.FetchUserFills(ctx, addr)
		}
		if fErr != nil {
			return nil
		}
		return fills
	}

	if fills := fetchAddrFills(queryAddr); len(fills) > 0 {
		upsertBatch(matchHyperliquidRoundTrips(venueID, netName, fills, spotNames, nowMs))
	}

	// Best-effort subaccount fill discovery (when main address owns HL subaccounts).
	mainAddr := strings.TrimSpace(rec.MainAddress)
	if mainAddr != "" {
		subCtx, subCancel := context.WithTimeout(ctx, 4*time.Second)
		subs, sErr := cli.FetchSubAccounts(subCtx, mainAddr)
		subCancel()
		if sErr == nil {
			seenAddr := map[string]bool{strings.ToLower(queryAddr): true}
			for _, sub := range subs {
				subAddr := strings.TrimSpace(sub.SubAccountUser)
				if subAddr == "" || seenAddr[strings.ToLower(subAddr)] {
					continue
				}
				seenAddr[strings.ToLower(subAddr)] = true
				if subFills := fetchAddrFills(subAddr); len(subFills) > 0 {
					upsertBatch(matchHyperliquidRoundTrips(venueID+":"+strings.ToLower(subAddr), netName, subFills, spotNames, nowMs))
				}
			}
		}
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

type hlSpotLot struct {
	qty        float64
	px         float64
	feeUSD     float64
	openTimeMs int64
}

func matchHyperliquidRoundTrips(venueID, network string, fills []hyperliquid.UserFill, spotNames map[string]string, nowMs int64) []desk.JournalEntry {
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

	openLots := map[string]*hlPositionLot{}
	spotLots := map[string][]hlSpotLot{}
	out := make([]desk.JournalEntry, 0, len(sorted))
	mode := nonEmpty(strings.TrimSpace(network), "mainnet")

	for _, f := range sorted {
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
		if px <= 0 || sz <= 0 {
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
			if isBuy {
				spotLots[coin] = append(spotLots[coin], hlSpotLot{
					qty:        sz,
					px:         px,
					feeUSD:     feeUSD,
					openTimeMs: tsMs,
				})
				continue
			}
			// Spot sell: match against FIFO buy lots.
			lots := spotLots[coin]
			rem := sz
			var matchedQty, entryNotional, allocBuyFee float64
			var openMs int64
			for rem > 1e-12 && len(lots) > 0 {
				take := math.Min(rem, lots[0].qty)
				frac := 1.0
				if lots[0].qty > 0 {
					frac = take / lots[0].qty
				}
				matchedQty += take
				entryNotional += take * lots[0].px
				allocBuyFee += lots[0].feeUSD * frac
				if openMs == 0 || (lots[0].openTimeMs > 0 && lots[0].openTimeMs < openMs) {
					openMs = lots[0].openTimeMs
				}
				lots[0].feeUSD -= lots[0].feeUSD * frac
				lots[0].qty -= take
				rem -= take
				if lots[0].qty <= 1e-12 {
					lots = lots[1:]
				}
			}
			spotLots[coin] = lots
			if openMs <= 0 {
				openMs = tsMs
			}
			closedQty := sz
			entryPx := px
			if matchedQty > 1e-12 {
				closedQty = matchedQty
				entryPx = entryNotional / matchedQty
			} else if math.Abs(closedPnL) > 1e-6 {
				cand := px - (closedPnL / sz)
				if cand > 0 {
					entryPx = cand
				}
			}
			totalFee := allocBuyFee + feeUSD
			grossPnL := (px - entryPx) * closedQty
			if matchedQty <= 1e-12 && math.Abs(closedPnL) > 1e-6 {
				grossPnL = closedPnL
			}
			netPnL := grossPnL - totalFee
			outcome := desk.OutcomeClosedFlat
			if netPnL > 0.0001 {
				outcome = desk.OutcomeClosedWin
			} else if netPnL < -0.0001 {
				outcome = desk.OutcomeClosedLoss
			}
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|spot|%s|%d|%d|%d|%.8f", venueID, coin, tsMs, f.Oid, f.Tid, closedQty)))
			out = append(out, desk.JournalEntry{
				ID:         "hlsp_" + hex.EncodeToString(sum[:6]),
				CycleID:    "hl_spot_roundtrip",
				Seat:       desk.SeatID("hyperliquid"),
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

		lot := openLots[coin]
		if isOpen && !isFlip {
			if lot == nil || lot.side != posSide || lot.qty <= 1e-12 {
				openLots[coin] = &hlPositionLot{
					side:        posSide,
					qty:         sz,
					avgEntryPx:  px,
					entryFeeUSD: feeUSD,
					openTimeMs:  tsMs,
				}
			} else {
				totalQty := lot.qty + sz
				lot.avgEntryPx = (lot.avgEntryPx*lot.qty + px*sz) / totalQty
				lot.qty = totalQty
				lot.entryFeeUSD += feeUSD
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
						entryFeeUSD: feeUSD * (rem / sz),
						openTimeMs:  tsMs,
					}
					feeUSD *= (take / sz)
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

			totalFee := allocEntryFee + feeUSD // Signed: positive = fee paid, negative = maker rebate.
			netPnL := closedPnL - totalFee
			outcome := desk.OutcomeClosedFlat
			if netPnL > 0.0001 {
				outcome = desk.OutcomeClosedWin
			} else if netPnL < -0.0001 {
				outcome = desk.OutcomeClosedLoss
			}
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%d|%d|%.8f", venueID, coin, posSide, tsMs, f.Oid, f.Tid, closedQty)))
			id := "hlrt_" + hex.EncodeToString(sum[:6])
			out = append(out, desk.JournalEntry{
				ID:         id,
				CycleID:    "hl_roundtrip",
				Seat:       desk.SeatID("hyperliquid"),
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

func (s *Store) enrichJournalEntriesWithCandleExcursion(ctx context.Context, entries []desk.JournalEntry, symbolOverrideByID map[string]string) {
	if s == nil || len(entries) == 0 {
		return
	}
	md, err := s.marketDataService()
	if err != nil || md == nil {
		return
	}
	type cacheKey struct {
		venue    string
		symbol   string
		interval string
		fromSec  int64
		toSec    int64
	}
	candleCache := make(map[cacheKey][]marketdata.Candle, 16)
	const maxLookups = 40
	lookups := 0

	for i := range entries {
		e := &entries[i]
		if e.MAEUSD > 0 || e.MFEUSD > 0 || e.EntryPrice <= 0 || e.Quantity <= 0 || e.CreatedAt <= 0 || e.ClosedAt <= e.CreatedAt {
			continue
		}
		if lookups >= maxLookups {
			break
		}
		venue := strings.ToLower(strings.TrimSpace(e.Venue))
		if venue == "" || venue == "paper" {
			venue = marketdata.VenueHyperliquid
		}
		sym := e.Symbol
		if override, ok := symbolOverrideByID[e.ID]; ok && override != "" {
			sym = override
		}
		openSec := e.CreatedAt / 1000
		closeSec := e.ClosedAt / 1000
		durSec := closeSec - openSec
		if durSec <= 0 {
			continue
		}
		interval := "1m"
		stepSec := int64(60)
		if durSec > 72*3600 {
			interval = "1h"
			stepSec = 3600
		} else if durSec > 6*3600 {
			interval = "15m"
			stepSec = 900
		}
		fromSec := (openSec / stepSec) * stepSec
		toSec := ((closeSec / stepSec) + 1) * stepSec
		ck := cacheKey{venue: venue, symbol: sym, interval: interval, fromSec: fromSec, toSec: toSec}
		bars, cached := candleCache[ck]
		if !cached {
			lookups++
			qCtx, qCancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			series, qErr := md.GetCandlesWithOptions(qCtx, marketdata.CandleQuery{
				Venue:    venue,
				Symbol:   sym,
				Interval: interval,
				Limit:    400,
				FromSec:  fromSec,
				ToSec:    toSec,
			})
			qCancel()
			if qErr != nil || len(series.Candles) == 0 {
				candleCache[ck] = nil
				continue
			}
			bars = series.Candles
			candleCache[ck] = bars
		}
		if len(bars) == 0 {
			continue
		}
		maxHigh := e.EntryPrice
		minLow := e.EntryPrice
		if e.ExitPrice > 0 {
			if e.ExitPrice > maxHigh {
				maxHigh = e.ExitPrice
			}
			if e.ExitPrice < minLow {
				minLow = e.ExitPrice
			}
		}
		matchedBars := 0
		for _, b := range bars {
			if b.Time < fromSec-stepSec || b.Time > toSec+stepSec {
				continue
			}
			matchedBars++
			if b.High > maxHigh {
				maxHigh = b.High
			}
			if b.Low > 0 && b.Low < minLow {
				minLow = b.Low
			}
		}
		if matchedBars == 0 {
			continue
		}
		if strings.EqualFold(e.Side, "SELL") || strings.EqualFold(e.Side, "SHORT") {
			e.MFEUSD = math.Round(math.Max(0, (e.EntryPrice-minLow)*e.Quantity)*100) / 100
			e.MAEUSD = math.Round(math.Max(0, (maxHigh-e.EntryPrice)*e.Quantity)*100) / 100
		} else {
			e.MFEUSD = math.Round(math.Max(0, (maxHigh-e.EntryPrice)*e.Quantity)*100) / 100
			e.MAEUSD = math.Round(math.Max(0, (e.EntryPrice-minLow)*e.Quantity)*100) / 100
		}
	}
}

func (s *Store) collectSolanaSwapJournalEntries(ctx context.Context, nowMs int64) ([]desk.JournalEntry, map[string]string) {
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return nil, nil
	}
	wallets, err := cs.ListWallets(ctx)
	if err != nil || len(wallets) == 0 {
		return nil, nil
	}

	solPriceUSD := 0.0
	if md, mErr := s.marketDataService(); mErr == nil && md != nil {
		if snap, sErr := md.GetOrderBook(ctx, marketdata.VenueHyperliquid, "SOL", 1); sErr == nil && snap.MidPrice > 0 {
			solPriceUSD = snap.MidPrice
		}
	}

	var out []desk.JournalEntry
	mintByEntryID := make(map[string]string, 16)
	type solBuyLot struct {
		qty        float64
		px         float64
		feeUSD     float64
		openTimeMs int64
	}

	for _, w := range wallets {
		ledger, lErr := cs.ListLedgerEntries(ctx, w.ID, 500, 0, "")
		if lErr != nil {
			continue
		}
		cachedTxs, _ := cs.ListCachedWalletHistory(ctx, w.ID, 500)
		feeBySig := make(map[string]uint64, len(ledger)+len(cachedTxs))
		mintSet := map[string]bool{}
		for _, e := range ledger {
			if e.State != custody.LedgerConfirmed {
				continue
			}
			if sig := strings.TrimSpace(e.TxSignature); sig != "" && e.FeeLamports > 0 {
				feeBySig[sig] = e.FeeLamports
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
			if rec.Status != "confirmed" {
				continue
			}
			if sig := strings.TrimSpace(rec.Signature); sig != "" && rec.FeeLamports > 0 {
				feeBySig[sig] = rec.FeeLamports
			}
			if rec.Direction != "swap" {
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
			var lots []solBuyLot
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
				txFeeUSD := 0.0
				if lamps := feeBySig[strings.TrimSpace(mk.TxSignature)]; lamps > 0 && solPriceUSD > 0 {
					txFeeUSD = (float64(lamps) / 1e9) * solPriceUSD
				}
				px := mk.PriceUSD
				if px <= 0 && mk.ValueUSD > 0 && mk.AmountToken > 0 {
					px = mk.ValueUSD / mk.AmountToken
				}
				if mk.Side == "buy" {
					lots = append(lots, solBuyLot{
						qty:        mk.AmountToken,
						px:         px,
						feeUSD:     txFeeUSD,
						openTimeMs: tsMs,
					})
					continue
				}
				// Confirmed sell against FIFO buy lots emits a realized Solana swap trade with real open timestamp + fees.
				rem := mk.AmountToken
				var matchedQty, costSum, allocBuyFee float64
				var openMs int64
				for rem > 1e-12 && len(lots) > 0 {
					take := math.Min(rem, lots[0].qty)
					frac := 1.0
					if lots[0].qty > 0 {
						frac = take / lots[0].qty
					}
					matchedQty += take
					costSum += take * lots[0].px
					allocBuyFee += lots[0].feeUSD * frac
					if openMs == 0 || (lots[0].openTimeMs > 0 && lots[0].openTimeMs < openMs) {
						openMs = lots[0].openTimeMs
					}
					lots[0].feeUSD -= lots[0].feeUSD * frac
					lots[0].qty -= take
					rem -= take
					if lots[0].qty <= 1e-12 {
						lots = lots[1:]
					}
				}
				avgEntryPx := px
				if matchedQty > 1e-12 && costSum > 0 {
					avgEntryPx = costSum / matchedQty
				}
				if openMs <= 0 {
					openMs = tsMs
				}
				exitPx := px
				totalFee := allocBuyFee + txFeeUSD
				pnlUSD := (exitPx-avgEntryPx)*mk.AmountToken - totalFee
				outcome := desk.OutcomeClosedFlat
				if pnlUSD > 0.0001 {
					outcome = desk.OutcomeClosedWin
				} else if pnlUSD < -0.0001 {
					outcome = desk.OutcomeClosedLoss
				}
				sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%.8f", w.ID, mint, mk.TxSignature, mk.Time, mk.AmountToken)))
				id := "sol_" + hex.EncodeToString(sum[:6])
				mintByEntryID[id] = mint
				out = append(out, desk.JournalEntry{
					ID:         id,
					CycleID:    "solana_swaps",
					TicketID:   mk.TxSignature,
					Seat:       desk.SeatID("solana"),
					Source:     "solana",
					Venue:      "solana",
					Symbol:     sym,
					ScriptID:   nonEmpty(mk.Source, "jupiter-swap"),
					Side:       "BUY",
					Mode:       "live",
					Outcome:    outcome,
					Score:      8.0,
					EntryPrice: avgEntryPx,
					ExitPrice:  exitPx,
					Quantity:   mk.AmountToken,
					FeeUSD:     math.Round(totalFee*10000) / 10000,
					PnLUSD:     math.Round(pnlUSD*10000) / 10000,
					SetupTag:   "solana-swap",
					Reason:     "On-chain Solana swap close",
					CreatedAt:  openMs,
					ClosedAt:   tsMs,
					UpdatedAt:  tsMs,
				})
			}
		}
	}
	return out, mintByEntryID
}

func shortMintLabel(mint string) string {
	m := strings.TrimSpace(mint)
	if len(m) <= 8 {
		return strings.ToUpper(m)
	}
	return m[:4] + "…" + m[len(m)-4:]
}

func (s *Store) syncLighterVenueAccountToJournal(ctx context.Context, svc *desk.Service, rec venueAccountRecord, nowMs int64) (int, int) {
	if s == nil || svc == nil || rec.AccountType != "lighter_api" || rec.LighterAccountIndex <= 0 {
		return 0, 0
	}
	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil || isFixture || cli == nil {
		return 0, 0
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return 0, 0
	}
	authTok, aErr := s.lighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return 0, 0
	}
	trades, err := cli.FetchAccountTrades(ctx, rec.LighterAccountIndex, authTok, 500)
	if err != nil || len(trades) == 0 {
		return 0, 0
	}
	symByMarket := make(map[int64]string, 64)
	if snap != nil {
		for _, m := range snap.Markets {
			symByMarket[m.MarketID] = m.Symbol
		}
	}
	entries := matchLighterRoundTrips(rec.ID, rec.Network, rec.LighterAccountIndex, trades, symByMarket, nowMs)
	s.enrichJournalEntriesWithCandleExcursion(ctx, entries, nil)
	synced, skipped := 0, 0
	for _, je := range entries {
		inserted, uErr := svc.UpsertExternalJournalEntry(ctx, je)
		if uErr != nil || !inserted {
			skipped++
		} else {
			synced++
		}
	}
	return synced, skipped
}

func matchLighterRoundTrips(venueID, network string, accountIndex int64, rawTrades []lighter.AccountTrade, symByMarket map[int64]string, nowMs int64) []desk.JournalEntry {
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

	type ltLot struct {
		side       string // "BUY" | "SELL"
		qty        float64
		price      float64
		feePerUnit float64
		openTimeMs int64
	}
	lotsBySym := make(map[string][]ltLot)
	out := make([]desk.JournalEntry, 0, len(ordered)/2)
	mode := "live"
	if strings.EqualFold(strings.TrimSpace(network), "testnet") {
		mode = "testnet"
	}

	for idx, tr := range ordered {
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
		isBuy := tr.BidAccountID == accountIndex
		isSell := tr.AskAccountID == accountIndex
		if !isBuy && !isSell {
			continue
		}
		// Self-trade on same account has zero net position delta.
		if isBuy && isSell {
			continue
		}
		tradeSide := "BUY"
		feeRateMicro := tr.TakerFee
		if isBuy {
			if !tr.IsMakerAsk {
				feeRateMicro = tr.MakerFee
			}
		} else {
			tradeSide = "SELL"
			if tr.IsMakerAsk {
				feeRateMicro = tr.MakerFee
			}
		}
		notional := tr.USDAmount
		if notional <= 0 {
			notional = px * sz
		}
		feeUSD := 0.0
		if feeRateMicro > 0 && notional > 0 {
			feeUSD = notional * (feeRateMicro / float64(venuecrypto.LighterFeeTick))
		}
		tsMs := tr.TimestampMs
		if tsMs > 0 && tsMs < 1_000_000_000_000 {
			tsMs *= 1000
		}
		if tsMs <= 0 {
			tsMs = nowMs
		}

		queue := lotsBySym[sym]
		rem := sz
		var (
			closedQty   float64
			weightedIn  float64
			entryFeeSum float64
			openTimeMs  int64
			closedSide  string
		)
		for rem > 1e-12 && len(queue) > 0 && queue[0].side != tradeSide {
			lot := queue[0]
			take := math.Min(rem, lot.qty)
			if openTimeMs == 0 || (lot.openTimeMs > 0 && lot.openTimeMs < openTimeMs) {
				openTimeMs = lot.openTimeMs
			}
			closedSide = lot.side
			closedQty += take
			weightedIn += take * lot.price
			entryFeeSum += take * lot.feePerUnit
			lot.qty -= take
			rem -= take
			if lot.qty <= 1e-12 {
				queue = queue[1:]
			} else {
				queue[0] = lot
			}
		}
		if closedQty > 1e-12 {
			avgEntry := weightedIn / closedQty
			exitFeeShare := feeUSD * (closedQty / sz)
			totalFee := entryFeeSum + exitFeeShare
			var grossPnL float64
			if closedSide == "BUY" {
				grossPnL = (px - avgEntry) * closedQty
			} else {
				grossPnL = (avgEntry - px) * closedQty
			}
			netPnL := grossPnL - totalFee
			outcome := desk.OutcomeClosedFlat
			if netPnL > 0.0001 {
				outcome = desk.OutcomeClosedWin
			} else if netPnL < -0.0001 {
				outcome = desk.OutcomeClosedLoss
			}
			if openTimeMs <= 0 {
				openTimeMs = tsMs
			}
			hashIn := fmt.Sprintf("lt|%s|%s|%d|%d|%d", venueID, sym, tr.TradeID, tsMs, idx)
			sum := sha256.Sum256([]byte(hashIn))
			id := "lt_" + hex.EncodeToString(sum[:12])
			out = append(out, desk.JournalEntry{
				ID:         id,
				CycleID:    "lighter_sync",
				TicketID:   strconv.FormatInt(tr.TradeID, 10),
				Seat:       desk.SeatID("lighter"),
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
		if rem > 1e-12 {
			remFee := feeUSD * (rem / sz)
			queue = append(queue, ltLot{
				side:       tradeSide,
				qty:        rem,
				price:      px,
				feePerUnit: remFee / rem,
				openTimeMs: tsMs,
			})
		}
		lotsBySym[sym] = queue
	}
	return out
}
