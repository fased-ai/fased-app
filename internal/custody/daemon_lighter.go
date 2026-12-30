package custody

import (
	"context"
	"fmt"
	"net/http"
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

func serveLighterOrder[T any](s *SocketServer, w http.ResponseWriter, r *http.Request, id string,
	notional func(T) uint64, digest func(string, T, venuecrypto.LighterPolicy) string,
	sign func(context.Context, string, T, venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error)) {
	var req struct {
		Intent T                         `json:"intent"`
		Policy venuecrypto.LighterPolicy `json:"policy"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	need, err := s.svc.RequiresLighterNotionalStepUp(r.Context(), id, notional(req.Intent))
	if err != nil {
		writeSockErr(w, err)
		return
	}
	if need && !s.requireOwnerProofBound(w, r, "lighter-sign", id, digest(id, req.Intent, req.Policy)) {
		return
	}
	out, err := sign(r.Context(), id, req.Intent, req.Policy)
	writeSockResult(w, out, err)
}

func serveLighterIntent[T any](s *SocketServer, w http.ResponseWriter, r *http.Request, id string,
	digest func(string, T) string, sign func(context.Context, string, T) (venuecrypto.LighterSignedTx, error)) {
	var req struct {
		Intent T `json:"intent"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	// Only cancellations are allowed without an action-bound proof.
	if digest != nil && !s.requireOwnerProofBound(w, r, "lighter-sign", id, digest(id, req.Intent)) {
		return
	}
	out, err := sign(r.Context(), id, req.Intent)
	writeSockResult(w, out, err)
}

func serveLighterL1[T any](s *SocketServer, w http.ResponseWriter, r *http.Request, id string,
	digest func(string, T, string) string, sign func(context.Context, string, T, string) (venuecrypto.LighterSignedTx, error)) {
	var req struct {
		Intent           T      `json:"intent"`
		LocalEVMWalletID string `json:"localEvmWalletId,omitempty"`
	}
	if !readSockBody(w, r, &req) || !s.requireOwnerProofBound(w, r, "lighter-sign", id, digest(id, req.Intent, req.LocalEVMWalletID)) {
		return
	}
	out, err := sign(r.Context(), id, req.Intent, req.LocalEVMWalletID)
	writeSockResult(w, out, err)
}

func (s *SocketServer) handleLighterSigning(w http.ResponseWriter, r *http.Request, accountID, op string) {
	switch op {
	case "sign-order":
		serveLighterOrder(s, w, r, accountID, func(i venuecrypto.LighterOrderIntent) uint64 { return i.EstimatedMicroUSD },
			LighterOrderProofDigest, s.svc.SignLighterOrder)
	case "sign-modify":
		serveLighterOrder(s, w, r, accountID, func(i venuecrypto.LighterModifyIntent) uint64 { return i.EstimatedMicroUSD },
			LighterModifyProofDigest, s.svc.SignLighterModify)
	case "sign-grouped":
		serveLighterOrder(s, w, r, accountID, func(i venuecrypto.LighterGroupedOrdersIntent) uint64 { return i.EstimatedMicroUSD },
			LighterGroupedOrdersProofDigest, s.svc.SignLighterGroupedOrders)
	case "sign-cancel":
		serveLighterIntent(s, w, r, accountID, nil, s.svc.SignLighterCancel)
	case "sign-cancel-all":
		serveLighterIntent(s, w, r, accountID, nil, s.svc.SignLighterCancelAll)
	case "sign-leverage":
		serveLighterIntent(s, w, r, accountID, LighterLeverageProofDigest, s.svc.SignLighterUpdateLeverage)
	case "sign-margin":
		serveLighterIntent(s, w, r, accountID, LighterMarginProofDigest, s.svc.SignLighterUpdateMargin)
	case "sign-change-pubkey":
		serveLighterL1(s, w, r, accountID, LighterChangePubKeyProofDigest, s.svc.SignLighterChangePubKey)
	case "sign-approve-integrator":
		serveLighterL1(s, w, r, accountID, LighterApproveIntegratorProofDigest, s.svc.SignLighterApproveIntegrator)
	case "sign-auth-token":
		var req struct {
			DeadlineUnixSec int64 `json:"deadlineUnixSec,omitempty"`
		}
		if !readSockBody(w, r, &req) {
			return
		}
		out, err := s.svc.SignLighterAuthToken(r.Context(), accountID, req.DeadlineUnixSec)
		writeSockResult(w, out, err)

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}
