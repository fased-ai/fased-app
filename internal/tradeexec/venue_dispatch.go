package tradeexec

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func (s *HyperliquidAdapter) Dispatch(ctx context.Context, order Order) (trade.LiveExecReceipt, error) {
	req, v := order.Request, order.Binding.Account
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
	}
	vault, err := s.ResolveHyperliquidExecVault(ctx, cs, tradeaccounts.Record{VenueAccountPublic: v}, req.VaultAddress)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if prep, ok := preparedHLOrderFromCtx(ctx); ok && (prep.AccountID != v.ID || prep.Policy.Network != v.Network || !strings.EqualFold(prep.Policy.VaultAddress, vault)) {
		return trade.LiveExecReceipt{}, errors.New("prepared Hyperliquid order account mismatch")
	}
	req.VaultAddress = vault
	if err := s.TradeAccounts().Recheck(ctx, req, order.Binding); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	rec, err := s.executeLiveHyperliquidOrder(ctx, req, order.Price)
	rec.ExecutionNetwork = v.Network
	rec.VaultAddress = vault
	return rec, err
}

func (s *LighterAdapter) Dispatch(ctx context.Context, order Order) (trade.LiveExecReceipt, error) {
	if order.Request.VaultAddress != "" {
		return trade.LiveExecReceipt{}, errLighterVault
	}
	v := order.Binding.Account
	if prep := preparedLighterOrderFromCtx(ctx); prep != nil && (prep.AccountID != v.ID || prep.Network != v.Network) {
		return trade.LiveExecReceipt{}, errors.New("prepared Lighter order account mismatch")
	}
	rec, err := s.executeLiveLighterOrder(ctx, order.Request, order.Price)
	rec.ExecutionNetwork = v.Network
	rec.VenueAccountIndex = v.LighterAccountIndex
	return rec, err
}

func (s *HyperliquidAdapter) HyperliquidFastLaneTelemetry() *trade.FastLaneTelemetry {
	return s.VenueClients.HyperliquidTelemetry(s.Stage4HyperliquidClient("mainnet"), s.Stage4HyperliquidClient("testnet"))
}

func (s *HyperliquidAdapter) Modify(ctx context.Context, m Modification) (trade.LiveExecReceipt, error) {
	prep, _, err := s.PrepareHLOrderAction(ctx, "", m.AccountID, m.Terms, HLPrepKindModify, m.OrderID, false, nil)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if err := m.VerifyHyperliquid(ctx, prep.AccountID, prep.Policy, prep.ModifyIntent); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	res, err := s.ExecutePreparedHLModify(ctx, prep)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	cli, _ := s.ResolveHyperliquidExecClient(m.Network)
	return HyperliquidReceipt(res, prep.ModifyIntent.Order.Size, m.Price, cli)
}

func (s *HyperliquidAdapter) ResolveHyperliquidExecClient(network string) (*hyperliquid.Client, error) {
	net := strings.ToLower(strings.TrimSpace(network))
	capped, _ := s.Stage4MainnetCapped()
	override := s.Stage4HyperliquidClient(net)
	live := net == "mainnet" && !capped && s.LiveCustodyEnabled()
	return s.VenueClients.Hyperliquid(net, true, capped, live, override)
}

func (s *HyperliquidAdapter) ResolveHyperliquidCustodyV2Account(ctx context.Context, accountID string) (*tradeaccounts.Record, custody.Backend, bool) {
	cleanID := strings.TrimPrefix(strings.TrimSpace(accountID), "@")
	if !strings.HasPrefix(strings.ToLower(cleanID), "venue:") {
		return nil, nil, false
	}
	vRec, err := s.Accounts.Lookup(cleanID)
	if err != nil || vRec.AccountType != "hyperliquid_api" {
		return nil, nil, false
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, nil, false
	}
	if vRec.SealedAgentKey != nil && !vRec.CustodyV2Managed {
		if _, mErr := s.MigrateLegacyHyperliquidAgentKeys(ctx); mErr == nil {
			if refreshed, rErr := s.Accounts.Lookup(accountID); rErr == nil {
				vRec = refreshed
			}
		}
	}
	if !vRec.CustodyV2Managed {
		return nil, nil, false
	}
	return &vRec, cs, true
}

func (s *HyperliquidAdapter) nextHyperliquidCustodyV2KeyState(ctx context.Context, cs custody.Backend, accountID string) (uint64, string) {
	floor := uint64(s.Now().UnixMilli())
	vaultAddr := ""
	if keys, err := cs.ListHyperliquidAgentKeys(ctx); err == nil {
		for _, k := range keys {
			if k.AccountID == accountID {
				vaultAddr = strings.TrimSpace(k.VaultAddress)
				if k.LastNonce >= floor {
					floor = k.LastNonce + 1
				}
				break
			}
		}
	}
	return floor, vaultAddr
}

func (s *HyperliquidAdapter) Cancel(ctx context.Context, t Target) error {
	assetSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(t.Symbol), "-PERP"), "-perp")

	// Prefer unified Custody V2 secp256k1 signing inside fased-signer for venue:<id> accounts.
	if vRec, cs, ok := s.ResolveHyperliquidCustodyV2Account(ctx, "venue:"+t.AccountID); ok {
		client, cErr := s.ResolveHyperliquidExecClient(vRec.Network)
		if cErr != nil {
			return cErr
		}
		markets, mErr := client.FetchAllMarkets(ctx)
		if mErr != nil {
			return mErr
		}
		m, found := lookupHyperliquidMarketMeta(ctx, client, markets, assetSym)
		if !found {
			return fmt.Errorf("hyperliquid asset %q not found for cancel", assetSym)
		}
		vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, *vRec, t.Vault)
		if vErr != nil {
			return vErr
		}
		if err := t.VerifyAccount(vRec.VenueAccountPublic, vaultAddr); err != nil {
			return err
		}
		if t.NativeTWAP {
			result, e := s.CancelHyperliquidTwapOrder(ctx, t.AccountID, t.Symbol, vaultAddr, t.OrderID)
			if e != nil {
				return e
			}
			if result.TwapID != t.OrderID || result.State != "cancelled" {
				return errors.New("unconfirmed TWAP cancellation")
			}
			return nil
		}
		intent, policy := t.HyperliquidCancel(m, s.Now().UTC().Unix())
		result, subErr := DispatchHyperliquid(ctx, vRec.ID, intent, policy, cs.SignHyperliquidCancel, client.SubmitSignedCancel, nil)
		if subErr == nil && result.State != trade.StatusCancelled {
			return errors.New("Hyperliquid cancellation unconfirmed")
		}
		return subErr
	}

	return errors.New("live Hyperliquid cancel requires a Custody V2 venue:<id> account")
}

func (s *HyperliquidAdapter) executeLiveHyperliquidOrder(ctx context.Context, req trade.OrderRequest, effPrice float64) (trade.LiveExecReceipt, error) {
	if prep, ok := preparedHLOrderFromCtx(ctx); ok {
		if prep.Kind == HLPrepKindBatchOrder {
			res, bErr := s.ExecutePreparedHLBatchOrder(ctx, prep)
			if bErr != nil {
				return trade.LiveExecReceipt{}, bErr
			}
			cli, _ := s.ResolveHyperliquidExecClient(prep.Policy.Network)
			return HyperliquidBatchReceipt(prep.BatchOrderIntent, res, effPrice, cli)
		}
		prepSz, pErr := strconv.ParseFloat(strings.TrimSpace(prep.OrderIntent.Size), 64)
		if pErr != nil || prepSz <= 0 || math.Abs(prepSz-req.Quantity) > math.Max(1e-4, math.Max(prepSz, req.Quantity)*0.05) {
			return trade.LiveExecReceipt{}, fmt.Errorf("prepared Hyperliquid order size (%s) does not match execution leg quantity (%.8g)", prep.OrderIntent.Size, req.Quantity)
		}
		return s.ExecutePreparedHLOrder(ctx, prep)
	}
	var cloid [16]byte
	if _, err := rand.Read(cloid[:]); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	now := s.Now().Unix()
	baseSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(req.Symbol), "-PERP"), "-perp")

	// Route Hyperliquid venue:<id> accounts directly through fased-signer Custody V2 secp256k1/EIP-712.
	if vRec, cs, ok := s.ResolveHyperliquidCustodyV2Account(ctx, req.AccountID); ok {
		client, cErr := s.ResolveHyperliquidExecClient(vRec.Network)
		if cErr != nil {
			return trade.LiveExecReceipt{}, cErr
		}
		markets, mErr := client.FetchAllMarkets(ctx)
		if mErr != nil {
			return trade.LiveExecReceipt{}, mErr
		}
		mktMeta, found := lookupHyperliquidMarketMeta(ctx, client, markets, baseSym)
		if !found {
			return trade.LiveExecReceipt{}, fmt.Errorf("unknown Hyperliquid market %q", baseSym)
		}
		vaultAddr, vErr := s.ResolveHyperliquidExecVault(ctx, cs, *vRec, req.VaultAddress)
		if vErr != nil {
			return trade.LiveExecReceipt{}, vErr
		}
		req.VaultAddress = vaultAddr
		prepared, batch, err := HyperliquidLeg(mktMeta, req, effPrice, "0x"+hex.EncodeToString(cloid[:]))
		if err != nil {
			return trade.LiveExecReceipt{}, err
		}
		if batch != nil {
			batchReq := *batch
			prep, _, bErr := s.PrepareHLBatchOrderAction(ctx, "", vRec.ID, batchReq, false)
			if bErr != nil {
				return trade.LiveExecReceipt{}, bErr
			}
			bRes, exErr := s.ExecutePreparedHLBatchOrder(ctx, prep)
			if exErr != nil {
				return trade.LiveExecReceipt{}, exErr
			}
			return HyperliquidBatchReceipt(prep.BatchOrderIntent, bRes, effPrice, client)
		}
		draft, isSpot := prepared.Draft, prepared.Spot
		canonAsset, lev := draft.Asset, draft.Leverage
		if sched := onchain.EffectiveHyperliquidBuilderFee(vRec.Network, s.ActiveFeeTier(ctx)); sched.Enabled {
			draft.BuilderAddress = sched.BuilderAddress
			draft.BuilderFeeTenthsBps = sched.FeeTenthsBps
		}
		maxLev := vRec.Policy.MaxLeverage
		if maxLev == 0 {
			maxLev = venuecrypto.HyperliquidMaxHardLeverage
		}
		if !isSpot && mktMeta.MaxLeverage > 0 && mktMeta.MaxLeverage < maxLev {
			maxLev = mktMeta.MaxLeverage
		}
		if maxLev > venuecrypto.HyperliquidMaxHardLeverage {
			maxLev = venuecrypto.HyperliquidMaxHardLeverage
		}
		maxNotional := uint64(venuecrypto.HyperliquidMaxHardNotionalMicroUSD)
		if vRec.Policy.MaxOrderUSD > 0 {
			maxNotional = uint64(vRec.Policy.MaxOrderUSD * 1_000_000)
		}
		previewNonce := uint64(s.Now().UnixMilli())
		if previewNonce == 0 {
			previewNonce = 1
		}
		lastNonce := previewNonce - 1
		collarBps := uint32(500)
		policy := venuecrypto.HyperliquidPolicy{
			Version:                   1,
			Network:                   vRec.Network,
			VaultAddress:              vaultAddr,
			AllowedAssets:             []string{canonAsset},
			MaxLeverage:               maxLev,
			MaxNotionalMicroUSD:       maxNotional,
			MaxOrderPriceBpsDeviation: collarBps,
			ExpiresAt:                 now + 300,
		}
		cappedProfile, previewMaxOrder := s.Stage4MainnetCapped()
		previewMainnetCapped := cappedProfile && policy.Network == "mainnet"
		if !previewMainnetCapped {
			previewMaxOrder = 0
		}
		var (
			preview hyperliquid.OrderPreview
			pErr    error
		)
		if policy.Network == "mainnet" && !previewMainnetCapped && s.LiveCustodyEnabled() {
			preview, _, pErr = hyperliquid.PreviewOrderForCustodyV2(markets, policy, draft, lastNonce, previewNonce, now)
		} else {
			preview, _, pErr = hyperliquid.PreviewOrderForProfile(markets, policy, draft, lastNonce, previewNonce, now, previewMainnetCapped, previewMaxOrder)
		}
		if pErr != nil {
			return trade.LiveExecReceipt{}, pErr
		}
		// Let the custody signer mint max(nowMs, lastNonce+1) atomically in a single IPC hop,
		// bundling leverage/margin-mode sync when needed so leverage never silently fails.
		preview.Intent.Nonce = 0
		var levSync *custody.HyperliquidLeverageSync
		if !isSpot && mktMeta.Symbol != "" && s.NeedsHyperliquidLeverageSync(vRec.ID, vaultAddr, mktMeta.Symbol, lev, req.MarginMode) {
			mode := req.MarginMode
			if mktMeta.OnlyIsolated {
				mode = "isolated"
			}
			levSync = SyncLeverage(policy.Network, mktMeta.Symbol, mktMeta.AssetIndex, lev, mode, 0, now)
		}
		if err := trade.BindSubmission(ctx, NativeHyperliquid(vRec.ID, policy.VaultAddress, preview.Intent)); err != nil {
			return trade.LiveExecReceipt{}, err
		}
		res, subErr := DispatchHyperliquid(ctx, vRec.ID, preview.Intent, policy, cs.SignHyperliquidOrder, client.SubmitSignedOrder, &LeverageSync{Request: levSync, Client: client, Synced: s.RecordHyperliquidLeverageSynced})
		if subErr != nil {
			return trade.LiveExecReceipt{}, subErr
		}
		return HyperliquidReceipt(res, preview.Intent.Size, effPrice, client)
	}

	return trade.LiveExecReceipt{}, errors.New("live Hyperliquid execution requires a Custody V2 venue:<id> account")
}
