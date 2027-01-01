package desk

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

type Sources struct {
	Now               func() time.Time
	TradeService      func() (*trade.Service, error)
	Accounts          *tradeaccounts.Book
	DeskService       func() (*Service, error)
	Hl                *tradeexec.HyperliquidAdapter
	Lt                *tradeexec.LighterAdapter
	MarketDataService func() (*marketdata.Service, error)
	CustodyBackend    func() (custody.Backend, error)
	SolTokens         func() (*soltokens.Engine, error)
	PredictionTargets func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error)
	Fixture           func(string) bool
	Predictions       func() (tradeexec.PredictionHistory, error)
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

// RecordPaperClose applies the same economics as replay. Task attribution uses
// microdollars and runs only on the close notification, never on journal reads.
func (s *Sources) RecordPaperClose(ctx context.Context, pos trade.PaperPosition, exitPrice float64, reason string, attribute func(context.Context, string, int64, string) error) error {
	net := paperNet(pos)
	var taskErr error
	if pos.TaskID != "" {
		taskErr = attribute(ctx, pos.TaskID, int64(math.Round(net*1_000_000)), fmt.Sprintf("%s %s %s closed @ %.4f ($%.2f)", pos.Venue, pos.Symbol, strings.ToUpper(pos.Side), exitPrice, net))
	}
	svc, err := s.DeskService()
	if err == nil {
		_, err = svc.UpsertExternalJournalEntry(ctx, PaperEntry(pos, exitPrice, reason, s.Now().UnixMilli()))
	}
	return errors.Join(taskErr, err)
}
func paperNet(pos trade.PaperPosition) float64 {
	return pos.RealizedPnLUSD - pos.FeesUSD + pos.FundingUSD
}

func PaperEntry(pos trade.PaperPosition, exitPrice float64, description string, nowMs int64) JournalEntry {
	netPnL := paperNet(pos)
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
	outcome := classifyClosedOutcome(netPnL)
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
	return JournalEntry{
		ID:             "paper_" + pos.ID,
		CycleID:        "paper_engine",
		TicketID:       pos.ID,
		Seat:           SeatID("paper"),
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
		ExitPrice:      exitPrice,
		Quantity:       pos.Quantity,
		InitialRiskUSD: initialRiskUSD,
		RiskUSD:        initialRiskUSD,
		FeeUSD:         pos.FeesUSD,
		PnLUSD:         math.Round(netPnL*1e6) / 1e6,
		PnLR:           pnlR,
		MAEUSD:         maeUSD,
		MFEUSD:         mfeUSD,
		ExpectedAvgR:   pnlR,
		SetupTag:       "paper",
		Reason:         nonEmpty(description, reason),
		CreatedAt:      createdMs,
		ClosedAt:       updatedMs,
		UpdatedAt:      updatedMs,
	}
}
func (s *Sources) Sync(ctx context.Context, svc *Service) (map[string]any, error) {
	if s == nil || svc == nil {
		return nil, errors.New("journal service unavailable")
	}
	nowMs := s.Now().UTC().UnixMilli()
	synced := 0
	skipped := 0

	// 1. Sync closed paper positions (up to 2500, no 100-row snapshot truncation).
	if ts, tErr := s.TradeService(); tErr == nil && ts != nil {
		if paperPositions, pErr := ts.ListPaperPositions(ctx, "", 2500); pErr == nil {
			for _, pos := range paperPositions {
				if pos.Status == "open" || pos.Quantity <= 0 {
					continue
				}
				inserted, uErr := svc.UpsertExternalJournalEntry(ctx, PaperEntry(pos.JournalSlice(), pos.MarkPrice, "", nowMs))
				if uErr == nil && inserted {
					synced++
				} else {
					skipped++
				}
			}
		}

	}

	// 2. Sync round-trip matched Hyperliquid & Lighter fills (Mainnet + Testnet, FIFO Perp + Spot, candle MAE/MFE).
	venues, vErr := s.Accounts.List()
	hlPartial := vErr != nil
	if vErr == nil {
		for _, v := range venues {
			if strings.EqualFold(v.Venue, marketdata.VenueHyperliquid) || strings.EqualFold(v.Venue, marketdata.VenueHyperliquidTestnet) {
				hlSynced, hlSkipped, hlErr := s.syncHyperliquidVenueAccountToJournal(ctx, svc, v.ID, v.Network, nowMs, "")
				hlPartial = hlPartial || hlErr != nil
				synced += hlSynced
				skipped += hlSkipped
				continue
			}
			if strings.EqualFold(v.Venue, marketdata.VenueLighter) || strings.EqualFold(v.Venue, marketdata.VenueLighterTestnet) || v.AccountType == "lighter_api" {
				if rec, rErr := s.Accounts.Lookup(v.ID); rErr == nil {
					ltSynced, ltSkipped := s.SyncLighterVenueAccountToJournal(ctx, svc, rec, nowMs)
					synced += ltSynced
					skipped += ltSkipped
				}
			}
		}
	}

	// 3. Sync confirmed on-chain Solana DEX swaps (shared average cost and confirmed movements).
	solEntries, solMintByID, partial := s.collectSolanaSwapJournalEntries(ctx)
	s.enrichJournalEntriesWithCandleExcursion(ctx, solEntries, solMintByID)
	n, missed, solErr := svc.ingest(ctx, solEntries)
	synced += n
	skipped += missed
	var predictionErr error
	var polyEntries []JournalEntry
	if s.PredictionTargets != nil {
		polyEntries, predictionErr = s.collectPolymarketJournalEntries(ctx)
	}
	n, missed, writeErr := svc.ingest(ctx, polyEntries)
	synced += n
	skipped += missed

	items, err := svc.ListJournalFiltered(ctx, JournalFilter{Limit: 2500})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"hyperliquidHistoryPartial": hlPartial,
		"walletHistoryPartial":      partial || solErr != nil,
		"predictionHistoryPartial":  predictionErr != nil || writeErr != nil,
		"predictionFeesUnavailable": len(polyEntries) > 0,
		"synced":                    synced,
		"skipped":                   skipped,
		"total":                     len(items),
		"journal":                   items,
	}, nil
}

func (s *Sources) enrichJournalEntriesWithCandleExcursion(ctx context.Context, entries []JournalEntry, symbolOverrideByID map[string]string) {
	if s == nil || len(entries) == 0 {
		return
	}
	md, err := s.MarketDataService()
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
		if e.Mode == "testnet" {
			switch venue {
			case marketdata.VenueLighter:
				venue = marketdata.VenueLighterTestnet
			case marketdata.VenueHyperliquid:
				venue = marketdata.VenueHyperliquidTestnet
			}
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

func closedVenueEntry(e JournalEntry, f tradeexec.JournalFill, mode string, entry, qty, fees float64, opened int64, net float64) JournalEntry {
	e.Source = string(e.Seat)
	e.Mode, e.Symbol = mode, f.Symbol
	e.Score, e.Outcome = 8, classifyClosedOutcome(net)
	e.EntryPrice, e.ExitPrice, e.Quantity = entry, f.Price, qty
	// Partial closes share the opening fee. Preserve the risk ledger's precision.
	e.FeeUSD = math.Round(fees*1e8) / 1e8
	e.PnLUSD = math.Round(net*1e8) / 1e8
	e.CreatedAt, e.ClosedAt, e.UpdatedAt = opened, f.AtMS, f.AtMS
	return e
}

func journalMode(network string) string {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet", "mainnet-beta", "live":
		return "live"
	case "testnet", "devnet":
		return "testnet"
	case "paper":
		return "paper"
	default:
		return "unknown"
	}
}

func (s *Service) ingest(ctx context.Context, entries []JournalEntry) (int, int, error) {
	inserted := 0
	var firstErr error
	for _, entry := range entries {
		if ok, err := s.UpsertExternalJournalEntry(ctx, entry); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		} else if ok {
			inserted++
		}
	}
	return inserted, len(entries) - inserted, firstErr
}
