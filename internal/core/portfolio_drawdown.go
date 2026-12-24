package core

import (
	"context"
	"errors"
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

func (s *Store) portfolioDrawdown(ctx context.Context, mode trade.DrawdownMode, svc *trade.Service) (trade.PortfolioDrawdownStatus, error) {
	var status trade.PortfolioDrawdownStatus
	accounts, err := s.accounts.List()
	if err != nil {
		return status, errors.New("portfolio accounts unavailable")
	}
	now := s.now()
	total, pnl, venues, err := margin.Live(accounts, now.UnixMilli(), &s.hl, &s.lt)
	if err = errors.Join(err, ctx.Err()); err != nil {
		return status, err
	}
	if mode == trade.DrawdownRead {
		return trade.ReadDrawdown(ctx, s.loadedTradeService(), s.dir, now, total, pnl, venues)
	}
	if svc == nil {
		if svc, err = s.tradeService(); err != nil {
			return status, errors.New("trade service unavailable")
		}
	}
	switch mode {
	case trade.DrawdownReset:
		return svc.ResetDrawdownBreaker(ctx, total, pnl, venues)
	case trade.DrawdownEvaluate:
		status, _, err = svc.EvaluateDrawdown(ctx, total, pnl, venues)
		return status, err
	default:
		return status, errors.New("invalid drawdown operation")
	}
}

func (s *Store) EvaluatePortfolioDrawdown(ctx context.Context) (trade.PortfolioDrawdownStatus, error) {
	return s.portfolioDrawdown(ctx, trade.DrawdownEvaluate, nil)
}

// The monitor never starts Trade. Policy and valuation share one tick deadline.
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
		}
		if svc := s.loadedTradeService(); svc != nil {
			tick, cancel := context.WithTimeout(ctx, 5*time.Second)
			enabled, err := svc.DrawdownEnabled(tick)
			var status trade.PortfolioDrawdownStatus
			if err == nil && enabled {
				status, err = s.portfolioDrawdown(tick, trade.DrawdownEvaluate, svc)
			}
			cancel()
			if err != nil && (!enabled || status.Tripped) && ctx.Err() == nil {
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
