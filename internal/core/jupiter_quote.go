package core

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/fased-ai/fased-app/internal/tradeexec"
)

type JupiterSwapQuoteRequest = tradeexec.JupiterSwapQuoteRequest
type JupiterSwapQuoteResponse = tradeexec.JupiterSwapQuoteResponse

func (s *Store) jupiterHTTPClient() *http.Client {
	var rt http.RoundTripper
	if s != nil && s.marketDataTransport != nil {
		rt = s.marketDataTransport
	}
	if rt == nil {
		rt = getSharedSafeTransport(false)
	}
	return &http.Client{
		Transport: rt,
		Timeout:   12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("jupiter redirects denied")
		},
	}
}

func (h *HTTPHandler) handleJupiterQuoteAPI(w http.ResponseWriter, r *http.Request, token, pathWalletID string) {
	if !h.walletMethod(w, r, token, http.MethodPost, false) {
		return
	}
	if !h.allowRate(r, "jupiter-quote", 40) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	var req JupiterSwapQuoteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	res, err := h.store.solanaExecution().QuoteSwap(ctx, pathWalletID, req)
	if err != nil {
		writeCustodyError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
