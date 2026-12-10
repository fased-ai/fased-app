package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/worldintel"
)

var (
	worldIntelReloadMu sync.Mutex
	worldIntelReloadCh = map[*Store]chan struct{}{}
)

func init() {
	registerStoreCloseHook(func(s *Store) {
		worldIntelReloadMu.Lock()
		delete(worldIntelReloadCh, s)
		worldIntelReloadMu.Unlock()
	})
}

func (s *Store) worldIntelReloadChannel() chan struct{} {
	worldIntelReloadMu.Lock()
	defer worldIntelReloadMu.Unlock()
	ch := worldIntelReloadCh[s]
	if ch == nil {
		ch = make(chan struct{}, 1)
		worldIntelReloadCh[s] = ch
	}
	return ch
}

// notifyWorldIntelConfigChanged wakes live PushEngine / XListPoller supervisors when sources, packs, or X config change.
func (s *Store) notifyWorldIntelConfigChanged() {
	if s == nil {
		return
	}
	ch := s.worldIntelReloadChannel()
	select {
	case ch <- struct{}{}:
	default:
	}
}

// worldIntelBYOKCredentials resolves optional sealed BYOK API credentials from Data & APIs plugins
// for Finnhub, CryptoPanic, and Alpaca Benzinga News WS.
func (s *Store) worldIntelBYOKCredentials(provider string) (string, string, bool) {
	id := strings.ToLower(strings.TrimSpace(provider))
	if s == nil || id == "" {
		return "", "", false
	}
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	var (
		sealedKey    *sealedPluginSecret
		sealedSecret *sealedPluginSecret
	)
	if err == nil && doc != nil {
		for _, p := range doc.Plugins {
			if strings.EqualFold(p.ID, id) {
				if p.SealedAPIKey != nil {
					cp := *p.SealedAPIKey
					sealedKey = &cp
				}
				if p.SealedAPISecret != nil {
					cp := *p.SealedAPISecret
					sealedSecret = &cp
				}
				break
			}
		}
	}
	s.pluginsMu.Unlock()
	if sealedKey == nil {
		return "", "", false
	}
	apiKey, err := s.unsealPluginValue(id, "apiKey", sealedKey)
	if err != nil || strings.TrimSpace(apiKey) == "" {
		return "", "", false
	}
	var apiSecret string
	if sealedSecret != nil {
		if sec, sErr := s.unsealPluginValue(id, "apiSecret", sealedSecret); sErr == nil {
			apiSecret = strings.TrimSpace(sec)
		}
	}
	return strings.TrimSpace(apiKey), apiSecret, true
}

func (s *Store) worldIntelCachedPriceLookup(ctx context.Context, venue, symbol string) (float64, bool) {
	sym := worldintel.NormalizeTicker(symbol)
	if sym == "" {
		return 0, false
	}
	snaps := s.worldIntelMarketSnapshots(ctx, []string{sym})
	if snap, ok := snaps[sym]; ok && snap.LastPrice > 0 {
		return snap.LastPrice, true
	}
	return 0, false
}

func (s *Store) highImpactCalendarReleaseUnix(ctx context.Context) []int64 {
	md, err := s.marketDataService()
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

// runWorldIntelLiveLanes supervises the live two-lane news runtime:
//  1. Fast-lane PushEngine (Tree of Alpha WS, Alpaca Benzinga WS, Bluesky Jetstream) with hot-reload.
//  2. Fast-poll runner (SEC 8-K/S-3/13D, NASDAQ Halts, Finnhub, CryptoPanic + ±2m 3s central-bank burst).
//  3. Official X API v2 single-List poller (PollIntervalSec) + 24h R4 deletion tombstone audit.
//  4. Delayed +15m / +4h / +24h outcome reflection worker updating news_source_stats.avg_post_15m_move_bps.
func (s *Store) runWorldIntelLiveLanes(ctx context.Context) {
	if s == nil || s.dir == "" || s.providerFixture {
		return
	}
	intelDB := filepath.Join(s.dir, "worldintel", "intel.sqlite")
	hasIntel := func() bool {
		s.worldIntelMu.Lock()
		ready := s.worldIntelSvc != nil
		s.worldIntelMu.Unlock()
		if ready {
			return true
		}
		_, statErr := os.Stat(intelDB)
		return statErr == nil
	}

	reloadCh := s.worldIntelReloadChannel()
	for !hasIntel() {
		notifyCh := s.busNotifyChannel()
		if hasIntel() {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-notifyCh:
		case <-reloadCh:
		}
	}

	svc, err := s.worldIntelService()
	if err != nil || svc == nil {
		return
	}

	var wg sync.WaitGroup

	// 1. Live Fast-Lane PushEngine Supervisor (hot-reloads when WS sources or packs are toggled).
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer recoverBackgroundPanic("worldintel-push-engine")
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
		defer recoverBackgroundPanic("worldintel-fast-poll")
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
				now := s.now().UTC()
				if now.Sub(calLoadedAt) >= 10*time.Minute {
					cachedCalUnix = s.highImpactCalendarReleaseUnix(ctx)
					calLoadedAt = now
				}
				pollCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				_, fErr := svc.SyncFastLane(pollCtx, cachedCalUnix)
				cancel()
				if fErr != nil && !errors.Is(fErr, context.Canceled) {
					coreLogger.Warn("worldintel fast-lane poll held", "err", sanitizeDiagValue(fErr.Error(), 180))
				}
				nextWait = 15 * time.Second
				if len(cachedCalUnix) > 0 && worldintel.NextCentralBankPollInterval(now, cachedCalUnix) <= 10*time.Second {
					nextWait = 3 * time.Second
				}
				timer.Reset(nextWait)
			}
		}
	}()

	// 3. X List Poller (15m default + 24h deletion audit) & Delayed Outcome Reflection Worker (60s).
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer recoverBackgroundPanic("worldintel-xlist-and-outcomes")
		var (
			lastXPoll   time.Time
			lastXDelete time.Time
		)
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

				// Poll configured X API v2 single-List if due.
				s.runScheduledXListCycle(ctx, svc, &lastXPoll, &lastXDelete)
			}
		}
	}()

	wg.Wait()
}

func (s *Store) runScheduledXListCycle(ctx context.Context, svc *worldintel.Service, lastPoll, lastDelete *time.Time) {
	var stored storedXListConfig
	ok, err := svc.LoadEngineSetting(ctx, "x_list_config", &stored)
	if err != nil || !ok || strings.TrimSpace(stored.ListID) == "" || stored.SealedBearer == nil || len(stored.SealedBearer.Ciphertext) == 0 {
		return
	}
	intervalSec := stored.PollIntervalSec
	if intervalSec < 60 {
		intervalSec = int(worldintel.DefaultXPollInterval.Seconds())
	}
	now := s.now().UTC()
	pollDue := lastPoll.IsZero() || now.Sub(*lastPoll) >= time.Duration(intervalSec)*time.Second
	deleteDue := !lastDelete.IsZero() && now.Sub(*lastDelete) >= 24*time.Hour
	if lastDelete.IsZero() {
		*lastDelete = now
	}
	if !pollDue && !deleteDue {
		return
	}

	bearer, uErr := s.unsealPluginValue("x-list", "bearerToken", stored.SealedBearer)
	if uErr != nil || strings.TrimSpace(bearer) == "" {
		return
	}
	poller, pErr := svc.NewXListPoller(worldintel.XListConfig{
		ListID:           stored.ListID,
		BearerToken:      bearer,
		MaxResults:       stored.MaxResults,
		DailyPostLimit:   stored.DailyPostLimit,
		MonthlyPostLimit: stored.MonthlyPostLimit,
		PinnedAccounts:   stored.PinnedAccounts,
	})
	if pErr != nil {
		return
	}

	if pollDue {
		*lastPoll = now
		pCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		src := worldintel.SourceConfig{
			ID:             "x-curated-list",
			Name:           "X Curated List",
			Kind:           worldintel.KindXList,
			Category:       worldintel.CategoryMacro,
			Region:         worldintel.RegionGlobal,
			Lane:           worldintel.LaneBroad,
			Tier:           worldintel.TierEstablished,
			PropagandaRisk: worldintel.RiskLow,
			Enabled:        true,
		}
		events, err := poller.PollListOnce(pCtx, src)
		if err == nil && len(events) > 0 {
			_, _ = svc.IngestXListEvents(pCtx, src, events, now.UnixMilli())
		}
		cancel()
	}

	if deleteDue {
		*lastDelete = now
		dCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		if ids, lErr := svc.ListRecentXPostIDs(dCtx, 25); lErr == nil && len(ids) > 0 {
			_, _ = poller.AuditDeletedPosts(dCtx, ids)
		}
		cancel()
	}
}
