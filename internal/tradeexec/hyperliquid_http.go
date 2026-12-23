package tradeexec

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"

	"github.com/fased-ai/fased-app/internal/trade"
)

func (h *VenueRoutes) handleHyperliquidL1ExtendedRoute(w http.ResponseWriter, r *http.Request, token, rel string) bool {
	ctx := r.Context()
	vaultAddr := strings.TrimSpace(r.URL.Query().Get("vaultAddress"))

	switch {
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/spot-balances"):
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/spot-balances")
		balances, err := ReadSpotBalances(ctx, h.HL, h.LT, id, vaultAddr)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"balances": balances, "count": len(balances)})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/subaccounts"):
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/subaccounts")
		subs, err := h.HL.FetchVenueAccountSubAccounts(ctx, id)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"subaccounts": subs, "count": len(subs)})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/twap/fills"):
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/twap/fills")
		fills, err := h.HL.FetchVenueAccountTwapSliceFills(ctx, id, vaultAddr)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"fills": fills, "count": len(fills)})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/twap/states"):
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/twap/states")
		twaps, err := ReadTwapStates(ctx, h.HL, h.LT, id, vaultAddr)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"twaps": twaps, "count": len(twaps)})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/batch"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/batch")
		var req OrderBatch
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		isLighter, routed := h.routeVenue(w, id, req.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			h.handleLighterVenueBatchOrders(w, r, ctx, token, id, req)
			return true
		}
		hasOwner := h.Owner(ctx)
		sessHash := h.Session
		presented := h.Presented(r, token, "hyperliquid-sign", id)
		execPrep, execCtx, authorized := reviewAction(h, w, r, token, id, "hyperliquid-sign", presented, hasOwner, req.Prepare, req.PrepareID, "batch action",
			func() (*HyperliquidAction, bool) {
				return h.HL.Reviews.HL(h.HL.Now(), sessHash, id, HLPrepKindBatchOrder, req.PrepareID, presented, Fingerprint(id, req.ReviewKey()))
			},
			func() (*HyperliquidAction, error) {
				prep, _, err := h.HL.PrepareHLBatchOrderAction(ctx, sessHash, id, req, hasOwner)
				if err == nil {
					h.HL.Reviews.KeepHL(h.HL.Now(), prep)
				}
				return prep, err
			},
			func(prep *HyperliquidAction) {
				renderReview(w, prep.Review(), map[string]any{
					"intent": prep.BatchOrderIntent,
				})
			})
		if !authorized {
			return true
		}
		res, err := h.HL.ExecuteNativeHLBatchOrder(execCtx, execPrep)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"submitted": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/batch-modify"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/batch-modify")
		var req ModifyBatch
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		hasOwner := h.Owner(ctx)
		sessHash := h.Session
		presented := h.Presented(r, token, "hyperliquid-sign", id)
		execPrep, execCtx, authorized := reviewAction(h, w, r, token, id, "hyperliquid-sign", presented, hasOwner, req.Prepare, req.PrepareID, "batch modify",
			func() (*HyperliquidAction, bool) {
				return h.HL.Reviews.HL(h.HL.Now(), sessHash, id, HLPrepKindBatchModify, req.PrepareID, presented, Fingerprint(id, req.ReviewKey()))
			},
			func() (*HyperliquidAction, error) {
				prep, _, err := h.HL.PrepareHLBatchModifyAction(ctx, sessHash, id, req, hasOwner)
				if err == nil {
					h.HL.Reviews.KeepHL(h.HL.Now(), prep)
				}
				return prep, err
			},
			func(prep *HyperliquidAction) {
				renderReview(w, prep.Review(), map[string]any{
					"intent": prep.BatchModifyIntent,
				})
			})
		if !authorized {
			return true
		}
		res, err := h.HL.ExecutePreparedHLBatchModify(execCtx, execPrep)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"modified": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/batch-cancel"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/batch-cancel")
		var req CancelBatch
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		isLighter, routed := h.routeVenue(w, id, req.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			res, err := h.LT.CancelLighterOrdersBatch(ctx, id, req)
			if err != nil {
				h.Failure(w, err)
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"cancelled": true, "result": res})
			return true
		}
		res, err := h.HL.CancelHyperliquidOrdersBatch(ctx, id, req)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"cancelled": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/isolated-margin"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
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
		isLighter, routed := h.routeVenue(w, id, req.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			h.handleLighterVenueIsolatedMargin(w, r, ctx, token, id, req)
			return true
		}
		hasOwner := h.Owner(ctx)
		sessHash := h.Session
		presented := h.Presented(r, token, "hyperliquid-sign", id)
		execPrep, execCtx, authorized := reviewAction(h, w, r, token, id, "hyperliquid-sign", presented, hasOwner, req.Prepare, req.PrepareID, "isolated margin action",
			func() (*HyperliquidAction, bool) {
				return h.HL.Reviews.HL(h.HL.Now(), sessHash, id, HLPrepKindIsolatedMargin, req.PrepareID, presented, "")
			},
			func() (*HyperliquidAction, error) {
				prep, _, err := h.HL.PrepareHLIsolatedMarginAction(ctx, sessHash, id, req, hasOwner)
				if err == nil {
					h.HL.Reviews.KeepHL(h.HL.Now(), prep)
				}
				return prep, err
			},
			func(prep *HyperliquidAction) {
				renderReview(w, prep.Review(), map[string]any{
					"intent": prep.IsolatedMarginIntent,
				})
			})
		if !authorized {
			return true
		}
		res, err := h.HL.ExecutePreparedHLIsolatedMargin(execCtx, execPrep)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"updated": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/twap"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/twap")
		var req TWAPTerms
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		if req.VaultAddress == "" {
			req.VaultAddress = vaultAddr
		}
		isLighter, routed := h.routeVenue(w, id, req.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			h.handleLighterVenueTwapOrder(w, r, ctx, token, id, req)
			return true
		}
		hasOwner := h.Owner(ctx)
		sessHash := h.Session
		presented := h.Presented(r, token, "hyperliquid-sign", id)
		execPrep, execCtx, authorized := reviewAction(h, w, r, token, id, "hyperliquid-sign", presented, hasOwner, req.Prepare, req.PrepareID, "TWAP order",
			func() (*HyperliquidAction, bool) {
				return h.HL.Reviews.HL(h.HL.Now(), sessHash, id, HLPrepKindTwapOrder, req.PrepareID, presented, "")
			},
			func() (*HyperliquidAction, error) {
				prep, _, err := h.HL.PrepareHLTwapOrderAction(ctx, sessHash, id, req, hasOwner)
				if err == nil {
					h.HL.Reviews.KeepHL(h.HL.Now(), prep)
				}
				return prep, err
			},
			func(prep *HyperliquidAction) {
				renderReview(w, prep.Review(), map[string]any{
					"intent": prep.TwapOrderIntent,
				})
			})
		if !authorized {
			return true
		}
		res, err := h.HL.ExecuteNativeHLTwapOrder(execCtx, execPrep)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"submitted": true, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.Contains(rel, "/twap/") && strings.HasSuffix(rel, "/cancel"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/cancel")
		parts := strings.Split(rest, "/twap/")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			httpapi.WriteError(w, 400, "invalid twap cancel route")
			return true
		}
		twapID, pErr := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 64)
		if pErr != nil || twapID == 0 {
			httpapi.WriteError(w, 400, "valid numeric twapId required")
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
		isLighter, routed := h.routeVenue(w, parts[0], in.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			if err := h.Cancel(ctx, h.HL, h.LT, parts[0], in.Symbol, parts[1], ""); err != nil {
				h.Failure(w, err)
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"cancelled": true, "twapId": twapID})
			return true
		}
		res, err := h.HL.CancelHyperliquidTwapOrder(ctx, parts[0], in.Symbol, in.VaultAddress, twapID)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		if res.State == "cancelled" && res.TwapID == twapID {
			if rec, e := h.HL.Accounts.Lookup(parts[0]); e == nil {
				if ts := h.HL.LoadedOrExistingTradeService(); ts != nil {
					ts.MarkVenueOrderTerminal(ctx, trade.VenueOrderRef{Venue: "hyperliquid", Network: rec.Network, AccountID: "venue:" + rec.ID, VaultAddress: in.VaultAddress, Symbol: in.Symbol, OrderID: "twap:" + parts[1]}, trade.StatusCancelled)
				}
			}
		}
		httpapi.WriteJSON(w, 200, map[string]any{"cancelled": true, "twapId": twapID, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/schedule-cancel"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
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
		isLighter, routed := h.routeVenue(w, id, in.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			res, err := h.LT.ScheduleLighterCancel(ctx, id, in.TimeMs)
			if err != nil {
				h.Failure(w, err)
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"scheduled": true, "timeMs": in.TimeMs, "result": res})
			return true
		}
		res, err := h.HL.ScheduleHyperliquidCancel(ctx, id, in.TimeMs, in.VaultAddress)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"scheduled": true, "timeMs": in.TimeMs, "result": res})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/usd-class-transfer"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/usd-class-transfer")
		var req HyperliquidUsdClassTransferRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		callCtx := ctx
		if req.UseLocalWallet && h.Owner(ctx) {
			if evmID, ok := h.HL.ResolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID); ok {
				res, stepOK := h.EVM(w, r, ctx, token, rel, evmID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					return h.HL.PrepareHyperliquidUsdClassTransfer(pCtx, id, req)
				}, h.Failure)
				if !stepOK {
					return true
				}
				httpapi.WriteJSON(w, 200, res)
				return true
			}
			httpapi.WriteError(w, 400, "no Custody V2 EVM wallet matching this Hyperliquid main address")
			return true
		}
		res, err := h.HL.ExecuteHyperliquidUsdClassTransfer(callCtx, id, req)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, res)
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/approve-agent"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/approve-agent")
		var req HyperliquidApproveAgentRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		callCtx := ctx
		if req.UseLocalWallet && h.Owner(ctx) {
			if evmID, ok := h.HL.ResolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID); ok {
				res, stepOK := h.EVM(w, r, ctx, token, rel, evmID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					return h.HL.PrepareHyperliquidApproveAgent(pCtx, id, req)
				}, h.Failure)
				if !stepOK {
					return true
				}
				httpapi.WriteJSON(w, 200, res)
				return true
			}
			httpapi.WriteError(w, 400, "no Custody V2 EVM wallet matching this Hyperliquid main address")
			return true
		}
		res, err := h.HL.ExecuteHyperliquidApproveAgent(callCtx, id, req)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, res)
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/generate-agent"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/generate-agent")
		isLighter, routed := h.routeVenue(w, id, vaultAddr)
		if !routed {
			return true
		}
		callCtx := ctx
		if h.Owner(ctx) {
			stepAction := "hyperliquid-key"
			if isLighter {
				stepAction = "lighter-key"
			}
			authCtx, ok := h.Authorize(w, r, token, stepAction, id)
			if !ok {
				return true
			}
			callCtx = authCtx
		}
		if isLighter {
			acct, err := h.LT.RotateLighterAccountKey(callCtx, id)
			if err != nil {
				h.Failure(w, err)
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"account": acct, "lighterPublicKeyHex": acct.LighterPublicKeyHex})
			return true
		}
		acct, err := h.HL.GenerateVenueAccountAgentKey(callCtx, id)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"account": acct, "agentAddress": acct.AgentAddress})
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/withdraw"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/withdraw")
		var req HyperliquidWithdrawRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		callCtx := ctx
		if req.UseLocalWallet && h.Owner(ctx) {
			if evmID, ok := h.HL.ResolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID); ok {
				res, stepOK := h.EVM(w, r, ctx, token, rel, evmID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					return h.HL.PrepareHyperliquidWithdraw(pCtx, id, req)
				}, h.Failure)
				if !stepOK {
					return true
				}
				httpapi.WriteJSON(w, 200, res)
				return true
			}
			httpapi.WriteError(w, 400, "no Custody V2 EVM wallet matching this Hyperliquid main address")
			return true
		}
		res, err := h.HL.ExecuteHyperliquidWithdraw(callCtx, id, req)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, res)
		return true

	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/deposit"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/deposit")
		var req HyperliquidArbitrumDepositRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		callCtx := ctx
		if req.UseLocalWallet && !req.DryRun && h.Owner(ctx) {
			evmID, ok := h.HL.ResolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID)
			if !ok {
				httpapi.WriteError(w, 400, "no Custody V2 EVM wallet matches Hyperliquid main address for Arbitrum deposit")
				return true
			}
			rec, rErr := h.HL.Accounts.Lookup(id)
			if rErr != nil {
				h.Failure(w, rErr)
				return true
			}
			sendDigest, aErr := DepositDigest(evmID, rec.Network, req.Amount)
			if aErr != nil {
				httpapi.WriteError(w, 400, aErr.Error())
				return true
			}
			authCtx, stepOK := h.AuthorizeBound(w, r, token, "evm-send", evmID, sendDigest)
			if !stepOK {
				return true
			}
			callCtx = authCtx
		}
		res, err := h.HL.ExecuteHyperliquidArbitrumDeposit(callCtx, id, req)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, res)
		return true
	}
	return false
}
