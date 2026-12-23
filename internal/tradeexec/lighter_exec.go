package tradeexec

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	lighterPreparedExecTTL = 110 * time.Second

	lighterAuthTokenReuseGrace = 90 // refresh auth token 90s before deadline
)

const (
	LTPrepKindOrder       = "order"
	LTPrepKindGrouped     = "grouped"
	LTPrepKindBatchOrder  = "batch_order"
	LTPrepKindModify      = "modify"
	LTPrepKindLeverage    = "leverage"
	LTPrepKindMargin      = "margin"
	LTPrepKindClose       = "close"
	LTPrepKindReverseOpen = "reverse_open"
	LTPrepKindTwapOrder   = "twap_order"
)

type preparedLighterOrderCtxKey struct{}

func WithPreparedLighterOrder(ctx context.Context, prep *LighterAction) context.Context {
	return context.WithValue(ctx, preparedLighterOrderCtxKey{}, prep)
}

func preparedLighterOrderFromCtx(ctx context.Context) *LighterAction {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(preparedLighterOrderCtxKey{}).(*LighterAction)
	return v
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

func (s *LighterAdapter) CheckLighterAccountTradingGuard(ctx context.Context, accountID string) (tradeaccounts.Record, error) {
	if s == nil {
		return tradeaccounts.Record{}, errors.New("store unavailable")
	}
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(accountID), "@"), "venue:")
	rec, err := s.Accounts.Lookup(clean)
	if err != nil {
		return tradeaccounts.Record{}, err
	}
	if rec.AccountType != "lighter_api" {
		return tradeaccounts.Record{}, fmt.Errorf("account %s is not a Lighter API account", rec.ID)
	}
	if !rec.CustodyV2Managed {
		return tradeaccounts.Record{}, fmt.Errorf("%w: Lighter account %s requires a Custody V2 ECgFp5 API key", custody.ErrPolicyDenied, rec.ID)
	}
	if rec.Policy.Frozen {
		return tradeaccounts.Record{}, fmt.Errorf("%w: Lighter account %s is frozen", custody.ErrPolicyDenied, rec.ID)
	}
	if s.IsExternalKillActiveForTrade(ctx) {
		return tradeaccounts.Record{}, ErrGlobalKillSwitchActive
	}
	if rec.LighterAccountIndex <= 0 {
		return tradeaccounts.Record{}, fmt.Errorf("%w: Lighter account %s has no resolved L2 account index; complete L1 lookup in Wallets -> API", custody.ErrPolicyDenied, rec.ID)
	}
	netNorm := strings.ToLower(strings.TrimSpace(rec.Network))
	if _, err := venuecrypto.LighterChainIDForNetwork(netNorm); err != nil {
		return tradeaccounts.Record{}, err
	}
	if netNorm == "mainnet" {
		if err := rec.CheckLiveEnabled(); err != nil {
			return tradeaccounts.Record{}, err
		}
		if !s.LiveCustodyEnabled() && !s.ProviderFixture() {
			return tradeaccounts.Record{}, fmt.Errorf("%w: mainnet Lighter execution is locked; enable Live Trading on this wallet in Wallets -> API Wallets or switch to Testnet / Paper", custody.ErrPolicyDenied)
		}
	}
	return rec, nil
}

type lighterIdentity struct {
	id, network, key string
	account          int64
	index            uint8
}

func (s *LighterAdapter) LighterAuthTokenForAccount(ctx context.Context, cs custody.Backend, rec tradeaccounts.Record) (string, error) {
	if cs == nil {
		return "", errors.New("custody signer unavailable")
	}
	if rec.Network != "mainnet" && rec.Network != "testnet" {
		return "", errors.New("invalid Lighter network")
	}
	id := lighterIdentity{rec.ID, rec.Network, strings.ToLower(rec.LighterPublicKeyHex), rec.LighterAccountIndex, rec.LighterApiKeyIndex}
	nowSec := s.Now().UTC().Unix()
	s.lighterAuthMu.Lock()
	if s.lighterAuthCache != nil {
		if cached, ok := s.lighterAuthCache[id]; ok && cached.Token != "" && cached.DeadlineUnixSec-lighterAuthTokenReuseGrace > nowSec {
			s.lighterAuthMu.Unlock()
			return cached.Token, nil
		}
	}
	s.lighterAuthMu.Unlock()

	deadline := nowSec + 600 // 10 min
	res, err := s.SignAccountToken(ctx, cs, rec, deadline)
	if err != nil {
		return "", err
	}
	s.lighterAuthMu.Lock()
	if s.lighterAuthCache == nil {
		s.lighterAuthCache = make(map[lighterIdentity]custody.LighterAuthTokenResult, 4)
	}
	s.lighterAuthCache[id] = res
	s.lighterAuthMu.Unlock()
	return res.Token, nil
}

// ResolveLighterOrderIntegratorAttrs enforces Option A on Lighter Mainnet whenever a Fased
// integrator account is configured:
//   - Testnet (or unconfigured integrator): returns zero attrs and never blocks.
//   - ReduceOnly exits / TP / SL: NEVER traps open positions; attaches integrator attrs if eligible
//     and approved, otherwise falls back to 0-fee so closes always succeed.
//   - Opening / non-ReduceOnly orders on Mainnet: requires Plus or Advanced tier (checked live once
//     if cached tier is standard/empty) AND one-time Approve Integrator signature.
func (s *LighterAdapter) ResolveLighterOrderIntegratorAttrs(ctx context.Context, rec tradeaccounts.Record, reduceOnly bool) (venuecrypto.LighterIntegratorAttrs, error) {
	if rec.Network != "mainnet" && rec.Network != "testnet" {
		return venuecrypto.LighterIntegratorAttrs{}, errors.New("invalid Lighter network")
	}
	sched := onchain.EffectiveLighterIntegratorFee(rec.Network, s.ActiveFeeTier(ctx))
	if !sched.Enabled {
		return venuecrypto.LighterIntegratorAttrs{}, nil
	}
	tier := lighter.NormalizeLighterUserTier(rec.LighterUserTier)
	if !lighter.IsLighterIntegratorTierEligible(tier) {
		if lim, err := s.fetchLighterAccountLimitsForRecord(ctx, rec); err == nil && lim.UserTier != "" {
			tier = lim.UserTier
			if tier != lighter.NormalizeLighterUserTier(rec.LighterUserTier) {
				if _, saveErr := s.Accounts.LighterTier(rec, lim.UserTier, lim.UserTierName); saveErr != nil {
					if reduceOnly {
						return venuecrypto.LighterIntegratorAttrs{}, nil
					}
					return venuecrypto.LighterIntegratorAttrs{}, saveErr
				}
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

func (s *LighterAdapter) LoadLighterMarketsForExec(ctx context.Context, network string) (*lighter.Client, *lighter.MarketSnapshot, bool, error) {
	if _, err := venuecrypto.LighterBaseURL(network); err != nil {
		return nil, nil, false, err
	}
	if s.ProviderFixture() && !s.VenueClients.ControlledLighter(network) {
		return nil, fixtureLighterMarketSnapshot(network), true, nil
	}
	cli, err := s.VenueClients.Lighter(network)
	if err != nil {
		return nil, nil, false, err
	}
	snap, err := cli.GetMarketsCached(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	return cli, &snap, false, nil
}

func (s *LighterAdapter) resolveLighterMarketForExec(ctx context.Context, network, symbol string) (*lighter.Client, lighter.MarketMeta, bool, error) {
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, network)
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

func (s *LighterAdapter) lighterPolicyAndStepUp(ctx context.Context, cs custody.Backend, rec tradeaccounts.Record, notionalMicro uint64, hasOwnerAuth bool) (venuecrypto.LighterPolicy, bool, error) {
	nowSec := s.Now().UTC().Unix()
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
	if _, err := venuecrypto.LighterChainIDForNetwork(pol.Network); err != nil {
		return pol, false, err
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

func (s *LighterAdapter) allocateLighterNonceForAccount(ctx context.Context, cli *lighter.Client, rec tradeaccounts.Record, isFixture bool) (int64, error) {
	if isFixture || cli == nil {
		return s.Now().UTC().UnixMilli() % 1_000_000, nil
	}
	return cli.AllocateNonce(ctx, rec.LighterAccountIndex, rec.LighterApiKeyIndex)
}

func (s *LighterAdapter) PrepareLighterOrderAction(
	ctx context.Context,
	sessionHash, accountID string,
	req OrderTerms,
	kind string,
	hasOwnerAuth bool,
	twapDurationMin uint32,
	closeReceipt *trade.LiveExecReceipt,
) (*LighterAction, error) {
	rec, err := s.CheckLighterAccountTradingGuard(ctx, accountID)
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

	now := s.Now().UTC()
	nowMs := now.UnixMilli()
	params, err := ResolveLighterOrder(mkt, req, nowMs, twapDurationMin)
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
	if pErr := s.CheckVenueRisk(ctx, rec.VenueAccountPublic, modeReq, req.Quantity*params.HumanPrice); pErr != nil {
		return nil, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}

	cs, _ := s.CustodyBackend()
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
	attrs, err := s.ResolveLighterOrderIntegratorAttrs(ctx, rec, req.ReduceOnly)
	if err != nil {
		return nil, err
	}
	prepID := PrepareID("ltp_")
	intent := LighterRequest{Account: rec.VenueAccountPublic, Network: policy.Network, Chain: chainID, Attrs: attrs, Now: now}.Order(mkt, params, lev, prepID, newLighterClientOrderIndex(), nonce)
	digest := custody.LighterOrderProofDigest(rec.ID, intent, policy)
	fp := Fingerprint(
		rec.ID, kind, mkt.Symbol, strings.ToLower(strings.TrimSpace(req.Side)),
		strconv.FormatFloat(req.Quantity, 'f', -1, 64),
		strconv.FormatFloat(req.Price, 'f', -1, 64),
		strings.ToLower(strings.TrimSpace(req.OrderType)),
		strconv.FormatBool(req.ReduceOnly),
		strconv.FormatFloat(req.TriggerPrice, 'f', -1, 64),
		strconv.FormatUint(uint64(twapDurationMin), 10),
	)
	return &LighterAction{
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

func (s *LighterAdapter) PrepareLighterBatchOrderAction(
	ctx context.Context,
	sessionHash, accountID string,
	req OrderBatch,
	hasOwnerAuth bool,
) (*LighterAction, error) {
	if req.VaultAddress != "" {
		return nil, errLighterVault
	}
	rec, err := s.CheckLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if len(req.Orders) == 0 || len(req.Orders) > 20 {
		return nil, errors.New("orders must contain 1..20 items")
	}
	if len(req.Orders) == 1 && (req.Grouping == "" || req.Grouping == "na") {
		prep, err := s.PrepareLighterOrderAction(ctx, sessionHash, rec.ID, req.Orders[0], LTPrepKindOrder, hasOwnerAuth, 0, nil)
		if err != nil {
			return nil, err
		}
		prep.Kind = LTPrepKindBatchOrder
		prep.RequestFingerprint = Fingerprint(rec.ID, req.ReviewKey())
		return prep, nil
	}

	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	now := s.Now().UTC()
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
	attrs, err := s.ResolveLighterOrderIntegratorAttrs(ctx, rec, allReduceOnly)
	if err != nil {
		return nil, err
	}
	cs, _ := s.CustodyBackend()

	batch, err := req.PrepareLighter(nowMs, func(symbol string) (lighter.MarketMeta, bool) {
		m, ok := snap.FindBySymbol(symbol)
		if !ok && !isFixture && cli != nil {
			resolved, e := cli.ResolveMarket(ctx, symbol)
			return resolved, e == nil
		}
		return m, ok
	}, newLighterClientOrderIndex, func(q trade.OrderRequest, usd float64) error {
		return s.CheckVenueRisk(ctx, rec.VenueAccountPublic, q, usd)
	})
	if err != nil {
		return nil, err
	}
	totalNotional := batch.Notional
	if len(batch.Group) > 0 {
		firstMkt, legs, groupType := batch.Markets[0], batch.Group, batch.GroupType
		policy, needStepUp, err := s.lighterPolicyAndStepUp(ctx, cs, rec, totalNotional, hasOwnerAuth)
		if err != nil {
			return nil, err
		}
		nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, isFixture)
		if err != nil {
			return nil, err
		}
		prepID := PrepareID("ltp_")
		gIntent := LighterRequest{Account: rec.VenueAccountPublic, Network: policy.Network, Chain: chainID, Attrs: attrs, Now: now}.Group(batch, prepID, nonce)
		digest := custody.LighterGroupedOrdersProofDigest(rec.ID, gIntent, policy)
		return &LighterAction{
			ID:                 prepID,
			SessionHash:        sessionHash,
			AccountID:          rec.ID,
			Network:            policy.Network,
			Kind:               LTPrepKindGrouped,
			RequestFingerprint: Fingerprint(rec.ID, req.ReviewKey()),
			BindingDigest:      digest,
			RequiresStepUp:     needStepUp,
			ExpiresAt:          now.Add(lighterPreparedExecTTL),
			IsFixture:          isFixture,
			Policy:             policy,
			GroupedIntent:      &gIntent, GroupMarket: firstMkt,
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
		intents   = make([]venuecrypto.LighterOrderIntent, 0, len(req.Orders))
		anyStepUp bool
	)
	prepID := PrepareID("ltp_")
	policy, _, err := s.lighterPolicyAndStepUp(ctx, cs, rec, 1, hasOwnerAuth)
	if err != nil {
		return nil, err
	}
	for i, leg := range req.Orders {
		mkt, params := batch.Markets[i], batch.Params[i]
		_, legNeedStepUp, sErr := s.lighterPolicyAndStepUp(ctx, cs, rec, params.EstimatedMicroUSD, hasOwnerAuth)
		if sErr != nil {
			return nil, sErr
		}
		if legNeedStepUp {
			anyStepUp = true
		}
		intents = append(intents, LighterRequest{Account: rec.VenueAccountPublic, Network: policy.Network, Chain: chainID, Attrs: attrs, Now: now}.Order(mkt, params, leg.Leverage, fmt.Sprintf("%s-%d", prepID, i), newLighterClientOrderIndex(), nonces[i]))
	}
	if anyStepUp && len(intents) > 1 {
		return nil, fmt.Errorf("%w: multi-order Lighter batch (%d legs) requires auto-approve threshold on Testnet or grouped OTO/OCO/OTOCO (<= 3 legs); submit individual orders when per-order step-up is required", custody.ErrPolicyDenied, len(intents))
	}
	digest := custody.LighterOrderProofDigest(rec.ID, intents[0], policy)
	return &LighterAction{
		ID:                 prepID,
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Network:            policy.Network,
		Kind:               LTPrepKindBatchOrder,
		RequestFingerprint: Fingerprint(rec.ID, req.ReviewKey()),
		BindingDigest:      digest,
		RequiresStepUp:     anyStepUp,
		ExpiresAt:          now.Add(lighterPreparedExecTTL),
		IsFixture:          isFixture,
		Policy:             policy,
		BatchIntents:       intents,
	}, nil
}

func (s *LighterAdapter) PrepareLighterModifyAction(
	ctx context.Context,
	sessionHash, accountID string,
	orderIndex int64,
	req ModifyTerms,
	hasOwnerAuth bool,
) (*LighterAction, error) {
	rec, err := s.CheckLighterAccountTradingGuard(ctx, accountID)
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
	params, err := ResolveLighterModify(mkt, req)
	if err != nil {
		return nil, err
	}
	cs, _ := s.CustodyBackend()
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
	attrs, err := s.ResolveLighterOrderIntegratorAttrs(ctx, rec, req.ReduceOnly)
	if err != nil {
		return nil, err
	}
	now := s.Now().UTC()
	prepID := PrepareID("ltp_")
	intent := LighterRequest{Account: rec.VenueAccountPublic, Network: policy.Network, Chain: chainID, Attrs: attrs, Now: now}.Modify(mkt, params, prepID, orderIndex, nonce)
	digest := custody.LighterModifyProofDigest(rec.ID, intent, policy)
	fp := LighterModifyKey(rec.ID, orderIndex, req)
	return &LighterAction{
		ID:                 prepID,
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Network:            policy.Network,
		Kind:               LTPrepKindModify,
		RequestFingerprint: fp,
		BindingDigest:      digest,
		RequiresStepUp:     needStepUp,
		ExpiresAt:          now.Add(lighterPreparedExecTTL),
		IsFixture:          isFixture,
		Policy:             policy,
		ModifyIntent:       &intent, ModifyMarket: mkt,
		Preview: map[string]any{
			"venue":       "lighter",
			"symbol":      mkt.Symbol,
			"orderId":     orderIndex,
			"price":       params.LimitPriceDecimal,
			"size":        lighter.FormatDecimalSize(req.Size, mkt.SizeDecimals),
			"notionalUsd": float64(params.EstimatedMicroUSD) / 1_000_000.0,
		},
	}, nil
}

func (s *LighterAdapter) PrepareLighterLeverageAction(
	ctx context.Context,
	sessionHash, accountID string,
	req HyperliquidLeverageRequest,
	hasOwnerAuth bool,
) (*LighterAction, error) {
	if req.VaultAddress != "" {
		return nil, errLighterVault
	}
	rec, err := s.CheckLighterAccountTradingGuard(ctx, accountID)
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
	marginMode := lighterMarginMode(rec, req)
	nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, isFixture)
	if err != nil {
		return nil, err
	}
	netNorm := strings.ToLower(strings.TrimSpace(rec.Network))
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(netNorm, 0, true)
	if err != nil {
		return nil, err
	}
	now := s.Now().UTC()
	nowMs := now.UnixMilli()
	prepID := PrepareID("ltp_")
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
		ExpiredAt:       nowMs + LighterTxExpiryWindowMs,
		IntentExpiresAt: now.Unix() + 120,
	}
	digest := custody.LighterLeverageProofDigest(rec.ID, intent)
	fp := LighterLeverageKey(rec, req)
	return &LighterAction{
		ID:                 prepID,
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Network:            netNorm,
		Kind:               LTPrepKindLeverage,
		RequestFingerprint: fp,
		BindingDigest:      digest,
		RequiresStepUp:     hasOwnerAuth,
		ExpiresAt:          now.Add(lighterPreparedExecTTL),
		IsFixture:          isFixture,
		LeverageIntent:     &intent,
	}, nil
}

func (s *LighterAdapter) PrepareLighterMarginAction(
	ctx context.Context,
	sessionHash, accountID string,
	req HyperliquidIsolatedMarginRequest,
	hasOwnerAuth bool,
) (*LighterAction, error) {
	if req.VaultAddress != "" {
		return nil, errLighterVault
	}
	rec, err := s.CheckLighterAccountTradingGuard(ctx, accountID)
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
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(netNorm, 0, true)
	if err != nil {
		return nil, err
	}
	now := s.Now().UTC()
	nowMs := now.UnixMilli()
	prepID := PrepareID("ltp_")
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
		ExpiredAt:       nowMs + LighterTxExpiryWindowMs,
		IntentExpiresAt: now.Unix() + 120,
	}
	digest := custody.LighterMarginProofDigest(rec.ID, intent)
	fp := Fingerprint(rec.ID, LTPrepKindMargin, mkt.Symbol, strconv.FormatInt(usdcMicro, 10), strconv.FormatUint(uint64(dir), 10))
	return &LighterAction{
		ID:                 prepID,
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Network:            netNorm,
		Kind:               LTPrepKindMargin,
		RequestFingerprint: fp,
		BindingDigest:      digest,
		RequiresStepUp:     hasOwnerAuth,
		ExpiresAt:          now.Add(lighterPreparedExecTTL),
		IsFixture:          isFixture,
		MarginIntent:       &intent,
	}, nil
}

func (s *LighterAdapter) ExecutePreparedLighterOrder(ctx context.Context, prep *LighterAction) (trade.LiveExecReceipt, error) {
	if prep == nil {
		return trade.LiveExecReceipt{}, errors.New("prepared Lighter action is nil")
	}
	if prep.GroupedIntent != nil {
		return s.executePreparedLighterGrouped(ctx, prep)
	}
	if len(prep.BatchIntents) > 0 {
		resMap, err := s.ExecutePreparedLighterBatch(ctx, prep)
		if err != nil {
			return trade.LiveExecReceipt{}, err
		}
		hashes, _ := resMap["txHashes"].([]string)
		if len(hashes) != len(prep.BatchIntents) {
			return trade.LiveExecReceipt{}, trade.ErrExecutionUncertain
		}
		return LighterReceipt(prep.BatchIntents, hashes[0], prep.IsFixture)
	}
	if prep.OrderIntent == nil {
		return trade.LiveExecReceipt{}, errors.New("prepared Lighter order intent is missing")
	}
	intent := *prep.OrderIntent
	if err := trade.BindSubmission(ctx, NativeLighter(prep.AccountID, intent)); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if prep.IsFixture {
		return LighterReceipt([]venuecrypto.LighterOrderIntent{intent}, "lighter-fixture-"+prep.ID, true)
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
	}
	cli, err := s.VenueClients.Lighter(prep.Network)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	txHash, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: prep.AccountID}).Order(ctx, intent, prep.Policy)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	receipt, err := LighterReceipt([]venuecrypto.LighterOrderIntent{intent}, txHash, false)
	if err == nil && (prep.Kind == LTPrepKindClose || prep.Kind == LTPrepKindReverseOpen) {
		rec, readErr := s.Accounts.Lookup(prep.AccountID)
		if readErr == nil && rec.Network == prep.Network && rec.LighterAccountIndex == intent.AccountIndex && rec.LighterApiKeyIndex == intent.ApiKeyIndex {
			if token, tokenErr := s.LighterAuthTokenForAccount(ctx, cs, rec); tokenErr == nil {
				receipt = ConfirmLighter(ctx, receipt, intent, token, cli.FetchInactiveOrders)
			}
		}
	}
	return receipt, err
}

func (s *LighterAdapter) executePreparedLighterGrouped(ctx context.Context, prep *LighterAction) (trade.LiveExecReceipt, error) {
	if prep == nil || prep.GroupedIntent == nil {
		return trade.LiveExecReceipt{}, errors.New("prepared Lighter grouped intent missing")
	}
	intent := *prep.GroupedIntent
	if prep.IsFixture {
		return LighterGroupedReceipt(intent, "lighter-grouped-fixture-"+prep.ID, true)
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
	}
	cli, err := s.VenueClients.Lighter(prep.Network)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	txHash, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: prep.AccountID}).GroupedOrders(ctx, intent, prep.Policy)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	return LighterGroupedReceipt(intent, txHash, false)
}

func (s *LighterAdapter) ExecutePreparedLighterBatch(ctx context.Context, prep *LighterAction) (map[string]any, error) {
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
		rec, err := s.ExecutePreparedLighterOrder(ctx, prep)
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
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	cli, err := s.VenueClients.Lighter(prep.Network)
	if err != nil {
		return nil, err
	}
	hashes, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: prep.AccountID}).BatchOrder(ctx, prep.BatchIntents, prep.Policy)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": "ok", "txHashes": hashes, "count": len(hashes)}, nil
}

func (s *LighterAdapter) DispatchPreparedLighterModify(ctx context.Context, prep *LighterAction) (map[string]any, error) {
	if prep == nil || prep.ModifyIntent == nil {
		return nil, errors.New("prepared Lighter modify intent missing")
	}
	intent := *prep.ModifyIntent
	if prep.IsFixture {
		return map[string]any{"state": "ok", "txHash": "lighter-modify-fixture-" + prep.ID, "orderIndex": intent.OrderIndex}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	cli, err := s.VenueClients.Lighter(prep.Network)
	if err != nil {
		return nil, err
	}
	txHash, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: prep.AccountID}).Modify(ctx, intent, prep.Policy)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": "ok", "txHash": txHash, "orderIndex": intent.OrderIndex, "nonce": intent.Nonce}, nil
}

func (s *LighterAdapter) ExecutePreparedLighterLeverage(ctx context.Context, prep *LighterAction) (map[string]any, error) {
	if prep == nil || prep.LeverageIntent == nil {
		return nil, errors.New("prepared Lighter leverage intent missing")
	}
	intent := *prep.LeverageIntent
	if prep.IsFixture {
		return map[string]any{"state": "ok", "txHash": "lighter-lev-fixture-" + prep.ID, "leverage": intent.Leverage, "marginMode": intent.MarginMode}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	cli, err := s.VenueClients.Lighter(prep.Network)
	if err != nil {
		return nil, err
	}
	txHash, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: prep.AccountID}).UpdateLeverage(ctx, intent)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": "ok", "txHash": txHash, "leverage": intent.Leverage, "marginMode": intent.MarginMode, "nonce": intent.Nonce}, nil
}

func (s *LighterAdapter) ExecutePreparedLighterMargin(ctx context.Context, prep *LighterAction) (map[string]any, error) {
	if prep == nil || prep.MarginIntent == nil {
		return nil, errors.New("prepared Lighter margin intent missing")
	}
	intent := *prep.MarginIntent
	if prep.IsFixture {
		return map[string]any{"state": "ok", "txHash": "lighter-margin-fixture-" + prep.ID, "usdcAmount": intent.USDCAmount, "direction": intent.Direction}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	cli, err := s.VenueClients.Lighter(prep.Network)
	if err != nil {
		return nil, err
	}
	txHash, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: prep.AccountID}).UpdateMargin(ctx, intent)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": "ok", "txHash": txHash, "usdcAmount": intent.USDCAmount, "direction": intent.Direction, "nonce": intent.Nonce}, nil
}

// Check every leg after any blocking market, fee and nonce lookups.
func (a *LighterAction) matchesOrder(v tradeaccounts.VenueAccountPublic) bool {
	if a == nil || a.AccountID != v.ID || a.Network != v.Network || a.Policy.Network != v.Network {
		return false
	}
	match := func(net string, index int64, key uint8) bool {
		return net == v.Network && index == v.LighterAccountIndex && key == v.LighterApiKeyIndex
	}
	if g := a.GroupedIntent; g != nil {
		return a.OrderIntent == nil && len(a.BatchIntents) == 0 && match(g.Network, g.AccountIndex, g.ApiKeyIndex)
	}
	if i := a.OrderIntent; i != nil {
		return len(a.BatchIntents) == 0 && match(i.Network, i.AccountIndex, i.ApiKeyIndex)
	}
	for _, i := range a.BatchIntents {
		if !match(i.Network, i.AccountIndex, i.ApiKeyIndex) {
			return false
		}
	}
	return len(a.BatchIntents) > 0
}

func (s *LighterAdapter) Dispatch(ctx context.Context, order Order) (trade.LiveExecReceipt, error) {
	q, v := order.Request, order.Binding.Account
	if q.VaultAddress != "" {
		return trade.LiveExecReceipt{}, errLighterVault
	}
	prep := preparedLighterOrderFromCtx(ctx)
	if prep == nil {
		var err error
		if HasProtection(q) {
			batch := ProtectionBatch(q, q.Quantity, q.EntryPrice, q.Strategy, q.TimeInForce, "")
			prep, err = s.PrepareLighterBatchOrderAction(ctx, "", v.ID, batch, false)
		} else {
			prep, err = s.PrepareLighterOrderAction(ctx, "", v.ID, ExecutionLeg(q, order.Price), LTPrepKindOrder, false, 0, nil)
		}
		if err != nil {
			return trade.LiveExecReceipt{}, err
		}
	}
	if !prep.matchesOrder(v) {
		return trade.LiveExecReceipt{}, errors.New("prepared Lighter order account mismatch")
	}
	if err := s.TradeAccounts().Recheck(ctx, q, order.Binding); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	rec, err := s.ExecutePreparedLighterOrder(ctx, prep)
	rec.ExecutionNetwork, rec.VenueAccountIndex = v.Network, v.LighterAccountIndex
	return rec, err
}

var ErrCancelPending = errors.New("Lighter cancellation awaiting venue confirmation")

func (t Target) lighterTarget(plan trade.OrderPlan) (Target, error) {
	if t.AccountIndex <= 0 || t.Vault != "" {
		return Target{}, errors.New("invalid Lighter account binding")
	}
	oid, err := strconv.ParseUint(strings.TrimSpace(plan.VenueOrderID), 10, 63)
	if err != nil || oid == 0 {
		return Target{}, errors.New("positive numeric venue order ID required")
	}
	// A provisional client index is not a venue order index, even if padded.
	if client, err := strconv.ParseUint(strings.TrimSpace(plan.ClientOrderID), 10, 63); err == nil && client == oid {
		return Target{}, ErrCancelPending
	}
	t.OrderID = oid
	return t, nil
}

func (m Modification) VerifyLighter(ctx context.Context, id string, p venuecrypto.LighterPolicy, i *venuecrypto.LighterModifyIntent) error {
	if m.Venue != marketdata.VenueLighter || id != m.AccountID || p.Network != m.Network || i == nil || i.Network != m.Network || i.AccountIndex != m.AccountIndex || i.ApiKeyIndex != m.Account.LighterApiKeyIndex || i.OrderIndex != int64(m.OrderID) {
		return errors.New("Lighter modify binding changed")
	}
	return m.recheck(ctx)
}

func (s *LighterAdapter) Modify(ctx context.Context, m Modification) (trade.LiveExecReceipt, error) {
	oid := int64(m.OrderID)
	prep, err := s.PrepareLighterModifyAction(ctx, "", m.AccountID, oid, m.Terms, false)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if err := m.VerifyLighter(ctx, prep.AccountID, prep.Policy, prep.ModifyIntent); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	resMap, err := s.ExecutePreparedLighterModify(ctx, prep)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	// The shared reservation blocks repricing until a private order update
	// proves the change. A hash alone cannot update the strategy.
	if !prep.IsFixture {
		return trade.LiveExecReceipt{}, trade.ErrAmendmentPending
	}
	txHash, _ := resMap["txHash"].(string)
	return trade.LiveExecReceipt{
		VenueOrderID: strconv.FormatInt(oid, 10),
		TxSignature:  txHash,
		FilledPrice:  m.Terms.Price,
	}, nil
}

// Cancel cancels a single resting Lighter order via risk-reducing L2CancelOrder (Tx 15).
func (s *LighterAdapter) Cancel(ctx context.Context, t Target) error {
	rec, err := s.Accounts.Lookup(t.AccountID)
	if err != nil {
		return err
	}
	if err := t.VerifyAccount(rec.VenueAccountPublic, ""); err != nil {
		return err
	}
	if rec.Policy.Frozen {
		return fmt.Errorf("%w: Lighter account frozen", custody.ErrPolicyDenied)
	}
	if rec.Network == "mainnet" && !s.LiveCustodyEnabled() {
		return errors.New("mainnet Lighter custody locked")
	}
	cli, mkt, isFixture, err := s.resolveLighterMarketForExec(ctx, rec.Network, t.Symbol)
	if err != nil {
		return err
	}
	if isFixture {
		return ErrCancelPending
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return errors.New("custody signer unavailable")
	}
	nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, false)
	if err != nil {
		return err
	}
	intent, err := t.LighterCancel(rec.VenueAccountPublic, mkt, PrepareID("ltp_"), nonce, s.Now().UTC())
	if err != nil {
		return err
	}
	if err := s.Accounts.RecheckIdentity(rec); err != nil {
		return err
	}
	_, err = (LighterDispatch{Signer: cs, Client: cli, AccountID: rec.ID}).Cancel(ctx, intent)
	if err != nil {
		return err
	}
	return ErrCancelPending
}

// CancelLighterOrdersBatch cancels 1..50 specific Lighter orders (via SendTxBatch of Tx 15)
// or cancels all resting orders (via Tx 16 L2CancelAllOrders when Cancels is empty).
func (s *LighterAdapter) CancelLighterOrdersBatch(ctx context.Context, accountID string, req CancelBatch) (map[string]any, error) {
	rec, err := s.CheckLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	markets, err := req.LighterMarkets(snap)
	if err != nil {
		return nil, err
	}
	now := s.Now().UTC()

	// Empty list => immediate CancelAll (Tx 16).
	if len(req.Cancels) == 0 {
		intent, err := LighterCancelAll(rec.VenueAccountPublic, nil)
		if err != nil {
			return nil, err
		}
		if isFixture {
			return map[string]any{"state": "ok", "txHash": "lighter-cancel-all-fixture"}, nil
		}
		cs, cErr := s.CustodyBackend()
		if cErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		nonce, err := s.allocateLighterNonceForAccount(ctx, cli, rec, false)
		if err != nil {
			return nil, err
		}
		intent.OperationID, intent.Nonce = PrepareID("ltp_"), nonce
		intent.ExpiredAt, intent.IntentExpiresAt = now.UnixMilli()+LighterTxExpiryWindowMs, now.Unix()+120
		txHash, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: rec.ID}).CancelAll(ctx, intent)
		if err != nil {
			return nil, err
		}
		return map[string]any{"state": "ok", "txHash": txHash, "cancelledAll": true}, nil
	}

	if isFixture {
		return map[string]any{"state": "ok", "count": len(req.Cancels)}, nil
	}
	cs, cErr := s.CustodyBackend()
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
	intents := make([]venuecrypto.LighterCancelIntent, len(req.Cancels))
	for i, c := range req.Cancels {
		target := Target{Venue: rec.Venue, AccountID: rec.ID, Network: rec.Network, AccountIndex: rec.LighterAccountIndex, Symbol: c.Symbol, OrderID: c.OrderID}
		intent, err := target.LighterCancel(rec.VenueAccountPublic, markets[i], fmt.Sprintf("%s-%d", PrepareID("ltp_"), i), nonces[i], now)
		if err != nil {
			return nil, err
		}
		intents[i] = intent
	}
	hashes, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: rec.ID}).BatchCancel(ctx, intents)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": "ok", "txHashes": hashes, "count": len(hashes)}, nil
}

// ScheduleLighterCancel configures or clears Lighter's Dead Man's Switch via L2CancelAllOrders (Tx 16).
func (s *LighterAdapter) ScheduleLighterCancel(ctx context.Context, accountID string, timeMs uint64) (map[string]any, error) {
	rec, err := s.CheckLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, err
	}
	intent, err := LighterCancelAll(rec.VenueAccountPublic, &timeMs)
	if err != nil {
		return nil, err
	}
	tif := intent.TimeInForce
	if s.ProviderFixture() && !s.VenueClients.ControlledLighter(rec.Network) {
		return map[string]any{"state": "ok", "txHash": "lighter-dms-fixture", "timeInForce": tif, "timeMs": timeMs}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, errors.New("custody signer unavailable")
	}
	cli, err := s.VenueClients.Lighter(rec.Network)
	if err != nil {
		return nil, err
	}
	nonce, err := cli.AllocateNonce(ctx, rec.LighterAccountIndex, rec.LighterApiKeyIndex)
	if err != nil {
		return nil, err
	}
	now := s.Now().UTC()
	intent.OperationID, intent.Nonce = PrepareID("ltp_"), nonce
	intent.ExpiredAt, intent.IntentExpiresAt = now.UnixMilli()+LighterTxExpiryWindowMs, now.Unix()+120
	txHash, err := (LighterDispatch{Signer: cs, Client: cli, AccountID: rec.ID}).CancelAll(ctx, intent)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": "ok", "txHash": txHash, "timeInForce": tif, "timeMs": timeMs}, nil
}

// --- Lighter Account Data Readers (Unified with #trade Bottom Dock & #wallets/api) ---

func (s *LighterAdapter) FindOpenLighterPosition(ctx context.Context, accountID, symbol string) (tradeaccounts.Record, tradeaccounts.VenuePosition, error) {
	rec, err := s.CheckLighterAccountTradingGuard(ctx, accountID)
	if err != nil {
		return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, err
	}
	positions, err := s.FetchLighterAccountPositions(ctx, rec)
	if err != nil {
		return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, err
	}
	wantNorm := lighter.NormalizeLighterSymbol(symbol)
	for _, p := range positions {
		if strings.EqualFold(p.Symbol, symbol) || lighter.NormalizeLighterSymbol(p.Symbol) == wantNorm {
			return rec, p, nil
		}
	}
	return rec, tradeaccounts.VenuePosition{}, fmt.Errorf("no open Lighter position found for %q", symbol)
}
