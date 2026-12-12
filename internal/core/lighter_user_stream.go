package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

var (
	lighterUserWSMu       sync.RWMutex
	lighterUserWSOverride map[string]string
	lighterAutoSyncDelay  = 2500 * time.Millisecond
)

func setLighterUserWSTestOverride(wsURLByNetwork map[string]string) func() {
	lighterUserWSMu.Lock()
	prev := lighterUserWSOverride
	lighterUserWSOverride = wsURLByNetwork
	lighterUserWSMu.Unlock()
	return func() {
		lighterUserWSMu.Lock()
		lighterUserWSOverride = prev
		lighterUserWSMu.Unlock()
	}
}

func resolveLighterUserWSURL(network string) (string, bool) {
	netNorm := strings.ToLower(strings.TrimSpace(network))
	if netNorm != "testnet" {
		netNorm = "mainnet"
	}
	lighterUserWSMu.RLock()
	ov := ""
	if lighterUserWSOverride != nil {
		ov = strings.TrimSpace(lighterUserWSOverride[netNorm])
	}
	lighterUserWSMu.RUnlock()
	if ov != "" {
		return ov, true
	}
	if netNorm == "testnet" {
		return venuecrypto.LighterTestnetWSURL, false
	}
	return venuecrypto.LighterMainnetWSURL, false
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
	lastAccountAll *lighter.UserWSEvent
	lastOrders     *lighter.UserWSEvent
}

func (s *Store) subscribeLighterUserStream(ctx context.Context, accountID string) (<-chan lighter.UserWSEvent, func(), error) {
	if s == nil {
		return nil, nil, errors.New("store unavailable")
	}
	cleanID := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(accountID), "@"), "venue:")
	rec, err := s.loadVenueAccountRecord(cleanID)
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
	if netName != "testnet" {
		netName = "mainnet"
	}
	runnerKey := netName + "|" + strconv.FormatInt(rec.LighterAccountIndex, 10)

	s.lighterUserStreamsMu.Lock()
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
	s.lighterUserStreamsMu.Unlock()

	ch := make(chan lighter.UserWSEvent, 64)
	runner.mu.Lock()
	runner.nextID++
	subID := runner.nextID
	runner.subs[subID] = ch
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
	_, hasWSOverride := resolveLighterUserWSURL(netName)
	needStart := runner.cancel == nil && (!s.providerFixture || hasWSOverride)
	if needStart {
		runCtx, cancel := context.WithCancel(context.Background())
		runner.cancel = cancel
		go s.runLighterUserStreamLoop(runCtx, runner, rec)
	}
	runner.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			s.lighterUserStreamsMu.Lock()
			runner.mu.Lock()
			delete(runner.subs, subID)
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
			close(ch)
		})
	}
	return ch, unsub, nil
}

func (s *Store) runLighterUserStreamLoop(ctx context.Context, runner *lighterUserStreamRunner, rec venueAccountRecord) {
	backoff := 1 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.runLighterUserStreamSession(ctx, runner, rec)
		if ctx.Err() != nil {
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

func (s *Store) runLighterUserStreamSession(ctx context.Context, runner *lighterUserStreamRunner, rec venueAccountRecord) error {
	wsURL, isOverride := resolveLighterUserWSURL(runner.network)
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return errors.New("custody signer unavailable for Lighter auth token")
	}
	authTok, aErr := s.lighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return aErr
	}
	var dialOpts *websocket.DialOptions
	if !isOverride {
		dialOpts = &websocket.DialOptions{
			HTTPClient: &http.Client{
				Transport: netguard.NewSafeTransport(netguard.Options{
					DialTimeout:         8 * time.Second,
					TLSHandshakeTimeout: 8 * time.Second,
					MaxIdleConns:        4,
				}),
			},
		}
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
	if cli, cErr := s.lighterClient(runner.network); cErr == nil && cli != nil {
		if fetched, fErr := cli.GetMarketsCached(ctx); fErr == nil {
			snap = fetched
		}
	}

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
		ev.Network = runner.network
		ev.AccountIndex = runner.accountIndex
		ev.Timestamp = s.now().UTC().UnixMilli()
		s.handleLighterUserStreamNotifications(runner.accountID, ev)
		runner.mu.Lock()
		switch ev.Kind {
		case "account", "positions":
			cp := ev
			runner.lastAccountAll = &cp
		case "orders":
			cp := ev
			runner.lastOrders = &cp
		}
		for _, subCh := range runner.subs {
			select {
			case subCh <- ev:
			default:
				select {
				case <-subCh:
				default:
				}
				select {
				case subCh <- ev:
				default:
				}
			}
		}
		runner.mu.Unlock()
	}
}

func (s *Store) handleLighterUserStreamNotifications(accountID string, evt lighter.UserWSEvent) {
	if s == nil || evt.IsSnapshot {
		return
	}
	venue := marketdata.VenueLighter
	if strings.EqualFold(evt.Network, "testnet") {
		venue = marketdata.VenueLighterTestnet
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	shouldAutoSync := false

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
			s.recordTradeNotification(ctx, trade.TradeNotification{
				Severity:  "info",
				Tone:      "success",
				Category:  "fill",
				EventKey:  "fills",
				Sound:     "fill",
				Venue:     venue,
				Symbol:    sym,
				Title:     fmt.Sprintf("Lighter fill: %s %s", sideWord, sym),
				Body:      fmt.Sprintf("%s %g @ %g", sideWord, tr.Size, tr.Price),
				DedupeKey: fmt.Sprintf("lt-ws:trade:%d", tr.TradeID),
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
				s.recordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "info",
					Tone:      "success",
					Category:  "fill",
					EventKey:  "fills",
					Sound:     "fill",
					Venue:     venue,
					Symbol:    sym,
					Title:     fmt.Sprintf("Lighter %s filled: %s", sideWord, sym),
					Body:      fmt.Sprintf("%g @ %g (oid #%d)", o.InitialBaseAmount, o.Price, o.OrderIndex),
					DedupeKey: fmt.Sprintf("lt-ws:order:%d:%s", o.OrderIndex, st),
				})
			} else if strings.Contains(st, "cancel") {
				s.recordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "info",
					Tone:      "info",
					Category:  "cancel",
					EventKey:  "cancels",
					Sound:     "fill",
					Venue:     venue,
					Symbol:    sym,
					Title:     fmt.Sprintf("Lighter order cancelled: %s", sym),
					Body:      fmt.Sprintf("%s %g @ %g (%s, oid #%d)", sideWord, o.RemainingBaseAmount, o.Price, o.Status, o.OrderIndex),
					DedupeKey: fmt.Sprintf("lt-ws:order:%d:%s", o.OrderIndex, st),
				})
			}
		}

	case "account", "positions":
		for _, pos := range evt.Positions {
			if pos.RealizedPnL < -0.01 {
				key := fmt.Sprintf("lt-ws:rpnl:%d:%d:%d", evt.AccountIndex, pos.MarketID, evt.Timestamp)
				s.recordExternalFillLossOnce(ctx, key, -pos.RealizedPnL)
			}
		}
	}

	if shouldAutoSync && strings.TrimSpace(accountID) != "" {
		s.scheduleLighterJournalAutoSync(accountID)
	}
}

func (s *Store) scheduleLighterJournalAutoSync(accountID string) {
	if s == nil {
		return
	}
	cleanID := strings.TrimSpace(accountID)
	if cleanID == "" {
		return
	}
	s.lighterAutoSyncMu.Lock()
	if s.lighterAutoSyncTimers == nil {
		s.lighterAutoSyncTimers = make(map[string]*time.Timer)
	}
	if prev := s.lighterAutoSyncTimers[cleanID]; prev != nil {
		prev.Stop()
	}
	delay := lighterAutoSyncDelay
	if delay <= 0 {
		delay = 2500 * time.Millisecond
	}
	var t *time.Timer
	t = time.AfterFunc(delay, func() {
		s.lighterAutoSyncMu.Lock()
		if s.lighterAutoSyncTimers != nil && s.lighterAutoSyncTimers[cleanID] == t {
			delete(s.lighterAutoSyncTimers, cleanID)
		}
		s.lighterAutoSyncMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if svc, err := s.deskService(); err == nil && svc != nil {
			if rec, rErr := s.loadVenueAccountRecord(cleanID); rErr == nil {
				s.syncLighterVenueAccountToJournal(ctx, svc, rec, s.now().UTC().UnixMilli())
			}
		}
	})
	s.lighterAutoSyncTimers[cleanID] = t
	s.lighterAutoSyncMu.Unlock()
}

func (s *Store) closeLighterUserStreams() {
	if s == nil {
		return
	}
	s.lighterAutoSyncMu.Lock()
	for k, t := range s.lighterAutoSyncTimers {
		if t != nil {
			t.Stop()
		}
		delete(s.lighterAutoSyncTimers, k)
	}
	s.lighterAutoSyncMu.Unlock()

	s.lighterUserStreamsMu.Lock()
	runners := make([]*lighterUserStreamRunner, 0, len(s.lighterUserStreams))
	for k, r := range s.lighterUserStreams {
		runners = append(runners, r)
		delete(s.lighterUserStreams, k)
	}
	s.lighterUserStreamsMu.Unlock()
	for _, r := range runners {
		r.mu.Lock()
		cancel := r.cancel
		r.cancel = nil
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}
