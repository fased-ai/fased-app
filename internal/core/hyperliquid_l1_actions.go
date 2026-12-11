package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func hlLeverageSyncKey(accountID, vaultAddr, asset string) string {
	return strings.TrimSpace(accountID) + "|" + strings.ToLower(strings.TrimSpace(vaultAddr)) + "|" + strings.ToUpper(strings.TrimSpace(asset))
}

func (s *Store) recordHyperliquidLeverageSynced(accountID, vaultAddr, asset string, leverage uint32, isCross bool) {
	if s == nil || leverage == 0 || strings.TrimSpace(asset) == "" {
		return
	}
	k := hlLeverageSyncKey(accountID, vaultAddr, asset)
	s.hlLevSyncMu.Lock()
	if s.hlLevSynced == nil {
		s.hlLevSynced = make(map[string]hlLevSyncState)
	}
	s.hlLevSynced[k] = hlLevSyncState{Leverage: leverage, IsCross: isCross}
	s.hlLevSyncMu.Unlock()
}

func (s *Store) needsHyperliquidLeverageSync(accountID, vaultAddr, asset string, leverage uint32, marginMode string) bool {
	if s == nil || leverage == 0 || strings.TrimSpace(asset) == "" {
		return false
	}
	isCross := strings.EqualFold(strings.TrimSpace(marginMode), "cross")
	k := hlLeverageSyncKey(accountID, vaultAddr, asset)
	s.hlLevSyncMu.Lock()
	cur, ok := s.hlLevSynced[k]
	s.hlLevSyncMu.Unlock()
	if !ok {
		return true
	}
	return cur.Leverage != leverage || cur.IsCross != isCross
}

func (s *Store) ensureHyperliquidLeverageSynced(ctx context.Context, client *hyperliquid.Client, cs custody.Backend, rec venueAccountRecord, mkt hyperliquid.MarketMeta, lev uint32, marginMode, vaultAddr string, isFixture bool, overrideNonce uint64) error {
	if lev == 0 || mkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(mkt.AssetIndex) || mkt.AssetIndex > venuecrypto.HyperliquidMaxAssetIndex {
		return nil
	}
	isCross := strings.EqualFold(strings.TrimSpace(marginMode), "cross")
	if mkt.OnlyIsolated {
		isCross = false
	}
	if !s.needsHyperliquidLeverageSync(rec.ID, vaultAddr, mkt.Symbol, lev, marginMode) {
		return nil
	}
	if isFixture || cs == nil || client == nil {
		s.recordHyperliquidLeverageSynced(rec.ID, vaultAddr, mkt.Symbol, lev, isCross)
		return nil
	}
	nowSec := s.now().UTC().Unix()
	// When overrideNonce == 0, leave Nonce at 0 so the custody signer mints
	// max(nowMs, lastNonce+1) atomically without an extra ListHyperliquidAgentKeys IPC hop.
	nonce := overrideNonce
	maxLev := rec.Policy.MaxLeverage
	if maxLev == 0 {
		maxLev = venuecrypto.HyperliquidMaxHardLeverage
	}
	if mkt.MaxLeverage > 0 && mkt.MaxLeverage < maxLev {
		maxLev = mkt.MaxLeverage
	}
	if maxLev > venuecrypto.HyperliquidMaxHardLeverage {
		maxLev = venuecrypto.HyperliquidMaxHardLeverage
	}
	if lev > maxLev {
		return fmt.Errorf("%w: requested leverage %dx exceeds cap %dx", custody.ErrPolicyDenied, lev, maxLev)
	}
	policy := venuecrypto.HyperliquidPolicy{
		Version:       1,
		Network:       rec.Network,
		VaultAddress:  vaultAddr,
		AllowedAssets: []string{mkt.Symbol},
		MaxLeverage:   maxLev,
		ExpiresAt:     nowSec + 120,
	}
	intent := venuecrypto.HyperliquidUpdateLeverageIntent{
		Network:    rec.Network,
		Asset:      mkt.Symbol,
		AssetIndex: mkt.AssetIndex,
		Leverage:   lev,
		IsCross:    isCross,
		Nonce:      nonce,
		ExpiresAt:  nowSec + 60,
	}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, err := cs.SignHyperliquidUpdateLeverage(signCtx, rec.ID, intent, policy)
	cancelSign()
	if err != nil {
		return err
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	_, err = client.SubmitSignedUpdateLeverage(subCtx, intent, &signed, policy.VaultAddress)
	cancelSub()
	if err != nil {
		return err
	}
	s.recordHyperliquidLeverageSynced(rec.ID, vaultAddr, mkt.Symbol, lev, isCross)
	return nil
}

func (s *Store) invalidateHyperliquidPinnedVault(accountID string) {
	if s == nil {
		return
	}
	s.hlPinnedVaultMu.Lock()
	delete(s.hlPinnedVault, strings.TrimSpace(accountID))
	s.hlPinnedVaultMu.Unlock()
}

func (s *Store) lookupHyperliquidPinnedVault(ctx context.Context, cs custody.Backend, accountID string) string {
	id := strings.TrimSpace(accountID)
	if id == "" || cs == nil {
		return ""
	}
	if s != nil {
		s.hlPinnedVaultMu.Lock()
		if v, ok := s.hlPinnedVault[id]; ok {
			s.hlPinnedVaultMu.Unlock()
			return v
		}
		s.hlPinnedVaultMu.Unlock()
	}
	keys, err := cs.ListHyperliquidAgentKeys(ctx)
	if err != nil {
		return ""
	}
	for _, k := range keys {
		if k.AccountID == id {
			pinned := strings.TrimSpace(k.VaultAddress)
			if s != nil {
				s.hlPinnedVaultMu.Lock()
				if s.hlPinnedVault == nil {
					s.hlPinnedVault = make(map[string]string, 4)
				}
				s.hlPinnedVault[id] = pinned
				s.hlPinnedVaultMu.Unlock()
			}
			return pinned
		}
	}
	return ""
}

func (s *Store) resolveHyperliquidExecVault(ctx context.Context, cs custody.Backend, rec venueAccountRecord, requestedVault string) (string, error) {
	pinned := s.lookupHyperliquidPinnedVault(ctx, cs, rec.ID)
	reqVault := strings.TrimSpace(requestedVault)
	if reqVault != "" {
		canon, err := venuecrypto.ValidateEthereumAddress(reqVault)
		if err != nil {
			return "", errors.New("invalid vaultAddress (expected 0x-prefixed 20-byte hex)")
		}
		if pinned != "" && !strings.EqualFold(canon, pinned) {
			return "", fmt.Errorf("%w: vaultAddress %s blocked by pinned vault %s", custody.ErrPolicyDenied, canon, pinned)
		}
		return canon, nil
	}
	if pinned != "" {
		return pinned, nil
	}
	if strings.TrimSpace(rec.VaultAddress) != "" {
		canon, err := venuecrypto.ValidateEthereumAddress(rec.VaultAddress)
		if err == nil {
			return canon, nil
		}
	}
	return "", nil
}

func (s *Store) requiresHyperliquidNotionalStepUp(ctx context.Context, cs custody.Backend, rec venueAccountRecord, totalNotionalMicro uint64, hasOwnerAuth bool) bool {
	if !hasOwnerAuth {
		return false
	}
	if cs != nil {
		if keys, err := cs.ListHyperliquidAgentKeys(ctx); err == nil {
			for _, k := range keys {
				if k.AccountID == rec.ID {
					if k.Frozen || k.AutoApproveMaxMicroUSD == 0 {
						return true
					}
					return totalNotionalMicro > k.AutoApproveMaxMicroUSD
				}
			}
		}
	}
	if rec.Policy.ApprovalMode == "manual_review" || rec.WithdrawalsEnabled || rec.Policy.Frozen {
		return true
	}
	if rec.Policy.MaxOrderUSD > 0 {
		return totalNotionalMicro > uint64(rec.Policy.MaxOrderUSD*1_000_000)
	}
	return true
}

// FetchVenueAccountSpotBalances queries Hyperliquid spotClearinghouseState for a Hyperliquid venue account.
func (s *Store) FetchVenueAccountSpotBalances(ctx context.Context, id, vaultAddr string) ([]hyperliquid.SpotBalance, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType == "lighter_api" {
		return s.FetchLighterAccountSpotBalances(ctx, rec)
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.SpotBalance{}, nil
	}
	queryAddr, err := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if err != nil {
		return []hyperliquid.SpotBalance{}, nil
	}
	if s.providerFixture && s.stage4HyperliquidClient(rec.Network) == nil {
		return []hyperliquid.SpotBalance{
			{Coin: "USDC", Total: "420.50", Hold: "0.00"},
			{Coin: "PURR", Total: "1200", Hold: "0"},
		}, nil
	}
	cli, cErr := s.hyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchSpotClearinghouseState(ctx, queryAddr)
}

// FetchVenueAccountSubAccounts queries Hyperliquid subAccounts for a master Hyperliquid account.
func (s *Store) FetchVenueAccountSubAccounts(ctx context.Context, id string) ([]hyperliquid.SubAccountSummary, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.SubAccountSummary{}, nil
	}
	masterAddr := nonEmpty(strings.TrimSpace(rec.MainAddress), strings.TrimSpace(rec.AgentAddress))
	if masterAddr == "" {
		return []hyperliquid.SubAccountSummary{}, nil
	}
	if s.providerFixture && s.stage4HyperliquidClient(rec.Network) == nil {
		return []hyperliquid.SubAccountSummary{
			{
				Name:           "Momentum Vault",
				SubAccountUser: "0x1111111111111111111111111111111111111111",
				Master:         masterAddr,
				AccountValue:   "350.00",
				Withdrawable:   "310.00",
			},
		}, nil
	}
	cli, cErr := s.hyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchSubAccounts(ctx, masterAddr)
}

// FetchVenueAccountTwapSliceFills queries recent native TWAP slice fills on Hyperliquid.
func (s *Store) FetchVenueAccountTwapSliceFills(ctx context.Context, id, vaultAddr string) ([]hyperliquid.TwapSliceFill, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.TwapSliceFill{}, nil
	}
	queryAddr, err := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if err != nil {
		return []hyperliquid.TwapSliceFill{}, nil
	}
	if s.providerFixture && s.stage4HyperliquidClient(rec.Network) == nil {
		return []hyperliquid.TwapSliceFill{}, nil
	}
	cli, cErr := s.hyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchUserTwapSliceFills(ctx, queryAddr)
}

// HyperliquidBatchOrderRequest places 1..20 atomic orders (normalTpsl bracket or Scale grid).
type HyperliquidBatchOrderRequest struct {
	Grouping     string                           `json:"grouping,omitempty"` // na | normalTpsl | positionTpsl
	VaultAddress string                           `json:"vaultAddress,omitempty"`
	Orders       []HyperliquidOrderPrepareRequest `json:"orders"`
	Prepare      bool                             `json:"prepare,omitempty"`
	PrepareID    string                           `json:"prepareId,omitempty"`
}

func (s *Store) prepareHLBatchOrderAction(ctx context.Context, sessionHash, accountID string, req HyperliquidBatchOrderRequest, hasOwnerAuth bool) (*hlPreparedAction, string, error) {
	rec, err := s.checkHyperliquidAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if len(req.Orders) == 0 || len(req.Orders) > 20 {
		return nil, "", errors.New("orders must contain 1..20 items")
	}
	grouping := nonEmpty(strings.TrimSpace(req.Grouping), "na")
	switch grouping {
	case "na", "normalTpsl", "positionTpsl":
	default:
		return nil, "", fmt.Errorf("invalid grouping %q", req.Grouping)
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, "", err
	}
	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.now().UTC().Unix()
	vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
	if vErr != nil {
		return nil, "", vErr
	}
	policy, baseNonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, req.Orders[0].Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	policy.VaultAddress = vaultAddr
	policy.AllowedAssets = nil

	var intents []venuecrypto.HyperliquidOrderIntent
	var totalNotionalMicro uint64
	var fpParts []string
	fpParts = append(fpParts, accountID, "batch_order", grouping, strings.ToLower(vaultAddr))
	seenAssets := map[string]bool{}
	sched := onchain.EffectiveHyperliquidBuilderFee(rec.Network, s.ActiveFeeTier(ctx))
	hasRestingLeg := false
	levNonce := uint64(0)
	orderNonce := baseNonce
	if firstMkt, ok := findHyperliquidMarketMeta(snap, req.Orders[0].Symbol); ok {
		firstSpot := firstMkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(firstMkt.AssetIndex)
		firstLev := req.Orders[0].Leverage
		if firstLev == 0 {
			firstLev = 1
		}
		if !firstSpot && s.needsHyperliquidLeverageSync(rec.ID, vaultAddr, firstMkt.Symbol, firstLev, req.Orders[0].MarginMode) {
			levNonce = baseNonce
			orderNonce = baseNonce + 1
		}
	}

	for _, leg := range req.Orders {
		mkt, ok := findHyperliquidMarketMeta(snap, leg.Symbol)
		if !ok {
			return nil, "", fmt.Errorf("unknown Hyperliquid market %q", leg.Symbol)
		}
		if !seenAssets[mkt.Symbol] {
			seenAssets[mkt.Symbol] = true
			policy.AllowedAssets = append(policy.AllowedAssets, mkt.Symbol)
		}
		isSpot := mkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(mkt.AssetIndex)
		side := strings.ToLower(strings.TrimSpace(leg.Side))
		if side != trade.SideBuy && side != trade.SideSell {
			return nil, "", errors.New("each batch leg side must be buy or sell")
		}
		if math.IsNaN(leg.Quantity) || math.IsInf(leg.Quantity, 0) || leg.Quantity <= 0 {
			return nil, "", errors.New("each batch leg quantity must be positive")
		}
		lev := leg.Leverage
		if isSpot {
			if lev > 1 {
				return nil, "", fmt.Errorf("%w: Hyperliquid spot orders only support 1x leverage", custody.ErrPolicyDenied)
			}
			lev = 1
			if leg.ReduceOnly {
				return nil, "", fmt.Errorf("%w: Hyperliquid spot orders cannot set reduceOnly", custody.ErrPolicyDenied)
			}
		} else if lev == 0 {
			lev = 1
		}
		var trig *venuecrypto.HyperliquidOrderTrigger
		tpsl := strings.ToLower(strings.TrimSpace(leg.TPSL))
		if tpsl != "" || leg.TriggerPrice > 0 {
			if tpsl != "tp" && tpsl != "sl" {
				return nil, "", errors.New("tpsl must be tp or sl when triggerPrice is set")
			}
			if leg.TriggerPrice <= 0 {
				return nil, "", errors.New("triggerPrice must be positive")
			}
			trig = &venuecrypto.HyperliquidOrderTrigger{
				IsMarket:     leg.TriggerIsMarket,
				TriggerPrice: formatHyperliquidPrice(leg.TriggerPrice, mkt.SzDecimals, isSpot),
				TPSL:         tpsl,
			}
		}
		markPx, _ := strconv.ParseFloat(strings.TrimSpace(mkt.MarkPrice), 64)
		px := leg.Price
		if trig != nil && leg.TriggerIsMarket && leg.TriggerPrice > 0 && (px <= 0 || math.Abs(px-leg.TriggerPrice) <= 1e-12) {
			if side == trade.SideBuy {
				px = leg.TriggerPrice * 1.015
			} else {
				px = leg.TriggerPrice * 0.985
			}
		} else if px <= 0 {
			anchorPx := markPx
			if trig != nil && leg.TriggerIsMarket && leg.TriggerPrice > 0 {
				anchorPx = leg.TriggerPrice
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
		switch strings.ToLower(strings.TrimSpace(leg.TimeInForce)) {
		case "ioc":
			tif = "Ioc"
		case "alo":
			tif = "Alo"
		case "gtc":
			tif = "Gtc"
		default:
			if strings.EqualFold(leg.OrderType, "market") || strings.EqualFold(leg.Strategy, "market") {
				tif = "Ioc"
			}
		}
		if !strings.EqualFold(tif, "Ioc") {
			hasRestingLeg = true
		}
		sizeStr, szErr := formatHyperliquidSize(leg.Quantity, mkt.SzDecimals)
		if szErr != nil {
			return nil, "", szErr
		}
		cloid := strings.TrimSpace(leg.ClientOrderID)
		if cloid == "" {
			var b [16]byte
			_, _ = rand.Read(b[:])
			cloid = "0x" + hex.EncodeToString(b[:])
		}
		pxStr := formatHyperliquidPrice(px, mkt.SzDecimals, isSpot)
		notionalMicro, nErr := venuecrypto.ComputeNotionalMicroUSD(pxStr, sizeStr)
		if nErr != nil {
			return nil, "", nErr
		}
		if totalNotionalMicro > math.MaxUint64-notionalMicro {
			return nil, "", errors.New("batch order notional overflows uint64")
		}
		totalNotionalMicro += notionalMicro
		modeReq := trade.OrderRequest{
			Venue: "hyperliquid", Symbol: mkt.Symbol, Side: side, Quantity: leg.Quantity, Leverage: lev, ReduceOnly: leg.ReduceOnly, Mode: trade.ModeManual,
		}
		if pErr := s.validateVenueAccountOrderPolicy(ctx, rec, modeReq, leg.Quantity*px); pErr != nil {
			return nil, "", fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
		}
		isCross := !isSpot && !mkt.OnlyIsolated && strings.EqualFold(strings.TrimSpace(leg.MarginMode), "cross")
		intent := venuecrypto.HyperliquidOrderIntent{
			Network:            policy.Network,
			Asset:              mkt.Symbol,
			AssetIndex:         mkt.AssetIndex,
			IsBuy:              side == trade.SideBuy,
			IsCross:            isCross,
			LimitPrice:         pxStr,
			Size:               sizeStr,
			ReferenceMarkPrice: strings.TrimSpace(mkt.MarkPrice),
			ReduceOnly:         leg.ReduceOnly,
			TimeInForce:        tif,
			Trigger:            trig,
			ClientOrderID:      cloid,
			Leverage:           lev,
			Nonce:              orderNonce,
			ExpiresAt:          nowSec + 60,
		}
		intents = append(intents, intent)
		fpParts = append(fpParts, mkt.Symbol, side, sizeStr, strconv.FormatFloat(leg.Price, 'f', -1, 64), strconv.FormatFloat(leg.TriggerPrice, 'f', -1, 64), tif, tpsl)
	}
	_ = hasRestingLeg
	batchIntent := venuecrypto.HyperliquidBatchOrderIntent{
		Network:   policy.Network,
		Orders:    intents,
		Grouping:  grouping,
		Nonce:     orderNonce,
		ExpiresAt: nowSec + 60,
	}
	if sched.Enabled && sched.BuilderAddress != "" && sched.FeeTenthsBps > 0 {
		batchIntent.BuilderAddress = sched.BuilderAddress
		batchIntent.BuilderFeeTenthsBps = sched.FeeTenthsBps
	}
	fp := hlFingerprint(fpParts...)
	effectiveBatchNotional := totalNotionalMicro
	if eff, _, effErr := custody.EffectiveHyperliquidBatchOrderNotional(grouping, intents); effErr == nil {
		effectiveBatchNotional = eff
	}
	needStepUp := s.requiresHyperliquidNotionalStepUp(ctx, cs, rec, effectiveBatchNotional, hasOwnerAuth)
	var batchSyncLev *venuecrypto.HyperliquidUpdateLeverageIntent
	if levNonce > 0 && len(batchIntent.Orders) > 0 && batchIntent.Orders[0].Leverage > 0 && !venuecrypto.IsHyperliquidSpotAssetIndex(batchIntent.Orders[0].AssetIndex) {
		batchSyncLev = &venuecrypto.HyperliquidUpdateLeverageIntent{
			AssetIndex: batchIntent.Orders[0].AssetIndex,
			Leverage:   batchIntent.Orders[0].Leverage,
			IsCross:    strings.EqualFold(strings.TrimSpace(req.Orders[0].MarginMode), "cross"),
			Nonce:      levNonce,
		}
	}
	prep := &hlPreparedAction{
		ID:                 newHLPrepareID(),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               hlPrepKindBatchOrder,
		RequestFingerprint: fp,
		BindingDigest:      custody.HyperliquidBatchOrderProofDigestWithLeverageSync(rec.ID, batchIntent, policy, batchSyncLev),
		RequiresStepUp:     needStepUp,
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.now().Add(hlPreparedTTL),
		BatchOrderIntent:   batchIntent,
		Policy:             policy,
		ReserveLevNonce:    levNonce,
		TargetMarginMode:   req.Orders[0].MarginMode,
	}
	return prep, fp, nil
}

func (s *Store) executePreparedHLBatchOrder(ctx context.Context, prep *hlPreparedAction) (hyperliquid.BatchOrderSubmissionResult, error) {
	if prep.IsFixture {
		res := hyperliquid.BatchOrderSubmissionResult{State: "ok"}
		for i := range prep.BatchOrderIntent.Orders {
			res.Statuses = append(res.Statuses, hyperliquid.ExchangeSubmissionResult{
				State:   "resting",
				OrderID: uint64(s.now().UnixMilli()) + uint64(i),
			})
		}
		return res, nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return hyperliquid.BatchOrderSubmissionResult{}, errors.New("custody signer unavailable")
	}
	client, err := s.resolveHyperliquidExecClient(prep.Policy.Network)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	var levSync *custody.HyperliquidLeverageSync
	if prep.ReserveLevNonce > 0 && len(prep.BatchOrderIntent.Orders) > 0 {
		first := prep.BatchOrderIntent.Orders[0]
		if first.Leverage > 0 && !venuecrypto.IsHyperliquidSpotAssetIndex(first.AssetIndex) {
			isCross := strings.EqualFold(strings.TrimSpace(prep.TargetMarginMode), "cross")
			levSync = &custody.HyperliquidLeverageSync{
				Intent: venuecrypto.HyperliquidUpdateLeverageIntent{
					Network:    prep.Policy.Network,
					Asset:      first.Asset,
					AssetIndex: first.AssetIndex,
					Leverage:   first.Leverage,
					IsCross:    isCross,
					Nonce:      prep.ReserveLevNonce,
					ExpiresAt:  s.now().UTC().Unix() + 60,
				},
			}
		}
	}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	if levSync != nil {
		signCtx = custody.WithHyperliquidLeverageSync(signCtx, levSync)
	}
	signed, sErr := cs.SignHyperliquidBatchOrder(signCtx, prep.AccountID, prep.BatchOrderIntent, prep.Policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, sErr
	}
	if levSync != nil && levSync.Signed != nil {
		levCtx, cancelLev := context.WithTimeout(ctx, 5*time.Second)
		_, levErr := client.SubmitSignedUpdateLeverage(levCtx, levSync.Intent, levSync.Signed, prep.Policy.VaultAddress)
		cancelLev()
		if levErr != nil {
			return hyperliquid.BatchOrderSubmissionResult{}, fmt.Errorf("sync Hyperliquid leverage (%s %dx): %w", levSync.Intent.Asset, levSync.Intent.Leverage, levErr)
		}
		s.recordHyperliquidLeverageSynced(prep.AccountID, prep.Policy.VaultAddress, levSync.Intent.Asset, levSync.Intent.Leverage, levSync.Intent.IsCross)
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedBatchOrder(subCtx, prep.BatchOrderIntent, &signed, prep.Policy.VaultAddress)
	cancelSub()
	if subErr == nil && len(prep.BatchOrderIntent.Orders) > 0 {
		sym := prep.BatchOrderIntent.Orders[0].Asset
		s.recordTradeNotification(ctx, trade.TradeNotification{
			Severity: "info",
			Tone:     "success",
			Category: "fill",
			EventKey: "fills",
			Sound:    "fill",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   sym,
			Title:    fmt.Sprintf("Hyperliquid batch order submitted: %s (%d legs)", sym, len(prep.BatchOrderIntent.Orders)),
			Body:     fmt.Sprintf("Grouping: %s · State: %s", prep.BatchOrderIntent.Grouping, res.State),
		})
	} else if subErr != nil && len(prep.BatchOrderIntent.Orders) > 0 {
		sym := prep.BatchOrderIntent.Orders[0].Asset
		s.recordTradeNotification(ctx, trade.TradeNotification{
			Severity: "warn",
			Tone:     "error",
			Category: "reject",
			EventKey: "rejections",
			Sound:    "error",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   sym,
			Title:    fmt.Sprintf("Hyperliquid batch order rejected: %s", sym),
			Body:     subErr.Error(),
		})
	}
	return res, subErr
}

// HyperliquidBatchCancelRequest cancels 1..50 Hyperliquid orders atomically.
type HyperliquidBatchCancelRequest struct {
	VaultAddress string `json:"vaultAddress,omitempty"`
	Cancels      []struct {
		Symbol  string `json:"symbol"`
		OrderID uint64 `json:"orderId"`
	} `json:"cancels"`
}

func (s *Store) CancelHyperliquidOrdersBatch(ctx context.Context, id string, req HyperliquidBatchCancelRequest) (hyperliquid.BatchOrderSubmissionResult, error) {
	rec, err := s.checkHyperliquidAccountTradingGuard(ctx, id)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	if len(req.Cancels) == 0 || len(req.Cancels) > 50 {
		return hyperliquid.BatchOrderSubmissionResult{}, errors.New("cancels must contain 1..50 items")
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	if isFixture {
		res := hyperliquid.BatchOrderSubmissionResult{State: "ok"}
		for _, c := range req.Cancels {
			res.Statuses = append(res.Statuses, hyperliquid.ExchangeSubmissionResult{State: "ok", OrderID: c.OrderID, Message: "cancelled"})
		}
		return res, nil
	}
	_, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID)
	if !ok || cs == nil {
		return hyperliquid.BatchOrderSubmissionResult{}, errors.New("live Hyperliquid batch cancel requires a Custody V2 venue:<id> account")
	}
	client, err := s.resolveHyperliquidExecClient(rec.Network)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
	if vErr != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, vErr
	}
	nowSec := s.now().UTC().Unix()
	var items []venuecrypto.HyperliquidBatchCancelItem
	for _, c := range req.Cancels {
		if c.OrderID == 0 {
			return hyperliquid.BatchOrderSubmissionResult{}, errors.New("orderId must be non-zero")
		}
		mkt, found := lookupHyperliquidMarketMeta(ctx, client, snap, c.Symbol)
		if !found {
			return hyperliquid.BatchOrderSubmissionResult{}, fmt.Errorf("unknown Hyperliquid market %q", c.Symbol)
		}
		items = append(items, venuecrypto.HyperliquidBatchCancelItem{
			Asset:      mkt.Symbol,
			AssetIndex: mkt.AssetIndex,
			OrderID:    c.OrderID,
		})
	}
	intent := venuecrypto.HyperliquidBatchCancelIntent{
		Network:   rec.Network,
		Cancels:   items,
		Nonce:     0, // Minted atomically inside custody signer.
		ExpiresAt: nowSec + 60,
	}
	policy := venuecrypto.HyperliquidPolicy{
		Version:      1,
		Network:      rec.Network,
		VaultAddress: vaultAddr,
	}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, sErr := cs.SignHyperliquidBatchCancel(signCtx, rec.ID, intent, policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, sErr
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedBatchCancel(subCtx, intent, &signed, policy.VaultAddress)
	cancelSub()
	if subErr == nil && len(items) > 0 {
		if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
			for _, it := range items {
				ts.MarkVenueOrderTerminal(ctx, strconv.FormatUint(it.OrderID, 10), trade.StatusCancelled)
			}
		}
		s.recordTradeNotification(ctx, trade.TradeNotification{
			Severity: "info",
			Tone:     "info",
			Category: "cancel",
			EventKey: "cancels",
			Sound:    "fill",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   items[0].Asset,
			Title:    fmt.Sprintf("Hyperliquid orders cancelled (%d)", len(items)),
			Body:     fmt.Sprintf("%s batch cancel state: %s", items[0].Asset, res.State),
		})
	}
	return res, subErr
}

// HyperliquidBatchModifyRequest modifies up to 20 resting or trigger Hyperliquid orders atomically.
type HyperliquidBatchModifyRequest struct {
	VaultAddress string `json:"vaultAddress,omitempty"`
	Modifies     []struct {
		OrderID uint64                        `json:"orderId"`
		Order   HyperliquidModifyOrderRequest `json:"order"`
	} `json:"modifies"`
	Prepare   bool   `json:"prepare,omitempty"`
	PrepareID string `json:"prepareId,omitempty"`
}

func (s *Store) prepareHLBatchModifyAction(ctx context.Context, sessionHash, accountID string, req HyperliquidBatchModifyRequest, hasOwnerAuth bool) (*hlPreparedAction, string, error) {
	rec, err := s.checkHyperliquidAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if len(req.Modifies) == 0 || len(req.Modifies) > 20 {
		return nil, "", errors.New("modifies must contain 1..20 items")
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, "", err
	}
	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.now().UTC().Unix()
	vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
	if vErr != nil {
		return nil, "", vErr
	}
	policy, nonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, req.Modifies[0].Order.Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	policy.VaultAddress = vaultAddr
	policy.AllowedAssets = nil
	seen := map[string]bool{}
	var items []venuecrypto.HyperliquidModifyIntent
	var totalNotionalMicro uint64
	var fpParts []string
	fpParts = append(fpParts, accountID, "batch_modify", strings.ToLower(vaultAddr))
	for _, m := range req.Modifies {
		if m.OrderID == 0 {
			return nil, "", errors.New("orderId must be non-zero")
		}
		mkt, found := findHyperliquidMarketMeta(snap, m.Order.Symbol)
		if !found {
			return nil, "", fmt.Errorf("unknown Hyperliquid market %q", m.Order.Symbol)
		}
		if !seen[mkt.Symbol] {
			seen[mkt.Symbol] = true
			policy.AllowedAssets = append(policy.AllowedAssets, mkt.Symbol)
		}
		isSpot := mkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(mkt.AssetIndex)
		side := strings.ToLower(strings.TrimSpace(m.Order.Side))
		if side != trade.SideBuy && side != trade.SideSell {
			return nil, "", errors.New("side must be buy or sell")
		}
		sizeStr, szErr := formatHyperliquidSize(m.Order.Size, mkt.SzDecimals)
		if szErr != nil {
			return nil, "", szErr
		}
		pxStr := formatHyperliquidPrice(m.Order.Price, mkt.SzDecimals, isSpot)
		var trig *venuecrypto.HyperliquidOrderTrigger
		tpsl := strings.ToLower(strings.TrimSpace(m.Order.TPSL))
		if tpsl != "" || m.Order.TriggerPrice > 0 {
			if tpsl != "tp" && tpsl != "sl" {
				return nil, "", errors.New("tpsl must be tp or sl")
			}
			trig = &venuecrypto.HyperliquidOrderTrigger{
				IsMarket:     m.Order.TriggerIsMarket,
				TriggerPrice: formatHyperliquidPrice(m.Order.TriggerPrice, mkt.SzDecimals, isSpot),
				TPSL:         tpsl,
			}
		}
		tif := nonEmpty(strings.TrimSpace(m.Order.TimeInForce), "Gtc")
		notionalMicro, nErr := venuecrypto.ComputeNotionalMicroUSD(pxStr, sizeStr)
		if nErr != nil {
			return nil, "", nErr
		}
		if totalNotionalMicro > math.MaxUint64-notionalMicro {
			return nil, "", errors.New("batch modify notional overflows uint64")
		}
		totalNotionalMicro += notionalMicro
		items = append(items, venuecrypto.HyperliquidModifyIntent{
			OrderID: m.OrderID,
			Order: venuecrypto.HyperliquidOrderIntent{
				Network:            policy.Network,
				Asset:              mkt.Symbol,
				AssetIndex:         mkt.AssetIndex,
				IsBuy:              side == trade.SideBuy,
				LimitPrice:         pxStr,
				Size:               sizeStr,
				ReferenceMarkPrice: strings.TrimSpace(mkt.MarkPrice),
				ReduceOnly:         m.Order.ReduceOnly,
				TimeInForce:        tif,
				Trigger:            trig,
				ClientOrderID:      strings.TrimSpace(m.Order.ClientOrderID),
				Leverage:           maxUint32(1, m.Order.Leverage),
				Nonce:              nonce,
				ExpiresAt:          nowSec + 60,
			},
		})
		fpParts = append(fpParts, strconv.FormatUint(m.OrderID, 10), mkt.Symbol, pxStr, sizeStr, tif)
	}
	bmIntent := venuecrypto.HyperliquidBatchModifyIntent{
		Network:   policy.Network,
		Modifies:  items,
		Nonce:     nonce,
		ExpiresAt: nowSec + 60,
	}
	fp := hlFingerprint(fpParts...)
	return &hlPreparedAction{
		ID:                 newHLPrepareID(),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               hlPrepKindBatchModify,
		RequestFingerprint: fp,
		BindingDigest:      custody.HyperliquidBatchModifyProofDigest(rec.ID, bmIntent, policy),
		RequiresStepUp:     s.requiresHyperliquidNotionalStepUp(ctx, cs, rec, totalNotionalMicro, hasOwnerAuth),
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.now().Add(hlPreparedTTL),
		BatchModifyIntent:  bmIntent,
		Policy:             policy,
	}, fp, nil
}

func maxUint32(a, b uint32) uint32 {
	if a > b {
		return a
	}
	return b
}

func (s *Store) executePreparedHLBatchModify(ctx context.Context, prep *hlPreparedAction) (hyperliquid.BatchOrderSubmissionResult, error) {
	if prep.IsFixture {
		res := hyperliquid.BatchOrderSubmissionResult{State: "ok"}
		for _, m := range prep.BatchModifyIntent.Modifies {
			res.Statuses = append(res.Statuses, hyperliquid.ExchangeSubmissionResult{State: "ok", OrderID: m.OrderID})
		}
		return res, nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return hyperliquid.BatchOrderSubmissionResult{}, errors.New("custody signer unavailable")
	}
	client, err := s.resolveHyperliquidExecClient(prep.Policy.Network)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, sErr := cs.SignHyperliquidBatchModify(signCtx, prep.AccountID, prep.BatchModifyIntent, prep.Policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, sErr
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedBatchModify(subCtx, prep.BatchModifyIntent, &signed, prep.Policy.VaultAddress)
	cancelSub()
	return res, subErr
}

// HyperliquidIsolatedMarginRequest adds or removes isolated margin (USDC delta) on an open perp position.
type HyperliquidIsolatedMarginRequest struct {
	Symbol       string  `json:"symbol"`
	Side         string  `json:"side,omitempty"` // long | short | buy | sell (defaults to long)
	DeltaUSD     float64 `json:"deltaUsd"`       // positive add, negative remove
	VaultAddress string  `json:"vaultAddress,omitempty"`
	Prepare      bool    `json:"prepare,omitempty"`
	PrepareID    string  `json:"prepareId,omitempty"`
}

func (s *Store) prepareHLIsolatedMarginAction(ctx context.Context, sessionHash, accountID string, req HyperliquidIsolatedMarginRequest, hasOwnerAuth bool) (*hlPreparedAction, string, error) {
	rec, err := s.checkHyperliquidAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if math.IsNaN(req.DeltaUSD) || math.IsInf(req.DeltaUSD, 0) || req.DeltaUSD == 0 || math.Abs(req.DeltaUSD) > 1_000_000_000 {
		return nil, "", errors.New("deltaUsd must be non-zero and within bounds")
	}
	deltaMicro := int64(math.Round(req.DeltaUSD * 1_000_000))
	if deltaMicro == 0 {
		return nil, "", errors.New("deltaUsd rounds to zero micro-USD")
	}
	isBuy := !strings.EqualFold(strings.TrimSpace(req.Side), "short") && !strings.EqualFold(strings.TrimSpace(req.Side), "sell")
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, "", err
	}
	mkt, ok := findHyperliquidMarketMeta(snap, req.Symbol)
	if !ok {
		return nil, "", fmt.Errorf("unknown Hyperliquid market %q", req.Symbol)
	}
	if mkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(mkt.AssetIndex) {
		return nil, "", fmt.Errorf("%w: isolated margin does not apply to spot market %s", custody.ErrPolicyDenied, mkt.Symbol)
	}
	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.now().UTC().Unix()
	vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
	if vErr != nil {
		return nil, "", vErr
	}
	policy, nonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, mkt.Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	policy.VaultAddress = vaultAddr
	intent := venuecrypto.HyperliquidUpdateIsolatedMarginIntent{
		Network:       policy.Network,
		Asset:         mkt.Symbol,
		AssetIndex:    mkt.AssetIndex,
		IsBuy:         isBuy,
		DeltaMicroUSD: deltaMicro,
		Nonce:         nonce,
		ExpiresAt:     nowSec + 60,
	}
	fp := hlFingerprint(accountID, "isolated_margin", mkt.Symbol, strconv.FormatBool(isBuy), strconv.FormatInt(deltaMicro, 10), strings.ToLower(vaultAddr))
	return &hlPreparedAction{
		ID:                   newHLPrepareID(),
		SessionHash:          sessionHash,
		AccountID:            rec.ID,
		Kind:                 hlPrepKindIsolatedMargin,
		RequestFingerprint:   fp,
		BindingDigest:        custody.HyperliquidIsolatedMarginProofDigest(rec.ID, intent, policy),
		RequiresStepUp:       hasOwnerAuth,
		IsFixture:            isFixture || fixtureFallback,
		ExpiresAt:            s.now().Add(hlPreparedTTL),
		IsolatedMarginIntent: intent,
		Policy:               policy,
	}, fp, nil
}

func (s *Store) executePreparedHLIsolatedMargin(ctx context.Context, prep *hlPreparedAction) (hyperliquid.ExchangeSubmissionResult, error) {
	if prep.IsFixture {
		return hyperliquid.ExchangeSubmissionResult{State: "ok", Message: "Isolated margin updated"}, nil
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
	signed, sErr := cs.SignHyperliquidUpdateIsolatedMargin(signCtx, prep.AccountID, prep.IsolatedMarginIntent, prep.Policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, sErr
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedUpdateIsolatedMargin(subCtx, prep.IsolatedMarginIntent, &signed, prep.Policy.VaultAddress)
	cancelSub()
	return res, subErr
}

// HyperliquidTwapOrderRequest submits a native Hyperliquid L1 TWAP execution order.
type HyperliquidTwapOrderRequest struct {
	Symbol          string  `json:"symbol"`
	Side            string  `json:"side"` // buy | sell
	Quantity        float64 `json:"quantity"`
	DurationMinutes uint32  `json:"minutes"`
	Randomize       bool    `json:"randomize,omitempty"`
	ReduceOnly      bool    `json:"reduceOnly,omitempty"`
	Leverage        uint32  `json:"leverage,omitempty"`
	MarginMode      string  `json:"marginMode,omitempty"`
	VaultAddress    string  `json:"vaultAddress,omitempty"`
	Prepare         bool    `json:"prepare,omitempty"`
	PrepareID       string  `json:"prepareId,omitempty"`
}

func (s *Store) prepareHLTwapOrderAction(ctx context.Context, sessionHash, accountID string, req HyperliquidTwapOrderRequest, hasOwnerAuth bool) (*hlPreparedAction, string, error) {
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
	if req.DurationMinutes < 5 || req.DurationMinutes > 1440 {
		return nil, "", errors.New("minutes must be between 5 and 1440 for Hyperliquid native TWAP")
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
	if isSpot && req.ReduceOnly {
		return nil, "", fmt.Errorf("%w: Hyperliquid spot orders cannot set reduceOnly", custody.ErrPolicyDenied)
	}
	markPx, _ := strconv.ParseFloat(strings.TrimSpace(mkt.MarkPrice), 64)
	if markPx <= 0 {
		return nil, "", errors.New("mark price required for Hyperliquid native TWAP sizing")
	}
	lev := req.Leverage
	if isSpot {
		if lev > 1 {
			return nil, "", fmt.Errorf("%w: spot only supports 1x leverage", custody.ErrPolicyDenied)
		}
		lev = 1
	} else if lev == 0 {
		lev = 1
	}
	sizeStr, szErr := formatHyperliquidSize(req.Quantity, mkt.SzDecimals)
	if szErr != nil {
		return nil, "", szErr
	}
	markStr := formatHyperliquidPrice(markPx, mkt.SzDecimals, isSpot)
	modeReq := trade.OrderRequest{Venue: "hyperliquid", Symbol: mkt.Symbol, Side: side, Quantity: req.Quantity, Leverage: lev, ReduceOnly: req.ReduceOnly, Mode: trade.ModeManual}
	if pErr := s.validateVenueAccountOrderPolicy(ctx, rec, modeReq, req.Quantity*markPx); pErr != nil {
		return nil, "", fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}
	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.now().UTC().Unix()
	vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
	if vErr != nil {
		return nil, "", vErr
	}
	policy, baseNonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, mkt.Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	policy.VaultAddress = vaultAddr
	levNonce := uint64(0)
	nonce := baseNonce
	if !isSpot && s.needsHyperliquidLeverageSync(rec.ID, vaultAddr, mkt.Symbol, lev, req.MarginMode) {
		levNonce = baseNonce
		nonce = baseNonce + 1
	}
	intent := venuecrypto.HyperliquidTwapOrderIntent{
		Network:            policy.Network,
		Asset:              mkt.Symbol,
		AssetIndex:         mkt.AssetIndex,
		IsBuy:              side == trade.SideBuy,
		Size:               sizeStr,
		ReferenceMarkPrice: markStr,
		ReduceOnly:         req.ReduceOnly,
		DurationMinutes:    req.DurationMinutes,
		Randomize:          req.Randomize,
		Leverage:           lev,
		Nonce:              nonce,
		ExpiresAt:          nowSec + 60,
	}
	notionalMicro, _ := venuecrypto.ComputeNotionalMicroUSD(markStr, sizeStr)
	fp := hlFingerprint(accountID, "twap", mkt.Symbol, side, sizeStr, strconv.FormatUint(uint64(req.DurationMinutes), 10), strconv.FormatBool(req.Randomize), strings.ToLower(vaultAddr))
	var twapSyncLev *venuecrypto.HyperliquidUpdateLeverageIntent
	if levNonce > 0 && intent.Leverage > 0 && !venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) {
		twapSyncLev = &venuecrypto.HyperliquidUpdateLeverageIntent{
			AssetIndex: intent.AssetIndex,
			Leverage:   intent.Leverage,
			IsCross:    strings.EqualFold(strings.TrimSpace(req.MarginMode), "cross"),
			Nonce:      levNonce,
		}
	}
	return &hlPreparedAction{
		ID:                 newHLPrepareID(),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               hlPrepKindTwapOrder,
		RequestFingerprint: fp,
		BindingDigest:      custody.HyperliquidTwapOrderProofDigestWithLeverageSync(rec.ID, intent, policy, twapSyncLev),
		RequiresStepUp:     s.requiresHyperliquidNotionalStepUp(ctx, cs, rec, notionalMicro, hasOwnerAuth),
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.now().Add(hlPreparedTTL),
		TwapOrderIntent:    intent,
		Policy:             policy,
		ReserveLevNonce:    levNonce,
		TargetMarginMode:   req.MarginMode,
	}, fp, nil
}

func (s *Store) executePreparedHLTwapOrder(ctx context.Context, prep *hlPreparedAction) (hyperliquid.ExchangeSubmissionResult, error) {
	if prep.IsFixture {
		return hyperliquid.ExchangeSubmissionResult{State: "running", TwapID: uint64(s.now().UnixMilli()), Message: "TWAP started"}, nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("custody signer unavailable")
	}
	client, err := s.resolveHyperliquidExecClient(prep.Policy.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	var levSync *custody.HyperliquidLeverageSync
	if prep.ReserveLevNonce > 0 && prep.TwapOrderIntent.Leverage > 0 && !venuecrypto.IsHyperliquidSpotAssetIndex(prep.TwapOrderIntent.AssetIndex) {
		isCross := strings.EqualFold(strings.TrimSpace(prep.TargetMarginMode), "cross")
		levSync = &custody.HyperliquidLeverageSync{
			Intent: venuecrypto.HyperliquidUpdateLeverageIntent{
				Network:    prep.Policy.Network,
				Asset:      prep.TwapOrderIntent.Asset,
				AssetIndex: prep.TwapOrderIntent.AssetIndex,
				Leverage:   prep.TwapOrderIntent.Leverage,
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
	signed, sErr := cs.SignHyperliquidTwapOrder(signCtx, prep.AccountID, prep.TwapOrderIntent, prep.Policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, sErr
	}
	if levSync != nil && levSync.Signed != nil {
		levCtx, cancelLev := context.WithTimeout(ctx, 5*time.Second)
		_, levErr := client.SubmitSignedUpdateLeverage(levCtx, levSync.Intent, levSync.Signed, prep.Policy.VaultAddress)
		cancelLev()
		if levErr != nil {
			return hyperliquid.ExchangeSubmissionResult{}, fmt.Errorf("sync Hyperliquid leverage (%s %dx): %w", levSync.Intent.Asset, levSync.Intent.Leverage, levErr)
		}
		s.recordHyperliquidLeverageSynced(prep.AccountID, prep.Policy.VaultAddress, levSync.Intent.Asset, levSync.Intent.Leverage, levSync.Intent.IsCross)
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedTwapOrder(subCtx, prep.TwapOrderIntent, &signed, prep.Policy.VaultAddress)
	cancelSub()
	if subErr == nil {
		sideWord := "SELL"
		if prep.TwapOrderIntent.IsBuy {
			sideWord = "BUY"
		}
		s.recordTradeNotification(ctx, trade.TradeNotification{
			Severity: "info",
			Tone:     "success",
			Category: "order",
			EventKey: "fills",
			Sound:    "fill",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   prep.TwapOrderIntent.Asset,
			Title:    fmt.Sprintf("Hyperliquid TWAP started: %s %s", sideWord, prep.TwapOrderIntent.Asset),
			Body:     fmt.Sprintf("Size %s over %dm (twapId #%d)", prep.TwapOrderIntent.Size, prep.TwapOrderIntent.DurationMinutes, res.TwapID),
		})
	}
	return res, subErr
}

// CancelHyperliquidTwapOrder cancels an active native L1 TWAP order by twapId.
func (s *Store) CancelHyperliquidTwapOrder(ctx context.Context, id, symbol, vaultAddress string, twapID uint64) (hyperliquid.ExchangeSubmissionResult, error) {
	if twapID == 0 {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("valid numeric twapId required")
	}
	rec, err := s.checkHyperliquidAccountTradingGuard(ctx, id)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	mkt, found := findHyperliquidMarketMeta(snap, symbol)
	if !found {
		return hyperliquid.ExchangeSubmissionResult{}, fmt.Errorf("unknown Hyperliquid market %q", symbol)
	}
	if isFixture {
		return hyperliquid.ExchangeSubmissionResult{State: "ok", TwapID: twapID, Message: "TWAP cancelled"}, nil
	}
	_, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID)
	if !ok || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("live Hyperliquid TWAP cancel requires a Custody V2 venue:<id> account")
	}
	client, err := s.resolveHyperliquidExecClient(rec.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, vaultAddress)
	if vErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, vErr
	}
	intent := venuecrypto.HyperliquidTwapCancelIntent{
		Network:    rec.Network,
		Asset:      mkt.Symbol,
		AssetIndex: mkt.AssetIndex,
		TwapID:     twapID,
		Nonce:      0, // Minted atomically inside custody signer.
		ExpiresAt:  s.now().UTC().Unix() + 60,
	}
	policy := venuecrypto.HyperliquidPolicy{Version: 1, Network: rec.Network, VaultAddress: vaultAddr}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, sErr := cs.SignHyperliquidTwapCancel(signCtx, rec.ID, intent, policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, sErr
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedTwapCancel(subCtx, intent, &signed, policy.VaultAddress)
	cancelSub()
	if subErr == nil {
		s.recordTradeNotification(ctx, trade.TradeNotification{
			Severity: "info",
			Tone:     "info",
			Category: "cancel",
			EventKey: "cancels",
			Sound:    "fill",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   mkt.Symbol,
			Title:    fmt.Sprintf("Hyperliquid TWAP cancelled: %s", mkt.Symbol),
			Body:     fmt.Sprintf("twapId #%d cancelled", twapID),
		})
	}
	return res, subErr
}

// ScheduleHyperliquidCancel sets or clears Hyperliquid's dead-man's switch cancel timer (timeMs = 0 clears).
func (s *Store) ScheduleHyperliquidCancel(ctx context.Context, id string, timeMs uint64, vaultAddress string) (hyperliquid.ExchangeSubmissionResult, error) {
	rec, err := s.checkHyperliquidAccountTradingGuard(ctx, id)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	if s.providerFixture && s.stage4HyperliquidClient(rec.Network) == nil {
		return hyperliquid.ExchangeSubmissionResult{State: "ok", Message: "Schedule cancel updated"}, nil
	}
	_, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID)
	if !ok || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("Hyperliquid scheduleCancel requires a Custody V2 venue:<id> account")
	}
	client, err := s.resolveHyperliquidExecClient(rec.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, rec, vaultAddress)
	if vErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, vErr
	}
	intent := venuecrypto.HyperliquidScheduleCancelIntent{
		Network:   rec.Network,
		TimeMs:    timeMs,
		Nonce:     0, // Minted atomically inside custody signer.
		ExpiresAt: s.now().UTC().Unix() + 60,
	}
	policy := venuecrypto.HyperliquidPolicy{Version: 1, Network: rec.Network, VaultAddress: vaultAddr}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, sErr := cs.SignHyperliquidScheduleCancel(signCtx, rec.ID, intent, policy)
	cancelSign()
	if sErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, sErr
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedScheduleCancel(subCtx, intent, &signed, policy.VaultAddress)
	cancelSub()
	return res, subErr
}

// HyperliquidUsdClassTransferRequest transfers USDC between Perp and Spot via EIP-712 usdClassTransfer.
type HyperliquidUsdClassTransferRequest struct {
	Amount         string `json:"amount"`
	ToPerp         bool   `json:"toPerp"`
	UseLocalWallet bool   `json:"useLocalWallet,omitempty"`
	EVMWalletID    string `json:"evmWalletId,omitempty"`
	Nonce          uint64 `json:"nonce,omitempty"`
	SignatureR     string `json:"r,omitempty"`
	SignatureS     string `json:"s,omitempty"`
	SignatureV     uint8  `json:"v,omitempty"`
}

func (s *Store) findMatchingCustodyEVMWallet(ctx context.Context, walletID, addr string) (string, bool) {
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return "", false
	}
	if strings.TrimSpace(walletID) != "" {
		if w, gErr := cs.GetEVMWallet(ctx, strings.TrimSpace(walletID)); gErr == nil && w.Custody == custody.CustodyNativeSigner {
			if addr == "" || strings.EqualFold(w.Address, addr) {
				return w.ID, true
			}
		}
		return "", false
	}
	if addr == "" {
		return "", false
	}
	list, err := cs.ListEVMWallets(ctx)
	if err != nil {
		return "", false
	}
	for _, w := range list {
		if w.Custody == custody.CustodyNativeSigner && strings.EqualFold(w.Address, addr) {
			return w.ID, true
		}
	}
	return "", false
}

// ExecuteHyperliquidUsdClassTransfer prepares typed data or signs & submits usdClassTransfer (Perp <-> Spot).
func (s *Store) ExecuteHyperliquidUsdClassTransfer(ctx context.Context, id string, req HyperliquidUsdClassTransferRequest) (map[string]any, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return nil, errors.New("usdClassTransfer only applies to Hyperliquid accounts")
	}
	mainAddr := strings.TrimSpace(rec.MainAddress)
	if mainAddr == "" {
		return nil, errors.New("Hyperliquid main 0x address required for usdClassTransfer")
	}
	amtNorm, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
	if err != nil {
		return nil, err
	}
	nonce := req.Nonce
	if nonce == 0 {
		nonce = uint64(s.now().UTC().UnixMilli())
	}
	rHex := strings.TrimSpace(req.SignatureR)
	sHex := strings.TrimSpace(req.SignatureS)
	vVal := req.SignatureV

	if (rHex == "" || sHex == "") && req.UseLocalWallet {
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return nil, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s", mainAddr)
		}
		domain, structHash, hErr := venuecrypto.HyperliquidUsdClassTransferStructHash(rec.Network, amtNorm, req.ToPerp, nonce)
		if hErr != nil {
			return nil, hErr
		}
		cs, _ := s.custodyBackend()
		signed, sErr := cs.SignEVMTypedData(ctx, evmID, custody.EVMSignTypedDataRequest{
			Domain:        domain,
			PrimaryType:   "HyperliquidTransaction:UsdClassTransfer",
			StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
		}, "user")
		if sErr != nil {
			return nil, sErr
		}
		rHex, sHex, vVal = signed.R, signed.S, signed.V
	}

	if rHex != "" && sHex != "" {
		if req.Nonce == 0 && !req.UseLocalWallet {
			return nil, errors.New("nonce required with EIP-712 signature")
		}
		if vErr := venuecrypto.VerifyHyperliquidUsdClassTransferSignature(mainAddr, rec.Network, amtNorm, req.ToPerp, nonce, rHex, sHex, vVal); vErr != nil {
			return nil, fmt.Errorf("EIP-712 usdClassTransfer signature verification failed: %w", vErr)
		}
		if !(s.providerFixture && s.stage4HyperliquidClient(rec.Network) == nil) {
			cli, cErr := s.resolveHyperliquidExecClient(rec.Network)
			if cErr != nil {
				return nil, cErr
			}
			if subErr := cli.SubmitUsdClassTransfer(ctx, rec.Network, amtNorm, req.ToPerp, nonce, rHex, sHex, vVal); subErr != nil {
				return nil, subErr
			}
		}
		return map[string]any{
			"submitted": true,
			"amount":    amtNorm,
			"toPerp":    req.ToPerp,
			"nonce":     nonce,
		}, nil
	}

	typedData, err := hyperliquid.BuildUsdClassTransferTypedData(rec.Network, amtNorm, req.ToPerp, nonce)
	if err != nil {
		return nil, err
	}
	payload, err := hyperliquid.BuildUsdClassTransferPayload(rec.Network, amtNorm, req.ToPerp, nonce)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"submitted":     false,
		"nonce":         nonce,
		"amount":        amtNorm,
		"toPerp":        req.ToPerp,
		"typedData":     typedData,
		"actionPayload": payload,
	}, nil
}

// HyperliquidApproveAgentRequest approves an L1 agent key address via EIP-712 approveAgent.
type HyperliquidApproveAgentRequest struct {
	AgentAddress   string `json:"agentAddress,omitempty"`
	AgentName      string `json:"agentName,omitempty"`
	UseLocalWallet bool   `json:"useLocalWallet,omitempty"`
	EVMWalletID    string `json:"evmWalletId,omitempty"`
	Nonce          uint64 `json:"nonce,omitempty"`
	SignatureR     string `json:"r,omitempty"`
	SignatureS     string `json:"s,omitempty"`
	SignatureV     uint8  `json:"v,omitempty"`
}

// ExecuteHyperliquidApproveAgent prepares EIP-712 approveAgent typed data or verifies & submits it to L1.
func (s *Store) ExecuteHyperliquidApproveAgent(ctx context.Context, id string, req HyperliquidApproveAgentRequest) (map[string]any, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return nil, errors.New("approveAgent only applies to Hyperliquid accounts")
	}
	mainAddr := strings.TrimSpace(rec.MainAddress)
	if mainAddr == "" {
		return nil, errors.New("Hyperliquid main 0x address required for approveAgent")
	}
	agentAddr := nonEmpty(strings.TrimSpace(req.AgentAddress), strings.TrimSpace(rec.AgentAddress))
	canonAgent, err := venuecrypto.ValidateEthereumAddress(agentAddr)
	if err != nil {
		return nil, errors.New("valid agentAddress required for approveAgent")
	}
	agentName := nonEmpty(strings.TrimSpace(req.AgentName), "FasedAgent")
	// Hyperliquid L1 enforces a strict 16-byte max on approveAgent.agentName.
	if len(agentName) > 16 {
		agentName = strings.TrimSpace(agentName[:16])
		if agentName == "" {
			agentName = "FasedAgent"
		}
	}
	nonce := req.Nonce
	if nonce == 0 {
		nonce = uint64(s.now().UTC().UnixMilli())
	}
	rHex := strings.TrimSpace(req.SignatureR)
	sHex := strings.TrimSpace(req.SignatureS)
	vVal := req.SignatureV

	if (rHex == "" || sHex == "") && req.UseLocalWallet {
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return nil, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s", mainAddr)
		}
		domain, structHash, hErr := venuecrypto.HyperliquidApproveAgentStructHash(rec.Network, canonAgent, agentName, nonce)
		if hErr != nil {
			return nil, hErr
		}
		cs, _ := s.custodyBackend()
		signed, sErr := cs.SignEVMTypedData(ctx, evmID, custody.EVMSignTypedDataRequest{
			Domain:        domain,
			PrimaryType:   "HyperliquidTransaction:ApproveAgent",
			StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
		}, "user")
		if sErr != nil {
			return nil, sErr
		}
		rHex, sHex, vVal = signed.R, signed.S, signed.V
	}

	if rHex != "" && sHex != "" {
		if req.Nonce == 0 && !req.UseLocalWallet {
			return nil, errors.New("nonce required with EIP-712 signature")
		}
		if vErr := venuecrypto.VerifyHyperliquidApproveAgentSignature(mainAddr, rec.Network, canonAgent, agentName, nonce, rHex, sHex, vVal); vErr != nil {
			return nil, fmt.Errorf("EIP-712 approveAgent signature verification failed: %w", vErr)
		}
		if !(s.providerFixture && s.stage4HyperliquidClient(rec.Network) == nil) {
			cli, cErr := s.resolveHyperliquidExecClient(rec.Network)
			if cErr != nil {
				return nil, cErr
			}
			if subErr := cli.SubmitApproveAgent(ctx, rec.Network, canonAgent, agentName, nonce, rHex, sHex, vVal); subErr != nil {
				return nil, subErr
			}
		}
		venueAccountsMu.Lock()
		if list, lErr := s.loadVenueAccountsLocked(); lErr == nil {
			for i := range list {
				if list[i].ID == rec.ID {
					list[i].AgentApproved = true
					list[i].UpdatedAt = s.now().UTC().Unix()
					_ = s.saveVenueAccountsLocked(list)
					break
				}
			}
		}
		venueAccountsMu.Unlock()
		return map[string]any{
			"submitted":     true,
			"agentAddress":  canonAgent,
			"agentName":     agentName,
			"agentApproved": true,
			"nonce":         nonce,
		}, nil
	}

	typedData, err := hyperliquid.BuildApproveAgentTypedData(rec.Network, canonAgent, agentName, nonce)
	if err != nil {
		return nil, err
	}
	payload, err := hyperliquid.BuildApproveAgentPayload(rec.Network, canonAgent, agentName, nonce)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"submitted":     false,
		"nonce":         nonce,
		"agentAddress":  canonAgent,
		"agentName":     agentName,
		"typedData":     typedData,
		"actionPayload": payload,
	}, nil
}

func (h *HTTPHandler) handleHyperliquidL1ExtendedRoute(w http.ResponseWriter, r *http.Request, token, rel string) bool {
	ctx := r.Context()
	vaultAddr := strings.TrimSpace(r.URL.Query().Get("vaultAddress"))

	switch {
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/spot-balances"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/spot-balances")
		balances, err := h.store.FetchVenueAccountSpotBalances(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return true
		}
		writeJSON(w, 200, map[string]any{"balances": balances, "count": len(balances)})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/subaccounts"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/subaccounts")
		subs, err := h.store.FetchVenueAccountSubAccounts(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return true
		}
		writeJSON(w, 200, map[string]any{"subaccounts": subs, "count": len(subs)})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/twap/fills"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/twap/fills")
		fills, err := h.store.FetchVenueAccountTwapSliceFills(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return true
		}
		writeJSON(w, 200, map[string]any{"fills": fills, "count": len(fills)})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/twap/states"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/twap/states")
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			twaps, err := h.store.FetchLighterAccountTwapStates(ctx, vRec)
			if err != nil {
				writeError(w, 400, err.Error())
				return true
			}
			writeJSON(w, 200, map[string]any{"twaps": twaps, "count": len(twaps)})
			return true
		}
		twaps, err := h.store.GetCachedHyperliquidTwapStates(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return true
		}
		writeJSON(w, 200, map[string]any{"twaps": twaps, "count": len(twaps)})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/batch"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/batch")
		var req HyperliquidBatchOrderRequest
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenueBatchOrders(w, r, ctx, token, id, req)
			return true
		}
		hasOwner := h.hasAnyOwnerAuth(ctx)
		sessHash := tokenHash(token)
		presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", id)
		var (
			execPrep *hlPreparedAction
			pOK      bool
		)
		if !req.Prepare && (strings.TrimSpace(req.PrepareID) != "" || presented != "") {
			execPrep, pOK = h.store.lookupHLPrepared(sessHash, id, hlPrepKindBatchOrder, req.PrepareID, presented, "")
		}
		if !pOK {
			if !req.Prepare && strings.TrimSpace(req.PrepareID) != "" {
				writeError(w, 400, "prepared batch action missing or expired; prepare again")
				return true
			}
			prep, _, err := h.store.prepareHLBatchOrderAction(ctx, sessHash, id, req, hasOwner)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return true
			}
			h.store.storeHLPrepared(prep)
			if req.Prepare {
				writeJSON(w, 200, map[string]any{
					"prepareId":      prep.ID,
					"bindingDigest":  prep.BindingDigest,
					"requiresStepUp": prep.RequiresStepUp,
					"expiresAt":      prep.ExpiresAt.Unix(),
					"intent":         prep.BatchOrderIntent,
				})
				return true
			}
			execPrep = prep
		}
		execCtx := ctx
		if execPrep.RequiresStepUp || (hasOwner && presented != "") {
			if presented == "" {
				writeHyperliquidStepUpRequired(w, id, execPrep.BindingDigest, execPrep.ID, execPrep.ExpiresAt.Unix())
				return true
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, execPrep.BindingDigest)
			if !stepOK {
				return true
			}
		}
		h.store.consumeHLPrepared(execPrep.ID)
		res, err := h.store.executePreparedHLBatchOrder(execCtx, execPrep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, map[string]any{"submitted": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/batch-modify"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/batch-modify")
		var req HyperliquidBatchModifyRequest
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		hasOwner := h.hasAnyOwnerAuth(ctx)
		sessHash := tokenHash(token)
		presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", id)
		var (
			execPrep *hlPreparedAction
			pOK      bool
		)
		if !req.Prepare && (strings.TrimSpace(req.PrepareID) != "" || presented != "") {
			execPrep, pOK = h.store.lookupHLPrepared(sessHash, id, hlPrepKindBatchModify, req.PrepareID, presented, "")
		}
		if !pOK {
			if !req.Prepare && strings.TrimSpace(req.PrepareID) != "" {
				writeError(w, 400, "prepared batch modify missing or expired; prepare again")
				return true
			}
			prep, _, err := h.store.prepareHLBatchModifyAction(ctx, sessHash, id, req, hasOwner)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return true
			}
			h.store.storeHLPrepared(prep)
			if req.Prepare {
				writeJSON(w, 200, map[string]any{
					"prepareId":      prep.ID,
					"bindingDigest":  prep.BindingDigest,
					"requiresStepUp": prep.RequiresStepUp,
					"expiresAt":      prep.ExpiresAt.Unix(),
					"intent":         prep.BatchModifyIntent,
				})
				return true
			}
			execPrep = prep
		}
		execCtx := ctx
		if execPrep.RequiresStepUp || (hasOwner && presented != "") {
			if presented == "" {
				writeHyperliquidStepUpRequired(w, id, execPrep.BindingDigest, execPrep.ID, execPrep.ExpiresAt.Unix())
				return true
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, execPrep.BindingDigest)
			if !stepOK {
				return true
			}
		}
		h.store.consumeHLPrepared(execPrep.ID)
		res, err := h.store.executePreparedHLBatchModify(execCtx, execPrep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, map[string]any{"modified": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/batch-cancel"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/batch-cancel")
		var req HyperliquidBatchCancelRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			res, err := h.store.CancelLighterOrdersBatch(ctx, id, req)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return true
			}
			writeJSON(w, 200, map[string]any{"cancelled": true, "result": res})
			return true
		}
		res, err := h.store.CancelHyperliquidOrdersBatch(ctx, id, req)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, map[string]any{"cancelled": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/isolated-margin"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/isolated-margin")
		var req HyperliquidIsolatedMarginRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenueIsolatedMargin(w, r, ctx, token, id, req)
			return true
		}
		hasOwner := h.hasAnyOwnerAuth(ctx)
		sessHash := tokenHash(token)
		presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", id)
		var (
			execPrep *hlPreparedAction
			pOK      bool
		)
		if !req.Prepare && (strings.TrimSpace(req.PrepareID) != "" || presented != "") {
			execPrep, pOK = h.store.lookupHLPrepared(sessHash, id, hlPrepKindIsolatedMargin, req.PrepareID, presented, "")
		}
		if !pOK {
			if !req.Prepare && strings.TrimSpace(req.PrepareID) != "" {
				writeError(w, 400, "prepared isolated margin action missing or expired; prepare again")
				return true
			}
			prep, _, err := h.store.prepareHLIsolatedMarginAction(ctx, sessHash, id, req, hasOwner)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return true
			}
			h.store.storeHLPrepared(prep)
			if req.Prepare {
				writeJSON(w, 200, map[string]any{
					"prepareId":      prep.ID,
					"bindingDigest":  prep.BindingDigest,
					"requiresStepUp": prep.RequiresStepUp,
					"expiresAt":      prep.ExpiresAt.Unix(),
					"intent":         prep.IsolatedMarginIntent,
				})
				return true
			}
			execPrep = prep
		}
		execCtx := ctx
		if execPrep.RequiresStepUp || (hasOwner && presented != "") {
			if presented == "" {
				writeHyperliquidStepUpRequired(w, id, execPrep.BindingDigest, execPrep.ID, execPrep.ExpiresAt.Unix())
				return true
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, execPrep.BindingDigest)
			if !stepOK {
				return true
			}
		}
		h.store.consumeHLPrepared(execPrep.ID)
		res, err := h.store.executePreparedHLIsolatedMargin(execCtx, execPrep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, map[string]any{"updated": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/twap"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/twap")
		var req HyperliquidTwapOrderRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenueTwapOrder(w, r, ctx, token, id, req)
			return true
		}
		hasOwner := h.hasAnyOwnerAuth(ctx)
		sessHash := tokenHash(token)
		presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", id)
		var (
			execPrep *hlPreparedAction
			pOK      bool
		)
		if !req.Prepare && (strings.TrimSpace(req.PrepareID) != "" || presented != "") {
			execPrep, pOK = h.store.lookupHLPrepared(sessHash, id, hlPrepKindTwapOrder, req.PrepareID, presented, "")
		}
		if !pOK {
			if !req.Prepare && strings.TrimSpace(req.PrepareID) != "" {
				writeError(w, 400, "prepared TWAP order missing or expired; prepare again")
				return true
			}
			prep, _, err := h.store.prepareHLTwapOrderAction(ctx, sessHash, id, req, hasOwner)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return true
			}
			h.store.storeHLPrepared(prep)
			if req.Prepare {
				writeJSON(w, 200, map[string]any{
					"prepareId":      prep.ID,
					"bindingDigest":  prep.BindingDigest,
					"requiresStepUp": prep.RequiresStepUp,
					"expiresAt":      prep.ExpiresAt.Unix(),
					"intent":         prep.TwapOrderIntent,
				})
				return true
			}
			execPrep = prep
		}
		execCtx := ctx
		if execPrep.RequiresStepUp || (hasOwner && presented != "") {
			if presented == "" {
				writeHyperliquidStepUpRequired(w, id, execPrep.BindingDigest, execPrep.ID, execPrep.ExpiresAt.Unix())
				return true
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, execPrep.BindingDigest)
			if !stepOK {
				return true
			}
		}
		h.store.consumeHLPrepared(execPrep.ID)
		res, err := h.store.executePreparedHLTwapOrder(execCtx, execPrep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, map[string]any{"submitted": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.Contains(rel, "/twap/") && strings.HasSuffix(rel, "/cancel"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/cancel")
		parts := strings.Split(rest, "/twap/")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			writeError(w, 400, "invalid twap cancel route")
			return true
		}
		twapID, pErr := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 64)
		if pErr != nil || twapID == 0 {
			writeError(w, 400, "valid numeric twapId required")
			return true
		}
		var in struct {
			Symbol       string `json:"symbol"`
			VaultAddress string `json:"vaultAddress,omitempty"`
		}
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return true
			}
		}
		if in.VaultAddress == "" {
			in.VaultAddress = vaultAddr
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(parts[0]); lErr == nil && vRec.AccountType == "lighter_api" {
			if err := h.store.CancelVenueAccountOrderForVault(ctx, parts[0], in.Symbol, parts[1], ""); err != nil {
				writeHyperliquidExecError(w, err)
				return true
			}
			writeJSON(w, 200, map[string]any{"cancelled": true, "twapId": twapID})
			return true
		}
		res, err := h.store.CancelHyperliquidTwapOrder(ctx, parts[0], in.Symbol, in.VaultAddress, twapID)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, map[string]any{"cancelled": true, "twapId": twapID, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/schedule-cancel"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/schedule-cancel")
		var in struct {
			TimeMs       uint64 `json:"timeMs"`
			VaultAddress string `json:"vaultAddress,omitempty"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
			return true
		}
		if in.VaultAddress == "" {
			in.VaultAddress = vaultAddr
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			res, err := h.store.ScheduleLighterCancel(ctx, id, in.TimeMs)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return true
			}
			writeJSON(w, 200, map[string]any{"scheduled": true, "timeMs": in.TimeMs, "result": res})
			return true
		}
		res, err := h.store.ScheduleHyperliquidCancel(ctx, id, in.TimeMs, in.VaultAddress)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, map[string]any{"scheduled": true, "timeMs": in.TimeMs, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/usd-class-transfer"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/usd-class-transfer")
		var req HyperliquidUsdClassTransferRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		callCtx := ctx
		if req.UseLocalWallet && h.hasAnyOwnerAuth(ctx) {
			if evmID, ok := h.store.resolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID); ok {
				res, stepOK := h.executeBoundEVMSign(w, r, ctx, token, rel, evmID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					rec, rErr := h.store.loadVenueAccountRecord(id)
					if rErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, rErr
					}
					amtNorm, aErr := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
					if aErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, aErr
					}
					fixedReq := req
					if fixedReq.Nonce == 0 {
						fixedReq.Nonce = uint64(h.store.now().UTC().UnixMilli())
					}
					domain, structHash, hErr := venuecrypto.HyperliquidUsdClassTransferStructHash(rec.Network, amtNorm, fixedReq.ToPerp, fixedReq.Nonce)
					if hErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, hErr
					}
					signReq := custody.EVMSignTypedDataRequest{
						Domain:        domain,
						PrimaryType:   "HyperliquidTransaction:UsdClassTransfer",
						StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
					}
					return signReq, func(execCtx context.Context) (any, error) {
						return h.store.ExecuteHyperliquidUsdClassTransfer(execCtx, id, fixedReq)
					}, nil
				}, writeHyperliquidExecError)
				if !stepOK {
					return true
				}
				writeJSON(w, 200, res)
				return true
			}
			writeError(w, 400, "no Custody V2 EVM wallet matching this Hyperliquid main address")
			return true
		}
		res, err := h.store.ExecuteHyperliquidUsdClassTransfer(callCtx, id, req)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, res)
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/approve-agent"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/approve-agent")
		var req HyperliquidApproveAgentRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		callCtx := ctx
		if req.UseLocalWallet && h.hasAnyOwnerAuth(ctx) {
			if evmID, ok := h.store.resolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID); ok {
				res, stepOK := h.executeBoundEVMSign(w, r, ctx, token, rel, evmID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					rec, rErr := h.store.loadVenueAccountRecord(id)
					if rErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, rErr
					}
					agentAddr := nonEmpty(strings.TrimSpace(req.AgentAddress), strings.TrimSpace(rec.AgentAddress))
					canonAgent, aErr := venuecrypto.ValidateEthereumAddress(agentAddr)
					if aErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, errors.New("valid agentAddress required for approveAgent")
					}
					agentName := nonEmpty(strings.TrimSpace(req.AgentName), "FasedAgent")
					// Hyperliquid L1 enforces a strict 16-byte max on approveAgent.agentName.
					if len(agentName) > 16 {
						agentName = strings.TrimSpace(agentName[:16])
						if agentName == "" {
							agentName = "FasedAgent"
						}
					}
					fixedReq := req
					if fixedReq.Nonce == 0 {
						fixedReq.Nonce = uint64(h.store.now().UTC().UnixMilli())
					}
					domain, structHash, hErr := venuecrypto.HyperliquidApproveAgentStructHash(rec.Network, canonAgent, agentName, fixedReq.Nonce)
					if hErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, hErr
					}
					signReq := custody.EVMSignTypedDataRequest{
						Domain:        domain,
						PrimaryType:   "HyperliquidTransaction:ApproveAgent",
						StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
					}
					return signReq, func(execCtx context.Context) (any, error) {
						return h.store.ExecuteHyperliquidApproveAgent(execCtx, id, fixedReq)
					}, nil
				}, writeHyperliquidExecError)
				if !stepOK {
					return true
				}
				writeJSON(w, 200, res)
				return true
			}
			writeError(w, 400, "no Custody V2 EVM wallet matching this Hyperliquid main address")
			return true
		}
		res, err := h.store.ExecuteHyperliquidApproveAgent(callCtx, id, req)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, res)
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/generate-agent"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/generate-agent")
		isLighter := false
		if rec, rErr := h.store.loadVenueAccountRecord(id); rErr == nil && rec.AccountType == "lighter_api" {
			isLighter = true
		}
		callCtx := ctx
		if h.hasAnyOwnerAuth(ctx) {
			stepAction := "hyperliquid-key"
			if isLighter {
				stepAction = "lighter-key"
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, stepAction, id)
			if !ok {
				return true
			}
			callCtx = authCtx
		}
		if isLighter {
			acct, err := h.store.RotateLighterAccountKey(callCtx, id)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return true
			}
			writeJSON(w, 200, map[string]any{"account": acct, "lighterPublicKeyHex": acct.LighterPublicKeyHex})
			return true
		}
		acct, err := h.store.GenerateVenueAccountAgentKey(callCtx, id)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, map[string]any{"account": acct, "agentAddress": acct.AgentAddress})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/withdraw"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/withdraw")
		var req HyperliquidWithdrawRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		callCtx := ctx
		if req.UseLocalWallet && h.hasAnyOwnerAuth(ctx) {
			if evmID, ok := h.store.resolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID); ok {
				res, stepOK := h.executeBoundEVMSign(w, r, ctx, token, rel, evmID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					rec, rErr := h.store.loadVenueAccountRecord(id)
					if rErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, rErr
					}
					dest := nonEmpty(strings.TrimSpace(req.Destination), strings.TrimSpace(rec.MainAddress))
					canonDest, dErr := venuecrypto.ValidateEthereumAddress(dest)
					if dErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, errors.New("valid destination 0x address required for withdraw3")
					}
					amtNorm, aErr := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
					if aErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, aErr
					}
					fixedReq := req
					if fixedReq.TimeMs == 0 {
						fixedReq.TimeMs = uint64(h.store.now().UTC().UnixMilli())
					}
					domain, structHash, hErr := venuecrypto.HyperliquidWithdrawStructHash(rec.Network, canonDest, amtNorm, fixedReq.TimeMs)
					if hErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, hErr
					}
					signReq := custody.EVMSignTypedDataRequest{
						Domain:        domain,
						PrimaryType:   "HyperliquidTransaction:Withdraw",
						StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
					}
					return signReq, func(execCtx context.Context) (any, error) {
						return h.store.ExecuteHyperliquidWithdraw(execCtx, id, fixedReq)
					}, nil
				}, writeHyperliquidExecError)
				if !stepOK {
					return true
				}
				writeJSON(w, 200, res)
				return true
			}
			writeError(w, 400, "no Custody V2 EVM wallet matching this Hyperliquid main address")
			return true
		}
		res, err := h.store.ExecuteHyperliquidWithdraw(callCtx, id, req)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, res)
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/deposit"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/deposit")
		var req HyperliquidArbitrumDepositRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		callCtx := ctx
		if req.UseLocalWallet && !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			evmID, ok := h.store.resolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID)
			if !ok {
				writeError(w, 400, "no Custody V2 EVM wallet matches Hyperliquid main address for Arbitrum deposit")
				return true
			}
			rec, rErr := h.store.loadVenueAccountRecord(id)
			if rErr != nil {
				writeHyperliquidExecError(w, rErr)
				return true
			}
			amtNorm, aErr := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
			if aErr != nil {
				writeError(w, 400, aErr.Error())
				return true
			}
			chainID := uint64(42161)
			usdcContract := hyperliquidMainnetArbUSDCContract
			bridgeContract := hyperliquidMainnetBridge2Contract
			if strings.EqualFold(strings.TrimSpace(rec.Network), "testnet") {
				chainID = 421614
				usdcContract = hyperliquidTestnetArbUSDCContract
				bridgeContract = hyperliquidTestnetBridge2Contract
			}
			sendDigest := custody.EVMSendProofDigest(evmID, custody.EVMSendRequest{
				ChainID:       chainID,
				To:            bridgeContract,
				AmountEth:     amtNorm,
				TokenContract: usdcContract,
				TokenSymbol:   "USDC",
				Decimals:      6,
				DryRun:        false,
			})
			authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "evm-send", evmID, sendDigest)
			if !stepOK {
				return true
			}
			callCtx = authCtx
		}
		res, err := h.store.ExecuteHyperliquidArbitrumDeposit(callCtx, id, req)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return true
		}
		writeJSON(w, 200, res)
		return true
	}
	return false
}

const (
	hyperliquidMainnetBridge2Contract = "0x2Df1c51E09aECF9cacB7bc98cB1742757f163dF7"
	hyperliquidMainnetArbUSDCContract = "0xaf88d065e77c8cC2239327C5EDb3A432268e5831"
	hyperliquidTestnetBridge2Contract = "0x08cfc1B6b2dCF36A1480b99353A354AA8AC56f89"
	hyperliquidTestnetArbUSDCContract = "0x1baAbB04529D43a73232B713C0FE471f7c7334d5"
	hyperliquidMinBridgeDepositUSDC   = 5.0
	hyperliquidMinWithdrawUSDC        = 2.0
)

func (s *Store) resolveVenueLocalEVMWalletID(ctx context.Context, accountID, overrideEVMWalletID string) (string, bool) {
	rec, err := s.loadVenueAccountRecord(accountID)
	if err != nil {
		return "", false
	}
	return s.findMatchingCustodyEVMWallet(ctx, overrideEVMWalletID, rec.MainAddress)
}

// GenerateVenueAccountAgentKey generates a fresh secp256k1 agent key directly inside fased-signer
// for an existing Hyperliquid API account (never exposing the private key outside the vault).
func (s *Store) GenerateVenueAccountAgentKey(ctx context.Context, id string) (VenueAccountPublic, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return VenueAccountPublic{}, errors.New("agent key generation only applies to Hyperliquid accounts")
	}
	cs, csErr := s.custodyBackend()
	if csErr != nil || cs == nil {
		return VenueAccountPublic{}, errors.New("custody signer unavailable for Hyperliquid agent key generation")
	}
	pol := rec.Policy
	maxNotionalMicro := uint64(0)
	if pol.MaxOrderUSD > 0 {
		maxNotionalMicro = uint64(pol.MaxOrderUSD * 1_000_000)
	}
	maxDailyMicro := uint64(0)
	if pol.MaxDailyVolumeUSD > 0 {
		maxDailyMicro = uint64(pol.MaxDailyVolumeUSD * 1_000_000)
	}
	autoApproveMicro := uint64(0)
	if !rec.WithdrawalsEnabled && (pol.ApprovalMode == "bounded_auto" || pol.ApprovalMode == "semi_auto") && maxNotionalMicro > 0 {
		autoApproveMicro = maxNotionalMicro
	}
	hlPub, hErr := cs.GenerateHyperliquidAgentKey(ctx, custody.HyperliquidKeyRegisterRequest{
		AccountID:                rec.ID,
		MainAddress:              rec.MainAddress,
		VaultAddress:             rec.VaultAddress,
		Network:                  rec.Network,
		MaxNotionalMicroUSD:      maxNotionalMicro,
		MaxDailyNotionalMicroUSD: maxDailyMicro,
		MaxLeverage:              pol.MaxLeverage,
		AllowedAssets:            normalizeHyperliquidPairAssets(pol.AllowedPairs),
		AutoApproveMaxMicroUSD:   autoApproveMicro,
	})
	if hErr != nil {
		return VenueAccountPublic{}, hErr
	}
	now := s.now().UTC().Unix()
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, lErr := s.loadVenueAccountsLocked()
	if lErr != nil {
		return VenueAccountPublic{}, lErr
	}
	for i := range list {
		if list[i].ID == rec.ID {
			list[i].AgentAddress = hlPub.AgentAddress
			list[i].AgentApproved = false
			list[i].SealedAgentKey = nil
			list[i].HasCredentials = true
			list[i].CustodyV2Managed = true
			list[i].UpdatedAt = now
			if err := s.saveVenueAccountsLocked(list); err != nil {
				return VenueAccountPublic{}, err
			}
			pub := list[i].VenueAccountPublic
			enrichVenueBrokerPublic(&pub)
			return pub, nil
		}
	}
	return VenueAccountPublic{}, errors.New("venue account not found")
}

// HyperliquidWithdrawRequest prepares EIP-712 typed-data or signs & submits Hyperliquid L1 withdraw3.
// Strictly Main-owner-only (agent keys cannot withdraw) and default-locked to own MainAddress.
type HyperliquidWithdrawRequest struct {
	Amount                 string `json:"amount"`
	Destination            string `json:"destination,omitempty"`
	AllowCustomDestination bool   `json:"allowCustomDestination,omitempty"`
	UseLocalWallet         bool   `json:"useLocalWallet,omitempty"`
	EVMWalletID            string `json:"evmWalletId,omitempty"`
	TimeMs                 uint64 `json:"timeMs,omitempty"`
	SignatureR             string `json:"r,omitempty"`
	SignatureS             string `json:"s,omitempty"`
	SignatureV             uint8  `json:"v,omitempty"`
}

// ExecuteHyperliquidWithdraw prepares EIP-712 typed-data or signs & submits Hyperliquid L1 withdraw3.
func (s *Store) ExecuteHyperliquidWithdraw(ctx context.Context, id string, req HyperliquidWithdrawRequest) (map[string]any, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return nil, errors.New("withdraw3 only applies to Hyperliquid accounts")
	}
	mainAddr, mErr := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(rec.MainAddress))
	if mErr != nil {
		return nil, errors.New("Hyperliquid main 0x address required for withdraw3")
	}
	amtNorm, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
	if err != nil {
		return nil, err
	}
	amtFloat, pErr := strconv.ParseFloat(amtNorm, 64)
	if pErr != nil || !isFinitePos(amtFloat) || amtFloat < hyperliquidMinWithdrawUSDC {
		return nil, fmt.Errorf("Hyperliquid withdraw3 requires at least %.0f USDC (covers $1 withdrawal fee)", hyperliquidMinWithdrawUSDC)
	}
	destRaw := strings.TrimSpace(req.Destination)
	if destRaw == "" {
		destRaw = mainAddr
	}
	canonDest, dErr := venuecrypto.ValidateEthereumAddress(destRaw)
	if dErr != nil {
		return nil, errors.New("invalid withdraw destination 0x address")
	}
	if !strings.EqualFold(canonDest, mainAddr) && !req.AllowCustomDestination {
		return nil, errors.New("withdraw3 destination is locked to your Main 0x address; enable allowCustomDestination to withdraw to a different address")
	}
	timeMs := req.TimeMs
	if timeMs == 0 {
		timeMs = uint64(s.now().UTC().UnixMilli())
	}
	rHex := strings.TrimSpace(req.SignatureR)
	sHex := strings.TrimSpace(req.SignatureS)
	vVal := req.SignatureV

	isTestnet := strings.EqualFold(strings.TrimSpace(rec.Network), "testnet")
	if (rHex == "" || sHex == "") && req.UseLocalWallet {
		if !isTestnet && !s.liveCustodyEnabled() {
			return nil, errors.New("Mainnet live custody is locked; enable Live Trading on this wallet in Wallets -> API Wallets to withdraw")
		}
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return nil, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s (agent keys cannot withdraw)", mainAddr)
		}
		domain, structHash, hErr := venuecrypto.HyperliquidWithdrawStructHash(rec.Network, canonDest, amtNorm, timeMs)
		if hErr != nil {
			return nil, hErr
		}
		cs, _ := s.custodyBackend()
		signed, sErr := cs.SignEVMTypedData(ctx, evmID, custody.EVMSignTypedDataRequest{
			Domain:        domain,
			PrimaryType:   "HyperliquidTransaction:Withdraw",
			StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
		}, "user")
		if sErr != nil {
			return nil, sErr
		}
		rHex, sHex, vVal = signed.R, signed.S, signed.V
	}

	if rHex != "" && sHex != "" {
		if !isTestnet && !s.liveCustodyEnabled() && !req.UseLocalWallet {
			// External browser wallet signed directly on Mainnet; verify signature before forwarding.
		}
		if req.TimeMs == 0 && !req.UseLocalWallet {
			return nil, errors.New("timeMs required with EIP-712 signature")
		}
		if vErr := venuecrypto.VerifyHyperliquidWithdrawSignature(mainAddr, rec.Network, canonDest, amtNorm, timeMs, rHex, sHex, vVal); vErr != nil {
			return nil, fmt.Errorf("EIP-712 withdraw3 signature verification failed: %w", vErr)
		}
		if !(s.providerFixture && s.stage4HyperliquidClient(rec.Network) == nil) {
			cli, cErr := s.resolveHyperliquidExecClient(rec.Network)
			if cErr != nil {
				return nil, cErr
			}
			if subErr := cli.SubmitWithdraw(ctx, rec.Network, canonDest, amtNorm, timeMs, rHex, sHex, vVal); subErr != nil {
				return nil, subErr
			}
		}
		return map[string]any{
			"submitted":   true,
			"amount":      amtNorm,
			"destination": canonDest,
			"timeMs":      timeMs,
			"network":     rec.Network,
		}, nil
	}

	typedData, err := hyperliquid.BuildWithdrawTypedData(rec.Network, canonDest, amtNorm, timeMs)
	if err != nil {
		return nil, err
	}
	payload, err := hyperliquid.BuildWithdrawPayload(rec.Network, canonDest, amtNorm, timeMs)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"submitted":     false,
		"timeMs":        timeMs,
		"amount":        amtNorm,
		"destination":   canonDest,
		"mainAddress":   mainAddr,
		"network":       rec.Network,
		"typedData":     typedData,
		"actionPayload": payload,
	}, nil
}

// HyperliquidArbitrumDepositRequest prepares pinned Arbitrum USDC -> Bridge2 deposit calldata or executes
// via a matching local Custody V2 EVM wallet (strict >= 5 USDC floor).
type HyperliquidArbitrumDepositRequest struct {
	Amount         string `json:"amount"`
	UseLocalWallet bool   `json:"useLocalWallet,omitempty"`
	EVMWalletID    string `json:"evmWalletId,omitempty"`
	DryRun         bool   `json:"dryRun,omitempty"`
}

func formatUSDCToAtomic6(amtNorm string) (*big.Int, error) {
	parts := strings.SplitN(amtNorm, ".", 2)
	whole := parts[0]
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
	}
	if len(frac) > 6 {
		return nil, errors.New("USDC supports at most 6 decimal places")
	}
	for len(frac) < 6 {
		frac += "0"
	}
	combined := strings.TrimLeft(whole+frac, "0")
	if combined == "" {
		return big.NewInt(0), nil
	}
	val, ok := new(big.Int).SetString(combined, 10)
	if !ok {
		return nil, errors.New("invalid USDC amount")
	}
	return val, nil
}

// ExecuteHyperliquidArbitrumDeposit validates >= 5 USDC against pinned official Arbitrum Bridge2 contracts
// and either executes via local Custody V2 EVM wallet or returns exact ERC-20 transfer calldata for browser signing.
func (s *Store) ExecuteHyperliquidArbitrumDeposit(ctx context.Context, id string, req HyperliquidArbitrumDepositRequest) (map[string]any, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return nil, errors.New("Arbitrum Bridge2 deposit only applies to Hyperliquid accounts")
	}
	mainAddr, mErr := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(rec.MainAddress))
	if mErr != nil {
		return nil, errors.New("Hyperliquid main 0x address required for Arbitrum USDC deposit")
	}
	amtNorm, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
	if err != nil {
		return nil, err
	}
	amtFloat, pErr := strconv.ParseFloat(amtNorm, 64)
	if pErr != nil || !isFinitePos(amtFloat) || amtFloat < hyperliquidMinBridgeDepositUSDC {
		return nil, fmt.Errorf("Hyperliquid Arbitrum Bridge2 requires at least %.0f USDC (deposits under 5 USDC are permanently lost)", hyperliquidMinBridgeDepositUSDC)
	}
	atomicAmt, aErr := formatUSDCToAtomic6(amtNorm)
	if aErr != nil || atomicAmt.Cmp(big.NewInt(5_000_000)) < 0 {
		return nil, fmt.Errorf("Hyperliquid Arbitrum Bridge2 requires at least %.0f USDC", hyperliquidMinBridgeDepositUSDC)
	}

	isTestnet := strings.EqualFold(strings.TrimSpace(rec.Network), "testnet")
	chainID := uint64(42161)
	chainHex := "0xa4b1"
	chainName := "Arbitrum One"
	usdcContract := hyperliquidMainnetArbUSDCContract
	bridgeContract := hyperliquidMainnetBridge2Contract
	if isTestnet {
		chainID = 421614
		chainHex = "0x66eee"
		chainName = "Arbitrum Sepolia"
		usdcContract = hyperliquidTestnetArbUSDCContract
		bridgeContract = hyperliquidTestnetBridge2Contract
	}

	calldata, cErr := custody.EncodeERC20Transfer(bridgeContract, atomicAmt)
	if cErr != nil {
		return nil, cErr
	}

	if req.UseLocalWallet {
		if !isTestnet && !req.DryRun && !s.liveCustodyEnabled() {
			return nil, errors.New("Mainnet live custody is locked; enable Live Trading on this wallet in Wallets -> API Wallets to deposit")
		}
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return nil, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s (Bridge2 credits the sending 0x address)", mainAddr)
		}
		cs, csErr := s.custodyBackend()
		if csErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		entry, sendErr := cs.SendEVMTransfer(ctx, evmID, custody.EVMSendRequest{
			ChainID:       chainID,
			To:            bridgeContract,
			AmountEth:     amtNorm,
			TokenContract: usdcContract,
			TokenSymbol:   "USDC",
			Decimals:      6,
			DryRun:        req.DryRun,
		}, "user")
		if sendErr != nil {
			return nil, sendErr
		}
		return map[string]any{
			"submitted":      !req.DryRun,
			"dryRun":         req.DryRun,
			"chainId":        chainID,
			"chainName":      chainName,
			"usdcContract":   usdcContract,
			"bridgeContract": bridgeContract,
			"amountUsdc":     amtNorm,
			"amountAtomic":   atomicAmt.String(),
			"evmWalletId":    evmID,
			"senderExpected": mainAddr,
			"txHash":         entry.TxHash,
			"status":         entry.State,
			"entry":          entry,
		}, nil
	}

	return map[string]any{
		"submitted":      false,
		"chainId":        chainID,
		"chainHex":       chainHex,
		"chainName":      chainName,
		"usdcContract":   usdcContract,
		"bridgeContract": bridgeContract,
		"amountUsdc":     amtNorm,
		"amountAtomic":   atomicAmt.String(),
		"calldata":       "0x" + hex.EncodeToString(calldata),
		"senderExpected": mainAddr,
		"minUsdc":        hyperliquidMinBridgeDepositUSDC,
	}, nil
}

func isFinitePos(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}
