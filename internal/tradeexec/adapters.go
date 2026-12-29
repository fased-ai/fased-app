package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// VenueServices contains the shared application capabilities used by both
// adapters. Each adapter owns its protocol state for one workspace.
type VenueServices struct {
	feeATAs                      sync.Map // cluster, treasury and mint within this workspace
	IsGlobalKillActive           func(context.Context) bool
	TradeAccounts                func() tradeaccounts.Service
	Reviews                      *Preparations
	Accounts                     *tradeaccounts.Book
	VenueClients                 *Clients
	Now                          func() time.Time
	ProviderFixture              func() bool
	Closing                      func() bool
	BeginVenueWork               func() context.Context
	FinishVenueWork              func()
	CustodyBackend               func() (custody.Backend, error)
	LiveCustodyEnabled           func() bool
	ActiveFeeTier                func(context.Context) string
	TradeService                 func() (*trade.Service, error)
	LoadedOrExistingTradeService func() *trade.Service
	RecordTradeNotification      func(context.Context, trade.TradeNotification)
	NotifyLossGap                func(context.Context, string, string, error)
}

type HyperliquidAdapter struct {
	*VenueServices
	LoadedMarketDataService func() *marketdata.Service
	Stage4HyperliquidClient func(string) *hyperliquid.Client
	Stage4MainnetCapped     func() (bool, uint64)

	IsCustodyGlobalFrozen func(context.Context) bool
	LegacySecretKey       func(bool) ([]byte, error)

	SyncHyperliquidAddressJournal func(context.Context, string, string, string) error
	hlUserStreamsMu               sync.Mutex
	hlUserStreams                 map[string]*hlUserStreamRunner
	journalTimers
	hlLevSyncMu     sync.Mutex
	hlLevSynced     map[string]hlLevSyncState
	hlPinnedVaultMu sync.Mutex
	hlPinnedVault   map[string]string
}

type LighterAdapter struct {
	*VenueServices
	IsExternalKillActiveForTrade func(context.Context) bool

	SyncJournal          func(context.Context, tradeaccounts.Record)
	lighterAuthMu        sync.Mutex
	lighterAuthCache     map[lighterIdentity]custody.LighterAuthTokenResult
	lighterUserStreamsMu sync.Mutex
	lighterUserStreams   map[string]*lighterUserStreamRunner
	journalTimers
	ControlledWS map[string]string
}

var ErrGlobalKillSwitchActive = errors.New("global kill switch is active")

func nonEmpty(v, fallback string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return fallback
}

// The callback is admitted while the timer lock is held so teardown can
// cancel pending work and then wait for callbacks that have already started.
type journalTimers struct {
	mu           sync.Mutex
	timers       map[string]*time.Timer
	JournalDelay time.Duration
}

func (q *journalTimers) schedule(s *VenueServices, key string, syncJournal func(context.Context)) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if s.Closing() {
		return
	}
	if q.timers == nil {
		q.timers = make(map[string]*time.Timer)
	}
	if prev := q.timers[key]; prev != nil {
		prev.Stop()
	}
	delay := q.JournalDelay
	if delay <= 0 {
		delay = 2500 * time.Millisecond
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		q.mu.Lock()
		if q.timers[key] != timer || s.Closing() {
			q.mu.Unlock()
			return
		}
		delete(q.timers, key)
		parent := s.BeginVenueWork()
		q.mu.Unlock()
		defer s.FinishVenueWork()
		ctx, cancel := context.WithTimeout(parent, 20*time.Second)
		defer cancel()
		syncJournal(ctx)
	})
	q.timers[key] = timer
}

func (q *journalTimers) stop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, t := range q.timers {
		t.Stop()
	}
	clear(q.timers)
}

func (q *journalTimers) PendingJournalSyncs() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.timers)
}

type CreateVenueAccountRequest struct {
	Name                string                           `json:"name"`
	AccountType         string                           `json:"accountType"` // hyperliquid_api | lighter_api
	Venue               string                           `json:"venue"`
	Network             string                           `json:"network,omitempty"`
	MainAddress         string                           `json:"mainAddress,omitempty"`
	AgentAddress        string                           `json:"agentAddress,omitempty"`
	VaultAddress        string                           `json:"vaultAddress,omitempty"`
	LighterAccountIndex int64                            `json:"lighterAccountIndex,omitempty"`
	LighterApiKeyIndex  *uint8                           `json:"lighterApiKeyIndex,omitempty"`
	LighterPrivateKey   string                           `json:"lighterPrivateKey,omitempty"`
	AgentPrivateKey     string                           `json:"agentPrivateKey,omitempty"`
	GenerateAgentKey    bool                             `json:"generateAgentKey,omitempty"`
	WithdrawalsEnabled  bool                             `json:"withdrawalsEnabled,omitempty"`
	BuilderFeeApproved  bool                             `json:"builderFeeApproved,omitempty"`
	Policy              tradeaccounts.VenueAccountPolicy `json:"policy"`
}

// Called after subscriptions and their outstanding callbacks have drained.
// A reopened workspace may bind different credentials to the same local ID.
func (s *HyperliquidAdapter) ResetAccountState() {
	s.hlPinnedVaultMu.Lock()
	clear(s.hlPinnedVault)
	s.hlPinnedVaultMu.Unlock()
	s.hlLevSyncMu.Lock()
	clear(s.hlLevSynced)
	s.hlLevSyncMu.Unlock()
}

func (s *LighterAdapter) ResetAccountState() {
	s.lighterAuthMu.Lock()
	clear(s.lighterAuthCache)
	s.lighterAuthMu.Unlock()
}

func EnrollAccount(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, req CreateVenueAccountRequest) (tradeaccounts.VenueAccountPublic, error) {
	if req.BuilderFeeApproved {
		return tradeaccounts.VenueAccountPublic{}, errors.New("verify builder approval through Hyperliquid")
	}
	rec, err := tradeaccounts.NewRecord(req.Name, req.Venue, req.AccountType, req.Network, req.Policy, req.WithdrawalsEnabled, false)
	if err != nil {
		return tradeaccounts.VenueAccountPublic{}, err
	}
	switch rec.AccountType {
	case "hyperliquid_api":
		err = hl.Enroll(ctx, &rec, req)
	case "lighter_api":
		err = lt.Enroll(ctx, &rec, req)
	default:
		return tradeaccounts.VenueAccountPublic{}, errors.New("unsupported trading account")
	}
	if err != nil {
		return tradeaccounts.VenueAccountPublic{}, err
	}
	if err := hl.Accounts.Add(rec); err != nil {
		return tradeaccounts.VenueAccountPublic{}, err
	}
	return rec.VenueAccountPublic, nil
}

// EnrollHTTP decodes signer inputs here. The host receives only the authorization scope and public result.
func EnrollHTTP(w http.ResponseWriter, r *http.Request, hl *HyperliquidAdapter, lt *LighterAdapter, authorize func(string, string) (context.Context, bool)) (tradeaccounts.VenueAccountPublic, error, bool) {
	var req CreateVenueAccountRequest
	if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
		return tradeaccounts.VenueAccountPublic{}, nil, true
	}
	ctx := r.Context()
	if strings.TrimSpace(req.AgentPrivateKey) != "" || strings.TrimSpace(req.LighterPrivateKey) != "" || req.GenerateAgentKey {
		net, action := "mainnet", "hyperliquid-key"
		if strings.EqualFold(strings.TrimSpace(req.Network), "testnet") {
			net = "testnet"
		}
		if strings.EqualFold(strings.TrimSpace(req.Venue), "lighter") || strings.EqualFold(strings.TrimSpace(req.AccountType), "lighter_api") {
			action = "lighter-key"
		}
		var ok bool
		ctx, ok = authorize(action, "register:"+net)
		if !ok {
			return tradeaccounts.VenueAccountPublic{}, nil, true
		}
	}
	rec, err := EnrollAccount(ctx, hl, lt, req)
	return rec, err, false
}

// Both account queries and native commands reject an unbound scope before
// selecting a client. A lookup failure must never select the other adapter.
func scopedAccount(book *tradeaccounts.Book, id, vault string) (tradeaccounts.Record, error) {
	rec, err := book.Lookup(id)
	if err != nil {
		return tradeaccounts.Record{}, err
	}
	if rec.Network != "testnet" && rec.Network != "mainnet" {
		return tradeaccounts.Record{}, errors.New("invalid venue account network")
	}
	if rec.AccountType == "lighter_api" && vault != "" {
		return tradeaccounts.Record{}, errLighterVault
	}
	return rec, nil
}

func (s *VenueServices) LighterRoute(id, vault string) (bool, error) {
	rec, err := scopedAccount(s.Accounts, id, vault)
	return rec.AccountType == "lighter_api", err
}

const (
	HLUserTopic      = "hl_user"
	LighterUserTopic = "lighter_user"
)

type UserTopic struct{ Kind, Account, Vault string }

// Recognize the private wire topics before the host falls back to market data.
// An explicit but empty vault must never select the parent account.
func ParseUserTopic(raw string) (UserTopic, bool, error) {
	kind, scope, ok := strings.Cut(raw, ":")
	if !ok || (kind != HLUserTopic && kind != LighterUserTopic) {
		return UserTopic{}, false, nil
	}
	id, vault, hasVault := strings.Cut(scope, ":")
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\r\n/") || hasVault && kind != HLUserTopic {
		return UserTopic{}, true, errors.New("invalid private venue topic")
	}
	if hasVault {
		var err error
		vault, err = venuecrypto.ValidateEthereumAddress(vault)
		if err != nil {
			return UserTopic{}, true, errors.New("invalid hl_user vaultAddress")
		}
	}
	return UserTopic{Kind: kind, Account: id, Vault: vault}, true, nil
}

// A replaced key cannot inherit another subscription's cached private frames.
func streamKey(r tradeaccounts.Record, target string) string {
	return fmt.Sprintf("%q:%d:%q:%q:%q:%q:%q:%d:%d:%q:%t", r.ID, r.CreatedAt, r.Network, target, r.MainAddress, r.AgentAddress, r.VaultAddress, r.LighterAccountIndex, r.LighterApiKeyIndex, r.LighterPublicKeyHex, r.CustodyV2Managed)
}

// OrderRoute keeps the proof action, preparation method and market together.
type OrderRoute struct {
	Account                   tradeaccounts.VenueAccountPublic
	Action, Market, ReviewKey string
	Prepare                   func(context.Context, ManualOrder) (OrderReview, error)
}

func ResolveOrderRoute(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, q trade.OrderRequest) (OrderRoute, error) {
	var route OrderRoute
	var rec tradeaccounts.Record
	key, err := ReviewKey(q, q.ExpectedPolicy)
	if err != nil {
		return OrderRoute{}, errors.New("invalid order review terms")
	}
	route.ReviewKey = key
	var testnet string
	switch q.Venue {
	case marketdata.VenueHyperliquid:
		route.Action, testnet, route.Prepare = "hyperliquid-sign", marketdata.VenueHyperliquidTestnet, hl.ReviewOrder
		rec, err = hl.CheckHyperliquidAccountTradingGuard(ctx, strings.TrimPrefix(strings.TrimSpace(q.AccountID), "@"))
	case marketdata.VenueLighter:
		route.Action, testnet, route.Prepare = "lighter-sign", marketdata.VenueLighterTestnet, lt.ReviewOrder
		rec, err = lt.CheckLighterAccountTradingGuard(ctx, q.AccountID)
	default:
		return OrderRoute{}, errors.New("unsupported venue order")
	}
	if err != nil {
		return OrderRoute{}, err
	}
	if !rec.CustodyV2Managed || rec.Venue != q.Venue || (rec.Network != "testnet" && rec.Network != "mainnet") || (q.ExpectedNetwork != "" && q.ExpectedNetwork != rec.Network) {
		return OrderRoute{}, errors.New("venue order account or network mismatch")
	}
	route.Account = rec.VenueAccountPublic
	route.Market = q.Venue
	if rec.Network == "testnet" {
		route.Market = testnet
	}
	return route, nil
}

// AccountKeys is the signer-facing part of an API wallet. Book still owns
// mutation serialization, pending records and recovery.
type AccountKeys interface {
	SyncPolicy(context.Context, tradeaccounts.Record, tradeaccounts.VenueAccountPolicy) error
	RemoveKey(context.Context, tradeaccounts.Record) error
}

func KeysFor(hl *HyperliquidAdapter, lt *LighterAdapter, r tradeaccounts.Record) (AccountKeys, string, error) {
	switch r.AccountType {
	case "hyperliquid_api":
		return hl, "hyperliquid-key", nil
	case "lighter_api":
		return lt, "lighter-key", nil
	}
	return nil, "", errors.New("unsupported venue account")
}

func SyncTradeFreeze(ctx context.Context, read func(context.Context) (custody.Backend, custody.GlobalFreezeState, error), active bool, reason string) error {
	cs, st, err := read(ctx)
	if err != nil || cs == nil {
		return err
	}
	if st.Active == active {
		return nil
	}
	if !active && st.UpdatedBy != custody.TradeStopActor {
		return errors.New("independent signer freeze requires separate reconciliation")
	}
	_, err = cs.SetGlobalFreeze(ctx, active, reason, custody.TradeStopActor)
	return err
}
