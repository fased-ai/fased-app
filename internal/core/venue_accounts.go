package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

type VenueAccountPolicy = tradeaccounts.VenueAccountPolicy

type VenueAccountPublic = tradeaccounts.VenueAccountPublic

type venueAccountRecord = tradeaccounts.Record

func (s *Store) venueMutationKeys(ctx context.Context, target venueAccountRecord) (tradeexec.AccountKeys, error) {
	if target.CustodyV2Managed {
		cs, err := s.execution.CustodyBackend()
		if err != nil {
			return nil, err
		}
		if err := target.CheckSigner(ctx, cs); err != nil {
			return nil, err
		}
	}
	keys, _, err := tradeexec.KeysFor(&s.hl, &s.lt, target)
	return keys, err
}

func (s *Store) UpdateVenueAccountPolicy(ctx context.Context, target venueAccountRecord, pol VenueAccountPolicy, builderApproved *bool, name *string) (VenueAccountPublic, error) {
	keys, err := s.venueMutationKeys(ctx, target)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	return s.accounts.Policy(target, pol, builderApproved, name, func(norm VenueAccountPolicy) error { return keys.SyncPolicy(ctx, target, norm) })
}

func (s *Store) recoverVenueAccounts(ctx context.Context, id string) error {
	return s.accounts.Recover(ctx, id, s.accountCustody)
}

// A retry may settle an interrupted operation. Never consume the same
// request as authorization for another write against the recovered record.
func (h *HTTPHandler) lookupVenueMutation(w http.ResponseWriter, r *http.Request, id string) (venueAccountRecord, bool) {
	ctx := r.Context()
	rec, err := h.store.accounts.Lookup(id)
	if errors.Is(err, tradeaccounts.ErrPending) {
		if e := h.store.recoverVenueAccounts(ctx, id); e != nil {
			writeError(w, http.StatusConflict, tradeaccounts.ErrPending.Error())
		} else {
			h.store.hl.InvalidateHyperliquidPinnedVault(id)
			writeError(w, http.StatusConflict, "account reconciled, reload before making another change")
		}
		return venueAccountRecord{}, false
	}
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return venueAccountRecord{}, false
	}
	return rec, true
}

func (h *HTTPHandler) venueMutationTarget(w http.ResponseWriter, r *http.Request, token, id string) (venueAccountRecord, context.Context, bool) {
	ctx := r.Context()
	rec, ok := h.lookupVenueMutation(w, r, id)
	if !ok {
		return venueAccountRecord{}, ctx, false
	}
	if rec.CustodyV2Managed && h.hasAnyOwnerAuth(ctx) {
		_, action, err := tradeexec.KeysFor(&h.store.hl, &h.store.lt, rec)
		if err != nil {
			writeError(w, 400, err.Error())
			return venueAccountRecord{}, ctx, false
		}
		auth, ok := h.requireStepUpCtx(w, r, token, action, id)
		return rec, auth, ok
	}
	return rec, ctx, true
}

func (s *Store) deleteVenueAccount(ctx context.Context, target venueAccountRecord) error {
	keys, err := s.venueMutationKeys(ctx, target)
	if err != nil {
		return err
	}
	err = s.accounts.Remove(target, func() error { return keys.RemoveKey(ctx, target) })
	if err == nil {
		s.hl.InvalidateHyperliquidPinnedVault(target.ID)
	}
	return err
}

func (s *Store) TestVenueAccountConnection(ctx context.Context, id string) (VenueAccountPublic, tradeaccounts.ConnectionProbeResult, error) {
	return s.accounts.Probe(ctx, id, func(ctx context.Context, rec venueAccountRecord) (VenueAccountPublic, error) {
		return tradeexec.ProbeBalance(ctx, &s.hl, &s.lt, rec)
	}, s.lt.ProbeToken)
}

func (s *Store) FetchVenueAccountFills(ctx context.Context, id string) ([]hyperliquid.UserFill, error) {
	return tradeexec.ReadFills(ctx, &s.hl, &s.lt, id, "")
}

func (h *HTTPHandler) handleVenueAccountsAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	routes := tradeexec.VenueRoutes{
		HL: &h.store.hl, LT: &h.store.lt, Session: tokenHash(token), ProofHeader: stepUpHeaderName,
		Mutation: h.v2Mutation, Owner: h.hasAnyOwnerAuth, Presented: h.presentedStepUpDigest,
		Authorize: h.requireStepUpCtx, AuthorizeBound: h.requireStepUpCtxBound, Confirm: h.confirmVenueReview,
		EVM:     h.executeBoundEVMSign,
		Failure: writeVenueError, CustodyError: writeCustodyError, Cancel: h.store.orderChanges().CancelAccount,
	}
	if routes.Handle(w, r, token, rel) {
		return
	}
	ctx := r.Context()
	accountPath, venue := strings.CutPrefix(rel, "venues/")
	id, op, _ := strings.Cut(accountPath, "/")
	hasAccount := venue && strings.TrimSpace(id) != ""
	switch {
	case rel == "venues":
		switch r.Method {
		case http.MethodGet:
			list, err := h.store.accounts.List()
			if err != nil {
				writeError(w, 500, "venue accounts unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"accounts": list, "count": len(list)})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			created, err, handled := tradeexec.EnrollHTTP(w, r, &h.store.hl, &h.store.lt, func(action, scope string) (context.Context, bool) {
				if !h.hasAnyOwnerAuth(ctx) {
					return ctx, true
				}
				return h.requireStepUpCtx(w, r, token, action, scope)
			})
			if handled {
				return
			}
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			approvePayload := h.store.hl.BuilderPayload(created)
			writeJSON(w, 201, map[string]any{"account": created, "approveBuilderFeePayload": approvePayload})
		default:
			writeError(w, 405, "method not allowed")
		}
	case rel == "bridge/hyperliquid/quote", rel == "bridge/hyperliquid/prepare":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		var response any
		var err error
		if rel == "bridge/hyperliquid/quote" {
			var req walletsvc.HyperliquidBridgeQuoteRequest
			if !h.decodeMutation(w, r, token, false, 16*1024, &req) {
				return
			}
			response, err = h.store.funds.QuoteHyperliquidBridge(ctx, req)
		} else {
			var req walletsvc.HyperliquidBridgePrepareRequest
			if !h.decodeMutation(w, r, token, true, 16*1024, &req) {
				return
			}
			var review custody.WalletReview
			review, err = h.store.funds.PrepareHyperliquidBridgeDeposit(ctx, req)
			response = map[string]any{"review": review}
		}
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, response)
	case hasAccount && op == "balance":
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		vaultAddr := strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		acct, err := tradeexec.ReadBalance(ctx, &h.store.hl, &h.store.lt, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"account": acct})
	case hasAccount && op == "test":
		if !h.walletMethod(w, r, token, http.MethodPost, false) {
			return
		}
		acct, probe, err := h.store.TestVenueAccountConnection(ctx, id)
		response := map[string]any{"account": acct, "probe": probe}
		if err != nil {
			response["error"] = err.Error()
		}
		writeJSON(w, 200, response)
	case hasAccount && op == "live-trading":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !h.decodeMutation(w, r, token, true, 4*1024, &in) {
			return
		}
		rec, ok := h.lookupVenueMutation(w, r, id)
		if !ok {
			return
		}
		h.store.mainnetMu.Lock()
		defer h.store.mainnetMu.Unlock()
		var access walletsvc.MainnetAccess
		var confirm func() error
		if in.Enabled && rec.Network == "mainnet" {
			authCtx, ok := h.mainnetProof(w, r, token, true)
			if !ok {
				return
			}
			svc, err := h.store.custodyBackend()
			if err != nil || svc == nil {
				writeError(w, 503, "custody signer unavailable")
				return
			}
			sec, current, err := h.store.mainnetStatus(authCtx, svc, nil)
			access = current
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			if sec.MainnetLiveForbidden {
				writeError(w, 403, "mainnet custody signing is locked by --forbid-mainnet-custody")
				return
			}
			if !rec.CustodyV2Managed {
				writeCustodyError(w, custody.ErrPolicyDenied)
				return
			}
			if err := rec.CheckSigner(authCtx, svc); err != nil {
				writeCustodyError(w, err)
				return
			}
			confirm = func() error {
				if err := authCtx.Err(); err != nil || sec.MainnetLiveEnabled {
					return err
				}
				sec, access, err = h.store.mainnetStatus(authCtx, svc, &in.Enabled)
				if err == nil && (!sec.MainnetLiveEnabled || sec.MainnetLiveForbidden) {
					return custody.ErrPolicyDenied
				}
				return err
			}
		}
		updated, uErr := h.store.accounts.SetLive(rec.VenueAccountPublic, in.Enabled, confirm)
		if uErr != nil {
			if errors.Is(uErr, tradeaccounts.ErrPending) {
				writeError(w, http.StatusConflict, tradeaccounts.ErrPending.Error())
				return
			}
			writeCustodyError(w, uErr)
			return
		}
		if confirm == nil {
			access = walletsvc.Mainnet(custody.SecurityStatus{}, false, h.store.forbidLiveCustody)
			if svc, err := h.store.custodyBackend(); err == nil {
				if _, current, e := h.store.mainnetStatus(ctx, svc, nil); e == nil {
					access = current
				}
			}
		}
		h.store.RecordSecurityAudit(ctx, "security.venue_live_trading.updated", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("account=%s enabled=%t", id, in.Enabled))
		writeJSON(w, 200, struct {
			walletsvc.MainnetAccess
			Account VenueAccountPublic `json:"account"`
		}{access, updated})
	case hasAccount && op == "":
		var in struct {
			Name               *string             `json:"name,omitempty"`
			Label              *string             `json:"label,omitempty"`
			Policy             *VenueAccountPolicy `json:"policy,omitempty"`
			BuilderFeeApproved *bool               `json:"builderFeeApproved,omitempty"`
		}
		if r.Method == http.MethodPatch {
			if !h.decodeMutation(w, r, token, true, 16*1024, &in) {
				return
			}
			if in.BuilderFeeApproved != nil {
				writeError(w, 400, "verify builder approval through Hyperliquid")
				return
			}
			in.Name = cmp.Or(in.Name, in.Label)
			// Label-only rename: no custody step-up required (exact parity with Solana & EVM wallet rename).
			if in.Policy == nil {
				if in.Name == nil {
					writeError(w, 400, "policy or name update required")
					return
				}
				updated, err := h.store.accounts.Rename(id, *in.Name)
				if err != nil {
					status := 400
					if strings.Contains(strings.ToLower(err.Error()), "not found") {
						status = 404
					}
					writeError(w, status, err.Error())
					return
				}
				writeJSON(w, 200, map[string]any{"account": updated})
				return
			}
		} else if !h.walletMethod(w, r, token, http.MethodDelete, false) {
			return
		}
		rec, callCtx, ok := h.venueMutationTarget(w, r, token, id)
		if !ok {
			return
		}
		if r.Method == http.MethodDelete {
			if err := h.store.deleteVenueAccount(callCtx, rec); err != nil {
				writeError(w, 404, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
			return
		}
		updated, err := h.store.UpdateVenueAccountPolicy(callCtx, rec, *cmp.Or(in.Policy, &rec.Policy), nil, in.Name)
		if err != nil {
			if errors.Is(err, custody.ErrOwnerAuthRequired) || errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrProtectedKEKUnavailable) {
				writeCustodyError(w, err)
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"account": updated})
	default:
		writeError(w, 404, "not found")
	}
}
