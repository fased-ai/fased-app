package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	hlPreparedTTL        = 120 * time.Second
	hlPreparedMaxEntries = 256
)

type hlPreparedKind string

const (
	hlPrepKindOrder          hlPreparedKind = "order"
	hlPrepKindBatchOrder     hlPreparedKind = "batch_order"
	hlPrepKindModify         hlPreparedKind = "modify"
	hlPrepKindBatchModify    hlPreparedKind = "batch_modify"
	hlPrepKindLeverage       hlPreparedKind = "leverage"
	hlPrepKindIsolatedMargin hlPreparedKind = "isolated_margin"
	hlPrepKindTwapOrder      hlPreparedKind = "twap"
	hlPrepKindClose          hlPreparedKind = "close"
	hlPrepKindReverseOpen    hlPreparedKind = "reverse_open"
)

type hlPreparedAction struct {
	ID                   string
	SessionHash          string
	AccountID            string
	Kind                 hlPreparedKind
	RequestFingerprint   string
	BindingDigest        string
	RequiresStepUp       bool
	IsFixture            bool
	ExpiresAt            time.Time
	OrderIntent          venuecrypto.HyperliquidOrderIntent
	BatchOrderIntent     venuecrypto.HyperliquidBatchOrderIntent
	ModifyIntent         venuecrypto.HyperliquidModifyIntent
	BatchModifyIntent    venuecrypto.HyperliquidBatchModifyIntent
	LeverageIntent       venuecrypto.HyperliquidUpdateLeverageIntent
	IsolatedMarginIntent venuecrypto.HyperliquidUpdateIsolatedMarginIntent
	TwapOrderIntent      venuecrypto.HyperliquidTwapOrderIntent
	Policy               venuecrypto.HyperliquidPolicy
	Preview              *hyperliquid.OrderPreview
	CloseReceipt         *trade.LiveExecReceipt
	FallbackPrice        float64
	ReserveLevNonce      uint64
	TargetMarginMode     string
}

type preparedHLContextKey struct{}

func withPreparedHLOrder(ctx context.Context, prep *hlPreparedAction) context.Context {
	return context.WithValue(ctx, preparedHLContextKey{}, prep)
}

func preparedHLOrderFromCtx(ctx context.Context) (*hlPreparedAction, bool) {
	if ctx == nil {
		return nil, false
	}
	v, ok := ctx.Value(preparedHLContextKey{}).(*hlPreparedAction)
	return v, ok && v != nil
}

// HyperliquidLeverageRequest configures leverage & margin mode on a Hyperliquid perpetual market.
type HyperliquidLeverageRequest struct {
	Symbol       string `json:"symbol"`
	Leverage     uint32 `json:"leverage"`
	MarginMode   string `json:"marginMode"` // isolated | cross
	VaultAddress string `json:"vaultAddress,omitempty"`
	Prepare      bool   `json:"prepare,omitempty"`
	PrepareID    string `json:"prepareId,omitempty"`
}

// HyperliquidOrderPrepareRequest prepares a Hyperliquid perp or spot order (limit, market, or trigger TP/SL)
// for bound "hyperliquid-sign" owner confirmation.
type HyperliquidOrderPrepareRequest struct {
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"` // buy | sell
	Quantity        float64 `json:"quantity"`
	Price           float64 `json:"price,omitempty"`
	OrderType       string  `json:"orderType,omitempty"` // limit | market | trigger
	Strategy        string  `json:"strategy,omitempty"`
	Leverage        uint32  `json:"leverage,omitempty"`
	MarginMode      string  `json:"marginMode,omitempty"` // isolated | cross
	ReduceOnly      bool    `json:"reduceOnly,omitempty"`
	TimeInForce     string  `json:"timeInForce,omitempty"` // Gtc | Ioc | Alo
	TriggerPrice    float64 `json:"triggerPrice,omitempty"`
	TriggerIsMarket bool    `json:"triggerIsMarket,omitempty"`
	TPSL            string  `json:"tpsl,omitempty"`     // tp | sl
	Grouping        string  `json:"grouping,omitempty"` // na | normalTpsl | positionTpsl
	VaultAddress    string  `json:"vaultAddress,omitempty"`
	ClientOrderID   string  `json:"clientOrderId,omitempty"`
}

// HyperliquidModifyOrderRequest modifies an existing resting or trigger Hyperliquid order via native L1 modify.
type HyperliquidModifyOrderRequest struct {
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"` // buy | sell
	Price           float64 `json:"price"`
	Size            float64 `json:"size"`
	ReduceOnly      bool    `json:"reduceOnly,omitempty"`
	TimeInForce     string  `json:"timeInForce,omitempty"` // Gtc | Ioc | Alo
	Leverage        uint32  `json:"leverage,omitempty"`
	TriggerPrice    float64 `json:"triggerPrice,omitempty"`
	TriggerIsMarket bool    `json:"triggerIsMarket,omitempty"`
	TPSL            string  `json:"tpsl,omitempty"` // tp | sl
	VaultAddress    string  `json:"vaultAddress,omitempty"`
	ClientOrderID   string  `json:"clientOrderId,omitempty"`
	Prepare         bool    `json:"prepare,omitempty"`
	PrepareID       string  `json:"prepareId,omitempty"`
}

func newHLPrepareID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "hlp_" + hex.EncodeToString(b[:])
}

func hlFingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:16])
}

func hlOrderRequestFingerprint(accountID string, kind hlPreparedKind, oid uint64, req HyperliquidOrderPrepareRequest) string {
	normSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(req.Symbol), "-PERP"), "-perp")
	strat := strings.ToLower(nonEmpty(strings.TrimSpace(req.OrderType), strings.TrimSpace(req.Strategy)))
	return hlFingerprint(
		accountID,
		string(kind),
		strconv.FormatUint(oid, 10),
		strings.ToUpper(normSym),
		strings.ToLower(strings.TrimSpace(req.Side)),
		strconv.FormatFloat(req.Quantity, 'f', -1, 64),
		strconv.FormatFloat(req.Price, 'f', -1, 64),
		strat,
		strconv.FormatUint(uint64(req.Leverage), 10),
		strings.ToLower(strings.TrimSpace(req.MarginMode)),
		strconv.FormatBool(req.ReduceOnly),
		strings.ToLower(strings.TrimSpace(req.TimeInForce)),
		strconv.FormatFloat(req.TriggerPrice, 'f', -1, 64),
		strconv.FormatBool(req.TriggerIsMarket),
		strings.ToLower(strings.TrimSpace(req.TPSL)),
		strings.ToLower(strings.TrimSpace(req.Grouping)),
		strings.ToLower(strings.TrimSpace(req.VaultAddress)),
	)
}

func hlLeverageRequestFingerprint(accountID string, req HyperliquidLeverageRequest, defaultMarginMode string) string {
	normSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(req.Symbol), "-PERP"), "-perp")
	mm := nonEmpty(strings.ToLower(strings.TrimSpace(req.MarginMode)), nonEmpty(strings.ToLower(strings.TrimSpace(defaultMarginMode)), "isolated"))
	return hlFingerprint(accountID, "lev", strings.ToUpper(normSym), strconv.FormatUint(uint64(req.Leverage), 10), mm, strings.ToLower(strings.TrimSpace(req.VaultAddress)))
}

// formatHyperliquidPrice formats a Hyperliquid perp or spot price without scientific notation,
// obeying <= 5 significant figures and <= max(0, (8 if spot else 6) - szDecimals) decimal places.
func formatHyperliquidPrice(price float64, szDecimals int, isSpot bool) string {
	if math.IsNaN(price) || math.IsInf(price, 0) || price <= 0 {
		return "0"
	}
	baseDec := 6
	if isSpot {
		baseDec = 8
	}
	maxDec := baseDec - szDecimals
	if maxDec < 0 {
		maxDec = 0
	}
	exp := int(math.Floor(math.Log10(price)))
	sigDec := 5 - 1 - exp
	dec := sigDec
	if dec > maxDec {
		dec = maxDec
	}
	if dec < 0 {
		factor := math.Pow10(-dec)
		rounded := math.Round(price/factor) * factor
		return strconv.FormatFloat(rounded, 'f', 0, 64)
	}
	scale := math.Pow10(dec)
	rounded := math.Round(price*scale) / scale
	out := strconv.FormatFloat(rounded, 'f', dec, 64)
	if strings.ContainsRune(out, '.') {
		out = strings.TrimRight(out, "0")
		out = strings.TrimRight(out, ".")
	}
	return out
}

func fixtureHyperliquidMarketSnapshot(network string) hyperliquid.MarketSnapshot {
	snap := hyperliquid.MarketSnapshot{
		Network: nonEmpty(strings.ToLower(strings.TrimSpace(network)), "testnet"),
		Markets: []hyperliquid.MarketMeta{
			{AssetIndex: 0, Symbol: "BTC", CoinID: "BTC", SzDecimals: 5, MaxLeverage: 40, MarkPrice: "96420"},
			{AssetIndex: 1, Symbol: "ETH", CoinID: "ETH", SzDecimals: 4, MaxLeverage: 25, MarkPrice: "3420.5"},
			{AssetIndex: 5, Symbol: "SOL", CoinID: "SOL", SzDecimals: 2, MaxLeverage: 20, MarkPrice: "214.8"},
			{AssetIndex: 12, Symbol: "kPEPE", CoinID: "kPEPE", SzDecimals: 0, MaxLeverage: 10, OnlyIsolated: true, MarkPrice: "0.02145"},
			{AssetIndex: 110000, Symbol: "xyz:XYZ100", CoinID: "xyz:XYZ100", SzDecimals: 4, MaxLeverage: 30, OnlyIsolated: true, MarkPrice: "26659"},
			{AssetIndex: 110002, Symbol: "xyz:NVDA", CoinID: "xyz:NVDA", SzDecimals: 3, MaxLeverage: 10, OnlyIsolated: true, MarkPrice: "130.75"},
			{AssetIndex: 10000, Symbol: "PURR/USDC", CoinID: "PURR/USDC", IsSpot: true, SzDecimals: 0, MaxLeverage: 1, MarkPrice: "0.245"},
			{AssetIndex: 10107, Symbol: "HYPE/USDC", CoinID: "@107", IsSpot: true, SzDecimals: 2, MaxLeverage: 1, MarkPrice: "26.4"},
		},
	}
	snap.BuildIndex()
	return snap
}

func findHyperliquidMarketMeta(snap hyperliquid.MarketSnapshot, rawSymbol string) (hyperliquid.MarketMeta, bool) {
	return snap.LookupMarket(rawSymbol)
}

func lookupHyperliquidMarketMeta(ctx context.Context, client *hyperliquid.Client, snap hyperliquid.MarketSnapshot, rawSymbol string) (hyperliquid.MarketMeta, bool) {
	if m, ok := snap.LookupMarket(rawSymbol); ok {
		return m, true
	}
	if client != nil {
		if m, _, ok, err := client.LookupMarket(ctx, rawSymbol); err == nil && ok {
			return m, true
		}
	}
	return hyperliquid.MarketMeta{}, false
}

func (s *Store) loadHyperliquidMarketsForExec(ctx context.Context, network string) (*hyperliquid.Client, hyperliquid.MarketSnapshot, bool, error) {
	isFixtureNoClient := s.providerFixture && s.stage4HyperliquidClient(network) == nil
	if isFixtureNoClient {
		return nil, fixtureHyperliquidMarketSnapshot(network), true, nil
	}
	client, err := s.resolveHyperliquidExecClient(network)
	if err != nil {
		return nil, hyperliquid.MarketSnapshot{}, false, err
	}
	snap, mErr := client.FetchAllMarkets(ctx)
	if mErr != nil {
		return nil, hyperliquid.MarketSnapshot{}, false, mErr
	}
	return client, snap, false, nil
}

// warmHyperliquidMarketsCache pre-populates the RAM market catalog cache on startup
// for any Hyperliquid networks that have a configured venue account.
func (s *Store) warmHyperliquidMarketsCache(ctx context.Context) {
	if s == nil || s.providerFixture {
		return
	}
	accounts, err := s.ListVenueAccounts(ctx)
	if err != nil || len(accounts) == 0 {
		return
	}
	networks := make(map[string]struct{}, 2)
	for _, acct := range accounts {
		if acct.AccountType != "hyperliquid_api" {
			continue
		}
		netName := strings.ToLower(strings.TrimSpace(acct.Network))
		if netName != "testnet" {
			netName = "mainnet"
		}
		networks[netName] = struct{}{}
	}
	if len(networks) == 0 {
		return
	}
	for netName := range networks {
		if ctx.Err() != nil {
			return
		}
		warmCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if infoCli, err := s.hyperliquidInfoClient(netName); err == nil && infoCli != nil {
			_, _ = infoCli.FetchAllMarkets(warmCtx)
		}
		if execCli, err := s.resolveHyperliquidExecClient(netName); err == nil && execCli != nil {
			_, _ = execCli.FetchAllMarkets(warmCtx)
		}
		cancel()
	}
}

func (s *Store) hlPolicyForVenueRecord(ctx context.Context, cs custody.Backend, rec venueAccountRecord, canonAsset string, now int64) (venuecrypto.HyperliquidPolicy, uint64, error) {
	maxLev := rec.Policy.MaxLeverage
	if maxLev == 0 {
		maxLev = 5
	}
	maxNotional := uint64(venuecrypto.HyperliquidMaxHardNotionalMicroUSD)
	if rec.Policy.MaxOrderUSD > 0 {
		maxNotional = uint64(rec.Policy.MaxOrderUSD * 1_000_000)
	}
	orderNonce := uint64(s.now().UnixMilli())
	if orderNonce == 0 {
		orderNonce = 1
	}
	vaultAddr := ""
	if cs != nil {
		n, v := s.nextHyperliquidCustodyV2KeyState(ctx, cs, rec.ID)
		if n > orderNonce {
			orderNonce = n
		}
		vaultAddr = v
	}
	policy := venuecrypto.HyperliquidPolicy{
		Version:                   1,
		Network:                   rec.Network,
		VaultAddress:              vaultAddr,
		AllowedAssets:             []string{canonAsset},
		MaxLeverage:               maxLev,
		MaxNotionalMicroUSD:       maxNotional,
		MaxOrderPriceBpsDeviation: 500,
		ExpiresAt:                 now + 300,
	}
	return policy, orderNonce, nil
}

func (s *Store) requiresHyperliquidOrderStepUp(ctx context.Context, cs custody.Backend, rec venueAccountRecord, intent venuecrypto.HyperliquidOrderIntent, hasOwnerAuth bool) bool {
	if !hasOwnerAuth {
		return false
	}
	notional, nErr := venuecrypto.ComputeNotionalMicroUSD(intent.LimitPrice, intent.Size)
	if nErr != nil {
		return true
	}
	if cs != nil {
		if keys, err := cs.ListHyperliquidAgentKeys(ctx); err == nil {
			for _, k := range keys {
				if k.AccountID == rec.ID {
					if k.Frozen || k.AutoApproveMaxMicroUSD == 0 {
						return true
					}
					return notional > k.AutoApproveMaxMicroUSD
				}
			}
		}
	}
	if rec.Policy.ApprovalMode == "manual_review" || rec.WithdrawalsEnabled || rec.Policy.Frozen {
		return true
	}
	if rec.Policy.MaxOrderUSD > 0 {
		autoMax := uint64(rec.Policy.MaxOrderUSD * 1_000_000)
		return notional > autoMax
	}
	return true
}

func (s *Store) storeHLPrepared(prep *hlPreparedAction) {
	if s == nil || prep == nil {
		return
	}
	now := s.now()
	s.hlPreparedMu.Lock()
	defer s.hlPreparedMu.Unlock()
	if s.hlPrepared == nil {
		s.hlPrepared = map[string]*hlPreparedAction{}
	}
	for k, existing := range s.hlPrepared {
		if !now.Before(existing.ExpiresAt) {
			delete(s.hlPrepared, k)
		}
	}
	if len(s.hlPrepared) >= hlPreparedMaxEntries {
		var oldestKey string
		var oldestExp time.Time
		for k, existing := range s.hlPrepared {
			if oldestKey == "" || existing.ExpiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = existing.ExpiresAt
			}
		}
		if oldestKey != "" {
			delete(s.hlPrepared, oldestKey)
		}
	}
	s.hlPrepared[prep.ID] = prep
}

func (s *Store) lookupHLPrepared(sessionHash, accountID string, kind hlPreparedKind, prepareID, presentedDigest, wantFingerprint string) (*hlPreparedAction, bool) {
	if s == nil {
		return nil, false
	}
	now := s.now()
	cleanID := strings.TrimSpace(prepareID)
	cleanDig := strings.ToLower(strings.TrimSpace(presentedDigest))

	s.hlPreparedMu.Lock()
	defer s.hlPreparedMu.Unlock()
	for k, existing := range s.hlPrepared {
		if !now.Before(existing.ExpiresAt) {
			delete(s.hlPrepared, k)
		}
	}
	if cleanID != "" {
		item, ok := s.hlPrepared[cleanID]
		if !ok || item.SessionHash != sessionHash || item.AccountID != accountID || item.Kind != kind {
			return nil, false
		}
		if wantFingerprint != "" && item.RequestFingerprint != "" && item.RequestFingerprint != wantFingerprint {
			return nil, false
		}
		return item, true
	}
	if cleanDig != "" {
		var matched *hlPreparedAction
		for _, item := range s.hlPrepared {
			if item.SessionHash == sessionHash && item.AccountID == accountID && item.Kind == kind &&
				item.BindingDigest == cleanDig &&
				(wantFingerprint == "" || item.RequestFingerprint == wantFingerprint) {
				if matched == nil || item.ExpiresAt.After(matched.ExpiresAt) {
					matched = item
				}
			}
		}
		if matched != nil {
			return matched, true
		}
	}
	return nil, false
}

func (s *Store) consumeHLPrepared(id string) {
	if s == nil || id == "" {
		return
	}
	s.hlPreparedMu.Lock()
	delete(s.hlPrepared, id)
	s.hlPreparedMu.Unlock()
}

func (s *Store) checkHyperliquidAccountTradingGuard(ctx context.Context, id string) (venueAccountRecord, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return venueAccountRecord{}, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return venueAccountRecord{}, fmt.Errorf("action unsupported for venue %q", rec.Venue)
	}
	if rec.Policy.Frozen {
		return venueAccountRecord{}, fmt.Errorf("%w: venue account %q is frozen", custody.ErrPolicyDenied, rec.Name)
	}
	if err := s.checkVenueAccountMainnetLiveEnabled(rec); err != nil {
		return venueAccountRecord{}, err
	}
	if s.isGlobalKillActive(ctx) || s.isCustodyGlobalFrozen(ctx) {
		return venueAccountRecord{}, errGlobalKillSwitchActive
	}
	if ts := s.loadedOrExistingTradeService(); ts != nil {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil && snap.KillSwitchActive {
			return venueAccountRecord{}, errGlobalKillSwitchActive
		}
	}
	return rec, nil
}

func (s *Store) resolveHLStepUpTargetCustody(ctx context.Context, rec venueAccountRecord, hasOwnerAuth bool) (custody.Backend, bool, error) {
	vRec, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID)
	if ok && vRec != nil && cs != nil {
		return cs, false, nil
	}
	if s.providerFixture && s.stage4HyperliquidClient(rec.Network) == nil {
		return nil, true, nil
	}
	return nil, false, errors.New("live Hyperliquid execution requires a Custody V2 venue:<id> account")
}

func (s *Store) prepareHLLeverageAction(ctx context.Context, sessionHash, accountID string, req HyperliquidLeverageRequest, hasOwnerAuth bool) (*hlPreparedAction, string, error) {
	rec, err := s.checkHyperliquidAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if req.Leverage == 0 {
		return nil, "", errors.New("leverage must be positive")
	}
	marginMode := strings.ToLower(strings.TrimSpace(req.MarginMode))
	if marginMode == "" {
		marginMode = nonEmpty(strings.ToLower(strings.TrimSpace(rec.Policy.MarginMode)), "isolated")
	}
	if marginMode != "isolated" && marginMode != "cross" {
		return nil, "", errors.New("marginMode must be isolated or cross")
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, "", err
	}
	mkt, ok := findHyperliquidMarketMeta(snap, req.Symbol)
	if !ok {
		return nil, "", fmt.Errorf("unknown Hyperliquid market %q", req.Symbol)
	}
	if mkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(mkt.AssetIndex) {
		return nil, "", fmt.Errorf("%w: leverage does not apply to spot market %s", custody.ErrPolicyDenied, mkt.Symbol)
	}
	if marginMode == "cross" && mkt.OnlyIsolated {
		return nil, "", fmt.Errorf("%w: %s is onlyIsolated on Hyperliquid", custody.ErrPolicyDenied, mkt.Symbol)
	}
	maxLev := rec.Policy.MaxLeverage
	if maxLev == 0 {
		maxLev = 5
	}
	if mkt.MaxLeverage > 0 && mkt.MaxLeverage < maxLev {
		maxLev = mkt.MaxLeverage
	}
	if maxLev > venuecrypto.HyperliquidMaxHardLeverage {
		maxLev = venuecrypto.HyperliquidMaxHardLeverage
	}
	if req.Leverage > maxLev {
		return nil, "", fmt.Errorf("%w: requested leverage %dx exceeds policy/market cap %dx", custody.ErrPolicyDenied, req.Leverage, maxLev)
	}
	if len(rec.Policy.AllowedPairs) > 0 {
		if !assetSliceContainsFold(rec.Policy.AllowedPairs, mkt.Symbol) {
			return nil, "", fmt.Errorf("%w: %s is not in account allowedPairs", custody.ErrPolicyDenied, mkt.Symbol)
		}
	}

	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.now().UTC().Unix()
	policy, nonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, mkt.Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(req.VaultAddress) != "" {
		vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
		if vErr != nil {
			return nil, "", vErr
		}
		policy.VaultAddress = vaultAddr
	}
	intent := venuecrypto.HyperliquidUpdateLeverageIntent{
		Network:    rec.Network,
		Asset:      mkt.Symbol,
		AssetIndex: mkt.AssetIndex,
		Leverage:   req.Leverage,
		IsCross:    marginMode == "cross",
		Nonce:      nonce,
		ExpiresAt:  nowSec + 120,
	}
	fp := hlLeverageRequestFingerprint(accountID, req, rec.Policy.MarginMode)
	prep := &hlPreparedAction{
		ID:                 newHLPrepareID(),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               hlPrepKindLeverage,
		RequestFingerprint: fp,
		BindingDigest:      custody.HyperliquidLeverageProofDigest(rec.ID, intent, policy),
		RequiresStepUp:     hasOwnerAuth,
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.now().Add(hlPreparedTTL),
		LeverageIntent:     intent,
		Policy:             policy,
	}
	return prep, fp, nil
}

func (s *Store) executePreparedHLLeverage(ctx context.Context, prep *hlPreparedAction) (hyperliquid.ExchangeSubmissionResult, error) {
	if prep.IsFixture {
		return hyperliquid.ExchangeSubmissionResult{State: "ok", Message: fmt.Sprintf("Updated %s leverage to %dx", prep.LeverageIntent.Asset, prep.LeverageIntent.Leverage)}, nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("custody signer unavailable")
	}
	client, err := s.resolveHyperliquidExecClient(prep.LeverageIntent.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, sErr := cs.SignHyperliquidUpdateLeverage(signCtx, prep.AccountID, prep.LeverageIntent, prep.Policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, sErr
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedUpdateLeverage(subCtx, prep.LeverageIntent, &signed, prep.Policy.VaultAddress)
	cancelSub()
	if subErr == nil {
		s.recordHyperliquidLeverageSynced(prep.AccountID, prep.Policy.VaultAddress, prep.LeverageIntent.Asset, prep.LeverageIntent.Leverage, prep.LeverageIntent.IsCross)
	}
	return res, subErr
}

func (s *Store) prepareHLOrderAction(ctx context.Context, sessionHash, accountID string, req HyperliquidOrderPrepareRequest, kind hlPreparedKind, oid uint64, hasOwnerAuth bool, closeRec *trade.LiveExecReceipt) (*hlPreparedAction, string, error) {
	rec, err := s.checkHyperliquidAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side != trade.SideBuy && side != trade.SideSell {
		return nil, "", errors.New("side must be buy or sell")
	}
	if math.IsNaN(req.Quantity) || math.IsInf(req.Quantity, 0) || req.Quantity <= 0 {
		return nil, "", errors.New("quantity must be positive")
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, "", err
	}
	mkt, ok := findHyperliquidMarketMeta(snap, req.Symbol)
	if !ok {
		return nil, "", fmt.Errorf("unknown Hyperliquid market %q", req.Symbol)
	}
	isSpot := mkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(mkt.AssetIndex)
	lev := req.Leverage
	var isCrossPtr *bool
	reduceOnly := req.ReduceOnly
	if isSpot {
		if lev > 1 {
			return nil, "", fmt.Errorf("%w: Hyperliquid spot orders only support 1x leverage", custody.ErrPolicyDenied)
		}
		lev = 1
		if reduceOnly {
			return nil, "", fmt.Errorf("%w: Hyperliquid spot orders cannot set reduceOnly", custody.ErrPolicyDenied)
		}
		v := false
		isCrossPtr = &v
	} else {
		if lev == 0 {
			lev = 1
		}
		mm := strings.ToLower(strings.TrimSpace(req.MarginMode))
		if mm == "cross" {
			if mkt.OnlyIsolated {
				return nil, "", fmt.Errorf("%w: cross margin rejected on onlyIsolated market", custody.ErrPolicyDenied)
			}
			v := true
			isCrossPtr = &v
		} else if mm == "isolated" {
			v := false
			isCrossPtr = &v
		}
	}

	var trig *venuecrypto.HyperliquidOrderTrigger
	tpsl := strings.ToLower(strings.TrimSpace(req.TPSL))
	if tpsl != "" || req.TriggerPrice > 0 {
		if tpsl != "tp" && tpsl != "sl" {
			return nil, "", errors.New("tpsl must be tp or sl when triggerPrice is set")
		}
		if math.IsNaN(req.TriggerPrice) || math.IsInf(req.TriggerPrice, 0) || req.TriggerPrice <= 0 {
			return nil, "", errors.New("triggerPrice must be positive")
		}
		trig = &venuecrypto.HyperliquidOrderTrigger{
			IsMarket:     req.TriggerIsMarket,
			TriggerPrice: formatHyperliquidPrice(req.TriggerPrice, mkt.SzDecimals, isSpot),
			TPSL:         tpsl,
		}
	}

	markPx, _ := strconv.ParseFloat(strings.TrimSpace(mkt.MarkPrice), 64)
	px := req.Price
	if px <= 0 {
		anchorPx := markPx
		if trig != nil && req.TriggerIsMarket && req.TriggerPrice > 0 {
			anchorPx = req.TriggerPrice
		}
		if anchorPx <= 0 {
			return nil, "", errors.New("price required when mark price is unavailable")
		}
		if side == trade.SideBuy {
			px = anchorPx * 1.015
		} else {
			px = anchorPx * 0.985
		}
	}

	tif := "Gtc"
	switch strings.ToLower(strings.TrimSpace(req.TimeInForce)) {
	case "ioc":
		tif = "Ioc"
	case "alo":
		tif = "Alo"
	case "gtc":
		tif = "Gtc"
	default:
		if strings.EqualFold(strings.TrimSpace(req.OrderType), "market") || strings.EqualFold(strings.TrimSpace(req.Strategy), "market") {
			tif = "Ioc"
		}
	}

	modeReq := trade.OrderRequest{
		Venue:      "hyperliquid",
		Symbol:     mkt.Symbol,
		Side:       side,
		Quantity:   req.Quantity,
		Leverage:   lev,
		ReduceOnly: reduceOnly,
		Mode:       trade.ModeManual,
	}
	if pErr := s.validateVenueAccountOrderPolicy(ctx, rec, modeReq, req.Quantity*px); pErr != nil {
		return nil, "", fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}
	sizeStr, szErr := formatHyperliquidSize(req.Quantity, mkt.SzDecimals)
	if szErr != nil {
		return nil, "", szErr
	}

	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.now().UTC().Unix()
	policy, baseNonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, mkt.Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(req.VaultAddress) != "" {
		vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
		if vErr != nil {
			return nil, "", vErr
		}
		policy.VaultAddress = vaultAddr
	}
	levNonce := uint64(0)
	nonce := baseNonce
	if !isSpot && kind != hlPrepKindModify && s.needsHyperliquidLeverageSync(rec.ID, policy.VaultAddress, mkt.Symbol, lev, req.MarginMode) {
		levNonce = baseNonce
		nonce = baseNonce + 1
	}
	cloidStr := strings.TrimSpace(req.ClientOrderID)
	if cloidStr == "" && kind != hlPrepKindModify {
		var cl [16]byte
		if _, rErr := rand.Read(cl[:]); rErr != nil {
			return nil, "", rErr
		}
		cloidStr = "0x" + hex.EncodeToString(cl[:])
	}
	draft := hyperliquid.OrderDraft{
		Asset:          mkt.Symbol,
		IsBuy:          side == trade.SideBuy,
		IsCross:        isCrossPtr,
		LimitPrice:     formatHyperliquidPrice(px, mkt.SzDecimals, isSpot),
		Size:           sizeStr,
		Leverage:       lev,
		ReduceOnly:     reduceOnly,
		TimeInForce:    tif,
		Grouping:       nonEmpty(strings.TrimSpace(req.Grouping), "na"),
		Trigger:        trig,
		ClientOrderID:  cloidStr,
		SkipBuilderFee: kind == hlPrepKindModify,
	}
	if kind != hlPrepKindModify {
		sched := onchain.EffectiveHyperliquidBuilderFee(rec.Network, s.ActiveFeeTier(ctx))
		if sched.Enabled {
			draft.BuilderAddress = sched.BuilderAddress
			draft.BuilderFeeTenthsBps = sched.FeeTenthsBps
		}
	}
	cappedProfile, previewMaxOrder := s.stage4MainnetCapped()
	previewMainnetCapped := cappedProfile && policy.Network == "mainnet"
	if !previewMainnetCapped {
		previewMaxOrder = 0
	}
	previewSnap := snap
	previewPolicy := policy
	useCustodyV2Mainnet := policy.Network == "mainnet" && !previewMainnetCapped && s.liveCustodyEnabled() && !(s.providerFixture && (isFixture || fixtureFallback))
	if s.providerFixture && (isFixture || fixtureFallback) && policy.Network == "mainnet" && !venuecrypto.HyperliquidActivationEnabled && !previewMainnetCapped {
		previewSnap.Network = "testnet"
		previewPolicy.Network = "testnet"
	}
	lastNonce := nonce - 1
	var (
		preview hyperliquid.OrderPreview
		pErr    error
	)
	if useCustodyV2Mainnet {
		preview, _, pErr = hyperliquid.PreviewOrderForCustodyV2(previewSnap, previewPolicy, draft, lastNonce, nonce, nowSec)
	} else {
		preview, _, pErr = hyperliquid.PreviewOrderForProfile(previewSnap, previewPolicy, draft, lastNonce, nonce, nowSec, previewMainnetCapped, previewMaxOrder)
	}
	if pErr != nil {
		return nil, "", pErr
	}
	preview.Intent.Network = policy.Network

	needStepUp := s.requiresHyperliquidOrderStepUp(ctx, cs, rec, preview.Intent, hasOwnerAuth)
	fp := hlOrderRequestFingerprint(accountID, kind, oid, req)

	prep := &hlPreparedAction{
		ID:                 newHLPrepareID(),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               kind,
		RequestFingerprint: fp,
		RequiresStepUp:     needStepUp,
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.now().Add(hlPreparedTTL),
		Policy:             policy,
		Preview:            &preview,
		CloseReceipt:       closeRec,
		FallbackPrice:      px,
		ReserveLevNonce:    levNonce,
		TargetMarginMode:   req.MarginMode,
	}
	if kind == hlPrepKindModify {
		prep.ModifyIntent = venuecrypto.HyperliquidModifyIntent{
			OrderID: oid,
			Order:   preview.Intent,
		}
		prep.BindingDigest = custody.HyperliquidModifyProofDigest(rec.ID, prep.ModifyIntent, policy)
	} else {
		prep.OrderIntent = preview.Intent
		var syncLevDigest *venuecrypto.HyperliquidUpdateLeverageIntent
		if levNonce > 0 && preview.Intent.Leverage > 0 && !venuecrypto.IsHyperliquidSpotAssetIndex(preview.Intent.AssetIndex) {
			syncLevDigest = &venuecrypto.HyperliquidUpdateLeverageIntent{
				AssetIndex: preview.Intent.AssetIndex,
				Leverage:   preview.Intent.Leverage,
				IsCross:    strings.EqualFold(strings.TrimSpace(req.MarginMode), "cross"),
				Nonce:      levNonce,
			}
		}
		prep.BindingDigest = custody.HyperliquidOrderProofDigestWithLeverageSync(rec.ID, preview.Intent, policy, syncLevDigest)
	}
	return prep, fp, nil
}

func (s *Store) executePreparedHLOrder(ctx context.Context, prep *hlPreparedAction) (trade.LiveExecReceipt, error) {
	if prep.IsFixture {
		px := prep.FallbackPrice
		if px <= 0 && prep.OrderIntent.LimitPrice != "" {
			px, _ = strconv.ParseFloat(prep.OrderIntent.LimitPrice, 64)
		}
		prefix := "hl-fix-"
		if prep.Kind == hlPrepKindClose {
			prefix = "hl-close-"
		} else if prep.Kind == hlPrepKindReverseOpen {
			prefix = "hl-reverse-"
		}
		return trade.LiveExecReceipt{
			VenueOrderID: fmt.Sprintf("%s%d", prefix, s.now().UnixMilli()),
			FilledPrice:  px,
			Immediate:    prep.OrderIntent.TimeInForce == "Ioc",
		}, nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
	}
	client, err := s.resolveHyperliquidExecClient(prep.Policy.Network)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	var levSync *custody.HyperliquidLeverageSync
	if prep.ReserveLevNonce > 0 && prep.OrderIntent.Leverage > 0 && !venuecrypto.IsHyperliquidSpotAssetIndex(prep.OrderIntent.AssetIndex) {
		isCross := strings.EqualFold(strings.TrimSpace(prep.TargetMarginMode), "cross")
		levSync = &custody.HyperliquidLeverageSync{
			Intent: venuecrypto.HyperliquidUpdateLeverageIntent{
				Network:    prep.Policy.Network,
				Asset:      prep.OrderIntent.Asset,
				AssetIndex: prep.OrderIntent.AssetIndex,
				Leverage:   prep.OrderIntent.Leverage,
				IsCross:    isCross,
				Nonce:      prep.ReserveLevNonce,
				ExpiresAt:  s.now().UTC().Unix() + 60,
			},
		}
	}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	if levSync != nil {
		signCtx = custody.WithHyperliquidLeverageSync(signCtx, levSync)
	}
	signed, sErr := cs.SignHyperliquidOrder(signCtx, prep.AccountID, prep.OrderIntent, prep.Policy)
	cancelSign()
	if sErr != nil {
		return trade.LiveExecReceipt{}, sErr
	}
	if levSync != nil && levSync.Signed != nil {
		levCtx, cancelLev := context.WithTimeout(ctx, 5*time.Second)
		_, levErr := client.SubmitSignedUpdateLeverage(levCtx, levSync.Intent, levSync.Signed, prep.Policy.VaultAddress)
		cancelLev()
		if levErr != nil {
			return trade.LiveExecReceipt{}, fmt.Errorf("sync Hyperliquid leverage (%s %dx): %w", levSync.Intent.Asset, levSync.Intent.Leverage, levErr)
		}
		s.recordHyperliquidLeverageSynced(prep.AccountID, prep.Policy.VaultAddress, levSync.Intent.Asset, levSync.Intent.Leverage, levSync.Intent.IsCross)
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedOrder(subCtx, prep.OrderIntent, &signed, prep.Policy.VaultAddress)
	cancelSub()
	if subErr != nil {
		return trade.LiveExecReceipt{}, subErr
	}
	if res.State != "" && res.State != "ok" && res.State != "resting" && res.State != "filled" {
		errMsg := fmt.Sprintf("hyperliquid rejected order (%s): %s", res.State, res.Message)
		s.recordTradeNotification(ctx, trade.TradeNotification{
			Severity: "warn",
			Tone:     "error",
			Category: "reject",
			EventKey: "rejections",
			Sound:    "error",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   prep.OrderIntent.Asset,
			Title:    fmt.Sprintf("Hyperliquid order rejected: %s", prep.OrderIntent.Asset),
			Body:     errMsg,
		})
		return trade.LiveExecReceipt{}, errors.New(errMsg)
	}
	filledPx := prep.FallbackPrice
	if res.AvgPrice != "" {
		if parsed, pErr := strconv.ParseFloat(res.AvgPrice, 64); pErr == nil && parsed > 0 {
			filledPx = parsed
		}
	}
	sideWord := "SELL"
	if prep.OrderIntent.IsBuy {
		sideWord = "BUY"
	}
	statusWord := "submitted"
	if res.State == "filled" {
		statusWord = "filled"
	}
	dedupeKey := fmt.Sprintf("hl-ws:order:%d:%s", res.OrderID, strings.ToLower(res.State))
	if res.State == "filled" && res.OrderID > 0 {
		dedupeKey = fmt.Sprintf("hl-fill:%d", res.OrderID)
	}
	s.recordTradeNotification(ctx, trade.TradeNotification{
		Severity:  "info",
		Tone:      "success",
		Category:  "fill",
		EventKey:  "fills",
		Sound:     "fill",
		Venue:     marketdata.VenueHyperliquid,
		Symbol:    prep.OrderIntent.Asset,
		Title:     fmt.Sprintf("Hyperliquid %s %s: %s", sideWord, statusWord, prep.OrderIntent.Asset),
		Body:      fmt.Sprintf("%s @ %.4f (oid #%d)", prep.OrderIntent.Size, filledPx, res.OrderID),
		DedupeKey: dedupeKey,
	})
	st := client.TransportStats()
	return trade.LiveExecReceipt{
		VenueOrderID:  strconv.FormatUint(res.OrderID, 10),
		FilledPrice:   filledPx,
		Immediate:     res.State == "filled",
		ExecTransport: st.LastTransport,
		ExecLatencyMs: st.LastLatencyMs,
	}, nil
}

func (s *Store) executePreparedHLModify(ctx context.Context, prep *hlPreparedAction) (hyperliquid.ExchangeSubmissionResult, error) {
	if prep.IsFixture {
		return hyperliquid.ExchangeSubmissionResult{
			State:   "ok",
			OrderID: prep.ModifyIntent.OrderID,
			Message: "Order modified",
		}, nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("custody signer unavailable")
	}
	client, err := s.resolveHyperliquidExecClient(prep.Policy.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, sErr := cs.SignHyperliquidModify(signCtx, prep.AccountID, prep.ModifyIntent, prep.Policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, sErr
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedModify(subCtx, prep.ModifyIntent, &signed, prep.Policy.VaultAddress)
	cancelSub()
	if subErr == nil {
		if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
			oldOID := strconv.FormatUint(prep.ModifyIntent.OrderID, 10)
			newOID := ""
			if res.OrderID > 0 {
				newOID = strconv.FormatUint(res.OrderID, 10)
			}
			newPx, _ := strconv.ParseFloat(strings.TrimSpace(prep.ModifyIntent.Order.LimitPrice), 64)
			newSz, _ := strconv.ParseFloat(strings.TrimSpace(prep.ModifyIntent.Order.Size), 64)
			if newOID != "" {
				ts.SyncVenueOrderModified(ctx, oldOID, newOID, newPx, newSz)
			} else {
				ts.MarkVenueOrderTerminal(ctx, oldOID, trade.StatusCancelled)
			}
		}
		s.recordTradeNotification(ctx, trade.TradeNotification{
			Severity:  "info",
			Tone:      "info",
			Category:  "order",
			EventKey:  "fills",
			Sound:     "fill",
			Venue:     marketdata.VenueHyperliquid,
			Symbol:    prep.ModifyIntent.Order.Asset,
			Title:     fmt.Sprintf("Hyperliquid order modified: %s", prep.ModifyIntent.Order.Asset),
			Body:      fmt.Sprintf("oid #%d → %s @ %s", prep.ModifyIntent.OrderID, prep.ModifyIntent.Order.Size, prep.ModifyIntent.Order.LimitPrice),
			DedupeKey: fmt.Sprintf("hl-modify:%d:%s", prep.ModifyIntent.OrderID, prep.ModifyIntent.Order.LimitPrice),
		})
	}
	return res, subErr
}

func assetSliceContainsFold(items []string, sym string) bool {
	target := strings.ToUpper(strings.TrimSpace(sym))
	for _, item := range items {
		up := strings.ToUpper(strings.TrimSpace(item))
		if up == target || strings.TrimSuffix(up, "-PERP") == strings.TrimSuffix(target, "-PERP") {
			return true
		}
	}
	return false
}

func writeHyperliquidStepUpRequired(w http.ResponseWriter, accountID, bindingDigest, prepareID string, expiresAt int64) {
	resp := map[string]any{
		"error":          "Owner confirmation required",
		"code":           "step_up_required",
		"action":         "hyperliquid-sign",
		"walletId":       accountID,
		"bindingDigest":  bindingDigest,
		"prepareId":      prepareID,
		"requiresStepUp": true,
	}
	if expiresAt > 0 {
		resp["expiresAt"] = expiresAt
	}
	writeJSON(w, 403, resp)
}

func writeHyperliquidExecError(w http.ResponseWriter, err error) {
	if errors.Is(err, custody.ErrOwnerAuthRequired) || errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrProtectedKEKUnavailable) || errors.Is(err, custody.ErrWrongPassword) {
		writeCustodyError(w, err)
		return
	}
	if errors.Is(err, trade.ErrKillSwitchActive) || errors.Is(err, errGlobalKillSwitchActive) || errors.Is(err, trade.ErrRiskRejected) || errors.Is(err, custody.ErrPolicyDenied) {
		writeError(w, 403, err.Error())
		return
	}
	writeError(w, 400, err.Error())
}
