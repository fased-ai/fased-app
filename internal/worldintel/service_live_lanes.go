package worldintel

import (
	"context"
	"strings"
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
	burst := len(scheduledReleaseUnix) > 0 && NextCentralBankPollInterval(s.now().UTC(), scheduledReleaseUnix) <= 10*time.Second
	return s.syncInternal(ctx, "", false, true, burst)
}

func (s *Service) pollEligible(src SourceConfig, now int64, force, fast, burst bool) bool {
	if !src.Enabled || (wsSourceKinds[src.Kind] && (fast || !s.fixtureMode)) {
		return false
	}
	if force {
		return true
	}
	if src.NextRetryAt > now {
		return false
	}
	interval := int64(src.PollIntervalSec)
	if fast {
		switch {
		case burst && centralBankSourceIDs[src.ID]:
			interval = 3
		case !strings.EqualFold(strings.TrimSpace(src.Lane), LaneFast):
			return false
		case interval <= 0:
			interval = 30
		}
	}
	return src.LastSyncAt <= 0 || interval <= 0 || now-src.LastSyncAt >= interval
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
		if st.retired() || st.RevisionOf != "" {
			continue
		}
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
		if st.retired() || st.RevisionOf != "" {
			continue
		}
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

// Each automatic consumer owns its own hourly counter. A nil budget denotes
// a manual request. Charge provider attempts, including failures and fallbacks.
type attemptBudget struct {
	start time.Time
	used  int
}

func (b *attemptBudget) take(now time.Time, limit int) bool {
	if b == nil {
		return true
	}
	if b.start.IsZero() || now.Sub(b.start) >= time.Hour {
		b.start = now
		b.used = 0
	}
	if limit <= 0 {
		limit = 30
	}
	if b.used >= limit {
		return false
	}
	b.used++
	return true
}

// Serialize cache misses for the same operation only. A waiter rechecks the
// durable result after the writer completes and can abandon its own request.
func (s *Service) storyJob(ctx context.Context, key string) (func(), error) {
	done := make(chan struct{})
	for {
		actual, busy := s.storyJobs.LoadOrStore(key, done)
		if !busy {
			return func() { s.storyJobs.Delete(key); close(done) }, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-actual.(chan struct{}):
		}
	}
}

func (s *Service) runAutoTriageLoop(ctx context.Context, ch <-chan string) {
	var budget attemptBudget
	for {
		select {
		case <-ctx.Done():
			return
		case storyID, ok := <-ch:
			if !ok {
				return
			}
			cfg := s.GetStage2Config()
			if !cfg.Enabled || !cfg.AutoTriage {
				continue
			}
			tCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			_, err := s.triageStory(tCtx, storyID, false, &budget)
			cancel()
			if err != nil {
				continue
			}
			now := s.now().UTC()
			if st, ok := s.ring.get(storyID, now.UnixMilli()); ok && !st.retired() && st.RevisionOf == "" {
				copySt := cloneCanonicalStory(st)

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
