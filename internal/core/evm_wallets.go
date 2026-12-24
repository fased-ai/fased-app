package core

import (
	"net/http"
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
	svc := h.walletBackend(w)
	if svc == nil {
		return
	}
	rel := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/evm/"), "/")
	ctx := r.Context()
	result := walletReply(w, "")
	wallet := walletReply(w, "wallet")

	switch {
	case rel == "rpc/default":
		reply := walletReply(w, "defaultRpc")
		switch r.Method {
		case http.MethodGet:
			reply(svc.GetDefaultEVMRPC(ctx))
		case http.MethodPut:
			var in struct {
				PrimaryURL  string `json:"primaryUrl"`
				FallbackURL string `json:"fallbackUrl"`
			}
			if !h.decodeMutation(w, r, token, true, 16*1024, &in) {
				return
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, "default-rpc", "*")
			if !ok {
				return
			}
			st, err := svc.SetDefaultEVMRPC(authCtx, in.PrimaryURL, in.FallbackURL, "owner")
			if err == nil {
				h.store.funds.Invalidate("")
			}
			reply(st, err)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "wallets":
		switch r.Method {
		case http.MethodGet:
			result(wallets.EVMDiscovery(ctx, svc))
		case http.MethodPost:
			var in wallets.EVMEnrollment
			if !h.decodeMutation(w, r, token, true, 64*1024, &in) {
				return
			}
			if in.Restoring() {
				var ok bool
				ctx, ok = h.requireStepUpCtx(w, r, token, "restore", "*")
				if !ok {
					return
				}
			}
			wallet(in.Enroll(ctx, svc))
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "wallets/"):
		id, op, nested := strings.Cut(strings.TrimPrefix(rel, "wallets/"), "/")
		if strings.TrimSpace(id) == "" {
			writeError(w, 404, "EVM wallet ID required")
			return
		}
		if !nested {
			switch r.Method {
			case http.MethodGet:
				wallet(wallets.LookupEVM(ctx, svc, id))
			case http.MethodPatch:
				var in struct {
					Name string `json:"name"`
				}
				if !h.decodeMutation(w, r, token, true, 4*1024, &in) {
					return
				}
				wallet(svc.RenameEVMWallet(ctx, id, in.Name, "owner"))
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

		switch op {
		case "balance":
			if !h.walletMethod(w, r, token, http.MethodGet, false) {
				return
			}
			var tokens []string
			for tok := range strings.SplitSeq(r.URL.Query().Get("tokens"), ",") {
				if trimmed := strings.TrimSpace(tok); trimmed != "" {
					tokens = append(tokens, trimmed)
				}
			}
			result(h.store.funds.EVMBalance(ctx, svc, id, tokens))

		case "policy":
			walletPolicy(h, w, r, token, svc, id, &wallets.EVMPolicyChange{})
		case "freeze":
			walletFreeze(h, w, r, token, id, svc.SetEVMFreeze)
		case "rpc":
			walletRPC(h, w, r, token, id, svc.SetEVMWalletRPC)
		case "sign-typed-data":
			if !h.walletMethod(w, r, token, http.MethodPost, true) {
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
			result(h.store.funds.SignTypedData(authCtx, svc, id, in))

		case "ledger":
			if !h.walletMethod(w, r, token, http.MethodGet, false) {
				return
			}
			walletReply(w, "entries")(svc.ListEVMLedger(ctx, id, walletLimit(r, 30, 100)))
		case "backup":
			h.walletBackup(w, r, token, id, ".fased-evm-recovery.json", svc.ExportEVMEncryptedRecovery)

		default:
			writeError(w, 404, "unknown EVM wallet operation")
		}

	default:
		writeError(w, 404, "unknown EVM endpoint")
	}
}
