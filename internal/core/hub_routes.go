package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	switch r.URL.Path {
	case "/api/v1/hub/packages":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		rt, err := h.store.hubService()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		view, err := rt.List(r.Context())
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		writeJSON(w, 200, view)
		return true

	case "/api/v1/hub/publish":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return true
		}
		rt, err := h.store.hubService()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		var req hub.PublishRequest
		if !decodeJSON(w, r, &req) {
			return true
		}
		pkg, pubErr := rt.Publish(r.Context(), req)
		if pubErr != nil {
			code := 400
			if errors.Is(pubErr, hub.ErrSignatureInvalid) || errors.Is(pubErr, hub.ErrMaintainerSignatureInvalid) || errors.Is(pubErr, hub.ErrLegacyManifestRejected) || errors.Is(pubErr, hub.ErrBuiltinImmutable) || errors.Is(pubErr, hub.ErrOfficialSourceProtected) {
				code = 403
			} else if errors.Is(pubErr, hub.ErrVersionDowngrade) || errors.Is(pubErr, hub.ErrVersionConflict) || errors.Is(pubErr, hub.ErrAuthorMismatch) {
				code = 409
			} else if errors.Is(pubErr, hub.ErrPackageTooLarge) {
				code = 413
			}
			writeError(w, code, pubErr.Error())
			return true
		}
		writeJSON(w, 200, pkg)
		return true

	case "/api/v1/hub/versions":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		pkgID := strings.TrimSpace(r.URL.Query().Get("id"))
		if pkgID == "" {
			writeError(w, 400, "id query parameter required")
			return true
		}
		rt, err := h.store.hubService()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		pkg, gErr := rt.GetVerified(r.Context(), pkgID)
		if gErr != nil {
			code := 400
			if errors.Is(gErr, hub.ErrPackageNotFound) {
				code = 404
			}
			writeError(w, code, gErr.Error())
			return true
		}
		versions, vErr := rt.ListVersions(r.Context(), pkgID)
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
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		pkgID := strings.TrimSpace(r.URL.Query().Get("id"))
		if pkgID == "" {
			writeError(w, 400, "id query parameter required")
			return true
		}
		version := strings.TrimSpace(r.URL.Query().Get("version"))
		against := strings.TrimSpace(r.URL.Query().Get("against"))
		diff, dErr := h.store.deployment.Diff(r.Context(), pkgID, version, against)
		if dErr != nil {
			code := 400
			if errors.Is(dErr, hub.ErrPackageNotFound) {
				code = 404
			} else if errors.Is(dErr, hub.ErrSignatureInvalid) || errors.Is(dErr, hub.ErrMaintainerSignatureInvalid) {
				code = 403
			}
			writeError(w, code, dErr.Error())
			return true
		}
		writeJSON(w, 200, diff)
		return true

	case "/api/v1/hub/install":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return true
		}
		var req hub.InstallRequest
		if !decodeJSON(w, r, &req) {
			return true
		}
		pkg, instErr := h.store.deployment.Install(r.Context(), req)
		if instErr != nil {
			code := 400
			if errors.Is(instErr, hub.ErrSignatureInvalid) || errors.Is(instErr, hub.ErrMaintainerSignatureInvalid) {
				code = 403
			} else if errors.Is(instErr, hub.ErrPackageNotFound) {
				code = 404
			} else if errors.Is(instErr, hub.ErrInstallHashMismatch) || errors.Is(instErr, hub.ErrLocalCollision) {
				code = 409
			}
			writeError(w, code, instErr.Error())
			return true
		}
		writeJSON(w, 200, pkg)
		return true

	case "/api/v1/hub/fork":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return true
		}
		var req struct {
			PackageID  string               `json:"packageId"`
			Name       string               `json:"name,omitempty"`
			AuthorName string               `json:"authorName,omitempty"`
			Version    string               `json:"version,omitempty"`
			Bindings   *hub.InstallBindings `json:"bindings,omitempty"`
		}
		if !decodeJSON(w, r, &req) {
			return true
		}
		res, fErr := h.store.deployment.ForkTask(r.Context(), req.PackageID, req.Name, req.AuthorName, req.Version, req.Bindings)
		if fErr != nil {
			code := 400
			if errors.Is(fErr, hub.ErrSignatureInvalid) {
				code = 403
			} else if errors.Is(fErr, hub.ErrPackageNotFound) {
				code = 404
			}
			writeError(w, code, fErr.Error())
			return true
		}
		writeJSON(w, 200, res)
		return true

	case "/api/v1/hub/export-task":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return true
		}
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
		if !decodeJSON(w, r, &req) {
			return true
		}
		pkg, expErr := h.store.deployment.ExportTask(r.Context(), req.TaskID, req.AuthorName, req.Description, req.Version, req.PriceMonthlyUSD, req.PriceMonthlyFCOD, req.ForkedFrom, req.IncludePaperProof, req.ProofWindowDays)
		if expErr != nil {
			writeError(w, 400, expErr.Error())
			return true
		}
		writeJSON(w, 200, pkg)
		return true

	case "/api/v1/hub/export-script":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return true
		}
		var req struct {
			ScriptID    string `json:"scriptId"`
			AuthorName  string `json:"authorName,omitempty"`
			Description string `json:"description,omitempty"`
			Version     string `json:"version,omitempty"`
			Category    string `json:"category,omitempty"`
		}
		if !decodeJSON(w, r, &req) {
			return true
		}
		pkg, expErr := h.store.deployment.ExportScript(r.Context(), req.ScriptID, req.AuthorName, req.Description, req.Version, req.Category)
		if expErr != nil {
			code := 400
			if errors.Is(expErr, os.ErrNotExist) {
				code = 404
			}
			writeError(w, code, expErr.Error())
			return true
		}
		writeJSON(w, 200, pkg)
		return true

	case "/api/v1/hub/sources":
		rt, err := h.store.hubService()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		switch r.Method {
		case http.MethodGet:
			sources, err := rt.ListSources(r.Context())
			if err != nil {
				writeError(w, 500, err.Error())
				return true
			}
			writeJSON(w, 200, map[string]any{"sources": sources, "count": len(sources)})
			return true
		case http.MethodPost:
			if !h.mutation(w, r) || !h.csrf(w, r, token) {
				return true
			}
			var req struct {
				ID       string `json:"id,omitempty"`
				Name     string `json:"name,omitempty"`
				IndexURL string `json:"indexUrl"`
				Enabled  *bool  `json:"enabled,omitempty"`
			}
			if !decodeJSON(w, r, &req) {
				return true
			}
			enabled := true
			if req.Enabled != nil {
				enabled = *req.Enabled
			}
			allowLoopback := h.store.hubLoopbackAllowed()
			src, sErr := rt.UpsertSource(r.Context(), req.ID, req.Name, req.IndexURL, enabled, allowLoopback)
			if sErr != nil {
				code := 400
				if errors.Is(sErr, hub.ErrBuiltInSourceLocked) {
					code = 403
				} else if errors.Is(sErr, hub.ErrSourceLimitReached) {
					code = 409
				}
				writeError(w, code, sErr.Error())
				return true
			}
			writeJSON(w, 200, src)
			return true
		case http.MethodDelete:
			if !h.mutation(w, r) || !h.csrf(w, r, token) {
				return true
			}
			sourceID := strings.TrimSpace(r.URL.Query().Get("id"))
			if sourceID == "" && r.ContentLength > 0 {
				var body struct {
					ID string `json:"id"`
				}
				if decodeJSON(w, r, &body) {
					sourceID = strings.TrimSpace(body.ID)
				}
			}
			if delErr := rt.DeleteSource(r.Context(), sourceID); delErr != nil {
				code := 400
				if errors.Is(delErr, hub.ErrPackageNotFound) {
					code = 404
				}
				writeError(w, code, delErr.Error())
				return true
			}
			writeJSON(w, 200, map[string]any{"deleted": sourceID})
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
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return true
		}
		var req struct {
			SourceURL string `json:"sourceUrl,omitempty"`
		}
		if r.ContentLength > 0 {
			if !decodeJSON(w, r, &req) {
				return true
			}
		}
		res, syncErr := h.store.syncRemoteHubCatalog(r.Context(), req.SourceURL)
		if syncErr != nil {
			writeError(w, 502, syncErr.Error())
			return true
		}
		writeJSON(w, 200, res)
		return true

	}
	return false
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
	req.ID = strings.ToLower(strings.TrimSpace(req.ID))
	if req.ID == "" {
		return agents.Draft{}, errors.New("hub package id required")
	}
	if s == nil {
		return agents.Draft{}, errors.New("hub store unavailable")
	}
	rt, err := s.hubService()
	if err != nil || rt == nil {
		return agents.Draft{}, errors.New("hub runtime unavailable")
	}
	pkg, err := rt.GetVersion(ctx, req.ID, strings.TrimSpace(req.Version))
	if err != nil {
		return agents.Draft{}, err
	}
	sum := sha256.Sum256([]byte(pkg.Payload))
	fullHash := hex.EncodeToString(sum[:])
	digest := fullHash[:16]
	snippet := strings.TrimSpace(pkg.Payload)
	if len(snippet) > 220 {
		snippet = snippet[:220] + "…"
	}
	authorKey := pkg.AuthorPubKeyHex
	if len(authorKey) > 16 {
		authorKey = authorKey[:16] + "…"
	}
	summary := fmt.Sprintf("kind=%s name=%q version=%s tier=%s pubkey=%s payloadSha=%s preview=%q", pkg.Kind, pkg.Name, pkg.Version, pkg.TrustTier, authorKey, digest, snippet)
	payloadObj := map[string]any{
		"id":              pkg.ID,
		"version":         pkg.Version,
		"kind":            pkg.Kind,
		"name":            pkg.Name,
		"authorPubKeyHex": pkg.AuthorPubKeyHex,
		"payloadSha256":   fullHash,
		"payloadPreview":  snippet,
	}
	payload, _ := json.Marshal(payloadObj)
	return agents.Draft{
		Title:       fmt.Sprintf("Install Community Hub Package (%s)", pkg.ID),
		Summary:     summary,
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftHubInstall(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var req struct {
		ID               string `json:"id"`
		Version          string `json:"version,omitempty"`
		Kind             string `json:"kind,omitempty"`
		Name             string `json:"name,omitempty"`
		AuthorPubKeyHex  string `json:"authorPubKeyHex,omitempty"`
		PayloadSHA256    string `json:"payloadSha256,omitempty"`
		PayloadPreview   string `json:"payloadPreview,omitempty"`
		OverwriteConfirm bool   `json:"overwriteConfirm,omitempty"`
		InstallAsCopy    bool   `json:"installAsCopy,omitempty"`
	}
	if err := decodeToolArgs(rawArgs, &req); err != nil {
		return nil, err
	}
	req.ID = strings.ToLower(strings.TrimSpace(req.ID))
	req.PayloadSHA256 = strings.ToLower(strings.TrimSpace(req.PayloadSHA256))
	req.AuthorPubKeyHex = strings.ToLower(strings.TrimSpace(req.AuthorPubKeyHex))
	if req.ID == "" || req.PayloadSHA256 == "" || req.AuthorPubKeyHex == "" {
		return nil, errors.New("hub install approval requires pinned id, authorPubKeyHex, and payloadSha256 (TOCTOU blocked)")
	}
	rt, err := s.hubService()
	if err != nil {
		return nil, err
	}
	verifiedPkg, err := rt.GetVersion(ctx, req.ID, strings.TrimSpace(req.Version))
	if err != nil {
		return nil, err
	}
	actualSum := sha256.Sum256([]byte(verifiedPkg.Payload))
	if !strings.EqualFold(hex.EncodeToString(actualSum[:]), req.PayloadSHA256) {
		return nil, errors.New("hub package payload changed since approval preview (TOCTOU blocked)")
	}
	if !strings.EqualFold(verifiedPkg.AuthorPubKeyHex, req.AuthorPubKeyHex) {
		return nil, errors.New("hub package author key changed since approval preview (TOCTOU blocked)")
	}
	return s.deployment.Install(ctx, hub.InstallRequest{
		ID:               req.ID,
		Version:          strings.TrimSpace(req.Version),
		PayloadSHA256:    req.PayloadSHA256,
		OverwriteConfirm: req.OverwriteConfirm,
		InstallAsCopy:    req.InstallAsCopy,
	})
}
