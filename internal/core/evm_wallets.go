package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/wallets"
)

func (h *HTTPHandler) evmWalletsAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "wallets", 120) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.custodyBackend()
	if err != nil {
		if errors.Is(err, custody.ErrProtectedKEKUnavailable) {
			writeCustodyError(w, err)
			return
		}
		writeError(w, 500, "custody signer unavailable")
		return
	}

	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/evm"), "/")
	ctx := r.Context()

	switch {
	case rel == "rpc/default":
		switch r.Method {
		case http.MethodGet:
			st, err := svc.GetDefaultEVMRPC(ctx)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"defaultRpc": st})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				PrimaryURL  string `json:"primaryUrl"`
				FallbackURL string `json:"fallbackUrl"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, "default-rpc", "*")
			if !ok {
				return
			}
			st, err := svc.SetDefaultEVMRPC(authCtx, in.PrimaryURL, in.FallbackURL, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			h.store.funds.Invalidate("")
			writeJSON(w, 200, map[string]any{"defaultRpc": st})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "wallets":
		switch r.Method {
		case http.MethodGet:
			out, err := wallets.EVMDiscovery(ctx, svc)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, out)
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in wallets.EVMEnrollment
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			if in.Restoring() {
				var ok bool
				ctx, ok = h.requireStepUpCtx(w, r, token, "restore", "*")
				if !ok {
					return
				}
			}
			created, cErr := in.Enroll(ctx, svc)
			if cErr != nil {
				writeCustodyError(w, cErr)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": created})
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "wallets/"):
		sub := strings.TrimPrefix(rel, "wallets/")
		parts := strings.Split(sub, "/")
		if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
			writeError(w, 404, "EVM wallet ID required")
			return
		}
		id := parts[0]

		if len(parts) == 1 {
			switch r.Method {
			case http.MethodGet:
				rec, err := wallets.LookupEVM(ctx, svc, id)
				if err != nil {
					writeCustodyError(w, err)
					return
				}
				writeJSON(w, 200, map[string]any{"wallet": rec})
			case http.MethodPatch:
				if !h.v2Mutation(w, r, token, true) {
					return
				}
				var in struct {
					Name string `json:"name"`
				}
				if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
					return
				}
				rec, err := svc.RenameEVMWallet(ctx, id, in.Name, "owner")
				if err != nil {
					writeCustodyError(w, err)
					return
				}
				writeJSON(w, 200, map[string]any{"wallet": rec})
			case http.MethodDelete:
				if !h.v2Mutation(w, r, token, true) {
					return
				}
				authCtx, ok := h.requireStepUpCtx(w, r, token, "delete", id)
				if !ok {
					return
				}
				deleted, err := svc.DeleteEVMWallet(authCtx, id)
				if err != nil {
					writeCustodyError(w, err)
					return
				}
				if !deleted {
					writeError(w, 404, "EVM wallet not found")
					return
				}
				h.store.funds.Invalidate(id)
				writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
			default:
				writeError(w, 405, "method not allowed")
			}
			return
		}

		if len(parts) != 2 {
			writeError(w, 404, "unknown EVM wallet operation")
			return
		}

		switch parts[1] {
		case "balance":
			if r.Method != http.MethodGet {
				writeError(w, 405, "method not allowed")
				return
			}
			var tokens []string
			if raw := strings.TrimSpace(r.URL.Query().Get("tokens")); raw != "" {
				for _, tok := range strings.Split(raw, ",") {
					if trimmed := strings.TrimSpace(tok); trimmed != "" {
						tokens = append(tokens, trimmed)
					}
				}
			}
			bal, err := h.store.funds.EVMBalance(ctx, svc, id, tokens)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, bal)

		case "policy":
			if r.Method != http.MethodPut {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in wallets.EVMPolicyChange
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
			walletID, digest, apply, err := in.Prepare(ctx, svc, id)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			callCtx := ctx

			if digest != "" {
				var ok bool
				callCtx, ok = h.requireStepUpCtxBound(w, r, token, "policy", walletID, digest)
				if !ok {
					return
				}
			}
			updated, err := apply(callCtx)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": updated})

		case "freeze":
			walletFreeze(h, w, r, token, id, svc.SetEVMFreeze)
		case "rpc":
			walletRPC(h, w, r, token, id, svc.SetEVMWalletRPC)
		case "sign-typed-data":
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			if h.store.isGlobalKillActive(ctx) {
				writeError(w, 403, "global kill switch is active")
				return
			}
			var in custody.EVMSignTypedDataRequest
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
			authCtx, ok := h.requireStepUpCtxBound(w, r, token, "evm-sign", id, custody.EVMSignTypedDataProofDigest(id, in))
			if !ok {
				return
			}
			sig, err := h.store.funds.SignTypedData(authCtx, svc, id, in)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, sig)

		case "ledger":
			if r.Method != http.MethodGet {
				writeError(w, 405, "method not allowed")
				return
			}
			limit := 30
			if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
				if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 100 {
					limit = n
				}
			}
			entries, err := svc.ListEVMLedger(ctx, id, limit)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"entries": entries})

		case "backup":
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Passphrase string `json:"passphrase"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, "backup", id)
			if !ok {
				return
			}
			archiveBytes, fp, err := svc.ExportEVMEncryptedRecovery(authCtx, id, in.Passphrase, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{
				"archive":     json.RawMessage(archiveBytes),
				"fingerprint": fp,
				"filename":    id + ".fased-evm-recovery.json",
			})

		default:
			writeError(w, 404, "unknown EVM wallet operation")
		}

	default:
		writeError(w, 404, "unknown EVM endpoint")
	}
}
