package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func (s *LighterAdapter) ResolveLighterUserWSURL(network string) (string, bool) {
	netNorm := strings.ToLower(strings.TrimSpace(network))
	endpoint, err := venuecrypto.LighterWSURL(netNorm)
	if err != nil {
		return "", false
	}
	if ov := strings.TrimSpace(s.ControlledWS[netNorm]); ov != "" && s.VenueClients.ControlledLighter(netNorm) {
		return ov, true
	}
	return endpoint, false
}

type lighterUserStreamRunner struct {
	key          string
	accountID    string
	network      string
	accountIndex int64

	mu             sync.Mutex
	subs           map[uint64]chan lighter.UserWSEvent
	nextID         uint64
	cancel         context.CancelFunc
	margin         marginCache
	lastRisk       *lighter.UserWSEvent
	riskEpoch      uint64
	riskCancel     context.CancelFunc
	needsRisk      bool
	lastAccountAll *lighter.UserWSEvent
	lastOrders     *lighter.UserWSEvent
}

func (r *lighterUserStreamRunner) riskFrame(state string) lighter.UserWSEvent {
	return lighter.UserWSEvent{Channel: "riskSync", Kind: "riskSync", Network: r.network, AccountIndex: r.accountIndex, Timestamp: time.Now().UnixMilli(), Data: state}
}

func (r *lighterUserStreamRunner) invalidateLocked() {
	if r.riskCancel != nil {
		r.riskCancel()
		r.riskCancel = nil
	}
	r.riskEpoch++
	r.lastAccountAll, r.lastOrders = nil, nil
	pending := r.riskFrame("pending")
	r.lastRisk = &pending
}

func (r *lighterUserStreamRunner) publishLocked(ev lighter.UserWSEvent) {
	publishPrivate(r.subs, ev, func() lighter.UserWSEvent {
		r.invalidateLocked()
		r.needsRisk = true
		gap := *r.lastRisk
		gap.Gap = true
		return gap
	})
}

func (r *lighterUserStreamRunner) finishRiskSync(epoch uint64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.riskEpoch != epoch {
		return
	}
	state := "ready"
	if err != nil {
		state = "failed"
	}
	ev := r.riskFrame(state)
	r.lastRisk = &ev
	r.publishLocked(ev)
}

func (s *LighterAdapter) recoverStreamRisk(parent context.Context, r *lighterUserStreamRunner, rec tradeaccounts.Record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel == nil || s.Closing() || parent.Err() != nil {
		return
	}
	r.invalidateLocked()
	r.publishLocked(*r.lastRisk)
	r.needsRisk = false
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	r.riskCancel = cancel
	epoch := r.riskEpoch
	s.BeginVenueWork()
	go func() {
		defer s.FinishVenueWork()
		defer cancel()
		rows, names, err := s.AccountTrades(ctx, rec)
		if err == nil && !lighterHistoryComplete(rows, rec.LighterAccountIndex, s.Now()) {
			err = trade.ErrLossReconciliation
		}
		if err == nil {
			err = s.Accounts.RecheckIdentity(rec)
		}
		if err == nil {
			var ts *trade.Service
			ts, err = s.TradeService()
			if err == nil {
				err = ReconcileLighterFills(ctx, ts, rec.ID, rec.Network, rec.LighterAccountIndex, rows, names)
			}
		}
		if err == nil {
			err = s.Accounts.RecheckIdentity(rec)
		}
		r.finishRiskSync(epoch, errors.Join(err, ctx.Err()))
	}()
}

func (s *LighterAdapter) SubscribeLighterUserStream(ctx context.Context, accountID string) (<-chan lighter.UserWSEvent, func(), error) {
	if s == nil {
		return nil, nil, errors.New("store unavailable")
	}
	cleanID := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(accountID), "@"), "venue:")
	rec, err := s.Accounts.Lookup(cleanID)
	if err != nil {
		return nil, nil, err
	}
	if rec.AccountType != "lighter_api" {
		return nil, nil, fmt.Errorf("lighter_user stream unsupported for %q", rec.Venue)
	}
	if rec.LighterAccountIndex <= 0 {
		return nil, nil, fmt.Errorf("lighter account %s has no L2 account index", rec.ID)
	}
	netName := strings.ToLower(strings.TrimSpace(rec.Network))
	if netName != "testnet" && netName != "mainnet" {
		return nil, nil, errors.New("missing Lighter stream network")
	}
	runnerKey := streamKey(rec, "")

	s.lighterUserStreamsMu.Lock()
	if s.Closing() {
		s.lighterUserStreamsMu.Unlock()
		return nil, nil, errors.New("workspace store closed")
	}
	if s.lighterUserStreams == nil {
		s.lighterUserStreams = make(map[string]*lighterUserStreamRunner)
	}
	runner, ok := s.lighterUserStreams[runnerKey]
	if !ok {
		runner = &lighterUserStreamRunner{
			key:          runnerKey,
			accountID:    rec.ID,
			network:      netName,
			accountIndex: rec.LighterAccountIndex,
			subs:         make(map[uint64]chan lighter.UserWSEvent),
		}
		s.lighterUserStreams[runnerKey] = runner
	}
	runner.mu.Lock()
	s.lighterUserStreamsMu.Unlock()

	ch := make(chan lighter.UserWSEvent, 64)
	runner.nextID++
	subID := runner.nextID
	runner.subs[subID] = ch
	if runner.lastRisk != nil {
		ch <- *runner.lastRisk
	}
	if runner.lastAccountAll != nil {
		cp := *runner.lastAccountAll
		select {
		case ch <- cp:
		default:
		}
	}
	if runner.lastOrders != nil {
		cp := *runner.lastOrders
		select {
		case ch <- cp:
		default:
		}
	}
	_, hasWSOverride := s.ResolveLighterUserWSURL(netName)
	needStart := runner.cancel == nil && (!s.ProviderFixture() || hasWSOverride)
	if needStart {
		runCtx, cancel := context.WithCancel(s.BeginVenueWork())
		runner.cancel = cancel
		go func() { defer s.FinishVenueWork(); s.runLighterUserStreamLoop(runCtx, runner, rec) }()
	}
	runner.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			s.lighterUserStreamsMu.Lock()
			runner.mu.Lock()
			if _, ok := runner.subs[subID]; ok {
				delete(runner.subs, subID)
				close(ch)
			}
			remaining := len(runner.subs)
			var cancel context.CancelFunc
			if remaining == 0 {
				cancel = runner.cancel
				runner.cancel = nil
				if s.lighterUserStreams[runnerKey] == runner {
					delete(s.lighterUserStreams, runnerKey)
				}
			}
			runner.mu.Unlock()
			s.lighterUserStreamsMu.Unlock()
			if cancel != nil {
				cancel()
			}
		})
	}
	return ch, unsub, nil
}

func (s *LighterAdapter) runLighterUserStreamLoop(ctx context.Context, runner *lighterUserStreamRunner, rec tradeaccounts.Record) {
	backoff := 1 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.runLighterUserStreamSession(ctx, runner, rec)
		runner.mu.Lock()
		runner.invalidateLocked()
		runner.publishLocked(*runner.lastRisk)
		runner.mu.Unlock()
		if ctx.Err() != nil || s.Accounts.RecheckIdentity(rec) != nil {
			return
		}
		if err == nil {
			backoff = 1 * time.Second
		} else {
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *LighterAdapter) runLighterUserStreamSession(ctx context.Context, runner *lighterUserStreamRunner, rec tradeaccounts.Record) error {
	if err := s.Accounts.RecheckIdentity(rec); err != nil {
		return err
	}
	wsURL, isOverride := s.ResolveLighterUserWSURL(runner.network)
	if wsURL == "" {
		return errors.New("invalid Lighter stream network")
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return errors.New("custody signer unavailable for Lighter auth token")
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return aErr
	}
	var dialOpts *websocket.DialOptions
	if !isOverride {
		dialOpts = &websocket.DialOptions{HTTPClient: lighter.StreamClient()}
	}
	dialCtx, dialCancel := context.WithTimeout(ctx, 12*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, dialOpts)
	dialCancel()
	if err != nil {
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(2 << 20)

	for _, frame := range lighter.BuildUserSubscribeFrames(runner.accountIndex, authTok) {
		wCtx, wCancel := context.WithTimeout(ctx, 5*time.Second)
		wErr := conn.Write(wCtx, websocket.MessageText, frame)
		wCancel()
		if wErr != nil {
			return wErr
		}
	}

	// Reconnect cleanly every 7.5 minutes so the 10-minute auth token is always refreshed before expiry.
	sessCtx, sessCancel := context.WithTimeout(ctx, 450*time.Second)
	defer sessCancel()

	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		ticker := time.NewTicker(40 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-sessCtx.Done():
				return
			case <-ticker.C:
				wCtx, wCancel := context.WithTimeout(sessCtx, 5*time.Second)
				_ = conn.Write(wCtx, websocket.MessageText, []byte(`{"type":"ping"}`))
				wCancel()
			}
		}
	}()
	defer func() {
		sessCancel()
		<-pingDone
	}()

	var snap lighter.MarketSnapshot
	if cli, cErr := s.VenueClients.Lighter(runner.network); cErr == nil && cli != nil {
		if fetched, fErr := cli.GetMarketsCached(ctx); fErr == nil {
			snap = fetched
		}
	}

	tradesSubscribed := false
	for {
		msgType, raw, err := conn.Read(sessCtx)
		if err != nil {
			return err
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}
		ev, ok := lighter.ParseUserWSFrame(raw, snap)
		if !ok {
			continue
		}
		if ev.Kind == "account" || ev.Kind == "positions" || ev.Kind == "orders" || ev.Kind == "trades" {
			// Never assign a frame from another private channel to this account.
			suffix := strconv.FormatInt(runner.accountIndex, 10)
			prefix := "account_all"
			if ev.Kind != "account" {
				prefix += "_" + ev.Kind
			}
			if ev.Channel != prefix+"/"+suffix && ev.Channel != prefix+":"+suffix {
				continue
			}
		}
		if err := s.Accounts.RecheckIdentity(rec); err != nil {
			return err
		}
		ev.Network = runner.network
		ev.AccountIndex = runner.accountIndex
		ev.Timestamp = s.Now().UTC().UnixMilli()
		lossErr := s.HandleLighterUserStreamNotifications(runner.accountID, ev)
		runner.mu.Lock()
		switch ev.Kind {
		case "account":
			cp := ev
			runner.lastAccountAll = &cp
		case "orders":
			cp := ev
			runner.lastOrders = &cp
		}
		runner.publishLocked(ev)
		firstTrades := !tradesSubscribed && ev.IsSnapshot && ev.Kind == "trades"
		tradesSubscribed = tradesSubscribed || firstTrades
		recoverRisk := tradesSubscribed && (firstTrades || runner.needsRisk || lossErr != nil && ev.Kind == "trades")
		runner.mu.Unlock()
		if recoverRisk {
			s.recoverStreamRisk(sessCtx, runner, rec)
		}
	}
}

func (s *LighterAdapter) HandleLighterUserStreamNotifications(accountID string, evt lighter.UserWSEvent) error {
	if s == nil {
		return nil
	}
	venue := marketdata.VenueLighter
	if strings.EqualFold(evt.Network, "testnet") {
		venue = marketdata.VenueLighterTestnet
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var lossErr error
	shouldAutoSync := false

	if evt.Kind == "orders" && evt.AccountIndex > 0 {
		if ts := s.LoadedOrExistingTradeService(); ts != nil {
			for _, o := range evt.Orders {
				ReconcileLighter(ctx, ts, accountID, evt.Network, evt.AccountIndex, o)
			}
		}
	}
	if evt.Kind == "trades" && evt.AccountIndex > 0 {
		if ts := s.LoadedOrExistingTradeService(); ts != nil {
			lossErr = ReconcileLighterFills(ctx, ts, accountID, evt.Network, evt.AccountIndex, evt.Trades, nil)
		}
	}
	if evt.IsSnapshot {
		// Reconnect may supply only the account snapshot. Coalesce both by account.
		if (evt.Kind == "account" || evt.Kind == "trades") && evt.AccountIndex > 0 && s.SyncJournal != nil {
			s.ScheduleLighterJournalAutoSync(accountID)
		}
		return lossErr
	}
	switch evt.Kind {
	case "trades":
		if len(evt.Trades) > 0 {
			shouldAutoSync = true
		}
		for _, tr := range evt.Trades {
			sideWord := "SELL"
			if tr.BidAccountID == evt.AccountIndex {
				sideWord = "BUY"
			}
			sym := strings.TrimSpace(tr.Symbol)
			if sym == "" {
				sym = fmt.Sprintf("MKT-%d", tr.MarketID)
			}
			s.RecordTradeNotification(ctx, trade.TradeNotification{
				Severity:  "info",
				Tone:      "success",
				Category:  "fill",
				EventKey:  "fills",
				Sound:     "fill",
				Venue:     venue,
				Symbol:    sym,
				Title:     fmt.Sprintf("Order filled: %s %s", sideWord, sym),
				Body:      fmt.Sprintf("%s %g @ %g", sideWord, tr.Size, tr.Price),
				DedupeKey: fmt.Sprintf("lt-ws:trade:%s:%d:%d:%d", evt.Network, evt.AccountIndex, tr.MarketID, tr.TradeID),
			})
		}

	case "orders":
		for _, o := range evt.Orders {
			st := strings.ToLower(strings.TrimSpace(o.Status))
			if !strings.Contains(st, "cancel") && !strings.Contains(st, "filled") {
				continue
			}
			sym := strings.TrimSpace(o.Symbol)
			if sym == "" {
				sym = fmt.Sprintf("MKT-%d", o.MarketID)
			}
			sideWord := "BUY"
			if o.IsAsk {
				sideWord = "SELL"
			}
			if strings.Contains(st, "filled") {
				shouldAutoSync = true
				// Only trades carry the execution price. Order events contain the limit.
			} else if strings.Contains(st, "cancel") {
				s.RecordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "info",
					Tone:      "info",
					Category:  "cancel",
					EventKey:  "cancels",
					Sound:     "fill",
					Venue:     venue,
					Symbol:    sym,
					Title:     fmt.Sprintf("Order cancelled: %s", sym),
					Body:      fmt.Sprintf("%s %g @ %g", sideWord, o.InitialBaseAmount-o.FilledBaseAmount, o.Price),
					DedupeKey: fmt.Sprintf("lt-ws:order:%d:%s", o.OrderIndex, st),
				})
			}
		}

	case "account", "positions":
		for _, pos := range evt.Positions {
			// A position reading has no fill ID, monotonic loss counter or
			// reset boundary. The WS arrival timestamp cannot establish a delta.
			if pos.RealizedPnL < 0 {
				lossErr = trade.ErrLossReconciliation
				scope := fmt.Sprintf("%s:%d:%d", evt.Network, evt.AccountIndex, pos.MarketID)
				s.NotifyLossGap(ctx, venue, scope, lossErr)
				// Leave the trade-triggered journal timer alone. A busy
				// position feed must not defer that reconciliation indefinitely.
			}
		}
	}

	if shouldAutoSync && strings.TrimSpace(accountID) != "" {
		s.ScheduleLighterJournalAutoSync(accountID)
	}
	return lossErr
}

func (s *LighterAdapter) ScheduleLighterJournalAutoSync(accountID string) {
	if s == nil {
		return
	}
	cleanID := strings.TrimSpace(accountID)
	if cleanID == "" {
		return
	}
	s.schedule(s.VenueServices, cleanID, func(ctx context.Context) {
		if rec, err := s.Accounts.Lookup(cleanID); err == nil {
			s.SyncJournal(ctx, rec)
		}
	})
}

func (s *LighterAdapter) CloseLighterUserStreams() {
	if s == nil {
		return
	}
	s.stop()
	s.lighterUserStreamsMu.Lock()
	runners := make([]*lighterUserStreamRunner, 0, len(s.lighterUserStreams))
	for k, r := range s.lighterUserStreams {
		runners = append(runners, r)
		delete(s.lighterUserStreams, k)
	}
	s.lighterUserStreamsMu.Unlock()
	for _, r := range runners {
		r.mu.Lock()
		for id, ch := range r.subs {
			delete(r.subs, id)
			close(ch)
		}
		cancel := r.cancel
		r.cancel = nil
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}
