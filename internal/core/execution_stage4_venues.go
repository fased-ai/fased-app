package core

import (
	"context"
	"errors"
	"net/http"

	"github.com/fased-ai/fased-app/internal/kalshi"
	"github.com/fased-ai/fased-app/internal/polymarket"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// PolymarketRehearseRequest parameterizes an Amoy EIP-712 Polymarket CLOB order rehearsal.
type PolymarketRehearseRequest struct {
	AgentVaultID string                    `json:"agentVaultId,omitempty"`
	TokenID      string                    `json:"tokenId,omitempty"`
	Asset        string                    `json:"asset,omitempty"`
	Side         string                    `json:"side,omitempty"`
	Price        string                    `json:"price,omitempty"`
	Shares       string                    `json:"shares,omitempty"`
	OrderType    string                    `json:"orderType,omitempty"`
	NegRisk      bool                      `json:"negRisk,omitempty"`
	ReduceOnly   bool                      `json:"reduceOnly,omitempty"`
	FetchBook    bool                      `json:"fetchBook,omitempty"`
	Submit       bool                      `json:"submit,omitempty"`
	Credentials  *polymarket.L2Credentials `json:"credentials,omitempty"`
}

// PolymarketRehearseResult reports non-secret EIP-712 signature & submission outcome.
type PolymarketRehearseResult struct {
	Network           string                            `json:"network"`
	ChainID           uint64                            `json:"chainId"`
	VerifyingContract string                            `json:"verifyingContract"`
	AgentVaultID      string                            `json:"agentVaultId"`
	OperationID       string                            `json:"operationId"`
	SignerAddress     string                            `json:"signerAddress"`
	DomainSeparator   string                            `json:"domainSeparator"`
	StructHash        string                            `json:"structHash"`
	TypedDataDigest   string                            `json:"typedDataDigest"`
	EcrecoverValid    bool                              `json:"ecrecoverValid"`
	NotionalMicroUSD  uint64                            `json:"notionalMicroUsd"`
	BookBestBid       string                            `json:"bookBestBid,omitempty"`
	BookBestAsk       string                            `json:"bookBestAsk,omitempty"`
	Submission        *polymarket.OrderSubmissionResult `json:"submission,omitempty"`
	SubmitBlocked     bool                              `json:"submitBlocked,omitempty"`
}

// KalshiRehearseRequest parameterizes a Kalshi Demo V2 RSA-PSS order rehearsal.
type KalshiRehearseRequest struct {
	AgentVaultID string `json:"agentVaultId,omitempty"`
	Ticker       string `json:"ticker,omitempty"`
	Asset        string `json:"asset,omitempty"`
	Side         string `json:"side,omitempty"`
	Count        string `json:"count,omitempty"`
	Price        string `json:"price,omitempty"`
	TimeInForce  string `json:"timeInForce,omitempty"`
	ReduceOnly   bool   `json:"reduceOnly,omitempty"`
	FetchBook    bool   `json:"fetchBook,omitempty"`
	Submit       bool   `json:"submit,omitempty"`
}

// KalshiRehearseResult reports non-secret RSA-PSS SHA-256 signature & Demo API outcome.
type KalshiRehearseResult struct {
	Environment       string                        `json:"environment"`
	Origin            string                        `json:"origin"`
	AgentVaultID      string                        `json:"agentVaultId"`
	OperationID       string                        `json:"operationId"`
	KeyID             string                        `json:"keyId"`
	PublicKeySHA256   string                        `json:"publicKeySha256"`
	Ticker            string                        `json:"ticker"`
	EstimatedMicroUSD uint64                        `json:"estimatedMicroUsd"`
	PSSVerified       bool                          `json:"pssVerified"`
	BestYesBid        string                        `json:"bestYesBid,omitempty"`
	Submission        *kalshi.OrderSubmissionResult `json:"submission,omitempty"`
}

func (s *Store) polymarketStatus(_ context.Context) map[string]any {
	return map[string]any{
		"available":     false,
		"network":       "amoy",
		"chainId":       venuecrypto.PolymarketAmoyChainID,
		"mainnetLocked": !venuecrypto.PolymarketActivationEnabled,
		"wenHeld":       !miningActivationEnabled,
	}
}

func (s *Store) kalshiStatus(_ context.Context) map[string]any {
	return map[string]any{
		"available":     false,
		"environment":   "demo",
		"mainnetLocked": !venuecrypto.KalshiActivationEnabled,
		"wenHeld":       !miningActivationEnabled,
	}
}

func (s *Store) rehearsePolymarket(ctx context.Context, _ PolymarketRehearseRequest) (*PolymarketRehearseResult, error) {
	if s.isGlobalKillActive(ctx) {
		return nil, errGlobalKillSwitchActive
	}
	return nil, venuecrypto.ErrUnavailable
}

func (s *Store) rehearseKalshi(ctx context.Context, _ KalshiRehearseRequest) (*KalshiRehearseResult, error) {
	if s.isGlobalKillActive(ctx) {
		return nil, errGlobalKillSwitchActive
	}
	return nil, venuecrypto.ErrUnavailable
}

func (h *HTTPHandler) polymarketStatusAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, h.store.polymarketStatus(r.Context()))
}

func (h *HTTPHandler) polymarketRehearseAPI(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	var req PolymarketRehearseRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	authCtx, ok := h.requireStepUpIfOwnerAuthConfigured(w, r, token, "execute", "polymarket-amoy", false)
	if !ok {
		return
	}
	res, err := h.store.rehearsePolymarket(authCtx, req)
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

func (h *HTTPHandler) kalshiStatusAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, h.store.kalshiStatus(r.Context()))
}

func (h *HTTPHandler) kalshiRehearseAPI(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	var req KalshiRehearseRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	authCtx, ok := h.requireStepUpIfOwnerAuthConfigured(w, r, token, "execute", "kalshi-demo", false)
	if !ok {
		return
	}
	res, err := h.store.rehearseKalshi(authCtx, req)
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
