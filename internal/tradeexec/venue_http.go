package tradeexec

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/trade"
)

// VenueRoutes binds one authenticated request to the workspace adapters.
// Core checks session and owner proofs. The adapters select the exact operation.
type VenueRoutes struct {
	HL                    *HyperliquidAdapter
	LT                    *LighterAdapter
	Session, ProofHeader  string
	Mutation              func(http.ResponseWriter, *http.Request, string, bool) bool
	Owner                 func(context.Context) bool
	Presented             func(*http.Request, string, string, string) string
	Authorize             func(http.ResponseWriter, *http.Request, string, string, string) (context.Context, bool)
	AuthorizeBound        func(http.ResponseWriter, *http.Request, string, string, string, string) (context.Context, bool)
	Confirm               func(http.ResponseWriter, *http.Request, context.Context, string, string, string, string, bool, OrderReview) (context.Context, bool)
	EVM                   func(http.ResponseWriter, *http.Request, context.Context, string, string, string, any, func(context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error), func(http.ResponseWriter, error)) (any, bool)
	LighterSign           func(http.ResponseWriter, *http.Request, string, string, string, any, func(context.Context) (string, func(context.Context) (any, error), error))
	Failure, CustodyError func(http.ResponseWriter, error)
	Cancel                func(context.Context, string, string, string, string) error
}

func serveHistory[T any](w http.ResponseWriter, r *http.Request, h *VenueRoutes, rel, suffix, field string, read func(context.Context, *HyperliquidAdapter, *LighterAdapter, string, string) ([]T, error)) {
	if r.Method != http.MethodGet {
		httpapi.WriteError(w, 405, "method not allowed")
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), suffix)
	rows, err := read(r.Context(), h.HL, h.LT, id, strings.TrimSpace(r.URL.Query().Get("vaultAddress")))
	if err != nil {
		httpapi.WriteError(w, 400, err.Error())
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{field: rows, "count": len(rows)})
}

func (h *VenueRoutes) routeVenue(w http.ResponseWriter, id, vault string) (isLighter, ok bool) {
	lighter, err := h.HL.LighterRoute(id, vault)
	if err != nil {
		httpapi.WriteError(w, 400, err.Error())
		return false, false
	}
	return lighter, true
}

func (h *VenueRoutes) Handle(w http.ResponseWriter, r *http.Request, token, rel string) bool {
	if !strings.HasPrefix(rel, "venues/") {
		return false
	}
	if h.handleLighterVenueRoute(w, r, token, rel) || h.handleHyperliquidL1ExtendedRoute(w, r, token, rel) {
		return true
	}
	ctx := r.Context()
	vaultAddr := strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
	switch {
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/leverage"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/leverage")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 400, "invalid leverage route")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		var req HyperliquidLeverageRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return true
		}
		if strings.TrimSpace(req.VaultAddress) == "" {
			req.VaultAddress = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		isLighter, routed := h.routeVenue(w, id, req.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			h.handleLighterVenueLeverage(w, r, ctx, token, id, req)
			return true
		}
		hasOwner := h.Owner(ctx)
		sessHash := h.Session
		rec, gErr := h.HL.CheckHyperliquidAccountTradingGuard(ctx, id)
		if gErr != nil {
			h.Failure(w, gErr)
			return true
		}
		wantFP := HLLeverageRequestFingerprint(id, req, rec.Policy.MarginMode)
		if req.Prepare {
			prep, _, err := h.HL.PrepareHLLeverageAction(ctx, sessHash, id, req, hasOwner)
			if err != nil {
				h.Failure(w, err)
				return true
			}
			h.HL.Reviews.KeepHL(h.HL.Now(), prep)
			renderReview(w, prep.Review(), map[string]any{
				"intent": prep.LeverageIntent,
			})
			return true
		}
		presented := h.Presented(r, token, "hyperliquid-sign", id)
		prep, ok := h.HL.Reviews.HL(h.HL.Now(), sessHash, id, HLPrepKindLeverage, req.PrepareID, presented, wantFP)
		if !ok {
			if strings.TrimSpace(req.PrepareID) != "" {
				httpapi.WriteError(w, 400, "prepared action missing or expired; prepare again")
				return true
			}
			var pErr error
			prep, _, pErr = h.HL.PrepareHLLeverageAction(ctx, sessHash, id, req, hasOwner)
			if pErr != nil {
				h.Failure(w, pErr)
				return true
			}
			h.HL.Reviews.KeepHL(h.HL.Now(), prep)
		}
		execCtx, authorized := h.Confirm(w, r, ctx, token, "hyperliquid-sign", id, presented, hasOwner, prep.Review())
		if !authorized {
			return true
		}
		res, err := h.HL.ExecutePreparedHLLeverage(execCtx, prep)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{
			"updated":  true,
			"symbol":   prep.LeverageIntent.Asset,
			"leverage": prep.LeverageIntent.Leverage,
			"isCross":  prep.LeverageIntent.IsCross,
			"result":   res,
		})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/prepare"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/prepare")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 400, "invalid prepare route")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		var req OrderTerms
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
			h.handleLighterVenueOrderPrepare(w, r, ctx, token, id, req)
			return true
		}
		prep, _, err := h.HL.PrepareHLOrderAction(ctx, h.Session, id, req, HLPrepKindOrder, 0, h.Owner(ctx), nil)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		h.HL.Reviews.KeepHL(h.HL.Now(), prep)
		renderReview(w, prep.Review(), map[string]any{
			"preview": prep.Preview,
			"intent":  prep.OrderIntent,
		})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/confirm"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/confirm")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 400, "invalid confirm route")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		var req struct {
			PrepareID string `json:"prepareId"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
			return true
		}
		isLighter, routed := h.routeVenue(w, id, vaultAddr)
		if !routed {
			return true
		}
		if isLighter {
			h.handleLighterVenueOrderConfirm(w, r, ctx, token, id, req.PrepareID)
			return true
		}
		if _, gErr := h.HL.CheckHyperliquidAccountTradingGuard(ctx, id); gErr != nil {
			h.Failure(w, gErr)
			return true
		}
		sessHash := h.Session
		prep, ok := h.HL.Reviews.HL(h.HL.Now(), sessHash, id, HLPrepKindOrder, req.PrepareID, "", "")
		if !ok {
			httpapi.WriteError(w, 400, "prepared order missing or expired; prepare again")
			return true
		}
		execCtx, authorized := h.Confirm(w, r, ctx, token, "hyperliquid-sign", id, strings.TrimSpace(r.Header.Get(h.ProofHeader)), h.Owner(ctx) && strings.TrimSpace(r.Header.Get(h.ProofHeader)) != "", prep.Review())
		if !authorized {
			return true
		}
		receipt, err := h.HL.ExecuteNativeHLOrder(execCtx, prep)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"submitted": true, "receipt": receipt})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/positions/close"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/positions/close")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 400, "invalid close route")
			return true
		}
		var req HyperliquidPositionActionRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return true
		}
		if strings.TrimSpace(req.VaultAddress) == "" {
			req.VaultAddress = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		isLighter, routed := h.routeVenue(w, id, req.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			h.handleLighterVenuePositionClose(w, r, ctx, token, id, req)
			return true
		}
		if _, gErr := h.HL.CheckHyperliquidAccountTradingGuard(ctx, id); gErr != nil {
			h.Failure(w, gErr)
			return true
		}
		hasOwner := h.Owner(ctx)
		sessHash := h.Session
		presented := h.Presented(r, token, "hyperliquid-sign", id)
		prep, _, planErr := h.HL.PreparePosition(ctx, sessHash, id, req, false, hasOwner, presented)
		if planErr != nil {
			h.Failure(w, planErr)
			return true
		}
		if req.Prepare {
			renderReview(w, prep.Review(), map[string]any{
				"preview": prep.Preview,
				"intent":  prep.OrderIntent,
			})
			return true
		}
		execCtx, authorized := h.Confirm(w, r, ctx, token, "hyperliquid-sign", id, presented, hasOwner && presented != "", prep.Review())
		if !authorized {
			return true
		}
		receipt, err := h.HL.ExecuteNativeHLOrder(execCtx, prep)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		if !receipt.Immediate {
			httpapi.WriteJSON(w, http.StatusAccepted, map[string]any{"closed": false, "submitted": true, "receipt": receipt})
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"closed": true, "receipt": receipt})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/positions/reverse"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/positions/reverse")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			httpapi.WriteError(w, 400, "invalid reverse route")
			return true
		}
		var req HyperliquidPositionActionRequest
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
			h.handleLighterVenuePositionReverse(w, r, ctx, token, id, req)
			return true
		}
		if _, gErr := h.HL.CheckHyperliquidAccountTradingGuard(ctx, id); gErr != nil {
			h.Failure(w, gErr)
			return true
		}
		hasOwner := h.Owner(ctx)
		sessHash := h.Session
		presented := h.Presented(r, token, "hyperliquid-sign", id)

		// Leg 2 continuation (open leg after close leg already executed and returned 202 nextStepUp).
		if openPrep, ok := h.HL.Reviews.HL(h.HL.Now(), sessHash, id, HLPrepKindReverseOpen, req.PrepareID, presented, ""); ok {
			execCtx, authorized := h.Confirm(w, r, ctx, token, "hyperliquid-sign", id, presented, hasOwner && presented != "", openPrep.Review())
			if !authorized {
				return true
			}
			openRec, err := h.HL.ExecuteNativeHLOrder(execCtx, openPrep)
			if err != nil {
				h.Failure(w, err)
				return true
			}
			var closeRec trade.LiveExecReceipt
			if openPrep.CloseReceipt != nil {
				closeRec = *openPrep.CloseReceipt
			}
			httpapi.WriteJSON(w, 200, map[string]any{"reversed": openRec.Immediate, "closed": true, "closeReceipt": closeRec, "openReceipt": openRec})
			return true
		}
		closePrep, openTerms, planErr := h.HL.PreparePosition(ctx, sessHash, id, req, true, hasOwner, presented)
		if planErr != nil {
			h.Failure(w, planErr)
			return true
		}
		if req.Prepare {
			renderReview(w, closePrep.Review(), map[string]any{
				"preview": closePrep.Preview,
				"intent":  closePrep.OrderIntent,
			})
			return true
		}
		closeCtx, authorized := h.Confirm(w, r, ctx, token, "hyperliquid-sign", id, presented, hasOwner && presented != "", closePrep.Review())
		if !authorized {
			return true
		}
		closeRec, err := h.HL.ExecuteNativeHLOrder(closeCtx, closePrep)
		if err != nil {
			h.Failure(w, err)
			return true
		}

		if !closeRec.Immediate {
			httpapi.WriteJSON(w, http.StatusAccepted, map[string]any{"closed": false, "reversed": false, "submitted": true, "closeReceipt": closeRec})
			return true
		}
		openPrep, _, err := h.HL.PrepareHLOrderAction(ctx, sessHash, id, openTerms, HLPrepKindReverseOpen, 0, hasOwner, &closeRec)
		if err != nil {
			httpapi.WriteError(w, 400, fmt.Sprintf("position closed (%s), but open leg failed: %v", closeRec.VenueOrderID, err))
			return true
		}
		if !openPrep.RequiresStepUp {
			openRec, oErr := h.HL.ExecuteNativeHLOrder(ctx, openPrep)
			if oErr != nil {
				httpapi.WriteError(w, 400, fmt.Sprintf("position closed (%s), but open leg failed: %v", closeRec.VenueOrderID, oErr))
				return true
			}
			httpapi.WriteJSON(w, 200, map[string]any{"reversed": openRec.Immediate, "closed": true, "closeReceipt": closeRec, "openReceipt": openRec})
			return true
		}
		h.HL.Reviews.KeepHL(h.HL.Now(), openPrep)
		httpapi.WriteJSON(w, 202, map[string]any{
			"reversed":     false,
			"closed":       true,
			"closeReceipt": closeRec,
			"nextStepUp": map[string]any{
				"action":        "hyperliquid-sign",
				"walletId":      id,
				"bindingDigest": openPrep.BindingDigest,
				"prepareId":     openPrep.ID,
				"expiresAt":     openPrep.ExpiresAt.Unix(),
			},
		})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/positions"):
		serveHistory(w, r, h, rel, "/positions", "positions", ReadPositions)
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders"):
		serveHistory(w, r, h, rel, "/orders", "orders", ReadOpenOrders)
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/order-history"):
		serveHistory(w, r, h, rel, "/order-history", "orders", ReadOrderHistory)
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/fills"):
		serveHistory(w, r, h, rel, "/fills", "fills", ReadFills)
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/funding"):
		serveHistory(w, r, h, rel, "/funding", "funding", ReadFunding)
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/portfolio"):
		serveHistory(w, r, h, rel, "/portfolio", "periods", ReadPortfolio)
	case strings.HasPrefix(rel, "venues/") && strings.Contains(rel, "/orders/") && strings.HasSuffix(rel, "/modify"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/modify")
		parts := strings.Split(rest, "/orders/")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" || strings.Contains(parts[0], "/") || strings.Contains(parts[1], "/") {
			httpapi.WriteError(w, 400, "invalid modify route")
			return true
		}
		acctID := parts[0]
		oid, oidErr := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 64)
		if oidErr != nil || oid == 0 {
			httpapi.WriteError(w, 400, "valid numeric venue orderId required")
			return true
		}
		var req ModifyTerms
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		if strings.TrimSpace(req.VaultAddress) == "" {
			req.VaultAddress = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		isLighter, routed := h.routeVenue(w, acctID, req.VaultAddress)
		if !routed {
			return true
		}
		if isLighter {
			h.handleLighterVenueOrderModify(w, r, ctx, token, acctID, oid, req)
			return true
		}
		if _, gErr := h.HL.CheckHyperliquidAccountTradingGuard(ctx, acctID); gErr != nil {
			h.Failure(w, gErr)
			return true
		}
		hasOwner := h.Owner(ctx)
		sessHash := h.Session
		presented := h.Presented(r, token, "hyperliquid-sign", acctID)
		prepReq := req.HyperliquidTerms()
		wantFP := HLOrderRequestFingerprint(acctID, HLPrepKindModify, oid, prepReq)
		prep, ok := h.HL.Reviews.HL(h.HL.Now(), sessHash, acctID, HLPrepKindModify, req.PrepareID, presented, wantFP)
		if !ok {
			if strings.TrimSpace(req.PrepareID) != "" {
				httpapi.WriteError(w, 400, "prepared action missing or expired; prepare again")
				return true
			}
			var pErr error
			prep, _, pErr = h.HL.PrepareHLOrderAction(ctx, sessHash, acctID, prepReq, HLPrepKindModify, oid, hasOwner, nil)
			if pErr != nil {
				h.Failure(w, pErr)
				return true
			}
			h.HL.Reviews.KeepHL(h.HL.Now(), prep)
		}
		if req.Prepare {
			renderReview(w, prep.Review(), map[string]any{
				"preview": prep.Preview,
				"intent":  prep.ModifyIntent,
			})
			return true
		}
		execCtx, authorized := h.Confirm(w, r, ctx, token, "hyperliquid-sign", acctID, presented, hasOwner && presented != "", prep.Review())
		if !authorized {
			return true
		}
		res, err := h.HL.ExecutePreparedHLModify(execCtx, prep)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"modified": true, "orderId": parts[1], "result": res})
	case strings.HasPrefix(rel, "venues/") && strings.Contains(rel, "/orders/") && strings.HasSuffix(rel, "/cancel"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/cancel")
		parts := strings.Split(rest, "/orders/")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			httpapi.WriteError(w, 400, "invalid cancel route")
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
		vaultAddr := strings.TrimSpace(in.VaultAddress)
		if vaultAddr == "" {
			vaultAddr = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		if err := h.Cancel(ctx, parts[0], in.Symbol, parts[1], vaultAddr); err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, map[string]any{"cancelled": true, "orderId": parts[1]})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/approve-builder-fee"):
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/approve-builder-fee")
		var req VenueBuilderFeeApproveRequest
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return true
			}
		}
		callCtx := ctx
		if req.UseLocalWallet && h.Owner(ctx) {
			if evmID, ok := h.HL.ResolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID); ok {
				res, stepOK := h.EVM(w, r, ctx, token, rel, evmID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					return h.HL.PrepareVenueBuilderFeeApprove(pCtx, id, req)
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
		res, err := h.HL.ApproveVenueBuilderFee(callCtx, id, req)
		if err != nil {
			h.Failure(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, res)

	default:
		return false
	}
	return true
}

// Reuse a reviewed intent only in its original operation and session.
// Explicit IDs never fall back to preparing a different transaction.
func reviewAction[T interface{ Review() OrderReview }](h *VenueRoutes, w http.ResponseWriter, r *http.Request, token, id, action, presented string, owner, preview bool, prepareID, label string, lookup func() (T, bool), build func() (T, error), render func(T)) (T, context.Context, bool) {
	ctx := r.Context()
	var prep T
	var found bool
	explicit := strings.TrimSpace(prepareID) != ""
	if !preview && (explicit || presented != "") {
		prep, found = lookup()
	}
	if !found {
		if !preview && explicit {
			httpapi.WriteError(w, 400, "prepared "+label+" missing or expired; prepare again")
			return prep, ctx, false
		}
		var err error
		prep, err = build()
		if err != nil {
			h.Failure(w, err)
			return prep, ctx, false
		}
		if preview {
			render(prep)
			return prep, ctx, false
		}
	}
	auth, ok := h.Confirm(w, r, ctx, token, action, id, presented, owner && presented != "", prep.Review())
	return prep, auth, ok
}

func renderReview(w http.ResponseWriter, review OrderReview, body map[string]any) {
	body["prepareId"] = review.ID
	body["bindingDigest"] = review.Digest
	body["requiresStepUp"] = review.RequiresStepUp
	body["expiresAt"] = review.Expires.Unix()
	httpapi.WriteJSON(w, 200, body)
}
