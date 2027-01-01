package tradeexec

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func hlLeverageSyncKey(accountID, vaultAddr, asset string) string {
	return strings.TrimSpace(accountID) + "|" + strings.ToLower(strings.TrimSpace(vaultAddr)) + "|" + strings.ToUpper(strings.TrimSpace(asset))
}

func (s *HyperliquidAdapter) RecordHyperliquidLeverageSynced(accountID, vaultAddr, asset string, leverage uint32, isCross bool) {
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

func (s *HyperliquidAdapter) NeedsHyperliquidLeverageSync(accountID, vaultAddr, asset string, leverage uint32, marginMode string) bool {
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

func (s *HyperliquidAdapter) InvalidateHyperliquidPinnedVault(accountID string) {
	if s == nil {
		return
	}
	s.hlPinnedVaultMu.Lock()
	delete(s.hlPinnedVault, strings.TrimSpace(accountID))
	s.hlPinnedVaultMu.Unlock()
}

func (s *HyperliquidAdapter) lookupHyperliquidPinnedVault(ctx context.Context, cs custody.Backend, accountID string) string {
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

func (s *HyperliquidAdapter) ResolveHyperliquidExecVault(ctx context.Context, cs custody.Backend, rec tradeaccounts.Record, requestedVault string) (string, error) {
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

func (s *HyperliquidAdapter) requiresHyperliquidNotionalStepUp(ctx context.Context, cs custody.Backend, rec tradeaccounts.Record, totalNotionalMicro uint64, hasOwnerAuth bool) bool {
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

func (s *HyperliquidAdapter) ReadSpotBalances(ctx context.Context, rec tradeaccounts.Record, vaultAddr string) ([]hyperliquid.SpotBalance, error) {
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.SpotBalance{}, nil
	}
	queryAddr, err := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if err != nil {
		return []hyperliquid.SpotBalance{}, nil
	}
	if s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil {
		return []hyperliquid.SpotBalance{
			{Coin: "USDC", Total: "420.50", Hold: "0.00"},
			{Coin: "PURR", Total: "1200", Hold: "0"},
		}, nil
	}
	cli, cErr := s.HyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchSpotClearinghouseState(ctx, queryAddr)
}

// FetchVenueAccountSubAccounts queries Hyperliquid subAccounts for a master Hyperliquid account.
func (s *HyperliquidAdapter) FetchVenueAccountSubAccounts(ctx context.Context, id string) ([]hyperliquid.SubAccountSummary, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.SubAccountSummary{}, nil
	}
	masterAddr := strings.TrimSpace(rec.MainAddress)
	if masterAddr == "" {
		return []hyperliquid.SubAccountSummary{}, nil
	}
	if s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil {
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
	cli, cErr := s.HyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchSubAccounts(ctx, masterAddr)
}

// FetchVenueAccountTwapSliceFills queries recent native TWAP slice fills on Hyperliquid.
func (s *HyperliquidAdapter) FetchVenueAccountTwapSliceFills(ctx context.Context, id, vaultAddr string) ([]hyperliquid.TwapSliceFill, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.TwapSliceFill{}, nil
	}
	queryAddr, err := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if err != nil {
		return []hyperliquid.TwapSliceFill{}, nil
	}
	if s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil {
		return []hyperliquid.TwapSliceFill{}, nil
	}
	cli, cErr := s.HyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchUserTwapSliceFills(ctx, queryAddr)
}

func (s *HyperliquidAdapter) PrepareHLBatchOrderAction(ctx context.Context, sessionHash, accountID string, req OrderBatch, hasOwnerAuth bool) (*HyperliquidAction, string, error) {
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if len(req.Orders) == 0 || len(req.Orders) > 20 {
		return nil, "", errors.New("orders must contain 1..20 items")
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, "", err
	}
	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.Now().UTC().Unix()
	vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
	if vErr != nil {
		return nil, "", vErr
	}
	policy, baseNonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, req.Orders[0].Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	policy.VaultAddress = vaultAddr
	sched := onchain.EffectiveHyperliquidBuilderFee(rec.Network, s.ActiveFeeTier(ctx))
	levNonce := uint64(0)
	orderNonce := baseNonce
	if firstMkt, ok := snap.LookupMarket(req.Orders[0].Symbol); ok {
		firstSpot := firstMkt.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(firstMkt.AssetIndex)
		firstLev := req.Orders[0].Leverage
		if firstLev == 0 {
			firstLev = 1
		}
		if !firstSpot && s.NeedsHyperliquidLeverageSync(rec.ID, vaultAddr, firstMkt.Symbol, firstLev, req.Orders[0].MarginMode) {
			levNonce = baseNonce
			orderNonce = baseNonce + 1
		}
	}

	batch, err := req.PrepareHyperliquid(snap, policy.Network, orderNonce, nowSec, func(q trade.OrderRequest, usd float64) error {
		return s.CheckVenueRisk(ctx, rec.VenueAccountPublic, q, usd)
	})
	if err != nil {
		return nil, "", err
	}
	policy.AllowedAssets = batch.AllowedAssets
	fp := Fingerprint(accountID, req.ReviewKey())
	batchIntent := batch.Orders
	if sched.Enabled && sched.BuilderAddress != "" && sched.FeeTenthsBps > 0 {
		batchIntent.BuilderAddress = sched.BuilderAddress
		batchIntent.BuilderFeeTenthsBps = sched.FeeTenthsBps
	}
	effectiveBatchNotional := batch.Notional
	needStepUp := s.requiresHyperliquidNotionalStepUp(ctx, cs, rec, effectiveBatchNotional, hasOwnerAuth)
	var batchSyncLev *venuecrypto.HyperliquidUpdateLeverageIntent
	if sync := SyncLeverage(policy.Network, batchIntent.Orders[0].Asset, batchIntent.Orders[0].AssetIndex, batchIntent.Orders[0].Leverage, req.Orders[0].MarginMode, levNonce, nowSec); levNonce > 0 && sync != nil {
		batchSyncLev = &sync.Intent
	}
	prep := &HyperliquidAction{
		ID:                 PrepareID("hlp_"),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               HLPrepKindBatchOrder,
		RequestFingerprint: fp,
		BindingDigest:      custody.HyperliquidBatchOrderProofDigestWithLeverageSync(rec.ID, batchIntent, policy, batchSyncLev),
		RequiresStepUp:     needStepUp,
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.Now().Add(hlPreparedTTL),
		BatchOrderIntent:   batchIntent,
		BatchAddress:       nonEmpty(vaultAddr, nonEmpty(rec.MainAddress, rec.AgentAddress)),
		Policy:             policy,
		ReserveLevNonce:    levNonce,
		TargetMarginMode:   req.Orders[0].MarginMode,
	}
	return prep, fp, nil
}

func (s *HyperliquidAdapter) preparedExecution(prep *HyperliquidAction) (custody.Backend, *hyperliquid.Client, error) {
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return nil, nil, errors.New("custody signer unavailable")
	}
	client, err := s.ResolveHyperliquidExecClient(prep.Policy.Network)
	return cs, client, err
}

func (s *HyperliquidAdapter) ExecutePreparedHLBatchOrder(ctx context.Context, prep *HyperliquidAction) (hyperliquid.BatchOrderSubmissionResult, error) {
	if legs := prep.BatchOrderIntent.Orders; len(legs) > 0 {
		if err := trade.BindSubmission(ctx, NativeHyperliquid(prep.AccountID, prep.Policy.VaultAddress, legs[0])); err != nil {
			return hyperliquid.BatchOrderSubmissionResult{}, err
		}
	}
	if prep.IsFixture {
		res := hyperliquid.BatchOrderSubmissionResult{State: "ok"}
		for i := range prep.BatchOrderIntent.Orders {
			res.Statuses = append(res.Statuses, hyperliquid.ExchangeSubmissionResult{
				State:   "resting",
				OrderID: uint64(s.Now().UnixMilli()) + uint64(i),
			})
		}
		return res, nil
	}
	cs, client, err := s.preparedExecution(prep)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	var levSync *custody.HyperliquidLeverageSync
	if len(prep.BatchOrderIntent.Orders) > 0 {
		if prep.ReserveLevNonce > 0 {
			i := prep.BatchOrderIntent.Orders[0]
			levSync = SyncLeverage(prep.Policy.Network, i.Asset, i.AssetIndex, i.Leverage, prep.TargetMarginMode, prep.ReserveLevNonce, s.Now().Unix())
		}
	}
	res, subErr := DispatchHyperliquid(ctx, prep.AccountID, prep.BatchOrderIntent, prep.Policy, cs.SignHyperliquidBatchOrder, client.SubmitSignedBatchOrder, &LeverageSync{Request: levSync, Client: client, Synced: s.RecordHyperliquidLeverageSynced})
	if subErr == nil && len(prep.BatchOrderIntent.Orders) > 0 {
		sym := prep.BatchOrderIntent.Orders[0].Asset
		intent := prep.BatchOrderIntent
		if intent.Grouping == "normalTpsl" && len(res.Statuses) == len(intent.Orders) && res.Statuses[0].State == "filled" {
			for _, st := range res.Statuses[1:] {
				if st.OrderID != 0 || (st.State != "pending" && st.State != "ok") {
					continue
				}
				dex, _, ok := strings.Cut(sym, ":")
				if !ok {
					dex = ""
				}
				if snapshot, e := client.FetchAccountStateForDex(ctx, prep.BatchAddress, dex); e == nil {
					resolveHLTriggers(intent, res, snapshot.OpenOrders)
				}
				break
			}
		}
		s.RecordTradeNotification(ctx, trade.TradeNotification{
			Severity: "info",
			Tone:     "success",
			Category: "fill",
			EventKey: "fills",
			Sound:    "fill",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   sym,
			Title:    fmt.Sprintf("Batch order submitted: %s (%d legs)", sym, len(prep.BatchOrderIntent.Orders)),
			Body:     fmt.Sprintf("Grouping: %s · State: %s", prep.BatchOrderIntent.Grouping, res.State),
		})
	} else if subErr != nil && len(prep.BatchOrderIntent.Orders) > 0 {
		sym := prep.BatchOrderIntent.Orders[0].Asset
		s.RecordTradeNotification(ctx, trade.TradeNotification{
			Severity: "warn",
			Tone:     "error",
			Category: "reject",
			EventKey: "rejections",
			Sound:    "error",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   sym,
			Title:    fmt.Sprintf("Batch order rejected: %s", sym),
			Body:     subErr.Error(),
		})
	}
	return res, subErr
}

func (s *HyperliquidAdapter) CancelHyperliquidOrdersBatch(ctx context.Context, id string, req CancelBatch) (hyperliquid.BatchOrderSubmissionResult, error) {
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, id)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	if err := req.Validate("hyperliquid"); err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	if isFixture {
		if _, err := req.HyperliquidItems(snap.LookupMarket); err != nil {
			return hyperliquid.BatchOrderSubmissionResult{}, err
		}
		res := hyperliquid.BatchOrderSubmissionResult{State: "ok"}
		for _, c := range req.Cancels {
			res.Statuses = append(res.Statuses, hyperliquid.ExchangeSubmissionResult{State: "ok", OrderID: c.OrderID, Message: "cancelled"})
		}
		return res, nil
	}
	_, cs, ok := s.ResolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID)
	if !ok || cs == nil {
		return hyperliquid.BatchOrderSubmissionResult{}, errors.New("live Hyperliquid batch cancel requires a Custody V2 venue:<id> account")
	}
	client, err := s.ResolveHyperliquidExecClient(rec.Network)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
	if vErr != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, vErr
	}
	nowSec := s.Now().UTC().Unix()
	items, err := req.HyperliquidItems(func(symbol string) (hyperliquid.MarketMeta, bool) {
		return lookupHyperliquidMarketMeta(ctx, client, snap, symbol)
	})
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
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
	res, subErr := DispatchHyperliquid(ctx, rec.ID, intent, policy, cs.SignHyperliquidBatchCancel, client.SubmitSignedBatchCancel, nil)
	if subErr == nil && len(items) > 0 {
		if ts, tErr := s.TradeService(); tErr == nil && ts != nil {
			for i, it := range items {
				if len(res.Statuses) != len(items) || res.Statuses[i].State != "cancelled" {
					continue
				}
				ref := trade.VenueOrderRef{Venue: marketdata.VenueHyperliquid, Network: rec.Network, AccountID: "venue:" + rec.ID, VaultAddress: vaultAddr, Symbol: it.Asset, OrderID: strconv.FormatUint(it.OrderID, 10)}
				ts.MarkVenueOrderTerminal(ctx, ref, trade.StatusCancelled)
			}
		}
		s.RecordTradeNotification(ctx, trade.TradeNotification{
			Severity: "info",
			Tone:     "info",
			Category: "cancel",
			EventKey: "cancels",
			Sound:    "fill",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   items[0].Asset,
			Title:    fmt.Sprintf("Orders cancelled (%d)", len(items)),
			Body:     fmt.Sprintf("%s batch cancel state: %s", items[0].Asset, res.State),
		})
	}
	return res, subErr
}

func (s *HyperliquidAdapter) PrepareHLBatchModifyAction(ctx context.Context, sessionHash, accountID string, req ModifyBatch, hasOwnerAuth bool) (*HyperliquidAction, string, error) {
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, accountID)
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
	nowSec := s.Now().UTC().Unix()
	vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
	if vErr != nil {
		return nil, "", vErr
	}
	policy, nonce, err := s.hlPolicyForVenueRecord(ctx, cs, rec, req.Modifies[0].Order.Symbol, nowSec)
	if err != nil {
		return nil, "", err
	}
	policy.VaultAddress = vaultAddr
	batch, err := req.PrepareHyperliquid(snap, policy.Network, nonce, nowSec, func(q trade.OrderRequest, usd float64) error {
		return rec.ValidateOrder(q, usd)
	})
	if err != nil {
		return nil, "", err
	}
	policy.AllowedAssets = batch.AllowedAssets
	fp := Fingerprint(accountID, req.ReviewKey())
	bmIntent, totalNotionalMicro := batch.Changes, batch.Notional
	return &HyperliquidAction{
		ID:                 PrepareID("hlp_"),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               HLPrepKindBatchModify,
		RequestFingerprint: fp,
		BindingDigest:      custody.HyperliquidBatchModifyProofDigest(rec.ID, bmIntent, policy),
		RequiresStepUp:     s.requiresHyperliquidNotionalStepUp(ctx, cs, rec, totalNotionalMicro, hasOwnerAuth),
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.Now().Add(hlPreparedTTL),
		BatchModifyIntent:  bmIntent,
		Policy:             policy,
	}, fp, nil
}

func (s *HyperliquidAdapter) fixtureHLReplacements(modifies []venuecrypto.HyperliquidModifyIntent) hyperliquid.BatchOrderSubmissionResult {
	res := hyperliquid.BatchOrderSubmissionResult{State: "ok"}
	// The success fixture must prove replacement. Echoing the old ID
	// is an ambiguous acknowledgement and keeps risk reserved.
	next := uint64(s.Now().UnixMicro())
	for _, m := range modifies {
		if next == m.OrderID {
			next++
		}
		res.Statuses = append(res.Statuses, hyperliquid.ExchangeSubmissionResult{State: "resting", OrderID: next})
		next++
	}
	return res
}

func (s *HyperliquidAdapter) DispatchPreparedHLBatchModify(ctx context.Context, prep *HyperliquidAction) (hyperliquid.BatchOrderSubmissionResult, error) {
	if prep.IsFixture {
		return s.fixtureHLReplacements(prep.BatchModifyIntent.Modifies), nil
	}
	cs, client, err := s.preparedExecution(prep)
	if err != nil {
		return hyperliquid.BatchOrderSubmissionResult{}, err
	}
	res, subErr := DispatchHyperliquid(ctx, prep.AccountID, prep.BatchModifyIntent, prep.Policy, cs.SignHyperliquidBatchModify, client.SubmitSignedBatchModify, nil)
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

func (s *HyperliquidAdapter) PrepareHLIsolatedMarginAction(ctx context.Context, sessionHash, accountID string, req HyperliquidIsolatedMarginRequest, hasOwnerAuth bool) (*HyperliquidAction, string, error) {
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, accountID)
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
	mkt, ok := snap.LookupMarket(req.Symbol)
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
	nowSec := s.Now().UTC().Unix()
	vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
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
	fp := Fingerprint(accountID, "isolated_margin", mkt.Symbol, strconv.FormatBool(isBuy), strconv.FormatInt(deltaMicro, 10), strings.ToLower(vaultAddr))
	return &HyperliquidAction{
		ID:                   PrepareID("hlp_"),
		SessionHash:          sessionHash,
		AccountID:            rec.ID,
		Kind:                 HLPrepKindIsolatedMargin,
		RequestFingerprint:   fp,
		BindingDigest:        custody.HyperliquidIsolatedMarginProofDigest(rec.ID, intent, policy),
		RequiresStepUp:       hasOwnerAuth,
		IsFixture:            isFixture || fixtureFallback,
		ExpiresAt:            s.Now().Add(hlPreparedTTL),
		IsolatedMarginIntent: intent,
		Policy:               policy,
	}, fp, nil
}

func (s *HyperliquidAdapter) ExecutePreparedHLIsolatedMargin(ctx context.Context, prep *HyperliquidAction) (hyperliquid.ExchangeSubmissionResult, error) {
	if prep.IsFixture {
		return hyperliquid.ExchangeSubmissionResult{State: "ok", Message: "Isolated margin updated"}, nil
	}
	cs, client, err := s.preparedExecution(prep)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	res, subErr := DispatchHyperliquid(ctx, prep.AccountID, prep.IsolatedMarginIntent, prep.Policy, cs.SignHyperliquidUpdateIsolatedMargin, client.SubmitSignedUpdateIsolatedMargin, nil)
	return res, subErr
}

func (s *HyperliquidAdapter) PrepareHLTwapOrderAction(ctx context.Context, sessionHash, accountID string, req TWAPTerms, hasOwnerAuth bool) (*HyperliquidAction, string, error) {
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
	prepared, err := req.PrepareHyperliquid(mkt)
	if err != nil {
		return nil, "", err
	}
	modeReq, markPx := prepared.Risk, prepared.Mark
	isSpot, lev := prepared.Spot, prepared.Intent.Leverage
	if pErr := s.CheckVenueRisk(ctx, rec.VenueAccountPublic, modeReq, req.Quantity*markPx); pErr != nil {
		return nil, "", fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}
	cs, fixtureFallback, cErr := s.resolveHLStepUpTargetCustody(ctx, rec, hasOwnerAuth)
	if cErr != nil {
		return nil, "", cErr
	}
	nowSec := s.Now().UTC().Unix()
	vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, req.VaultAddress)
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
	if !isSpot && s.NeedsHyperliquidLeverageSync(rec.ID, vaultAddr, mkt.Symbol, lev, req.MarginMode) {
		levNonce = baseNonce
		nonce = baseNonce + 1
	}
	intent := prepared.Intent
	intent.Network, intent.Nonce, intent.ExpiresAt = policy.Network, nonce, nowSec+60
	notionalMicro, side, sizeStr := prepared.Notional, modeReq.Side, intent.Size
	fp := Fingerprint(accountID, "twap", mkt.Symbol, side, sizeStr, strconv.FormatUint(uint64(req.DurationMinutes), 10), strconv.FormatBool(req.Randomize), strings.ToLower(vaultAddr))
	var twapSyncLev *venuecrypto.HyperliquidUpdateLeverageIntent
	if levNonce > 0 && intent.Leverage > 0 && !venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) {
		twapSyncLev = &venuecrypto.HyperliquidUpdateLeverageIntent{
			AssetIndex: intent.AssetIndex,
			Leverage:   intent.Leverage,
			IsCross:    strings.EqualFold(strings.TrimSpace(req.MarginMode), "cross"),
			Nonce:      levNonce,
		}
	}
	return &HyperliquidAction{
		ID:                 PrepareID("hlp_"),
		SessionHash:        sessionHash,
		AccountID:          rec.ID,
		Kind:               HLPrepKindTwapOrder,
		RequestFingerprint: fp,
		BindingDigest:      custody.HyperliquidTwapOrderProofDigestWithLeverageSync(rec.ID, intent, policy, twapSyncLev),
		RequiresStepUp:     s.requiresHyperliquidNotionalStepUp(ctx, cs, rec, notionalMicro, hasOwnerAuth),
		IsFixture:          isFixture || fixtureFallback,
		ExpiresAt:          s.Now().Add(hlPreparedTTL),
		TwapOrderIntent:    intent,
		Policy:             policy,
		ReserveLevNonce:    levNonce,
		TargetMarginMode:   req.MarginMode,
	}, fp, nil
}

func (s *HyperliquidAdapter) ExecutePreparedHLTwapOrder(ctx context.Context, prep *HyperliquidAction) (hyperliquid.ExchangeSubmissionResult, error) {
	if prep.IsFixture {
		return hyperliquid.ExchangeSubmissionResult{State: "running", TwapID: uint64(s.Now().UnixMilli()), Message: "TWAP started"}, nil
	}
	cs, client, err := s.preparedExecution(prep)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	var levSync *custody.HyperliquidLeverageSync
	if prep.ReserveLevNonce > 0 {
		i := prep.TwapOrderIntent
		levSync = SyncLeverage(prep.Policy.Network, i.Asset, i.AssetIndex, i.Leverage, prep.TargetMarginMode, prep.ReserveLevNonce, s.Now().Unix())
	}
	res, subErr := DispatchHyperliquid(ctx, prep.AccountID, prep.TwapOrderIntent, prep.Policy, cs.SignHyperliquidTwapOrder, client.SubmitSignedTwapOrder, &LeverageSync{Request: levSync, Client: client, Synced: s.RecordHyperliquidLeverageSynced})
	if subErr == nil {
		sideWord := "SELL"
		if prep.TwapOrderIntent.IsBuy {
			sideWord = "BUY"
		}
		s.RecordTradeNotification(ctx, trade.TradeNotification{
			Severity: "info",
			Tone:     "success",
			Category: "order",
			EventKey: "fills",
			Sound:    "fill",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   prep.TwapOrderIntent.Asset,
			Title:    fmt.Sprintf("TWAP started: %s %s", sideWord, prep.TwapOrderIntent.Asset),
			Body:     fmt.Sprintf("Size %s over %dm", prep.TwapOrderIntent.Size, prep.TwapOrderIntent.DurationMinutes),
		})
	}
	return res, subErr
}

// CancelHyperliquidTwapOrder cancels an active native L1 TWAP order by twapId.
func (s *HyperliquidAdapter) CancelHyperliquidTwapOrder(ctx context.Context, id, symbol, vaultAddress string, twapID uint64) (hyperliquid.ExchangeSubmissionResult, error) {
	if twapID == 0 {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("valid numeric twapId required")
	}
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, id)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	_, snap, isFixture, err := s.loadHyperliquidMarketsForExec(ctx, rec.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	mkt, found := snap.LookupMarket(symbol)
	if !found {
		return hyperliquid.ExchangeSubmissionResult{}, fmt.Errorf("unknown Hyperliquid market %q", symbol)
	}
	if isFixture {
		return hyperliquid.ExchangeSubmissionResult{State: "cancelled", TwapID: twapID, Message: "TWAP cancelled"}, nil
	}
	_, cs, ok := s.ResolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID)
	if !ok || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("live Hyperliquid TWAP cancel requires a Custody V2 venue:<id> account")
	}
	client, err := s.ResolveHyperliquidExecClient(rec.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, vaultAddress)
	if vErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, vErr
	}
	intent := HyperliquidTWAPCancel(rec.Network, mkt, twapID, s.Now().UTC().Unix())
	policy := venuecrypto.HyperliquidPolicy{Version: 1, Network: rec.Network, VaultAddress: vaultAddr}
	res, subErr := DispatchHyperliquid(ctx, rec.ID, intent, policy, cs.SignHyperliquidTwapCancel, client.SubmitSignedTwapCancel, nil)
	if subErr == nil {
		s.RecordTradeNotification(ctx, trade.TradeNotification{
			Severity: "info",
			Tone:     "info",
			Category: "cancel",
			EventKey: "cancels",
			Sound:    "fill",
			Venue:    marketdata.VenueHyperliquid,
			Symbol:   mkt.Symbol,
			Title:    fmt.Sprintf("TWAP cancelled: %s", mkt.Symbol),
			Body:     fmt.Sprintf("%s TWAP cancelled", mkt.Symbol),
		})
	}
	return res, subErr
}

// ScheduleHyperliquidCancel sets or clears Hyperliquid's dead-man's switch cancel timer (timeMs = 0 clears).
func (s *HyperliquidAdapter) ScheduleHyperliquidCancel(ctx context.Context, id string, timeMs uint64, vaultAddress string) (hyperliquid.ExchangeSubmissionResult, error) {
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, id)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	if s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil {
		return hyperliquid.ExchangeSubmissionResult{State: "ok", Message: "Schedule cancel updated"}, nil
	}
	_, cs, ok := s.ResolveHyperliquidCustodyV2Account(ctx, "venue:"+rec.ID)
	if !ok || cs == nil {
		return hyperliquid.ExchangeSubmissionResult{}, errors.New("Hyperliquid scheduleCancel requires a Custody V2 venue:<id> account")
	}
	client, err := s.ResolveHyperliquidExecClient(rec.Network)
	if err != nil {
		return hyperliquid.ExchangeSubmissionResult{}, err
	}
	vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, rec, vaultAddress)
	if vErr != nil {
		return hyperliquid.ExchangeSubmissionResult{}, vErr
	}
	intent := HyperliquidScheduleCancel(rec.Network, timeMs, s.Now().UTC().Unix())
	policy := venuecrypto.HyperliquidPolicy{Version: 1, Network: rec.Network, VaultAddress: vaultAddr}
	res, subErr := DispatchHyperliquid(ctx, rec.ID, intent, policy, cs.SignHyperliquidScheduleCancel, client.SubmitSignedScheduleCancel, nil)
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

func (s *HyperliquidAdapter) findMatchingCustodyEVMWallet(ctx context.Context, walletID, addr string) (string, bool) {
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return "", false
	}
	matches := func(w custody.EVMWalletPublic) bool {
		return tradeaccounts.TradingEVMWallet(w) && (addr == "" || strings.EqualFold(w.Address, addr))
	}
	if id := strings.TrimSpace(walletID); id != "" {
		w, err := cs.GetEVMWallet(ctx, id)
		if err == nil && matches(w) {
			return w.ID, true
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
	var selected string
	for _, w := range list {
		if matches(w) {
			if selected != "" {
				return "", false
			}
			selected = w.ID
		}
	}
	return selected, selected != ""
}

// ExecuteHyperliquidUsdClassTransfer prepares typed data or signs & submits usdClassTransfer (Perp <-> Spot).
func (s *HyperliquidAdapter) ExecuteHyperliquidUsdClassTransfer(ctx context.Context, id string, req HyperliquidUsdClassTransferRequest) (map[string]any, error) {
	rec, err := s.Accounts.Lookup(id)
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
	if modeErr := s.checkSeparateBalances(ctx, rec); modeErr != nil {
		return nil, modeErr
	}
	amtNorm, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
	if err != nil {
		return nil, err
	}
	nonce := req.Nonce
	if nonce == 0 {
		nonce = uint64(s.Now().UTC().UnixMilli())
	}
	rHex := strings.TrimSpace(req.SignatureR)
	sHex := strings.TrimSpace(req.SignatureS)
	vVal := req.SignatureV

	if (rHex == "" || sHex == "") && req.UseLocalWallet {
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return nil, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s", mainAddr)
		}
		signReq, hErr := signUsdClassTransfer(rec.Network, amtNorm, req.ToPerp, nonce)
		if hErr != nil {
			return nil, hErr
		}
		cs, csErr := s.CustodyBackend()
		if csErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		signed, sErr := cs.SignEVMTypedData(ctx, evmID, signReq, "user")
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
		if !(s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil) {
			cli, cErr := s.ResolveHyperliquidExecClient(rec.Network)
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
func (s *HyperliquidAdapter) ExecuteHyperliquidApproveAgent(ctx context.Context, id string, req HyperliquidApproveAgentRequest) (map[string]any, error) {
	rec, err := s.Accounts.Lookup(id)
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
	canonAgent, agentName, bindErr := registeredAgent(rec, req)
	if bindErr != nil {
		return nil, bindErr
	}
	nonce := req.Nonce
	if nonce == 0 {
		nonce = uint64(s.Now().UTC().UnixMilli())
	}
	rHex := strings.TrimSpace(req.SignatureR)
	sHex := strings.TrimSpace(req.SignatureS)
	vVal := req.SignatureV

	if (rHex == "" || sHex == "") && req.UseLocalWallet {
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return nil, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s", mainAddr)
		}
		signReq, hErr := signApproveAgent(rec.Network, canonAgent, agentName, nonce)
		if hErr != nil {
			return nil, hErr
		}
		cs, csErr := s.CustodyBackend()
		if csErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		signed, sErr := cs.SignEVMTypedData(ctx, evmID, signReq, "user")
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
		if !(s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil) {
			cli, cErr := s.ResolveHyperliquidExecClient(rec.Network)
			if cErr != nil {
				return nil, cErr
			}
			if subErr := cli.SubmitApproveAgent(ctx, rec.Network, canonAgent, agentName, nonce, rHex, sHex, vVal); subErr != nil {
				return nil, subErr
			}
		}
		if err := s.Accounts.ApproveAgent(rec, agentName); err != nil {
			return nil, fmt.Errorf("agent approval already submitted, reconcile before retry: %w", err)
		}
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

const (
	HyperliquidMainnetBridge2Contract = "0x2Df1c51E09aECF9cacB7bc98cB1742757f163dF7"
	HyperliquidMainnetArbUSDCContract = "0xaf88d065e77c8cC2239327C5EDb3A432268e5831"
	HyperliquidTestnetBridge2Contract = "0x08cfc1B6b2dCF36A1480b99353A354AA8AC56f89"
	HyperliquidTestnetArbUSDCContract = "0x1baAbB04529D43a73232B713C0FE471f7c7334d5"
	hyperliquidMinBridgeDepositUSDC   = 5.0
	hyperliquidMinWithdrawUSDC        = 2.0
)

func (s *HyperliquidAdapter) ResolveVenueLocalEVMWalletID(ctx context.Context, accountID, overrideEVMWalletID string) (string, bool) {
	rec, err := s.Accounts.Lookup(accountID)
	if err != nil {
		return "", false
	}
	return s.findMatchingCustodyEVMWallet(ctx, overrideEVMWalletID, rec.MainAddress)
}

// GenerateVenueAccountAgentKey generates a fresh secp256k1 agent key directly inside fased-signer
// for an existing Hyperliquid API account (never exposing the private key outside the vault).
func (s *HyperliquidAdapter) GenerateVenueAccountAgentKey(ctx context.Context, id string) (tradeaccounts.VenueAccountPublic, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return tradeaccounts.VenueAccountPublic{}, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return tradeaccounts.VenueAccountPublic{}, errors.New("agent key generation only applies to Hyperliquid accounts")
	}
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return tradeaccounts.VenueAccountPublic{}, errors.New("custody signer unavailable for Hyperliquid agent key generation")
	}
	pol := rec.Policy
	maxNotionalMicro, maxDailyMicro, autoApproveMicro := pol.SignerLimits(rec.WithdrawalsEnabled)
	hlPub, hErr := cs.GenerateHyperliquidAgentKey(ctx, custody.HyperliquidKeyRegisterRequest{
		AccountID:                rec.ID,
		MainAddress:              rec.MainAddress,
		VaultAddress:             rec.VaultAddress,
		Network:                  rec.Network,
		MaxNotionalMicroUSD:      maxNotionalMicro,
		MaxDailyNotionalMicroUSD: maxDailyMicro,
		MaxLeverage:              pol.MaxLeverage,
		AllowedAssets:            pol.SignerAssets(),
		AutoApproveMaxMicroUSD:   autoApproveMicro,
	})
	if hErr != nil {
		return tradeaccounts.VenueAccountPublic{}, hErr
	}
	return s.Accounts.SetAgent(rec, hlPub.AgentAddress)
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
func (s *HyperliquidAdapter) ExecuteHyperliquidWithdraw(ctx context.Context, id string, req HyperliquidWithdrawRequest) (map[string]any, error) {
	rec, err := s.Accounts.Lookup(id)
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
		timeMs = uint64(s.Now().UTC().UnixMilli())
	}
	rHex := strings.TrimSpace(req.SignatureR)
	sHex := strings.TrimSpace(req.SignatureS)
	vVal := req.SignatureV

	isTestnet := strings.EqualFold(strings.TrimSpace(rec.Network), "testnet")
	if (rHex == "" || sHex == "") && req.UseLocalWallet {
		if !isTestnet && !s.LiveCustodyEnabled() {
			return nil, errors.New("Mainnet live custody is locked; enable Live Trading on this wallet in Wallets -> API Wallets to withdraw")
		}
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return nil, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s (agent keys cannot withdraw)", mainAddr)
		}
		signReq, hErr := signWithdraw(rec.Network, canonDest, amtNorm, timeMs)
		if hErr != nil {
			return nil, hErr
		}
		cs, csErr := s.CustodyBackend()
		if csErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		signed, sErr := cs.SignEVMTypedData(ctx, evmID, signReq, "user")
		if sErr != nil {
			return nil, sErr
		}
		rHex, sHex, vVal = signed.R, signed.S, signed.V
	}

	if rHex != "" && sHex != "" {
		if !isTestnet && !s.LiveCustodyEnabled() && !req.UseLocalWallet {
			// External browser wallet signed directly on Mainnet; verify signature before forwarding.
		}
		if req.TimeMs == 0 && !req.UseLocalWallet {
			return nil, errors.New("timeMs required with EIP-712 signature")
		}
		if vErr := venuecrypto.VerifyHyperliquidWithdrawSignature(mainAddr, rec.Network, canonDest, amtNorm, timeMs, rHex, sHex, vVal); vErr != nil {
			return nil, fmt.Errorf("EIP-712 withdraw3 signature verification failed: %w", vErr)
		}
		if !(s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil) {
			cli, cErr := s.ResolveHyperliquidExecClient(rec.Network)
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
func (s *HyperliquidAdapter) ExecuteHyperliquidArbitrumDeposit(ctx context.Context, id string, req HyperliquidArbitrumDepositRequest) (map[string]any, error) {
	rec, err := s.Accounts.Lookup(id)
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

	send, err := bridgeRequest(rec.Network, amtNorm, req.DryRun)
	if err != nil {
		return nil, err
	}
	chainID, usdcContract, bridgeContract := send.ChainID, send.TokenContract, send.To
	isTestnet := chainID == 421614
	chainHex, chainName := "0xa4b1", "Arbitrum One"
	if isTestnet {
		chainHex, chainName = "0x66eee", "Arbitrum Sepolia"
	}
	calldata, cErr := custody.EncodeERC20Transfer(bridgeContract, atomicAmt)
	if cErr != nil {
		return nil, cErr
	}

	if req.UseLocalWallet {
		if !isTestnet && !req.DryRun && !s.LiveCustodyEnabled() {
			return nil, errors.New("Mainnet live custody is locked; enable Live Trading on this wallet in Wallets -> API Wallets to deposit")
		}
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return nil, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s (Bridge2 credits the sending 0x address)", mainAddr)
		}
		cs, csErr := s.CustodyBackend()
		if csErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		entry, sendErr := cs.SendEVMTransfer(ctx, evmID, send, "user")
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
