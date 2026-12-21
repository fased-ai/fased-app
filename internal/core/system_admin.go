package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/providers"
)

const systemDoctorLowDiskBytes = 512 * 1024 * 1024

// SystemSignerDoctor summarizes custody signer health without exposing secrets or key material.
type SystemSignerDoctor struct {
	Connected         bool   `json:"connected"`
	Locked            bool   `json:"locked"`
	KEKProtection     string `json:"kekProtection,omitempty"`
	OwnerAuthEnforced bool   `json:"ownerAuthEnforced"`
	PasskeyCount      int    `json:"passkeyCount"`
	AuditCount        int    `json:"auditCount"`
	AuditAnchorValid  bool   `json:"auditAnchorValid"`
	Error             string `json:"error,omitempty"`
}

// SystemDoctorView is returned by GET /api/v1/system/doctor.
type SystemDoctorView struct {
	Version        string               `json:"version"`
	OS             string               `json:"os"`
	Arch           string               `json:"arch"`
	UptimeSec      int64                `json:"uptimeSec"`
	DataDirPrivate bool                 `json:"dataDirPrivate"`
	DiskFreeBytes  uint64               `json:"diskFreeBytes,omitempty"`
	Signer         SystemSignerDoctor   `json:"signer"`
	Databases      []SQLiteHealthReport `json:"databases"`
	Healthy        bool                 `json:"healthy"`
	Warnings       []string             `json:"warnings,omitempty"`
	CheckedAt      int64                `json:"checkedAt"`
}

// SystemAuditLogView is returned by GET /api/v1/system/audit-log.
type SystemAuditLogView struct {
	ChainValid   bool                 `json:"chainValid"`
	ChainError   string               `json:"chainError,omitempty"`
	TotalEntries int                  `json:"totalEntries"`
	Entries      []SecurityAuditEntry `json:"entries"`
}

// SystemSupportBundle is returned by GET /api/v1/system/support-bundle with all secrets redacted.
type SystemSupportBundle struct {
	Schema      int              `json:"schema"`
	GeneratedAt int64            `json:"generatedAt"`
	Version     string           `json:"version"`
	OS          string           `json:"os"`
	Arch        string           `json:"arch"`
	UptimeSec   int64            `json:"uptimeSec"`
	Connection  map[string]any   `json:"connection"`
	Doctor      SystemDoctorView `json:"doctor"`
	Audit       map[string]any   `json:"audit"`
	SelfUpdate  any              `json:"selfUpdate,omitempty"`
}

func (h *HTTPHandler) buildSystemDoctor(ctx context.Context) SystemDoctorView {
	now := time.Now().UTC()
	uptimeSec := int64(0)
	if !h.startedAt.IsZero() {
		if d := now.Sub(h.startedAt); d > 0 {
			uptimeSec = int64(d.Seconds())
		}
	}
	rep := SystemDoctorView{
		Version:   Version,
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		UptimeSec: uptimeSec,
		Healthy:   true,
		CheckedAt: now.UnixMilli(),
	}

	dataDir := ""
	if h.store != nil {
		dataDir = strings.TrimSpace(h.store.dir)
	}
	if dataDir != "" {
		if info, err := os.Lstat(dataDir); err == nil && info.IsDir() {
			if runtime.GOOS == "windows" || info.Mode().Perm()&0o077 == 0 {
				rep.DataDirPrivate = true
			} else {
				rep.Warnings = append(rep.Warnings, "Data directory permissions are wider than 0700.")
				rep.Healthy = false
			}
		}
		if freeBytes, ok := coreDiskFreeBytes(dataDir); ok {
			rep.DiskFreeBytes = freeBytes
			if freeBytes < systemDoctorLowDiskBytes {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("Low free disk space (%d MiB available; recommend >= 512 MiB).", freeBytes/(1024*1024)))
				rep.Healthy = false
			}
		}

		coreDB := InspectSQLiteHealth(ctx, filepath.Join(dataDir, "core.sqlite"))
		agentsDB := InspectSQLiteHealth(ctx, filepath.Join(dataDir, "agents.sqlite"))
		rep.Databases = []SQLiteHealthReport{coreDB, agentsDB}
		for _, rel := range DiscoverOptionalStateSQLitePaths(dataDir) {
			p := filepath.Join(dataDir, filepath.FromSlash(rel))
			if _, err := os.Lstat(p); err != nil {
				continue
			}
			db := InspectSQLiteHealth(ctx, p)
			db.Name = rel
			rep.Databases = append(rep.Databases, db)
		}
		for _, db := range rep.Databases {
			if db.Exists && !db.Healthy {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s integrity check failed (%s).", db.Name, db.QuickCheck))
				rep.Healthy = false
			}
		}
	}

	if h.store != nil {
		cs, err := h.store.custodyBackend()
		if err != nil || cs == nil {
			if err != nil {
				rep.Signer.Error = providers.SanitizeDiagValue(err.Error(), 160)
			}
		} else if st, sErr := cs.SecurityStatus(ctx); sErr != nil {
			rep.Signer.Error = providers.SanitizeDiagValue(sErr.Error(), 160)
			rep.Warnings = append(rep.Warnings, "Custody signer daemon did not respond to status check.")
		} else {
			rep.Signer = SystemSignerDoctor{
				Connected:         true,
				Locked:            st.VaultLocked,
				KEKProtection:     st.KEKProtection,
				OwnerAuthEnforced: st.OwnerAuthEnforced,
				PasskeyCount:      st.PasskeyCount,
				AuditCount:        st.AuditCount,
				AuditAnchorValid:  st.AuditAnchorValid,
			}
			if !st.AuditAnchorValid {
				rep.Warnings = append(rep.Warnings, "Custody signer audit anchor verification failed.")
				rep.Healthy = false
			}
		}
	}

	return rep
}

func (h *HTTPHandler) systemAdminAPI(w http.ResponseWriter, r *http.Request, token string) {
	switch r.URL.Path {
	case "/api/v1/system/doctor":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		writeJSON(w, http.StatusOK, h.buildSystemDoctor(ctx))
		return

	case "/api/v1/system/audit-log":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		limit := 50
		if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
			if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 && n <= 200 {
				limit = n
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		total, chainErr := h.store.VerifySecurityAuditChain(ctx)
		entries, err := h.store.ListSecurityAuditEntries(ctx, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read security audit log")
			return
		}
		view := SystemAuditLogView{
			ChainValid:   chainErr == nil,
			TotalEntries: total,
			Entries:      entries,
		}
		if chainErr != nil {
			view.ChainError = providers.SanitizeDiagValue(chainErr.Error(), 180)
		}
		writeJSON(w, http.StatusOK, view)
		return

	case "/api/v1/system/backup/status":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		writeJSON(w, http.StatusOK, h.store.BuildBackupStatus(ctx))
		return

	case "/api/v1/system/backup/recovery-key":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		words, key, err := backup.GenerateRecoveryKey24()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not generate recovery key")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"recoveryKey": key,
			"words":       words,
			"entropyBits": 192,
		})
		return

	case "/api/v1/system/backup":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		h.handleSystemBackupPost(w, r, token)
		return

	case "/api/v1/system/restore/verify":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		h.handleSystemRestoreVerify(w, r, token)
		return

	case "/api/v1/system/restore":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		h.handleSystemRestore(w, r, token)
		return

	case "/api/v1/system/support-bundle":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		doc := h.buildSystemDoctor(ctx)
		total, chainErr := h.store.VerifySecurityAuditChain(ctx)
		recent, _ := h.store.ListSecurityAuditEntries(ctx, 25)
		auditSummary := map[string]any{
			"chainValid":   chainErr == nil,
			"totalEntries": total,
			"recentCount":  len(recent),
		}
		if chainErr != nil {
			auditSummary["chainError"] = providers.SanitizeDiagValue(chainErr.Error(), 180)
		}
		recentEvents := make([]map[string]any, 0, len(recent))
		for _, e := range recent {
			recentEvents = append(recentEvents, map[string]any{
				"createdAt": e.CreatedAt,
				"eventType": e.EventType,
				"outcome":   e.Outcome,
			})
		}
		auditSummary["recentEvents"] = recentEvents

		bundle := SystemSupportBundle{
			Schema:      1,
			GeneratedAt: time.Now().UTC().UnixMilli(),
			Version:     Version,
			OS:          runtime.GOOS,
			Arch:        runtime.GOARCH,
			UptimeSec:   doc.UptimeSec,
			Connection: map[string]any{
				"location":        h.instanceLocation,
				"remoteTransport": h.effectiveRemoteTransport(),
			},
			Doctor: doc,
			Audit:  auditSummary,
		}
		if ctrl := h.selfUpdate.Load(); ctrl != nil {
			bundle.SelfUpdate = ctrl.Status(ctx)
		}
		raw, err := json.MarshalIndent(bundle, "", "  ")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not serialize support bundle")
			return
		}
		raw = append(raw, '\n')
		ts := time.Now().UTC().Format("20060102-150405")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="fased-support-%s.json"`, ts))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return

	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

type coreBackupManifest struct {
	Schema               int               `json:"schema"`
	Version              string            `json:"version"`
	CreatedAt            int64             `json:"createdAt"`
	Files                map[string]string `json:"files"`
	HasAIVault           bool              `json:"hasAiVault"`
	CustodyVaultIncluded bool              `json:"custodyVaultIncluded"`
}

func (h *HTTPHandler) handleSystemBackupPost(w http.ResponseWriter, r *http.Request, token string) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Minute))

	var req struct {
		Mode              string `json:"mode"`
		Passphrase        string `json:"passphrase"`
		IncludeCustody    *bool  `json:"includeCustody"`
		ExcludeVaultKeys  bool   `json:"excludeVaultKeys"`
		IncludeMarketData bool   `json:"includeMarketData"`
	}
	if r.Body != nil {
		raw, rErr := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		if rErr != nil {
			writeError(w, http.StatusBadRequest, "could not read backup request")
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				writeError(w, http.StatusBadRequest, "invalid backup request JSON")
				return
			}
		}
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		if req.Passphrase != "" {
			mode = "full"
		} else {
			mode = "zero_secrets"
		}
	}

	if mode == "full" {
		if len(req.Passphrase) < backup.MinPassphraseLength {
			writeAuthCodeError(w, http.StatusBadRequest, fmt.Sprintf("backup passphrase must be at least %d characters", backup.MinPassphraseLength), "passphrase_too_short")
			return
		}
		includeCustody := true
		if req.IncludeCustody != nil {
			includeCustody = *req.IncludeCustody
		}
		callCtx, ok := h.requireStepUpIfOwnerAuthConfigured(w, r, token, "system-backup", "*", false)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(callCtx, 5*time.Minute)
		defer cancel()

		tmp, err := os.CreateTemp(h.store.dir, ".fased-http-backup-*.fasedbackup")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not stage encrypted backup")
			return
		}
		tmpPath := tmp.Name()
		defer func() { _ = os.Remove(tmpPath) }()
		_ = tmp.Chmod(0o600)

		written, manifest, err := h.store.CreateFullEncryptedBackupStream(ctx, tmp, FullBackupOptions{
			Passphrase:        req.Passphrase,
			IncludeCustody:    includeCustody,
			ExcludeVaultKeys:  req.ExcludeVaultKeys,
			IncludeMarketData: req.IncludeMarketData,
		}, h.ratePeerKey(r))
		closeErr := tmp.Close()
		if err != nil {
			switch {
			case errors.Is(err, backup.ErrWeakPassphrase):
				writeAuthCodeError(w, http.StatusBadRequest, err.Error(), "passphrase_too_short")
			case errors.Is(err, custody.ErrVaultLocked):
				writeAuthCodeError(w, http.StatusLocked, "custody vault is locked; unlock custody before exporting wallets", "custody_locked")
			case errors.Is(err, custody.ErrOwnerAuthRequired):
				writeAuthCodeError(w, http.StatusForbidden, "owner verification required for custody backup", "step_up_required")
			default:
				writeError(w, http.StatusInternalServerError, providers.SanitizeDiagValue(err.Error(), 180))
			}
			return
		}
		if closeErr != nil {
			writeError(w, http.StatusInternalServerError, "could not finalize backup stream")
			return
		}

		f, err := os.Open(tmpPath)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not open staged backup")
			return
		}
		defer f.Close()

		h.store.RecordSecurityAudit(r.Context(), "system.backup.encrypted.downloaded", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("bytes=%d custody=%t excludeVault=%t", written, manifest.CustodyVaultIncluded, manifest.VaultKeysExcluded))
		ts := time.Now().UTC().Format("20060102-150405")
		filename := fmt.Sprintf("fased-backup-%s.fasedbackup", ts)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.Header().Set("Content-Length", strconv.FormatInt(written, 10))
		w.Header().Set("X-Fased-Backup-Format", backup.FormatV2)
		w.Header().Set("X-Fased-Custody-Included", strconv.FormatBool(manifest.CustodyVaultIncluded))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		buf := make([]byte, 32*1024)
		_, _ = io.CopyBuffer(w, f, buf)
		return
	}

	if mode != "zero_secrets" {
		writeError(w, http.StatusBadRequest, "unsupported backup mode (use full or zero_secrets)")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("envelope")), "json") {
		var buf bytes.Buffer
		if _, err := h.store.CreateZeroSecretsBackupStream(ctx, &buf, req.IncludeMarketData); err != nil {
			writeError(w, http.StatusInternalServerError, "could not create state backup")
			return
		}
		archiveBytes := buf.Bytes()
		h.store.RecordSecurityAudit(r.Context(), "system.backup.downloaded", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("mode=zero_secrets bytes=%d", len(archiveBytes)))
		ts := time.Now().UTC().Format("20060102-150405")
		filename := fmt.Sprintf("fased-state-%s.tar.gz", ts)
		writeJSON(w, http.StatusOK, map[string]any{
			"filename":             filename,
			"contentType":          "application/gzip",
			"bytes":                len(archiveBytes),
			"contentBase64":        base64.StdEncoding.EncodeToString(archiveBytes),
			"custodyVaultIncluded": false,
			"zeroSecrets":          true,
		})
		return
	}

	tmp, err := os.CreateTemp(h.store.dir, ".fased-http-zerosecrets-*.tar.gz")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not stage state backup")
		return
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	_ = tmp.Chmod(0o600)

	written, err := h.store.CreateZeroSecretsBackupStream(ctx, tmp, req.IncludeMarketData)
	closeErr := tmp.Close()
	if err != nil || closeErr != nil {
		writeError(w, http.StatusInternalServerError, "could not create state backup")
		return
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not open staged backup")
		return
	}
	defer f.Close()

	h.store.RecordSecurityAudit(r.Context(), "system.backup.downloaded", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("mode=zero_secrets bytes=%d", written))
	ts := time.Now().UTC().Format("20060102-150405")
	filename := fmt.Sprintf("fased-state-%s.tar.gz", ts)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Length", strconv.FormatInt(written, 10))
	w.Header().Set("X-Fased-Backup-Format", "fased-backup/1-zero-secrets")
	w.Header().Set("X-Fased-Custody-Included", "false")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	buf := make([]byte, 32*1024)
	_, _ = io.CopyBuffer(w, f, buf)
}

func (h *HTTPHandler) authorizeBackupRestoreRequest(w http.ResponseWriter, r *http.Request, token string, requireStepUp bool) (context.Context, bool) {
	if token != "" && h.ownerSession(r, token) {
		if !h.binaryMutation(w, r) || !h.csrf(w, r, token) {
			return nil, false
		}
		if requireStepUp {
			return h.requireStepUpIfOwnerAuthConfigured(w, r, token, "system-restore", "*", false)
		}
		return r.Context(), true
	}

	// Pre-auth onboarding restore is permitted ONLY when:
	// 1. Workspace is unclaimed AND caller supplies the valid X-Fased-Claim-Code, OR
	// 2. Local OS owner on a brand-new unconfigured workspace with zero password and zero wallets.
	if !h.binaryMutation(w, r) {
		return nil, false
	}
	if okRate, wait := h.allowRateWait(r, "system-restore-preauth", 12); !okRate {
		h.writeRateLimitError(w, wait)
		return nil, false
	}
	claimCode := strings.TrimSpace(r.Header.Get("X-Fased-Claim-Code"))
	if claimCode != "" && h.store.VerifyUnclaimedClaimCode(r.Context(), claimCode) {
		if h.instanceLocation == "local" && r.Context().Value(remoteIdentityKey{}) == nil && !h.checkLoopbackPeerUID(r, false) {
			writeError(w, http.StatusForbidden, "Local OS owner access required")
			return nil, false
		}
		return r.Context(), true
	}
	if (h.localOwnerAllowed() || h.protectedLocalOwnerAllowed()) &&
		(h.checkLoopbackPeerUID(r, false) || r.Context().Value(privateIPCKey{}) == true) &&
		h.store.IsFreshUnconfiguredLocal(r.Context()) {
		return r.Context(), true
	}
	writeError(w, http.StatusUnauthorized, "owner authentication or valid first-run claim code required")
	return nil, false
}

func (h *HTTPHandler) handleSystemRestoreVerify(w http.ResponseWriter, r *http.Request, token string) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Minute))

	authCtx, ok := h.authorizeBackupRestoreRequest(w, r, token, false)
	if !ok {
		return
	}
	passphrase := r.Header.Get("X-Fased-Backup-Passphrase")
	if passphrase == "" {
		writeAuthCodeError(w, http.StatusBadRequest, "backup passphrase or 24-word recovery key is required", "missing_passphrase")
		return
	}
	ctx, cancel := context.WithTimeout(authCtx, 4*time.Minute)
	defer cancel()

	r.Body = http.MaxBytesReader(w, r.Body, backup.MaxSingleFileBytes)
	res, err := h.store.VerifyEncryptedBackupStream(ctx, r.Body, passphrase)
	if err != nil {
		writeRestoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPHandler) handleSystemRestore(w http.ResponseWriter, r *http.Request, token string) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Minute))

	authCtx, ok := h.authorizeBackupRestoreRequest(w, r, token, true)
	if !ok {
		return
	}
	passphrase := r.Header.Get("X-Fased-Backup-Passphrase")
	if passphrase == "" {
		writeAuthCodeError(w, http.StatusBadRequest, "backup passphrase or 24-word recovery key is required", "missing_passphrase")
		return
	}
	ctx, cancel := context.WithTimeout(authCtx, 5*time.Minute)
	defer cancel()

	r.Body = http.MaxBytesReader(w, r.Body, backup.MaxSingleFileBytes)
	res, err := h.store.ApplyEncryptedBackupRestore(ctx, r.Body, passphrase, h.ratePeerKey(r))
	if err != nil {
		writeRestoreError(w, err)
		return
	}
	h.clearAllStepUp()
	h.store.RecordSecurityAudit(r.Context(), "system.backup.restored", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("files=%d deks=%d custody=%t", res.FileCount, res.AppDEKsResealed, res.CustodyRestored))
	writeJSON(w, http.StatusOK, res)
}

func writeRestoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, backup.ErrInvalidPassphrase):
		writeAuthCodeError(w, http.StatusBadRequest, "incorrect backup passphrase or recovery key", "invalid_passphrase")
	case errors.Is(err, backup.ErrInvalidFormat), errors.Is(err, backup.ErrArchiveCorrupt):
		writeAuthCodeError(w, http.StatusBadRequest, providers.SanitizeDiagValue(err.Error(), 180), "invalid_backup")
	case errors.Is(err, custody.ErrOwnerAuthRequired):
		writeAuthCodeError(w, http.StatusForbidden, "owner verification required to restore custody vault", "step_up_required")
	default:
		writeError(w, http.StatusInternalServerError, providers.SanitizeDiagValue(err.Error(), 180))
	}
}
