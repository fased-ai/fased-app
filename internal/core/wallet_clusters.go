package core

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func (h *HTTPHandler) handleWalletClustersAndBatchAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	switch {
	case rel == "clusters":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		list, err := h.store.funds.ListWalletClusters(ctx)
		if err != nil {
			writeError(w, 500, "clusters unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"clusters": list, "count": len(list)})

	case rel == "clusters/create":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		callCtx := ctx
		if h.hasAnyOwnerAuth(ctx) {
			authCtx, ok := h.requireStepUpCtx(w, r, token, "wallet-create", "*")
			if !ok {
				return
			}
			callCtx = authCtx
		}
		var req walletsvc.CreateWalletClusterRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		cluster, wallets, err := h.store.funds.CreateWalletCluster(callCtx, req)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"cluster": cluster, "wallets": wallets})

	case rel == "clusters/import-recovery":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		callCtx := ctx
		if h.hasAnyOwnerAuth(ctx) {
			authCtx, ok := h.requireStepUpCtx(w, r, token, "restore", "*")
			if !ok {
				return
			}
			callCtx = authCtx
		}
		var in struct {
			Archive    json.RawMessage `json:"archive"`
			Passphrase string          `json:"passphrase"`
			Name       string          `json:"name,omitempty"`
			Count      int             `json:"count,omitempty"`
			Role       string          `json:"role,omitempty"`
			RPCURL     string          `json:"rpcUrl,omitempty"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		cluster, wallets, err := h.store.funds.ImportWalletClusterHDRootRecovery(callCtx, in.Archive, in.Passphrase, in.Name, in.Count, in.Role, in.RPCURL)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"cluster": cluster, "wallets": wallets})

	case strings.HasPrefix(rel, "clusters/"):
		tail := strings.TrimPrefix(rel, "clusters/")
		if strings.HasSuffix(tail, "/derive") {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			callCtx := ctx
			if h.hasAnyOwnerAuth(ctx) {
				authCtx, ok := h.requireStepUpCtx(w, r, token, "wallet-create", "*")
				if !ok {
					return
				}
				callCtx = authCtx
			}
			cid := strings.TrimSuffix(tail, "/derive")
			var in struct {
				Name   string `json:"name,omitempty"`
				RPCURL string `json:"rpcUrl,omitempty"`
			}
			if r.ContentLength > 0 {
				if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
					return
				}
			}
			cluster, derived, err := h.store.funds.DeriveNextWalletInCluster(callCtx, cid, in.Name, in.RPCURL)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 201, map[string]any{"cluster": cluster, "wallet": derived})
			return
		}
		if strings.HasSuffix(tail, "/export-recovery") {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			cid := strings.TrimSuffix(tail, "/export-recovery")
			var in struct {
				Passphrase string `json:"passphrase"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			callCtx := ctx
			if h.hasAnyOwnerAuth(ctx) {
				// Look up the HD root ID so step-up binds to the exact root target.
				targetID := cid
				if list, lErr := h.store.funds.ListWalletClusters(ctx); lErr == nil {
					for _, c := range list {
						if c.ID == cid && c.HDRootID != "" {
							targetID = c.HDRootID
							break
						}
					}
				}
				authCtx, ok := h.requireStepUpCtx(w, r, token, "backup", targetID)
				if !ok {
					return
				}
				callCtx = authCtx
			}
			archive, fp, err := h.store.funds.ExportWalletClusterHDRootRecovery(callCtx, cid, in.Passphrase)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"archive": json.RawMessage(archive), "fingerprint": fp})
			return
		}
		if strings.HasSuffix(tail, "/freeze") {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			cid := strings.TrimSuffix(tail, "/freeze")
			var in struct {
				Frozen bool   `json:"frozen"`
				Reason string `json:"reason,omitempty"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			callCtx := ctx
			if !in.Frozen && h.hasAnyOwnerAuth(ctx) {
				authCtx, ok := h.requireStepUpCtx(w, r, token, "unfreeze-cluster", "*")
				if !ok {
					return
				}
				callCtx = authCtx
			}
			cluster, updated, err := h.store.funds.SetWalletClusterFreeze(callCtx, cid, in.Frozen, in.Reason)
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "not found") {
					writeError(w, 404, err.Error())
				} else {
					writeCustodyError(w, err)
				}
				return
			}
			writeJSON(w, 200, map[string]any{"cluster": cluster, "updatedWallets": updated})
			return
		}
		if r.Method == http.MethodPatch && !strings.Contains(tail, "/") {
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Name string `json:"name"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				return
			}
			cluster, err := h.store.funds.RenameWalletCluster(ctx, tail, in.Name)
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "not found") {
					writeError(w, 404, err.Error())
				} else {
					writeError(w, 400, err.Error())
				}
				return
			}
			writeJSON(w, 200, map[string]any{"cluster": cluster})
			return
		}
		if r.Method == http.MethodDelete {
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			if err := h.store.funds.DeleteWalletCluster(ctx, tail); err != nil {
				writeError(w, 404, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true, "id": tail})
			return
		}
		writeError(w, 405, "method not allowed")

	case rel == "batch/disperse":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req walletsvc.BatchDisperseRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, func(pCtx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
				actor, items, execFn, imm, err := h.store.funds.PrepareBatchDisperse(pCtx, req)
				return actor, items, execFn, imm, err
			})
			return
		}
		res, err := h.store.funds.RunBatchDisperse(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "batch/consolidate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req walletsvc.BatchConsolidateRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, func(pCtx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
				actor, items, execFn, imm, err := h.store.funds.PrepareBatchConsolidate(pCtx, req)
				return actor, items, execFn, imm, err
			})
			return
		}
		res, err := h.store.funds.RunBatchConsolidate(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "batch/reclaim-rent":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req walletsvc.RentReclaimRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		if req.Execute && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, func(pCtx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
				actor, items, execFn, imm, err := h.store.funds.PrepareReclaimRent(pCtx, req)
				return actor, items, execFn, imm, err
			})
			return
		}
		res, err := h.store.funds.ScanReclaimRent(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "batch/swap":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req walletsvc.BatchSwapRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, func(pCtx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
				actor, items, execFn, imm, err := h.store.funds.PrepareBatchSolanaSwap(pCtx, req)
				return actor, items, execFn, imm, err
			})
			return
		}
		res, err := h.store.funds.RunBatchSolanaSwap(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	default:
		writeError(w, 404, "not found")
	}
}
