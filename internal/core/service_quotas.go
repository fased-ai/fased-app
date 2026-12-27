package core

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
)

func solanaRPCSourceForMethod(method string) string {
	low := strings.ToLower(strings.TrimSpace(method))
	switch {
	case strings.Contains(low, "wen") || strings.Contains(low, "mining") || strings.Contains(low, "programaccounts"):
		return "mine"
	case strings.Contains(low, "watch"):
		return "watch"
	case strings.Contains(low, "trade") || strings.Contains(low, "swap"):
		return "trade"
	case strings.Contains(low, "asset") || strings.Contains(low, "token") || strings.Contains(low, "history") || strings.Contains(low, "signature"):
		return "wallets"
	case strings.Contains(low, "balance") || strings.Contains(low, "account"):
		return "balance"
	default:
		return "rpc"
	}
}

// Mining is an authenticated caller scope, independent of the RPC method used
// to price each attempt. A zero cost reserves a signer request whose exact cost
// is returned by the daemon. Negative cost only probes admission (WebSocket).
func (s *Store) beginMiningRPC(host string, cost int64) (custody.MiningRPCBudget, func(custody.MiningRPCUsage), error) {
	credits, attempts, done, err := s.Quotas.ReserveSolana("mine", host, cost)
	if done == nil {
		return custody.MiningRPCBudget{}, nil, err
	}
	return custody.MiningRPCBudget{Credits: credits, Attempts: attempts}, func(u custody.MiningRPCUsage) { done(u.Credits, u.Attempts, u.HeliusCredits) }, nil
}

// recordSolanaRPCUsage records real upstream Solana RPC calls into ServiceQuotas ("helius")
// for any Solana RPC provider, tracking both local daily credits and hourly/source/host attribution.
func (s *Store) recordSolanaRPCUsage(host string, method string, credits int64) {
	if s == nil || credits <= 0 {
		return
	}
	src := solanaRPCSourceForMethod(method)
	_, _ = s.Quotas.RecordServiceUsageWithSourceAndHost(context.Background(), "helius", src, host, 0, credits)
}

func (s *Store) checkSolanaRPCQuota(host, method string) error {
	if s == nil || strings.TrimSpace(host) == "" {
		return nil
	}
	src := solanaRPCSourceForMethod(method)
	dec, err := s.Quotas.CheckServiceQuotaForSource(context.Background(), "helius", src)
	if err == nil && !dec.Allowed {
		reasonLower := strings.ToLower(dec.Reason)
		if dec.FailClosed || strings.Contains(reasonLower, "engine") || strings.Contains(reasonLower, "paused") {
			return errors.New("Solana RPC quota exceeded: " + dec.Reason)
		}
	}
	return nil
}

func (s *Store) recordEVMRPCUsage(host, source string, credits int64) {
	if s == nil || credits <= 0 {
		return
	}
	if strings.TrimSpace(source) == "" {
		source = "evm"
	}
	_, _ = s.Quotas.RecordServiceUsageWithSourceAndHost(context.Background(), "evm_rpc", source, host, 0, credits)
}

func (s *Store) checkEVMRPCQuota() error {
	if s == nil {
		return nil
	}
	dec, err := s.Quotas.CheckServiceQuota(context.Background(), "evm_rpc")
	if err == nil && !dec.Allowed && dec.FailClosed {
		return errors.New("EVM RPC quota exceeded: " + dec.Reason)
	}
	return nil
}

func (h *HTTPHandler) handleServiceQuotasAPI(w http.ResponseWriter, r *http.Request, token string) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		list, err := h.store.Quotas.ListServiceQuotas(ctx)
		if err != nil {
			writeError(w, 500, "service quotas unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"quotas": list, "count": len(list)})
	case http.MethodPut:
		var in ServiceQuotaRule
		if !h.decodeMutation(w, r, token, true, 16*1024, &in) {
			return
		}
		saved, err := h.store.Quotas.UpsertServiceQuota(ctx, in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"quota": saved})
	default:
		writeError(w, 405, "method not allowed")
	}
}
