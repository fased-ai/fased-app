package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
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

	mu     sync.Mutex
	subs   map[uint64]chan hyperliquid.UserStreamEvent
	nextID uint64
	client *hyperliquid.UserStreamClient
	cancel context.CancelFunc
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
	needStart := runner.client == nil && runner.cancel == nil && !(s.providerFixture && s.stage4HyperliquidClient(netName) == nil)
	if needStart {
		runCtx, cancel := context.WithCancel(context.Background())
		runner.cancel = cancel
		client, startErr := hyperliquid.StartUserStream(runCtx, netName, targetAddr, func(evt hyperliquid.UserStreamEvent) {
			runner.mu.Lock()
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

func (s *Store) closeHLUserStreams() {
	if s == nil {
		return
	}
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
