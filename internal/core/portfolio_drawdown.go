package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/fased-ai/fased-app/internal/portfolio/margin"
	"github.com/fased-ai/fased-app/internal/trade"
)

// Surface a reconciliation gap without putting provider responses, addresses
// or database errors into a user-facing notification.
func (s *Store) notifyLossGap(ctx context.Context, venue, scope string, err error) {
	// A timed-out database context must not suppress its own warning.
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
	}
	body := "The daily loss write failed. Reconcile the venue fills and replay the failed receipt."
	if errors.Is(err, trade.ErrLossReconciliation) {
		body = "The venue update cannot confirm a new loss. Reconcile the account history before relying on the daily total."
	}
	s.recordTradeNotification(ctx, trade.TradeNotification{Severity: "critical", Tone: "error", Category: "drawdown",
		EventKey: "drawdown", Title: "Daily loss needs reconciliation", Body: body, Venue: venue,
		DedupeKey: "external-loss:" + venue + ":" + scope})
}

// ComputePortfolioEquitySnapshot covers connected production margin accounts.
// The account registry determines membership, never the current chart selection.
// Missing evidence cannot be used as zero equity or as a new reset baseline.
func (s *Store) ComputePortfolioEquitySnapshot(ctx context.Context) (float64, float64, []trade.DrawdownVenueBreakdown, error) {
	accounts, err := s.accounts.List()
	if err != nil {
		return 0, 0, nil, err
	}
	return margin.Live(accounts, s.now().UnixMilli(), &s.hl, &s.lt)
}

// EvaluatePortfolioDrawdown checks combined portfolio equity against the Portfolio Drawdown Circuit Breaker
// and executes configured defensive actions (pause trading tasks, halve sizing, or flatten positions) on trip.
func (s *Store) EvaluatePortfolioDrawdown(ctx context.Context) (trade.PortfolioDrawdownStatus, error) {
	ts, err := s.tradeService()
	if err != nil || ts == nil {
		return trade.PortfolioDrawdownStatus{}, fmt.Errorf("trade service unavailable")
	}
	totalEq, totalUPnL, venues, err := s.ComputePortfolioEquitySnapshot(ctx)
	if err != nil {
		return trade.PortfolioDrawdownStatus{}, err
	}
	status, _, err := ts.EvaluateDrawdown(ctx, totalEq, totalUPnL, venues)
	return status, err
}

// ResetPortfolioDrawdownBreaker clears a tripped breaker and re-anchors the daily peak watermark to current equity.
func (s *Store) ResetPortfolioDrawdownBreaker(ctx context.Context) (trade.PortfolioDrawdownStatus, error) {
	ts, err := s.tradeService()
	if err != nil || ts == nil {
		return trade.PortfolioDrawdownStatus{}, fmt.Errorf("trade service unavailable")
	}
	totalEq, totalUPnL, venues, err := s.ComputePortfolioEquitySnapshot(ctx)
	if err != nil {
		return trade.PortfolioDrawdownStatus{}, err
	}
	status, err := ts.ResetDrawdownBreaker(ctx, totalEq, venues...)
	if err != nil {
		return trade.PortfolioDrawdownStatus{}, err
	}
	status.UnrealizedPnLUSD = totalUPnL
	status.Venues = venues
	return status, nil
}

// runPortfolioDrawdownMonitor runs a lightweight 10s check that enforces the cross-wallet
// Portfolio Drawdown Circuit Breaker whenever enabled. Exits deterministically on ctx.Done().
func (s *Store) runPortfolioDrawdownMonitor(ctx context.Context) {
	if s == nil || s.dir == "" || ctx == nil {
		return
	}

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
			status, err := s.EvaluatePortfolioDrawdown(evalCtx)
			cancel()
			if err != nil && status.Tripped && ctx.Err() == nil {
				coreLogger.Warn("drawdown protection incomplete, retrying on next evaluation")
			}
		}
	}
}

func (s *Store) loadedTradeService() *trade.Service {
	if s == nil {
		return nil
	}
	s.tradeMu.Lock()
	defer s.tradeMu.Unlock()
	return s.tradeSvc
}
