package marketdata

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxPendingRecTrades = 4096
	maxPendingRecLiqs   = 1024
)

type recorderRuntime struct {
	mu          sync.Mutex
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
	parts, diskBytes, trades, snaps, derivs, liqs := s.store.RecorderStorageStats(ctx)

	s.rec.mu.Lock()
	running := s.rec.running
	startedAt := s.rec.startedAt
	lastFlushAt := s.rec.lastFlushAt
	lastPruneAt := s.rec.lastPruneAt
	lastError := s.rec.lastError
	s.rec.mu.Unlock()

	return RecorderStatus{
		Enabled:           cfg.Enabled,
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
	saved, err := s.store.SaveRecorderConfig(ctx, cfg)
	if err != nil {
		return RecorderStatus{}, err
	}
	s.StopRecorder()
	if saved.Enabled && len(saved.Symbols) > 0 {
		s.startRecorderLoop(saved)
	}
	return s.RecorderStatus(ctx)
}

// PruneRecorder enforces retention and max-disk-MB limits immediately.
func (s *Service) PruneRecorder(ctx context.Context) (int, RecorderStatus, error) {
	cfg, err := s.store.GetRecorderConfig(ctx)
	if err != nil {
		return 0, RecorderStatus{}, err
	}
	pruned, err := s.store.PruneRecorderPartitions(cfg.RetentionDays, int64(cfg.MaxDiskMB)*1024*1024)
	if err != nil {
		return 0, RecorderStatus{}, err
	}
	s.rec.mu.Lock()
	s.rec.lastPruneAt = s.now().UTC().Unix()
	s.rec.mu.Unlock()
	st, stErr := s.RecorderStatus(ctx)
	return pruned, st, stErr
}

// StopRecorder cleanly stops the background market data recorder daemon and waits for exit.
func (s *Service) StopRecorder() {
	if s == nil {
		return
	}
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
	var recFilters []Filter
	if cfg.RecordTrades {
		recFilters = append(recFilters, Filter{Type: "trade"})
	}
	if cfg.RecordLiquidations {
		recFilters = append(recFilters, Filter{Type: "liquidation"})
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
		targetSet := make(map[string]RecorderTarget, len(cfg.Symbols))
		baseSet := make(map[string]bool)
		for _, t := range cfg.Symbols {
			canon := venueQuerySymbol(t.Venue, t.Symbol)
			targetSet[t.Venue+":"+canon] = t
			targetSet[t.Venue+":"+t.Symbol] = t
			baseSet[NormalizeBaseAsset(firstNonEmptyStr(t.Base, t.Symbol))] = true
			releases = append(releases, s.AcquireFeed(t.Venue, t.Symbol))
		}
		if cfg.RecordLiquidations {
			for base := range baseSet {
				releases = append(releases, s.AcquireLiquidations(base))
			}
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
				if len(retryTrades) == 0 && len(retryLiqs) == 0 {
					flushHasRetry.Store(false)
					continue
				}
				fCtx, fCancel := context.WithTimeout(context.Background(), 4*time.Second)
				flushed := false
				var lastErrMsg string
				if len(retryTrades) > 0 {
					if err := s.store.InsertRecordedTrades(fCtx, retryTrades); err == nil {
						flushed = true
						retryTrades = retryTrades[:0]
					} else {
						lastErrMsg = err.Error()
						if len(retryTrades) > maxPendingRecTrades {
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
							lastErrMsg = err.Error()
						}
						if len(retryLiqs) > maxPendingRecLiqs {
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
			if len(pendingTrades) == 0 && len(pendingLiqs) == 0 && !flushHasRetry.Load() {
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
					pendingTrades = append([]RecordedTrade(nil), pendingTrades[len(pendingTrades)-maxPendingRecTrades:]...)
				}
				if len(pendingLiqs) > maxPendingRecLiqs {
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
						return
					}
					book, err := s.GetOrderBook(sCtx, t.Venue, t.Symbol, 25)
					if err != nil {
						continue
					}
					snapBatch = append(snapBatch, book)
				}
				if len(snapBatch) > 0 {
					if err := s.store.InsertRecordedBookSnapshots(sCtx, snapBatch); err == nil {
						s.rec.mu.Lock()
						s.rec.lastFlushAt = s.now().UTC().Unix()
						s.rec.mu.Unlock()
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
						return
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
					if err := s.store.InsertRecordedDerivatives(dCtx, derivBatch); err == nil {
						s.rec.mu.Lock()
						s.rec.lastFlushAt = s.now().UTC().Unix()
						s.rec.mu.Unlock()
					}
				}
			}()
		}

		// Perform an immediate initial capture off the event loop so WS ingestion never stalls.
		spawnCaptureSnapshots()
		spawnCaptureDerivatives()

		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				switch ev.Type {
				case "trade":
					if !cfg.RecordTrades {
						continue
					}
					canonKey := ev.Venue + ":" + venueQuerySymbol(ev.Venue, ev.Symbol)
					if _, matched := targetSet[canonKey]; !matched {
						if _, rawMatched := targetSet[ev.Venue+":"+ev.Symbol]; !rawMatched {
							continue
						}
					}
					if tr, ok := ev.Payload.(TradeTick); ok {
						pendingTrades = append(pendingTrades, RecordedTrade{
							Venue:       ev.Venue,
							Symbol:      ev.Symbol,
							Base:        NormalizeBaseAsset(ev.Symbol),
							TimeMs:      tr.Time,
							TradeID:     tr.ID,
							Price:       tr.Price,
							Size:        tr.Size,
							NotionalUSD: tr.Price * tr.Size,
							Side:        tr.Side,
						})
					} else if batch, ok := ev.Payload.([]TradeTick); ok {
						for _, tr := range batch {
							pendingTrades = append(pendingTrades, RecordedTrade{
								Venue:       ev.Venue,
								Symbol:      ev.Symbol,
								Base:        NormalizeBaseAsset(ev.Symbol),
								TimeMs:      tr.Time,
								TradeID:     tr.ID,
								Price:       tr.Price,
								Size:        tr.Size,
								NotionalUSD: tr.Price * tr.Size,
								Side:        tr.Side,
							})
						}
					}
					if len(pendingTrades) > maxPendingRecTrades {
						pendingTrades = append([]RecordedTrade(nil), pendingTrades[len(pendingTrades)-maxPendingRecTrades:]...)
					}
					if len(pendingTrades) >= 200 {
						enqueueFlush(false)
					}
				case "liquidation":
					if !cfg.RecordLiquidations {
						continue
					}
					if liq, ok := ev.Payload.(LiquidationEvent); ok {
						pendingLiqs = append(pendingLiqs, liq)
						if len(pendingLiqs) > maxPendingRecLiqs {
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
				_, _ = s.store.PruneRecorderPartitions(cfg.RetentionDays, int64(cfg.MaxDiskMB)*1024*1024)
				s.rec.mu.Lock()
				s.rec.lastPruneAt = s.now().UTC().Unix()
				s.rec.mu.Unlock()
			}
		}
	}()
}
