package tradeexec

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	hlPreparedTTL = 120 * time.Second
)

const (
	HLPrepKindOrder          string = "order"
	HLPrepKindBatchOrder     string = "batch_order"
	HLPrepKindModify         string = "modify"
	HLPrepKindBatchModify    string = "batch_modify"
	HLPrepKindLeverage       string = "leverage"
	HLPrepKindIsolatedMargin string = "isolated_margin"
	HLPrepKindTwapOrder      string = "twap"
	HLPrepKindClose          string = "close"
	HLPrepKindReverseOpen    string = "reverse_open"
)

type preparedHLContextKey struct{}

func WithPreparedHLOrder(ctx context.Context, prep *HyperliquidAction) context.Context {
	return context.WithValue(ctx, preparedHLContextKey{}, prep)
}

func preparedHLOrderFromCtx(ctx context.Context) (*HyperliquidAction, bool) {
	if ctx == nil {
		return nil, false
	}
	v, ok := ctx.Value(preparedHLContextKey{}).(*HyperliquidAction)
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

func HLOrderRequestFingerprint(accountID string, kind string, oid uint64, req OrderTerms) string {
	normSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(req.Symbol), "-PERP"), "-perp")
	strat := strings.ToLower(nonEmpty(strings.TrimSpace(req.OrderType), strings.TrimSpace(req.Strategy)))
	return Fingerprint(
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
		strings.TrimSpace(req.ClientOrderID),
		strings.ToLower(strings.TrimSpace(req.VaultAddress)),
	)
}

func HLLeverageRequestFingerprint(accountID string, req HyperliquidLeverageRequest, defaultMarginMode string) string {
	normSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(req.Symbol), "-PERP"), "-perp")
	mm := nonEmpty(strings.ToLower(strings.TrimSpace(req.MarginMode)), nonEmpty(strings.ToLower(strings.TrimSpace(defaultMarginMode)), "isolated"))
	return Fingerprint(accountID, "lev", strings.ToUpper(normSym), strconv.FormatUint(uint64(req.Leverage), 10), mm, strings.ToLower(strings.TrimSpace(req.VaultAddress)))
}

func FixtureHyperliquidMarketSnapshot(network string) hyperliquid.MarketSnapshot {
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

func (s *HyperliquidAdapter) loadHyperliquidMarketsForExec(ctx context.Context, network string) (*hyperliquid.Client, hyperliquid.MarketSnapshot, bool, error) {
	isFixtureNoClient := s.ProviderFixture() && s.Stage4HyperliquidClient(network) == nil
	if isFixtureNoClient {
		return nil, FixtureHyperliquidMarketSnapshot(network), true, nil
	}
	client, err := s.ResolveHyperliquidExecClient(network)
	if err != nil {
		return nil, hyperliquid.MarketSnapshot{}, false, err
	}
	snap, mErr := client.FetchAllMarkets(ctx)
	if mErr != nil {
		return nil, hyperliquid.MarketSnapshot{}, false, mErr
	}
	return client, snap, false, nil
}

// WarmHyperliquidMarketsCache pre-populates the RAM market catalog cache on startup
// for any Hyperliquid networks that have a configured venue account.
func (s *HyperliquidAdapter) WarmHyperliquidMarketsCache(ctx context.Context) {
	if s == nil || s.ProviderFixture() {
		return
	}
	accounts, err := s.Accounts.List()
	if err != nil || len(accounts) == 0 {
		return
	}
	networks := make(map[string]struct{}, 2)
	for _, acct := range accounts {
		if acct.AccountType != "hyperliquid_api" {
			continue
		}
		netName := strings.ToLower(strings.TrimSpace(acct.Network))
		if netName != "testnet" && netName != "mainnet" {
			continue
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
		if infoCli, err := s.HyperliquidInfoClient(netName); err == nil && infoCli != nil {
			_, _ = infoCli.FetchAllMarkets(warmCtx)
		}
		if execCli, err := s.ResolveHyperliquidExecClient(netName); err == nil && execCli != nil {
			_, _ = execCli.FetchAllMarkets(warmCtx)
		}
		cancel()
	}
}

func (s *HyperliquidAdapter) hlPolicyForVenueRecord(ctx context.Context, cs custody.Backend, rec tradeaccounts.Record, canonAsset string, now int64) (venuecrypto.HyperliquidPolicy, uint64, error) {
	maxLev := rec.Policy.MaxLeverage
	if maxLev == 0 {
		maxLev = 5
	}
	maxNotional := uint64(venuecrypto.HyperliquidMaxHardNotionalMicroUSD)
	if rec.Policy.MaxOrderUSD > 0 {
		maxNotional = uint64(rec.Policy.MaxOrderUSD * 1_000_000)
	}
	orderNonce := uint64(s.Now().UnixMilli())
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

func (s *HyperliquidAdapter) requiresHyperliquidOrderStepUp(ctx context.Context, cs custody.Backend, rec tradeaccounts.Record, intent venuecrypto.HyperliquidOrderIntent, hasOwnerAuth bool) bool {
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

func (s *HyperliquidAdapter) CheckHyperliquidAccountTradingGuard(ctx context.Context, id string) (tradeaccounts.Record, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return tradeaccounts.Record{}, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return tradeaccounts.Record{}, fmt.Errorf("action unsupported for venue %q", rec.Venue)
	}
	if rec.Policy.Frozen {
		return tradeaccounts.Record{}, fmt.Errorf("%w: venue account %q is frozen", custody.ErrPolicyDenied, rec.Name)
	}
	if err := rec.CheckLiveEnabled(); err != nil {
		return tradeaccounts.Record{}, err
	}
	if s.IsGlobalKillActive(ctx) || s.IsCustodyGlobalFrozen(ctx) {
		return tradeaccounts.Record{}, ErrGlobalKillSwitchActive
	}
	if ts := s.LoadedOrExistingTradeService(); ts != nil {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil && snap.KillSwitchActive {
			return tradeaccounts.Record{}, ErrGlobalKillSwitchActive
		}
	}
	return rec, nil
}

func (s *HyperliquidAdapter) resolveHLStepUpTargetCustody(ctx context.Context, rec tradeaccounts.Record, hasOwnerAuth bool) (custody.Backend, bool, error) {
	vRec, cs, ok := s.ResolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID)
	if ok && vRec != nil && cs != nil {
		return cs, false, nil
	}
	if s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil {
		return nil, true, nil
	}
	return nil, false, errors.New("live Hyperliquid execution requires a Custody V2 venue:<id> account")
}

func (s *HyperliquidAdapter) PrepareHLLeverageAction(ctx context.Context, sessionHash, accountID string, req HyperliquidLeverageRequest, hasOwnerAuth bool) (*HyperliquidAction, string, error) {
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, accountID)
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
	mkt, ok := snap.LookupMarket(req.Symbol)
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
	nowSec := s.Now().UTC().Unix()
	policy, nonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, mkt.Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(req.VaultAddress) != "" {
		vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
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
	fp := HLLeverageRequestFingerprint(accountID, req, rec.Policy.MarginMode)
	prep := &HyperliquidAction{
		ID:                 PrepareID("hlp_"),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               HLPrepKindLeverage,
		RequestFingerprint: fp,
		BindingDigest:      custody.HyperliquidLeverageProofDigest(rec.ID, intent, policy),
		RequiresStepUp:     hasOwnerAuth,
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.Now().Add(hlPreparedTTL),
		LeverageIntent:     intent,
		Policy:             policy,
	}
	return prep, fp, nil
}

func (s *HyperliquidAdapter) ExecutePreparedHLLeverage(ctx context.Context, prep *HyperliquidAction) (hyperliquid.ExchangeSubmissionResult, error) {
	if prep.IsFixture {
		return hyperliquid.ExchangeSubmissionResult{State: "ok", Message: fmt.Sprintf("Updated %s leverage to %dx", prep.LeverageIntent.Asset, prep.LeverageIntent.Leverage)}, nil
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("custody signer unavailable")
	}
	client, err := s.ResolveHyperliquidExecClient(prep.LeverageIntent.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	res, subErr := DispatchHyperliquid(ctx, prep.AccountID, prep.LeverageIntent, prep.Policy, cs.SignHyperliquidUpdateLeverage, client.SubmitSignedUpdateLeverage, nil)
	if subErr == nil {
		s.RecordHyperliquidLeverageSynced(prep.AccountID, prep.Policy.VaultAddress, prep.LeverageIntent.Asset, prep.LeverageIntent.Leverage, prep.LeverageIntent.IsCross)
	}
	return res, subErr
}

// Reviewed and autonomous orders use the same fee and execution profile.
// Only isolated fixtures can preview a locked profile with test data.
func (s *HyperliquidAdapter) previewHLOrder(ctx context.Context, snap hyperliquid.MarketSnapshot, policy venuecrypto.HyperliquidPolicy, draft hyperliquid.OrderDraft, nonce uint64, now int64, fixture bool) (hyperliquid.OrderPreview, error) {
	network := policy.Network
	if snap.Network != network || nonce == 0 {
		return hyperliquid.OrderPreview{}, errors.New("invalid Hyperliquid market scope or nonce")
	}
	if !draft.SkipBuilderFee {
		if fee := onchain.EffectiveHyperliquidBuilderFee(network, s.ActiveFeeTier(ctx)); fee.Enabled {
			draft.BuilderAddress, draft.BuilderFeeTenthsBps = fee.BuilderAddress, fee.FeeTenthsBps
		}
	}
	capped, limit := s.Stage4MainnetCapped()
	capped = capped && network == "mainnet"
	if !capped {
		limit = 0
	}
	var preview hyperliquid.OrderPreview
	var err error
	if network == "mainnet" && !capped && !fixture && s.LiveCustodyEnabled() {
		preview, _, err = hyperliquid.PreviewOrderForCustodyV2(snap, policy, draft, nonce-1, nonce, now)
	} else {
		if fixture && s.ProviderFixture() && network == "mainnet" && !capped && !venuecrypto.HyperliquidActivationEnabled {
			snap.Network, policy.Network = "testnet", "testnet"
		}
		preview, _, err = hyperliquid.PreviewOrderForProfile(snap, policy, draft, nonce-1, nonce, now, capped, limit)
	}
	preview.Intent.Network = network
	return preview, err
}

func (s *HyperliquidAdapter) PrepareHLOrderAction(ctx context.Context, sessionHash, accountID string, req OrderTerms, kind string, oid uint64, hasOwnerAuth bool, closeRec *trade.LiveExecReceipt) (*HyperliquidAction, string, error) {
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, "", err
	}
	mkt, ok := snap.LookupMarket(req.Symbol)
	if !ok {
		return nil, "", fmt.Errorf("unknown Hyperliquid market %q", req.Symbol)
	}
	prepared, err := PrepareHyperliquid(mkt, req, kind == HLPrepKindModify)
	if err != nil {
		return nil, "", err
	}
	draft, px, isSpot := prepared.Draft, prepared.Price, prepared.Spot
	lev := draft.Leverage
	modeReq := trade.OrderRequest{
		Venue:      "hyperliquid",
		Symbol:     mkt.Symbol,
		Side:       strings.ToLower(strings.TrimSpace(req.Side)),
		Quantity:   req.Quantity,
		Leverage:   lev,
		ReduceOnly: draft.ReduceOnly,
		Mode:       trade.ModeManual,
	}
	check := s.CheckVenueRisk
	if kind == HLPrepKindModify {
		check = ValidateChangeTerms
	}
	if pErr := check(ctx, rec.VenueAccountPublic, modeReq, req.Quantity*px); pErr != nil {
		return nil, "", fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}

	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.Now().UTC().Unix()
	policy, baseNonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, mkt.Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(req.VaultAddress) != "" {
		vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
		if vErr != nil {
			return nil, "", vErr
		}
		policy.VaultAddress = vaultAddr
	}
	levNonce := uint64(0)
	nonce := baseNonce
	if !isSpot && kind != HLPrepKindModify && s.NeedsHyperliquidLeverageSync(rec.ID, policy.VaultAddress, mkt.Symbol, lev, req.MarginMode) {
		levNonce = baseNonce
		nonce = baseNonce + 1
	}
	cloidStr := strings.TrimSpace(req.ClientOrderID)
	if cloidStr == "" && kind != HLPrepKindModify {
		var cl [16]byte
		if _, rErr := rand.Read(cl[:]); rErr != nil {
			return nil, "", rErr
		}
		cloidStr = "0x" + hex.EncodeToString(cl[:])
	}
	draft.ClientOrderID = cloidStr
	preview, err := s.previewHLOrder(ctx, snap, policy, draft, nonce, nowSec, isFixture || fixtureFallback)
	if err != nil {
		return nil, "", err
	}

	needStepUp := s.requiresHyperliquidOrderStepUp(ctx, cs, rec, preview.Intent, hasOwnerAuth)
	fp := HLOrderRequestFingerprint(accountID, kind, oid, req)

	prep := &HyperliquidAction{
		ID:                 PrepareID("hlp_"),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               kind,
		RequestFingerprint: fp,
		RequiresStepUp:     needStepUp,
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.Now().Add(hlPreparedTTL),
		Policy:             policy,
		Preview:            &preview,
		CloseReceipt:       closeRec,
		FallbackPrice:      px,
		ReserveLevNonce:    levNonce,
		TargetMarginMode:   req.MarginMode,
	}
	if kind == HLPrepKindModify {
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

func (s *HyperliquidAdapter) ExecutePreparedHLOrder(ctx context.Context, prep *HyperliquidAction) (trade.LiveExecReceipt, error) {
	if err := trade.BindSubmission(ctx, NativeHyperliquid(prep.AccountID, prep.Policy.VaultAddress, prep.OrderIntent)); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if prep.IsFixture {
		px := prep.FallbackPrice
		if px <= 0 && prep.OrderIntent.LimitPrice != "" {
			px, _ = strconv.ParseFloat(prep.OrderIntent.LimitPrice, 64)
		}
		prefix := "hl-fix-"
		if prep.Kind == HLPrepKindClose {
			prefix = "hl-close-"
		} else if prep.Kind == HLPrepKindReverseOpen {
			prefix = "hl-reverse-"
		}
		return trade.LiveExecReceipt{
			VenueOrderID: fmt.Sprintf("%s%d", prefix, s.Now().UnixMilli()),
			FilledPrice:  px,
			Immediate:    prep.OrderIntent.TimeInForce == "Ioc",
		}, nil
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
	}
	client, err := s.ResolveHyperliquidExecClient(prep.Policy.Network)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	var levSync *custody.HyperliquidLeverageSync
	if prep.ReserveLevNonce > 0 {
		i := prep.OrderIntent
		levSync = SyncLeverage(prep.Policy.Network, i.Asset, i.AssetIndex, i.Leverage, prep.TargetMarginMode, prep.ReserveLevNonce, s.Now().Unix())
	}
	res, subErr := DispatchHyperliquid(ctx, prep.AccountID, prep.OrderIntent, prep.Policy, cs.SignHyperliquidOrder, client.SubmitSignedOrder, &LeverageSync{Request: levSync, Client: client, Synced: s.RecordHyperliquidLeverageSynced})
	if subErr != nil {
		return trade.LiveExecReceipt{}, subErr
	}
	receipt, receiptErr := HyperliquidReceipt(res, prep.OrderIntent.Size, prep.FallbackPrice, client)
	if receiptErr != nil {
		s.RecordTradeNotification(ctx, trade.TradeNotification{
			Severity: "warn",
			Tone:     "error",
			Category: "reject",
			EventKey: "rejections",
			Sound:    "error",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   prep.OrderIntent.Asset,
			Title:    fmt.Sprintf("Order rejected: %s", prep.OrderIntent.Asset),
			Body:     fmt.Sprintf("Rejected (%s): %s", res.State, res.Message),
		})
		return trade.LiveExecReceipt{}, receiptErr
	}
	filledPx := receipt.FilledPrice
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
	s.RecordTradeNotification(ctx, trade.TradeNotification{
		Severity:  "info",
		Tone:      "success",
		Category:  "fill",
		EventKey:  "fills",
		Sound:     "fill",
		Venue:     marketdata.VenueHyperliquid,
		Symbol:    prep.OrderIntent.Asset,
		Title:     fmt.Sprintf("%s %s: %s", sideWord, statusWord, prep.OrderIntent.Asset),
		Body:      fmt.Sprintf("%s @ %.4f", prep.OrderIntent.Size, filledPx),
		DedupeKey: dedupeKey,
	})
	return receipt, nil
}

func (s *HyperliquidAdapter) DispatchPreparedHLModify(ctx context.Context, prep *HyperliquidAction) (hyperliquid.ExchangeSubmissionResult, error) {
	if prep.IsFixture {
		return hyperliquid.ExchangeSubmissionResult{
			State:   "ok",
			OrderID: prep.ModifyIntent.OrderID,
			Message: "Order modified",
		}, nil
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("custody signer unavailable")
	}
	client, err := s.ResolveHyperliquidExecClient(prep.Policy.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	res, subErr := DispatchHyperliquid(ctx, prep.AccountID, prep.ModifyIntent, prep.Policy, cs.SignHyperliquidModify, client.SubmitSignedModify, nil)
	if subErr == nil {
		s.RecordTradeNotification(ctx, trade.TradeNotification{
			Severity:  "info",
			Tone:      "info",
			Category:  "order",
			EventKey:  "fills",
			Sound:     "fill",
			Venue:     marketdata.VenueHyperliquid,
			Symbol:    prep.ModifyIntent.Order.Asset,
			Title:     fmt.Sprintf("Order modified: %s", prep.ModifyIntent.Order.Asset),
			Body:      fmt.Sprintf("%s @ %s", prep.ModifyIntent.Order.Size, prep.ModifyIntent.Order.LimitPrice),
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

func (s *HyperliquidAdapter) CloseDraft(ctx context.Context, a PositionCloseDraft) (trade.LiveExecReceipt, error) {
	return s.CloseHyperliquidPosition(ctx, a.AccountID, HyperliquidPositionActionRequest{Symbol: a.Symbol, Quantity: a.Quantity, SlippageBps: a.SlippageBps})
}

func (s *HyperliquidAdapter) ModifyDraft(ctx context.Context, a TradeModifyDraft, oid uint64) (hyperliquid.ExchangeSubmissionResult, error) {
	terms := ModifyTerms{Symbol: a.Symbol, Side: a.Side, Size: a.Size, Price: a.Price, ReduceOnly: a.ReduceOnly, TimeInForce: a.TimeInForce, Leverage: a.Leverage, TriggerPrice: a.TriggerPrice, TriggerIsMarket: a.TriggerIsMarket, TPSL: a.TPSL}
	prep, _, err := s.PrepareHLOrderAction(ctx, "", a.AccountID, terms.HyperliquidTerms(), HLPrepKindModify, oid, true, nil)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	return s.ExecutePreparedHLModify(ctx, prep)
}
func (s *HyperliquidAdapter) LeverageDraft(ctx context.Context, a HLLeverageDraft) (hyperliquid.ExchangeSubmissionResult, error) {
	prep, _, err := s.PrepareHLLeverageAction(ctx, "", a.AccountID, HyperliquidLeverageRequest{Symbol: a.Symbol, Leverage: a.Leverage, MarginMode: a.MarginMode}, true)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	return s.ExecutePreparedHLLeverage(ctx, prep)
}
