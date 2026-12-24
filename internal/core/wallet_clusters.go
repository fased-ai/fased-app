package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/httpapi"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func (h *HTTPHandler) handleWalletClustersAndBatchAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	funds := &h.store.funds
	post := func() bool { return httpapi.RequireMethod(w, r, http.MethodPost) && h.v2Mutation(w, r, token, true) }
	authorize := func(action, target string) (context.Context, bool) {
		if !h.hasAnyOwnerAuth(ctx) {
			return ctx, true
		}
		return h.requireStepUpCtx(w, r, token, action, target)
	}
	reply := func(status int, body any, err error) {
		if errors.Is(err, walletsvc.ErrClusterNotFound) {
			writeError(w, 404, err.Error())
		} else if err != nil {
			writeCustodyError(w, err)
		} else {
			writeJSON(w, status, body)
		}
	}

	batchReply := func(res any, err error) {
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)
	}
	switch {
	case rel == "clusters":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		list, err := funds.ListWalletClusters(ctx)
		if err != nil {
			writeError(w, 500, "clusters unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"clusters": list, "count": len(list)})

	case rel == "clusters/create":
		if !post() {
			return
		}
		callCtx, ok := authorize("wallet-create", "*")
		if !ok {
			return
		}
		var req walletsvc.CreateWalletClusterRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		cluster, wallets, err := funds.CreateWalletCluster(callCtx, req)
		reply(201, map[string]any{"cluster": cluster, "wallets": wallets}, err)

	case rel == "clusters/import-recovery":
		if !post() {
			return
		}
		callCtx, ok := authorize("restore", "*")
		if !ok {
			return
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
		cluster, wallets, err := funds.ImportWalletClusterHDRootRecovery(callCtx, in.Archive, in.Passphrase, in.Name, in.Count, in.Role, in.RPCURL)
		reply(201, map[string]any{"cluster": cluster, "wallets": wallets}, err)

	case strings.HasPrefix(rel, "clusters/"):
		tail := strings.TrimPrefix(rel, "clusters/")
		if strings.HasSuffix(tail, "/derive") {
			if !post() {
				return
			}
			callCtx, ok := authorize("wallet-create", "*")
			if !ok {
				return
			}
			cid := strings.TrimSuffix(tail, "/derive")
			var in struct {
				Name   string `json:"name,omitempty"`
				RPCURL string `json:"rpcUrl,omitempty"`
			}
			if r.ContentLength != 0 && !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			cluster, derived, err := funds.DeriveNextWalletInCluster(callCtx, cid, in.Name, in.RPCURL)
			reply(201, map[string]any{"cluster": cluster, "wallet": derived}, err)
			return
		}
		if strings.HasSuffix(tail, "/export-recovery") {
			if !post() {
				return
			}
			cid := strings.TrimSuffix(tail, "/export-recovery")
			var in struct {
				Passphrase string `json:"passphrase"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			root, export, err := funds.PrepareClusterExport(ctx, cid, in.Passphrase)
			if err != nil {
				reply(http.StatusOK, nil, err)
				return
			}
			callCtx, ok := authorize("backup", root)
			if !ok {
				return
			}
			archive, fp, err := export(callCtx)
			reply(200, map[string]any{"archive": json.RawMessage(archive), "fingerprint": fp}, err)
			return
		}
		if strings.HasSuffix(tail, "/freeze") {
			if !post() {
				return
			}
			cid := strings.TrimSuffix(tail, "/freeze")
			var in struct {
				Frozen *bool  `json:"frozen"`
				Reason string `json:"reason,omitempty"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			callCtx := ctx
			if in.Frozen == nil {
				writeError(w, 400, "frozen is required")
				return
			}
			if !*in.Frozen {
				authCtx, ok := authorize("unfreeze-cluster", "*")
				if !ok {
					return
				}
				callCtx = authCtx
			}
			cluster, updated, err := funds.SetWalletClusterFreeze(callCtx, cid, *in.Frozen, in.Reason)
			reply(200, map[string]any{"cluster": cluster, "updatedWallets": updated}, err)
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
			cluster, err := funds.RenameWalletCluster(ctx, tail, in.Name)
			reply(200, map[string]any{"cluster": cluster}, err)
			return
		}
		if r.Method == http.MethodDelete && !strings.Contains(tail, "/") {
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			reply(200, map[string]any{"deleted": true, "id": tail}, funds.DeleteWalletCluster(ctx, tail))
			return
		}
		writeError(w, 405, "method not allowed")

	case rel == "batch/disperse":
		var req walletsvc.BatchDisperseRequest
		if !post() || !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, walletsvc.BindBatch(req, funds.PrepareBatchDisperse))
			return
		}
		batchReply(funds.RunBatchDisperse(ctx, req))

	case rel == "batch/consolidate":
		var req walletsvc.BatchConsolidateRequest
		if !post() || !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, walletsvc.BindBatch(req, funds.PrepareBatchConsolidate))
			return
		}
		batchReply(funds.RunBatchConsolidate(ctx, req))

	case rel == "batch/reclaim-rent":
		var req walletsvc.RentReclaimRequest
		if !post() || !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		if req.Execute && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, walletsvc.BindBatch(req, funds.PrepareReclaimRent))
			return
		}
		batchReply(funds.ScanReclaimRent(ctx, req))

	case rel == "batch/swap":
		var req walletsvc.BatchSwapRequest
		if !post() || !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, walletsvc.BindBatch(req, funds.PrepareBatchSolanaSwap))
			return
		}
		batchReply(funds.RunBatchSolanaSwap(ctx, req))

	default:
		writeError(w, 404, "not found")
	}
}
