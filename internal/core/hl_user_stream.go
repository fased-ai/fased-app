package core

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
	lastWebData2   *hyperliquid.UserStreamEvent
	lastTwapStates *hyperliquid.UserStreamEvent
	activeTwaps    []hyperliquid.TwapState
}

func (s *Store) subscribeHyperliquidUserStream(ctx context.Context, accountID, vaultAddress string) (<-chan hyperliquid.UserStreamEvent, func(), error) {
	if s == nil {
		return nil, nil, errors.New("store unavailable")
	}
	rec, err := s.loadVenueAccountRecord(accountID)
	if err != nil {
		return nil, nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return nil, nil, fmt.Errorf("hl_user stream unsupported for %q", rec.Venue)
	}
	targetAddr, err := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddress)
	if err != nil {
		return nil, nil, err
	}
	netName := strings.ToLower(strings.TrimSpace(rec.Network))
	if netName != "testnet" {
		netName = "mainnet"
	}
	runnerKey := netName + "|" + strings.ToLower(targetAddr)

	s.hlUserStreamsMu.Lock()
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
	s.hlUserStreamsMu.Unlock()

	ch := make(chan hyperliquid.UserStreamEvent, 64)
	runner.mu.Lock()
	runner.nextID++
	subID := runner.nextID
	runner.subs[subID] = ch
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
	needStart := runner.client == nil && runner.cancel == nil && !(s.providerFixture && s.stage4HyperliquidClient(netName) == nil)
	if needStart {
		runCtx, cancel := context.WithCancel(context.Background())
		runner.cancel = cancel
		client, startErr := hyperliquid.StartUserStream(runCtx, netName, targetAddr, func(evt hyperliquid.UserStreamEvent) {
			s.handleHyperliquidUserStreamNotifications(evt)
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
			for _, subCh := range runner.subs {
				select {
				case subCh <- evt:
				default:
					select {
					case <-subCh:
					default:
					}
					select {
					case subCh <- evt:
					default:
					}
				}
			}
			runner.mu.Unlock()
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
			delete(runner.subs, subID)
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
			close(ch)
		})
	}
	return ch, unsub, nil
}

var hlJournalAutoSyncDelay = 2500 * time.Millisecond

func (s *Store) scheduleHyperliquidJournalAutoSync(network, userAddr string) {
	if s == nil {
		return
	}
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" {
		netName = "mainnet"
	}
	addr := strings.TrimSpace(userAddr)
	if addr == "" {
		return
	}
	key := netName + "|" + strings.ToLower(addr)

	s.hlAutoSyncMu.Lock()
	if s.hlAutoSyncTimers == nil {
		s.hlAutoSyncTimers = make(map[string]*time.Timer)
	}
	if prev := s.hlAutoSyncTimers[key]; prev != nil {
		prev.Stop()
	}
	delay := hlJournalAutoSyncDelay
	if delay <= 0 {
		delay = 2500 * time.Millisecond
	}
	var t *time.Timer
	t = time.AfterFunc(delay, func() {
		s.hlAutoSyncMu.Lock()
		if s.hlAutoSyncTimers != nil && s.hlAutoSyncTimers[key] == t {
			delete(s.hlAutoSyncTimers, key)
		}
		s.hlAutoSyncMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.syncHyperliquidAddressJournal(ctx, netName, addr)
	})
	s.hlAutoSyncTimers[key] = t
	s.hlAutoSyncMu.Unlock()
}

func (s *Store) closeHLUserStreams() {
	if s == nil {
		return
	}
	s.hlAutoSyncMu.Lock()
	for k, t := range s.hlAutoSyncTimers {
		if t != nil {
			t.Stop()
		}
		delete(s.hlAutoSyncTimers, k)
	}
	s.hlAutoSyncMu.Unlock()

	s.hlUserStreamsMu.Lock()
	runners := make([]*hlUserStreamRunner, 0, len(s.hlUserStreams))
	for k, r := range s.hlUserStreams {
		runners = append(runners, r)
		delete(s.hlUserStreams, k)
	}
	s.hlUserStreamsMu.Unlock()
	for _, r := range runners {
		r.mu.Lock()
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

func (s *Store) GetCachedHyperliquidTwapStates(ctx context.Context, accountID, vaultAddress string) ([]hyperliquid.TwapState, error) {
	if s == nil {
		return nil, errors.New("store unavailable")
	}
	rec, err := s.loadVenueAccountRecord(accountID)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return nil, errors.New("twap states only apply to Hyperliquid accounts")
	}
	targetAddr, err := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddress)
	if err != nil {
		return nil, err
	}
	netName := strings.ToLower(strings.TrimSpace(rec.Network))
	if netName != "testnet" {
		netName = "mainnet"
	}
	runnerKey := netName + "|" + strings.ToLower(targetAddr)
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

func (s *Store) handleHyperliquidUserStreamNotifications(evt hyperliquid.UserStreamEvent) {
	if s == nil || len(evt.Data) == 0 {
		return
	}
	venue := marketdata.VenueHyperliquid
	if strings.EqualFold(evt.Network, "testnet") {
		venue = marketdata.VenueHyperliquidTestnet
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	shouldAutoSync := false

	switch evt.Channel {
	case "orderUpdates":
		var updates []struct {
			Order struct {
				Coin    string `json:"coin"`
				Side    string `json:"side"`
				LimitPx string `json:"limitPx"`
				Sz      string `json:"sz"`
				OrigSz  string `json:"origSz"`
				Oid     uint64 `json:"oid"`
			} `json:"order"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(evt.Data, &updates); err != nil {
			return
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
			dedupe := fmt.Sprintf("hl-ws:order:%d:%s", u.Order.Oid, lowSt)
			switch {
			case strings.Contains(lowSt, "liquidated"):
				shouldAutoSync = true
				s.recordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "critical",
					Tone:      "error",
					Category:  "liquidation",
					EventKey:  "liquidations",
					Sound:     "error",
					Venue:     venue,
					Symbol:    coin,
					Title:     fmt.Sprintf("Hyperliquid liquidation: %s", coin),
					Body:      fmt.Sprintf("%s order #%d status: %s (%s @ %s)", sideWord, u.Order.Oid, st, sz, u.Order.LimitPx),
					DedupeKey: dedupe,
				})
			case lowSt == "filled":
				// userEvents.fills (and live submit receipt) emit the canonical fill toast with exact price & PnL;
				// keep shouldAutoSync=true here without duplicating the notification.
				shouldAutoSync = true
				if u.Order.Oid > 0 {
					if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
						ts.MarkVenueOrderTerminal(ctx, strconv.FormatUint(u.Order.Oid, 10), trade.StatusFilled)
					}
				}
			case strings.Contains(lowSt, "rejected") || strings.Contains(lowSt, "margincanceled"):
				if u.Order.Oid > 0 {
					if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
						ts.MarkVenueOrderTerminal(ctx, strconv.FormatUint(u.Order.Oid, 10), trade.StatusCancelled)
					}
				}
				s.recordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "warn",
					Tone:      "error",
					Category:  "reject",
					EventKey:  "rejections",
					Sound:     "error",
					Venue:     venue,
					Symbol:    coin,
					Title:     fmt.Sprintf("Hyperliquid order rejected: %s", coin),
					Body:      fmt.Sprintf("%s %s @ %s (%s)", sideWord, sz, u.Order.LimitPx, st),
					DedupeKey: dedupe,
				})
			case strings.Contains(lowSt, "canceled"):
				if u.Order.Oid > 0 {
					if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
						ts.MarkVenueOrderTerminal(ctx, strconv.FormatUint(u.Order.Oid, 10), trade.StatusCancelled)
					}
				}
				s.recordTradeNotification(ctx, trade.TradeNotification{
					Severity:  "info",
					Tone:      "info",
					Category:  "cancel",
					EventKey:  "cancels",
					Sound:     "fill",
					Venue:     venue,
					Symbol:    coin,
					Title:     fmt.Sprintf("Hyperliquid order cancelled: %s", coin),
					Body:      fmt.Sprintf("%s %s @ %s (%s, oid #%d)", sideWord, sz, u.Order.LimitPx, st, u.Order.Oid),
					DedupeKey: dedupe,
				})
			}
		}

	case "userEvents":
		var payload struct {
			IsSnapshot bool `json:"isSnapshot"`
			Fills      []struct {
				Coin      string `json:"coin"`
				Px        string `json:"px"`
				Sz        string `json:"sz"`
				Side      string `json:"side"`
				ClosedPnl string `json:"closedPnl"`
				Dir       string `json:"dir"`
				Oid       uint64 `json:"oid"`
				Tid       uint64 `json:"tid"`
			} `json:"fills"`
			Liquidation *struct {
				Lid               uint64 `json:"lid"`
				LiquidatedUser    string `json:"liquidated_user"`
				LiquidatedNtlPos  string `json:"liquidated_ntl_pos"`
				LiquidatedAcctPos string `json:"liquidated_account_value"`
			} `json:"liquidation"`
		}
		if err := json.Unmarshal(evt.Data, &payload); err != nil || payload.IsSnapshot {
			return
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
			fillDedupe := fmt.Sprintf("hl-ws:fill:%d:%d", f.Tid, f.Oid)
			if f.Oid > 0 {
				fillDedupe = fmt.Sprintf("hl-fill:%d", f.Oid)
			}
			if pnl, err := strconv.ParseFloat(strings.TrimSpace(f.ClosedPnl), 64); err == nil && pnl != 0 {
				body = fmt.Sprintf("%s (PnL $%.2f)", body, pnl)
				if pnl < 0 && !payload.IsSnapshot {
					s.recordExternalFillLossOnce(ctx, fillDedupe, -pnl)
				}
			}
			if f.Dir != "" {
				body = fmt.Sprintf("%s · %s", body, f.Dir)
			}
			s.recordTradeNotification(ctx, trade.TradeNotification{
				Severity:  "info",
				Tone:      "success",
				Category:  "fill",
				EventKey:  "fills",
				Sound:     "fill",
				Venue:     venue,
				Symbol:    coin,
				Title:     fmt.Sprintf("Hyperliquid fill: %s %s", sideWord, coin),
				Body:      body,
				DedupeKey: fillDedupe,
			})
		}
		if payload.Liquidation != nil {
			s.recordTradeNotification(ctx, trade.TradeNotification{
				Severity:  "critical",
				Tone:      "error",
				Category:  "liquidation",
				EventKey:  "liquidations",
				Sound:     "error",
				Venue:     venue,
				Symbol:    "ACCOUNT",
				Title:     "Hyperliquid liquidation event",
				Body:      fmt.Sprintf("Liquidated notional $%s (account value $%s)", payload.Liquidation.LiquidatedNtlPos, payload.Liquidation.LiquidatedAcctPos),
				DedupeKey: fmt.Sprintf("hl-ws:liq:%d", payload.Liquidation.Lid),
			})
		}
	}

	if shouldAutoSync && strings.TrimSpace(evt.User) != "" {
		s.scheduleHyperliquidJournalAutoSync(evt.Network, evt.User)
	}
}

func (s *Store) resolveHyperliquidReadAddress(ctx context.Context, rec venueAccountRecord, vaultOverride string) (string, error) {
	pinnedVault := ""
	if _, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID); ok && cs != nil {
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
	queryAddr := nonEmpty(strings.TrimSpace(rec.MainAddress), strings.TrimSpace(rec.AgentAddress))
	if queryAddr == "" {
		return "", errors.New("Hyperliquid address missing")
	}
	return queryAddr, nil
}
