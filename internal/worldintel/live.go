package worldintel

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providers"
)

func (s LiveInputs) worldIntelCachedPriceLookup(ctx context.Context, venue, symbol string) (float64, bool) {
	sym := NormalizeTicker(symbol)
	if sym == "" || (venue != "" && !strings.EqualFold(venue, marketdata.VenueHyperliquid)) {
		return 0, false
	}
	snaps := s.Market(ctx, []string{sym})
	if snap, ok := snaps[sym]; ok && snap.LastPrice > 0 {
		return snap.LastPrice, true
	}
	return 0, false
}

type LiveInputs struct {
	Now      func() time.Time
	Calendar func(context.Context) []int64
	Recover  func(string)
	Market   func(context.Context, []string) map[string]TickerMarketSnap
}

func (svc *Service) RunLive(ctx context.Context, reloadCh <-chan struct{}, s LiveInputs) {
	var wg sync.WaitGroup

	// 1. Live Fast-Lane PushEngine Supervisor (hot-reloads when WS sources or packs are toggled).
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer s.Recover("worldintel-push-engine")
		pushEng := svc.NewPushEngine(nil, nil)
		defer pushEng.Stop()

		reconcile := func() {
			lCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			sources, lErr := svc.ListSources(lCtx)
			cancel()
			if lErr == nil {
				pushEng.SyncSources(ctx, sources)
			}
		}
		reconcile()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-reloadCh:
				reconcile()
			case <-ticker.C:
				reconcile()
			}
		}
	}()

	// 2. Fast-Poll Runner (15s baseline, drops to 3s inside ±2m high-impact central-bank release burst).
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer s.Recover("worldintel-fast-poll")
		var (
			cachedCalUnix []int64
			calLoadedAt   time.Time
		)
		nextWait := 15 * time.Second
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				now := s.Now().UTC()
				if now.Sub(calLoadedAt) >= 10*time.Minute {
					cachedCalUnix = s.Calendar(ctx)
					calLoadedAt = now
				}
				pollCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				_, fErr := svc.SyncFastLane(pollCtx, cachedCalUnix)
				cancel()
				if fErr != nil && !errors.Is(fErr, context.Canceled) {
					slog.Warn("worldintel fast-lane poll held", "err", providers.SanitizeDiagValue(fErr.Error(), 180))
				}
				nextWait = 15 * time.Second
				if len(cachedCalUnix) > 0 && NextCentralBankPollInterval(now, cachedCalUnix) <= 10*time.Second {
					nextWait = 3 * time.Second
				}
				timer.Reset(nextWait)
			}
		}
	}()

	// 3. Delayed Outcome Reflection Worker (60s).
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer s.Recover("worldintel-outcomes")
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Process due +15m / +4h / +24h story outcome checkpoints.
				evalCtx, cancelEval := context.WithTimeout(ctx, 10*time.Second)
				_, _ = svc.ProcessDueOutcomeCheckpoints(evalCtx, s.worldIntelCachedPriceLookup)
				cancelEval()

			}
		}
	}()

	wg.Wait()
}

func ReleaseCalendar(load func() (*marketdata.Service, error)) func(context.Context) []int64 {
	return func(ctx context.Context) []int64 {
		md, err := load()
		if err != nil || md == nil {
			return nil
		}
		cCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		cal, err := md.GetEconomicCalendar(cCtx, 3)
		if err != nil || len(cal.Events) == 0 {
			return nil
		}
		out := make([]int64, 0, len(cal.Events))
		for _, ev := range cal.Events {
			if strings.EqualFold(strings.TrimSpace(ev.Impact), "high") && ev.Time > 0 {
				out = append(out, ev.Time)
			}
		}
		return out
	}

}
