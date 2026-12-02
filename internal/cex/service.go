package cex

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

const hardMaxCappedOrderMicroUSD uint64 = 250_000_000

// Config parameterizes the Stage 5 CEX execution service.
type Config struct {
	DataDir      string
	FixtureMode  bool
	Now          func() time.Time
	SecretSource providersecrets.Source
}

// Service coordinates trade-only CEX credential sealing, permission checks,
// multi-venue signing, and compile-time locked paper/testnet order routing.
type Service struct {
	store            *store
	client           *Client
	fixtureMode      bool
	now              func() time.Time
	mu               sync.RWMutex
	cappedEnabled    bool
	maxOrderMicroUSD uint64
}

// ConfigureMainnetCapped unlocks opt-in small-cap Mainnet CEX routing within hard
// $250/order and mandatory trade-only permission guarantees.
func (s *Service) ConfigureMainnetCapped(maxOrderMicroUSD uint64) error {
	if s == nil {
		return errors.New("cex service closed")
	}
	if maxOrderMicroUSD == 0 || maxOrderMicroUSD > hardMaxCappedOrderMicroUSD {
		return errors.New("cex mainnet-capped max order must be between 1 and 250000000 micro-USD ($250)")
	}
	s.mu.Lock()
	s.cappedEnabled = true
	s.maxOrderMicroUSD = maxOrderMicroUSD
	s.mu.Unlock()
	return nil
}

func (s *Service) cappedPolicy() (bool, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cappedEnabled, s.maxOrderMicroUSD
}

// NewService opens <dataDir>/cex/cex.sqlite and initializes an SSRF-safe CEX router.
func NewService(cfg Config) (*Service, error) {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	st, err := openStore(cfg.DataDir, nowFn, cfg.SecretSource)
	if err != nil {
		return nil, err
	}
	return &Service{
		store:       st,
		client:      NewClient(),
		fixtureMode: cfg.FixtureMode,
		now:         nowFn,
	}, nil
}

// Close releases SQLite connections and wipes in-memory master key material.
func (s *Service) Close() error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.close()
}

// Status returns Stage 5 CEX locks, venue metadata, non-secret credentials, and recent orders.
func (s *Service) Status(ctx context.Context) (StatusView, error) {
	if s == nil || s.store == nil {
		return StatusView{}, errors.New("cex service closed")
	}
	creds, err := s.store.listCredentials(ctx)
	if err != nil {
		return StatusView{}, err
	}
	orders, err := s.store.listOrders(ctx, 25)
	if err != nil {
		return StatusView{}, err
	}
	capped, maxUSD := s.cappedPolicy()
	return StatusView{
		ActivationEnabled: CEXActivationEnabled,
		MainnetLocked:     !CEXActivationEnabled && !capped,
		CappedMode:        capped,
		MaxOrderMicroUSD:  maxUSD,
		KeyStorage:        s.store.keyStorage,
		SupportedVenues:   SupportedVenues(),
		Credentials:       creds,
		RecentOrders:      orders,
		FixtureMode:       s.fixtureMode,
	}, nil
}

// SaveCredential validates trade-only scopes (denying withdrawal/transfer permissions),
// refuses mainnet when CEXActivationEnabled is false, and seals the credential at rest.
func (s *Service) SaveCredential(ctx context.Context, in CredentialInput) (CredentialStatus, error) {
	if s == nil || s.store == nil {
		return CredentialStatus{}, errors.New("cex service closed")
	}
	capped, _ := s.cappedPolicy()
	if err := validateCredentialInput(&in, capped); err != nil {
		return CredentialStatus{}, err
	}
	defer func() {
		in.APIKey = ""
		in.APISecret = ""
		in.Passphrase = ""
	}()
	return s.store.saveCredential(ctx, in)
}

// DeleteCredential removes sealed credentials for a CEX venue.
func (s *Service) DeleteCredential(ctx context.Context, venue string) error {
	if s == nil || s.store == nil {
		return errors.New("cex service closed")
	}
	v := strings.ToLower(strings.TrimSpace(venue))
	if !ValidVenue(v) {
		return errors.New("unsupported cex venue")
	}
	return s.store.deleteCredential(ctx, v)
}

// SubmitOrder validates order bounds, enforces CEXActivationEnabled compile lock
// and trade-only credential scopes, computes a signed envelope digest, and records
// a deterministic paper/sandbox receipt.
func (s *Service) SubmitOrder(ctx context.Context, req OrderRequest) (OrderReceipt, error) {
	if s == nil || s.store == nil {
		return OrderReceipt{}, errors.New("cex service closed")
	}
	_, maxUSD := s.cappedPolicy()
	if err := validateOrderRequest(&req, maxUSD); err != nil {
		return OrderReceipt{}, err
	}

	var apiKey, secret string
	st, payload, err := s.store.loadSealedCredential(ctx, req.Venue)
	if err != nil && !errors.Is(err, ErrCredentialNotFound) {
		return OrderReceipt{}, err
	}
	if err == nil {
		if !st.WithdrawalDisabled {
			return OrderReceipt{}, ErrWithdrawalScopeDenied
		}
		if _, pErr := VerifyTradeOnlyPermissions(req.Venue, st.Permissions); pErr != nil {
			return OrderReceipt{}, pErr
		}
		apiKey = payload.APIKey
		secret = payload.APISecret
		defer func() {
			payload.APIKey = ""
			payload.APISecret = ""
			payload.Passphrase = ""
		}()
	}

	now := s.now().UTC()
	if req.Environment == "mainnet" && maxUSD > 0 {
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Unix()
		dayEnd := dayStart + 86400
		spentUSD, spendErr := s.store.dailyMainnetSpendUSD(ctx, dayStart, dayEnd)
		if spendErr != nil {
			return OrderReceipt{}, spendErr
		}
		const maxDailyMainnetUSD = 1000.0
		orderUSD := req.Quantity * req.Price
		if spentUSD+orderUSD > maxDailyMainnetUSD {
			return OrderReceipt{}, fmt.Errorf("cex mainnet daily spend cap ($%.0f) exceeded (spent=$%.2f, order=$%.2f)", maxDailyMainnetUSD, spentUSD, orderUSD)
		}
	}
	tsMs := fmt.Sprintf("%d", now.UnixMilli())
	digest, err := SignOrderDigest(req.Venue, apiKey, secret, tsMs, req)
	if err != nil {
		return OrderReceipt{}, err
	}

	idBytes := make([]byte, 8)
	_, _ = rand.Read(idBytes)
	orderID := "cex-" + hex.EncodeToString(idBytes)
	if req.ClientOrderID == "" {
		req.ClientOrderID = orderID
	}
	broker := onchain.EffectiveVenueBrokerTag(req.Venue)

	status := "paper_simulated"
	msg := fmt.Sprintf("%s %s %.6g %s recorded in paper mode (mainnet locked)", req.Venue, req.Side, req.Quantity, req.Symbol)
	if req.Environment == "mainnet" && maxUSD > 0 {
		status = "mainnet_capped_signed"
		msg = fmt.Sprintf("%s %s %.6g %s signed under mainnet-capped ($%g cap)", req.Venue, req.Side, req.Quantity, req.Symbol, float64(maxUSD)/1_000_000)
	} else if !req.SimulateOnly && req.Environment != "paper" && secret != "" {
		status = "testnet_signed_dryrun"
		msg = fmt.Sprintf("%s %s %.6g %s signed for %s sandbox (live mainnet locked)", req.Venue, req.Side, req.Quantity, req.Symbol, req.Environment)
	}

	rec := OrderReceipt{
		ID:          orderID,
		Venue:       req.Venue,
		Symbol:      req.Symbol,
		Side:        req.Side,
		OrderType:   req.OrderType,
		Quantity:    req.Quantity,
		Price:       req.Price,
		Environment: req.Environment,
		Status:      status,
		Simulated:   true,
		Digest:      digest,
		BrokerTag:   broker.Tag,
		Message:     msg,
		CreatedAt:   now.Unix(),
	}
	if err := s.store.appendOrder(ctx, rec); err != nil {
		return OrderReceipt{}, err
	}
	return rec, nil
}

// ValidateLiveOrderPolicy validates order bounds and enforces the $1,000/day mainnet-capped
// spend budget without recording a simulated order beforehand (so failed live submissions
// do not permanently consume the daily budget).
func (s *Service) ValidateLiveOrderPolicy(ctx context.Context, req OrderRequest) error {
	if s == nil || s.store == nil {
		return errors.New("cex service closed")
	}
	_, maxUSD := s.cappedPolicy()
	if err := validateOrderRequest(&req, maxUSD); err != nil {
		return err
	}
	now := s.now().UTC()
	if req.Environment == "mainnet" && maxUSD > 0 {
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Unix()
		dayEnd := dayStart + 86400
		spentUSD, spendErr := s.store.dailyMainnetSpendUSD(ctx, dayStart, dayEnd)
		if spendErr != nil {
			return spendErr
		}
		const maxDailyMainnetUSD = 1000.0
		orderUSD := req.Quantity * req.Price
		if spentUSD+orderUSD > maxDailyMainnetUSD {
			return fmt.Errorf("cex mainnet daily spend cap ($%.0f) exceeded (spent=$%.2f, order=$%.2f)", maxDailyMainnetUSD, spentUSD, orderUSD)
		}
	}
	return nil
}

// RecordLiveOrder persists a confirmed/submitted live exchange order receipt (including
// its real ExchangeOrderID) into cex.sqlite for audit and daily mainnet spend accounting.
func (s *Service) RecordLiveOrder(ctx context.Context, rec OrderReceipt) error {
	if s == nil || s.store == nil {
		return errors.New("cex service closed")
	}
	return s.store.appendOrder(ctx, rec)
}

// Client returns the underlying SSRF-hardened CEX HTTP client.
func (s *Service) Client() *Client {
	if s == nil {
		return NewClient()
	}
	return s.client
}
