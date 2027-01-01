package tradeexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type hlLevSyncState struct {
	Leverage uint32
	IsCross  bool
}

type hlUserStreamRunner struct {
	key     string
	network string
	address string

	mu             sync.Mutex
	subs           map[uint64]chan hyperliquid.UserStreamEvent
	nextID         uint64
	client         *hyperliquid.UserStreamClient
	cancel         context.CancelFunc
	margin         marginCache
	needsRisk      bool
	riskEpoch      uint64
	riskCancel     context.CancelFunc
	lastRisk       *hyperliquid.UserStreamEvent
	lastWebData2   *hyperliquid.UserStreamEvent
	lastTwapStates *hyperliquid.UserStreamEvent
	activeTwaps    []hyperliquid.TwapState
}

// Producers and channel closure are serialized by the runner lock. If a
// queue is full, discard stale readiness before any new frame is visible.
func publishPrivate[T any](subs map[uint64]chan T, evt T, gap func() T) {
	for _, ch := range subs {
		if len(ch) != cap(ch) {
			continue
		}
		evt = gap()
		for _, q := range subs {
		drain:
			for range len(q) {
				select {
				case <-q:
				default:
					break drain
				}
			}
		}
		break
	}
	for _, ch := range subs {
		// Every production subscriber is buffered, and this is its sole writer.
		select {
		case ch <- evt:
		default:
		}
	}
}

func (r *hlUserStreamRunner) riskFrame(state string) hyperliquid.UserStreamEvent {
	return hyperliquid.UserStreamEvent{Channel: "riskSync", Network: r.network, User: r.address, Timestamp: time.Now().UnixMilli(), Data: json.RawMessage(strconv.Quote(state))}
}

func (r *hlUserStreamRunner) publishLocked(evt hyperliquid.UserStreamEvent) {
	publishPrivate(r.subs, evt, func() hyperliquid.UserStreamEvent {
		if r.riskCancel != nil {
			r.riskCancel()
			r.riskCancel = nil
		}
		r.riskEpoch++
		r.needsRisk = true
		r.lastWebData2, r.lastTwapStates, r.activeTwaps = nil, nil, nil
		pending := r.riskFrame("pending")
		r.lastRisk = &pending
		gap := pending
		gap.Gap = true
		return gap
	})
}

func (r *hlUserStreamRunner) riskLocked(state string) {
	ev := r.riskFrame(state)
	r.lastRisk = &ev
	r.publishLocked(ev)
}

// Each upstream socket owns one history read. Disconnect invalidates any
// response still in flight, even when the browser subscription survives.
func (r *hlUserStreamRunner) beginRiskSync() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.riskCancel != nil {
		r.riskCancel()
		r.riskCancel = nil
	}
	r.riskEpoch++
	r.lastWebData2, r.lastTwapStates, r.activeTwaps = nil, nil, nil
	r.riskLocked("pending")
	r.needsRisk = false
	return r.riskEpoch
}

func (r *hlUserStreamRunner) finishRiskSync(epoch uint64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if epoch != r.riskEpoch {
		return
	}
	if err != nil {
		r.riskLocked("failed")
		return
	}
	r.riskLocked("ready")
}

func (s *HyperliquidAdapter) recoverStreamRisk(parent context.Context, r *hlUserStreamRunner, rec tradeaccounts.Record) {
	epoch := r.beginRiskSync()
	r.mu.Lock()
	if r.riskEpoch != epoch || r.cancel == nil || s.Closing() || s.SyncHyperliquidAddressJournal == nil {
		r.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	r.riskCancel = cancel
	s.BeginVenueWork()
	r.mu.Unlock()
	go func() {
		defer s.FinishVenueWork()
		defer cancel()
		err := s.SyncHyperliquidAddressJournal(ctx, r.network, r.address, rec.ID)
		// History can briefly lag behind a recovered socket. Retry once
		// inside the same deadline and only while the binding is current.
		if err != nil && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
				if s.Accounts.RecheckIdentity(rec) == nil {
					err = s.SyncHyperliquidAddressJournal(ctx, r.network, r.address, rec.ID)
				}
			}
		}
		if err == nil {
			err = s.Accounts.RecheckIdentity(rec)
		}
		if err == nil {
			err = ctx.Err()
		}
		r.finishRiskSync(epoch, err)
	}()
}

func (s *HyperliquidAdapter) SubscribeHyperliquidUserStream(ctx context.Context, accountID, vaultAddress string) (<-chan hyperliquid.UserStreamEvent, func(), error) {
	if s == nil {
		return nil, nil, errors.New("store unavailable")
	}
	rec, err := s.Accounts.Lookup(accountID)
	if err != nil {
		return nil, nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return nil, nil, fmt.Errorf("hl_user stream unsupported for %q", rec.Venue)
	}
	netName := strings.ToLower(strings.TrimSpace(rec.Network))
	if netName != "testnet" && netName != "mainnet" {
		return nil, nil, errors.New("missing Hyperliquid stream network")
	}
	targetAddr, err := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddress)
	if err != nil {
		return nil, nil, err
	}
	runnerKey := streamKey(rec, strings.ToLower(targetAddr))

	s.hlUserStreamsMu.Lock()
	if s.Closing() {
		s.hlUserStreamsMu.Unlock()
		return nil, nil, errors.New("workspace store closed")
	}
	if s.hlUserStreams == nil {
		s.hlUserStreams = make(map[string]*hlUserStreamRunner)
	}
	runner, ok := s.hlUserStreams[runnerKey]
	if !ok {
		runner = &hlUserStreamRunner{
			key:     runnerKey,
			network: netName,
			address: targetAddr,
			subs:    make(map[uint64]chan hyperliquid.UserStreamEvent),
		}
		s.hlUserStreams[runnerKey] = runner
	}
	runner.mu.Lock()
	s.hlUserStreamsMu.Unlock()

	ch := make(chan hyperliquid.UserStreamEvent, 64)
	runner.nextID++
	subID := runner.nextID
	runner.subs[subID] = ch
	if runner.lastRisk != nil {
		ch <- *runner.lastRisk
	}
	if runner.lastWebData2 != nil {
		cp := *runner.lastWebData2
		select {
		case ch <- cp:
		default:
		}
	}
	if runner.lastTwapStates != nil {
		cp := *runner.lastTwapStates
		select {
		case ch <- cp:
		default:
		}
	}
	needStart := runner.client == nil && runner.cancel == nil && !(s.ProviderFixture() && s.Stage4HyperliquidClient(netName) == nil)
	if needStart {
		runCtx, cancel := context.WithCancel(context.Background())
		runner.cancel = cancel
		client, startErr := hyperliquid.StartUserStream(runCtx, netName, targetAddr, func(evt hyperliquid.UserStreamEvent) {
			runner.mu.Lock()
			if runner.cancel == nil || runCtx.Err() != nil {
				runner.mu.Unlock()
				return
			}
			s.BeginVenueWork()
			runner.mu.Unlock()
			defer s.FinishVenueWork()
			if evt.Channel == "disconnected" {
				runner.beginRiskSync()
				return
			}
			if s.Accounts.RecheckIdentity(rec) != nil {
				runner.beginRiskSync()
				return
			}
			binding := HLStreamOrderBinding(rec, targetAddr, evt)
			if binding.AccountID == "" {
				return
			}
			if evt.Channel == "connected" {
				s.recoverStreamRisk(runCtx, runner, rec)
				return
			}
			lossErr := s.HandleBoundHLNotifications(evt, binding)
			runner.mu.Lock()
			switch evt.Channel {
			case "webData2":
				cp := evt
				runner.lastWebData2 = &cp
				var wd struct {
					TwapStates json.RawMessage `json:"twapStates"`
				}
				if json.Unmarshal(evt.Data, &wd) == nil && len(wd.TwapStates) > 0 {
					runner.activeTwaps = hyperliquid.ParseTwapStates(wd.TwapStates)
				}
			case "twapStates":
				cp := evt
				runner.lastTwapStates = &cp
				runner.activeTwaps = hyperliquid.ParseTwapStates(evt.Data)
			}
			runner.publishLocked(evt)
			recoverRisk := runner.needsRisk || lossErr != nil
			runner.mu.Unlock()
			if recoverRisk {
				s.recoverStreamRisk(runCtx, runner, rec)
			}
		})
		if startErr != nil {
			cancel()
			runner.cancel = nil
			delete(runner.subs, subID)
			runner.mu.Unlock()
			close(ch)
			return nil, nil, startErr
		}
		runner.client = client
	}
	runner.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			s.hlUserStreamsMu.Lock()
			runner.mu.Lock()
			if _, ok := runner.subs[subID]; ok {
				delete(runner.subs, subID)
				close(ch)
			}
			remaining := len(runner.subs)
			var cancel context.CancelFunc
			var cli *hyperliquid.UserStreamClient
			if remaining == 0 {
				cancel = runner.cancel
				cli = runner.client
				runner.cancel = nil
				runner.client = nil
				if s.hlUserStreams[runnerKey] == runner {
					delete(s.hlUserStreams, runnerKey)
				}
			}
			runner.mu.Unlock()
			s.hlUserStreamsMu.Unlock()
			if cli != nil {
				cli.Close()
			}
			if cancel != nil {
				cancel()
			}
		})
	}
	return ch, unsub, nil
}

func (s *HyperliquidAdapter) ScheduleHyperliquidJournalAutoSync(network, userAddr string) {
	if s == nil {
		return
	}
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" && netName != "mainnet" {
		return
	}
	addr := strings.TrimSpace(userAddr)
	if addr == "" {
		return
	}
	key := netName + "|" + strings.ToLower(addr)

	s.schedule(s.VenueServices, key, func(ctx context.Context) { _ = s.SyncHyperliquidAddressJournal(ctx, netName, addr, "") })
}

func (s *HyperliquidAdapter) CloseHLUserStreams() {
	if s == nil {
		return
	}
	s.stop()
	s.hlUserStreamsMu.Lock()
	runners := make([]*hlUserStreamRunner, 0, len(s.hlUserStreams))
	for k, r := range s.hlUserStreams {
		runners = append(runners, r)
		delete(s.hlUserStreams, k)
	}
	s.hlUserStreamsMu.Unlock()
	for _, r := range runners {
		r.mu.Lock()
		for id, ch := range r.subs {
			delete(r.subs, id)
			close(ch)
		}
		cli := r.client
		cancel := r.cancel
		r.client = nil
		r.cancel = nil
		r.mu.Unlock()
		if cli != nil {
			cli.Close()
		}
		if cancel != nil {
			cancel()
		}
	}
}

func (s *HyperliquidAdapter) readTwapStates(ctx context.Context, rec tradeaccounts.Record, vaultAddress string) ([]hyperliquid.TwapState, error) {
	targetAddr, err := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddress)
	if err != nil {
		return nil, err
	}
	netName := strings.ToLower(strings.TrimSpace(rec.Network))
	if netName != "testnet" && netName != "mainnet" {
		return nil, errors.New("invalid Hyperliquid stream network")
	}
	runnerKey := streamKey(rec, strings.ToLower(targetAddr))
	s.hlUserStreamsMu.Lock()
	runner := s.hlUserStreams[runnerKey]
	s.hlUserStreamsMu.Unlock()
	if runner == nil {
		return []hyperliquid.TwapState{}, nil
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.activeTwaps) == 0 {
		return []hyperliquid.TwapState{}, nil
	}
	out := make([]hyperliquid.TwapState, len(runner.activeTwaps))
	copy(out, runner.activeTwaps)
	return out, nil
}

func HLStreamOrderBinding(rec tradeaccounts.Record, target string, evt hyperliquid.UserStreamEvent) trade.VenueOrderRef {
	if rec.AccountType != "hyperliquid_api" || target == "" || !strings.EqualFold(evt.User, target) || !strings.EqualFold(evt.Network, rec.Network) {
		return trade.VenueOrderRef{}
	}
	vault := target
	if strings.EqualFold(target, strings.TrimSpace(rec.MainAddress)) {
		vault = ""
	}
	return trade.VenueOrderRef{AccountID: "venue:" + rec.ID, Venue: marketdata.VenueHyperliquid, Network: rec.Network, VaultAddress: vault}
}

func (s *HyperliquidAdapter) HandleBoundHLNotifications(evt hyperliquid.UserStreamEvent, binding trade.VenueOrderRef) error {
	if s == nil || len(evt.Data) == 0 {
		return nil
	}
	venue := marketdata.VenueHyperliquid
	if strings.EqualFold(evt.Network, "testnet") {
		venue = marketdata.VenueHyperliquidTestnet
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var lossErr error
	shouldAutoSync := false

	switch evt.Channel {
	case "twapStates":
		if binding.AccountID != "" {
			if ts := s.LoadedOrExistingTradeService(); ts != nil {
				for _, tw := range hyperliquid.ParseTwapStates(evt.Data) {
					ReconcileTWAP(ctx, ts, binding, tw)
				}
			}
		}
	case "orderUpdates":
		var updates []struct {
			Order struct {
				Coin     string `json:"coin"`
				Side     string `json:"side"`
				LimitPx  string `json:"limitPx"`
				Sz       string `json:"sz"`
				OrigSz   string `json:"origSz"`
				Oid      uint64 `json:"oid"`
				ClientID string `json:"cloid"`
			} `json:"order"`
			Status          string `json:"status"`
			StatusTimestamp int64  `json:"statusTimestamp"`
		}
		if err := json.Unmarshal(evt.Data, &updates); err != nil {
			return nil
		}
		for _, u := range updates {
			st := strings.TrimSpace(u.Status)
			lowSt := strings.ToLower(st)
			coin := strings.TrimSpace(u.Order.Coin)
			if coin == "" {
				continue
			}
			sideWord := "SELL"
			if strings.EqualFold(u.Order.Side, "B") || strings.EqualFold(u.Order.Side, "buy") {
				sideWord = "BUY"
			}
			sz := u.Order.OrigSz
			if sz == "" {
				sz = u.Order.Sz
			}
			ref := binding
			ref.OrderID = strconv.FormatUint(u.Order.Oid, 10)
			ref.Symbol = coin
			if ref.AccountID != "" && u.Order.Oid > 0 {
				if ts := s.LoadedOrExistingTradeService(); ts != nil {
					ReconcileHyperliquid(ctx, ts, ref, hyperliquid.HistoricalOrder{OrderID: u.Order.Oid, Coin: coin, Status: st, Side: u.Order.Side, OrigSz: u.Order.OrigSz, Sz: u.Order.Sz, ClientOrderID: u.Order.ClientID, StatusTimestamp: u.StatusTimestamp})
				}
			}
			dedupe := fmt.Sprintf("hl-ws:order:%s:%s:%s:%s:%d:%s", evt.Network, evt.User, binding.AccountID, coin, u.Order.Oid, lowSt)
			switch {
			case strings.Contains(lowSt, "liquidated"):
				shouldAutoSync = true
				s.RecordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "critical",
					Tone:      "error",
					Category:  "liquidation",
					EventKey:  "liquidations",
					Sound:     "error",
					Venue:     venue,
					Symbol:    coin,
					Title:     fmt.Sprintf("Liquidation: %s", coin),
					Body:      fmt.Sprintf("%s %s @ %s (%s)", sideWord, sz, u.Order.LimitPx, st),
					DedupeKey: dedupe,
				})
			case lowSt == "filled":
				// userEvents.fills (and live submit receipt) emit the canonical fill toast with exact price & PnL;
				// keep shouldAutoSync=true here without duplicating the notification.
				shouldAutoSync = true
			case strings.Contains(lowSt, "rejected") || strings.Contains(lowSt, "margincanceled"):
				s.RecordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "warn",
					Tone:      "error",
					Category:  "reject",
					EventKey:  "rejections",
					Sound:     "error",
					Venue:     venue,
					Symbol:    coin,
					Title:     fmt.Sprintf("Order rejected: %s", coin),
					Body:      fmt.Sprintf("%s %s @ %s (%s)", sideWord, sz, u.Order.LimitPx, st),
					DedupeKey: dedupe,
				})
			case strings.Contains(lowSt, "canceled"):
				s.RecordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "info",
					Tone:      "info",
					Category:  "cancel",
					EventKey:  "cancels",
					Sound:     "fill",
					Venue:     venue,
					Symbol:    coin,
					Title:     fmt.Sprintf("Order cancelled: %s", coin),
					Body:      fmt.Sprintf("%s %s @ %s", sideWord, sz, u.Order.LimitPx),
					DedupeKey: dedupe,
				})
			}
		}

	case "userEvents":
		var payload struct {
			IsSnapshot  bool                   `json:"isSnapshot"`
			Fills       []hyperliquid.UserFill `json:"fills"`
			Liquidation *struct {
				Lid               uint64 `json:"lid"`
				LiquidatedUser    string `json:"liquidated_user"`
				LiquidatedNtlPos  string `json:"liquidated_ntl_pos"`
				LiquidatedAcctPos string `json:"liquidated_account_value"`
			} `json:"liquidation"`
		}
		if err := json.Unmarshal(evt.Data, &payload); err != nil {
			return nil
		}
		user := strings.ToLower(strings.TrimSpace(evt.User))
		account, bound := strings.CutPrefix(binding.AccountID, "venue:")
		if bound && strings.TrimSpace(account) != "" && user != "" && binding.Venue == marketdata.VenueHyperliquid &&
			strings.EqualFold(binding.Network, evt.Network) && (binding.VaultAddress == "" || strings.EqualFold(binding.VaultAddress, user)) && len(payload.Fills) > 0 {
			ts, err := s.TradeService()
			if err != nil {
				return err
			}
			lossErr = ReconcileHLFills(ctx, ts, binding, payload.Fills, nil)
			// Snapshots restore risk through the same idempotent ledger. Only
			// user-facing alerts and auto-sync are suppressed for historical fills.
			if err := recordHLLosses(ctx, ts, binding, user, payload.Fills, nil); err != nil {
				lossErr = errors.Join(lossErr, err)
				s.NotifyLossGap(ctx, venue, binding.AccountID, err)
			}
		}
		if payload.IsSnapshot {
			return lossErr
		}
		if len(payload.Fills) > 0 || payload.Liquidation != nil {
			shouldAutoSync = true
		}
		for _, f := range payload.Fills {
			coin := strings.TrimSpace(f.Coin)
			if coin == "" {
				continue
			}
			sideWord := "SELL"
			if strings.EqualFold(f.Side, "B") || strings.EqualFold(f.Side, "buy") {
				sideWord = "BUY"
			}
			body := fmt.Sprintf("%s %s @ %s", sideWord, f.Sz, f.Px)
			// Preserve existing order-toast coalescing with the submission response.
			fillDedupe := fmt.Sprintf("hl-ws:fill:%d:%d", f.Tid, f.Oid)
			if f.Oid > 0 {
				fillDedupe = fmt.Sprintf("hl-fill:%d", f.Oid)
			}
			if pnl, err := strconv.ParseFloat(strings.TrimSpace(f.ClosedPnl), 64); err == nil && pnl != 0 {
				body = fmt.Sprintf("%s (PnL $%.2f)", body, pnl)
			}
			if f.Dir != "" {
				body = fmt.Sprintf("%s · %s", body, f.Dir)
			}
			s.RecordTradeNotification(ctx, trade.TradeNotification{
				Severity:  "info",
				Tone:      "success",
				Category:  "fill",
				EventKey:  "fills",
				Sound:     "fill",
				Venue:     venue,
				Symbol:    coin,
				Title:     fmt.Sprintf("Order filled: %s %s", sideWord, coin),
				Body:      body,
				DedupeKey: fillDedupe,
			})
		}
		if payload.Liquidation != nil {
			s.RecordTradeNotification(ctx, trade.TradeNotification{
				Severity:  "critical",
				Tone:      "error",
				Category:  "liquidation",
				EventKey:  "liquidations",
				Sound:     "error",
				Venue:     venue,
				Symbol:    "ACCOUNT",
				Title:     "Liquidation event",
				Body:      fmt.Sprintf("Liquidated notional $%s (account value $%s)", payload.Liquidation.LiquidatedNtlPos, payload.Liquidation.LiquidatedAcctPos),
				DedupeKey: fmt.Sprintf("hl-ws:liq:%d", payload.Liquidation.Lid),
			})
		}
	}

	if shouldAutoSync && strings.TrimSpace(evt.User) != "" {
		s.ScheduleHyperliquidJournalAutoSync(evt.Network, evt.User)
	}
	return lossErr
}

func (s *HyperliquidAdapter) ResolveHyperliquidReadAddress(ctx context.Context, rec tradeaccounts.Record, vaultOverride string) (string, error) {
	pinnedVault := ""
	if _, cs, ok := s.ResolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID); ok && cs != nil {
		if _, v := s.nextHyperliquidCustodyV2KeyState(ctx, cs, rec.ID); v != "" {
			pinnedVault = v
		}
	}
	reqVault := strings.TrimSpace(vaultOverride)
	if reqVault != "" {
		canonVault, err := venuecrypto.ValidateEthereumAddress(reqVault)
		if err != nil {
			return "", errors.New("invalid vaultAddress (expected 0x-prefixed 20-byte hex)")
		}
		if pinnedVault != "" && !strings.EqualFold(canonVault, pinnedVault) {
			return "", fmt.Errorf("vaultAddress %s blocked by pinned Custody V2 vault %s", canonVault, pinnedVault)
		}
		return canonVault, nil
	}
	if pinnedVault != "" {
		return pinnedVault, nil
	}
	if strings.TrimSpace(rec.VaultAddress) != "" {
		if canonVault, err := venuecrypto.ValidateEthereumAddress(rec.VaultAddress); err == nil {
			return canonVault, nil
		}
	}
	queryAddr := strings.TrimSpace(rec.MainAddress)
	if queryAddr == "" {
		return "", errors.New("Hyperliquid address missing")
	}
	return queryAddr, nil
}
