package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/httpapi"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

// The session review is a prerequisite only. The signer still requires
// a distinct restore proof. Never retain passphrases or archive contents.
type clusterReview struct {
	members walletsvc.RecoveryEvidence
	digest  [32]byte
	expires time.Time
}

func (h *HTTPHandler) rememberClusterReview(session string, archive []byte, now time.Time, members walletsvc.RecoveryEvidence) bool {
	h.stepUpMu.Lock()
	defer h.stepUpMu.Unlock()
	if h.clusterReviews == nil {
		h.clusterReviews = make(map[string]clusterReview)
	}
	for k, v := range h.clusterReviews {
		if !now.Before(v.expires) {
			delete(h.clusterReviews, k)
		}
	}
	if _, exists := h.clusterReviews[session]; !exists && len(h.clusterReviews) >= 64 {
		return false
	}
	h.clusterReviews[session] = clusterReview{members, sha256.Sum256(archive), now.Add(5 * time.Minute)}
	return true
}

func (h *HTTPHandler) consumeClusterReview(session string, archive []byte, now time.Time) (walletsvc.RecoveryEvidence, bool) {
	h.stepUpMu.Lock()
	defer h.stepUpMu.Unlock()
	review, ok := h.clusterReviews[session]
	delete(h.clusterReviews, session)
	return review.members, ok && now.Before(review.expires) && review.digest == sha256.Sum256(archive)
}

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
		writeInputResult(w, 200, res, err)
	}
	switch {
	case rel == "clusters":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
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

	case rel == "clusters/import-recovery", rel == "clusters/preview-recovery":
		if !post() {
			return
		}
		preview := rel == "clusters/preview-recovery"
		action := "restore"
		if preview {
			action = "restore-preview"
		}
		callCtx, ok := authorize(action, "*")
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
		session := tokenHash(token)
		if preview {
			// Supersede a previous preview even if this archive fails to open.
			h.consumeClusterReview(session, nil, h.store.now())
			signer, err := funds.Backend()
			if err != nil || signer == nil {
				writeError(w, 503, "custody signer unavailable")
				return
			}
			rows, err := signer.PreviewEncryptedHDRootRecovery(callCtx, in.Archive, in.Passphrase)
			w.Header().Set("Cache-Control", "no-store")
			if err == nil && (len(rows) == 0 || !h.rememberClusterReview(session, in.Archive, h.store.now(), walletsvc.RecoveryMembers(rows))) {
				writeError(w, 409, "wallet preview unavailable")
				return
			}
			reply(200, rows, err)
			return
		}
		members, ok := h.consumeClusterReview(session, in.Archive, h.store.now())
		if !ok {
			writeError(w, 409, "preview wallet addresses again before restoring")
			return
		}
		cluster, wallets, err := funds.ImportWalletClusterHDRootRecovery(walletsvc.WithRecoveryEvidence(callCtx, members), in.Archive, in.Passphrase, in.Name, in.Count, in.Role, in.RPCURL)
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
