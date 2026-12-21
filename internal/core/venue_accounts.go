package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

type VenueAccountPolicy = tradeaccounts.VenueAccountPolicy

type VenueAccountPublic = tradeaccounts.VenueAccountPublic

type venueAccountRecord = tradeaccounts.Record

func (s *Store) checkVenueSigner(ctx context.Context, target venueAccountRecord) error {
	if !target.CustodyV2Managed {
		return nil
	}
	cs, err := s.execution.CustodyBackend()
	if err != nil {
		return err
	}
	return target.CheckSigner(ctx, cs)
}

func (s *Store) UpdateVenueAccountPolicy(ctx context.Context, target venueAccountRecord, pol VenueAccountPolicy, builderApproved *bool, name *string) (VenueAccountPublic, error) {
	if err := s.checkVenueSigner(ctx, target); err != nil {
		return VenueAccountPublic{}, err
	}
	keys, _, err := tradeexec.KeysFor(&s.hl, &s.lt, target)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	return s.accounts.Policy(target, pol, builderApproved, name, func(norm VenueAccountPolicy) error { return keys.SyncPolicy(ctx, target, norm) })
}

func (s *Store) recoverVenueAccounts(ctx context.Context, id string) error {
	return s.accounts.Recover(ctx, id, func() (tradeaccounts.PublicCustody, error) { return s.execution.CustodyBackend() })
}

// A retry may settle an interrupted operation. Never consume the same
// request as authorization for another write against the recovered record.
func (h *HTTPHandler) venueMutationTarget(w http.ResponseWriter, r *http.Request, token, id string) (venueAccountRecord, context.Context, bool) {
	ctx := r.Context()
	rec, err := h.store.accounts.Lookup(id)
	if errors.Is(err, tradeaccounts.ErrPending) {
		if e := h.store.recoverVenueAccounts(ctx, id); e != nil {
			writeError(w, http.StatusConflict, tradeaccounts.ErrPending.Error())
		} else {
			h.store.hl.InvalidateHyperliquidPinnedVault(id)
			writeError(w, http.StatusConflict, "account reconciled, reload before making another change")
		}
		return venueAccountRecord{}, ctx, false
	}
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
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

func (s *Store) DeleteVenueAccount(ctx context.Context, id string) error {
	target, err := s.accounts.Lookup(id)
	if err != nil {
		return err
	}
	return s.deleteVenueAccount(ctx, target)
}

func (s *Store) deleteVenueAccount(ctx context.Context, target venueAccountRecord) error {
	if err := s.checkVenueSigner(ctx, target); err != nil {
		return err
	}
	keys, _, err := tradeexec.KeysFor(&s.hl, &s.lt, target)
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

func (s *Store) CancelVenueAccountOrderForVault(ctx context.Context, id, symbol, orderID, vaultAddr string) error {
	return s.orderChanges().CancelAccount(ctx, &s.hl, &s.lt, id, symbol, orderID, vaultAddr)
}

func (h *HTTPHandler) handleVenueAccountsAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	routes := tradeexec.VenueRoutes{
		HL: &h.store.hl, LT: &h.store.lt, Session: tokenHash(token), ProofHeader: stepUpHeaderName,
		Mutation: h.v2Mutation, Owner: h.hasAnyOwnerAuth, Presented: h.presentedStepUpDigest,
		Authorize: h.requireStepUpCtx, AuthorizeBound: h.requireStepUpCtxBound, Confirm: h.confirmVenueReview,
		EVM: h.executeBoundEVMSign, LighterSign: h.executeBoundLighterSign,
		Failure: writeHyperliquidExecError, CustodyError: writeCustodyError, Cancel: h.store.CancelVenueAccountOrderForVault,
	}
	if routes.Handle(w, r, token, rel) {
		return
	}
	ctx := r.Context()
	vaultAddr := strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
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
	case rel == "bridge/hyperliquid/quote":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req walletsvc.HyperliquidBridgeQuoteRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		quote, err := h.store.funds.QuoteHyperliquidBridge(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, quote)
	case rel == "bridge/hyperliquid/prepare":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req walletsvc.HyperliquidBridgePrepareRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		rev, err := h.store.funds.PrepareHyperliquidBridgeDeposit(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/balance"):
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/balance")
		acct, err := tradeexec.ReadBalance(ctx, &h.store.hl, &h.store.lt, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"account": acct})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/test"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/test")
		acct, probe, err := h.store.TestVenueAccountConnection(ctx, id)
		if err != nil {
			writeJSON(w, 200, map[string]any{"account": acct, "probe": probe, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"account": acct, "probe": probe})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/live-trading"):
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/live-trading")
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		rec, rErr := h.store.accounts.Lookup(id)
		if rErr != nil {
			writeError(w, 404, "venue account not found")
			return
		}
		isTestnet := strings.EqualFold(strings.TrimSpace(rec.Network), "testnet")
		h.store.custodyMu.Lock()
		forbidCore := h.store.forbidLiveCustody
		h.store.custodyMu.Unlock()
		if in.Enabled && !isTestnet {
			if forbidCore {
				writeError(w, 403, "mainnet custody execution is locked by --forbid-live-custody")
				return
			}
			authCtx, stepOK := h.requireStepUpCtx(w, r, token, "custody-mainnet-toggle", "*")
			if !stepOK {
				return
			}
			if svc, cErr := h.store.custodyBackend(); cErr == nil && svc != nil {
				sec, sErr := svc.SecurityStatus(authCtx)
				if sErr != nil {
					writeCustodyError(w, sErr)
					return
				}
				if sec.MainnetLiveForbidden {
					writeError(w, 403, "mainnet custody signing is locked by --forbid-mainnet-custody")
					return
				}
				if !sec.MainnetLiveEnabled {
					sec, sErr = svc.SetMainnetLiveEnabled(authCtx, true, "owner")
					if sErr != nil {
						writeCustodyError(w, sErr)
						return
					}
				}
				h.store.setCachedSignerMainnetLive(sec.MainnetLiveEnabled && !sec.MainnetLiveForbidden)
			}
		}
		updated, uErr := h.store.accounts.SetLive(rec.VenueAccountPublic, in.Enabled)
		if uErr != nil {
			writeError(w, 400, uErr.Error())
			return
		}
		var (
			mainnetEnabled   = !forbidCore && h.store.liveCustodyEnabled()
			mainnetForbidden = forbidCore
			mainnetSource    = "disabled"
		)
		if svc, cErr := h.store.custodyBackend(); cErr == nil && svc != nil {
			if sec, sErr := svc.SecurityStatus(ctx); sErr == nil {
				mainnetForbidden = forbidCore || sec.MainnetLiveForbidden
				mainnetSource = sec.MainnetLiveSource
				mainnetEnabled = !mainnetForbidden && h.store.liveCustodyEnabled()
			}
		}
		if mainnetForbidden {
			mainnetSource = "forbidden"
		}
		h.store.RecordSecurityAudit(ctx, "security.venue_live_trading.updated", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("account=%s enabled=%t", id, in.Enabled))
		writeJSON(w, 200, map[string]any{
			"account":              updated,
			"mainnetLiveEnabled":   mainnetEnabled,
			"mainnetLiveSource":    mainnetSource,
			"mainnetLiveForbidden": mainnetForbidden,
		})
	case strings.HasPrefix(rel, "venues/"):
		id := strings.TrimPrefix(rel, "venues/")
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Name               *string             `json:"name,omitempty"`
				Label              *string             `json:"label,omitempty"`
				Policy             *VenueAccountPolicy `json:"policy,omitempty"`
				BuilderFeeApproved *bool               `json:"builderFeeApproved,omitempty"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			var nextName *string
			if in.Name != nil {
				nextName = in.Name
			} else if in.Label != nil {
				nextName = in.Label
			}
			// Label-only rename: no custody step-up required (exact parity with Solana & EVM wallet rename).
			if nextName != nil && in.Policy == nil && in.BuilderFeeApproved == nil {
				updated, err := h.store.accounts.Rename(id, *nextName)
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
			if in.Policy == nil && in.BuilderFeeApproved == nil {
				writeError(w, 400, "policy or name update required")
				return
			}
			rec, callCtx, ok := h.venueMutationTarget(w, r, token, id)
			if !ok {
				return
			}
			pol := rec.Policy
			if in.Policy != nil {
				pol = *in.Policy
			}
			updated, err := h.store.UpdateVenueAccountPolicy(callCtx, rec, pol, in.BuilderFeeApproved, nextName)
			if err != nil {
				if errors.Is(err, custody.ErrOwnerAuthRequired) || errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrProtectedKEKUnavailable) {
					writeCustodyError(w, err)
					return
				}
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"account": updated})
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			rec, callCtx, ok := h.venueMutationTarget(w, r, token, id)
			if !ok {
				return
			}
			if err := h.store.deleteVenueAccount(callCtx, rec); err != nil {
				writeError(w, 404, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
		default:
			writeError(w, 405, "method not allowed")
		}
	default:
		writeError(w, 404, "not found")
	}
}
