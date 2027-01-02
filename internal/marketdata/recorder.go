package marketdata

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxPendingRecTrades = 4096
	maxPendingRecLiqs   = 1024
)

type recorderRuntime struct {
	gapFlush    sync.Mutex
	retention   sync.Mutex
	control     sync.Mutex     // serialize persisted config, worker replacement and shutdown
	active      RecorderConfig // immutable worker snapshot under control
	closed      bool
	mu          sync.Mutex
	gaps        gapSet
	running     bool
	startedAt   int64
	lastFlushAt int64
	lastPruneAt int64
	lastError   string
	cancel      context.CancelFunc
	done        chan struct{}
}

// Serialize with gap handoff so a read sees either the pending or durable row.
func (s *Service) recordingGaps(ctx context.Context, limit int) (recordingGaps, error) {
	s.rec.gapFlush.Lock()
	defer s.rec.gapFlush.Unlock()
	gaps, err := s.store.recorderGaps(ctx, limit)
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	if err != nil || len(s.rec.gaps) == 0 {
		return gaps, err
	}
	merged := make(gapSet)
	for _, g := range gaps {
		merged.add(g)
	}
	for _, g := range s.rec.gaps {
		merged.add(g)
	}
	return merged.list(limit), nil
}

// RecorderStatus returns the current opt-in recorder configuration, runtime state, and disk usage.
func (s *Service) RecorderStatus(ctx context.Context) (RecorderStatus, error) {
	cfg, err := s.store.GetRecorderConfig(ctx)
	if err != nil {
		return RecorderStatus{}, err
	}
	gaps, err := s.recordingGaps(ctx, 128)
	if err != nil {
		return RecorderStatus{}, err
	}
	st, err := s.store.recorderStorageStats(ctx)
	if err != nil {
		return RecorderStatus{}, err
	}

	st.Gaps, st.Config = gaps, cfg
	st.Enabled, st.TrackedSymbols = cfg.Enabled, len(cfg.Symbols)
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	st.Running, st.StartedAt = s.rec.running, s.rec.startedAt
	st.LastFlushAt, st.LastPruneAt = s.rec.lastFlushAt, s.rec.lastPruneAt
	st.LastError = s.rec.lastError
	return st, nil
}

// UpdateRecorderConfig saves the recorder configuration and starts/restarts or stops the background daemon.
func (s *Service) UpdateRecorderConfig(ctx context.Context, cfg RecorderConfig) (RecorderStatus, error) {
	s.rec.control.Lock()
	defer s.rec.control.Unlock()
	if s.rec.closed {
		return RecorderStatus{}, errors.New("marketdata service closed")
	}
	if err := s.checkRecorderSources(cfg); err != nil {
		return RecorderStatus{}, err
	}
	s.rec.retention.Lock()
	saved, err := s.store.SaveRecorderConfig(ctx, cfg)
	s.rec.retention.Unlock()
	if err != nil {
		return RecorderStatus{}, err
	}
	s.stopRecorder()
	if saved.active() {
		if err := s.startRecorderLoop(saved); err != nil {
			return RecorderStatus{}, err
		}
	}
	return s.RecorderStatus(ctx)
}

// PruneRecorder enforces retention and max-disk-MB limits immediately.
func (s *Service) PruneRecorder(ctx context.Context) (int, RecorderStatus, error) {
	pruned, err := s.PruneRecorderPartitions(ctx)
	if err != nil {
		return pruned, RecorderStatus{}, err
	}
	st, stErr := s.RecorderStatus(ctx)
	return pruned, st, stErr
}

// All callers use the saved policy, including the hourly worker.
func (s *Service) PruneRecorderPartitions(ctx context.Context) (int, error) {
	s.rec.retention.Lock()
	defer s.rec.retention.Unlock()
	cfg, err := s.store.GetRecorderConfig(ctx)
	if err != nil {
		return 0, err
	}
	pruned, err := s.store.pruneRecorderPartitions(ctx, cfg.RetentionDays, int64(cfg.MaxDiskMB)<<20)
	if err == nil {
		s.rec.mu.Lock()
		s.rec.lastPruneAt = s.now().Unix()
		s.rec.mu.Unlock()
	}
	return pruned, err
}

// StopRecorder cleanly stops the background market data recorder daemon and waits for exit.
func (s *Service) StopRecorder() {
	if s == nil {
		return
	}
	s.rec.control.Lock()
	defer s.rec.control.Unlock()
	s.stopRecorder()
}

func (s *Service) checkRecorderSources(cfg RecorderConfig) error {
	if cfg.active() {
		enabled := s.providerPolicy()
		for _, t := range cfg.Symbols {
			if !enabled(EffectiveVenue(t.Venue, "")) {
				return ErrDisabled
			}
		}
	}
	return nil
}

func (cfg RecorderConfig) active() bool { return cfg.Enabled && len(cfg.Symbols) > 0 }

// RecheckRecorderSources runs after the settings write releases its lock.
// Stop the worker and drain captured data, retaining the saved opt-in.
func (s *Service) RecheckRecorderSources() {
	s.rec.control.Lock()
	defer s.rec.control.Unlock()
	if err := s.checkRecorderSources(s.rec.active); err != nil {
		s.stopRecorder()
		s.rec.mu.Lock()
		s.rec.lastError = err.Error()
		s.rec.mu.Unlock()
	}
}

func (s *Service) stopRecorder() {
	s.rec.active = RecorderConfig{}
	s.rec.mu.Lock()
	cancel := s.rec.cancel
	done := s.rec.done
	s.rec.cancel = nil
	s.rec.done = nil
	s.rec.running = false
	s.rec.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
		// A failed gap flush must leave the durable interruption marker.
		s.rec.mu.Lock()
		pending := len(s.rec.gaps) > 0
		s.rec.mu.Unlock()
		if !pending {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := requireRecorderEvidence(s.store.metaDB.ExecContext(ctx, `DELETE FROM recorder_session WHERE id=1`)); err != nil {
				s.rec.mu.Lock()
				s.rec.lastError = err.Error()
				s.rec.mu.Unlock()
			}
		}
	}
}

func (s *Service) startRecorderLoop(cfg RecorderConfig) error {
	started := s.now().Unix()
	if err := s.store.beginRecorderSession(&cfg, started); err != nil {
		return err
	}
	s.rec.active = cfg
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	s.rec.mu.Lock()
	s.rec.cancel = cancel
	s.rec.done = done
	s.rec.running = true
	s.rec.startedAt = started
	s.rec.lastError = ""
	s.rec.mu.Unlock()

	// Subscribe synchronously before starting the goroutine so events published
	// immediately after UpdateRecorderConfig(Enabled: true) are never dropped.
	var recFilters, liquidations []Filter
	baseSet := make(map[string]bool)
	for _, t := range cfg.Symbols {
		if cfg.RecordTrades {
			recFilters = append(recFilters, Filter{Type: "trade", Venue: t.Venue, Symbol: t.Symbol})
		}
		if cfg.RecordOrderbook {
			recFilters = append(recFilters, Filter{Type: "orderbook", Venue: t.Venue, Symbol: t.Symbol})
		}
		base := NormalizeBaseAsset(firstNonEmptyStr(t.Base, t.Symbol))
		if t.Venue == VenueHyperliquidTestnet || t.Venue == VenueLighterTestnet {
			if cfg.RecordLiquidations && t.Venue == VenueLighterTestnet {
				recFilters = append(recFilters, Filter{Type: "liquidation", Venue: t.Venue, Symbol: base})
			}
			continue
		}
		baseSet[base] = true
	}
	if cfg.RecordLiquidations {
		enabled := s.providerPolicy()
		for base := range baseSet {
			liquidations = append(liquidations, liquidationSources(enabled, base)...)
		}
		recFilters = append(recFilters, liquidations...)
	}
	var source *subscriber
	var evCh <-chan Event
	var unsub func()
	if len(recFilters) > 0 {
		source, unsub = s.bus.subscribeWithEvidence(recFilters, make(evictedPrints))
		evCh = source.ch
	}

	go func() {
		defer close(done)
		if unsub != nil {
			defer unsub()
		}

		// Acquire lazy WS feeds for all configured symbols.
		releases := make([]func(), 0, len(cfg.Symbols)+len(cfg.Symbols))
		for _, t := range cfg.Symbols {
			releases = append(releases, s.hub.acquire(ctx, t.Venue, t.Symbol))
		}
		if len(liquidations) > 0 {
			releases = append(releases, s.acquireLiquidations(liquidations))
		}
		defer func() {
			for _, rel := range releases {
				rel()
			}
		}()

		snapInterval := time.Duration(max(1, cfg.SnapshotIntervalSec)) * time.Second
		flushTicker := time.NewTicker(2 * time.Second)
		defer flushTicker.Stop()
		snapTicker := time.NewTicker(snapInterval)
		defer snapTicker.Stop()
		derivTicker := time.NewTicker(30 * time.Second)
		defer derivTicker.Stop()
		pruneTicker := time.NewTicker(1 * time.Hour)
		defer pruneTicker.Stop()

		// Pruning preserves the newest partition, so it cannot stop a busy
		// day growing by itself. Reserve across the three writer goroutines
		// and count all days, including partitions pinned by replay readers.
		var reserved atomic.Int64
		reserve := func(rows int, days map[int64]struct{}) (func(), string) {
			// A delayed batch can create more than one database and WAL.
			bytes := int64(len(days))<<20 + int64(rows)*512
			pending := reserved.Add(bytes)
			release := func() { reserved.Add(-bytes) }
			if s.cfg.CanWriteHistory != nil && !s.cfg.CanWriteHistory(uint64(pending)) {
				release()
				return nil, errHistorySpace.Error()
			}
			if cfg.MaxDiskMB > 0 {
				usage, err := s.store.scanRecorderFiles(recorderTotal)
				if err != nil || usage.total > (int64(cfg.MaxDiskMB)<<20)-pending {
					release()
					return nil, "recorder disk budget unavailable"
				}
			}
			return release, ""
		}

		type recFlushBatch struct {
			trades []RecordedTrade
			liqs   []LiquidationEvent
		}
		flushCh := make(chan recFlushBatch, 2)
		var flushHasRetry atomic.Bool
		var flushWG sync.WaitGroup
		flushWG.Add(1)
		go func() {
			defer flushWG.Done()
			var retryTrades []RecordedTrade
			var retryLiqs []LiquidationEvent
			for batch := range flushCh {
				retryTrades = append(retryTrades, batch.trades...)
				retryLiqs = append(retryLiqs, batch.liqs...)
				s.flushRecordingGaps()
				if len(retryTrades) == 0 && len(retryLiqs) == 0 {
					flushHasRetry.Store(false)
					continue
				}
				fCtx, fCancel := context.WithTimeout(context.Background(), 4*time.Second)
				days := s.store.prepareRecordingBatch(retryTrades, retryLiqs)
				release, reason := reserve(len(retryTrades)+len(retryLiqs), days)
				if release == nil {
					s.noteTradeLoss(retryTrades, reason)
					s.noteLiquidationLoss(retryLiqs, reason)
					retryTrades = nil
					retryLiqs = nil
					flushHasRetry.Store(false)
					fCancel()
					continue
				}
				var tradeErr, liqErr error
				retryTrades, tradeErr = flushRecording(fCtx, retryTrades, maxPendingRecTrades, s.store.InsertRecordedTrades, s.noteTradeLoss)
				retryLiqs, liqErr = flushRecording(fCtx, retryLiqs, maxPendingRecLiqs, s.store.InsertRecordedLiquidations, s.noteLiquidationLoss)
				release()
				fCancel()
				flushHasRetry.Store(len(retryTrades) > 0 || len(retryLiqs) > 0)
				s.rec.mu.Lock()
				if err := errors.Join(tradeErr, liqErr); err != nil {
					s.rec.lastError = err.Error()
				} else {
					s.rec.lastFlushAt = s.now().UTC().Unix()
					s.rec.lastError = ""
				}
				s.rec.mu.Unlock()
			}
		}()

		var pendingTrades []RecordedTrade
		var pendingLiqs []LiquidationEvent

		// enqueueFlush swaps double buffers and hands off SQLite persistence asynchronously so the WS loop never stalls.
		enqueueFlush := func(blocking bool) {
			s.rec.mu.Lock()
			hasGaps := len(s.rec.gaps) > 0
			s.rec.mu.Unlock()
			if !hasGaps && len(pendingTrades) == 0 && len(pendingLiqs) == 0 && !flushHasRetry.Load() {
				return
			}
			batch := recFlushBatch{
				trades: pendingTrades,
				liqs:   pendingLiqs,
			}
			if blocking {
				pendingTrades = nil
				pendingLiqs = nil
				flushCh <- batch
				return
			}
			select {
			case flushCh <- batch:
				if len(batch.trades) > 0 {
					pendingTrades = make([]RecordedTrade, 0, min(max(len(batch.trades), 64), 512))
				}
				if len(batch.liqs) > 0 {
					pendingLiqs = make([]LiquidationEvent, 0, min(max(len(batch.liqs), 16), 128))
				}
			default:
				// Pending batches are bounded on input. Retry at the next flush.
			}
		}

		var bgWG sync.WaitGroup
		var snapBusy atomic.Bool
		var derivBusy atomic.Bool
		defer func() {
			bgWG.Wait()
			enqueueFlush(true)
			close(flushCh)
			flushWG.Wait()
			s.flushRecordingGaps()
		}()

		spawnCaptureSnapshots := func() {
			if !cfg.RecordOrderbook || !snapBusy.CompareAndSwap(false, true) {
				return
			}
			bgWG.Add(1)
			go func() {
				defer bgWG.Done()
				defer snapBusy.Store(false)
				sCtx, sCancel := context.WithTimeout(ctx, 6*time.Second)
				defer sCancel()
				snapBatch := make([]OrderBookSnapshot, 0, len(cfg.Symbols))
				for _, t := range cfg.Symbols {
					if sCtx.Err() != nil {
						break
					}
					book, err := s.GetOrderBook(sCtx, t.Venue, t.Symbol, 25)
					book.AvailableAtMs = s.now().UnixMilli()
					if err != nil || len(book.Asks) == 0 || len(book.Bids) == 0 || book.Time <= 0 || book.Time > book.AvailableAtMs || book.Source == "sequence-gap" {
						if ctx.Err() == nil {
							s.noteRecordingGap(t.Venue, t.Symbol, "depth", "missing snapshot")
						}
						continue
					}
					snapBatch = append(snapBatch, book)
				}
				if len(snapBatch) > 0 {
					days := make(map[int64]struct{})
					for _, row := range snapBatch {
						days[row.Time/86400000] = struct{}{}
					}
					release, reason := reserve(len(snapBatch)*32, days)
					if release == nil {
						s.noteRecordingGap("", "", "depth", reason)
						return
					}
					defer release()
					// Stop cancels provider requests. Drain captured rows within the same
					// bounded write window as the trade recorder before closing SQLite.
					writeCtx, cancelWrite := context.WithTimeout(context.Background(), 4*time.Second)
					defer cancelWrite()
					if err := s.store.InsertRecordedBookSnapshots(writeCtx, snapBatch); err == nil {
						s.rec.mu.Lock()
						s.rec.lastFlushAt = s.now().UTC().Unix()
						s.rec.mu.Unlock()
					} else {
						s.noteRecordingGap("", "", "depth", "write failure")
					}
				}
			}()
		}

		spawnCaptureDerivatives := func() {
			if !cfg.RecordDerivatives || !derivBusy.CompareAndSwap(false, true) {
				return
			}
			bgWG.Add(1)
			go func() {
				defer bgWG.Done()
				defer derivBusy.Store(false)
				dCtx, dCancel := context.WithTimeout(ctx, 8*time.Second)
				defer dCancel()
				var derivBatch []DerivativeSnapshot
				for base := range baseSet {
					if dCtx.Err() != nil {
						break
					}
					comp, err := s.GetCrossExchangeComposite(dCtx, base, 3600)
					if err != nil {
						continue
					}
					for _, leg := range comp.Venues {
						if leg.Status != "ok" {
							continue
						}
						idxPx := leg.IndexPrice
						if idxPx <= 0 {
							idxPx = comp.SpotReferencePrice
						}
						if idxPx <= 0 {
							idxPx = leg.MarkPrice
						}
						derivBatch = append(derivBatch, DerivativeSnapshot{
							Venue:           leg.Venue,
							Symbol:          leg.Symbol,
							Base:            comp.Base,
							Time:            comp.UpdatedAt,
							AvailableAtMs:   s.now().UnixMilli(),
							MarkPrice:       leg.MarkPrice,
							IndexPrice:      idxPx,
							FundingRate:     leg.FundingRate,
							OpenInterestUSD: leg.OpenInterestUSD,
							Volume24hUSD:    leg.Volume24hUSD,
							Status:          leg.Status,
						})
					}
				}
				if len(derivBatch) > 0 && cfg.RecordDerivatives {
					days := make(map[int64]struct{})
					for _, row := range derivBatch {
						days[row.Time/86400] = struct{}{}
					}
					release, reason := reserve(len(derivBatch), days)
					if release == nil {
						s.noteRecordingGap("", "", "derivatives", reason)
						return
					}
					defer release()
					writeCtx, cancelWrite := context.WithTimeout(context.Background(), 4*time.Second)
					defer cancelWrite()
					if err := s.store.InsertRecordedDerivatives(writeCtx, derivBatch); err == nil {
						s.rec.mu.Lock()
						s.rec.lastFlushAt = s.now().UTC().Unix()
						s.rec.mu.Unlock()
					} else {
						s.noteRecordingGap("", "", "derivatives", "write failure")
					}
				}
			}()
		}

		// Perform an immediate initial capture off the event loop so WS ingestion never stalls.
		spawnCaptureSnapshots()
		spawnCaptureDerivatives()

		stop := ctx.Done()
		var previous uint64
		var spare evictedPrints
		for {
			select {
			case <-stop:
				// Stop new deliveries, then drain the finite buffered tail.
				if unsub == nil {
					return
				}
				unsub()
				stop = nil
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				if ev.Gap || ev.Delivery != previous+1 {
					spare = s.drainEvictions(source, spare)
				}
				withheld := ev.Gap && ev.Type == "trade" && ev.Payload == nil
				if withheld {
					s.noteGap(tradeGap(RecordedTrade{Venue: ev.Venue, Symbol: ev.Symbol, TimeMs: ev.withheldTradeMs}, "stale or conflicting trade", s.now().Unix()))
				}
				if ev.Gap && !withheld || ev.Delivery != previous+1 {
					// This subscription multiplexes targets. The evicted event
					// may belong to a different instrument from the next arrival.
					s.noteRecordingGap("", "", "feed", "delivery gap")
				}
				previous = ev.Delivery
				switch ev.Type {
				case "orderbook":
					if book, ok := ev.Payload.(OrderBookSnapshot); ok && book.Source == "sequence-gap" {
						s.noteRecordingGap(ev.Venue, ev.Symbol, "depth", "sequence gap")
					}
				case "trade":
					if !cfg.RecordTrades {
						continue
					}
					if ev.Venue == "" || ev.Symbol == "" {
						continue
					}
					received := s.now().UnixMilli()
					var ticks []TradeTick
					switch payload := ev.Payload.(type) {
					case TradeTick:
						ticks = []TradeTick{payload}
					case []TradeTick:
						ticks = payload
					}
					if excess := len(pendingTrades) + len(ticks) - maxPendingRecTrades; excess > 0 {
						skip := min(excess, len(pendingTrades))
						s.noteTradeLoss(pendingTrades[:skip], "queue overflow")
						for _, tick := range ticks[:excess-skip] {
							s.noteGap(tradeGap(RecordedTrade{Venue: ev.Venue, Symbol: ev.Symbol, TimeMs: tick.Time}, "queue overflow", received/1000))
						}
						pendingTrades = pendingTrades[:copy(pendingTrades, pendingTrades[skip:])]
						ticks = ticks[excess-skip:]
					}
					for _, tr := range ticks {
						pendingTrades = append(pendingTrades, RecordedTrade{Venue: ev.Venue, Symbol: ev.Symbol, Base: NormalizeBaseAsset(ev.Symbol),
							TimeMs: tr.Time, AvailableAtMs: received, TradeID: tr.ID, Price: tr.Price, Size: tr.Size, NotionalUSD: tr.Price * tr.Size, Side: tr.Side})
					}
					if len(pendingTrades) >= 200 {
						enqueueFlush(false)
					}
				case "liquidation":
					if !cfg.RecordLiquidations {
						continue
					}
					if liq, ok := ev.Payload.(LiquidationEvent); ok && liq.Venue == ev.Venue && liq.Base == ev.Symbol && liq.Base != "" {
						liq.AvailableAtMs = s.now().UnixMilli()
						pendingLiqs = append(pendingLiqs, liq)
						if len(pendingLiqs) > maxPendingRecLiqs {
							s.noteLiquidationLoss(pendingLiqs[:len(pendingLiqs)-maxPendingRecLiqs], "queue overflow")
							pendingLiqs = append([]LiquidationEvent(nil), pendingLiqs[len(pendingLiqs)-maxPendingRecLiqs:]...)
						}
						if len(pendingLiqs) >= 50 {
							enqueueFlush(false)
						}
					}
				}
			case <-flushTicker.C:
				enqueueFlush(false)
			case <-snapTicker.C:
				spawnCaptureSnapshots()
			case <-derivTicker.C:
				spawnCaptureDerivatives()
			case <-pruneTicker.C:
				if _, err := s.PruneRecorderPartitions(ctx); err != nil && ctx.Err() == nil {
					s.rec.mu.Lock()
					s.rec.lastError = err.Error()
					s.rec.mu.Unlock()
				}
			}
		}
	}()
	return nil
}

// Assign fallback IDs on the queue-owned slices before partitioning.
// A retry may include a day that already committed.
func (s *Store) prepareRecordingBatch(trades []RecordedTrade, liqs []LiquidationEvent) map[int64]struct{} {
	days := make(map[int64]struct{})
	for i, tr := range trades {
		trades[i].TradeID = s.recordedTradeID(tr)
		days[tr.TimeMs/86400000] = struct{}{}
	}
	for i, liq := range liqs {
		liqs[i].ID = s.recordedLiquidationID(liq)
		days[liq.Time/86400000] = struct{}{}
	}
	return days
}

func flushRecording[T any](ctx context.Context, rows []T, limit int, write func(context.Context, []T) error, loss func([]T, string)) ([]T, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	err := write(ctx, rows)
	switch err {
	case nil:
		return rows[:0], nil
	case errConflictingTrade, errConflictingLiquidation:
		// Independent rows committed. Never retry a contradictory batch.
		return rows[:0], err
	}
	loss(rows, "write failure")
	if len(rows) > limit {
		loss(rows[:len(rows)-limit], "queue overflow")
		rows = slices.Clone(rows[len(rows)-limit:])
	}
	return rows, err
}

// Use the same UTC day and stream identity as recorder_gaps on disk.
type gapKey struct {
	day    int64
	stream [4]string
}
type gapSet map[gapKey]RecordingGap

// Bound pending evidence to one conservative interval per instrument,
// even if replacement gap events are themselves evicted across midnight.
type evictedPrints map[[3]string]RecordingGap

// Swap buffers under the delivery lock. Only the recorder touches the detached
// buffer until it hands it back, so persistence never holds up a publisher.
func (s *Service) drainEvictions(sub *subscriber, spare evictedPrints) evictedPrints {
	sub.deliveryMu.Lock()
	if len(sub.evicted) == 0 {
		sub.deliveryMu.Unlock()
		return spare
	}
	if spare == nil {
		spare = make(evictedPrints)
	}
	lost := sub.evicted
	sub.evicted = spare
	sub.deliveryMu.Unlock()
	for _, g := range lost {
		s.noteGap(g)
	}
	clear(lost)
	return lost
}

// Called under deliveryMu, without recorder locks, I/O or payload retention.
func (set evictedPrints) recordEviction(ev Event) {
	if ev.Venue == "" || ev.Symbol == "" {
		return
	}
	venue, symbol := ev.Venue, ev.Symbol
	if ev.Type == "liquidation" {
		liq, ok := ev.Payload.(LiquidationEvent)
		if !ok || liq.Venue != ev.Venue || liq.Base != ev.Symbol {
			return
		}
		venue, symbol = liquidationIdentity(liq)
	} else if ev.Type != "trade" {
		return
	}
	key := [3]string{ev.Type, venue, symbol}
	g := set[key]
	add := func(ms int64) {
		at := ms / 1000
		if at <= 0 || at > maxRecorderSecond || ev.Timestamp > 0 && ms > ev.Timestamp {
			return
		}
		if g.First == 0 {
			g = RecordingGap{Venue: venue, Symbol: symbol, Stream: ev.Type, Reason: "delivery gap", First: at}
		}
		g.First, g.Last = min(g.First, at), max(g.Last, at)
	}
	switch ticks := ev.Payload.(type) {
	case LiquidationEvent:
		add(ticks.Time)
	case TradeTick:
		add(ticks.Time)
	case []TradeTick:
		for _, tick := range ticks {
			add(tick.Time)
		}
	case nil:
		add(ev.withheldTradeMs)
	}
	if g.First != 0 {
		set[key] = g
	}
}

func (set gapSet) add(g RecordingGap) {
	key := gapKey{g.First / 86400, [4]string{g.Venue, g.Symbol, g.Stream, g.Reason}}
	if prev, ok := set[key]; ok {
		g.First = min(prev.First, g.First)
		g.Last = max(prev.Last, g.Last)
	}
	set[key] = g
}

func (set gapSet) list(limit int) []RecordingGap {
	out := make([]RecordingGap, 0, len(set))
	for _, g := range set {
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b RecordingGap) int {
		return cmp.Or(cmp.Compare(b.Last, a.Last), cmp.Compare(a.Venue, b.Venue), cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Stream, b.Stream), cmp.Compare(a.Reason, b.Reason))
	})
	if limit < 0 {
		return out
	}
	return out[:min(len(out), limit)]
}

// A delayed flush can cross a candle or UTC partition boundary.
func tradeGap(tr RecordedTrade, reason string, now int64) RecordingGap {
	at := tr.TimeMs / 1000
	if at <= 0 || at > now {
		at = now
	}
	return RecordingGap{Venue: tr.Venue, Symbol: tr.Symbol, Stream: "trade", Reason: reason, First: at, Last: at}
}

// The subscription uses the base asset, but replay filters on the full symbol.
func liquidationIdentity(liq LiquidationEvent) (string, string) {
	if symbol, err := NormalizeSymbol(liq.Symbol); err == nil && symbol == liq.Symbol {
		return liq.Venue, symbol
	}
	return "", ""
}

func liquidationGap(liq LiquidationEvent, reason string, now int64) RecordingGap {
	venue, symbol := liquidationIdentity(liq)
	at := liq.Time / 1000
	if at <= 0 || at > now {
		at = now
	}
	return RecordingGap{Venue: venue, Symbol: symbol, Stream: "liquidation", Reason: reason, First: at, Last: at}
}

func (s *Service) noteLiquidationLoss(rows []LiquidationEvent, reason string) {
	if len(rows) == 0 {
		return
	}
	now := s.now().Unix()
	for _, liq := range rows {
		s.noteGap(liquidationGap(liq, reason, now))
	}
}

func (s *Service) noteTradeLoss(trades []RecordedTrade, reason string) {
	if len(trades) == 0 {
		return
	}
	now := s.now().Unix()
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	if s.rec.gaps == nil {
		s.rec.gaps = make(gapSet)
	}
	for _, tr := range trades {
		s.rec.gaps.add(tradeGap(tr, reason, now))
	}
}

func (s *Service) noteRecordingGap(venue, symbol, stream, reason string) {
	now := s.now().Unix()
	s.noteGap(RecordingGap{Venue: venue, Symbol: symbol, Stream: stream, Reason: reason, First: now, Last: now})
}

func (s *Service) noteGap(g RecordingGap) {
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	if s.rec.gaps == nil {
		s.rec.gaps = make(gapSet)
	}
	s.rec.gaps.add(g)
}

// Fold repeated failures off the feed path. Retain evidence for a later flush
// if the metadata store was unavailable during a data partition failure.
func (s *Service) flushRecordingGaps() {
	s.rec.gapFlush.Lock()
	defer s.rec.gapFlush.Unlock()
	s.rec.mu.Lock()
	pending := s.rec.gaps
	s.rec.gaps = nil
	s.rec.mu.Unlock()
	if len(pending) == 0 {
		return
	}
	batch := make([]RecordingGap, 0, len(pending))
	for _, g := range pending {
		batch = append(batch, g)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.store.saveRecorderGaps(ctx, batch); err != nil {
		s.rec.mu.Lock()
		if s.rec.gaps == nil {
			s.rec.gaps = make(gapSet)
		}
		for _, g := range pending {
			s.rec.gaps.add(g)
		}
		s.rec.lastError = err.Error()
		s.rec.mu.Unlock()
	}
}
