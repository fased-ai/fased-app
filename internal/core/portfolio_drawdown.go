package core

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

var (
	externalLossSeenMu sync.Mutex
	externalLossSeen   = make(map[*Store]map[string]int64)
)

// recordExternalFillLossOnce accrues realized external fill losses into trade.Service.DailyLossUSD
// exactly once per dedupeKey (preventing duplicate accrual across WS reconnect replays).
func (s *Store) recordExternalFillLossOnce(ctx context.Context, dedupeKey string, lossUSD float64) {
	if s == nil || lossUSD <= 0 || math.IsNaN(lossUSD) || math.IsInf(lossUSD, 0) {
		return
	}
	key := strings.TrimSpace(dedupeKey)
	if key != "" {
		nowSec := s.now().UTC().Unix()
		externalLossSeenMu.Lock()
		seen, ok := externalLossSeen[s]
		if !ok {
			seen = make(map[string]int64, 64)
			externalLossSeen[s] = seen
		}
		if _, dup := seen[key]; dup {
			externalLossSeenMu.Unlock()
			return
		}
		if len(seen) > 1024 {
			cutoff := nowSec - 86400
			for k, ts := range seen {
				if ts < cutoff {
					delete(seen, k)
				}
			}
			if len(seen) > 1024 {
				seen = make(map[string]int64, 64)
				externalLossSeen[s] = seen
			}
		}
		seen[key] = nowSec
		externalLossSeenMu.Unlock()
	}
	ts, err := s.tradeService()
	if err != nil || ts == nil {
		return
	}
	_ = ts.RecordExternalDailyLoss(ctx, lossUSD)
}

// ComputePortfolioEquitySnapshot aggregates real-time equity and unrealized PnL across
// the Fased Paper account plus any active cached Hyperliquid & Lighter live/testnet streams
// without performing blocking upstream REST calls on the 10s monitor loop.
func (s *Store) ComputePortfolioEquitySnapshot(ctx context.Context) (totalEquityUSD, totalUnrealizedUSD float64, venues []trade.DrawdownVenueBreakdown) {
	if s == nil {
		return 0, 0, nil
	}
	if ts, err := s.tradeService(); err == nil && ts != nil {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil && snap.PaperAccount != nil {
			eq := snap.PaperAccount.EquityUSD
			upnl := snap.PaperAccount.UnrealizedPnLUSD
			if eq > 0 || upnl != 0 {
				totalEquityUSD += eq
				totalUnrealizedUSD += upnl
				venues = append(venues, trade.DrawdownVenueBreakdown{
					Venue:         "paper",
					Label:         "Paper Account",
					EquityUSD:     math.Round(eq*100) / 100,
					UnrealizedUSD: math.Round(upnl*100) / 100,
					Mode:          "paper",
				})
			}
		}
	}

	// Read cached Hyperliquid webData2 account equity & unrealized PnL.
	s.hlUserStreamsMu.Lock()
	hlRunners := make([]*hlUserStreamRunner, 0, len(s.hlUserStreams))
	for _, r := range s.hlUserStreams {
		hlRunners = append(hlRunners, r)
	}
	s.hlUserStreamsMu.Unlock()
	for _, r := range hlRunners {
		r.mu.Lock()
		wd := r.lastWebData2
		net := r.network
		addr := r.address
		r.mu.Unlock()
		if wd == nil || len(wd.Data) == 0 {
			continue
		}
		var payload struct {
			ClearinghouseState struct {
				MarginSummary struct {
					AccountValue string `json:"accountValue"`
				} `json:"marginSummary"`
				AssetPositions []struct {
					Position struct {
						UnrealizedPnl string `json:"unrealizedPnl"`
					} `json:"position"`
				} `json:"assetPositions"`
			} `json:"clearinghouseState"`
		}
		if json.Unmarshal(wd.Data, &payload) != nil {
			continue
		}
		eq, _ := strconv.ParseFloat(strings.TrimSpace(payload.ClearinghouseState.MarginSummary.AccountValue), 64)
		var upnl float64
		for _, ap := range payload.ClearinghouseState.AssetPositions {
			if v, err := strconv.ParseFloat(strings.TrimSpace(ap.Position.UnrealizedPnl), 64); err == nil {
				upnl += v
			}
		}
		if eq > 0 || upnl != 0 {
			totalEquityUSD += eq
			totalUnrealizedUSD += upnl
			label := "Hyperliquid"
			if net == "testnet" {
				label = "Hyperliquid Testnet"
			}
			if len(addr) >= 10 {
				label = fmt.Sprintf("%s (%s…%s)", label, addr[:6], addr[len(addr)-4:])
			}
			mode := "live"
			if net == "testnet" {
				mode = "testnet"
			}
			venues = append(venues, trade.DrawdownVenueBreakdown{
				Venue:         "hyperliquid",
				Label:         label,
				EquityUSD:     math.Round(eq*100) / 100,
				UnrealizedUSD: math.Round(upnl*100) / 100,
				Mode:          mode,
			})
		}
	}

	// Read cached Lighter account equity & unrealized PnL.
	s.lighterUserStreamsMu.Lock()
	ltRunners := make([]*lighterUserStreamRunner, 0, len(s.lighterUserStreams))
	for _, r := range s.lighterUserStreams {
		ltRunners = append(ltRunners, r)
	}
	s.lighterUserStreamsMu.Unlock()
	for _, r := range ltRunners {
		r.mu.Lock()
		acc := r.lastAccountAll
		net := r.network
		idx := r.accountIndex
		r.mu.Unlock()
		if acc == nil {
			continue
		}
		var upnl float64
		for _, pos := range acc.Positions {
			upnl += pos.UnrealizedPnL
		}
		eq := acc.Collateral + upnl
		if eq < 0 {
			eq = 0
		}
		if eq > 0 || upnl != 0 {
			totalEquityUSD += eq
			totalUnrealizedUSD += upnl
			label := fmt.Sprintf("Lighter #%d", idx)
			mode := "live"
			if net == "testnet" {
				label = fmt.Sprintf("Lighter Testnet #%d", idx)
				mode = "testnet"
			}
			venues = append(venues, trade.DrawdownVenueBreakdown{
				Venue:         "lighter",
				Label:         label,
				EquityUSD:     math.Round(eq*100) / 100,
				UnrealizedUSD: math.Round(upnl*100) / 100,
				Mode:          mode,
			})
		}
	}

	return math.Round(totalEquityUSD*100) / 100, math.Round(totalUnrealizedUSD*100) / 100, venues
}

// EvaluatePortfolioDrawdown checks combined portfolio equity against the Portfolio Drawdown Circuit Breaker
// and executes configured defensive actions (pause trading tasks, halve sizing, or flatten positions) on trip.
func (s *Store) EvaluatePortfolioDrawdown(ctx context.Context) (trade.PortfolioDrawdownStatus, error) {
	ts, err := s.tradeService()
	if err != nil || ts == nil {
		return trade.PortfolioDrawdownStatus{}, fmt.Errorf("trade service unavailable")
	}
	totalEq, totalUPnL, venues := s.ComputePortfolioEquitySnapshot(ctx)
	status, newlyTripped, err := ts.EvaluateDrawdown(ctx, totalEq, totalUPnL, venues)
	if err != nil {
		return trade.PortfolioDrawdownStatus{}, err
	}
	if newlyTripped {
		s.enforceDrawdownBreakerTrip(ctx, ts, status)
	}
	return status, nil
}

func (s *Store) enforceDrawdownBreakerTrip(ctx context.Context, ts *trade.Service, status trade.PortfolioDrawdownStatus) {
	action := strings.ToLower(strings.TrimSpace(status.Action))
	reason := strings.TrimSpace(status.TrippedReason)
	if reason == "" {
		reason = "Portfolio daily drawdown circuit breaker tripped"
	}
	// Flatten paper positions if requested by action.
	if action == trade.DrawdownActionFlattenPaperAndPause || action == trade.DrawdownActionFlattenAllReduceOnly {
		_, _ = ts.FlattenAllPaperPositions(ctx, reason)
	}
	// Pause active trading tasks unless action is strictly halve_sizing.
	if action != trade.DrawdownActionHalveSizing {
		if eng := s.loadedTasksEngine(); eng != nil {
			if activeTasks, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{
				GoalDomain: tasks.GoalTrading,
				Status:     tasks.StatusActive,
				Limit:      100,
			}); err == nil {
				for _, tk := range activeTasks {
					_, _ = eng.Pause(ctx, tk.ID, reason)
					_, _ = eng.Store().AddLesson(ctx, tasks.TaskLesson{
						TaskID:          tk.ID,
						Category:        "risk",
						Severity:        "critical",
						Lesson:          "Auto-paused by Portfolio Drawdown Circuit Breaker: " + reason,
						RevisionVersion: tk.ActiveRevision,
					})
				}
			}
		}
	}
}

// ResetPortfolioDrawdownBreaker clears a tripped breaker and re-anchors the daily peak watermark to current equity.
func (s *Store) ResetPortfolioDrawdownBreaker(ctx context.Context) (trade.PortfolioDrawdownStatus, error) {
	ts, err := s.tradeService()
	if err != nil || ts == nil {
		return trade.PortfolioDrawdownStatus{}, fmt.Errorf("trade service unavailable")
	}
	totalEq, totalUPnL, venues := s.ComputePortfolioEquitySnapshot(ctx)
	status, err := ts.ResetDrawdownBreaker(ctx, totalEq)
	if err != nil {
		return trade.PortfolioDrawdownStatus{}, err
	}
	status.UnrealizedPnLUSD = totalUPnL
	status.Venues = venues
	return status, nil
}

// startPortfolioDrawdownMonitor runs a lightweight 10s check that enforces the cross-wallet
// Portfolio Drawdown Circuit Breaker whenever enabled. Exits deterministically on ctx.Done().
func (s *Store) startPortfolioDrawdownMonitor(ctx context.Context) {
	if s == nil || s.dir == "" || ctx == nil {
		return
	}
	go func() {
		defer recoverBackgroundPanic("portfolio-drawdown-monitor")
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ts := s.loadedTradeService()
				if ts == nil {
					continue
				}
				snap, err := ts.GetSnapshot(ctx)
				if err != nil || !snap.Policy.DrawdownBreakerEnabled {
					continue
				}
				evalCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_, _ = s.EvaluatePortfolioDrawdown(evalCtx)
				cancel()
			}
		}
	}()
}

func (s *Store) loadedTradeService() *trade.Service {
	if s == nil {
		return nil
	}
	s.tradeMu.Lock()
	defer s.tradeMu.Unlock()
	return s.tradeSvc
}
