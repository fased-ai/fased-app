package marketdata

import (
	"context"
	"sync"
	"time"
)

type recorderRuntime struct {
	mu          sync.Mutex
	running     bool
	startedAt   int64
	lastFlushAt int64
	lastPruneAt int64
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
	s.rec.mu.Unlock()

	go func() {
		defer close(done)

		// Acquire lazy WS feeds for all configured symbols.
		releases := make([]func(), 0, len(cfg.Symbols))
		targetSet := make(map[string]RecorderTarget, len(cfg.Symbols))
		baseSet := make(map[string]bool)
		for _, t := range cfg.Symbols {
			canon := venueQuerySymbol(t.Venue, t.Symbol)
			targetSet[t.Venue+":"+canon] = t
			targetSet[t.Venue+":"+t.Symbol] = t
			baseSet[NormalizeBaseAsset(firstNonEmptyStr(t.Base, t.Symbol))] = true
			releases = append(releases, s.AcquireFeed(t.Venue, t.Symbol))
		}
		defer func() {
			for _, rel := range releases {
				rel()
			}
		}()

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
			defer unsub()
		}

		snapInterval := time.Duration(max(1, cfg.SnapshotIntervalSec)) * time.Second
		flushTicker := time.NewTicker(2 * time.Second)
		defer flushTicker.Stop()
		snapTicker := time.NewTicker(snapInterval)
		defer snapTicker.Stop()
		derivTicker := time.NewTicker(30 * time.Second)
		defer derivTicker.Stop()
		pruneTicker := time.NewTicker(1 * time.Hour)
		defer pruneTicker.Stop()

		var pendingTrades []RecordedTrade
		var pendingLiqs []LiquidationEvent

		flushBuffers := func() {
			fCtx, fCancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer fCancel()
			flushed := false
			if len(pendingTrades) > 0 {
				if err := s.store.InsertRecordedTrades(fCtx, pendingTrades); err == nil {
					flushed = true
				}
				pendingTrades = pendingTrades[:0]
			}
			if len(pendingLiqs) > 0 {
				if err := s.store.InsertRecordedLiquidations(fCtx, pendingLiqs); err == nil {
					flushed = true
				}
				pendingLiqs = pendingLiqs[:0]
			}
			if flushed {
				s.rec.mu.Lock()
				s.rec.lastFlushAt = s.now().UTC().Unix()
				s.rec.mu.Unlock()
			}
		}

		captureSnapshots := func() {
			if !cfg.RecordOrderbook {
				return
			}
			sCtx, sCancel := context.WithTimeout(ctx, 6*time.Second)
			defer sCancel()
			anySaved := false
			for _, t := range cfg.Symbols {
				book, err := s.GetOrderBook(sCtx, t.Venue, t.Symbol, 25)
				if err != nil {
					continue
				}
				if err := s.store.InsertRecordedBookSnapshot(sCtx, book); err == nil {
					anySaved = true
				}
			}
			if anySaved {
				s.rec.mu.Lock()
				s.rec.lastFlushAt = s.now().UTC().Unix()
				s.rec.mu.Unlock()
			}
		}

		captureDerivatives := func() {
			if !cfg.RecordDerivatives {
				return
			}
			dCtx, dCancel := context.WithTimeout(ctx, 8*time.Second)
			defer dCancel()
			var derivBatch []DerivativeSnapshot
			for base := range baseSet {
				comp, err := s.GetCrossExchangeComposite(dCtx, base, 3600)
				if err != nil {
					continue
				}
				for _, leg := range comp.Venues {
					if leg.Status != "ok" {
						continue
					}
					derivBatch = append(derivBatch, DerivativeSnapshot{
						Venue:           leg.Venue,
						Symbol:          leg.Symbol,
						Base:            comp.Base,
						Time:            comp.UpdatedAt,
						MarkPrice:       leg.MarkPrice,
						IndexPrice:      leg.MarkPrice,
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
		}

		// Perform an immediate initial capture so status counters & heatmap populate right away.
		captureSnapshots()
		captureDerivatives()

		for {
			select {
			case <-ctx.Done():
				flushBuffers()
				return
			case ev, ok := <-evCh:
				if !ok {
					flushBuffers()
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
					if len(pendingTrades) >= 200 {
						flushBuffers()
					}
				case "liquidation":
					if !cfg.RecordLiquidations {
						continue
					}
					if liq, ok := ev.Payload.(LiquidationEvent); ok {
						pendingLiqs = append(pendingLiqs, liq)
						if len(pendingLiqs) >= 50 {
							flushBuffers()
						}
					}
				}
			case <-flushTicker.C:
				flushBuffers()
			case <-snapTicker.C:
				captureSnapshots()
			case <-derivTicker.C:
				captureDerivatives()
			case <-pruneTicker.C:
				_, _ = s.store.PruneRecorderPartitions(cfg.RetentionDays, int64(cfg.MaxDiskMB)*1024*1024)
				s.rec.mu.Lock()
				s.rec.lastPruneAt = s.now().UTC().Unix()
				s.rec.mu.Unlock()
			}
		}
	}()
}
