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

// RecorderStatus returns the current opt-in recorder configuration, runtime state, and disk usage.
func (s *Service) RecorderStatus(ctx context.Context) (RecorderStatus, error) {
	cfg, err := s.store.GetRecorderConfig(ctx)
	if err != nil {
		return RecorderStatus{}, err
	}
	s.rec.gapFlush.Lock()
	gaps, err := s.store.recorderGaps(ctx)
	if err == nil {
		s.rec.mu.Lock()
		if len(s.rec.gaps) > 0 {
			merged := make(gapSet)
			for _, g := range gaps {
				merged.add(g)
			}
			for _, g := range s.rec.gaps {
				merged.add(g)
			}
			gaps = merged.list()
		}
		s.rec.mu.Unlock()
	}
	s.rec.gapFlush.Unlock()
	if err != nil {
		return RecorderStatus{}, err
	}
	parts, diskBytes, trades, snaps, derivs, liqs := s.store.RecorderStorageStats(ctx)

	s.rec.mu.Lock()
	running := s.rec.running
	startedAt := s.rec.startedAt
	lastFlushAt := s.rec.lastFlushAt
	lastPruneAt := s.rec.lastPruneAt
	lastError := s.rec.lastError
	s.rec.mu.Unlock()

	return RecorderStatus{
		Gaps: gaps, Enabled: cfg.Enabled,
		Running:           running,
		StartedAt:         startedAt,
		TrackedSymbols:    len(cfg.Symbols),
		PartitionsCount:   parts,
		DiskUsageBytes:    diskBytes,
		TotalTrades:       trades,
		TotalSnapshots:    snaps,
		TotalDerivatives:  derivs,
		TotalLiquidations: liqs,
		LastFlushAt:       lastFlushAt,
		LastPruneAt:       lastPruneAt,
		LastError:         lastError,
		Config:            cfg,
	}, nil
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
		s.startRecorderLoop(saved)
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
	}
}

func (s *Service) startRecorderLoop(cfg RecorderConfig) {
	s.rec.active = cfg
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	s.rec.mu.Lock()
	s.rec.cancel = cancel
	s.rec.done = done
	s.rec.running = true
	s.rec.startedAt = s.now().UTC().Unix()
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
	var evCh <-chan Event
	var unsub func()
	if len(recFilters) > 0 {
		evCh, unsub = s.SubscribeMulti(recFilters)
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
				if len(batch.trades) > 0 {
					retryTrades = append(retryTrades, batch.trades...)
				}
				if len(batch.liqs) > 0 {
					retryLiqs = append(retryLiqs, batch.liqs...)
				}
				s.flushRecordingGaps()
				if len(retryTrades) == 0 && len(retryLiqs) == 0 {
					flushHasRetry.Store(false)
					continue
				}
				fCtx, fCancel := context.WithTimeout(context.Background(), 4*time.Second)
				flushed := false
				var lastErrMsg string
				if !s.historySpace(len(retryTrades) + len(retryLiqs)) {
					s.noteRecordingGap("", "", "feed", errHistorySpace.Error())
					retryTrades = nil
					retryLiqs = nil
					flushHasRetry.Store(false)
					fCancel()
					continue
				}
				if len(retryTrades) > 0 {
					if err := s.store.InsertRecordedTrades(fCtx, retryTrades); err == nil {
						flushed = true
						retryTrades = retryTrades[:0]
					} else if err == errConflictingTrade {
						// Independent rows have committed. Never replay a contradictory batch.
						lastErrMsg = err.Error()
						s.noteRecordingGap("", "", "trade", lastErrMsg)
						retryTrades = retryTrades[:0]
					} else {
						s.noteRecordingGap("", "", "feed", "write failure")
						lastErrMsg = err.Error()
						if len(retryTrades) > maxPendingRecTrades {
							s.noteRecordingGap("", "", "trade", "queue overflow")
							retryTrades = append([]RecordedTrade(nil), retryTrades[len(retryTrades)-maxPendingRecTrades:]...)
						}
					}
				}
				if len(retryLiqs) > 0 {
					if err := s.store.InsertRecordedLiquidations(fCtx, retryLiqs); err == nil {
						flushed = true
						retryLiqs = retryLiqs[:0]
					} else {
						if lastErrMsg == "" {
							s.noteRecordingGap("", "", "feed", "write failure")
							lastErrMsg = err.Error()
						}
						if len(retryLiqs) > maxPendingRecLiqs {
							s.noteRecordingGap("", "", "liquidation", "queue overflow")
							retryLiqs = append([]LiquidationEvent(nil), retryLiqs[len(retryLiqs)-maxPendingRecLiqs:]...)
						}
					}
				}
				fCancel()
				flushHasRetry.Store(len(retryTrades) > 0 || len(retryLiqs) > 0)
				if flushed || lastErrMsg != "" {
					s.rec.mu.Lock()
					if flushed {
						s.rec.lastFlushAt = s.now().UTC().Unix()
						if lastErrMsg == "" {
							s.rec.lastError = ""
						}
					}
					if lastErrMsg != "" {
						s.rec.lastError = lastErrMsg
					}
					s.rec.mu.Unlock()
				}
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
				// Backpressure: keep accumulating bounded in-memory buffers until worker drains.
				if len(pendingTrades) > maxPendingRecTrades {
					s.noteRecordingGap("", "", "trade", "queue overflow")
					pendingTrades = append([]RecordedTrade(nil), pendingTrades[len(pendingTrades)-maxPendingRecTrades:]...)
				}
				if len(pendingLiqs) > maxPendingRecLiqs {
					s.noteRecordingGap("", "", "liquidation", "queue overflow")
					pendingLiqs = append([]LiquidationEvent(nil), pendingLiqs[len(pendingLiqs)-maxPendingRecLiqs:]...)
				}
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
					if !s.historySpace(len(snapBatch) * 32) {
						s.noteRecordingGap("", "", "depth", errHistorySpace.Error())
						return
					}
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
					if !s.historySpace(len(derivBatch)) {
						s.noteRecordingGap("", "", "derivatives", errHistorySpace.Error())
						return
					}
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
					appendTrade := func(tr TradeTick) {
						pendingTrades = append(pendingTrades, RecordedTrade{
							Venue: ev.Venue, Symbol: ev.Symbol, Base: NormalizeBaseAsset(ev.Symbol),
							TimeMs: tr.Time, AvailableAtMs: received, TradeID: tr.ID, Price: tr.Price, Size: tr.Size,
							NotionalUSD: tr.Price * tr.Size, Side: tr.Side,
						})
					}
					switch trades := ev.Payload.(type) {
					case TradeTick:
						appendTrade(trades)
					case []TradeTick:
						for _, tr := range trades {
							appendTrade(tr)
						}
					}
					if len(pendingTrades) > maxPendingRecTrades {
						s.noteRecordingGap("", "", "trade", "queue overflow")
						pendingTrades = append([]RecordedTrade(nil), pendingTrades[len(pendingTrades)-maxPendingRecTrades:]...)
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
							s.noteRecordingGap("", "", "liquidation", "queue overflow")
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
}

// Use the same UTC day and stream identity as recorder_gaps on disk.
type gapKey struct {
	day    int64
	stream [4]string
}
type gapSet map[gapKey]RecordingGap

func (set gapSet) add(g RecordingGap) {
	key := gapKey{g.First / 86400, [4]string{g.Venue, g.Symbol, g.Stream, g.Reason}}
	if prev, ok := set[key]; ok {
		g.First = min(prev.First, g.First)
		g.Last = max(prev.Last, g.Last)
	}
	set[key] = g
}

func (set gapSet) list() []RecordingGap {
	out := make([]RecordingGap, 0, len(set))
	for _, g := range set {
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b RecordingGap) int {
		return cmp.Or(cmp.Compare(b.Last, a.Last), cmp.Compare(a.Venue, b.Venue), cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Stream, b.Stream), cmp.Compare(a.Reason, b.Reason))
	})
	return out[:min(len(out), 128)]
}

func (s *Service) noteRecordingGap(venue, symbol, stream, reason string) {
	now := s.now().Unix()
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	if s.rec.gaps == nil {
		s.rec.gaps = make(gapSet)
	}
	s.rec.gaps.add(RecordingGap{Venue: venue, Symbol: symbol, Stream: stream, Reason: reason, First: now, Last: now})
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
