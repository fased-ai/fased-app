package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
)

type evmRawKeyExporter interface {
	ExportEVMRawPrivateKey(ctx context.Context, walletID string, ack bool) (custody.EVMRawKeyExport, error)
}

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
			writeJSON(w, 200, map[string]any{"defaultRpc": st})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "wallets":
		switch r.Method {
		case http.MethodGet:
			list, err := svc.ListEVMWallets(ctx)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			defRPC, _ := svc.GetDefaultEVMRPC(ctx)
			writeJSON(w, 200, map[string]any{
				"wallets":             list,
				"defaultRpc":          defRPC,
				"rawKeyExportAllowed": h.localRawKeyExportAllowed(r),
			})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Mode          string          `json:"mode"`
				Name          string          `json:"name"`
				Role          string          `json:"role"`
				Address       string          `json:"address"`
				PrimaryRPCURL string          `json:"primaryRpcUrl"`
				AllowAgents   *bool           `json:"allowAgents,omitempty"`
				Archive       json.RawMessage `json:"archive"`
				Passphrase    string          `json:"passphrase"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
				return
			}
			mode := strings.ToLower(strings.TrimSpace(in.Mode))
			var (
				created custody.EVMWalletPublic
				cErr    error
			)
			switch mode {
			case "watch":
				created, cErr = svc.AttachWatchEVMWallet(ctx, custody.EVMAttachWatchRequest{
					Name:          in.Name,
					Address:       in.Address,
					PrimaryRPCURL: in.PrimaryRPCURL,
				})
			case "restore":
				authCtx, ok := h.requireStepUpCtx(w, r, token, "restore", "*")
				if !ok {
					return
				}
				created, cErr = svc.ImportEVMEncryptedRecovery(authCtx, in.Archive, in.Passphrase, in.Name, in.Role, in.PrimaryRPCURL)
			case "", "create":
				created, cErr = svc.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
					Name:          in.Name,
					Role:          in.Role,
					PrimaryRPCURL: in.PrimaryRPCURL,
					AllowAgents:   in.AllowAgents,
				})
			default:
				writeError(w, 400, "mode must be create, watch, or restore")
				return
			}
			if cErr != nil {
				writeCustodyError(w, cErr)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": created})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "bridge/quote":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var in EVMBridgeQuoteRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		q, err := h.store.QuoteEVMBridge(ctx, in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, q)

	case rel == "bridge/send":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in EVMBridgeSendRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		sendReq, consume, err := h.store.BuildEVMBridgeSendRequest(ctx, in)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		wid := strings.TrimSpace(in.SourceWalletID)
		callCtx := ctx
		if !sendReq.DryRun {
			var ok bool
			callCtx, ok = h.requireStepUpCtxBound(w, r, token, "evm-send", wid, custody.EVMSendProofDigest(wid, sendReq))
			if !ok {
				return
			}
		}
		if !consume() {
			writeCustodyError(w, custody.ErrPolicyDenied)
			return
		}
		if qErr := h.store.checkEVMRPCQuota(); qErr != nil {
			writeError(w, 429, qErr.Error())
			return
		}
		entry, err := svc.SendEVMTransfer(callCtx, wid, sendReq, "owner")
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		h.store.recordEVMRPCUsage(entry.RPCHost, "bridge", 4)
		writeJSON(w, 200, map[string]any{"entry": entry})

	case rel == "private-send/quote":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var in EVMPrivateSendQuoteRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		q, err := h.store.QuoteEVMPrivateSend(ctx, in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, q)

	case rel == "private-send/send":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in EVMPrivateSendSendRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		sendReq, consume, err := h.store.BuildEVMPrivateSendRequest(ctx, in)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		wid := strings.TrimSpace(in.SourceWalletID)
		callCtx := ctx
		if !sendReq.DryRun {
			var ok bool
			callCtx, ok = h.requireStepUpCtxBound(w, r, token, "evm-send", wid, custody.EVMSendProofDigest(wid, sendReq))
			if !ok {
				return
			}
		}
		if !consume() {
			writeCustodyError(w, custody.ErrPolicyDenied)
			return
		}
		if qErr := h.store.checkEVMRPCQuota(); qErr != nil {
			writeError(w, 429, qErr.Error())
			return
		}
		entry, err := svc.SendEVMTransfer(callCtx, wid, sendReq, "owner")
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		h.store.recordEVMRPCUsage(entry.RPCHost, "private-send", 4)
		writeJSON(w, 200, map[string]any{"entry": entry})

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
				rec, err := svc.GetEVMWallet(ctx, id)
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
			if qErr := h.store.checkEVMRPCQuota(); qErr != nil {
				writeError(w, 429, qErr.Error())
				return
			}
			bal, err := svc.FetchEVMBalance(ctx, id, tokens)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			h.store.recordEVMRPCUsage(bal.RPCHost, "balance", int64(1+len(tokens)*3))
			writeJSON(w, 200, bal)

		case "policy":
			if r.Method != http.MethodPut {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Policy        custody.EVMPolicy `json:"policy"`
				ConfirmLoosen bool              `json:"confirmLoosen"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
			cur, err := svc.GetEVMWallet(ctx, id)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			norm, err := custody.NormalizeEVMPolicy(cur.Role, in.Policy)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			callCtx := ctx
			loosen := in.ConfirmLoosen
			if !custody.IsEVMPolicyTighterOrEqual(cur.Policy, norm) {
				var ok bool
				callCtx, ok = h.requireStepUpCtxBound(w, r, token, "policy", cur.ID, custody.ComputeEVMPolicyHash(cur.Role, norm))
				if !ok {
					return
				}
				loosen = true
			}
			updated, err := svc.UpdateEVMPolicy(callCtx, cur.ID, in.Policy, loosen, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": updated})

		case "freeze":
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			var in struct {
				Frozen bool   `json:"frozen"`
				Reason string `json:"reason"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			callCtx := ctx
			if !in.Frozen {
				var ok bool
				callCtx, ok = h.requireStepUpCtx(w, r, token, "unfreeze", id)
				if !ok {
					return
				}
			}
			updated, err := svc.SetEVMFreeze(callCtx, id, in.Frozen, in.Reason, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": updated})

		case "rpc":
			if r.Method != http.MethodPut {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				PrimaryRPCURL  string `json:"primaryRpcUrl"`
				FallbackRPCURL string `json:"fallbackRpcUrl"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, "rpc", id)
			if !ok {
				return
			}
			updated, err := svc.SetEVMWalletRPC(authCtx, id, in.PrimaryRPCURL, in.FallbackRPCURL, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": updated})

		case "send":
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
			var in custody.EVMSendRequest
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			callCtx := ctx
			if !in.DryRun {
				var ok bool
				callCtx, ok = h.requireStepUpCtxBound(w, r, token, "evm-send", id, custody.EVMSendProofDigest(id, in))
				if !ok {
					return
				}
			}
			if qErr := h.store.checkEVMRPCQuota(); qErr != nil {
				writeError(w, 429, qErr.Error())
				return
			}
			entry, err := svc.SendEVMTransfer(callCtx, id, in, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			h.store.recordEVMRPCUsage(entry.RPCHost, "send", 4)
			writeJSON(w, 200, map[string]any{"entry": entry})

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
			sig, err := svc.SignEVMTypedData(authCtx, id, in, "owner")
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

		case "export-key":
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.localRawKeyExportAllowed(r) {
				writeError(w, 403, "Raw private key export is disabled on Remote instances; use Encrypted Backup or the owner CLI")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				AcknowledgeRisk bool `json:"acknowledgeRisk"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				return
			}
			if !in.AcknowledgeRisk {
				writeError(w, 400, "Explicit risk acknowledgment is required")
				return
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, "export-raw-key", id)
			if !ok {
				return
			}
			var exporter evmRawKeyExporter
			if ownerSvc, oErr := h.store.custodyOwnerBackend(); oErr == nil && ownerSvc != nil {
				if ex, okEx := ownerSvc.(evmRawKeyExporter); okEx {
					exporter = ex
				}
			} else if h.store != nil {
				h.store.custodyMu.Lock()
				hasAppSock := strings.TrimSpace(h.store.custodySocketPath) != ""
				h.store.custodyMu.Unlock()
				if !hasAppSock {
					if ex, okEx := svc.(evmRawKeyExporter); okEx {
						exporter = ex
					}
				}
			}
			if exporter == nil {
				writeError(w, 403, "Local owner signer socket is required for raw private key export")
				return
			}
			exported, err := exporter.ExportEVMRawPrivateKey(authCtx, id, true)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Pragma", "no-cache")
			writeJSON(w, 200, exported)

		default:
			writeError(w, 404, "unknown EVM wallet operation")
		}

	default:
		writeError(w, 404, "unknown EVM endpoint")
	}
}
