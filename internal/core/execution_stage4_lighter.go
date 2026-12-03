package core

import (
	"context"
	"errors"
	"net/http"

	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// LighterRehearseRequest parameterizes a Lighter Testnet ECgFp5+Poseidon2 order rehearsal.
type LighterRehearseRequest struct {
	AgentVaultID string `json:"agentVaultId,omitempty"`
	Symbol       string `json:"symbol,omitempty"`
	Side         string `json:"side,omitempty"`
	Price        string `json:"price,omitempty"`
	Size         string `json:"size,omitempty"`
	OrderType    string `json:"orderType,omitempty"`
	TimeInForce  string `json:"timeInForce,omitempty"`
	Leverage     uint32 `json:"leverage,omitempty"`
	ReduceOnly   bool   `json:"reduceOnly,omitempty"`
	AccountIndex int64  `json:"accountIndex,omitempty"`
	APIKeyIndex  uint8  `json:"apiKeyIndex,omitempty"`
	Nonce        int64  `json:"nonce,omitempty"`
	FetchMarket  bool   `json:"fetchMarket,omitempty"`
	Submit       bool   `json:"submit,omitempty"`
}

// LighterRehearseResult reports non-secret Lighter Testnet signature & /sendTx outcome.
type LighterRehearseResult struct {
	Network           string                    `json:"network"`
	ChainID           uint32                    `json:"chainId"`
	Origin            string                    `json:"origin"`
	AgentVaultID      string                    `json:"agentVaultId"`
	OperationID       string                    `json:"operationId"`
	MarketID          int64                     `json:"marketId"`
	Symbol            string                    `json:"symbol"`
	PublicKeyHex      string                    `json:"publicKeyHex"`
	TxHashHex         string                    `json:"txHashHex"`
	SchnorrValid      bool                      `json:"schnorrValid"`
	EstimatedMicroUSD uint64                    `json:"estimatedMicroUsd"`
	Submission        *lighter.SubmissionResult `json:"submission,omitempty"`
}

func (s *Store) lighterStatus(_ context.Context) map[string]any {
	return map[string]any{
		"available":     false,
		"network":       "testnet",
		"chainId":       venuecrypto.LighterTestnetChainID,
		"mainnetLocked": !venuecrypto.LighterActivationEnabled,
		"wenHeld":       !miningActivationEnabled,
	}
}

func (s *Store) rehearseLighter(ctx context.Context, _ LighterRehearseRequest) (*LighterRehearseResult, error) {
	if s.isGlobalKillActive(ctx) {
		return nil, errGlobalKillSwitchActive
	}
	return nil, venuecrypto.ErrUnavailable
}

func (h *HTTPHandler) lighterStatusAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, h.store.lighterStatus(r.Context()))
}

func (h *HTTPHandler) lighterRehearseAPI(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	var req LighterRehearseRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	authCtx, ok := h.requireStepUpIfOwnerAuthConfigured(w, r, token, "execute", "lighter-testnet", false)
	if !ok {
		return
	}
	res, err := h.store.rehearseLighter(authCtx, req)
	if err != nil {
		code := 400
		if errors.Is(err, venuecrypto.ErrUnavailable) || errors.Is(err, errGlobalKillSwitchActive) {
			code = 403
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, 200, res)
}
