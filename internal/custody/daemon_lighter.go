package custody

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func (s *SocketServer) requireLighterKeyRegisterProof(w http.ResponseWriter, r *http.Request, req LighterKeyRegisterRequest) bool {
	acctID, err := validateLighterAccountID(req.AccountID)
	if err != nil {
		writeSockErr(w, err)
		return false
	}
	netName := strings.ToLower(strings.TrimSpace(req.Network))
	if netName == "" {
		netName = "testnet"
	}
	if netName != "mainnet" && netName != "testnet" {
		writeSockErr(w, fmt.Errorf("%w: lighter network must be testnet or mainnet", ErrPolicyDenied))
		return false
	}
	exists, err := s.svc.HasLighterAPIKey(r.Context(), acctID)
	if err != nil {
		writeSockErr(w, err)
		return false
	}
	if exists {
		return s.requireOwnerProof(w, r, "lighter-key", acctID)
	}
	return s.requireOwnerProofAnyWallet(w, r, "lighter-key", acctID, "register:"+netName)
}

func (s *SocketServer) handleLighterKeys(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		keys, err := s.svc.ListLighterAPIKeys(r.Context())
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"keys": keys})
	case http.MethodPost:
		var req LighterKeyRegisterRequest
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireLighterKeyRegisterProof(w, r, req) {
			return
		}
		pub, err := s.svc.RegisterLighterAPIKey(r.Context(), req)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, pub)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleLighterKeySubroute(w http.ResponseWriter, r *http.Request) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/lighter/keys/"), "/")
	parts := strings.Split(rel, "/")
	if len(parts) == 0 || parts[0] == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if len(parts) == 1 && parts[0] == "generate" {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req LighterKeyRegisterRequest
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireLighterKeyRegisterProof(w, r, req) {
			return
		}
		pub, err := s.svc.GenerateLighterAPIKey(r.Context(), req)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, pub)
		return
	}
	accountID, err := url.PathUnescape(parts[0])
	if err != nil {
		writeSockErr(w, err)
		return
	}
	if len(parts) == 1 {
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !s.requireOwnerProof(w, r, "lighter-key", accountID) {
			return
		}
		deleted, err := s.svc.DeleteLighterAPIKey(r.Context(), accountID)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
		return
	}
	if len(parts) == 2 && parts[1] == "policy" && r.Method == http.MethodPatch {
		var req LighterKeyPolicyUpdateRequest
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "lighter-key", accountID) {
			return
		}
		pub, err := s.svc.UpdateLighterAPIKeyPolicy(r.Context(), accountID, req)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, pub)
		return
	}
	if len(parts) != 2 || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch parts[1] {
	case "sign-order":
		var req struct {
			Intent venuecrypto.LighterOrderIntent `json:"intent"`
			Policy venuecrypto.LighterPolicy      `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		needStepUp, err := s.svc.RequiresLighterNotionalStepUp(r.Context(), accountID, req.Intent.EstimatedMicroUSD)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp {
			digest := LighterOrderProofDigest(accountID, req.Intent, req.Policy)
			if !s.requireOwnerProofBound(w, r, "lighter-sign", accountID, digest) {
				return
			}
		}
		out, err := s.svc.SignLighterOrder(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-modify":
		var req struct {
			Intent venuecrypto.LighterModifyIntent `json:"intent"`
			Policy venuecrypto.LighterPolicy       `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		needStepUp, err := s.svc.RequiresLighterNotionalStepUp(r.Context(), accountID, req.Intent.EstimatedMicroUSD)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp {
			digest := LighterModifyProofDigest(accountID, req.Intent, req.Policy)
			if !s.requireOwnerProofBound(w, r, "lighter-sign", accountID, digest) {
				return
			}
		}
		out, err := s.svc.SignLighterModify(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-cancel":
		var req struct {
			Intent venuecrypto.LighterCancelIntent `json:"intent"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		out, err := s.svc.SignLighterCancel(r.Context(), accountID, req.Intent)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-cancel-all":
		var req struct {
			Intent venuecrypto.LighterCancelAllIntent `json:"intent"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		out, err := s.svc.SignLighterCancelAll(r.Context(), accountID, req.Intent)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-leverage":
		var req struct {
			Intent venuecrypto.LighterUpdateLeverageIntent `json:"intent"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		digest := LighterLeverageProofDigest(accountID, req.Intent)
		if !s.requireOwnerProofBound(w, r, "lighter-sign", accountID, digest) {
			return
		}
		out, err := s.svc.SignLighterUpdateLeverage(r.Context(), accountID, req.Intent)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-margin":
		var req struct {
			Intent venuecrypto.LighterUpdateMarginIntent `json:"intent"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		digest := LighterMarginProofDigest(accountID, req.Intent)
		if !s.requireOwnerProofBound(w, r, "lighter-sign", accountID, digest) {
			return
		}
		out, err := s.svc.SignLighterUpdateMargin(r.Context(), accountID, req.Intent)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-grouped":
		var req struct {
			Intent venuecrypto.LighterGroupedOrdersIntent `json:"intent"`
			Policy venuecrypto.LighterPolicy              `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		needStepUp, err := s.svc.RequiresLighterNotionalStepUp(r.Context(), accountID, req.Intent.EstimatedMicroUSD)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp {
			digest := LighterGroupedOrdersProofDigest(accountID, req.Intent, req.Policy)
			if !s.requireOwnerProofBound(w, r, "lighter-sign", accountID, digest) {
				return
			}
		}
		out, err := s.svc.SignLighterGroupedOrders(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-change-pubkey":
		var req struct {
			Intent           venuecrypto.LighterChangePubKeyIntent `json:"intent"`
			LocalEVMWalletID string                                `json:"localEvmWalletId,omitempty"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		digest := LighterChangePubKeyProofDigest(accountID, req.Intent, req.LocalEVMWalletID)
		if !s.requireOwnerProofBound(w, r, "lighter-sign", accountID, digest) {
			return
		}
		out, err := s.svc.SignLighterChangePubKey(r.Context(), accountID, req.Intent, req.LocalEVMWalletID)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-approve-integrator":
		var req struct {
			Intent           venuecrypto.LighterApproveIntegratorIntent `json:"intent"`
			LocalEVMWalletID string                                     `json:"localEvmWalletId,omitempty"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		digest := LighterApproveIntegratorProofDigest(accountID, req.Intent, req.LocalEVMWalletID)
		if !s.requireOwnerProofBound(w, r, "lighter-sign", accountID, digest) {
			return
		}
		out, err := s.svc.SignLighterApproveIntegrator(r.Context(), accountID, req.Intent, req.LocalEVMWalletID)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	case "sign-auth-token":
		var req struct {
			DeadlineUnixSec int64 `json:"deadlineUnixSec,omitempty"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		out, err := s.svc.SignLighterAuthToken(r.Context(), accountID, req.DeadlineUnixSec)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}
