package worldintel

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

var centralBankSourceIDs = map[string]bool{
	"fed-press": true,
	"ecb-press": true,
	"boe-press": true,
	"boj-press": true,
}

// SyncFastLane polls ONLY enabled fast-lane REST/RSS sources whose PollIntervalSec is due,
// plus central-bank press feeds when inside a scheduled ±2m high-impact release burst window.
func (s *Service) SyncFastLane(ctx context.Context, scheduledReleaseUnix []int64) (SyncResult, error) {
	if s == nil || s.store == nil {
		return SyncResult{}, nil
	}
	nowTime := s.now().UTC()
	nowSec := nowTime.Unix()
	nowMs := nowTime.UnixMilli()

	all, err := s.store.listSources(ctx)
	if err != nil {
		return SyncResult{}, err
	}

	inMacroBurst := false
	if len(scheduledReleaseUnix) > 0 {
		if NextCentralBankPollInterval(nowTime, scheduledReleaseUnix) <= 10*time.Second {
			inMacroBurst = true
		}
	}

	var due []SourceConfig
	for _, src := range all {
		if !src.Enabled || wsSourceKinds[src.Kind] || src.Kind == KindXList {
			continue
		}
		isFast := strings.EqualFold(strings.TrimSpace(src.Lane), LaneFast)
		isCB := centralBankSourceIDs[src.ID]
		if !isFast && !(isCB && inMacroBurst) {
			continue
		}
		minInterval := int64(src.PollIntervalSec)
		if isCB && inMacroBurst {
			minInterval = 3
		} else if minInterval <= 0 {
			minInterval = 30
		}
		if src.LastSyncAt > 0 && nowSec-src.LastSyncAt < minInterval {
			continue
		}
		due = append(due, src)
	}
	if len(due) == 0 {
		return SyncResult{SyncedAt: nowSec}, nil
	}

	res := SyncResult{SyncedAt: nowSec}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)

	for _, src := range due {
		sCopy := src
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			srcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()

			var (
				evCount   int
				predCount int
				syncErr   error
			)
			if s.fixtureMode && (s.httpTransport == nil || isFixtureEndpoint(sCopy.Endpoint)) {
				evCount, predCount, syncErr = s.syncFixtureSource(srcCtx, sCopy, nowSec, nowMs)
			} else {
				client := s.publicClient
				if sCopy.Kind == KindSidecar && sCopy.AllowLocalhost {
					client = s.localClient
				}
				outcome, fErr := fetchSourceConditionalWithAuth(srcCtx, client, s.httpTransport, sCopy, s.breakers, nowTime, s.byokCreds)
				if errors.Is(fErr, ErrBYOKNotConfigured) {
					return
				}
				if errors.Is(fErr, ErrNotModified) {
					if outcome.ETag != "" || outcome.LastModified != "" {
						_ = s.store.updateSourceValidators(srcCtx, sCopy.ID, outcome.ETag, outcome.LastModified)
					}
					_ = s.store.markSourceSync(srcCtx, sCopy.ID, nowSec, "", 0)
					mu.Lock()
					res.SyncedSources++
					mu.Unlock()
					return
				}
				if fErr != nil {
					syncErr = fErr
				} else {
					if outcome.ETag != "" || outcome.LastModified != "" {
						_ = s.store.updateSourceValidators(srcCtx, sCopy.ID, outcome.ETag, outcome.LastModified)
					}
					evCount, predCount, syncErr = s.ingestPayloadAt(srcCtx, sCopy, outcome.Body, nowSec, nowMs)
				}
			}

			if syncErr != nil {
				backoffSec := computeAdaptiveBackoffSec(sCopy.ConsecutiveFailures, syncErr.Error(), sCopy.ID)
				_ = s.store.markSourceSync(srcCtx, sCopy.ID, nowSec, syncErr.Error(), nowSec+backoffSec)
				mu.Lock()
				if res.Errors == nil {
					res.Errors = map[string]string{}
				}
				res.Errors[sCopy.ID] = syncErr.Error()
				mu.Unlock()
				return
			}
			_ = s.store.markSourceSync(srcCtx, sCopy.ID, nowSec, "", 0)
			mu.Lock()
			res.SyncedSources++
			res.EventCount += evCount
			res.PredictionCount += predCount
			mu.Unlock()
		}()
	}
	wg.Wait()
	if res.EventCount > 0 || res.PredictionCount > 0 {
		s.bus.Publish(StreamEvent{Type: "sync_complete", Lane: LaneFast, Timestamp: nowSec})
	}
	return res, nil
}

// IngestXListEvents scores, clusters, persists, and broadcasts tweets fetched by XListPoller.
func (s *Service) IngestXListEvents(ctx context.Context, src SourceConfig, events []IntelEvent, nowMs int64) (int, error) {
	if s == nil || len(events) == 0 {
		return 0, nil
	}
	if nowMs <= 0 {
		nowMs = s.now().UTC().UnixMilli()
	}
	if src.ID == "" {
		src.ID = "x-curated-list"
	}
	if src.Name == "" {
		src.Name = "X Curated List"
	}
	if src.Kind == "" {
		src.Kind = KindXList
	}
	if src.Lane == "" {
		src.Lane = LaneBroad
	}
	if src.Tier <= 0 {
		src.Tier = TierEstablished
	}
	count, _, err := s.scoreAndStoreEventsWithSource(ctx, src, events, false, "", nowMs)
	return count, err
}

// ListRecentXPostIDs returns recent X status IDs stored from XListPoller for 24h R4 deletion audits.
func (s *Service) ListRecentXPostIDs(ctx context.Context, limit int) ([]string, error) {
	if s == nil || s.store == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 25 {
		limit = 25
	}
	rows, err := s.store.readDB.QueryContext(ctx, `
SELECT url FROM news_raw_items
WHERE source_id = 'x-curated-list' AND url LIKE 'https://x.com/%/status/%'
ORDER BY received_at_ms DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			continue
		}
		idx := strings.LastIndex(u, "/status/")
		if idx < 0 {
			continue
		}
		pid := strings.TrimSpace(u[idx+len("/status/"):])
		if qIdx := strings.IndexByte(pid, '?'); qIdx >= 0 {
			pid = pid[:qIdx]
		}
		if pid != "" && !seen[pid] {
			seen[pid] = true
			out = append(out, pid)
		}
	}
	return out, nil
}

func (s *Service) maybeScheduleStoryFollowups(ctx context.Context, src SourceConfig, stories []CanonicalStory, nowSec int64) {
	cfg := s.GetStage2Config()
	hasConnectedAI := s.aiComplete != nil && (!cfg.LocalEnabled || cfg.ProviderAccountRef != "" || cfg.Provider != "")
	autoOn := cfg.Enabled && cfg.AutoTriage && (hasConnectedAI || cfg.LocalEnabled || (cfg.EscalateToCloud && s.cloudTriage != nil))
	translateLang := NormalizeTranslateLang(cfg.TranslateTargetLang)
	autoTransOn := cfg.AutoTranslate && translateLang != "" && (hasConnectedAI || cfg.LocalEnabled || s.fixtureMode)

	// Collect primary tickers for high-importance stories to seed zero-cost outcome checkpoints.
	var symList []string
	symSeen := map[string]bool{}
	for _, st := range stories {
		if st.Importance >= 65 && len(st.Tickers) > 0 {
			sym := strings.ToUpper(strings.TrimSpace(st.Tickers[0]))
			if sym != "" && !symSeen[sym] {
				symSeen[sym] = true
				symList = append(symList, sym)
			}
		}
	}
	var snaps map[string]TickerMarketSnap
	if len(symList) > 0 && s.marketSnapshot != nil {
		snaps = s.marketSnapshot(ctx, symList)
	}

	for _, st := range stories {
		if autoOn {
			if pass, _ := Stage1PassesFilter(st, cfg); pass {
				s.enqueueAutoTriage(st.StoryID)
			}
		}
		if autoTransOn && DetectHeadlineLanguage(st.Title, st.Summary) != translateLang {
			evID := ""
			if len(st.EventIDs) > 0 {
				evID = st.EventIDs[0]
			}
			s.enqueueAutoTranslate(evID, st.StoryID, translateLang)
		}
		if st.Importance >= 65 && len(st.Tickers) > 0 && len(snaps) > 0 {
			sym := strings.ToUpper(strings.TrimSpace(st.Tickers[0]))
			if snap, ok := snaps[sym]; ok && snap.LastPrice > 0 {
				dir := 1
				if strings.EqualFold(st.Sentiment, "bearish") {
					dir = -1
				}
				_ = s.store.enqueueOutcomeCheckpoint(ctx, OutcomeCheckpointInput{
					StoryID:    st.StoryID,
					SourceID:   src.ID,
					Symbol:     sym,
					Venue:      "hyperliquid",
					Direction:  dir,
					EntryPrice: snap.LastPrice,
					EntryAt:    nowSec,
				}, nowSec)
			}
		}
	}
}

func (s *Service) enqueueAutoTriage(storyID string) {
	if strings.TrimSpace(storyID) == "" {
		return
	}
	s.autoTriageMu.Lock()
	if s.autoTriageCh == nil {
		ctx, cancel := context.WithCancel(context.Background())
		s.autoTriageCh = make(chan string, 32)
		s.autoTriageCancel = cancel
		ch := s.autoTriageCh
		s.autoTriageWg.Add(1)
		go func() {
			defer s.autoTriageWg.Done()
			s.runAutoTriageLoop(ctx, ch)
		}()
	}
	ch := s.autoTriageCh
	s.autoTriageMu.Unlock()

	select {
	case ch <- storyID:
	default:
		// Non-blocking drop when burst queue is saturated.
	}
}

func (s *Service) stopAutoTriageWorker() {
	s.autoTriageMu.Lock()
	cancel := s.autoTriageCancel
	s.autoTriageCancel = nil
	s.autoTriageCh = nil
	s.autoTriageMu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.autoTriageWg.Wait()
}

func (s *Service) runAutoTriageLoop(ctx context.Context, ch <-chan string) {
	var (
		windowStart = s.now().UTC()
		hourlyCount = 0
	)
	for {
		select {
		case <-ctx.Done():
			return
		case storyID := <-ch:
			now := s.now().UTC()
			if now.Sub(windowStart) >= time.Hour {
				windowStart = now
				hourlyCount = 0
			}
			cfg := s.GetStage2Config()
			maxPerHour := cfg.MaxAutoTriagePerHour
			if maxPerHour <= 0 {
				maxPerHour = 30
			}
			if !cfg.Enabled || !cfg.AutoTriage || hourlyCount >= maxPerHour {
				continue
			}
			tCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			analysis, err := s.TriageStory(tCtx, storyID, false)
			cancel()
			if err != nil {
				continue
			}
			hourlyCount++
			if st, ok := s.ring.get(storyID, now.UnixMilli()); ok {
				copySt := cloneCanonicalStory(st)
				_ = analysis
				s.bus.Publish(StreamEvent{
					Type:      "analysis",
					Lane:      copySt.Lane,
					Timestamp: now.Unix(),
					Story:     &copySt,
				})
			}
		}
	}
}
