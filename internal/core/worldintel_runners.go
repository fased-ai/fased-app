package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/worldintel"
)

func (s *Store) worldIntelReloadChannel() chan struct{} {
	s.busNotifyMu.Lock()
	defer s.busNotifyMu.Unlock()
	if s.closing.Load() {
		return nil
	}
	if s.intelReload == nil {
		s.intelReload = make(chan struct{}, 1)
	}
	return s.intelReload
}

// notifyWorldIntelConfigChanged wakes live PushEngine when sources or packs change.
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
// for Finnhub and CryptoPanic.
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
//  1. Fast-lane PushEngine (Tree of Alpha WS, Bluesky Jetstream) with hot-reload.
//  2. Fast-poll runner (Finnhub, CryptoPanic + ±2m 3s central-bank burst).
//  3. Official X API v2 single-List poller (PollIntervalSec) + 24h R4 deletion tombstone audit.
//  4. Delayed +15m / +4h / +24h outcome reflection worker updating news_source_stats.avg_post_15m_move_bps.
func (s *Store) runWorldIntelLiveLanes(ctx context.Context) {
	if s == nil || s.dir == "" || s.providerFixture {
		return
	}
	intelDB := filepath.Join(s.dir, "worldintel", "intel.sqlite")
	hasIntel := func() bool {
		ready := s.worldIntelSvc.current.Load() != nil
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

	svc.RunLive(ctx, reloadCh, worldintel.LiveInputs{
		Now: s.now, Calendar: s.highImpactCalendarReleaseUnix, Recover: recoverBackgroundPanic,
		Market: worldintel.Snapshots(s.marketDataService, s.now),
	})
}
