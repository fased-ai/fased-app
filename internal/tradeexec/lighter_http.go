package tradeexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

func (h *VenueRoutes) handleLighterVenueLeverage(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidLeverageRequest) {
	hasOwner := h.Owner(ctx)
	sessHash := h.Session
	presented := h.Presented(r, token, "lighter-sign", id)

	if req.Prepare {
		prep, err := h.LT.PrepareLighterLeverageAction(ctx, sessHash, id, req, hasOwner)
		if err != nil {
			h.Failure(w, err)
			return
		}
		h.LT.Reviews.KeepLighter(h.LT.Now(), prep)
		renderReview(w, prep.Review(), map[string]any{
			"intent": prep.LeverageIntent,
		})
		return
	}
	rec, gErr := h.LT.CheckLighterAccountTradingGuard(ctx, id)
	if gErr != nil {
		h.Failure(w, gErr)
		return
	}
	wantFP := LighterLeverageKey(rec, req)
	prep, ok := h.LT.Reviews.Lighter(h.LT.Now(), sessHash, id, LTPrepKindLeverage, req.PrepareID, presented, wantFP)
	if !ok {
		if strings.TrimSpace(req.PrepareID) != "" {
			httpapi.WriteError(w, 400, "prepared action missing or expired; prepare again")
			return
		}
		var pErr error
		prep, pErr = h.LT.PrepareLighterLeverageAction(ctx, sessHash, id, req, hasOwner)
		if pErr != nil {
			h.Failure(w, pErr)
			return
		}
		h.LT.Reviews.KeepLighter(h.LT.Now(), prep)
	}
	execCtx, authorized := h.Confirm(w, r, ctx, token, "lighter-sign", id, presented, hasOwner, prep.Review())
	if !authorized {
		return
	}
	res, err := h.LT.ExecutePreparedLighterLeverage(execCtx, prep)
	if err != nil {
		h.Failure(w, err)
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{
		"updated":  true,
		"symbol":   prep.LeverageIntent.Asset,
		"leverage": prep.LeverageIntent.Leverage,
		"isCross":  prep.IsCross(),
		"result":   res,
	})
}

func (h *VenueRoutes) handleLighterVenueIsolatedMargin(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidIsolatedMarginRequest) {
	hasOwner := h.Owner(ctx)
	sessHash := h.Session
	presented := h.Presented(r, token, "lighter-sign", id)

	execPrep, execCtx, authorized := reviewAction(h, w, r, token, id, "lighter-sign", presented, hasOwner, req.Prepare, req.PrepareID, "isolated margin action",
		func() (*LighterAction, bool) {
			return h.LT.Reviews.Lighter(h.LT.Now(), sessHash, id, LTPrepKindMargin, req.PrepareID, presented, "")
		},
		func() (*LighterAction, error) {
			prep, err := h.LT.PrepareLighterMarginAction(ctx, sessHash, id, req, hasOwner)
			if err == nil {
				h.LT.Reviews.KeepLighter(h.LT.Now(), prep)
			}
			return prep, err
		},
		func(prep *LighterAction) {
			renderReview(w, prep.Review(), map[string]any{
				"intent": prep.MarginIntent,
			})
		})
	if !authorized {
		return
	}
	res, err := h.LT.ExecutePreparedLighterMargin(execCtx, execPrep)
	if err != nil {
		h.Failure(w, err)
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{"updated": true, "result": res})
}

func (h *VenueRoutes) handleLighterVenueOrderPrepare(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req OrderTerms) {
	prep, err := h.LT.PrepareLighterOrderAction(ctx, h.Session, id, req, LTPrepKindOrder, h.Owner(ctx), 0, nil)
	if err != nil {
		h.Failure(w, err)
		return
	}
	h.LT.Reviews.KeepLighter(h.LT.Now(), prep)
	renderReview(w, prep.Review(), map[string]any{
		"preview": prep.Preview,
		"intent":  prep.OrderIntent,
	})
}

func (h *VenueRoutes) handleLighterVenueOrderConfirm(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id, prepareID string) {
	if _, gErr := h.LT.CheckLighterAccountTradingGuard(ctx, id); gErr != nil {
		h.Failure(w, gErr)
		return
	}
	sessHash := h.Session
	prep, ok := h.LT.Reviews.Lighter(h.LT.Now(), sessHash, id, LTPrepKindOrder, prepareID, "", "")
	if !ok {
		httpapi.WriteError(w, 400, "prepared order missing or expired; prepare again")
		return
	}
	execCtx, authorized := h.Confirm(w, r, ctx, token, "lighter-sign", id, strings.TrimSpace(r.Header.Get(h.ProofHeader)), h.Owner(ctx) && strings.TrimSpace(r.Header.Get(h.ProofHeader)) != "", prep.Review())
	if !authorized {
		return
	}
	receipt, err := h.LT.ExecuteNativeLighterOrder(execCtx, prep)
	if err != nil {
		h.Failure(w, err)
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{"submitted": true, "receipt": receipt})
}

func (h *VenueRoutes) handleLighterVenueOrderModify(w http.ResponseWriter, r *http.Request, ctx context.Context, token, acctID string, oid uint64, req ModifyTerms) {
	if _, gErr := h.LT.CheckLighterAccountTradingGuard(ctx, acctID); gErr != nil {
		h.Failure(w, gErr)
		return
	}
	hasOwner := h.Owner(ctx)
	sessHash := h.Session
	presented := h.Presented(r, token, "lighter-sign", acctID)
	wantFP := LighterModifyKey(acctID, int64(oid), req)
	prep, ok := h.LT.Reviews.Lighter(h.LT.Now(), sessHash, acctID, LTPrepKindModify, req.PrepareID, presented, wantFP)
	if !ok {
		if strings.TrimSpace(req.PrepareID) != "" {
			httpapi.WriteError(w, 400, "prepared action missing or expired; prepare again")
			return
		}
		var pErr error
		prep, pErr = h.LT.PrepareLighterModifyAction(ctx, sessHash, acctID, int64(oid), req, hasOwner)
		if pErr != nil {
			h.Failure(w, pErr)
			return
		}
		h.LT.Reviews.KeepLighter(h.LT.Now(), prep)
	}
	if req.Prepare {
		renderReview(w, prep.Review(), map[string]any{
			"preview": prep.Preview,
			"intent":  prep.ModifyIntent,
		})
		return
	}
	execCtx, authorized := h.Confirm(w, r, ctx, token, "lighter-sign", acctID, presented, hasOwner && presented != "", prep.Review())
	if !authorized {
		return
	}
	res, err := h.LT.ExecutePreparedLighterModify(execCtx, prep)
	if err != nil {
		h.Failure(w, err)
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{"modified": true, "orderId": strconv.FormatUint(oid, 10), "result": res})
}

func (h *VenueRoutes) handleLighterVenueBatchOrders(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req OrderBatch) {
	hasOwner := h.Owner(ctx)
	sessHash := h.Session
	presented := h.Presented(r, token, "lighter-sign", id)

	execPrep, execCtx, authorized := reviewAction(h, w, r, token, id, "lighter-sign", presented, hasOwner, req.Prepare, req.PrepareID, "batch action",
		func() (*LighterAction, bool) { return h.LT.BatchReview(sessHash, id, req, presented) },
		func() (*LighterAction, error) {
			prep, err := h.LT.PrepareLighterBatchOrderAction(ctx, sessHash, id, req, hasOwner)
			if err == nil {
				h.LT.Reviews.KeepLighter(h.LT.Now(), prep)
			}
			return prep, err
		},
		func(prep *LighterAction) {
			var intent any = prep.OrderIntent
			if prep.GroupedIntent != nil {
				intent = prep.GroupedIntent
			} else if len(prep.BatchIntents) > 0 {
				intent = prep.BatchIntents
			}
			renderReview(w, prep.Review(), map[string]any{
				"preview": prep.Preview,
				"intent":  intent,
			})
		})
	if !authorized {
		return
	}
	res, err := h.LT.ExecuteNativeLighterBatch(execCtx, execPrep)
	if err != nil {
		h.Failure(w, err)
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{"submitted": true, "result": res})
}

func (h *VenueRoutes) handleLighterVenueTwapOrder(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req TWAPTerms) {
	hasOwner := h.Owner(ctx)
	sessHash := h.Session
	presented := h.Presented(r, token, "lighter-sign", id)

	execPrep, execCtx, authorized := reviewAction(h, w, r, token, id, "lighter-sign", presented, hasOwner, req.Prepare, req.PrepareID, "TWAP order",
		func() (*LighterAction, bool) {
			return h.LT.Reviews.Lighter(h.LT.Now(), sessHash, id, LTPrepKindTwapOrder, req.PrepareID, presented, "")
		},
		func() (*LighterAction, error) {
			prep, err := h.LT.PrepareTWAP(ctx, sessHash, id, req, hasOwner)
			if err == nil {
				h.LT.Reviews.KeepLighter(h.LT.Now(), prep)
			}
			return prep, err
		},
		func(prep *LighterAction) {
			renderReview(w, prep.Review(), map[string]any{
				"preview": prep.Preview,
				"intent":  prep.OrderIntent,
			})
		})
	if !authorized {
		return
	}
	rec, err := h.LT.ExecuteNativeLighterOrder(execCtx, execPrep)
	if err != nil {
		h.Failure(w, err)
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{"submitted": true, "result": rec})
}

func (h *VenueRoutes) handleLighterVenuePositionClose(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidPositionActionRequest) {
	if _, gErr := h.LT.CheckLighterAccountTradingGuard(ctx, id); gErr != nil {
		h.Failure(w, gErr)
		return
	}
	hasOwner := h.Owner(ctx)
	sessHash := h.Session
	presented := h.Presented(r, token, "lighter-sign", id)
	prep, _, planErr := h.LT.PreparePosition(ctx, sessHash, id, req, false, hasOwner, presented)
	if planErr != nil {
		h.Failure(w, planErr)
		return
	}
	if req.Prepare {
		renderReview(w, prep.Review(), map[string]any{
			"preview": prep.Preview,
			"intent":  prep.OrderIntent,
		})
		return
	}
	execCtx, authorized := h.Confirm(w, r, ctx, token, "lighter-sign", id, presented, hasOwner && presented != "", prep.Review())
	if !authorized {
		return
	}
	receipt, err := h.LT.ExecuteNativeLighterOrder(execCtx, prep)
	if err != nil {
		h.Failure(w, err)
		return
	}
	if !receipt.Immediate {
		httpapi.WriteJSON(w, http.StatusAccepted, map[string]any{"closed": false, "submitted": true, "receipt": receipt})
		return
	}
	httpapi.WriteJSON(w, 200, map[string]any{"closed": true, "receipt": receipt})
}

func (h *VenueRoutes) handleLighterVenuePositionReverse(w http.ResponseWriter, r *http.Request, ctx context.Context, token, id string, req HyperliquidPositionActionRequest) {
	if _, gErr := h.LT.CheckLighterAccountTradingGuard(ctx, id); gErr != nil {
		h.Failure(w, gErr)
		return
	}
	hasOwner := h.Owner(ctx)
	sessHash := h.Session
	presented := h.Presented(r, token, "lighter-sign", id)

	// Leg 2 continuation (open leg after close leg already returned 202 nextStepUp).
	if openPrep, ok := h.LT.Reviews.Lighter(h.LT.Now(), sessHash, id, LTPrepKindReverseOpen, req.PrepareID, presented, ""); ok {
		execCtx, authorized := h.Confirm(w, r, ctx, token, "lighter-sign", id, presented, hasOwner && presented != "", openPrep.Review())
		if !authorized {
			return
		}
		openRec, err := h.LT.ExecuteNativeLighterOrder(execCtx, openPrep)
		if err != nil {
			h.Failure(w, err)
			return
		}
		var closeRec trade.LiveExecReceipt
		if openPrep.CloseReceipt != nil {
			closeRec = *openPrep.CloseReceipt
		}
		httpapi.WriteJSON(w, 200, map[string]any{"reversed": openRec.Immediate, "closed": true, "closeReceipt": closeRec, "openReceipt": openRec})
		return
	}

	closePrep, openTerms, planErr := h.LT.PreparePosition(ctx, sessHash, id, req, true, hasOwner, presented)
	if planErr != nil {
		h.Failure(w, planErr)
		return
	}
	if req.Prepare {
		renderReview(w, closePrep.Review(), map[string]any{
			"preview": closePrep.Preview,
			"intent":  closePrep.OrderIntent,
		})
		return
	}
	closeCtx, authorized := h.Confirm(w, r, ctx, token, "lighter-sign", id, presented, hasOwner && presented != "", closePrep.Review())
	if !authorized {
		return
	}
	closeRec, err := h.LT.ExecuteNativeLighterOrder(closeCtx, closePrep)
	if err != nil {
		h.Failure(w, err)
		return
	}

	if !closeRec.Immediate {
		httpapi.WriteJSON(w, http.StatusAccepted, map[string]any{"closed": false, "reversed": false, "submitted": true, "closeReceipt": closeRec})
		return
	}
	openPrep, err := h.LT.PrepareLighterOrderAction(ctx, sessHash, id, openTerms, LTPrepKindReverseOpen, hasOwner, 0, &closeRec)
	if err != nil {
		httpapi.WriteError(w, 400, fmt.Sprintf("position closed (%s), but open leg failed: %v", closeRec.VenueOrderID, err))
		return
	}
	if !openPrep.RequiresStepUp {
		openRec, oErr := h.LT.ExecuteNativeLighterOrder(ctx, openPrep)
		if oErr != nil {
			httpapi.WriteError(w, 400, fmt.Sprintf("position closed (%s), but open leg failed: %v", closeRec.VenueOrderID, oErr))
			return
		}
		httpapi.WriteJSON(w, 200, map[string]any{"reversed": openRec.Immediate, "closed": true, "closeReceipt": closeRec, "openReceipt": openRec})
		return
	}
	h.LT.Reviews.KeepLighter(h.LT.Now(), openPrep)
	httpapi.WriteJSON(w, 202, map[string]any{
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

func (h *VenueRoutes) handleLighterVenueRoute(w http.ResponseWriter, r *http.Request, token, rel string) bool {
	ctx := r.Context()

	// 1. Public L1 address -> Lighter account index lookup for onboarding.
	if rel == "venues/lighter/lookup" {
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		l1Addr := strings.TrimSpace(r.URL.Query().Get("l1Address"))
		network := strings.TrimSpace(r.URL.Query().Get("network"))
		res, err := h.LT.FetchLighterAccountsByL1Address(ctx, network, l1Addr)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, res)
		return true
	}

	if !strings.HasPrefix(rel, "venues/") {
		return false
	}
	tail := strings.TrimPrefix(rel, "venues/")
	parts := strings.Split(tail, "/")
	if len(parts) != 3 || parts[1] != "lighter" || strings.TrimSpace(parts[0]) == "" {
		return false
	}
	id := parts[0]
	action := parts[2]

	switch action {
	case "nonce":
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		status, err := h.LT.GetLighterNonceAndKeyStatus(ctx, id)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, status)
		return true

	case "account-limits":
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		res, err := h.LT.FetchLighterAccountLimits(ctx, id)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, res)
		return true

	case "account-tier":
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		var req LighterChangeTierRequest
		if r.Body != nil {
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
				return true
			}
		}
		res, err := h.LT.ChangeLighterAccountTier(ctx, id, req.Tier)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 200, res)
		return true

	case "auth-token":
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, false) {
			return true
		}
		var req struct {
			DeadlineUnixSec int64 `json:"deadlineUnixSec,omitempty"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
		}
		rec, err := h.LT.Accounts.Lookup(id)
		if err != nil || rec.AccountType != "lighter_api" {
			httpapi.WriteError(w, 404, "Lighter API wallet not found")
			return true
		}
		cs, err := h.LT.CustodyBackend()
		if err != nil || cs == nil {
			httpapi.WriteError(w, 503, "custody signer unavailable")
			return true
		}
		tok, err := h.LT.SignAccountToken(ctx, cs, rec, req.DeadlineUnixSec)
		if err != nil {
			h.CustodyError(w, err)
			return true
		}
		httpapi.WriteJSON(w, 200, tok)
		return true

	case "register-key":
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		var req LighterRegisterKeyRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		rec, err := h.LT.Accounts.Lookup(id)
		if err != nil || rec.AccountType != "lighter_api" {
			httpapi.WriteError(w, 404, "Lighter API wallet not found")
			return true
		}
		if !rec.CustodyV2Managed {
			httpapi.WriteError(w, 400, "Lighter account has no sealed ECgFp5 key in vault")
			return true
		}

		if strings.TrimSpace(req.L1Sig) != "" {
			h.completeLighterAccount(w, ctx, rec, h.Session, req.PrepareID, "change_pubkey", req.L1Sig)
			return true
		}
		h.signLighterAccount(w, r, token, "lighter:register-key:"+rec.ID, rec.ID, req, func(prepCtx context.Context) (string, func(context.Context) (any, error), error) {
			return h.LT.PrepareRegister(prepCtx, rec, req, h.Session)
		})
		return true

	case "approve-integrator":
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "method not allowed")
			return true
		}
		if !h.Mutation(w, r, token, true) {
			return true
		}
		var req LighterApproveIntegratorRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		rec, err := h.LT.Accounts.Lookup(id)
		if err != nil || rec.AccountType != "lighter_api" {
			httpapi.WriteError(w, 404, "Lighter API wallet not found")
			return true
		}
		if !rec.CustodyV2Managed {
			httpapi.WriteError(w, 400, "Lighter account has no sealed ECgFp5 key in vault")
			return true
		}

		if strings.TrimSpace(req.L1Sig) != "" {
			h.completeLighterAccount(w, ctx, rec, h.Session, req.PrepareID, "approve_integrator", req.L1Sig)
			return true
		}
		h.signLighterAccount(w, r, token, "lighter:approve-integrator:"+rec.ID, rec.ID, req, func(prepCtx context.Context) (string, func(context.Context) (any, error), error) {
			return h.LT.PrepareIntegrator(prepCtx, rec, req, h.Session)
		})
		return true

	default:
		return false
	}
}

// Keep the exact nonce and expiry across the owner challenge. Use the same
// session-scoped, single-use review cache as native Lighter orders.
func (h *VenueRoutes) signLighterAccount(w http.ResponseWriter, r *http.Request, token, kind, id string, req any, prepare func(context.Context) (string, func(context.Context) (any, error), error)) {
	ctx := r.Context()
	owner := h.Owner(ctx)
	payload, err := json.Marshal(req)
	if err != nil {
		httpapi.WriteError(w, 400, "invalid Lighter request")
		return
	}
	fp := Fingerprint(kind, string(payload))
	var action *LighterAction
	if owner {
		action, _ = h.LT.Reviews.Lighter(h.LT.Now(), h.Session, id, kind, "", "", fp)
	}
	if action == nil {
		digest, exec, err := prepare(ctx)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return
		}
		action = &LighterAction{ID: PrepareID("ltp_"), SessionHash: h.Session, AccountID: id, Kind: kind, RequestFingerprint: fp, BindingDigest: digest, ExpiresAt: h.LT.Now().Add(lighterPreparedExecTTL), accountExec: exec}
		if owner {
			h.LT.Reviews.KeepLighter(h.LT.Now(), action)
		}
	}
	if owner {
		auth, ok := h.AuthorizeBound(w, r, token, "lighter-sign", id, action.BindingDigest)
		if !ok {
			return
		}
		ctx, err = h.LT.Reviews.BindOrder(auth, h.LT.Now(), action.Review())
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return
		}
	}
	res, err := action.accountExec(ctx)
	h.lighterAccountResult(w, res, err, true)
}

func (h *VenueRoutes) completeLighterAccount(w http.ResponseWriter, ctx context.Context, rec tradeaccounts.Record, session, id, kind, sig string) {
	res, err := h.LT.CompleteAccount(ctx, rec, session, id, kind, sig)
	h.lighterAccountResult(w, res, err, false)
}

func (h *VenueRoutes) lighterAccountResult(w http.ResponseWriter, res any, err error, local bool) {
	var upstream LighterUpstreamError
	switch {
	case err == nil:
		httpapi.WriteJSON(w, 200, res)
	case errors.Is(err, trade.ErrExecutionUncertain):
		httpapi.WriteError(w, 409, "Lighter submission uncertain, reconcile account before retry")
	case errors.Is(err, ErrLighterSubmitted):
		httpapi.WriteError(w, 409, ErrLighterSubmitted.Error())
	case errors.As(err, &upstream):
		httpapi.WriteError(w, 502, upstream.Error())
	case local:
		h.CustodyError(w, err)
	default:
		httpapi.WriteError(w, 400, err.Error())
	}
}
