package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/cex"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	lighterPreparedExecTTL     = 110 * time.Second
	lighterPreparedExecMax     = 64
	lighterOrderValidityMs     = int64(28 * 24 * time.Hour / time.Millisecond)
	lighterTxExpiryWindowMs    = int64(9 * time.Minute / time.Millisecond)
	lighterDefaultSlippageBps  = 150 // 1.5% worst-price cushion for IOC / market / trigger market orders
	lighterTwapSlippageBps     = 200 // 2.0% worst-price bound for native TWAP orders
	lighterAuthTokenReuseGrace = 90  // refresh auth token 90s before deadline
)

const (
	ltPrepKindOrder       = "order"
	ltPrepKindGrouped     = "grouped"
	ltPrepKindBatchOrder  = "batch_order"
	ltPrepKindModify      = "modify"
	ltPrepKindLeverage    = "leverage"
	ltPrepKindMargin      = "margin"
	ltPrepKindClose       = "close"
	ltPrepKindReverseOpen = "reverse_open"
	ltPrepKindTwapOrder   = "twap_order"
)

type lighterPreparedAction struct {
	ID                 string
	SessionHash        string
	AccountID          string
	Network            string
	Kind               string
	RequestFingerprint string
	BindingDigest      string
	RequiresStepUp     bool
	ExpiresAt          time.Time
	IsFixture          bool
	Preview            map[string]any

	Policy         venuecrypto.LighterPolicy
	OrderIntent    *venuecrypto.LighterOrderIntent
	GroupedIntent  *venuecrypto.LighterGroupedOrdersIntent
	BatchIntents   []venuecrypto.LighterOrderIntent
	ModifyIntent   *venuecrypto.LighterModifyIntent
	LeverageIntent *venuecrypto.LighterUpdateLeverageIntent
	MarginIntent   *venuecrypto.LighterUpdateMarginIntent
	CloseReceipt   *trade.LiveExecReceipt
}

type preparedLighterOrderCtxKey struct{}

func withPreparedLighterOrder(ctx context.Context, prep *lighterPreparedAction) context.Context {
	return context.WithValue(ctx, preparedLighterOrderCtxKey{}, prep)
}

func preparedLighterOrderFromCtx(ctx context.Context) *lighterPreparedAction {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(preparedLighterOrderCtxKey{}).(*lighterPreparedAction)
	return v
}

func newLighterPrepareID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "ltp_" + hex.EncodeToString(b[:])
}

func newLighterClientOrderIndex() int64 {
	var b [6]byte
	_, _ = rand.Read(b[:])
	var raw [8]byte
	copy(raw[2:], b[:])
	v := int64(binary.BigEndian.Uint64(raw[:]) & 0x00007fffffffffff)
	if v <= 0 {
		v = time.Now().UnixMicro() & 0x00007fffffffffff
	}
	if v <= 0 {
		v = 1
	}
	return v
}

func lighterFingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:16])
}

func writeLighterStepUpRequired(w http.ResponseWriter, accountID, bindingDigest, prepareID string, expiresAt int64) {
	resp := map[string]any{
		"error":          "Owner confirmation required",
		"code":           "step_up_required",
		"action":         "lighter-sign",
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

func (s *Store) storeLighterPrepared(p *lighterPreparedAction) {
	if s == nil || p == nil || p.ID == "" {
		return
	}
	now := s.now().UTC()
	s.lighterPreparedMu.Lock()
	defer s.lighterPreparedMu.Unlock()
	if s.lighterPrepared == nil {
		s.lighterPrepared = make(map[string]*lighterPreparedAction, 16)
	}
	for k, v := range s.lighterPrepared {
		if v == nil || now.After(v.ExpiresAt) {
			delete(s.lighterPrepared, k)
		}
	}
	if len(s.lighterPrepared) >= lighterPreparedExecMax {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.lighterPrepared {
			if oldestKey == "" || v.ExpiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.ExpiresAt
			}
		}
		if oldestKey != "" {
			delete(s.lighterPrepared, oldestKey)
		}
	}
	s.lighterPrepared[p.ID] = p
}

func (s *Store) lookupLighterPrepared(sessionHash, accountID, kind, prepareID, bindingDigest, fingerprint string) (*lighterPreparedAction, bool) {
	if s == nil {
		return nil, false
	}
	now := s.now().UTC()
	s.lighterPreparedMu.Lock()
	defer s.lighterPreparedMu.Unlock()
	for k, v := range s.lighterPrepared {
		if v == nil || now.After(v.ExpiresAt) {
			delete(s.lighterPrepared, k)
		}
	}
	cleanAcct := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(accountID), "@"), "venue:")
	if pid := strings.TrimSpace(prepareID); pid != "" {
		p, ok := s.lighterPrepared[pid]
		if !ok || p == nil || p.SessionHash != sessionHash || p.AccountID != cleanAcct || (kind != "" && p.Kind != kind) {
			return nil, false
		}
		return p, true
	}
	if bd := strings.TrimSpace(bindingDigest); bd != "" {
		for _, p := range s.lighterPrepared {
			if p != nil && p.SessionHash == sessionHash && p.AccountID == cleanAcct &&
				(kind == "" || p.Kind == kind) && p.BindingDigest == bd {
				return p, true
			}
		}
	}
	if fp := strings.TrimSpace(fingerprint); fp != "" {
		var latest *lighterPreparedAction
		for _, p := range s.lighterPrepared {
			if p != nil && p.SessionHash == sessionHash && p.AccountID == cleanAcct &&
				(kind == "" || p.Kind == kind) && p.RequestFingerprint == fp {
				if latest == nil || p.ExpiresAt.After(latest.ExpiresAt) {
					latest = p
				}
			}
		}
		if latest != nil {
			return latest, true
		}
	}
	return nil, false
}

func (s *Store) consumeLighterPrepared(prepareID string) {
	if s == nil || strings.TrimSpace(prepareID) == "" {
		return
	}
	s.lighterPreparedMu.Lock()
	delete(s.lighterPrepared, strings.TrimSpace(prepareID))
	s.lighterPreparedMu.Unlock()
}

type lighterTestTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t lighterTestTransport) ControlledFixture() bool { return true }

func (t lighterTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	u := *req.URL
	u.Scheme = t.target.Scheme
	u.Host = t.target.Host
	clone.URL = &u
	clone.Host = t.target.Host
	rt := t.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(clone)
}

// lighterClient returns a cached per-(network, baseURL) Lighter REST/nonce/catalog client.
// Automatically honors setLighterHTTPTestOverride so unit/soak tests share the same mock server.
func (s *Store) lighterClient(network string) (*lighter.Client, error) {
	if s == nil {
		return nil, errors.New("store unavailable")
	}
	netNorm := strings.ToLower(strings.TrimSpace(network))
	if netNorm != "testnet" {
		netNorm = "mainnet"
	}
	base, httpCli, err := resolveLighterRESTBase(netNorm)
	if err != nil {
		return nil, err
	}
	lighterClientMu.RLock()
	hasOverride := (lighterBaseOverride != nil && strings.TrimSpace(lighterBaseOverride[netNorm]) != "") || lighterCustomClient != nil
	lighterClientMu.RUnlock()

	cacheKey := netNorm + "|" + base
	if hasOverride {
		cacheKey += fmt.Sprintf("|%p", httpCli)
	}
	s.lighterClientsMu.Lock()
	defer s.lighterClientsMu.Unlock()
	if s.lighterClients == nil {
		s.lighterClients = make(map[string]*lighter.Client, 4)
	}
	if cli, ok := s.lighterClients[cacheKey]; ok && cli != nil {
		return cli, nil
	}
	var cli *lighter.Client
	if hasOverride {
		targetURL, pErr := url.Parse(base)
		if pErr != nil {
			return nil, pErr
		}
		var baseRT http.RoundTripper
		if httpCli != nil {
			baseRT = httpCli.Transport
		}
		cli, err = lighter.NewControlledClient(netNorm, lighterTestTransport{target: targetURL, base: baseRT})
	} else {
		cli, err = lighter.NewClient(netNorm)
	}
	if err != nil {
		return nil, err
	}
	s.lighterClients[cacheKey] = cli
	return cli, nil
}

func (s *Store) hasLighterTestOverride(network string) bool {
	netNorm := strings.ToLower(strings.TrimSpace(network))
	if netNorm != "testnet" {
		netNorm = "mainnet"
	}
	lighterClientMu.RLock()
	defer lighterClientMu.RUnlock()
	if lighterBaseOverride != nil && strings.TrimSpace(lighterBaseOverride[netNorm]) != "" {
		return true
	}
	return lighterCustomClient != nil
}

func (s *Store) resolveLighterCustodyV2Account(ctx context.Context, accountID string) (*venueAccountRecord, custody.Backend, bool) {
	if s == nil {
		return nil, nil, false
	}
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(accountID), "@"), "venue:")
	if clean == "" {
		return nil, nil, false
	}
	rec, err := s.loadVenueAccountRecord(clean)
	if err != nil || rec.AccountType != "lighter_api" || !rec.CustodyV2Managed {
		return nil, nil, false
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return &rec, nil, true
	}
	return &rec, cs, true
}

func (s *Store) checkLighterAccountTradingGuard(ctx context.Context, accountID string) (venueAccountRecord, error) {
	if s == nil {
		return venueAccountRecord{}, errors.New("store unavailable")
	}
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(accountID), "@"), "venue:")
	rec, err := s.loadVenueAccountRecord(clean)
	if err != nil {
		return venueAccountRecord{}, err
	}
	if rec.AccountType != "lighter_api" {
		return venueAccountRecord{}, fmt.Errorf("account %s is not a Lighter API account", rec.ID)
	}
	if !rec.CustodyV2Managed {
		return venueAccountRecord{}, fmt.Errorf("%w: Lighter account %s requires a Custody V2 ECgFp5 API key", custody.ErrPolicyDenied, rec.ID)
	}
	if rec.Policy.Frozen {
		return venueAccountRecord{}, fmt.Errorf("%w: Lighter account %s is frozen", custody.ErrPolicyDenied, rec.ID)
	}
	if s.isExternalKillActiveForTrade(ctx) {
		return venueAccountRecord{}, errGlobalKillSwitchActive
	}
	if rec.LighterAccountIndex <= 0 {
		return venueAccountRecord{}, fmt.Errorf("%w: Lighter account %s has no resolved L2 account index; complete L1 lookup in Wallets -> API", custody.ErrPolicyDenied, rec.ID)
	}
	netNorm := strings.ToLower(strings.TrimSpace(rec.Network))
	if netNorm != "testnet" {
		if err := s.checkVenueAccountMainnetLiveEnabled(rec); err != nil {
			return venueAccountRecord{}, err
		}
		if !s.liveCustodyEnabled() && !s.providerFixture {
			return venueAccountRecord{}, fmt.Errorf("%w: mainnet Lighter execution is locked; enable Live Trading on this wallet in Wallets -> API Wallets or switch to Testnet / Paper", custody.ErrPolicyDenied)
		}
	}
	return rec, nil
}

func (s *Store) lighterAuthTokenForAccount(ctx context.Context, cs custody.Backend, rec venueAccountRecord) (string, error) {
	if cs == nil {
		return "", errors.New("custody signer unavailable")
	}
	nowSec := s.now().UTC().Unix()
	s.lighterAuthMu.Lock()
	if s.lighterAuthCache != nil {
		if cached, ok := s.lighterAuthCache[rec.ID]; ok && cached.Token != "" && cached.DeadlineUnixSec-lighterAuthTokenReuseGrace > nowSec {
			s.lighterAuthMu.Unlock()
			return cached.Token, nil
		}
	}
	s.lighterAuthMu.Unlock()

	deadline := nowSec + 600 // 10 min
	res, err := cs.SignLighterAuthToken(ctx, rec.ID, deadline)
	if err != nil {
		return "", err
	}
	s.lighterAuthMu.Lock()
	if s.lighterAuthCache == nil {
		s.lighterAuthCache = make(map[string]custody.LighterAuthTokenResult, 4)
	}
	s.lighterAuthCache[rec.ID] = res
	s.lighterAuthMu.Unlock()
	return res.Token, nil
}

func (s *Store) lighterIntegratorsForNetwork(ctx context.Context, network string) venuecrypto.LighterIntegratorAttrs {
	sched := onchain.EffectiveLighterIntegratorFee(network, s.ActiveFeeTier(ctx))
	if !sched.Enabled {
		return venuecrypto.LighterIntegratorAttrs{}
	}
	return venuecrypto.LighterIntegratorAttrs{
		IntegratorAccountIndex: sched.AccountIndex,
		IntegratorTakerFee:     sched.TakerFee,
		IntegratorMakerFee:     sched.MakerFee,
	}
}

// resolveLighterOrderIntegratorAttrs enforces Option A on Lighter Mainnet whenever a Fased
// integrator account is configured:
//   - Testnet (or unconfigured integrator): returns zero attrs and never blocks.
//   - ReduceOnly exits / TP / SL: NEVER traps open positions; attaches integrator attrs if eligible
//     and approved, otherwise falls back to 0-fee so closes always succeed.
//   - Opening / non-ReduceOnly orders on Mainnet: requires Plus or Advanced tier (checked live once
//     if cached tier is standard/empty) AND one-time Approve Integrator signature.
func (s *Store) resolveLighterOrderIntegratorAttrs(ctx context.Context, rec venueAccountRecord, reduceOnly bool) (venuecrypto.LighterIntegratorAttrs, error) {
	sched := onchain.EffectiveLighterIntegratorFee(rec.Network, s.ActiveFeeTier(ctx))
	if !sched.Enabled {
		return venuecrypto.LighterIntegratorAttrs{}, nil
	}
	tier := lighter.NormalizeLighterUserTier(rec.LighterUserTier)
	if !lighter.IsLighterIntegratorTierEligible(tier) {
		if lim, err := s.fetchLighterAccountLimitsForRecord(ctx, rec); err == nil && lim.UserTier != "" {
			tier = lim.UserTier
			if tier != lighter.NormalizeLighterUserTier(rec.LighterUserTier) {
				s.persistLighterAccountTier(rec.ID, lim.UserTier, lim.UserTierName)
			}
		}
	}
	eligibleTier := lighter.IsLighterIntegratorTierEligible(tier)
	if reduceOnly {
		if eligibleTier && rec.IntegratorFeeApproved {
			return venuecrypto.LighterIntegratorAttrs{
				IntegratorAccountIndex: sched.AccountIndex,
				IntegratorTakerFee:     sched.TakerFee,
				IntegratorMakerFee:     sched.MakerFee,
			}, nil
		}
		return venuecrypto.LighterIntegratorAttrs{}, nil
	}
	if !eligibleTier {
		return venuecrypto.LighterIntegratorAttrs{}, fmt.Errorf("%w: Lighter Mainnet requires Plus or Advanced tier for Fased integrator fees — click Switch to Plus in Trade or Wallets -> API Wallets", custody.ErrPolicyDenied)
	}
	if !rec.IntegratorFeeApproved {
		return venuecrypto.LighterIntegratorAttrs{}, fmt.Errorf("%w: Lighter Mainnet requires one-time Fased integrator approval (%s taker / %s maker) — click Approve Integrator in Trade or Wallets -> API Wallets", custody.ErrPolicyDenied, sched.TakerFeeRatePct, sched.MakerFeeRatePct)
	}
	return venuecrypto.LighterIntegratorAttrs{
		IntegratorAccountIndex: sched.AccountIndex,
		IntegratorTakerFee:     sched.TakerFee,
		IntegratorMakerFee:     sched.MakerFee,
	}, nil
}

func fixtureLighterMarketSnapshot(network string) *lighter.MarketSnapshot {
	isTestnet := strings.EqualFold(strings.TrimSpace(network), "testnet")
	btcID, ethID, solID, ethSpotID := int64(1), int64(0), int64(2), int64(2048)
	if isTestnet {
		btcID, ethID, solID, ethSpotID = 4096, 4095, 4097, 4098
	}
	rows := []lighter.MarketMeta{
		{Symbol: "BTC", MarketID: btcID, MarketType: "perp", Status: "active", SizeDecimals: 5, PriceDecimals: 1, MarkPrice: 94500.0, LastTradePrice: 94500.0, MaxLeverage: 50, MinBaseAmount: 0.0001},
		{Symbol: "ETH", MarketID: ethID, MarketType: "perp", Status: "active", SizeDecimals: 4, PriceDecimals: 2, MarkPrice: 3350.0, LastTradePrice: 3350.0, MaxLeverage: 50, MinBaseAmount: 0.001},
		{Symbol: "SOL", MarketID: solID, MarketType: "perp", Status: "active", SizeDecimals: 3, PriceDecimals: 3, MarkPrice: 185.0, LastTradePrice: 185.0, MaxLeverage: 25, MinBaseAmount: 0.01},
		{Symbol: "ETH/USDC", MarketID: ethSpotID, MarketType: "spot", Status: "active", SizeDecimals: 4, PriceDecimals: 2, MarkPrice: 3350.0, LastTradePrice: 3350.0, MaxLeverage: 1, MinBaseAmount: 0.001},
		{Symbol: "XAU", MarketID: 20, MarketType: "perp", Status: "active", SizeDecimals: 2, PriceDecimals: 1, MarkPrice: 3782.6, LastTradePrice: 3782.6, MaxLeverage: 20, MinBaseAmount: 0.01},
		{Symbol: "GBPUSD", MarketID: 21, MarketType: "perp", Status: "active", SizeDecimals: 0, PriceDecimals: 4, MarkPrice: 1.3013, LastTradePrice: 1.3013, MaxLeverage: 25, MinBaseAmount: 1},
	}
	return lighter.NewMarketSnapshot(network, rows)
}

func (s *Store) loadLighterMarketsForExec(ctx context.Context, network string) (*lighter.Client, *lighter.MarketSnapshot, bool, error) {
	if s.providerFixture && !s.hasLighterTestOverride(network) {
		return nil, fixtureLighterMarketSnapshot(network), true, nil
	}
	cli, err := s.lighterClient(network)
	if err != nil {
		return nil, nil, false, err
	}
	snap, err := cli.GetMarketsCached(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	return cli, &snap, false, nil
}

func (s *Store) resolveLighterMarketForExec(ctx context.Context, network, symbol string) (*lighter.Client, lighter.MarketMeta, bool, error) {
	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, network)
	if err != nil {
		return nil, lighter.MarketMeta{}, false, err
	}
	if m, ok := snap.FindBySymbol(symbol); ok {
		return cli, m, isFixture, nil
	}
	if !isFixture && cli != nil {
		if m, rErr := cli.ResolveMarket(ctx, symbol); rErr == nil {
			return cli, m, false, nil
		}
	}
	return nil, lighter.MarketMeta{}, isFixture, fmt.Errorf("unknown Lighter market %q on %s", symbol, network)
}

func (s *Store) lighterPolicyAndStepUp(ctx context.Context, cs custody.Backend, rec venueAccountRecord, notionalMicro uint64, hasOwnerAuth bool) (venuecrypto.LighterPolicy, bool, error) {
	nowSec := s.now().UTC().Unix()
	maxNotional := uint64(rec.Policy.MaxOrderUSD * 1_000_000)
	if maxNotional == 0 {
		maxNotional = 5_000_000_000
	}
	maxLev := rec.Policy.MaxLeverage
	if maxLev == 0 {
		maxLev = 20
	}
	if maxLev > venuecrypto.LighterMaxHardLeverage {
		maxLev = venuecrypto.LighterMaxHardLeverage
	}
	pol := venuecrypto.LighterPolicy{
		Network:             strings.ToLower(strings.TrimSpace(rec.Network)),
		MaxNotionalMicroUSD: maxNotional,
		MaxLeverage:         maxLev,
		ExpiresAt:           nowSec + 180,
	}
	if pol.Network != "testnet" {
		pol.Network = "mainnet"
	}
	if !hasOwnerAuth {
		return pol, false, nil
	}
	if pol.Network == "mainnet" {
		return pol, true, nil
	}
	if cs != nil {
		if keys, kErr := cs.ListLighterAPIKeys(ctx); kErr == nil {
			for _, k := range keys {
				if k.AccountID == rec.ID {
					if k.Frozen || k.AutoApproveMaxMicroUSD == 0 {
						return pol, true, nil
					}
					return pol, notionalMicro == 0 || notionalMicro > k.AutoApproveMaxMicroUSD, nil
				}
			}
		}
	}
	if rec.Policy.ApprovalMode == "manual_review" || rec.Policy.Frozen {
		return pol, true, nil
	}
	return pol, true, nil
}

func (s *Store) allocateLighterNonceForAccount(ctx context.Context, cli *lighter.Client, rec venueAccountRecord, isFixture bool) (int64, error) {
	if isFixture || cli == nil {
		return s.now().UTC().UnixMilli() % 1_000_000, nil
	}
	return cli.AllocateNonce(ctx, rec.LighterAccountIndex, rec.LighterApiKeyIndex)
}

type lighterResolvedOrderParams struct {
	BaseAmount         int64
	Price              uint32
	TriggerPrice       uint32
	IsAsk              uint8
	OrderType          uint8
	TimeInForce        uint8
	ReduceOnly         uint8
	OrderExpiry        int64
	ReferenceMarkPrice string
	LimitPriceDecimal  string
	EstimatedMicroUSD  uint64
	HumanPrice         float64
}

func resolveLighterOrderParams(mkt lighter.MarketMeta, req HyperliquidOrderPrepareRequest, nowMs int64, twapDurationMin uint32) (lighterResolvedOrderParams, error) {
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side != trade.SideBuy && side != trade.SideSell {
		return lighterResolvedOrderParams{}, errors.New("order side must be buy or sell")
	}
	isAsk := uint8(0)
	if side == trade.SideSell {
		isAsk = 1
	}
	if math.IsNaN(req.Quantity) || math.IsInf(req.Quantity, 0) || req.Quantity <= 0 {
		return lighterResolvedOrderParams{}, errors.New("order quantity must be positive")
	}
	if mkt.IsSpot() && req.ReduceOnly {
		return lighterResolvedOrderParams{}, fmt.Errorf("%w: Lighter spot orders cannot set reduceOnly", custody.ErrPolicyDenied)
	}
	baseAmt, err := lighter.ScaleBaseAmount(req.Quantity, mkt.SizeDecimals)
	if err != nil {
		return lighterResolvedOrderParams{}, err
	}
	markPx := mkt.MarkPrice
	if markPx <= 0 {
		markPx = mkt.LastTradePrice
	}
	refMarkStr := ""
	if markPx > 0 {
		refMarkStr = lighter.FormatDecimalPrice(markPx, mkt.PriceDecimals)
	}

	ordTypeLower := strings.ToLower(strings.TrimSpace(req.OrderType))
	if ordTypeLower == "" {
		ordTypeLower = strings.ToLower(strings.TrimSpace(req.Strategy))
	}
	tpsl := strings.ToLower(strings.TrimSpace(req.TPSL))
	tifLower := strings.ToLower(strings.TrimSpace(req.TimeInForce))

	var (
		orderType    uint8
		tif          uint8
		triggerPxU32 uint32
		orderExpiry  int64
		px           = req.Price
		slipBps      = float64(lighterDefaultSlippageBps)
	)

	switch {
	case ordTypeLower == "twap" || twapDurationMin > 0:
		orderType = venuecrypto.LighterOrderTypeTWAP
		tif = venuecrypto.LighterTIFGoodTillTime
		durMin := twapDurationMin
		if durMin == 0 {
			durMin = 30
		}
		if durMin > 1440 {
			durMin = 1440
		}
		orderExpiry = nowMs + int64(durMin)*60_000
		slipBps = float64(lighterTwapSlippageBps)
		if px <= 0 {
			if markPx <= 0 {
				return lighterResolvedOrderParams{}, errors.New("unable to resolve Lighter mark price for TWAP order")
			}
			if isAsk == 0 {
				px = markPx * (1.0 + slipBps/10000.0)
			} else {
				px = markPx * (1.0 - slipBps/10000.0)
			}
		}

	case tpsl != "" || req.TriggerPrice > 0 || ordTypeLower == "trigger" || ordTypeLower == "stop_market" || ordTypeLower == "stop_limit":
		if req.TriggerPrice <= 0 {
			return lighterResolvedOrderParams{}, errors.New("triggerPrice must be positive for trigger orders")
		}
		triggerPxU32, err = lighter.ScalePrice(req.TriggerPrice, mkt.PriceDecimals)
		if err != nil {
			return lighterResolvedOrderParams{}, fmt.Errorf("scale triggerPrice: %w", err)
		}
		isMarketTrigger := req.TriggerIsMarket || ordTypeLower == "stop_market"
		if tpsl == "tp" {
			if isMarketTrigger {
				orderType = venuecrypto.LighterOrderTypeTakeProfit
				tif = venuecrypto.LighterTIFImmediateOrCancel
			} else {
				orderType = venuecrypto.LighterOrderTypeTakeProfitLimit
				tif = venuecrypto.LighterTIFGoodTillTime
			}
		} else {
			if isMarketTrigger {
				orderType = venuecrypto.LighterOrderTypeStopLoss
				tif = venuecrypto.LighterTIFImmediateOrCancel
			} else {
				orderType = venuecrypto.LighterOrderTypeStopLossLimit
				tif = venuecrypto.LighterTIFGoodTillTime
			}
		}
		orderExpiry = nowMs + lighterOrderValidityMs
		if px <= 0 || (isMarketTrigger && math.Abs(px-req.TriggerPrice) <= 1e-12) {
			if isAsk == 0 {
				px = req.TriggerPrice * (1.0 + slipBps/10000.0)
			} else {
				px = req.TriggerPrice * (1.0 - slipBps/10000.0)
			}
		}
		// Anchor mark reference to triggerPrice for trigger orders so distant stops pass the signer price collar.
		refMarkStr = lighter.FormatDecimalPrice(req.TriggerPrice, mkt.PriceDecimals)

	case ordTypeLower == "market" || (px <= 0 && ordTypeLower == ""):
		orderType = venuecrypto.LighterOrderTypeMarket
		tif = venuecrypto.LighterTIFImmediateOrCancel
		orderExpiry = 0
		if px <= 0 {
			if markPx <= 0 {
				return lighterResolvedOrderParams{}, errors.New("unable to resolve Lighter mark price for market order")
			}
			if isAsk == 0 {
				px = markPx * (1.0 + slipBps/10000.0)
			} else {
				px = markPx * (1.0 - slipBps/10000.0)
			}
		}

	default:
		orderType = venuecrypto.LighterOrderTypeLimit
		switch tifLower {
		case "ioc":
			tif = venuecrypto.LighterTIFImmediateOrCancel
			orderExpiry = 0
		case "alo", "postonly", "post_only":
			tif = venuecrypto.LighterTIFPostOnly
			orderExpiry = nowMs + lighterOrderValidityMs
		default:
			tif = venuecrypto.LighterTIFGoodTillTime
			orderExpiry = nowMs + lighterOrderValidityMs
		}
		if px <= 0 {
			return lighterResolvedOrderParams{}, errors.New("limit price must be positive")
		}
	}

	priceU32, err := lighter.ScalePrice(px, mkt.PriceDecimals)
	if err != nil {
		return lighterResolvedOrderParams{}, fmt.Errorf("scale price: %w", err)
	}
	limitPxStr := lighter.FormatDecimalPrice(px, mkt.PriceDecimals)
	szStr := lighter.FormatDecimalSize(req.Quantity, mkt.SizeDecimals)
	estMicro, nErr := venuecrypto.ComputeNotionalMicroUSD(limitPxStr, szStr)
	if nErr != nil || estMicro == 0 {
		estFloat := req.Quantity * px * 1_000_000
		if estFloat < 1 {
			estFloat = 1
		}
		estMicro = uint64(math.Round(estFloat))
	}
	reduceOnly := uint8(0)
	if req.ReduceOnly {
		reduceOnly = 1
	}
	return lighterResolvedOrderParams{
		BaseAmount:         baseAmt,
		Price:              priceU32,
		TriggerPrice:       triggerPxU32,
		IsAsk:              isAsk,
		OrderType:          orderType,
		TimeInForce:        tif,
		ReduceOnly:         reduceOnly,
		OrderExpiry:        orderExpiry,
		ReferenceMarkPrice: refMarkStr,
		LimitPriceDecimal:  limitPxStr,
		EstimatedMicroUSD:  estMicro,
		HumanPrice:         px,
	}, nil
}

func (s *Store) prepareLighterOrderAction(
	ctx context.Context,
	sessionHash, accountID string,
	req HyperliquidOrderPrepareRequest,
	kind string,
	hasOwnerAuth bool,
	twapDurationMin uint32,
	closeReceipt *trade.LiveExecReceipt,
) (*lighterPreparedAction, error) {
	rec, err := s.checkLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	cli, mkt, isFixture, err := s.resolveLighterMarketForExec(ctx, rec.Network, req.Symbol)
	if err != nil {
		return nil, err
	}
	if mkt.IsSpot() && req.Leverage > 1 {
		return nil, fmt.Errorf("%w: Lighter spot markets only support 1x leverage", custody.ErrPolicyDenied)
	}
	lev := req.Leverage
	if mkt.IsSpot() {
		lev = 1
	} else if lev == 0 {
		lev = 1
	}
	if rec.Policy.SpotOnly && !mkt.IsSpot() {
		return nil, fmt.Errorf("%w: account %s is restricted to SpotOnly", custody.ErrPolicyDenied, rec.Name)
	}

	now := s.now().UTC()
	nowMs := now.UnixMilli()
	params, err := resolveLighterOrderParams(mkt, req, nowMs, twapDurationMin)
	if err != nil {
		return nil, err
	}
	modeReq := trade.OrderRequest{
		Venue:      marketdata.VenueLighter,
		Symbol:     mkt.Symbol,
		Side:       strings.ToLower(strings.TrimSpace(req.Side)),
		Quantity:   req.Quantity,
		Leverage:   lev,
		ReduceOnly: req.ReduceOnly,
		Mode:       trade.ModeManual,
	}
	if pErr := s.validateVenueAccountOrderPolicy(ctx, rec, modeReq, req.Quantity*params.HumanPrice); pErr != nil {
		return nil, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}

	cs, _ := s.custodyBackend()
	policy, needStepUp, err := s.lighterPolicyAndStepUp(ctx, cs, rec, params.EstimatedMicroUSD, hasOwnerAuth)
	if err != nil {
		return nil, err
	}
	nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, isFixture)
	if err != nil {
		return nil, err
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(rec.Network, 0, true)
	if err != nil {
		return nil, err
	}
	attrs, err := s.resolveLighterOrderIntegratorAttrs(ctx, rec, req.ReduceOnly)
	if err != nil {
		return nil, err
	}
	prepID := newLighterPrepareID()
	intent := venuecrypto.LighterOrderIntent{
		Network:            policy.Network,
		ChainID:            chainID,
		OperationID:        prepID,
		Asset:              mkt.Symbol,
		EstimatedMicroUSD:  params.EstimatedMicroUSD,
		ReferenceMarkPrice: params.ReferenceMarkPrice,
		LimitPriceDecimal:  params.LimitPriceDecimal,
		Leverage:           lev,
		AccountIndex:       rec.LighterAccountIndex,
		ApiKeyIndex:        rec.LighterApiKeyIndex,
		MarketIndex:        mkt.MarketID,
		ClientOrderIndex:   newLighterClientOrderIndex(),
		BaseAmount:         params.BaseAmount,
		Price:              params.Price,
		SizeDecimals:       uint8(mkt.SizeDecimals),
		PriceDecimals:      uint8(mkt.PriceDecimals),
		IsAsk:              params.IsAsk,
		OrderType:          params.OrderType,
		TimeInForce:        params.TimeInForce,
		ReduceOnly:         params.ReduceOnly,
		TriggerPrice:       params.TriggerPrice,
		OrderExpiry:        params.OrderExpiry,
		Nonce:              nonce,
		ExpiredAt:          nowMs + lighterTxExpiryWindowMs,
		IntentExpiresAt:    now.Unix() + 120,
		Attributes:         attrs,
	}
	digest := custody.LighterOrderProofDigest(rec.ID, intent, policy)
	fp := lighterFingerprint(
		rec.ID, kind, mkt.Symbol, strings.ToLower(strings.TrimSpace(req.Side)),
		strconv.FormatFloat(req.Quantity, 'f', -1, 64),
		strconv.FormatFloat(req.Price, 'f', -1, 64),
		strings.ToLower(strings.TrimSpace(req.OrderType)),
		strconv.FormatBool(req.ReduceOnly),
		strconv.FormatFloat(req.TriggerPrice, 'f', -1, 64),
		strconv.FormatUint(uint64(twapDurationMin), 10),
	)
	return &lighterPreparedAction{
		ID:                 prepID,
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Network:            policy.Network,
		Kind:               kind,
		RequestFingerprint: fp,
		BindingDigest:      digest,
		RequiresStepUp:     needStepUp,
		ExpiresAt:          now.Add(lighterPreparedExecTTL),
		IsFixture:          isFixture,
		Policy:             policy,
		OrderIntent:        &intent,
		CloseReceipt:       closeReceipt,
		Preview: map[string]any{
			"venue":       "lighter",
			"network":     policy.Network,
			"chainId":     chainID,
			"symbol":      mkt.Symbol,
			"marketId":    mkt.MarketID,
			"side":        strings.ToLower(strings.TrimSpace(req.Side)),
			"quantity":    req.Quantity,
			"price":       params.LimitPriceDecimal,
			"notionalUsd": float64(params.EstimatedMicroUSD) / 1_000_000.0,
			"orderType":   params.OrderType,
			"timeInForce": params.TimeInForce,
			"reduceOnly":  req.ReduceOnly,
			"nonce":       nonce,
		},
	}, nil
}

func (s *Store) prepareLighterBatchOrderAction(
	ctx context.Context,
	sessionHash, accountID string,
	req HyperliquidBatchOrderRequest,
	hasOwnerAuth bool,
) (*lighterPreparedAction, error) {
	rec, err := s.checkLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if len(req.Orders) == 0 || len(req.Orders) > 20 {
		return nil, errors.New("orders must contain 1..20 items")
	}
	if len(req.Orders) == 1 && (req.Grouping == "" || req.Grouping == "na") {
		prep, err := s.prepareLighterOrderAction(ctx, sessionHash, rec.ID, req.Orders[0], ltPrepKindOrder, hasOwnerAuth, 0, nil)
		if err != nil {
			return nil, err
		}
		prep.Kind = ltPrepKindBatchOrder
		return prep, nil
	}

	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	nowMs := now.UnixMilli()
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(rec.Network, 0, true)
	if err != nil {
		return nil, err
	}
	allReduceOnly := len(req.Orders) > 0
	for _, leg := range req.Orders {
		if !leg.ReduceOnly {
			allReduceOnly = false
			break
		}
	}
	attrs, err := s.resolveLighterOrderIntegratorAttrs(ctx, rec, allReduceOnly)
	if err != nil {
		return nil, err
	}
	cs, _ := s.custodyBackend()

	// Check if all legs share one market and fit Lighter's native L2CreateGroupedOrders (Tx 28, 1..3 legs).
	groupingLower := strings.ToLower(strings.TrimSpace(req.Grouping))
	useGrouped := len(req.Orders) <= venuecrypto.LighterMaxGroupedOrders &&
		(groupingLower == "normaltpsl" || groupingLower == "positiontpsl" || groupingLower == "oto" || groupingLower == "oco" || groupingLower == "otoco")

	if useGrouped {
		var (
			firstMkt      lighter.MarketMeta
			hasFirst      bool
			legs          = make([]venuecrypto.LighterGroupedOrderLeg, 0, len(req.Orders))
			totalNotional uint64
		)
		for _, leg := range req.Orders {
			mkt, ok := snap.FindBySymbol(leg.Symbol)
			if !ok && !isFixture && cli != nil {
				if resolved, rErr := cli.ResolveMarket(ctx, leg.Symbol); rErr == nil {
					mkt, ok = resolved, true
				}
			}
			if !ok {
				return nil, fmt.Errorf("unknown Lighter market %q", leg.Symbol)
			}
			if !hasFirst {
				firstMkt = mkt
				hasFirst = true
			} else if mkt.MarketID != firstMkt.MarketID {
				return nil, errors.New("all Lighter grouped order legs must share the same market")
			}
			params, pErr := resolveLighterOrderParams(mkt, leg, nowMs, 0)
			if pErr != nil {
				return nil, pErr
			}
			modeReq := trade.OrderRequest{
				Venue:      marketdata.VenueLighter,
				Symbol:     mkt.Symbol,
				Side:       strings.ToLower(strings.TrimSpace(leg.Side)),
				Quantity:   leg.Quantity,
				Leverage:   leg.Leverage,
				ReduceOnly: leg.ReduceOnly,
				Mode:       trade.ModeManual,
			}
			if pErr := s.validateVenueAccountOrderPolicy(ctx, rec, modeReq, leg.Quantity*params.HumanPrice); pErr != nil {
				return nil, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
			}
			if totalNotional > math.MaxUint64-params.EstimatedMicroUSD {
				return nil, errors.New("grouped order notional overflow")
			}
			totalNotional += params.EstimatedMicroUSD
			legs = append(legs, venuecrypto.LighterGroupedOrderLeg{
				MarketIndex:      mkt.MarketID,
				ClientOrderIndex: newLighterClientOrderIndex(),
				BaseAmount:       params.BaseAmount,
				Price:            params.Price,
				IsAsk:            params.IsAsk,
				OrderType:        params.OrderType,
				TimeInForce:      params.TimeInForce,
				ReduceOnly:       params.ReduceOnly,
				TriggerPrice:     params.TriggerPrice,
				OrderExpiry:      params.OrderExpiry,
			})
		}
		var groupType uint8
		switch groupingLower {
		case "positiontpsl", "oco":
			groupType = venuecrypto.LighterGroupingOCO
		case "oto":
			groupType = venuecrypto.LighterGroupingOTO
		case "otoco":
			groupType = venuecrypto.LighterGroupingOTOCO
		default: // normalTpsl
			if len(legs) == 3 {
				groupType = venuecrypto.LighterGroupingOTOCO
			} else {
				groupType = venuecrypto.LighterGroupingOTO
			}
		}
		policy, needStepUp, err := s.lighterPolicyAndStepUp(ctx, cs, rec, totalNotional, hasOwnerAuth)
		if err != nil {
			return nil, err
		}
		nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, isFixture)
		if err != nil {
			return nil, err
		}
		prepID := newLighterPrepareID()
		gIntent := venuecrypto.LighterGroupedOrdersIntent{
			Network:           policy.Network,
			ChainID:           chainID,
			OperationID:       prepID,
			Asset:             firstMkt.Symbol,
			EstimatedMicroUSD: totalNotional,
			AccountIndex:      rec.LighterAccountIndex,
			ApiKeyIndex:       rec.LighterApiKeyIndex,
			GroupingType:      groupType,
			Orders:            legs,
			Nonce:             nonce,
			ExpiredAt:         nowMs + lighterTxExpiryWindowMs,
			IntentExpiresAt:   now.Unix() + 120,
			Attributes:        attrs,
		}
		digest := custody.LighterGroupedOrdersProofDigest(rec.ID, gIntent, policy)
		return &lighterPreparedAction{
			ID:             prepID,
			SessionHash:    sessionHash,
			AccountID:      rec.ID,
			Network:        policy.Network,
			Kind:           ltPrepKindGrouped,
			BindingDigest:  digest,
			RequiresStepUp: needStepUp,
			ExpiresAt:      now.Add(lighterPreparedExecTTL),
			IsFixture:      isFixture,
			Policy:         policy,
			GroupedIntent:  &gIntent,
			Preview: map[string]any{
				"venue":        "lighter",
				"network":      policy.Network,
				"symbol":       firstMkt.Symbol,
				"groupingType": groupType,
				"legs":         len(legs),
				"notionalUsd":  float64(totalNotional) / 1_000_000.0,
				"nonce":        nonce,
			},
		}, nil
	}

	// Independent multi-order batch (Scale / Grid via SendTxBatch).
	nonces := make([]int64, 0, len(req.Orders))
	if isFixture || cli == nil {
		base := nowMs % 1_000_000
		for i := range req.Orders {
			nonces = append(nonces, base+int64(i))
		}
	} else {
		baseNonce, nErr := cli.AllocateNonceRange(ctx, rec.LighterAccountIndex, rec.LighterApiKeyIndex, len(req.Orders))
		if nErr != nil {
			return nil, nErr
		}
		for i := range req.Orders {
			nonces = append(nonces, baseNonce+int64(i))
		}
	}

	var (
		intents       = make([]venuecrypto.LighterOrderIntent, 0, len(req.Orders))
		totalNotional uint64
		anyStepUp     bool
	)
	prepID := newLighterPrepareID()
	policy, _, err := s.lighterPolicyAndStepUp(ctx, cs, rec, 1, hasOwnerAuth)
	if err != nil {
		return nil, err
	}
	for i, leg := range req.Orders {
		mkt, ok := snap.FindBySymbol(leg.Symbol)
		if !ok {
			return nil, fmt.Errorf("unknown Lighter market %q", leg.Symbol)
		}
		params, pErr := resolveLighterOrderParams(mkt, leg, nowMs, 0)
		if pErr != nil {
			return nil, pErr
		}
		modeReq := trade.OrderRequest{
			Venue:      marketdata.VenueLighter,
			Symbol:     mkt.Symbol,
			Side:       strings.ToLower(strings.TrimSpace(leg.Side)),
			Quantity:   leg.Quantity,
			Leverage:   leg.Leverage,
			ReduceOnly: leg.ReduceOnly,
			Mode:       trade.ModeManual,
		}
		if pErr := s.validateVenueAccountOrderPolicy(ctx, rec, modeReq, leg.Quantity*params.HumanPrice); pErr != nil {
			return nil, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
		}
		_, legNeedStepUp, sErr := s.lighterPolicyAndStepUp(ctx, cs, rec, params.EstimatedMicroUSD, hasOwnerAuth)
		if sErr != nil {
			return nil, sErr
		}
		if legNeedStepUp {
			anyStepUp = true
		}
		totalNotional += params.EstimatedMicroUSD
		intents = append(intents, venuecrypto.LighterOrderIntent{
			Network:            policy.Network,
			ChainID:            chainID,
			OperationID:        fmt.Sprintf("%s-%d", prepID, i),
			Asset:              mkt.Symbol,
			EstimatedMicroUSD:  params.EstimatedMicroUSD,
			ReferenceMarkPrice: params.ReferenceMarkPrice,
			LimitPriceDecimal:  params.LimitPriceDecimal,
			Leverage:           leg.Leverage,
			AccountIndex:       rec.LighterAccountIndex,
			ApiKeyIndex:        rec.LighterApiKeyIndex,
			MarketIndex:        mkt.MarketID,
			ClientOrderIndex:   newLighterClientOrderIndex(),
			BaseAmount:         params.BaseAmount,
			Price:              params.Price,
			SizeDecimals:       uint8(mkt.SizeDecimals),
			PriceDecimals:      uint8(mkt.PriceDecimals),
			IsAsk:              params.IsAsk,
			OrderType:          params.OrderType,
			TimeInForce:        params.TimeInForce,
			ReduceOnly:         params.ReduceOnly,
			TriggerPrice:       params.TriggerPrice,
			OrderExpiry:        params.OrderExpiry,
			Nonce:              nonces[i],
			ExpiredAt:          nowMs + lighterTxExpiryWindowMs,
			IntentExpiresAt:    now.Unix() + 120,
			Attributes:         attrs,
		})
	}
	if anyStepUp && len(intents) > 1 {
		return nil, fmt.Errorf("%w: multi-order Lighter batch (%d legs) requires auto-approve threshold on Testnet or grouped OTO/OCO/OTOCO (<= 3 legs); submit individual orders when per-order step-up is required", custody.ErrPolicyDenied, len(intents))
	}
	digest := custody.LighterOrderProofDigest(rec.ID, intents[0], policy)
	return &lighterPreparedAction{
		ID:             prepID,
		SessionHash:    sessionHash,
		AccountID:      rec.ID,
		Network:        policy.Network,
		Kind:           ltPrepKindBatchOrder,
		BindingDigest:  digest,
		RequiresStepUp: anyStepUp,
		ExpiresAt:      now.Add(lighterPreparedExecTTL),
		IsFixture:      isFixture,
		Policy:         policy,
		BatchIntents:   intents,
	}, nil
}

func (s *Store) prepareLighterModifyAction(
	ctx context.Context,
	sessionHash, accountID string,
	orderIndex int64,
	req HyperliquidModifyOrderRequest,
	hasOwnerAuth bool,
) (*lighterPreparedAction, error) {
	rec, err := s.checkLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if orderIndex <= 0 {
		return nil, errors.New("valid positive Lighter orderIndex required")
	}
	cli, mkt, isFixture, err := s.resolveLighterMarketForExec(ctx, rec.Network, req.Symbol)
	if err != nil {
		return nil, err
	}
	if math.IsNaN(req.Price) || math.IsInf(req.Price, 0) || req.Price <= 0 {
		return nil, errors.New("modify price must be positive")
	}
	if math.IsNaN(req.Size) || math.IsInf(req.Size, 0) || req.Size <= 0 {
		return nil, errors.New("modify size must be positive")
	}
	baseAmt, err := lighter.ScaleBaseAmount(req.Size, mkt.SizeDecimals)
	if err != nil {
		return nil, err
	}
	priceU32, err := lighter.ScalePrice(req.Price, mkt.PriceDecimals)
	if err != nil {
		return nil, err
	}
	var trigU32 uint32
	if req.TriggerPrice > 0 {
		trigU32, err = lighter.ScalePrice(req.TriggerPrice, mkt.PriceDecimals)
		if err != nil {
			return nil, err
		}
	}
	limitPxStr := lighter.FormatDecimalPrice(req.Price, mkt.PriceDecimals)
	szStr := lighter.FormatDecimalSize(req.Size, mkt.SizeDecimals)
	estMicro, nErr := venuecrypto.ComputeNotionalMicroUSD(limitPxStr, szStr)
	if nErr != nil || estMicro == 0 {
		estMicro = uint64(math.Max(1, math.Round(req.Price*req.Size*1_000_000)))
	}
	refMarkStr := ""
	if req.TriggerPrice > 0 {
		refMarkStr = lighter.FormatDecimalPrice(req.TriggerPrice, mkt.PriceDecimals)
	} else if mkt.MarkPrice > 0 {
		refMarkStr = lighter.FormatDecimalPrice(mkt.MarkPrice, mkt.PriceDecimals)
	}

	cs, _ := s.custodyBackend()
	policy, needStepUp, err := s.lighterPolicyAndStepUp(ctx, cs, rec, estMicro, hasOwnerAuth)
	if err != nil {
		return nil, err
	}
	nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, isFixture)
	if err != nil {
		return nil, err
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(rec.Network, 0, true)
	if err != nil {
		return nil, err
	}
	attrs, err := s.resolveLighterOrderIntegratorAttrs(ctx, rec, req.ReduceOnly)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	nowMs := now.UnixMilli()
	prepID := newLighterPrepareID()
	intent := venuecrypto.LighterModifyIntent{
		Network:            policy.Network,
		ChainID:            chainID,
		OperationID:        prepID,
		Asset:              mkt.Symbol,
		EstimatedMicroUSD:  estMicro,
		ReferenceMarkPrice: refMarkStr,
		LimitPriceDecimal:  limitPxStr,
		AccountIndex:       rec.LighterAccountIndex,
		ApiKeyIndex:        rec.LighterApiKeyIndex,
		MarketIndex:        mkt.MarketID,
		OrderIndex:         orderIndex,
		BaseAmount:         baseAmt,
		Price:              priceU32,
		TriggerPrice:       trigU32,
		Nonce:              nonce,
		ExpiredAt:          nowMs + lighterTxExpiryWindowMs,
		IntentExpiresAt:    now.Unix() + 120,
		Attributes:         attrs,
	}
	digest := custody.LighterModifyProofDigest(rec.ID, intent, policy)
	fp := lighterFingerprint(
		rec.ID, ltPrepKindModify, strconv.FormatInt(orderIndex, 10), mkt.Symbol,
		strconv.FormatFloat(req.Price, 'f', -1, 64),
		strconv.FormatFloat(req.Size, 'f', -1, 64),
		strconv.FormatFloat(req.TriggerPrice, 'f', -1, 64),
	)
	return &lighterPreparedAction{
		ID:                 prepID,
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Network:            policy.Network,
		Kind:               ltPrepKindModify,
		RequestFingerprint: fp,
		BindingDigest:      digest,
		RequiresStepUp:     needStepUp,
		ExpiresAt:          now.Add(lighterPreparedExecTTL),
		IsFixture:          isFixture,
		Policy:             policy,
		ModifyIntent:       &intent,
		Preview: map[string]any{
			"venue":       "lighter",
			"symbol":      mkt.Symbol,
			"orderId":     orderIndex,
			"price":       limitPxStr,
			"size":        szStr,
			"notionalUsd": float64(estMicro) / 1_000_000.0,
		},
	}, nil
}

func (s *Store) prepareLighterLeverageAction(
	ctx context.Context,
	sessionHash, accountID string,
	req HyperliquidLeverageRequest,
	hasOwnerAuth bool,
) (*lighterPreparedAction, error) {
	rec, err := s.checkLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	cli, mkt, isFixture, err := s.resolveLighterMarketForExec(ctx, rec.Network, req.Symbol)
	if err != nil {
		return nil, err
	}
	if mkt.IsSpot() {
		return nil, errors.New("leverage cannot be updated on Lighter spot markets")
	}
	lev := req.Leverage
	if lev == 0 {
		return nil, errors.New("leverage must be >= 1")
	}
	maxLev := rec.Policy.MaxLeverage
	if maxLev == 0 {
		maxLev = venuecrypto.LighterMaxHardLeverage
	}
	if mkt.MaxLeverage > 0 && mkt.MaxLeverage < maxLev {
		maxLev = mkt.MaxLeverage
	}
	if lev > maxLev {
		return nil, fmt.Errorf("%w: requested leverage %dx exceeds cap %dx", custody.ErrPolicyDenied, lev, maxLev)
	}
	modeStr := strings.ToLower(strings.TrimSpace(req.MarginMode))
	if modeStr == "" {
		modeStr = strings.ToLower(strings.TrimSpace(rec.Policy.MarginMode))
	}
	marginMode := venuecrypto.LighterMarginModeIsolated
	if modeStr == "cross" {
		marginMode = venuecrypto.LighterMarginModeCross
	}
	nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, isFixture)
	if err != nil {
		return nil, err
	}
	netNorm := strings.ToLower(strings.TrimSpace(rec.Network))
	if netNorm != "testnet" {
		netNorm = "mainnet"
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(netNorm, 0, true)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	nowMs := now.UnixMilli()
	prepID := newLighterPrepareID()
	intent := venuecrypto.LighterUpdateLeverageIntent{
		Network:         netNorm,
		ChainID:         chainID,
		OperationID:     prepID,
		Asset:           mkt.Symbol,
		AccountIndex:    rec.LighterAccountIndex,
		ApiKeyIndex:     rec.LighterApiKeyIndex,
		MarketIndex:     mkt.MarketID,
		Leverage:        lev,
		MarginMode:      marginMode,
		Nonce:           nonce,
		ExpiredAt:       nowMs + lighterTxExpiryWindowMs,
		IntentExpiresAt: now.Unix() + 120,
	}
	digest := custody.LighterLeverageProofDigest(rec.ID, intent)
	fp := lighterFingerprint(rec.ID, ltPrepKindLeverage, mkt.Symbol, strconv.FormatUint(uint64(lev), 10), strconv.FormatUint(uint64(marginMode), 10))
	return &lighterPreparedAction{
		ID:                 prepID,
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Network:            netNorm,
		Kind:               ltPrepKindLeverage,
		RequestFingerprint: fp,
		BindingDigest:      digest,
		RequiresStepUp:     hasOwnerAuth,
		ExpiresAt:          now.Add(lighterPreparedExecTTL),
		IsFixture:          isFixture,
		LeverageIntent:     &intent,
	}, nil
}

func (s *Store) prepareLighterMarginAction(
	ctx context.Context,
	sessionHash, accountID string,
	req HyperliquidIsolatedMarginRequest,
	hasOwnerAuth bool,
) (*lighterPreparedAction, error) {
	rec, err := s.checkLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if math.IsNaN(req.DeltaUSD) || math.IsInf(req.DeltaUSD, 0) || req.DeltaUSD == 0 {
		return nil, errors.New("deltaUsd must be non-zero")
	}
	cli, mkt, isFixture, err := s.resolveLighterMarketForExec(ctx, rec.Network, req.Symbol)
	if err != nil {
		return nil, err
	}
	if mkt.IsSpot() {
		return nil, errors.New("isolated margin updates apply only to perpetual markets")
	}
	dir := venuecrypto.LighterMarginAdd
	absDelta := req.DeltaUSD
	if absDelta < 0 {
		dir = venuecrypto.LighterMarginRemove
		absDelta = -absDelta
	}
	usdcMicro := int64(math.Round(absDelta * 1_000_000.0))
	if usdcMicro <= 0 {
		return nil, errors.New("margin adjustment amount too small")
	}
	nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, isFixture)
	if err != nil {
		return nil, err
	}
	netNorm := strings.ToLower(strings.TrimSpace(rec.Network))
	if netNorm != "testnet" {
		netNorm = "mainnet"
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(netNorm, 0, true)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	nowMs := now.UnixMilli()
	prepID := newLighterPrepareID()
	intent := venuecrypto.LighterUpdateMarginIntent{
		Network:         netNorm,
		ChainID:         chainID,
		OperationID:     prepID,
		Asset:           mkt.Symbol,
		AccountIndex:    rec.LighterAccountIndex,
		ApiKeyIndex:     rec.LighterApiKeyIndex,
		MarketIndex:     mkt.MarketID,
		USDCAmount:      usdcMicro,
		Direction:       dir,
		Nonce:           nonce,
		ExpiredAt:       nowMs + lighterTxExpiryWindowMs,
		IntentExpiresAt: now.Unix() + 120,
	}
	digest := custody.LighterMarginProofDigest(rec.ID, intent)
	fp := lighterFingerprint(rec.ID, ltPrepKindMargin, mkt.Symbol, strconv.FormatInt(usdcMicro, 10), strconv.FormatUint(uint64(dir), 10))
	return &lighterPreparedAction{
		ID:                 prepID,
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Network:            netNorm,
		Kind:               ltPrepKindMargin,
		RequestFingerprint: fp,
		BindingDigest:      digest,
		RequiresStepUp:     hasOwnerAuth,
		ExpiresAt:          now.Add(lighterPreparedExecTTL),
		IsFixture:          isFixture,
		MarginIntent:       &intent,
	}, nil
}

func (s *Store) executePreparedLighterOrder(ctx context.Context, prep *lighterPreparedAction) (trade.LiveExecReceipt, error) {
	if prep == nil {
		return trade.LiveExecReceipt{}, errors.New("prepared Lighter action is nil")
	}
	if prep.GroupedIntent != nil {
		return s.executePreparedLighterGrouped(ctx, prep)
	}
	if len(prep.BatchIntents) > 0 {
		resMap, err := s.executePreparedLighterBatch(ctx, prep)
		if err != nil {
			return trade.LiveExecReceipt{}, err
		}
		firstCID := strconv.FormatInt(prep.BatchIntents[0].ClientOrderIndex, 10)
		px, _ := strconv.ParseFloat(prep.BatchIntents[0].LimitPriceDecimal, 64)
		isImm := prep.BatchIntents[0].OrderType == venuecrypto.LighterOrderTypeMarket
		var extras, tpOIDs []string
		var stopOID string
		for i := 1; i < len(prep.BatchIntents); i++ {
			idStr := strconv.FormatInt(prep.BatchIntents[i].ClientOrderIndex, 10)
			extras = append(extras, idStr)
			ot := prep.BatchIntents[i].OrderType
			if ot == venuecrypto.LighterOrderTypeTakeProfit || ot == venuecrypto.LighterOrderTypeTakeProfitLimit {
				tpOIDs = append(tpOIDs, idStr)
			} else if (ot == venuecrypto.LighterOrderTypeStopLoss || ot == venuecrypto.LighterOrderTypeStopLossLimit) && stopOID == "" {
				stopOID = idStr
			}
		}
		txHash := ""
		if hashes, ok := resMap["txHashes"].([]string); ok && len(hashes) > 0 {
			txHash = hashes[0]
		}
		return trade.LiveExecReceipt{
			VenueOrderID:    firstCID,
			ExtraOrderIDs:   extras,
			TPOrderIDs:      tpOIDs,
			StopOrderID:     stopOID,
			TxSignature:     txHash,
			FilledPrice:     px,
			Immediate:       isImm,
			ExchangeManaged: true,
		}, nil
	}
	if prep.OrderIntent == nil {
		return trade.LiveExecReceipt{}, errors.New("prepared Lighter order intent is missing")
	}
	intent := *prep.OrderIntent
	if prep.IsFixture {
		px, _ := strconv.ParseFloat(intent.LimitPriceDecimal, 64)
		isImm := intent.OrderType == venuecrypto.LighterOrderTypeMarket ||
			(intent.OrderType == venuecrypto.LighterOrderTypeLimit && intent.TimeInForce == venuecrypto.LighterTIFImmediateOrCancel)
		return trade.LiveExecReceipt{
			VenueOrderID: strconv.FormatInt(intent.ClientOrderIndex, 10),
			TxSignature:  "lighter-fixture-" + prep.ID,
			FilledPrice:  px,
			Immediate:    isImm,
		}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
	}
	signed, err := cs.SignLighterOrder(ctx, prep.AccountID, intent, prep.Policy)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	cli, err := s.lighterClient(prep.Network)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	res, err := cli.SendTx(ctx, signed.TxType, signed.TxInfoJSON, true)
	if err != nil {
		if lighter.IsInvalidNonceError(err) {
			cli.ResetNonce(intent.AccountIndex, intent.ApiKeyIndex)
		}
		return trade.LiveExecReceipt{}, err
	}
	cli.RecordSubmittedNonce(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce)
	txHash := strings.TrimSpace(res.TxHash)
	if txHash == "" {
		txHash = signed.TxHashHex
	}
	px, _ := strconv.ParseFloat(intent.LimitPriceDecimal, 64)
	isImm := intent.OrderType == venuecrypto.LighterOrderTypeMarket ||
		(intent.OrderType == venuecrypto.LighterOrderTypeLimit && intent.TimeInForce == venuecrypto.LighterTIFImmediateOrCancel)
	return trade.LiveExecReceipt{
		VenueOrderID: strconv.FormatInt(intent.ClientOrderIndex, 10),
		TxSignature:  txHash,
		FilledPrice:  px,
		Immediate:    isImm,
	}, nil
}

func (s *Store) executePreparedLighterGrouped(ctx context.Context, prep *lighterPreparedAction) (trade.LiveExecReceipt, error) {
	if prep == nil || prep.GroupedIntent == nil {
		return trade.LiveExecReceipt{}, errors.New("prepared Lighter grouped intent missing")
	}
	intent := *prep.GroupedIntent
	firstCID := int64(0)
	if len(intent.Orders) > 0 {
		firstCID = intent.Orders[0].ClientOrderIndex
	}
	isImm := len(intent.Orders) > 0 && intent.Orders[0].OrderType == venuecrypto.LighterOrderTypeMarket
	if prep.IsFixture {
		return trade.LiveExecReceipt{
			VenueOrderID:    strconv.FormatInt(firstCID, 10),
			TxSignature:     "lighter-grouped-fixture-" + prep.ID,
			ExchangeManaged: true,
			Immediate:       isImm,
		}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
	}
	signed, err := cs.SignLighterGroupedOrders(ctx, prep.AccountID, intent, prep.Policy)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	cli, err := s.lighterClient(prep.Network)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	res, err := cli.SendTx(ctx, signed.TxType, signed.TxInfoJSON, true)
	if err != nil {
		if lighter.IsInvalidNonceError(err) {
			cli.ResetNonce(intent.AccountIndex, intent.ApiKeyIndex)
		}
		return trade.LiveExecReceipt{}, err
	}
	cli.RecordSubmittedNonce(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce)
	txHash := strings.TrimSpace(res.TxHash)
	if txHash == "" {
		txHash = signed.TxHashHex
	}
	return trade.LiveExecReceipt{
		VenueOrderID:    strconv.FormatInt(firstCID, 10),
		TxSignature:     txHash,
		ExchangeManaged: true,
		Immediate:       isImm,
	}, nil
}

func (s *Store) executePreparedLighterBatch(ctx context.Context, prep *lighterPreparedAction) (map[string]any, error) {
	if prep == nil {
		return nil, errors.New("prepared Lighter batch missing")
	}
	if prep.GroupedIntent != nil {
		rec, err := s.executePreparedLighterGrouped(ctx, prep)
		if err != nil {
			return nil, err
		}
		return map[string]any{"state": "ok", "txHash": rec.TxSignature, "orderId": rec.VenueOrderID, "exchangeManaged": true}, nil
	}
	if prep.OrderIntent != nil {
		rec, err := s.executePreparedLighterOrder(ctx, prep)
		if err != nil {
			return nil, err
		}
		return map[string]any{"state": "ok", "txHash": rec.TxSignature, "orderId": rec.VenueOrderID}, nil
	}
	if len(prep.BatchIntents) == 0 {
		return nil, errors.New("empty Lighter batch intents")
	}
	if prep.IsFixture {
		hashes := make([]string, 0, len(prep.BatchIntents))
		for i := range prep.BatchIntents {
			hashes = append(hashes, fmt.Sprintf("lighter-batch-fixture-%s-%d", prep.ID, i))
		}
		return map[string]any{"state": "ok", "txHashes": hashes, "count": len(hashes)}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	cli, err := s.lighterClient(prep.Network)
	if err != nil {
		return nil, err
	}
	txTypes := make([]uint8, 0, len(prep.BatchIntents))
	txInfos := make([]string, 0, len(prep.BatchIntents))
	var lastNonce int64
	for _, intent := range prep.BatchIntents {
		signed, sErr := cs.SignLighterOrder(ctx, prep.AccountID, intent, prep.Policy)
		if sErr != nil {
			return nil, sErr
		}
		txTypes = append(txTypes, signed.TxType)
		txInfos = append(txInfos, signed.TxInfoJSON)
		lastNonce = intent.Nonce
	}
	res, err := cli.SendTxBatch(ctx, txTypes, txInfos)
	if err != nil {
		if lighter.IsInvalidNonceError(err) && len(prep.BatchIntents) > 0 {
			cli.ResetNonce(prep.BatchIntents[0].AccountIndex, prep.BatchIntents[0].ApiKeyIndex)
		}
		return nil, err
	}
	if len(prep.BatchIntents) > 0 {
		cli.RecordSubmittedNonce(prep.BatchIntents[0].AccountIndex, prep.BatchIntents[0].ApiKeyIndex, lastNonce)
	}
	return map[string]any{"state": "ok", "txHashes": res.TxHashes, "count": len(res.TxHashes)}, nil
}

func (s *Store) executePreparedLighterModify(ctx context.Context, prep *lighterPreparedAction) (map[string]any, error) {
	if prep == nil || prep.ModifyIntent == nil {
		return nil, errors.New("prepared Lighter modify intent missing")
	}
	intent := *prep.ModifyIntent
	if prep.IsFixture {
		return map[string]any{"state": "ok", "txHash": "lighter-modify-fixture-" + prep.ID, "orderIndex": intent.OrderIndex}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	signed, err := cs.SignLighterModify(ctx, prep.AccountID, intent, prep.Policy)
	if err != nil {
		return nil, err
	}
	cli, err := s.lighterClient(prep.Network)
	if err != nil {
		return nil, err
	}
	res, err := cli.SendTx(ctx, signed.TxType, signed.TxInfoJSON, true)
	if err != nil {
		if lighter.IsInvalidNonceError(err) {
			cli.ResetNonce(intent.AccountIndex, intent.ApiKeyIndex)
		}
		return nil, err
	}
	cli.RecordSubmittedNonce(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce)
	txHash := strings.TrimSpace(res.TxHash)
	if txHash == "" {
		txHash = signed.TxHashHex
	}
	return map[string]any{"state": "ok", "txHash": txHash, "orderIndex": intent.OrderIndex, "nonce": intent.Nonce}, nil
}

func (s *Store) executePreparedLighterLeverage(ctx context.Context, prep *lighterPreparedAction) (map[string]any, error) {
	if prep == nil || prep.LeverageIntent == nil {
		return nil, errors.New("prepared Lighter leverage intent missing")
	}
	intent := *prep.LeverageIntent
	if prep.IsFixture {
		return map[string]any{"state": "ok", "txHash": "lighter-lev-fixture-" + prep.ID, "leverage": intent.Leverage, "marginMode": intent.MarginMode}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	signed, err := cs.SignLighterUpdateLeverage(ctx, prep.AccountID, intent)
	if err != nil {
		return nil, err
	}
	cli, err := s.lighterClient(prep.Network)
	if err != nil {
		return nil, err
	}
	res, err := cli.SendTx(ctx, signed.TxType, signed.TxInfoJSON, true)
	if err != nil {
		if lighter.IsInvalidNonceError(err) {
			cli.ResetNonce(intent.AccountIndex, intent.ApiKeyIndex)
		}
		return nil, err
	}
	cli.RecordSubmittedNonce(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce)
	txHash := strings.TrimSpace(res.TxHash)
	if txHash == "" {
		txHash = signed.TxHashHex
	}
	return map[string]any{"state": "ok", "txHash": txHash, "leverage": intent.Leverage, "marginMode": intent.MarginMode, "nonce": intent.Nonce}, nil
}

func (s *Store) executePreparedLighterMargin(ctx context.Context, prep *lighterPreparedAction) (map[string]any, error) {
	if prep == nil || prep.MarginIntent == nil {
		return nil, errors.New("prepared Lighter margin intent missing")
	}
	intent := *prep.MarginIntent
	if prep.IsFixture {
		return map[string]any{"state": "ok", "txHash": "lighter-margin-fixture-" + prep.ID, "usdcAmount": intent.USDCAmount, "direction": intent.Direction}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	signed, err := cs.SignLighterUpdateMargin(ctx, prep.AccountID, intent)
	if err != nil {
		return nil, err
	}
	cli, err := s.lighterClient(prep.Network)
	if err != nil {
		return nil, err
	}
	res, err := cli.SendTx(ctx, signed.TxType, signed.TxInfoJSON, true)
	if err != nil {
		if lighter.IsInvalidNonceError(err) {
			cli.ResetNonce(intent.AccountIndex, intent.ApiKeyIndex)
		}
		return nil, err
	}
	cli.RecordSubmittedNonce(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce)
	txHash := strings.TrimSpace(res.TxHash)
	if txHash == "" {
		txHash = signed.TxHashHex
	}
	return map[string]any{"state": "ok", "txHash": txHash, "usdcAmount": intent.USDCAmount, "direction": intent.Direction, "nonce": intent.Nonce}, nil
}

// executeLiveLighterOrder routes a live trade.OrderRequest to Lighter L2 via Custody V2 fased-signer.
func (s *Store) executeLiveLighterOrder(ctx context.Context, req trade.OrderRequest, refPrice float64) (trade.LiveExecReceipt, error) {
	if prep := preparedLighterOrderFromCtx(ctx); prep != nil {
		return s.executePreparedLighterOrder(ctx, prep)
	}
	// Non-HTTP / autonomous path (e.g. Task / Bot / Strategy slice under Testnet AutoApproveMaxMicroUSD).
	rec, _, ok := s.resolveLighterCustodyV2Account(ctx, req.AccountID)
	if !ok || rec == nil {
		return trade.LiveExecReceipt{}, errors.New("live Lighter execution requires a Custody V2 Lighter API account")
	}
	if req.TargetPrice > 0 || req.StopPrice > 0 || len(req.TakeProfitLegs) > 0 {
		batchReq := buildTPSLBatchRequest(req, req.Quantity, req.EntryPrice, req.Strategy, req.TimeInForce, "")
		prep, err := s.prepareLighterBatchOrderAction(ctx, "", rec.ID, batchReq, false)
		if err != nil {
			return trade.LiveExecReceipt{}, err
		}
		return s.executePreparedLighterOrder(ctx, prep)
	}

	prepReq := HyperliquidOrderPrepareRequest{
		Symbol:          req.Symbol,
		Side:            req.Side,
		Quantity:        req.Quantity,
		Price:           req.EntryPrice,
		OrderType:       req.Strategy,
		Strategy:        req.Strategy,
		Leverage:        req.Leverage,
		MarginMode:      req.MarginMode,
		ReduceOnly:      req.ReduceOnly,
		TimeInForce:     req.TimeInForce,
		TriggerPrice:    req.TriggerPrice,
		TriggerIsMarket: req.TriggerIsMarket,
		TPSL:            req.TPSL,
	}
	if prepReq.Price <= 0 && prepReq.OrderType == trade.StrategyLimit && refPrice > 0 {
		prepReq.Price = refPrice
	}
	prep, err := s.prepareLighterOrderAction(ctx, "", rec.ID, prepReq, ltPrepKindOrder, false, 0, nil)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	return s.executePreparedLighterOrder(ctx, prep)
}

// modifyLiveLighterOrder modifies a resting Lighter L2 order price/size/trigger via Custody V2 fased-signer.
func (s *Store) modifyLiveLighterOrder(ctx context.Context, plan trade.OrderPlan, newPrice, newQty float64) (trade.LiveExecReceipt, error) {
	oid, pErr := strconv.ParseInt(strings.TrimSpace(plan.VenueOrderID), 10, 64)
	if pErr != nil || oid <= 0 {
		return trade.LiveExecReceipt{}, errors.New("valid positive numeric Lighter orderIndex required")
	}
	rec, _, ok := s.resolveLighterCustodyV2Account(ctx, plan.AccountID)
	if !ok || rec == nil {
		return trade.LiveExecReceipt{}, errors.New("live Lighter modify requires a Custody V2 Lighter API account")
	}
	tif := nonEmpty(strings.TrimSpace(plan.TimeInForce), "Alo")
	if plan.TriggerPrice > 0 && plan.TPSL != "" {
		tif = "Gtc"
	}
	modReq := HyperliquidModifyOrderRequest{
		Symbol:          plan.Symbol,
		Side:            plan.Side,
		Size:            newQty,
		Price:           newPrice,
		Leverage:        plan.Leverage,
		ReduceOnly:      plan.ReduceOnly,
		TimeInForce:     tif,
		TriggerPrice:    plan.TriggerPrice,
		TriggerIsMarket: plan.TriggerIsMarket,
		TPSL:            plan.TPSL,
	}
	prep, err := s.prepareLighterModifyAction(ctx, "", rec.ID, oid, modReq, false)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	resMap, err := s.executePreparedLighterModify(ctx, prep)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	txHash, _ := resMap["txHash"].(string)
	return trade.LiveExecReceipt{
		VenueOrderID: strconv.FormatInt(oid, 10),
		TxSignature:  txHash,
		FilledPrice:  newPrice,
	}, nil
}

// cancelLiveLighterOrder cancels a single resting Lighter order via risk-reducing L2CancelOrder (Tx 15).
func (s *Store) cancelLiveLighterOrder(ctx context.Context, plan trade.OrderPlan) error {
	rec, err := s.checkLighterAccountTradingGuard(ctx, plan.AccountID)
	if err != nil {
		return err
	}
	oidStr := strings.TrimSpace(plan.VenueOrderID)
	oid, pErr := strconv.ParseInt(oidStr, 10, 64)
	if pErr != nil || oid <= 0 {
		return errors.New("valid positive numeric Lighter orderIndex required")
	}
	cli, mkt, isFixture, err := s.resolveLighterMarketForExec(ctx, rec.Network, plan.Symbol)
	if err != nil {
		return err
	}
	if isFixture {
		return nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return errors.New("custody signer unavailable")
	}
	nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, false)
	if err != nil {
		return err
	}
	netNorm := strings.ToLower(strings.TrimSpace(rec.Network))
	if netNorm != "testnet" {
		netNorm = "mainnet"
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(netNorm, 0, true)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	intent := venuecrypto.LighterCancelIntent{
		Network:         netNorm,
		ChainID:         chainID,
		OperationID:     newLighterPrepareID(),
		Asset:           mkt.Symbol,
		AccountIndex:    rec.LighterAccountIndex,
		ApiKeyIndex:     rec.LighterApiKeyIndex,
		MarketIndex:     mkt.MarketID,
		OrderIndex:      oid,
		Nonce:           nonce,
		ExpiredAt:       now.UnixMilli() + lighterTxExpiryWindowMs,
		IntentExpiresAt: now.Unix() + 120,
	}
	signed, err := cs.SignLighterCancel(ctx, rec.ID, intent)
	if err != nil {
		return err
	}
	if _, err := cli.SendTx(ctx, signed.TxType, signed.TxInfoJSON, false); err != nil {
		if lighter.IsInvalidNonceError(err) {
			cli.ResetNonce(intent.AccountIndex, intent.ApiKeyIndex)
		}
		return err
	}
	cli.RecordSubmittedNonce(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce)
	return nil
}

// CancelLighterOrdersBatch cancels 1..50 specific Lighter orders (via SendTxBatch of Tx 15)
// or cancels all resting orders (via Tx 16 L2CancelAllOrders when Cancels is empty).
func (s *Store) CancelLighterOrdersBatch(ctx context.Context, accountID string, req HyperliquidBatchCancelRequest) (map[string]any, error) {
	rec, err := s.checkLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	netNorm := strings.ToLower(strings.TrimSpace(rec.Network))
	if netNorm != "testnet" {
		netNorm = "mainnet"
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(netNorm, 0, true)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	nowMs := now.UnixMilli()

	// Empty list => immediate CancelAll (Tx 16).
	if len(req.Cancels) == 0 {
		if isFixture {
			return map[string]any{"state": "ok", "txHash": "lighter-cancel-all-fixture"}, nil
		}
		cs, cErr := s.custodyBackend()
		if cErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, false)
		if err != nil {
			return nil, err
		}
		intent := venuecrypto.LighterCancelAllIntent{
			Network:         netNorm,
			ChainID:         chainID,
			OperationID:     newLighterPrepareID(),
			AccountIndex:    rec.LighterAccountIndex,
			ApiKeyIndex:     rec.LighterApiKeyIndex,
			TimeInForce:     venuecrypto.LighterCancelAllImmediate,
			Time:            0,
			Nonce:           nonce,
			ExpiredAt:       nowMs + lighterTxExpiryWindowMs,
			IntentExpiresAt: now.Unix() + 120,
		}
		signed, err := cs.SignLighterCancelAll(ctx, rec.ID, intent)
		if err != nil {
			return nil, err
		}
		res, err := cli.SendTx(ctx, signed.TxType, signed.TxInfoJSON, true)
		if err != nil {
			if lighter.IsInvalidNonceError(err) {
				cli.ResetNonce(intent.AccountIndex, intent.ApiKeyIndex)
			}
			return nil, err
		}
		cli.RecordSubmittedNonce(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce)
		return map[string]any{"state": "ok", "txHash": nonEmpty(res.TxHash, signed.TxHashHex), "cancelledAll": true}, nil
	}

	if len(req.Cancels) > 50 {
		return nil, errors.New("cancels must contain 1..50 items")
	}
	if isFixture {
		return map[string]any{"state": "ok", "count": len(req.Cancels)}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	baseNonce, err := cli.AllocateNonceRange(ctx, rec.LighterAccountIndex, rec.LighterApiKeyIndex, len(req.Cancels))
	if err != nil {
		return nil, err
	}
	nonces := make([]int64, len(req.Cancels))
	for i := range req.Cancels {
		nonces[i] = baseNonce + int64(i)
	}
	txTypes := make([]uint8, 0, len(req.Cancels))
	txInfos := make([]string, 0, len(req.Cancels))
	for i, c := range req.Cancels {
		mkt, ok := snap.FindBySymbol(c.Symbol)
		if !ok {
			return nil, fmt.Errorf("unknown Lighter market %q", c.Symbol)
		}
		intent := venuecrypto.LighterCancelIntent{
			Network:         netNorm,
			ChainID:         chainID,
			OperationID:     fmt.Sprintf("%s-%d", newLighterPrepareID(), i),
			Asset:           mkt.Symbol,
			AccountIndex:    rec.LighterAccountIndex,
			ApiKeyIndex:     rec.LighterApiKeyIndex,
			MarketIndex:     mkt.MarketID,
			OrderIndex:      int64(c.OrderID),
			Nonce:           nonces[i],
			ExpiredAt:       nowMs + lighterTxExpiryWindowMs,
			IntentExpiresAt: now.Unix() + 120,
		}
		signed, sErr := cs.SignLighterCancel(ctx, rec.ID, intent)
		if sErr != nil {
			return nil, sErr
		}
		txTypes = append(txTypes, signed.TxType)
		txInfos = append(txInfos, signed.TxInfoJSON)
	}
	res, err := cli.SendTxBatch(ctx, txTypes, txInfos)
	if err != nil {
		if lighter.IsInvalidNonceError(err) {
			cli.ResetNonce(rec.LighterAccountIndex, rec.LighterApiKeyIndex)
		}
		return nil, err
	}
	cli.RecordSubmittedNonce(rec.LighterAccountIndex, rec.LighterApiKeyIndex, nonces[len(nonces)-1])
	return map[string]any{"state": "ok", "txHashes": res.TxHashes, "count": len(res.TxHashes)}, nil
}

// ScheduleLighterCancel configures or clears Lighter's Dead Man's Switch via L2CancelAllOrders (Tx 16).
func (s *Store) ScheduleLighterCancel(ctx context.Context, accountID string, timeMs uint64) (map[string]any, error) {
	rec, err := s.checkLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	netNorm := strings.ToLower(strings.TrimSpace(rec.Network))
	if netNorm != "testnet" {
		netNorm = "mainnet"
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(netNorm, 0, true)
	if err != nil {
		return nil, err
	}
	tif := venuecrypto.LighterCancelAllScheduled
	tVal := int64(timeMs)
	if timeMs == 0 {
		tif = venuecrypto.LighterCancelAllAbortScheduled
		tVal = 0
	}
	if s.providerFixture && !s.hasLighterTestOverride(rec.Network) {
		return map[string]any{"state": "ok", "txHash": "lighter-dms-fixture", "timeInForce": tif, "timeMs": timeMs}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	cli, err := s.lighterClient(rec.Network)
	if err != nil {
		return nil, err
	}
	nonce, err := cli.AllocateNonce(ctx, rec.LighterAccountIndex, rec.LighterApiKeyIndex)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	intent := venuecrypto.LighterCancelAllIntent{
		Network:         netNorm,
		ChainID:         chainID,
		OperationID:     newLighterPrepareID(),
		AccountIndex:    rec.LighterAccountIndex,
		ApiKeyIndex:     rec.LighterApiKeyIndex,
		TimeInForce:     tif,
		Time:            tVal,
		Nonce:           nonce,
		ExpiredAt:       now.UnixMilli() + lighterTxExpiryWindowMs,
		IntentExpiresAt: now.Unix() + 120,
	}
	signed, err := cs.SignLighterCancelAll(ctx, rec.ID, intent)
	if err != nil {
		return nil, err
	}
	res, err := cli.SendTx(ctx, signed.TxType, signed.TxInfoJSON, true)
	if err != nil {
		if lighter.IsInvalidNonceError(err) {
			cli.ResetNonce(intent.AccountIndex, intent.ApiKeyIndex)
		}
		return nil, err
	}
	cli.RecordSubmittedNonce(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce)
	return map[string]any{"state": "ok", "txHash": nonEmpty(res.TxHash, signed.TxHashHex), "timeInForce": tif, "timeMs": timeMs}, nil
}

// --- Lighter Account Data Readers (Unified with #trade Bottom Dock & #wallets/api) ---

func (s *Store) FetchLighterAccountPositions(ctx context.Context, rec venueAccountRecord) ([]cex.VenuePosition, error) {
	if rec.LighterAccountIndex <= 0 {
		return []cex.VenuePosition{}, nil
	}
	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return []cex.VenuePosition{}, nil
	}
	if isFixture {
		return []cex.VenuePosition{{
			Venue:            "lighter",
			Symbol:           "SOL",
			Side:             "long",
			Quantity:         2.5,
			EntryPrice:       182.0,
			MarkPrice:        185.0,
			LiquidationPrice: 145.0,
			UnrealizedPnL:    7.5,
			Leverage:         5,
			MaxLeverage:      25,
			MarginMode:       "cross",
			MarginUsed:       92.5,
		}}, nil
	}
	state, err := cli.FetchAccountState(ctx, rec.LighterAccountIndex)
	if err != nil {
		return []cex.VenuePosition{}, nil
	}
	out := make([]cex.VenuePosition, 0, len(state.Positions))
	for _, p := range state.Positions {
		sz := math.Abs(p.Position)
		if sz <= 0 {
			continue
		}
		side := "long"
		if p.Sign < 0 {
			side = "short"
		}
		entryPx := p.AvgEntryPrice
		posVal := p.PositionValue
		upnl := p.UnrealizedPnL
		liqPx := p.LiquidationPrice
		allocMargin := p.AllocatedMargin
		markPx := 0.0
		if posVal > 0 && sz > 0 {
			markPx = math.Abs(posVal) / sz
		}
		sym := strings.TrimSpace(p.Symbol)
		maxLev := 20.0
		if snap != nil {
			if m, ok := snap.FindByID(p.MarketID); ok {
				if sym == "" {
					sym = m.Symbol
				}
				if markPx <= 0 && m.MarkPrice > 0 {
					markPx = m.MarkPrice
				}
				if m.MaxLeverage > 0 {
					maxLev = float64(m.MaxLeverage)
				}
			}
		}
		if markPx <= 0 {
			markPx = entryPx
		}
		lev := float64(p.Leverage())
		if lev <= 0 {
			lev = 1
		}
		marginMode := "cross"
		if p.MarginMode == 1 {
			marginMode = "isolated"
		}
		marginUsed := allocMargin
		if marginUsed <= 0 && posVal > 0 && lev > 0 {
			marginUsed = math.Abs(posVal) / lev
		}
		roe := 0.0
		if marginUsed > 0 {
			roe = upnl / marginUsed
		}
		out = append(out, cex.VenuePosition{
			Venue:            "lighter",
			Symbol:           sym,
			Side:             side,
			Quantity:         sz,
			EntryPrice:       entryPx,
			MarkPrice:        markPx,
			LiquidationPrice: liqPx,
			UnrealizedPnL:    upnl,
			Leverage:         lev,
			MaxLeverage:      maxLev,
			MarginMode:       marginMode,
			MarginUsed:       marginUsed,
			ReturnOnEquity:   roe,
		})
	}
	return out, nil
}

func (s *Store) FetchLighterAccountOpenOrders(ctx context.Context, rec venueAccountRecord) ([]cex.VenueOpenOrder, error) {
	if rec.LighterAccountIndex <= 0 {
		return []cex.VenueOpenOrder{}, nil
	}
	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return []cex.VenueOpenOrder{}, nil
	}
	if isFixture {
		return []cex.VenueOpenOrder{{
			Venue:       "lighter",
			OrderID:     "900001",
			Symbol:      "SOL",
			Side:        "buy",
			OrderType:   "limit",
			TimeInForce: "Gtt",
			Price:       180.0,
			Quantity:    1.5,
			OrigSize:    1.5,
			Status:      "open",
		}}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return []cex.VenueOpenOrder{}, nil
	}
	authTok, aErr := s.lighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		// Gracefully return empty orders when key is locked or not registered yet (prevents noisy UI errors).
		return []cex.VenueOpenOrder{}, nil
	}
	orders, err := cli.FetchActiveOrders(ctx, rec.LighterAccountIndex, -1, authTok)
	if err != nil {
		return []cex.VenueOpenOrder{}, nil
	}
	out := make([]cex.VenueOpenOrder, 0, len(orders))
	for _, o := range orders {
		sym := strings.TrimSpace(o.Symbol)
		if sym == "" && snap != nil {
			if m, ok := snap.FindByID(o.MarketID); ok {
				sym = m.Symbol
			}
		}
		if sym == "" {
			sym = fmt.Sprintf("MKT-%d", o.MarketID)
		}
		side := "buy"
		if o.IsAsk {
			side = "sell"
		}
		px := o.Price
		remSz := o.RemainingBaseAmount
		origSz := o.InitialBaseAmount
		if remSz <= 0 {
			remSz = origSz
		}
		trigPx := o.TriggerPrice
		oidStr := strings.TrimSpace(o.OrderID)
		if oidStr == "" {
			oidStr = strconv.FormatInt(o.OrderIndex, 10)
		}
		ordType := strings.ToLower(strings.TrimSpace(o.OrderType))
		if ordType == "" {
			ordType = "limit"
		}
		isTrigger := trigPx > 0 || strings.Contains(ordType, "stop") || strings.Contains(ordType, "take")
		tif := strings.TrimSpace(o.TimeInForce)
		switch strings.ToLower(tif) {
		case "good-till-time", "gtt":
			tif = "Gtc"
		case "immediate-or-cancel", "ioc":
			tif = "Ioc"
		case "post-only", "post_only":
			tif = "Alo"
		}
		ts := o.CreatedAtMs
		if ts > 0 && ts < 1_000_000_000_000 {
			ts *= 1000
		}
		out = append(out, cex.VenueOpenOrder{
			Venue:         "lighter",
			OrderID:       oidStr,
			ClientOrderID: strconv.FormatInt(o.ClientOrderIndex, 10),
			Symbol:        sym,
			Side:          side,
			OrderType:     ordType,
			TimeInForce:   tif,
			ReduceOnly:    o.ReduceOnly,
			Price:         px,
			Quantity:      remSz,
			OrigSize:      origSz,
			IsTrigger:     isTrigger,
			TriggerPrice:  trigPx,
			Status:        nonEmpty(strings.TrimSpace(o.Status), "open"),
			CreatedAt:     ts,
		})
	}
	return out, nil
}

func (s *Store) FetchLighterAccountSpotBalances(ctx context.Context, rec venueAccountRecord) ([]hyperliquid.SpotBalance, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.SpotBalance{}, nil
	}
	cli, _, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return []hyperliquid.SpotBalance{}, nil
	}
	if isFixture {
		return []hyperliquid.SpotBalance{
			{Coin: "USDC", Total: "10000.00", Hold: "0.00"},
		}, nil
	}
	state, err := cli.FetchAccountState(ctx, rec.LighterAccountIndex)
	if err != nil {
		return []hyperliquid.SpotBalance{}, nil
	}
	out := make([]hyperliquid.SpotBalance, 0, len(state.Assets)+1)
	seenUSDC := false
	for _, a := range state.Assets {
		sym := strings.ToUpper(strings.TrimSpace(a.Symbol))
		if sym == "" {
			continue
		}
		if sym == "USDC" {
			seenUSDC = true
		}
		out = append(out, hyperliquid.SpotBalance{
			Coin:  sym,
			Total: strconv.FormatFloat(a.Balance, 'f', -1, 64),
			Hold:  strconv.FormatFloat(a.LockedBalance, 'f', -1, 64),
		})
	}
	if !seenUSDC && state.Collateral > 0 {
		out = append([]hyperliquid.SpotBalance{{
			Coin:  "USDC",
			Total: strconv.FormatFloat(state.Collateral, 'f', 4, 64),
			Hold:  "0",
		}}, out...)
	}
	return out, nil
}

func (s *Store) FetchLighterAccountOrderHistory(ctx context.Context, rec venueAccountRecord) ([]hyperliquid.HistoricalOrder, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	if isFixture {
		nowMs := s.now().UTC().UnixMilli()
		return []hyperliquid.HistoricalOrder{
			{
				OrderID:         900101,
				Coin:            "SOL",
				Side:            "B",
				LimitPx:         "182.0",
				Sz:              "0",
				OrigSz:          "2.5",
				Timestamp:       nowMs - 3600_000,
				StatusTimestamp: nowMs - 3598_000,
				Status:          "filled",
				OrderType:       "Limit",
				TimeInForce:     "Gtc",
			},
			{
				OrderID:         900102,
				Coin:            "BTC",
				Side:            "A",
				LimitPx:         "95000.0",
				Sz:              "0.05",
				OrigSz:          "0.05",
				Timestamp:       nowMs - 7200_000,
				StatusTimestamp: nowMs - 7100_000,
				Status:          "canceled",
				OrderType:       "Limit",
				TimeInForce:     "Alo",
			},
		}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	authTok, aErr := s.lighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	orders, err := cli.FetchInactiveOrders(ctx, rec.LighterAccountIndex, authTok, 200)
	if err == nil && len(orders) > 0 {
		out := make([]hyperliquid.HistoricalOrder, 0, len(orders))
		for _, o := range orders {
			sym := strings.TrimSpace(o.Symbol)
			if sym == "" && snap != nil {
				if m, ok := snap.FindByID(o.MarketID); ok {
					sym = m.Symbol
				}
			}
			if sym == "" {
				sym = fmt.Sprintf("MKT-%d", o.MarketID)
			}
			sideCode := "B"
			if o.IsAsk {
				sideCode = "A"
			}
			status := strings.TrimSpace(o.Status)
			if status == "" {
				if o.FilledBaseAmount > 0 && o.RemainingBaseAmount <= 0 {
					status = "filled"
				} else {
					status = "canceled"
				}
			}
			ts := o.CreatedAtMs
			if ts > 0 && ts < 1_000_000_000_000 {
				ts *= 1000
			}
			out = append(out, hyperliquid.HistoricalOrder{
				OrderID:         uint64(max(o.OrderIndex, 0)),
				ClientOrderID:   strconv.FormatInt(o.ClientOrderIndex, 10),
				Coin:            sym,
				Side:            sideCode,
				LimitPx:         strconv.FormatFloat(o.Price, 'f', -1, 64),
				Sz:              strconv.FormatFloat(o.RemainingBaseAmount, 'f', -1, 64),
				OrigSz:          strconv.FormatFloat(o.InitialBaseAmount, 'f', -1, 64),
				Timestamp:       ts,
				StatusTimestamp: ts,
				Status:          status,
				OrderType:       nonEmpty(strings.TrimSpace(o.OrderType), "limit"),
				TimeInForce:     strings.TrimSpace(o.TimeInForce),
				ReduceOnly:      o.ReduceOnly,
				IsTrigger:       o.TriggerPrice > 0,
				TriggerPx:       strconv.FormatFloat(o.TriggerPrice, 'f', -1, 64),
			})
		}
		return out, nil
	}
	// Fallback: synthesize filled order history from recent trades if inactiveOrders endpoint is empty/unavailable.
	fills, fErr := s.FetchLighterAccountFills(ctx, rec)
	if fErr != nil || len(fills) == 0 {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	out := make([]hyperliquid.HistoricalOrder, 0, len(fills))
	for _, f := range fills {
		out = append(out, hyperliquid.HistoricalOrder{
			OrderID:         f.Oid,
			Coin:            f.Coin,
			Side:            f.Side,
			LimitPx:         f.Px,
			Sz:              "0",
			OrigSz:          f.Sz,
			Timestamp:       f.Time,
			StatusTimestamp: f.Time,
			Status:          "filled",
			OrderType:       "Trade",
		})
	}
	return out, nil
}

func (s *Store) FetchLighterAccountFills(ctx context.Context, rec venueAccountRecord) ([]hyperliquid.UserFill, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.UserFill{}, nil
	}
	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return []hyperliquid.UserFill{}, nil
	}
	if isFixture {
		nowMs := s.now().UTC().UnixMilli()
		return []hyperliquid.UserFill{
			{Coin: "SOL", Px: "182.0", Sz: "2.5", Side: "B", Time: nowMs - 3600_000, Dir: "Open Long", ClosedPnl: "0", Fee: "0.00", FeeToken: "USDC"},
		}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return []hyperliquid.UserFill{}, nil
	}
	authTok, aErr := s.lighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return []hyperliquid.UserFill{}, nil
	}
	trades, err := cli.FetchAccountTrades(ctx, rec.LighterAccountIndex, authTok, 200)
	if err != nil {
		return []hyperliquid.UserFill{}, nil
	}
	out := make([]hyperliquid.UserFill, 0, len(trades))
	for _, tr := range trades {
		sym := strings.TrimSpace(tr.Symbol)
		if sym == "" && snap != nil {
			if m, ok := snap.FindByID(tr.MarketID); ok {
				sym = m.Symbol
			}
		}
		if sym == "" {
			sym = fmt.Sprintf("MKT-%d", tr.MarketID)
		}
		isBuy := tr.BidAccountID == rec.LighterAccountIndex
		sideCode := "A"
		dir := "Sell"
		oid := uint64(0)
		feeRate := tr.TakerFee
		if isBuy {
			sideCode = "B"
			dir = "Buy"
			if tr.BidOrderID > 0 {
				oid = uint64(tr.BidOrderID)
			}
			if !tr.IsMakerAsk {
				feeRate = tr.MakerFee
			}
		} else {
			if tr.AskOrderID > 0 {
				oid = uint64(tr.AskOrderID)
			}
			if tr.IsMakerAsk {
				feeRate = tr.MakerFee
			}
		}
		ts := tr.TimestampMs
		if ts > 0 && ts < 1_000_000_000_000 {
			ts *= 1000
		}
		notional := tr.USDAmount
		if notional <= 0 {
			notional = tr.Price * tr.Size
		}
		feeUSD := 0.0
		if feeRate > 0 && notional > 0 {
			feeUSD = notional * (feeRate / float64(venuecrypto.LighterFeeTick))
		}
		out = append(out, hyperliquid.UserFill{
			Coin:     sym,
			Px:       strconv.FormatFloat(tr.Price, 'f', -1, 64),
			Sz:       strconv.FormatFloat(tr.Size, 'f', -1, 64),
			Side:     sideCode,
			Time:     ts,
			Dir:      dir,
			Fee:      strconv.FormatFloat(feeUSD, 'f', 4, 64),
			FeeToken: "USDC",
			Oid:      oid,
			Tid:      tr.TradeID,
			Hash:     tr.TxHash,
		})
	}
	return out, nil
}

func (s *Store) FetchLighterAccountFunding(ctx context.Context, rec venueAccountRecord) ([]hyperliquid.UserFunding, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.UserFunding{}, nil
	}
	cli, snap, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil || isFixture {
		return []hyperliquid.UserFunding{}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return []hyperliquid.UserFunding{}, nil
	}
	authTok, aErr := s.lighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return []hyperliquid.UserFunding{}, nil
	}
	rows, err := cli.FetchPositionFunding(ctx, rec.LighterAccountIndex, authTok, 100)
	if err != nil {
		return []hyperliquid.UserFunding{}, nil
	}
	out := make([]hyperliquid.UserFunding, 0, len(rows))
	for _, r := range rows {
		sym := strings.TrimSpace(r.Symbol)
		if sym == "" && snap != nil {
			if m, ok := snap.FindByID(r.MarketID); ok {
				sym = m.Symbol
			}
		}
		ts := r.TimestampSec * 1000
		out = append(out, hyperliquid.UserFunding{
			Time:        ts,
			Coin:        nonEmpty(sym, fmt.Sprintf("MKT-%d", r.MarketID)),
			Usdc:        strconv.FormatFloat(r.ChangeUSD, 'f', 6, 64),
			Szi:         strings.TrimSpace(r.PositionSize),
			FundingRate: strings.TrimSpace(r.Rate),
		})
	}
	return out, nil
}

func (s *Store) FetchLighterAccountPortfolio(ctx context.Context, rec venueAccountRecord) ([]hyperliquid.PortfolioPeriod, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	cli, _, isFixture, err := s.loadLighterMarketsForExec(ctx, rec.Network)
	if err != nil || isFixture {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	authTok, aErr := s.lighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	nowSec := s.now().UTC().Unix()
	specs := []struct {
		name string
		res  string
		span int64
	}{
		{"day", "1h", 24 * 3600},
		{"week", "4h", 7 * 24 * 3600},
		{"month", "1d", 30 * 24 * 3600},
	}
	periods := make([]hyperliquid.PortfolioPeriod, 0, len(specs))
	for _, sp := range specs {
		pts, pErr := cli.FetchAccountPnL(ctx, rec.LighterAccountIndex, authTok, sp.res, nowSec-sp.span, nowSec, 60)
		if pErr != nil || len(pts) == 0 {
			continue
		}
		eq := make([]hyperliquid.PortfolioPoint, 0, len(pts))
		pnl := make([]hyperliquid.PortfolioPoint, 0, len(pts))
		for _, pt := range pts {
			tsMs := pt.TimestampSec * 1000
			eq = append(eq, hyperliquid.PortfolioPoint{Timestamp: tsMs, Value: pt.TotalEquity})
			pnl = append(pnl, hyperliquid.PortfolioPoint{Timestamp: tsMs, Value: pt.TradePnL})
		}
		periods = append(periods, hyperliquid.PortfolioPeriod{
			Period:              sp.name,
			AccountValueHistory: eq,
			PnlHistory:          pnl,
		})
	}
	return periods, nil
}

func (s *Store) FetchLighterAccountTwapStates(ctx context.Context, rec venueAccountRecord) ([]hyperliquid.TwapState, error) {
	orders, err := s.FetchLighterAccountOpenOrders(ctx, rec)
	if err != nil {
		return []hyperliquid.TwapState{}, nil
	}
	out := make([]hyperliquid.TwapState, 0)
	for _, o := range orders {
		if !strings.EqualFold(o.OrderType, "twap") {
			continue
		}
		tid, _ := strconv.ParseUint(o.OrderID, 10, 64)
		side := "B"
		if strings.EqualFold(o.Side, "sell") {
			side = "A"
		}
		out = append(out, hyperliquid.TwapState{
			TwapID:       tid,
			Coin:         o.Symbol,
			Side:         side,
			Size:         strconv.FormatFloat(o.OrigSize, 'f', -1, 64),
			ExecutedSize: strconv.FormatFloat(math.Max(0, o.OrigSize-o.Quantity), 'f', -1, 64),
			ReduceOnly:   o.ReduceOnly,
			Timestamp:    o.CreatedAt,
		})
	}
	return out, nil
}

// --- HTTP Dispatch Helpers for Lighter Venue Routes ---

func (h *HTTPHandler) handleLighterVenueLeverage(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidLeverageRequest) {
	hasOwner := h.hasAnyOwnerAuth(ctx)
	sessHash := tokenHash(token)
	presented := h.presentedStepUpDigest(r, token, "lighter-sign", id)

	if req.Prepare {
		prep, err := h.store.prepareLighterLeverageAction(ctx, sessHash, id, req, hasOwner)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		h.store.storeLighterPrepared(prep)
		writeJSON(w, 200, map[string]any{
			"prepareId":      prep.ID,
			"bindingDigest":  prep.BindingDigest,
			"requiresStepUp": prep.RequiresStepUp,
			"expiresAt":      prep.ExpiresAt.Unix(),
			"intent":         prep.LeverageIntent,
		})
		return
	}
	rec, gErr := h.store.checkLighterAccountTradingGuard(ctx, id)
	if gErr != nil {
		writeHyperliquidExecError(w, gErr)
		return
	}
	modeStr := strings.ToLower(strings.TrimSpace(req.MarginMode))
	if modeStr == "" {
		modeStr = strings.ToLower(strings.TrimSpace(rec.Policy.MarginMode))
	}
	mm := venuecrypto.LighterMarginModeIsolated
	if modeStr == "cross" {
		mm = venuecrypto.LighterMarginModeCross
	}
	wantFP := lighterFingerprint(rec.ID, ltPrepKindLeverage, lighter.NormalizeLighterSymbol(req.Symbol), strconv.FormatUint(uint64(req.Leverage), 10), strconv.FormatUint(uint64(mm), 10))
	prep, ok := h.store.lookupLighterPrepared(sessHash, id, ltPrepKindLeverage, req.PrepareID, presented, wantFP)
	if !ok {
		if strings.TrimSpace(req.PrepareID) != "" {
			writeError(w, 400, "prepared action missing or expired; prepare again")
			return
		}
		var pErr error
		prep, pErr = h.store.prepareLighterLeverageAction(ctx, sessHash, id, req, hasOwner)
		if pErr != nil {
			writeHyperliquidExecError(w, pErr)
			return
		}
		h.store.storeLighterPrepared(prep)
	}
	execCtx := ctx
	if prep.RequiresStepUp || hasOwner {
		if presented == "" {
			writeLighterStepUpRequired(w, id, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
			return
		}
		var stepOK bool
		execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", id, prep.BindingDigest)
		if !stepOK {
			return
		}
	}
	h.store.consumeLighterPrepared(prep.ID)
	res, err := h.store.executePreparedLighterLeverage(execCtx, prep)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"updated":  true,
		"symbol":   prep.LeverageIntent.Asset,
		"leverage": prep.LeverageIntent.Leverage,
		"isCross":  prep.LeverageIntent.MarginMode == venuecrypto.LighterMarginModeCross,
		"result":   res,
	})
}

func (h *HTTPHandler) handleLighterVenueIsolatedMargin(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidIsolatedMarginRequest) {
	hasOwner := h.hasAnyOwnerAuth(ctx)
	sessHash := tokenHash(token)
	presented := h.presentedStepUpDigest(r, token, "lighter-sign", id)

	var (
		execPrep *lighterPreparedAction
		pOK      bool
	)
	if !req.Prepare && (strings.TrimSpace(req.PrepareID) != "" || presented != "") {
		execPrep, pOK = h.store.lookupLighterPrepared(sessHash, id, ltPrepKindMargin, req.PrepareID, presented, "")
	}
	if !pOK {
		if !req.Prepare && strings.TrimSpace(req.PrepareID) != "" {
			writeError(w, 400, "prepared isolated margin action missing or expired; prepare again")
			return
		}
		prep, err := h.store.prepareLighterMarginAction(ctx, sessHash, id, req, hasOwner)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		h.store.storeLighterPrepared(prep)
		if req.Prepare {
			writeJSON(w, 200, map[string]any{
				"prepareId":      prep.ID,
				"bindingDigest":  prep.BindingDigest,
				"requiresStepUp": prep.RequiresStepUp,
				"expiresAt":      prep.ExpiresAt.Unix(),
				"intent":         prep.MarginIntent,
			})
			return
		}
		execPrep = prep
	}
	execCtx := ctx
	if execPrep.RequiresStepUp || (hasOwner && presented != "") {
		if presented == "" {
			writeLighterStepUpRequired(w, id, execPrep.BindingDigest, execPrep.ID, execPrep.ExpiresAt.Unix())
			return
		}
		var stepOK bool
		execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", id, execPrep.BindingDigest)
		if !stepOK {
			return
		}
	}
	h.store.consumeLighterPrepared(execPrep.ID)
	res, err := h.store.executePreparedLighterMargin(execCtx, execPrep)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"updated": true, "result": res})
}

func (h *HTTPHandler) handleLighterVenueOrderPrepare(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidOrderPrepareRequest) {
	prep, err := h.store.prepareLighterOrderAction(ctx, tokenHash(token), id, req, ltPrepKindOrder, h.hasAnyOwnerAuth(ctx), 0, nil)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}
	h.store.storeLighterPrepared(prep)
	writeJSON(w, 200, map[string]any{
		"prepareId":      prep.ID,
		"bindingDigest":  prep.BindingDigest,
		"requiresStepUp": prep.RequiresStepUp,
		"expiresAt":      prep.ExpiresAt.Unix(),
		"preview":        prep.Preview,
		"intent":         prep.OrderIntent,
	})
}

func (h *HTTPHandler) handleLighterVenueOrderConfirm(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id, prepareID string) {
	if _, gErr := h.store.checkLighterAccountTradingGuard(ctx, id); gErr != nil {
		writeHyperliquidExecError(w, gErr)
		return
	}
	sessHash := tokenHash(token)
	prep, ok := h.store.lookupLighterPrepared(sessHash, id, ltPrepKindOrder, prepareID, "", "")
	if !ok {
		writeError(w, 400, "prepared order missing or expired; prepare again")
		return
	}
	execCtx := ctx
	if prep.RequiresStepUp || (h.hasAnyOwnerAuth(ctx) && strings.TrimSpace(r.Header.Get(stepUpHeaderName)) != "") {
		if strings.TrimSpace(r.Header.Get(stepUpHeaderName)) == "" {
			writeLighterStepUpRequired(w, id, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
			return
		}
		var stepOK bool
		execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", id, prep.BindingDigest)
		if !stepOK {
			return
		}
	}
	h.store.consumeLighterPrepared(prep.ID)
	receipt, err := h.store.executePreparedLighterOrder(execCtx, prep)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"submitted": true, "receipt": receipt})
}

func (h *HTTPHandler) handleLighterVenueOrderModify(w http.ResponseWriter, r *http.Request, ctx context.Context, token, acctID string, oid uint64, req HyperliquidModifyOrderRequest) {
	if _, gErr := h.store.checkLighterAccountTradingGuard(ctx, acctID); gErr != nil {
		writeHyperliquidExecError(w, gErr)
		return
	}
	hasOwner := h.hasAnyOwnerAuth(ctx)
	sessHash := tokenHash(token)
	presented := h.presentedStepUpDigest(r, token, "lighter-sign", acctID)
	wantFP := lighterFingerprint(
		acctID, ltPrepKindModify, strconv.FormatUint(oid, 10), lighter.NormalizeLighterSymbol(req.Symbol),
		strconv.FormatFloat(req.Price, 'f', -1, 64),
		strconv.FormatFloat(req.Size, 'f', -1, 64),
		strconv.FormatFloat(req.TriggerPrice, 'f', -1, 64),
	)
	prep, ok := h.store.lookupLighterPrepared(sessHash, acctID, ltPrepKindModify, req.PrepareID, presented, wantFP)
	if !ok {
		if strings.TrimSpace(req.PrepareID) != "" {
			writeError(w, 400, "prepared action missing or expired; prepare again")
			return
		}
		var pErr error
		prep, pErr = h.store.prepareLighterModifyAction(ctx, sessHash, acctID, int64(oid), req, hasOwner)
		if pErr != nil {
			writeHyperliquidExecError(w, pErr)
			return
		}
		h.store.storeLighterPrepared(prep)
	}
	if req.Prepare {
		writeJSON(w, 200, map[string]any{
			"prepareId":      prep.ID,
			"bindingDigest":  prep.BindingDigest,
			"requiresStepUp": prep.RequiresStepUp,
			"expiresAt":      prep.ExpiresAt.Unix(),
			"preview":        prep.Preview,
			"intent":         prep.ModifyIntent,
		})
		return
	}
	execCtx := ctx
	if prep.RequiresStepUp || (hasOwner && presented != "") {
		if presented == "" {
			writeLighterStepUpRequired(w, acctID, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
			return
		}
		var stepOK bool
		execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", acctID, prep.BindingDigest)
		if !stepOK {
			return
		}
	}
	h.store.consumeLighterPrepared(prep.ID)
	res, err := h.store.executePreparedLighterModify(execCtx, prep)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"modified": true, "orderId": strconv.FormatUint(oid, 10), "result": res})
}

func (h *HTTPHandler) handleLighterVenueBatchOrders(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidBatchOrderRequest) {
	hasOwner := h.hasAnyOwnerAuth(ctx)
	sessHash := tokenHash(token)
	presented := h.presentedStepUpDigest(r, token, "lighter-sign", id)

	var (
		execPrep *lighterPreparedAction
		pOK      bool
	)
	if !req.Prepare && (strings.TrimSpace(req.PrepareID) != "" || presented != "") {
		execPrep, pOK = h.store.lookupLighterPrepared(sessHash, id, "", req.PrepareID, presented, "")
	}
	if !pOK {
		if !req.Prepare && strings.TrimSpace(req.PrepareID) != "" {
			writeError(w, 400, "prepared batch action missing or expired; prepare again")
			return
		}
		prep, err := h.store.prepareLighterBatchOrderAction(ctx, sessHash, id, req, hasOwner)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		h.store.storeLighterPrepared(prep)
		if req.Prepare {
			var intent any = prep.OrderIntent
			if prep.GroupedIntent != nil {
				intent = prep.GroupedIntent
			} else if len(prep.BatchIntents) > 0 {
				intent = prep.BatchIntents
			}
			writeJSON(w, 200, map[string]any{
				"prepareId":      prep.ID,
				"bindingDigest":  prep.BindingDigest,
				"requiresStepUp": prep.RequiresStepUp,
				"expiresAt":      prep.ExpiresAt.Unix(),
				"preview":        prep.Preview,
				"intent":         intent,
			})
			return
		}
		execPrep = prep
	}
	execCtx := ctx
	if execPrep.RequiresStepUp || (hasOwner && presented != "") {
		if presented == "" {
			writeLighterStepUpRequired(w, id, execPrep.BindingDigest, execPrep.ID, execPrep.ExpiresAt.Unix())
			return
		}
		var stepOK bool
		execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", id, execPrep.BindingDigest)
		if !stepOK {
			return
		}
	}
	h.store.consumeLighterPrepared(execPrep.ID)
	res, err := h.store.executePreparedLighterBatch(execCtx, execPrep)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"submitted": true, "result": res})
}

func (h *HTTPHandler) handleLighterVenueTwapOrder(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidTwapOrderRequest) {
	hasOwner := h.hasAnyOwnerAuth(ctx)
	sessHash := tokenHash(token)
	presented := h.presentedStepUpDigest(r, token, "lighter-sign", id)

	var (
		execPrep *lighterPreparedAction
		pOK      bool
	)
	if !req.Prepare && (strings.TrimSpace(req.PrepareID) != "" || presented != "") {
		execPrep, pOK = h.store.lookupLighterPrepared(sessHash, id, ltPrepKindTwapOrder, req.PrepareID, presented, "")
	}
	if !pOK {
		if !req.Prepare && strings.TrimSpace(req.PrepareID) != "" {
			writeError(w, 400, "prepared TWAP order missing or expired; prepare again")
			return
		}
		dur := req.DurationMinutes
		if dur == 0 {
			dur = 30
		}
		prep, err := h.store.prepareLighterOrderAction(ctx, sessHash, id, HyperliquidOrderPrepareRequest{
			Symbol:     req.Symbol,
			Side:       req.Side,
			Quantity:   req.Quantity,
			OrderType:  "twap",
			ReduceOnly: req.ReduceOnly,
			Leverage:   req.Leverage,
			MarginMode: req.MarginMode,
		}, ltPrepKindTwapOrder, hasOwner, dur, nil)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		h.store.storeLighterPrepared(prep)
		if req.Prepare {
			writeJSON(w, 200, map[string]any{
				"prepareId":      prep.ID,
				"bindingDigest":  prep.BindingDigest,
				"requiresStepUp": prep.RequiresStepUp,
				"expiresAt":      prep.ExpiresAt.Unix(),
				"preview":        prep.Preview,
				"intent":         prep.OrderIntent,
			})
			return
		}
		execPrep = prep
	}
	execCtx := ctx
	if execPrep.RequiresStepUp || (hasOwner && presented != "") {
		if presented == "" {
			writeLighterStepUpRequired(w, id, execPrep.BindingDigest, execPrep.ID, execPrep.ExpiresAt.Unix())
			return
		}
		var stepOK bool
		execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", id, execPrep.BindingDigest)
		if !stepOK {
			return
		}
	}
	h.store.consumeLighterPrepared(execPrep.ID)
	rec, err := h.store.executePreparedLighterOrder(execCtx, execPrep)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"submitted": true, "result": rec})
}

func (s *Store) findOpenLighterPosition(ctx context.Context, accountID, symbol string) (venueAccountRecord, cex.VenuePosition, error) {
	rec, err := s.checkLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return venueAccountRecord{}, cex.VenuePosition{}, err
	}
	positions, err := s.FetchLighterAccountPositions(ctx, rec)
	if err != nil {
		return venueAccountRecord{}, cex.VenuePosition{}, err
	}
	wantNorm := lighter.NormalizeLighterSymbol(symbol)
	for _, p := range positions {
		if strings.EqualFold(p.Symbol, symbol) || lighter.NormalizeLighterSymbol(p.Symbol) == wantNorm {
			return rec, p, nil
		}
	}
	return rec, cex.VenuePosition{}, fmt.Errorf("no open Lighter position found for %q", symbol)
}

func (h *HTTPHandler) handleLighterVenuePositionClose(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidPositionActionRequest) {
	if _, gErr := h.store.checkLighterAccountTradingGuard(ctx, id); gErr != nil {
		writeHyperliquidExecError(w, gErr)
		return
	}
	hasOwner := h.hasAnyOwnerAuth(ctx)
	sessHash := tokenHash(token)
	presented := h.presentedStepUpDigest(r, token, "lighter-sign", id)
	wantSym := lighter.NormalizeLighterSymbol(req.Symbol)
	wantFP := lighterFingerprint(id, ltPrepKindClose, wantSym, strconv.FormatFloat(req.Quantity, 'f', -1, 64))
	prep, ok := h.store.lookupLighterPrepared(sessHash, id, ltPrepKindClose, req.PrepareID, presented, wantFP)
	if !ok {
		if strings.TrimSpace(req.PrepareID) != "" {
			writeError(w, 400, "prepared action missing or expired; prepare again")
			return
		}
		_, pos, fErr := h.store.findOpenLighterPosition(ctx, id, req.Symbol)
		if fErr != nil {
			writeHyperliquidExecError(w, fErr)
			return
		}
		qty := pos.Quantity
		if req.Quantity > 0 && req.Quantity < qty {
			qty = req.Quantity
		}
		if math.IsNaN(qty) || math.IsInf(qty, 0) || qty <= 0 {
			writeError(w, 400, "close quantity must be positive")
			return
		}
		closeSide := trade.SideSell
		if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, "sell") {
			closeSide = trade.SideBuy
		}
		var pErr error
		prep, pErr = h.store.prepareLighterOrderAction(ctx, sessHash, id, HyperliquidOrderPrepareRequest{
			Symbol:      pos.Symbol,
			Side:        closeSide,
			Quantity:    qty,
			OrderType:   "market",
			Leverage:    0,
			MarginMode:  pos.MarginMode,
			ReduceOnly:  true,
			TimeInForce: "Ioc",
		}, ltPrepKindClose, hasOwner, 0, nil)
		if pErr != nil {
			writeHyperliquidExecError(w, pErr)
			return
		}
		prep.RequestFingerprint = wantFP
		h.store.storeLighterPrepared(prep)
	}
	if req.Prepare {
		writeJSON(w, 200, map[string]any{
			"prepareId":      prep.ID,
			"bindingDigest":  prep.BindingDigest,
			"requiresStepUp": prep.RequiresStepUp,
			"expiresAt":      prep.ExpiresAt.Unix(),
			"preview":        prep.Preview,
			"intent":         prep.OrderIntent,
		})
		return
	}
	execCtx := ctx
	if prep.RequiresStepUp || (hasOwner && presented != "") {
		if presented == "" {
			writeLighterStepUpRequired(w, id, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
			return
		}
		var stepOK bool
		execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", id, prep.BindingDigest)
		if !stepOK {
			return
		}
	}
	h.store.consumeLighterPrepared(prep.ID)
	receipt, err := h.store.executePreparedLighterOrder(execCtx, prep)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"closed": true, "receipt": receipt})
}

func (h *HTTPHandler) handleLighterVenuePositionReverse(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidPositionActionRequest) {
	if _, gErr := h.store.checkLighterAccountTradingGuard(ctx, id); gErr != nil {
		writeHyperliquidExecError(w, gErr)
		return
	}
	hasOwner := h.hasAnyOwnerAuth(ctx)
	sessHash := tokenHash(token)
	presented := h.presentedStepUpDigest(r, token, "lighter-sign", id)

	// Leg 2 continuation (open leg after close leg already returned 202 nextStepUp).
	if openPrep, ok := h.store.lookupLighterPrepared(sessHash, id, ltPrepKindReverseOpen, req.PrepareID, presented, ""); ok {
		execCtx := ctx
		if openPrep.RequiresStepUp || (hasOwner && presented != "") {
			if presented == "" {
				writeLighterStepUpRequired(w, id, openPrep.BindingDigest, openPrep.ID, openPrep.ExpiresAt.Unix())
				return
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", id, openPrep.BindingDigest)
			if !stepOK {
				return
			}
		}
		h.store.consumeLighterPrepared(openPrep.ID)
		openRec, err := h.store.executePreparedLighterOrder(execCtx, openPrep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		var closeRec trade.LiveExecReceipt
		if openPrep.CloseReceipt != nil {
			closeRec = *openPrep.CloseReceipt
		}
		writeJSON(w, 200, map[string]any{"reversed": true, "closed": true, "closeReceipt": closeRec, "openReceipt": openRec})
		return
	}

	// Leg 1: reduce-only close of open position.
	rec, pos, fErr := h.store.findOpenLighterPosition(ctx, id, req.Symbol)
	if fErr != nil {
		writeHyperliquidExecError(w, fErr)
		return
	}
	openQty := pos.Quantity
	if req.Quantity > 0 {
		openQty = req.Quantity
	}
	if math.IsNaN(openQty) || math.IsInf(openQty, 0) || openQty <= 0 {
		writeError(w, 400, "reverse quantity must be positive")
		return
	}
	closeSide := trade.SideSell
	if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, "sell") {
		closeSide = trade.SideBuy
	}
	lev := uint32(pos.Leverage)
	if lev == 0 {
		lev = 1
	}
	if rec.Policy.MaxLeverage > 0 && lev > uint32(rec.Policy.MaxLeverage) {
		lev = uint32(rec.Policy.MaxLeverage)
	}
	closeFP := lighterFingerprint(id, "reverse_close", lighter.NormalizeLighterSymbol(pos.Symbol), strconv.FormatFloat(openQty, 'f', -1, 64))
	closePrep, ok := h.store.lookupLighterPrepared(sessHash, id, ltPrepKindClose, req.PrepareID, presented, closeFP)
	if !ok {
		if strings.TrimSpace(req.PrepareID) != "" {
			writeError(w, 400, "prepared action missing or expired; prepare again")
			return
		}
		var pErr error
		closePrep, pErr = h.store.prepareLighterOrderAction(ctx, sessHash, id, HyperliquidOrderPrepareRequest{
			Symbol:      pos.Symbol,
			Side:        closeSide,
			Quantity:    pos.Quantity,
			OrderType:   "market",
			Leverage:    0,
			MarginMode:  pos.MarginMode,
			ReduceOnly:  true,
			TimeInForce: "Ioc",
		}, ltPrepKindClose, hasOwner, 0, nil)
		if pErr != nil {
			writeHyperliquidExecError(w, pErr)
			return
		}
		closePrep.RequestFingerprint = closeFP
		h.store.storeLighterPrepared(closePrep)
	}
	if req.Prepare {
		writeJSON(w, 200, map[string]any{
			"prepareId":      closePrep.ID,
			"bindingDigest":  closePrep.BindingDigest,
			"requiresStepUp": closePrep.RequiresStepUp,
			"expiresAt":      closePrep.ExpiresAt.Unix(),
			"preview":        closePrep.Preview,
			"intent":         closePrep.OrderIntent,
		})
		return
	}
	closeCtx := ctx
	if closePrep.RequiresStepUp || (hasOwner && presented != "") {
		if presented == "" {
			writeLighterStepUpRequired(w, id, closePrep.BindingDigest, closePrep.ID, closePrep.ExpiresAt.Unix())
			return
		}
		var stepOK bool
		closeCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "lighter-sign", id, closePrep.BindingDigest)
		if !stepOK {
			return
		}
	}
	h.store.consumeLighterPrepared(closePrep.ID)
	closeRec, err := h.store.executePreparedLighterOrder(closeCtx, closePrep)
	if err != nil {
		writeHyperliquidExecError(w, err)
		return
	}

	// Leg 2: opposite-direction IOC open with fresh monotonic nonce.
	openPrep, err := h.store.prepareLighterOrderAction(ctx, sessHash, id, HyperliquidOrderPrepareRequest{
		Symbol:      pos.Symbol,
		Side:        closeSide,
		Quantity:    openQty,
		OrderType:   "market",
		Leverage:    lev,
		MarginMode:  pos.MarginMode,
		ReduceOnly:  false,
		TimeInForce: "Ioc",
	}, ltPrepKindReverseOpen, hasOwner, 0, &closeRec)
	if err != nil {
		writeError(w, 400, fmt.Sprintf("position closed (%s), but open leg failed: %v", closeRec.VenueOrderID, err))
		return
	}
	if !openPrep.RequiresStepUp {
		openRec, oErr := h.store.executePreparedLighterOrder(ctx, openPrep)
		if oErr != nil {
			writeError(w, 400, fmt.Sprintf("position closed (%s), but open leg failed: %v", closeRec.VenueOrderID, oErr))
			return
		}
		writeJSON(w, 200, map[string]any{"reversed": true, "closed": true, "closeReceipt": closeRec, "openReceipt": openRec})
		return
	}
	h.store.storeLighterPrepared(openPrep)
	writeJSON(w, 202, map[string]any{
		"reversed":     false,
		"closed":       true,
		"closeReceipt": closeRec,
		"nextStepUp": map[string]any{
			"action":        "lighter-sign",
			"walletId":      id,
			"bindingDigest": openPrep.BindingDigest,
			"prepareId":     openPrep.ID,
			"expiresAt":     openPrep.ExpiresAt.Unix(),
		},
	})
}
