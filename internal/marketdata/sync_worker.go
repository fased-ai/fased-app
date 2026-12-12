package marketdata

import (
	"context"
	"strings"
	"sync"
	"time"
)

// SyncJob represents one queued historical warmup/gap-fill target.
type SyncJob struct {
	Venue     string   `json:"venue"`
	Symbol    string   `json:"symbol"`
	Intervals []string `json:"intervals,omitempty"`
	Bars      int      `json:"bars,omitempty"`
	DeepDays  int      `json:"deepDays,omitempty"`
	Reason    string   `json:"reason,omitempty"` // watchlist | startup | manual | deep
}

// SyncStatus exposes live background Watchlist/gap-sync worker progress.
type SyncStatus struct {
	Running         bool     `json:"running"`
	QueuedCount     int      `json:"queuedCount"`
	ActiveVenue     string   `json:"activeVenue,omitempty"`
	ActiveSymbol    string   `json:"activeSymbol,omitempty"`
	ActiveInterval  string   `json:"activeInterval,omitempty"`
	CompletedJobs   int64    `json:"completedJobs"`
	BarsSynced      int64    `json:"barsSynced"`
	GapsRepaired    int64    `json:"gapsRepaired"`
	LastSyncAt      int64    `json:"lastSyncAt,omitempty"`
	LastError       string   `json:"lastError,omitempty"`
	Include1m       bool     `json:"include1m"`
	RecentCompleted []string `json:"recentCompleted,omitempty"`
}

// SyncTriggerRequest triggers on-demand Watchlist warmup or deep multi-day backfill.
type SyncTriggerRequest struct {
	Mode      string           `json:"mode,omitempty"` // watchlist | deep | repair
	Venue     string           `json:"venue,omitempty"`
	Symbol    string           `json:"symbol,omitempty"`
	Intervals []string         `json:"intervals,omitempty"`
	DeepDays  int              `json:"deepDays,omitempty"`
	Include1m *bool            `json:"include1m,omitempty"`
	Targets   []BackfillTarget `json:"targets,omitempty"`
}

// DefaultWatchlistIntervals returns the recommended zero-429 default intervals for a venue.
// CEX/Perps warm 5m/15m/1h/4h/1d (500 bars each); Solana warms 15m/1h/4h/1d; TradFi warms 1h/1d.
// 1m stays opt-in (active chart & Rec 24/7) unless include1m is enabled.
func DefaultWatchlistIntervals(venue string, include1m bool) []string {
	v := strings.ToLower(strings.TrimSpace(venue))
	switch v {
	case VenueSolana:
		if include1m {
			return []string{"1m", "5m", "15m", "1h", "4h", "1d"}
		}
		return []string{"15m", "1h", "4h", "1d"}
	case VenueYahoo, VenueAlpaca, VenueFRED, VenueSEC:
		return []string{"1h", "1d"}
	default:
		if include1m {
			return []string{"1m", "5m", "15m", "1h", "4h", "1d"}
		}
		return []string{"5m", "15m", "1h", "4h", "1d"}
	}
}

func defaultBarsForVenueSync(venue string) int {
	switch strings.ToLower(strings.TrimSpace(venue)) {
	case VenueSolana:
		return 300
	case VenueYahoo, VenueAlpaca:
		return 300
	default:
		return 500
	}
}

func paceDurationForVenue(venue string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(venue)) {
	case VenueSolana:
		return 900 * time.Millisecond
	case VenueYahoo:
		return 500 * time.Millisecond
	default:
		return 350 * time.Millisecond
	}
}

type syncWorker struct {
	svc            *Service
	isVenueEnabled func(string) bool

	mu              sync.Mutex
	started         bool
	closed          bool
	include1m       bool
	queue           []SyncJob
	queuedKeys      map[string]bool
	activeVenue     string
	activeSymbol    string
	activeInterval  string
	completedJobs   int64
	barsSynced      int64
	gapsRepaired    int64
	lastSyncAt      int64
	lastError       string
	recentCompleted []string

	wakeCh chan struct{}
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newSyncWorker(svc *Service) *syncWorker {
	return &syncWorker{
		svc:        svc,
		queuedKeys: make(map[string]bool),
		wakeCh:     make(chan struct{}, 1),
	}
}

func (w *syncWorker) start(ctx context.Context, isVenueEnabled func(string) bool) {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if isVenueEnabled != nil {
		w.isVenueEnabled = isVenueEnabled
	}
	if w.started {
		w.mu.Unlock()
		return
	}
	w.started = true
	runCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.mu.Unlock()

	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		w.loop(runCtx)
	}()
}

func (w *syncWorker) stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.closed = true
	cancel := w.cancel
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	w.wg.Wait()
}

func (w *syncWorker) setInclude1m(v bool) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.include1m = v
	w.mu.Unlock()
}

func (w *syncWorker) enqueue(jobs []SyncJob) int {
	if w == nil || len(jobs) == 0 {
		return 0
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return 0
	}
	const maxQueueLen = 200
	added := 0
	for _, job := range jobs {
		if len(w.queue) >= maxQueueLen {
			break
		}
		v, vErr := NormalizeVenue(job.Venue)
		if vErr != nil || v == VenueCustom || v == VenueFRED || v == VenueSEC {
			continue
		}
		sym, sErr := NormalizeSymbol(job.Symbol)
		if sErr != nil {
			continue
		}
		key := v + "|" + sym
		if job.DeepDays > 0 {
			key += "|deep"
		}
		if w.queuedKeys[key] {
			continue
		}
		job.Venue = v
		job.Symbol = sym
		w.queuedKeys[key] = true
		w.queue = append(w.queue, job)
		added++
	}
	needsStart := !w.started && added > 0
	w.mu.Unlock()

	if needsStart {
		w.start(context.Background(), nil)
	}
	if added > 0 {
		select {
		case w.wakeCh <- struct{}{}:
		default:
		}
	}
	return added
}

func (w *syncWorker) status() SyncStatus {
	if w == nil {
		return SyncStatus{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	recent := make([]string, len(w.recentCompleted))
	copy(recent, w.recentCompleted)
	return SyncStatus{
		Running:         w.activeSymbol != "",
		QueuedCount:     len(w.queue),
		ActiveVenue:     w.activeVenue,
		ActiveSymbol:    w.activeSymbol,
		ActiveInterval:  w.activeInterval,
		CompletedJobs:   w.completedJobs,
		BarsSynced:      w.barsSynced,
		GapsRepaired:    w.gapsRepaired,
		LastSyncAt:      w.lastSyncAt,
		LastError:       w.lastError,
		Include1m:       w.include1m,
		RecentCompleted: recent,
	}
}

func (w *syncWorker) popNext() (SyncJob, string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.queue) == 0 {
		w.activeVenue = ""
		w.activeSymbol = ""
		w.activeInterval = ""
		return SyncJob{}, "", false
	}
	job := w.queue[0]
	w.queue = w.queue[1:]
	key := job.Venue + "|" + job.Symbol
	if job.DeepDays > 0 {
		key += "|deep"
	}
	delete(w.queuedKeys, key)
	w.activeVenue = job.Venue
	w.activeSymbol = job.Symbol
	w.activeInterval = ""
	return job, key, true
}

func (w *syncWorker) loop(ctx context.Context) {
	for {
		job, _, ok := w.popNext()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-w.wakeCh:
				continue
			}
		}
		w.runJob(ctx, job)
		if ctx.Err() != nil {
			return
		}
	}
}

func (w *syncWorker) runJob(ctx context.Context, job SyncJob) {
	w.mu.Lock()
	enabledFn := w.isVenueEnabled
	include1m := w.include1m
	w.mu.Unlock()

	if enabledFn != nil && !enabledFn(job.Venue) {
		return
	}

	ivs := job.Intervals
	if len(ivs) == 0 {
		ivs = DefaultWatchlistIntervals(job.Venue, include1m)
	}
	barsPer := job.Bars
	if barsPer <= 0 {
		barsPer = defaultBarsForVenueSync(job.Venue)
	}
	if barsPer > 500 {
		barsPer = 500
	}

	var jobBars int64
	var jobGaps int64
	var lastErr string
	pace := paceDurationForVenue(job.Venue)
	firstCall := true

	for _, rawIv := range ivs {
		if ctx.Err() != nil {
			return
		}
		iv, ivErr := NormalizeInterval(rawIv)
		if ivErr != nil {
			continue
		}
		stepSec, _ := IntervalSeconds(iv)
		w.mu.Lock()
		w.activeInterval = iv
		w.mu.Unlock()

		if !firstCall && !w.svc.fixtureMode {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pace):
			}
		}
		firstCall = false

		// 1. Ensure current tip window is cached into SQLite.
		reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		ser, gErr := w.svc.GetCandlesWithOptions(reqCtx, CandleQuery{
			Venue:    job.Venue,
			Symbol:   job.Symbol,
			Interval: iv,
			Options:  TransformOptions{Style: StyleStandard},
			Limit:    barsPer,
		})
		cancel()
		if gErr != nil {
			lastErr = gErr.Error()
			continue
		}
		jobBars += int64(len(ser.Candles))

		// 2. If deep multi-day backfill requested, paginate backward in bounded steps (up to 6 pages) non-destructively.
		if job.DeepDays > 0 && len(ser.Candles) > 0 && stepSec > 0 && job.Venue != VenueSolana {
			targetFrom := w.svc.now().UTC().Unix() - int64(job.DeepDays)*86400
			cursorTo := ser.Candles[0].Time - stepSec
			for page := 0; page < 6 && cursorTo > targetFrom && ctx.Err() == nil; page++ {
				if !w.svc.fixtureMode {
					select {
					case <-ctx.Done():
						return
					case <-time.After(pace):
					}
				}
				pageFrom := max(targetFrom, cursorTo-int64(barsPer)*stepSec)
				pCtx, pCancel := context.WithTimeout(ctx, 20*time.Second)
				pSer, pErr := w.svc.GetCandlesWithOptions(pCtx, CandleQuery{
					Venue:    job.Venue,
					Symbol:   job.Symbol,
					Interval: iv,
					Options:  TransformOptions{Style: StyleStandard},
					FromSec:  pageFrom,
					ToSec:    cursorTo,
					Limit:    barsPer,
				})
				pCancel()
				if pErr != nil || len(pSer.Candles) == 0 {
					break
				}
				jobBars += int64(len(pSer.Candles))
				earliest := pSer.Candles[0].Time
				if earliest >= cursorTo {
					break
				}
				cursorTo = earliest - stepSec
			}
		}

		// 3. Check & non-destructively heal any interior gaps on this series (max 2 gaps per background cycle).
		repCtx, repCancel := context.WithTimeout(ctx, 25*time.Second)
		repRes, repErr := w.svc.RepairStorageGaps(repCtx, GapRepairRequest{
			Venue:     job.Venue,
			Symbol:    job.Symbol,
			Interval:  iv,
			MaxSeries: 1,
			MaxGaps:   2,
		})
		repCancel()
		if repErr == nil && repRes.GapsFilled > 0 {
			jobGaps += int64(repRes.GapsFilled)
			jobBars += int64(repRes.BarsInserted)
		}
	}

	nowSec := w.svc.now().UTC().Unix()
	w.mu.Lock()
	w.completedJobs++
	w.barsSynced += jobBars
	w.gapsRepaired += jobGaps
	w.lastSyncAt = nowSec
	if lastErr != "" {
		w.lastError = trimTelemetryError(lastErr)
	}
	label := job.Venue + ":" + job.Symbol
	w.recentCompleted = append([]string{label}, w.recentCompleted...)
	if len(w.recentCompleted) > 12 {
		w.recentCompleted = w.recentCompleted[:12]
	}
	w.activeVenue = ""
	w.activeSymbol = ""
	w.activeInterval = ""
	w.mu.Unlock()
}

// EnqueueWatchlistSync schedules background non-destructive candle warming for newly added or existing watchlist items.
func (s *Service) EnqueueWatchlistSync(items []WatchlistItem, reason string) int {
	if s == nil || s.syncer == nil || len(items) == 0 {
		return 0
	}
	jobs := make([]SyncJob, 0, len(items))
	for _, it := range items {
		jobs = append(jobs, SyncJob{
			Venue:  it.Venue,
			Symbol: it.Symbol,
			Reason: reason,
		})
	}
	return s.syncer.enqueue(jobs)
}

// TriggerSync schedules on-demand Watchlist warmup, deep multi-day backfill, or gap repair.
func (s *Service) TriggerSync(ctx context.Context, req SyncTriggerRequest) (SyncStatus, int, error) {
	if s == nil || s.syncer == nil {
		return SyncStatus{}, 0, nil
	}
	if req.Include1m != nil {
		s.syncer.setInclude1m(*req.Include1m)
	}
	var jobs []SyncJob
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "deep":
		days := req.DeepDays
		if days <= 0 {
			days = 30
		}
		if days > 365 {
			days = 365
		}
		if strings.TrimSpace(req.Venue) != "" && strings.TrimSpace(req.Symbol) != "" {
			jobs = append(jobs, SyncJob{
				Venue:     req.Venue,
				Symbol:    req.Symbol,
				Intervals: req.Intervals,
				DeepDays:  days,
				Reason:    "deep",
			})
		} else {
			for _, t := range req.Targets {
				jobs = append(jobs, SyncJob{
					Venue:     t.Venue,
					Symbol:    t.Symbol,
					Intervals: req.Intervals,
					DeepDays:  days,
					Reason:    "deep",
				})
			}
		}
	default:
		if len(req.Targets) > 0 {
			for _, t := range req.Targets {
				jobs = append(jobs, SyncJob{
					Venue:     t.Venue,
					Symbol:    t.Symbol,
					Intervals: req.Intervals,
					DeepDays:  req.DeepDays,
					Reason:    "manual",
				})
			}
		} else if strings.TrimSpace(req.Venue) != "" && strings.TrimSpace(req.Symbol) != "" {
			jobs = append(jobs, SyncJob{
				Venue:     req.Venue,
				Symbol:    req.Symbol,
				Intervals: req.Intervals,
				DeepDays:  req.DeepDays,
				Reason:    "manual",
			})
		} else if wls, err := s.ListWatchlists(ctx); err == nil {
			for _, wl := range wls {
				for _, it := range wl.Items {
					if req.Venue != "" && !strings.EqualFold(it.Venue, req.Venue) {
						continue
					}
					jobs = append(jobs, SyncJob{
						Venue:     it.Venue,
						Symbol:    it.Symbol,
						Intervals: req.Intervals,
						DeepDays:  req.DeepDays,
						Reason:    "watchlist",
					})
				}
			}
		}
	}
	added := s.syncer.enqueue(jobs)
	return s.syncer.status(), added, nil
}

// GetSyncStatus returns the live background sync queue and progress telemetry.
func (s *Service) GetSyncStatus() SyncStatus {
	if s == nil || s.syncer == nil {
		return SyncStatus{}
	}
	return s.syncer.status()
}

// StartBackgroundSync binds the venue-enable checker and runs a gentle startup pass
// over saved Watchlist + Recorder symbols to heal offline gaps after restarts/sleep.
func (s *Service) StartBackgroundSync(ctx context.Context, isVenueEnabled func(string) bool) {
	if s == nil || s.syncer == nil || s.fixtureMode {
		return
	}
	s.syncer.start(ctx, isVenueEnabled)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * time.Second):
		}
		var items []WatchlistItem
		if wls, err := s.ListWatchlists(ctx); err == nil {
			for _, wl := range wls {
				for _, it := range wl.Items {
					if isVenueEnabled != nil && !isVenueEnabled(it.Venue) {
						continue
					}
					items = append(items, it)
				}
			}
		}
		if rCfg, err := s.store.GetRecorderConfig(ctx); err == nil && rCfg.Enabled {
			for _, sym := range rCfg.Symbols {
				if isVenueEnabled != nil && !isVenueEnabled(sym.Venue) {
					continue
				}
				items = append(items, WatchlistItem{Venue: sym.Venue, Symbol: sym.Symbol})
			}
		}
		if len(items) > 0 {
			s.EnqueueWatchlistSync(items, "startup")
		}
	}()
}
