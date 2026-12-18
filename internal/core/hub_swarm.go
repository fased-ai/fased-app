package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/cloud"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/swarm"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type stage6Runtime struct {
	hub   *hub.Service
	swarm *swarm.Service
}

var (
	stage6RuntimeMu sync.RWMutex
	stage6Runtimes  = map[*Store]*stage6Runtime{}
)

func init() {
	registerStoreCloseHook(func(s *Store) {
		_ = s.closeStage6Runtime()
	})
	stage6RouteHook = func(h *HTTPHandler, w http.ResponseWriter, r *http.Request, token string) bool {
		return h.handleStage6Route(w, r, token)
	}
	swarmRelayHook = func(h *HTTPHandler, w http.ResponseWriter, r *http.Request) {
		h.handleSwarmRelay(w, r)
	}
}

func (s *Store) ensureStage6Runtime() (*stage6Runtime, error) {
	if s == nil {
		return nil, venuecrypto.ErrUnavailable
	}
	stage6RuntimeMu.RLock()
	rt := stage6Runtimes[s]
	stage6RuntimeMu.RUnlock()
	if rt != nil {
		return rt, nil
	}
	stage6RuntimeMu.Lock()
	defer stage6RuntimeMu.Unlock()
	if rt := stage6Runtimes[s]; rt != nil {
		return rt, nil
	}
	hubSvc, err := hub.NewService(hub.Config{
		DataDir:     s.dir,
		FixtureMode: s.providerFixture || s.dir == "",
		Now:         s.now,
	})
	if err != nil {
		return nil, err
	}
	swarmSvc, err := swarm.NewService(swarm.Config{
		DataDir:      s.dir,
		FixtureMode:  s.providerFixture || s.dir == "",
		Now:          s.now,
		SecretSource: s.taskSecrets,
	})
	if err != nil {
		_ = hubSvc.Close()
		return nil, err
	}
	rt = &stage6Runtime{hub: hubSvc, swarm: swarmSvc}
	stage6Runtimes[s] = rt
	return rt, nil
}

func (s *Store) swarmService() (*swarm.Service, error) {
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return nil, err
	}
	return rt.swarm, nil
}

func (s *Store) configureStage6MainnetCapped(maxOrderMicroUSD uint64) error {
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return err
	}
	return rt.swarm.ConfigureMainnetCapped(maxOrderMicroUSD)
}

func (s *Store) closeStage6Runtime() error {
	if s == nil {
		return nil
	}
	stage6RuntimeMu.Lock()
	rt := stage6Runtimes[s]
	delete(stage6Runtimes, s)
	stage6RuntimeMu.Unlock()
	if rt == nil {
		return nil
	}
	var firstErr error
	if rt.hub != nil {
		firstErr = rt.hub.Close()
	}
	if rt.swarm != nil {
		if err := rt.swarm.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (h *HTTPHandler) handleStage6Route(w http.ResponseWriter, r *http.Request, token string) bool {
	switch r.URL.Path {
	case "/api/v1/hub/packages":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		rt, err := h.store.ensureStage6Runtime()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		view, err := rt.hub.List(r.Context())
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
		rt, err := h.store.ensureStage6Runtime()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		var req hub.PublishRequest
		if !decodeJSON(w, r, &req) {
			return true
		}
		pkg, pubErr := rt.hub.Publish(r.Context(), req)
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
		rt, err := h.store.ensureStage6Runtime()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		pkg, gErr := rt.hub.GetVerified(r.Context(), pkgID)
		if gErr != nil {
			code := 400
			if errors.Is(gErr, hub.ErrPackageNotFound) {
				code = 404
			}
			writeError(w, code, gErr.Error())
			return true
		}
		versions, vErr := rt.hub.ListVersions(r.Context(), pkgID)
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
		diff, dErr := h.store.buildHubPackageDiff(r.Context(), pkgID, version, against)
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
		pkg, instErr := h.store.installAndDeployHubPackageWithRequest(r.Context(), req)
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
		res, fErr := h.store.forkHubTaskFlowPackage(r.Context(), req.PackageID, req.Name, req.AuthorName, req.Version, req.Bindings)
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
			PublishRemote     bool            `json:"publishRemote,omitempty"`
			IncludePaperProof bool            `json:"includePaperProof,omitempty"`
			ProofWindowDays   int             `json:"proofWindowDays,omitempty"`
			ForkedFrom        *hub.ForkOrigin `json:"forkedFrom,omitempty"`
		}
		if !decodeJSON(w, r, &req) {
			return true
		}
		pkg, expErr := h.store.exportTaskAsHubPackageWithOptions(r.Context(), req.TaskID, req.AuthorName, req.Description, req.Version, req.PriceMonthlyUSD, req.PriceMonthlyFCOD, req.ForkedFrom, req.IncludePaperProof, req.ProofWindowDays)
		if expErr != nil {
			writeError(w, 400, expErr.Error())
			return true
		}
		if req.PublishRemote {
			if err := h.store.publishHubPackageRemote(r.Context(), pkg); err != nil {
				writeError(w, 502, fmt.Sprintf("saved locally but remote publish failed: %v", err))
				return true
			}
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
			ScriptID      string `json:"scriptId"`
			AuthorName    string `json:"authorName,omitempty"`
			Description   string `json:"description,omitempty"`
			Version       string `json:"version,omitempty"`
			Category      string `json:"category,omitempty"`
			PublishRemote bool   `json:"publishRemote,omitempty"`
		}
		if !decodeJSON(w, r, &req) {
			return true
		}
		pkg, expErr := h.store.exportScriptAsHubPackage(r.Context(), req.ScriptID, req.AuthorName, req.Description, req.Version, req.Category)
		if expErr != nil {
			code := 400
			if errors.Is(expErr, os.ErrNotExist) {
				code = 404
			}
			writeError(w, code, expErr.Error())
			return true
		}
		if req.PublishRemote {
			if err := h.store.publishHubPackageRemote(r.Context(), pkg); err != nil {
				writeError(w, 502, fmt.Sprintf("saved locally but remote publish failed: %v", err))
				return true
			}
		}
		writeJSON(w, 200, pkg)
		return true

	case "/api/v1/hub/sources":
		rt, err := h.store.ensureStage6Runtime()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		switch r.Method {
		case http.MethodGet:
			sources, err := rt.hub.ListSources(r.Context())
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
			cloudStateMu.Lock()
			allowLoopback := h.store.providerFixture || cloudAllowLoopbackForTest[h.store]
			cloudStateMu.Unlock()
			src, sErr := rt.hub.UpsertSource(r.Context(), req.ID, req.Name, req.IndexURL, enabled, allowLoopback)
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
			if delErr := rt.hub.DeleteSource(r.Context(), sourceID); delErr != nil {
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

	case "/api/v1/hub/wen-curves":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		curves, cErr := h.store.listInstalledHubWENCurves()
		if cErr != nil {
			writeError(w, 500, cErr.Error())
			return true
		}
		writeJSON(w, 200, map[string]any{
			"curves": curves,
			"count":  len(curves),
		})
		return true

	case "/api/v1/swarm/status":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		rt, err := h.store.ensureStage6Runtime()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		st, err := rt.swarm.Status(r.Context())
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		writeJSON(w, 200, st)
		return true

	case "/api/v1/swarm/config":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return true
		}
		rt, err := h.store.ensureStage6Runtime()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		var patch swarm.ConfigPatch
		if !decodeJSON(w, r, &patch) {
			return true
		}
		cfg, cfgErr := rt.swarm.SetConfig(r.Context(), patch)
		if cfgErr != nil {
			code := 400
			if errors.Is(cfgErr, swarm.ErrLiveCopyDisabled) {
				code = 403
			}
			writeError(w, code, cfgErr.Error())
			return true
		}
		writeJSON(w, 200, cfg)
		return true

	case "/api/v1/swarm/peers":
		rt, err := h.store.ensureStage6Runtime()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		switch r.Method {
		case http.MethodGet:
			peers, err := rt.swarm.ListPeers(r.Context())
			if err != nil {
				writeError(w, 500, err.Error())
				return true
			}
			writeJSON(w, 200, map[string]any{"peers": peers, "count": len(peers)})
			return true
		case http.MethodPost:
			if !h.mutation(w, r) || !h.csrf(w, r, token) {
				return true
			}
			var in swarm.PeerInput
			if !decodeJSON(w, r, &in) {
				return true
			}
			peer, err := rt.swarm.AddPeer(r.Context(), in)
			if err != nil {
				writeError(w, 400, err.Error())
				return true
			}
			writeJSON(w, 200, peer)
			return true
		default:
			writeError(w, 405, "method not allowed")
			return true
		}

	case "/api/v1/swarm/signals":
		rt, err := h.store.ensureStage6Runtime()
		if err != nil {
			writeError(w, 500, err.Error())
			return true
		}
		switch r.Method {
		case http.MethodGet:
			limit := 25
			if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
				if v, pErr := strconv.Atoi(raw); pErr == nil && v > 0 && v <= 200 {
					limit = v
				}
			}
			signals, err := rt.swarm.ListSignals(r.Context(), limit)
			if err != nil {
				writeError(w, 500, err.Error())
				return true
			}
			writeJSON(w, 200, map[string]any{"signals": signals, "count": len(signals), "untrusted": true})
			return true
		case http.MethodPost:
			if !h.mutation(w, r) || !h.csrf(w, r, token) {
				return true
			}
			var raw map[string]any
			if !decodeJSON(w, r, &raw) {
				return true
			}
			reEncoded, _ := json.Marshal(raw)
			if _, hasSig := raw["signatureHex"]; hasSig {
				var env swarm.Envelope
				if err := json.Unmarshal(reEncoded, &env); err != nil {
					writeError(w, 400, err.Error())
					return true
				}
				ing, err := rt.swarm.IngestEnvelope(r.Context(), env)
				if err != nil {
					code := 400
					if errors.Is(err, swarm.ErrSwarmDisabled) || errors.Is(err, swarm.ErrInvalidSignature) || errors.Is(err, swarm.ErrReplayDetected) || errors.Is(err, swarm.ErrTimestampSkew) || errors.Is(err, swarm.ErrUnknownPeer) {
						code = 403
					}
					writeError(w, code, err.Error())
					return true
				}
				writeJSON(w, 200, ing)
				return true
			}
			var in swarm.SignalInput
			if err := json.Unmarshal(reEncoded, &in); err != nil {
				writeError(w, 400, err.Error())
				return true
			}
			env, err := rt.swarm.BroadcastSignal(r.Context(), in)
			if err != nil {
				code := 400
				if errors.Is(err, swarm.ErrSwarmDisabled) {
					code = 403
				}
				writeError(w, code, err.Error())
				return true
			}
			writeJSON(w, 200, env)
			return true
		default:
			writeError(w, 405, "method not allowed")
			return true
		}
	}
	return false
}

func toolListHubPackages(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return nil, err
	}
	return rt.hub.List(ctx)
}

func toolGetSwarmStatus(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return nil, err
	}
	return rt.swarm.Status(ctx)
}

func toolListSwarmSignals(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return nil, err
	}
	signals, err := rt.swarm.ListSignals(ctx, 25)
	if err != nil {
		return nil, err
	}
	return map[string]any{"signals": signals, "count": len(signals), "untrusted": true}, nil
}

func previewDraftHubInstall(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	var req hub.InstallRequest
	if err := decodeToolArgs(rawArgs, &req); err != nil {
		return approvalDraft{}, err
	}
	req.ID = strings.ToLower(strings.TrimSpace(req.ID))
	if req.ID == "" {
		return approvalDraft{}, errors.New("hub package id required")
	}
	if s == nil {
		return approvalDraft{}, errors.New("hub store unavailable")
	}
	rt, err := s.ensureStage6Runtime()
	if err != nil || rt == nil || rt.hub == nil {
		return approvalDraft{}, errors.New("hub runtime unavailable")
	}
	pkg, err := rt.hub.GetVersion(ctx, req.ID, strings.TrimSpace(req.Version))
	if err != nil {
		return approvalDraft{}, err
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
	return approvalDraft{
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
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return nil, err
	}
	verifiedPkg, err := rt.hub.GetVersion(ctx, req.ID, strings.TrimSpace(req.Version))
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
	return s.installAndDeployHubPackageWithRequest(ctx, hub.InstallRequest{
		ID:               req.ID,
		Version:          strings.TrimSpace(req.Version),
		PayloadSHA256:    req.PayloadSHA256,
		OverwriteConfirm: req.OverwriteConfirm,
		InstallAsCopy:    req.InstallAsCopy,
	})
}

func previewDraftSwarmSignal(_ context.Context, _ *Store, _ string, rawArgs json.RawMessage) (approvalDraft, error) {
	var in swarm.SignalInput
	if err := decodeToolArgs(rawArgs, &in); err != nil {
		return approvalDraft{}, err
	}
	if strings.TrimSpace(in.Symbol) == "" || strings.TrimSpace(in.Thesis) == "" {
		return approvalDraft{}, errors.New("swarm signal symbol and thesis required")
	}
	payload, _ := json.Marshal(in)
	return approvalDraft{
		Title:       fmt.Sprintf("Draft Swarm Signal (%s %s)", strings.ToUpper(strings.TrimSpace(in.Direction)), strings.ToUpper(strings.TrimSpace(in.Symbol))),
		Summary:     "Broadcast signed advisory signal (untrusted=true, shadow/paper only).",
		PayloadJSON: string(payload),
	}, nil
}

func executeDraftSwarmSignal(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var in swarm.SignalInput
	if err := decodeToolArgs(rawArgs, &in); err != nil {
		return nil, err
	}
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return nil, err
	}
	return rt.swarm.BroadcastSignal(ctx, in)
}

func (s *Store) installAndDeployHubPackage(ctx context.Context, packageID string) (hub.Package, error) {
	return s.installAndDeployHubPackageWithRequest(ctx, hub.InstallRequest{ID: packageID})
}

func (s *Store) installAndDeployHubPackageWithBindings(ctx context.Context, packageID string, bindings *hub.InstallBindings) (hub.Package, error) {
	return s.installAndDeployHubPackageWithRequest(ctx, hub.InstallRequest{ID: packageID, Bindings: bindings})
}

func (s *Store) installAndDeployHubPackageWithRequest(ctx context.Context, req hub.InstallRequest) (hub.Package, error) {
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return hub.Package{}, err
	}
	cleanID := strings.ToLower(strings.TrimSpace(req.ID))
	cleanVer := strings.TrimSpace(req.Version)
	var verifiedPkg hub.Package
	if cleanVer != "" {
		verifiedPkg, err = rt.hub.GetVersion(ctx, cleanID, cleanVer)
	} else {
		verifiedPkg, err = rt.hub.GetVerified(ctx, cleanID)
	}
	if err != nil {
		return hub.Package{}, err
	}
	if wantHash := strings.ToLower(strings.TrimSpace(req.PayloadSHA256)); wantHash != "" {
		if !strings.EqualFold(verifiedPkg.PayloadSHA256, wantHash) {
			return hub.Package{}, hub.ErrInstallHashMismatch
		}
	}
	target, summary, err := s.deployHubPackageWithOptions(ctx, verifiedPkg, req)
	if err != nil {
		return hub.Package{}, err
	}
	pkg, err := rt.hub.Install(ctx, cleanID)
	if err != nil {
		return hub.Package{}, err
	}
	pkg.Version = verifiedPkg.Version
	pkg.Payload = verifiedPkg.Payload
	pkg.PayloadSHA256 = verifiedPkg.PayloadSHA256
	pkg.DeployedTarget = target
	pkg.DeployedSummary = summary
	return pkg, nil
}

type hubTaskFlowPayload struct {
	SchemaVersion        int                       `json:"schemaVersion,omitempty"`
	Name                 string                    `json:"name"`
	GoalDomain           string                    `json:"goalDomain"`
	GoalObjective        string                    `json:"goalObjective"`
	ScheduleKind         string                    `json:"scheduleKind"`
	IntervalSec          int64                     `json:"intervalSec,omitempty"`
	CronExpr             string                    `json:"cronExpr,omitempty"`
	ScheduleSpec         *tasks.ScheduleSpec       `json:"scheduleSpec,omitempty"`
	ExecMode             string                    `json:"execMode"`
	Venue                string                    `json:"venue,omitempty"`
	Symbol               string                    `json:"symbol,omitempty"`
	Cluster              string                    `json:"cluster,omitempty"`
	NotificationChannels []string                  `json:"notificationChannels,omitempty"`
	Attachments          *tasks.TaskAttachments    `json:"attachments,omitempty"`
	Constraints          *tasks.TaskConstraints    `json:"constraints,omitempty"`
	ReflectionPolicy     *tasks.ReflectionPolicy   `json:"reflectionPolicy,omitempty"`
	WorkflowGraph        *tasks.WorkflowGraph      `json:"workflowGraph,omitempty"`
	Requires             *hub.WorkflowBindingSlots `json:"requires,omitempty"`
	Capabilities         *hub.WorkflowCapabilities `json:"capabilities,omitempty"`
	ForkedFrom           *hub.ForkOrigin           `json:"forkedFrom,omitempty"`
	ProofReceipts        *hub.ProofReceipts        `json:"proofReceipts,omitempty"`
}

var (
	exportURLCredRe   = regexp.MustCompile(`(?i)(https?://)([^/\s:@]+):([^/\s@]+)@`)
	exportQueryTokRe  = regexp.MustCompile(`(?i)([?&](?:api[_-]?key|apikey|token|secret|password|passphrase|auth|bearer|signature|sig)=)[^&\s"'` + "`" + `]+`)
	exportBearerRe    = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	exportSecretKeyRe = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{12,}|ghp_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{12,})`)
)

func isSensitiveExportKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	switch lk {
	case "wallethandle", "walletid", "accountid", "broker", "apikey", "api_key", "secret", "privatekey", "private_key",
		"passphrase", "password", "token", "accesstoken", "refreshtoken", "authorization", "cookie", "headers", "header",
		"webhooksecret", "webhookurl", "webhook_url", "credentials", "bearer", "x-api-key", "chatid", "chat_id", "telegramtoken":
		return true
	}
	for _, needle := range []string{"secret", "apikey", "api_key", "privatekey", "private_key", "passphrase", "password", "authorization", "bearer", "webhook"} {
		if strings.Contains(lk, needle) {
			return true
		}
	}
	return false
}

func sanitizeTextForExport(raw string) string {
	if raw == "" {
		return ""
	}
	out := exportURLCredRe.ReplaceAllString(raw, "${1}[REDACTED]@")
	out = exportQueryTokRe.ReplaceAllString(out, "${1}[REDACTED]")
	out = exportBearerRe.ReplaceAllString(out, "${1}[REDACTED]")
	out = exportSecretKeyRe.ReplaceAllString(out, "[REDACTED]")
	return out
}

func sanitizeExportValue(v any, depth int) any {
	if depth > 8 || v == nil {
		return nil
	}
	switch x := v.(type) {
	case string:
		return sanitizeTextForExport(x)
	case map[string]any:
		clean := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveExportKey(k) {
				continue
			}
			clean[k] = sanitizeExportValue(val, depth+1)
		}
		return clean
	case []any:
		clean := make([]any, 0, len(x))
		for _, item := range x {
			clean = append(clean, sanitizeExportValue(item, depth+1))
		}
		return clean
	default:
		return v
	}
}

func sanitizeWorkflowGraphForExport(g *tasks.WorkflowGraph) *tasks.WorkflowGraph {
	if g == nil {
		return nil
	}
	clone := *g
	if len(g.Edges) > 0 {
		clone.Edges = make([]tasks.WorkflowEdge, len(g.Edges))
		for i, e := range g.Edges {
			clone.Edges[i] = e
			if len(e.PayloadMap) > 0 {
				pm := make(map[string]string, len(e.PayloadMap))
				for k, val := range e.PayloadMap {
					if isSensitiveExportKey(k) {
						continue
					}
					pm[k] = sanitizeTextForExport(val)
				}
				clone.Edges[i].PayloadMap = pm
			}
		}
	}
	if len(g.Nodes) > 0 {
		clone.Nodes = make([]tasks.WorkflowNode, len(g.Nodes))
		for i, n := range g.Nodes {
			clone.Nodes[i] = n
			clone.Nodes[i].Label = sanitizeTextForExport(n.Label)
			if len(n.Config) > 0 {
				if clean, ok := sanitizeExportValue(n.Config, 0).(map[string]any); ok {
					clone.Nodes[i].Config = clean
				}
			}
		}
	}
	return &clone
}

func serializeTaskNonCustodialPayload(t tasks.Task) hubTaskFlowPayload {
	graph := t.WorkflowGraph
	if graph == nil {
		def := tasks.DefaultWorkflowGraphForTask(t)
		graph = &def
	}
	spec := t.ScheduleSpec
	spec.RunAt = 0
	var attPtr *tasks.TaskAttachments
	if t.Attachments.PersonaID != "" || len(t.Attachments.SkillIDs) > 0 || t.Attachments.StrategyID != "" || t.Attachments.ScriptID != "" || t.Attachments.AIProvider != "" || t.Attachments.AIModel != "" || t.Attachments.HybridCadenceSec != 0 || t.Attachments.PromptTemplate != "" {
		cp := t.Attachments
		cp.PromptTemplate = sanitizeTextForExport(cp.PromptTemplate)
		if len(t.Attachments.SkillIDs) > 0 {
			cp.SkillIDs = append([]string(nil), t.Attachments.SkillIDs...)
		}
		attPtr = &cp
	}
	var conPtr *tasks.TaskConstraints
	if t.Constraints != (tasks.TaskConstraints{}) {
		cp := t.Constraints
		conPtr = &cp
	}
	var refPtr *tasks.ReflectionPolicy
	if t.ReflectionPolicy != (tasks.ReflectionPolicy{}) {
		cp := t.ReflectionPolicy
		refPtr = &cp
	}
	var notify []string
	if len(t.ExecutionBinding.NotificationChannels) > 0 {
		notify = append([]string(nil), t.ExecutionBinding.NotificationChannels...)
	}
	cleanGraph := sanitizeWorkflowGraphForExport(graph)
	slots, caps := hub.ExtractWorkflowMetadata(string(t.ExecMode), t.ExecutionBinding.Venue, t.Attachments.ScriptID, cleanGraph)
	return hubTaskFlowPayload{
		SchemaVersion:        3,
		Name:                 sanitizeTextForExport(t.Name),
		GoalDomain:           string(t.GoalDomain),
		GoalObjective:        sanitizeTextForExport(t.GoalObjective),
		ScheduleKind:         string(t.ScheduleKind),
		IntervalSec:          spec.IntervalSec,
		CronExpr:             spec.CronExpr,
		ScheduleSpec:         &spec,
		ExecMode:             string(t.ExecMode),
		Venue:                t.ExecutionBinding.Venue,
		Symbol:               t.ExecutionBinding.Symbol,
		Cluster:              t.ExecutionBinding.Cluster,
		NotificationChannels: notify,
		Attachments:          attPtr,
		Constraints:          conPtr,
		ReflectionPolicy:     refPtr,
		WorkflowGraph:        cleanGraph,
		Requires:             &slots,
		Capabilities:         &caps,
	}
}

func prettyFormatHubPayload(kind, payload string) string {
	trimmed := strings.TrimSpace(payload)
	if kind == hub.KindFasedScript || trimmed == "" {
		return payload
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(trimmed), "", "  "); err == nil {
		return buf.String()
	}
	return payload
}

func (s *Store) buildHubPackageDiff(ctx context.Context, pkgID, version, against string) (hub.PackageDiff, error) {
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return hub.PackageDiff{}, err
	}
	targetPkg, err := rt.hub.GetVersion(ctx, pkgID, version)
	if err != nil {
		return hub.PackageDiff{}, err
	}
	targetFormatted := prettyFormatHubPayload(targetPkg.Kind, targetPkg.Payload)
	targetLabel := fmt.Sprintf("Hub v%s", targetPkg.Version)

	mode := strings.ToLower(strings.TrimSpace(against))
	if mode == "" {
		mode = "local"
	}

	var basePayload string
	var baseLabel string

	if mode == "local" {
		switch targetPkg.Kind {
		case hub.KindFasedScript:
			if ql, qErr := s.quantLabService(); qErr == nil {
				if rec, ok, gErr := ql.GetScript(ctx, targetPkg.ID); gErr == nil && ok {
					basePayload = rec.Source
					baseLabel = fmt.Sprintf("Local script (%s)", rec.ID)
				}
			}
		case hub.KindTaskFlow:
			if eng, tErr := s.tasksEngine(); tErr == nil {
				if existingTasks, lErr := eng.Store().ListTasks(ctx, tasks.TaskFilter{}); lErr == nil {
					for _, tk := range existingTasks {
						if tk.TemplateID == targetPkg.ID || strings.EqualFold(strings.TrimSpace(tk.Name), strings.TrimSpace(targetPkg.Name)) {
							if b, mErr := json.Marshal(serializeTaskNonCustodialPayload(tk)); mErr == nil {
								basePayload = prettyFormatHubPayload(targetPkg.Kind, string(b))
								baseLabel = fmt.Sprintf("Local workflow (%s)", tk.ID)
							}
							break
						}
					}
				}
			}
		}
	}

	if baseLabel == "" {
		if vers, vErr := rt.hub.ListVersions(ctx, targetPkg.ID); vErr == nil {
			for _, v := range vers {
				if v.Version != targetPkg.Version {
					if prevPkg, gErr := rt.hub.GetVersion(ctx, targetPkg.ID, v.Version); gErr == nil {
						basePayload = prettyFormatHubPayload(prevPkg.Kind, prevPkg.Payload)
						baseLabel = fmt.Sprintf("Hub v%s", prevPkg.Version)
						mode = "previous"
						break
					}
				}
			}
		}
	}
	if baseLabel == "" {
		baseLabel = "Empty (new package)"
	}

	lines, adds, dels := hub.ComputeLineDiff(basePayload, targetFormatted)
	return hub.PackageDiff{
		PackageID:     targetPkg.ID,
		Version:       targetPkg.Version,
		TrustTier:     targetPkg.TrustTier,
		BaseLabel:     baseLabel,
		TargetLabel:   targetLabel,
		Against:       mode,
		Changed:       adds > 0 || dels > 0,
		Additions:     adds,
		Deletions:     dels,
		Lines:         lines,
		BasePayload:   basePayload,
		TargetPayload: targetFormatted,
	}, nil
}

func hubCopyTargetID(baseID string) string {
	clean := strings.ToLower(strings.TrimSpace(baseID))
	if !strings.HasPrefix(clean, "hub-") {
		clean = "hub-" + clean
	} else {
		clean = clean + "-copy"
	}
	if len(clean) > 64 {
		clean = strings.TrimRight(clean[:64], "-")
	}
	return clean
}

func (s *Store) pauseAndTaintTasksUsingScript(ctx context.Context, scriptID string) {
	eng, err := s.tasksEngine()
	if err != nil || eng == nil {
		return
	}
	list, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{})
	if err != nil {
		return
	}
	for _, tk := range list {
		uses := strings.EqualFold(strings.TrimSpace(tk.Attachments.ScriptID), scriptID)
		if !uses && tk.WorkflowGraph != nil {
			for _, n := range tk.WorkflowGraph.Nodes {
				if sid, ok := n.Config["scriptId"].(string); ok && strings.EqualFold(strings.TrimSpace(sid), scriptID) {
					uses = true
					break
				}
			}
		}
		if !uses {
			continue
		}
		updated := tk
		updated.Tainted = true
		if updated.ApprovalPolicy != tasks.ApprovalManual {
			updated.ApprovalPolicy = tasks.ApprovalManual
		}
		if updated.Status == tasks.StatusActive {
			updated.Status = tasks.StatusPaused
			updated.LastError = "bound script overwritten by Hub package; owner re-review required"
		}
		_, _ = eng.Store().UpdateTask(ctx, updated)
	}
}

func (s *Store) deployHubPackage(ctx context.Context, pkg hub.Package) (string, string, error) {
	return s.deployHubPackageWithOptions(ctx, pkg, hub.InstallRequest{ID: pkg.ID})
}

func (s *Store) deployHubPackageWithBindings(ctx context.Context, pkg hub.Package, bindings *hub.InstallBindings) (string, string, error) {
	return s.deployHubPackageWithOptions(ctx, pkg, hub.InstallRequest{ID: pkg.ID, Bindings: bindings})
}

func (s *Store) deployHubPackageWithOptions(ctx context.Context, pkg hub.Package, req hub.InstallRequest) (string, string, error) {
	bindings := req.Bindings
	switch pkg.Kind {
	case hub.KindFasedScript:
		ql, err := s.quantLabService()
		if err != nil {
			return "", "", err
		}
		targetID := pkg.ID
		overwritingLocal := false
		if existing, found, gErr := ql.GetScript(ctx, targetID); gErr == nil && found {
			if existing.BuiltIn || !existing.UntrustedHub {
				if req.InstallAsCopy {
					targetID = hubCopyTargetID(pkg.ID)
				} else if !req.OverwriteConfirm {
					return "", "", fmt.Errorf("%w: local custom script %q already exists", hub.ErrLocalCollision, targetID)
				} else if existing.BuiltIn {
					return "", "", errors.New("built-in FasedScript template cannot be overwritten; install as copy")
				} else {
					overwritingLocal = true
				}
			}
		}
		isUntrustedHub := pkg.TrustTier != hub.TrustTierBuiltin
		if _, err := ql.SaveScript(ctx, quantlab.ScriptInput{
			ID:           targetID,
			Name:         pkg.Name,
			Category:     pkg.Category,
			Description:  nonEmpty(pkg.Description, fmt.Sprintf("Installed from Community Hub (%s)", pkg.Version)),
			Source:       pkg.Payload,
			UntrustedHub: isUntrustedHub,
		}); err != nil {
			return "", "", err
		}
		if overwritingLocal || isUntrustedHub {
			s.pauseAndTaintTasksUsingScript(ctx, targetID)
		}
		return "quantlab", fmt.Sprintf("Saved FasedScript %s", targetID), nil

	case hub.KindWatchlistPack:
		md, err := s.marketDataService()
		if err != nil {
			return "", "", err
		}
		targetID := pkg.ID
		if existingList, lErr := md.ListWatchlists(ctx); lErr == nil {
			for _, wl := range existingList {
				if strings.EqualFold(wl.ID, targetID) && !strings.HasPrefix(strings.ToLower(wl.ID), "hub-") {
					if req.InstallAsCopy {
						targetID = hubCopyTargetID(pkg.ID)
					} else if !req.OverwriteConfirm {
						return "", "", fmt.Errorf("%w: local watchlist %q already exists", hub.ErrLocalCollision, targetID)
					}
					break
				}
			}
		}
		var rawPack struct {
			Items   []marketdata.WatchlistItem `json:"items"`
			Venues  []string                   `json:"venues"`
			Symbols []string                   `json:"symbols"`
		}
		if err := json.Unmarshal([]byte(pkg.Payload), &rawPack); err != nil {
			return "", "", fmt.Errorf("invalid watchlist pack JSON: %w", err)
		}
		items := make([]marketdata.WatchlistItem, 0, len(rawPack.Items)+len(rawPack.Symbols))
		for _, it := range rawPack.Items {
			v, err := marketdata.NormalizeVenue(it.Venue)
			if err != nil {
				continue
			}
			sym, err := marketdata.NormalizeSymbol(it.Symbol)
			if err != nil {
				continue
			}
			items = append(items, marketdata.WatchlistItem{
				Venue:    v,
				Symbol:   sym,
				Label:    it.Label,
				Interval: it.Interval,
				Style:    it.Style,
			})
		}
		if len(items) == 0 && len(rawPack.Symbols) > 0 {
			cryptoVenue := marketdata.VenueHyperliquid
			hasAlpaca := false
			for _, rv := range rawPack.Venues {
				v, err := marketdata.NormalizeVenue(rv)
				if err != nil {
					continue
				}
				if v == marketdata.VenueAlpaca {
					hasAlpaca = true
				} else if cryptoVenue == marketdata.VenueHyperliquid && v != marketdata.VenueFRED && v != marketdata.VenueSEC {
					cryptoVenue = v
				}
			}
			equityTickers := map[string]bool{"SPY": true, "NVDA": true, "AAPL": true, "QQQ": true, "MSFT": true, "AMZN": true, "GOOGL": true, "META": true, "TSLA": true}
			for _, rs := range rawPack.Symbols {
				sym, err := marketdata.NormalizeSymbol(rs)
				if err != nil {
					continue
				}
				v := cryptoVenue
				if hasAlpaca && equityTickers[strings.ToUpper(sym)] {
					v = marketdata.VenueAlpaca
				}
				items = append(items, marketdata.WatchlistItem{Venue: v, Symbol: sym, Interval: "1h", Style: marketdata.StyleStandard})
			}
		}
		if len(items) == 0 {
			return "", "", errors.New("watchlist pack contained no valid items")
		}
		if _, err := md.SaveWatchlist(ctx, marketdata.Watchlist{
			ID:    targetID,
			Name:  pkg.Name,
			Items: items,
		}); err != nil {
			return "", "", err
		}
		return "marketdata", fmt.Sprintf("Saved watchlist %s (%d items)", targetID, len(items)), nil

	case hub.KindDeskBlueprint:
		ds, err := s.deskService()
		if err != nil {
			return "", "", err
		}
		targetID := pkg.ID
		if lessons, lErr := ds.ListLessons(ctx, 500); lErr == nil {
			for _, ls := range lessons {
				if strings.EqualFold(ls.ID, targetID) && !strings.HasPrefix(strings.ToLower(ls.ID), "hub-") {
					if req.InstallAsCopy {
						targetID = hubCopyTargetID(pkg.ID)
					} else if !req.OverwriteConfirm {
						return "", "", fmt.Errorf("%w: local desk lesson %q already exists", hub.ErrLocalCollision, targetID)
					}
					break
				}
			}
		}
		var bp struct {
			Category string `json:"category"`
			Symbol   string `json:"symbol"`
			Rule     string `json:"rule"`
		}
		_ = json.Unmarshal([]byte(pkg.Payload), &bp)
		rule := strings.TrimSpace(bp.Rule)
		if rule == "" {
			rule = strings.TrimSpace(pkg.Name + ": " + pkg.Payload)
		}
		if len(rule) > 512 {
			rule = rule[:512]
		}
		cat := strings.TrimSpace(bp.Category)
		if cat == "" {
			cat = "entry"
		}
		if _, err := ds.SaveLesson(ctx, desk.LessonInput{
			ID:       targetID,
			Category: cat,
			Symbol:   bp.Symbol,
			Rule:     rule,
		}); err != nil {
			return "", "", err
		}
		return "desk", fmt.Sprintf("Saved desk blueprint %s", targetID), nil

	case hub.KindSkill:
		content := strings.TrimSpace(pkg.Payload)
		if len(content) > 16384 {
			content = content[:16384]
		}
		// Never promote third-party self-signed Hub skill packages into pinned global system prompts.
		if _, err := s.CreateMemory(ctx, MemoryInput{
			Scope:   "skill",
			Title:   pkg.Name,
			Content: content,
			Tags:    "hub,untrusted," + pkg.ID,
			Source:  "hub_untrusted",
			Pinned:  false,
		}); err != nil {
			return "", "", err
		}
		return "agent_memory", fmt.Sprintf("Saved untrusted hub skill %s", pkg.ID), nil

	case hub.KindTaskFlow:
		eng, err := s.tasksEngine()
		if err != nil {
			return "", "", err
		}
		var flow hubTaskFlowPayload
		if err := json.Unmarshal([]byte(pkg.Payload), &flow); err != nil {
			return "", "", fmt.Errorf("invalid task_flow payload: %w", err)
		}
		if flow.WorkflowGraph != nil {
			if err := tasks.ValidateWorkflowGraph(flow.WorkflowGraph); err != nil {
				return "", "", err
			}
		}
		domain := tasks.GoalDomain(strings.TrimSpace(flow.GoalDomain))
		if domain == "" {
			domain = tasks.GoalTrading
		}
		schedKind := tasks.ScheduleKind(strings.TrimSpace(flow.ScheduleKind))
		if schedKind == "" {
			schedKind = tasks.ScheduleInterval
		}
		execMode := tasks.ExecMode(strings.TrimSpace(flow.ExecMode))
		if execMode == "" {
			execMode = tasks.ExecHybrid
		}
		schedSpec := tasks.ScheduleSpec{
			IntervalSec: flow.IntervalSec,
			CronExpr:    flow.CronExpr,
		}
		if flow.ScheduleSpec != nil {
			schedSpec = *flow.ScheduleSpec
			if schedSpec.IntervalSec <= 0 {
				schedSpec.IntervalSec = flow.IntervalSec
			}
			if strings.TrimSpace(schedSpec.CronExpr) == "" {
				schedSpec.CronExpr = flow.CronExpr
			}
			schedSpec.RunAt = 0
		}
		var att tasks.TaskAttachments
		if flow.Attachments != nil {
			att = *flow.Attachments
		}
		var con tasks.TaskConstraints
		if flow.Constraints != nil {
			con = *flow.Constraints
		}
		var ref tasks.ReflectionPolicy
		if flow.ReflectionPolicy != nil {
			ref = *flow.ReflectionPolicy
		}
		// Apply optional user Bind & Review overrides while ALWAYS locking to Paper + Draft + Manual + Tainted.
		boundVenue := flow.Venue
		boundSymbol := flow.Symbol
		if bindings != nil {
			if v := strings.TrimSpace(bindings.Venue); v != "" {
				boundVenue = v
			}
			if sym := strings.ToUpper(strings.TrimSpace(bindings.Symbol)); sym != "" {
				boundSymbol = sym
			}
			if bindings.MaxSpendUSD > 0 {
				con.MaxSpendUSD = bindings.MaxSpendUSD
			}
			if bindings.DailyLossCapUSD > 0 {
				con.DailyLossCapUSD = bindings.DailyLossCapUSD
			}
		}
		// Third-party Hub visual task flows always install as Paper + manual Draft + Tainted so the owner reviews before activating.
		created, err := eng.CreateTask(ctx, tasks.Task{
			Name:           nonEmpty(strings.TrimSpace(flow.Name), pkg.Name),
			GoalDomain:     domain,
			GoalObjective:  nonEmpty(strings.TrimSpace(flow.GoalObjective), pkg.Description),
			ScheduleKind:   schedKind,
			ScheduleSpec:   schedSpec,
			ExecMode:       execMode,
			ApprovalPolicy: tasks.ApprovalManual,
			ExecutionBinding: tasks.ExecutionBinding{
				Venue:                boundVenue,
				Symbol:               boundSymbol,
				Cluster:              flow.Cluster,
				NotificationChannels: append([]string(nil), flow.NotificationChannels...),
			},
			Attachments:      att,
			Constraints:      con,
			ReflectionPolicy: ref,
			WorkflowGraph:    sanitizeWorkflowGraphForExport(flow.WorkflowGraph),
			TemplateID:       pkg.ID,
			Status:           tasks.StatusDraft,
			Tainted:          true,
			CreatedVia:       "hub",
		})
		if err != nil {
			return "", "", err
		}
		return "tasks", fmt.Sprintf("Installed draft visual flow %s (%s)", created.Name, created.ID), nil

	case hub.KindWENCurve:
		var parsed struct {
			Name    string    `json:"name"`
			Preset  string    `json:"preset"`
			Regime  string    `json:"regime"`
			Weights []float64 `json:"weights"`
		}
		if err := json.Unmarshal([]byte(pkg.Payload), &parsed); err != nil {
			return "", "", fmt.Errorf("invalid wen_curve payload: %w", err)
		}
		if len(parsed.Weights) != 5 {
			return "", "", errors.New("wen_curve payload requires exactly 5 range weights")
		}
		weightSum := 0.0
		for _, w := range parsed.Weights {
			if w < 0 || w > 100 {
				return "", "", errors.New("wen_curve weights must be between 0 and 100")
			}
			weightSum += w
		}
		if weightSum < 99.5 || weightSum > 100.5 {
			return "", "", errors.New("wen_curve weights must sum to 100")
		}
		var curve map[string]any
		if err := json.Unmarshal([]byte(pkg.Payload), &curve); err != nil {
			return "", "", fmt.Errorf("invalid wen_curve payload: %w", err)
		}
		if strings.TrimSpace(parsed.Name) == "" {
			curve["name"] = pkg.Name
		}
		if s.dir != "" {
			curvesPath := filepath.Join(s.dir, "wen-hub-curves.json")
			existing := map[string]any{}
			if raw, rErr := os.ReadFile(curvesPath); rErr == nil {
				_ = json.Unmarshal(raw, &existing)
			}
			curve["hubPackageId"] = pkg.ID
			curve["version"] = pkg.Version
			curve["authorPubKeyHex"] = pkg.AuthorPubKeyHex
			existing[pkg.ID] = curve
			b, mErr := json.MarshalIndent(existing, "", "  ")
			if mErr != nil {
				return "", "", fmt.Errorf("encode wen_curve store: %w", mErr)
			}
			tmp := curvesPath + ".tmp"
			if wErr := os.WriteFile(tmp, b, 0o600); wErr != nil {
				return "", "", fmt.Errorf("write wen_curve store: %w", wErr)
			}
			if rErr := os.Rename(tmp, curvesPath); rErr != nil {
				return "", "", fmt.Errorf("persist wen_curve store: %w", rErr)
			}
		}
		return "wen_mining", fmt.Sprintf("Installed WEN mining curve %s", pkg.Name), nil

	default:
		return "", "", fmt.Errorf("unsupported hub package kind %q", pkg.Kind)
	}
}

// InstalledHubWENCurve describes a WEN 5-range mining curve installed from the Community Hub.
type InstalledHubWENCurve struct {
	HubPackageID    string    `json:"hubPackageId"`
	Name            string    `json:"name"`
	Preset          string    `json:"preset,omitempty"`
	Regime          string    `json:"regime,omitempty"`
	Version         string    `json:"version,omitempty"`
	AuthorPubKeyHex string    `json:"authorPubKeyHex,omitempty"`
	Weights         []float64 `json:"weights"`
}

func (s *Store) listInstalledHubWENCurves() ([]InstalledHubWENCurve, error) {
	curves := make([]InstalledHubWENCurve, 0)
	if s == nil || s.dir == "" {
		return curves, nil
	}
	curvesPath := filepath.Join(s.dir, "wen-hub-curves.json")
	raw, err := os.ReadFile(curvesPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return curves, nil
		}
		return nil, err
	}
	stored := map[string]InstalledHubWENCurve{}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("decode installed wen curves: %w", err)
	}
	for id, curve := range stored {
		if strings.TrimSpace(curve.HubPackageID) == "" {
			curve.HubPackageID = id
		}
		if len(curve.Weights) != 5 {
			continue
		}
		if strings.TrimSpace(curve.Name) == "" {
			curve.Name = curve.HubPackageID
		}
		curves = append(curves, curve)
	}
	sort.Slice(curves, func(i, j int) bool {
		return curves[i].HubPackageID < curves[j].HubPackageID
	})
	return curves, nil
}

const hubAuthorKeyPurpose = "fased-hub-author-key:v1"

func (s *Store) localHubAuthorKey(ctx context.Context) (ed25519.PrivateKey, error) {
	if s.dir == "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		return priv, err
	}
	dir := filepath.Join(s.dir, "hub")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dir, "author.key")
	// Transparently upgrade legacy 64-char plaintext hex author.key to raw 32-byte seed so
	// providersecrets.LoadOrCreateSealedKey immediately seals it with HKDF-SHA256 + AES-256-GCM.
	if raw, err := os.ReadFile(keyPath); err == nil {
		if !bytes.HasPrefix(raw, []byte("FASED-SEALED-KEY:v1\n")) && len(raw) != ed25519.SeedSize {
			trimmed := strings.TrimSpace(string(raw))
			if seed, decErr := hex.DecodeString(trimmed); decErr == nil && len(seed) == ed25519.SeedSize {
				tmp := keyPath + ".mig"
				if wErr := os.WriteFile(tmp, seed, 0o600); wErr == nil {
					_ = os.Rename(tmp, keyPath)
				}
				clear(seed)
			}
		}
		clear(raw)
	}
	seed, _, err := providersecrets.LoadOrCreateSealedKey(ctx, s.taskSecrets, keyPath, hubAuthorKeyPurpose, false)
	if err != nil {
		return nil, err
	}
	defer clear(seed)
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid hub author seed length")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (s *Store) exportTaskAsHubPackage(ctx context.Context, taskID, authorName, description, version string, priceUSD, priceFCOD float64) (hub.Package, error) {
	return s.exportTaskAsHubPackageWithOptions(ctx, taskID, authorName, description, version, priceUSD, priceFCOD, nil, false, 0)
}

func (s *Store) exportTaskAsHubPackageWithOptions(ctx context.Context, taskID, authorName, description, version string, priceUSD, priceFCOD float64, forkedFrom *hub.ForkOrigin, includePaperProof bool, proofWindowDays int) (hub.Package, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return hub.Package{}, errors.New("taskId required")
	}
	eng, err := s.tasksEngine()
	if err != nil {
		return hub.Package{}, err
	}
	t, err := eng.Store().GetTask(ctx, taskID)
	if err != nil {
		return hub.Package{}, errors.New("task not found")
	}
	// Strictly non-custodial lossless export: strips walletHandle, accountId, broker, and secret bindings
	// while preserving scheduleSpec, attachments, constraints, reflectionPolicy, notificationChannels,
	// workflowGraph, portable binding slots (requires), capabilities, forkedFrom lineage, and optional anonymized proofs.
	payloadObj := serializeTaskNonCustodialPayload(t)
	if forkedFrom != nil && strings.TrimSpace(forkedFrom.PackageID) != "" {
		cp := *forkedFrom
		payloadObj.ForkedFrom = &cp
	}

	revs, _ := eng.Store().ListRevisions(ctx, t.ID, 10)
	verified4Gate := false
	var gateProof *hub.QuantLab4GateProof
	for _, r := range revs {
		if r.ValidationPassed {
			verified4Gate = true
			gateProof = &hub.QuantLab4GateProof{
				Passed:      true,
				GeneratedAt: r.CreatedAt,
			}
			break
		}
	}
	var paperProof *hub.PaperJournalProof
	if includePaperProof {
		winDays := proofWindowDays
		if winDays < 7 {
			winDays = 7
		} else if winDays > 30 {
			winDays = 30
		}
		paperProof = s.buildAnonymizedPaperProof(ctx, t.ID, winDays)
	}
	if gateProof != nil || paperProof != nil {
		payloadObj.ProofReceipts = &hub.ProofReceipts{
			QuantLab4Gate: gateProof,
			PaperJournal:  paperProof,
		}
	}
	payloadBytes, err := json.Marshal(payloadObj)
	if err != nil {
		return hub.Package{}, err
	}
	slug := strings.ToLower(strings.TrimSpace(t.Name))
	var cleanSlug strings.Builder
	lastDash := false
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cleanSlug.WriteRune(r)
			lastDash = false
		} else if !lastDash && cleanSlug.Len() > 0 {
			cleanSlug.WriteByte('-')
			lastDash = true
		}
		if cleanSlug.Len() >= 48 {
			break
		}
	}
	pkgID := "flow-" + strings.Trim(cleanSlug.String(), "-")
	if len(pkgID) < 8 {
		pkgID = "flow-custom-task"
	}
	ver := strings.TrimSpace(version)
	if ver == "" {
		ver = fmt.Sprintf("1.0.%d", max(0, t.ActiveRevision-1))
	}
	priv, err := s.localHubAuthorKey(ctx)
	if err != nil {
		return hub.Package{}, err
	}
	pkg := hub.Package{
		ID:               pkgID,
		Name:             t.Name,
		Kind:             hub.KindTaskFlow,
		Version:          ver,
		AuthorName:       nonEmpty(strings.TrimSpace(authorName), "Local Creator"),
		Description:      nonEmpty(strings.TrimSpace(description), t.GoalObjective),
		Category:         string(t.GoalDomain),
		PriceMonthlyUSD:  priceUSD,
		PriceMonthlyFCOD: priceFCOD,
		Verified4Gate:    verified4Gate,
		Payload:          string(payloadBytes),
	}
	if err := hub.SignPackage(priv, &pkg); err != nil {
		return hub.Package{}, err
	}
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return hub.Package{}, err
	}
	rt.hub.SetLocalAuthorPubKeyHex(pkg.AuthorPubKeyHex)
	return rt.hub.Publish(ctx, hub.PublishRequest{
		ID:               pkg.ID,
		Name:             pkg.Name,
		Kind:             pkg.Kind,
		Version:          pkg.Version,
		AuthorPubKeyHex:  pkg.AuthorPubKeyHex,
		AuthorName:       pkg.AuthorName,
		Description:      pkg.Description,
		Category:         pkg.Category,
		PriceMonthlyUSD:  pkg.PriceMonthlyUSD,
		PriceMonthlyFCOD: pkg.PriceMonthlyFCOD,
		PlatformFeePct:   pkg.PlatformFeePct,
		Verified4Gate:    pkg.Verified4Gate,
		Payload:          pkg.Payload,
		SignatureHex:     pkg.SignatureHex,
	})
}

func (s *Store) exportScriptAsHubPackage(ctx context.Context, scriptID, authorName, description, version, category string) (hub.Package, error) {
	scriptID = strings.TrimSpace(scriptID)
	if scriptID == "" {
		return hub.Package{}, errors.New("scriptId required")
	}
	ql, err := s.quantLabService()
	if err != nil {
		return hub.Package{}, err
	}
	rec, found, err := ql.GetScript(ctx, scriptID)
	if err != nil {
		return hub.Package{}, err
	}
	if !found {
		return hub.Package{}, os.ErrNotExist
	}
	if _, err := fasedscript.Compile(rec.Source); err != nil {
		return hub.Package{}, fmt.Errorf("invalid FasedScript source: %w", err)
	}
	verified4Gate := false
	if runs, rErr := ql.ListRuns(ctx, 25); rErr == nil {
		for _, r := range runs {
			if r.ScriptID == rec.ID && r.PromotionReady {
				verified4Gate = true
				break
			}
		}
	}
	cat := nonEmpty(strings.ToLower(strings.TrimSpace(category)), strings.ToLower(strings.TrimSpace(rec.Category)))
	if cat == "" {
		cat = "trend"
	}
	var cleanSlug strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(rec.ID) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cleanSlug.WriteRune(r)
			lastDash = false
		} else if !lastDash && cleanSlug.Len() > 0 {
			cleanSlug.WriteByte('-')
			lastDash = true
		}
		if cleanSlug.Len() >= 56 {
			break
		}
	}
	slug := strings.Trim(cleanSlug.String(), "-")
	prefix := "strat-"
	if cat == "indicator" {
		prefix = "ind-"
	}
	pkgID := slug
	if !strings.HasPrefix(pkgID, "ind-") && !strings.HasPrefix(pkgID, "strat-") {
		pkgID = prefix + pkgID
	}
	if len(pkgID) > 64 {
		pkgID = strings.TrimRight(pkgID[:64], "-")
	}
	if len(pkgID) < 3 {
		pkgID = prefix + "script"
	}
	ver := nonEmpty(strings.TrimSpace(version), "1.0.0")
	priv, err := s.localHubAuthorKey(ctx)
	if err != nil {
		return hub.Package{}, err
	}
	pkg := hub.Package{
		ID:            pkgID,
		Name:          rec.Name,
		Kind:          hub.KindFasedScript,
		Version:       ver,
		AuthorName:    nonEmpty(strings.TrimSpace(authorName), "Local Creator"),
		Description:   nonEmpty(strings.TrimSpace(description), rec.Description),
		Category:      cat,
		Verified4Gate: verified4Gate,
		Payload:       rec.Source,
	}
	if err := hub.SignPackage(priv, &pkg); err != nil {
		return hub.Package{}, err
	}
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return hub.Package{}, err
	}
	rt.hub.SetLocalAuthorPubKeyHex(pkg.AuthorPubKeyHex)
	return rt.hub.Publish(ctx, hub.PublishRequest{
		ID:              pkg.ID,
		Name:            pkg.Name,
		Kind:            pkg.Kind,
		Version:         pkg.Version,
		AuthorPubKeyHex: pkg.AuthorPubKeyHex,
		AuthorName:      pkg.AuthorName,
		Description:     pkg.Description,
		Category:        pkg.Category,
		Verified4Gate:   pkg.Verified4Gate,
		Payload:         pkg.Payload,
		SignatureHex:    pkg.SignatureHex,
	})
}

type HubSyncResult struct {
	Endpoint string        `json:"endpoint"`
	Mode     string        `json:"mode"` // remote | github | github_offline | local_fixture
	Total    int           `json:"total"`
	Synced   int           `json:"synced"`
	Skipped  int           `json:"skipped"`
	Rejected int           `json:"rejected"`
	Warning  string        `json:"warning,omitempty"`
	Sources  []hub.Source  `json:"sources,omitempty"`
	Packages []hub.Package `json:"packages"`
}

func (s *Store) publishHubPackageRemote(ctx context.Context, pkg hub.Package) error {
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	cloudStateMu.Unlock()
	if !useRemote {
		return nil
	}
	return cloud.PublishRemoteHubPackage(ctx, s.cloudHTTPClient(), st.Config.APIBaseURL, cloud.RemoteHubPackage{
		ID:               pkg.ID,
		Kind:             pkg.Kind,
		Name:             pkg.Name,
		Version:          pkg.Version,
		AuthorName:       pkg.AuthorName,
		Description:      pkg.Description,
		Category:         pkg.Category,
		PriceMonthlyUSD:  pkg.PriceMonthlyUSD,
		PriceMonthlyFCOD: pkg.PriceMonthlyFCOD,
		PlatformFeePct:   pkg.PlatformFeePct,
		Verified4Gate:    pkg.Verified4Gate,
		AuthorPubKeyHex:  pkg.AuthorPubKeyHex,
		SignatureHex:     pkg.SignatureHex,
		Payload:          pkg.Payload,
		PayloadSHA256:    pkg.PayloadSHA256,
		CreatedAt:        pkg.CreatedAt,
	})
}

func (s *Store) importHubRequests(ctx context.Context, rt *stage6Runtime, sourceID string, reqs []hub.PublishRequest) (synced, skipped, rejected int) {
	cleanSource := strings.ToLower(strings.TrimSpace(sourceID))
	for _, rp := range reqs {
		if cleanSource != "" {
			rp.SourceID = cleanSource
		}
		_, pubErr := rt.hub.Publish(ctx, rp)
		if pubErr == nil {
			synced++
		} else if errors.Is(pubErr, hub.ErrAuthorMismatch) || errors.Is(pubErr, hub.ErrOfficialSourceProtected) || errors.Is(pubErr, hub.ErrBuiltinImmutable) {
			// Respect local TOFU author-key pinning & official/built-in protection without failing the sync batch.
			skipped++
		} else {
			rejected++
		}
	}
	return synced, skipped, rejected
}

func (s *Store) syncRemoteHubCatalog(ctx context.Context, customSourceURL string) (HubSyncResult, error) {
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return HubSyncResult{}, err
	}
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	testRemote := cloudAllowLoopbackForTest[s]
	cloudStateMu.Unlock()
	httpClient := s.cloudHTTPClient()
	allowLoopback := s.providerFixture || testRemote

	cleanCustom := strings.TrimSpace(customSourceURL)
	if cleanCustom != "" {
		repo, idxURL, normErr := hub.NormalizeHubSourceURL(cleanCustom, allowLoopback)
		if normErr != nil {
			return HubSyncResult{}, normErr
		}
		pkgs, fetchErr := hub.FetchGitHubHubIndex(ctx, httpClient, idxURL)
		if fetchErr != nil {
			return HubSyncResult{}, fetchErr
		}
		synced, skipped, rejected := s.importHubRequests(ctx, rt, "custom-sync", pkgs)
		if repo != "" {
			if savedSrc, uErr := rt.hub.UpsertSource(ctx, "", repo, cleanCustom, true, allowLoopback); uErr == nil {
				rt.hub.RecordSourceSync(ctx, savedSrc.ID, "ok", synced)
			}
		}
		view, lErr := rt.hub.List(ctx)
		if lErr != nil {
			return HubSyncResult{}, lErr
		}
		sources, _ := rt.hub.ListSources(ctx)
		return HubSyncResult{
			Endpoint: idxURL,
			Mode:     "github",
			Total:    len(pkgs),
			Synced:   synced,
			Skipped:  skipped,
			Rejected: rejected,
			Sources:  sources,
			Packages: view.Packages,
		}, nil
	}

	if testRemote && useRemote {
		remotePkgs, rErr := cloud.FetchRemoteHubCatalog(ctx, httpClient, st.Config.APIBaseURL)
		if rErr != nil {
			return HubSyncResult{}, rErr
		}
		reqs := make([]hub.PublishRequest, 0, len(remotePkgs))
		for _, rp := range remotePkgs {
			reqs = append(reqs, hub.PublishRequest{
				ID:               rp.ID,
				Name:             rp.Name,
				Kind:             rp.Kind,
				Version:          rp.Version,
				AuthorPubKeyHex:  rp.AuthorPubKeyHex,
				AuthorName:       rp.AuthorName,
				Description:      rp.Description,
				Category:         rp.Category,
				PriceMonthlyUSD:  rp.PriceMonthlyUSD,
				PriceMonthlyFCOD: rp.PriceMonthlyFCOD,
				PlatformFeePct:   rp.PlatformFeePct,
				Verified4Gate:    rp.Verified4Gate,
				Payload:          rp.Payload,
				SignatureHex:     rp.SignatureHex,
			})
		}
		synced, skipped, rejected := s.importHubRequests(ctx, rt, "remote-cloud", reqs)
		view, lErr := rt.hub.List(ctx)
		if lErr != nil {
			return HubSyncResult{}, lErr
		}
		sources, _ := rt.hub.ListSources(ctx)
		return HubSyncResult{
			Endpoint: st.Config.APIBaseURL,
			Mode:     "remote",
			Total:    len(remotePkgs),
			Synced:   synced,
			Skipped:  skipped,
			Rejected: rejected,
			Sources:  sources,
			Packages: view.Packages,
		}, nil
	}

	// Sync configured GitHub/HTTPS signed registries (starting with built-in fased-ai/fased-hub first).
	sources, _ := rt.hub.ListSources(ctx)
	var (
		totalFetched int
		synced       int
		skipped      int
		rejected     int
		okSources    int
		warnings     []string
		lastEndpoint = hub.DefaultGitHubHubURL
	)
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		lastEndpoint = src.IndexURL
		pkgs, fErr := hub.FetchGitHubHubIndex(ctx, httpClient, src.IndexURL)
		if fErr != nil {
			rt.hub.RecordSourceSync(ctx, src.ID, sanitizeDiagValue(fErr.Error(), 120), 0)
			warnings = append(warnings, fmt.Sprintf("%s: %v", src.Name, fErr))
			continue
		}
		okSources++
		totalFetched += len(pkgs)
		sy, sk, rj := s.importHubRequests(ctx, rt, src.ID, pkgs)
		synced += sy
		skipped += sk
		rejected += rj
		rt.hub.RecordSourceSync(ctx, src.ID, "ok", sy)
	}
	view, lErr := rt.hub.List(ctx)
	if lErr != nil {
		return HubSyncResult{}, lErr
	}
	sources, _ = rt.hub.ListSources(ctx)
	mode := "github"
	if okSources == 0 {
		mode = "github_offline"
		if totalFetched == 0 {
			totalFetched = len(view.Packages)
			skipped = len(view.Packages)
		}
	}
	return HubSyncResult{
		Endpoint: lastEndpoint,
		Mode:     mode,
		Total:    totalFetched,
		Synced:   synced,
		Skipped:  skipped,
		Rejected: rejected,
		Warning:  strings.Join(warnings, "; "),
		Sources:  sources,
		Packages: view.Packages,
	}, nil
}

// handleSwarmRelay admits unauthenticated peer-to-peer HTTP POSTs authenticated solely by
// Ed25519 signature against the local opt-in trusted swarm_peers allowlist + replay nonce checks.
func (h *HTTPHandler) handleSwarmRelay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.allowRate(r, "swarm-relay", 30) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	if ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))); !strings.HasPrefix(ct, "application/json") {
		writeError(w, 415, "JSON content type required")
		return
	}
	if h.store.dir != "" {
		if _, statErr := os.Stat(filepath.Join(h.store.dir, "swarm", "swarm.sqlite")); statErr != nil {
			writeError(w, 403, swarm.ErrSwarmDisabled.Error())
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var env swarm.Envelope
	if !decodeJSON(w, r, &env) {
		return
	}
	rt, err := h.store.ensureStage6Runtime()
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	ing, ingErr := rt.swarm.IngestEnvelope(r.Context(), env)
	if ingErr != nil {
		code := 400
		if errors.Is(ingErr, swarm.ErrSwarmDisabled) || errors.Is(ingErr, swarm.ErrInvalidSignature) || errors.Is(ingErr, swarm.ErrReplayDetected) || errors.Is(ingErr, swarm.ErrTimestampSkew) || errors.Is(ingErr, swarm.ErrUnknownPeer) {
			code = 403
		}
		writeError(w, code, ingErr.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"accepted":   true,
		"envelopeId": ing.EnvelopeID,
		"kind":       ing.Kind,
		"untrusted":  true,
	})
}
