package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/hub"
)

func (h *HTTPHandler) handleHubRoute(w http.ResponseWriter, r *http.Request, token string) bool {
	ctx, q := r.Context(), r.URL.Query()
	method := func(want string) bool {
		if r.Method != want {
			writeError(w, 405, "method not allowed")
			return false
		}
		return true
	}
	post := func(dst any) bool {
		return method(http.MethodPost) && h.mutation(w, r) && h.csrf(w, r, token) && (dst == nil || decodeJSON(w, r, dst))
	}
	catalog := func() *hub.Service {
		rt, err := h.store.hubService()
		if err != nil {
			writeError(w, 500, err.Error())
			return nil
		}
		return rt
	}
	switch r.URL.Path {
	case "/api/v1/hub/packages":
		if !method(http.MethodGet) {
			return true
		}
		rt := catalog()
		if rt == nil {
			return true
		}
		view, err := rt.List(ctx)
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		writeJSON(w, 200, view)
		return true

	case "/api/v1/hub/publish":
		var req hub.PublishRequest
		if !post(&req) {
			return true
		}
		rt := catalog()
		if rt == nil {
			return true
		}
		pkg, pubErr := rt.Publish(ctx, req)
		hubReply(w, pkg, pubErr)
		return true

	case "/api/v1/hub/versions":
		if !method(http.MethodGet) {
			return true
		}
		pkgID := strings.TrimSpace(q.Get("id"))
		if pkgID == "" {
			writeError(w, 400, "id query parameter required")
			return true
		}
		rt := catalog()
		if rt == nil {
			return true
		}
		pkg, gErr := rt.GetVerified(ctx, pkgID)
		if gErr != nil {
			hubReply(w, nil, gErr)
			return true
		}
		versions, vErr := rt.ListVersions(ctx, pkgID)
		if vErr != nil {
			writeError(w, 500, vErr.Error())
			return true
		}
		writeJSON(w, 200, map[string]any{
			"packageId":      pkg.ID,
			"currentVersion": pkg.Version,
			"trustTier":      pkg.TrustTier,
			"versions":       versions,
		})
		return true

	case "/api/v1/hub/diff":
		if !method(http.MethodGet) {
			return true
		}
		pkgID := strings.TrimSpace(q.Get("id"))
		if pkgID == "" {
			writeError(w, 400, "id query parameter required")
			return true
		}
		version := strings.TrimSpace(q.Get("version"))
		against := strings.TrimSpace(q.Get("against"))
		diff, dErr := h.store.deployment.Diff(ctx, pkgID, version, against)
		hubReply(w, diff, dErr)
		return true

	case "/api/v1/hub/install":
		var req hub.InstallRequest
		if !post(&req) {
			return true
		}
		pkg, instErr := h.store.deployment.Install(ctx, req)
		hubReply(w, pkg, instErr)
		return true

	case "/api/v1/hub/fork":
		var req struct {
			PackageID  string               `json:"packageId"`
			Name       string               `json:"name,omitempty"`
			AuthorName string               `json:"authorName,omitempty"`
			Version    string               `json:"version,omitempty"`
			Bindings   *hub.InstallBindings `json:"bindings,omitempty"`
		}
		if !post(&req) {
			return true
		}
		res, fErr := h.store.deployment.ForkTask(ctx, req.PackageID, req.Name, req.AuthorName, req.Version, req.Bindings)
		hubReply(w, res, fErr)
		return true

	case "/api/v1/hub/export-task":
		var req struct {
			TaskID            string          `json:"taskId"`
			AuthorName        string          `json:"authorName,omitempty"`
			Description       string          `json:"description,omitempty"`
			Version           string          `json:"version,omitempty"`
			PriceMonthlyUSD   float64         `json:"priceMonthlyUsd,omitempty"`
			PriceMonthlyFCOD  float64         `json:"priceMonthlyFcod,omitempty"`
			IncludePaperProof bool            `json:"includePaperProof,omitempty"`
			ProofWindowDays   int             `json:"proofWindowDays,omitempty"`
			ForkedFrom        *hub.ForkOrigin `json:"forkedFrom,omitempty"`
		}
		if !post(&req) {
			return true
		}
		pkg, expErr := h.store.deployment.ExportTask(ctx, req.TaskID, req.AuthorName, req.Description, req.Version, req.PriceMonthlyUSD, req.PriceMonthlyFCOD, req.ForkedFrom, req.IncludePaperProof, req.ProofWindowDays)
		hubReply(w, pkg, expErr)
		return true

	case "/api/v1/hub/export-script":
		var req struct {
			ScriptID    string `json:"scriptId"`
			AuthorName  string `json:"authorName,omitempty"`
			Description string `json:"description,omitempty"`
			Version     string `json:"version,omitempty"`
			Category    string `json:"category,omitempty"`
		}
		if !post(&req) {
			return true
		}
		pkg, expErr := h.store.deployment.ExportScript(ctx, req.ScriptID, req.AuthorName, req.Description, req.Version, req.Category)
		hubReply(w, pkg, expErr)
		return true

	case "/api/v1/hub/sources":
		rt := catalog()
		if rt == nil {
			return true
		}
		switch r.Method {
		case http.MethodGet:
			sources, err := rt.ListSources(ctx)
			if err != nil {
				writeError(w, 500, err.Error())
				return true
			}
			writeJSON(w, 200, map[string]any{"sources": sources, "count": len(sources)})
			return true
		case http.MethodPost:
			var req struct {
				ID       string `json:"id,omitempty"`
				Name     string `json:"name,omitempty"`
				IndexURL string `json:"indexUrl"`
				Enabled  *bool  `json:"enabled,omitempty"`
			}
			if !post(&req) {
				return true
			}
			enabled := req.Enabled == nil || *req.Enabled
			allowLoopback := h.store.hubLoopbackAllowed()
			src, sErr := rt.UpsertSource(ctx, req.ID, req.Name, req.IndexURL, enabled, allowLoopback)
			hubReply(w, src, sErr)
			return true
		case http.MethodDelete:
			hasBody := r.ContentLength != 0
			if !h.v2Mutation(w, r, token, hasBody) {
				return true
			}
			sourceID := strings.TrimSpace(q.Get("id"))
			if hasBody {
				var body struct {
					ID string `json:"id"`
				}
				if !decodeJSON(w, r, &body) {
					return true
				}
				id := strings.TrimSpace(body.ID)
				if sourceID != "" && sourceID != id {
					writeError(w, 400, "conflicting source IDs")
					return true
				}
				sourceID = id
			}
			hubReply(w, map[string]any{"deleted": sourceID}, rt.DeleteSource(ctx, sourceID))
			return true
		default:
			writeError(w, 405, "method not allowed")
			return true
		}

	case "/api/v1/hub/wen-curves":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return true
		}
		rt, err := h.store.hubService()
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "hub unavailable")
			return true
		}
		curves, err := rt.InstalledWENCurves()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot read installed curves")
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"curves": curves, "count": len(curves)})
		return true

	case "/api/v1/hub/sync":
		var req struct {
			SourceURL string `json:"sourceUrl,omitempty"`
		}
		if !post(nil) || (r.ContentLength != 0 && !decodeJSON(w, r, &req)) {
			return true
		}
		res, syncErr := h.store.syncRemoteHubCatalog(ctx, req.SourceURL)
		if syncErr != nil {
			writeError(w, 502, syncErr.Error())
			return true
		}
		writeJSON(w, 200, res)
		return true

	}
	return false
}

func hubReply(w http.ResponseWriter, result any, err error) {
	if err == nil {
		writeJSON(w, 200, result)
		return
	}
	code := 400
	switch {
	case errors.Is(err, hub.ErrSignatureInvalid), errors.Is(err, hub.ErrMaintainerSignatureInvalid), errors.Is(err, hub.ErrLegacyManifestRejected), errors.Is(err, hub.ErrBuiltinImmutable), errors.Is(err, hub.ErrOfficialSourceProtected), errors.Is(err, hub.ErrBuiltInSourceLocked):
		code = 403
	case errors.Is(err, hub.ErrPackageNotFound), errors.Is(err, os.ErrNotExist):
		code = 404
	case errors.Is(err, hub.ErrVersionDowngrade), errors.Is(err, hub.ErrVersionConflict), errors.Is(err, hub.ErrAuthorMismatch), errors.Is(err, hub.ErrInstallHashMismatch), errors.Is(err, hub.ErrLocalCollision), errors.Is(err, hub.ErrSourceLimitReached):
		code = 409
	case errors.Is(err, hub.ErrPackageTooLarge):
		code = 413
	}
	writeError(w, code, err.Error())
}

func toolListHubPackages(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	rt, err := s.hubService()
	if err != nil {
		return nil, err
	}
	return rt.List(ctx)
}

func previewDraftHubInstall(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (agents.Draft, error) {
	var req hub.InstallRequest
	if err := decodeToolArgs(rawArgs, &req); err != nil {
		return agents.Draft{}, err
	}
	rt, err := s.hubService()
	if err != nil {
		return agents.Draft{}, err
	}
	review, err := rt.PreviewInstall(ctx, req)
	if err != nil {
		return agents.Draft{}, err
	}
	payload, err := json.Marshal(review)
	if err != nil {
		return agents.Draft{}, err
	}
	summary := fmt.Sprintf("kind=%s name=%q version=%s tier=%s pubkey=%.16s… payloadSha=%.16s preview=%q", review.Kind, review.Name, review.Version, review.TrustTier, review.AuthorPubKeyHex, review.PayloadSHA256, review.PayloadPreview)
	return agents.Draft{
		Title:       fmt.Sprintf("Install Community Hub Package (%s)", review.ID),
		Summary:     summary,
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftHubInstall(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var review hub.InstallReview
	if err := decodeToolArgs(rawArgs, &review); err != nil {
		return nil, err
	}
	return s.deployment.InstallReviewed(ctx, review)
}
