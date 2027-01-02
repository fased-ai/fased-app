package core

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/providers"
)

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

type systemRuntime struct {
	Version   string `json:"version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	UptimeSec int64  `json:"uptimeSec"`
}

type TaskWorkerDoctor struct {
	State  string `json:"state"`
	Active int    `json:"active"`
}

// SystemDoctorView is returned by GET /api/v1/system/doctor.
type SystemDoctorView struct {
	systemRuntime
	TaskWorker     TaskWorkerDoctor       `json:"taskWorker"`
	Workers        map[string]workerCheck `json:"workers,omitempty"`
	DataDirPrivate bool                   `json:"dataDirPrivate"`
	DiskFreeBytes  uint64                 `json:"diskFreeBytes,omitempty"`
	Signer         SystemSignerDoctor     `json:"signer"`
	Databases      []SQLiteHealthReport   `json:"databases"`
	Healthy        bool                   `json:"healthy"`
	Warnings       []string               `json:"warnings,omitempty"`
	CheckedAt      int64                  `json:"checkedAt"`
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
	Schema      int   `json:"schema"`
	GeneratedAt int64 `json:"generatedAt"`
	systemRuntime
	Connection map[string]any   `json:"connection"`
	Doctor     SystemDoctorView `json:"doctor"`
	Audit      map[string]any   `json:"audit"`
	SelfUpdate any              `json:"selfUpdate,omitempty"`
}

func (h *HTTPHandler) buildSystemDoctor(ctx context.Context) SystemDoctorView {
	now := time.Now().UTC()
	rep := SystemDoctorView{
		TaskWorker:    TaskWorkerDoctor{State: "unavailable"},
		systemRuntime: systemRuntime{Version: Version, OS: runtime.GOOS, Arch: runtime.GOARCH},
		Healthy:       false,
		CheckedAt:     now.UnixMilli(),
	}

	if !h.startedAt.IsZero() {
		rep.UptimeSec = max(0, int64(now.Sub(h.startedAt).Seconds()))
	}
	if h.store == nil {
		return rep
	}
	dataDir := strings.TrimSpace(h.store.dir)
	if dataDir != "" {
		rep.Databases = inspectStateSQLiteHealth(ctx, dataDir, h.store)
		storage := InspectStorage(dataDir, rep.Databases)
		rep.DataDirPrivate, rep.DiskFreeBytes = storage.Private, storage.FreeBytes
		rep.Warnings = append(rep.Warnings, storage.Warnings...)
		rep.Healthy = storage.Exists && len(storage.Warnings) == 0
	}

	var checksOK bool
	rep.Workers, checksOK = h.store.workers.snapshot(time.Now())
	if !checksOK {
		rep.Healthy = false
		rep.Warnings = append(rep.Warnings, "Background work needs attention. Check the worker status before restarting.")
	}

	rep.TaskWorker = h.store.taskWorkerStatus()
	if rep.TaskWorker.State != "idle" && rep.TaskWorker.State != "running" {
		rep.Healthy = false
	}

	// A diagnostic read must never initialize a local signer or create a vault.
	h.store.custodyMu.Lock()
	unavailable := h.store.custodyUnavailableReason != ""
	attached := h.store.custodySocketPath != "" || h.store.custodySvc != nil || h.store.custodyClient != nil
	h.store.custodyMu.Unlock()
	if !attached && !unavailable && !h.store.hasCustodyState() {
		return rep
	}
	failed := func() {
		rep.Healthy = false
		rep.Signer.Error = "Custody signer status unavailable."
		rep.Warnings = append(rep.Warnings, rep.Signer.Error)
	}
	if !attached || unavailable {
		failed()
		return rep
	}
	cs, err := h.store.custodyBackend()
	if err != nil || cs == nil {
		failed()
	} else if st, sErr := cs.SecurityStatus(ctx); sErr != nil {
		failed()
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
	return rep
}

func (h *HTTPHandler) systemAdminAPI(w http.ResponseWriter, r *http.Request, token string) {
	path := r.URL.Path
	timeout := 15 * time.Second
	limit := 25
	switch path {
	case "/api/v1/system/backup", "/api/v1/system/backup/recovery-key":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		if path == "/api/v1/system/backup" {
			h.handleSystemBackupPost(w, r, token)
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

	case "/api/v1/system/audit-log":
		timeout = 10 * time.Second
		limit, _ = strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	case "/api/v1/system/doctor", "/api/v1/system/backup/status", "/api/v1/system/support-bundle":
	default:
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	switch path {
	case "/api/v1/system/doctor":
		writeJSON(w, http.StatusOK, h.buildSystemDoctor(ctx))
		return
	case "/api/v1/system/backup/status":
		writeJSON(w, http.StatusOK, h.store.BuildBackupStatus(ctx))
		return
	}

	total, recent, chainErr, err := h.store.readSecurityAudit(ctx, limit)
	const unavailable = "could not read security audit log"
	view := SystemAuditLogView{ChainValid: err == nil && chainErr == nil, TotalEntries: total}
	if err != nil {
		view.ChainError, recent = unavailable, nil
	} else if chainErr != nil {
		view.ChainError = providers.SanitizeDiagValue(chainErr.Error(), 180)
	}
	if path == "/api/v1/system/audit-log" {
		if err != nil {
			writeError(w, http.StatusInternalServerError, unavailable)
			return
		}
		view.Entries = recent
		writeJSON(w, http.StatusOK, view)
		return
	}

	events := make([]map[string]any, len(recent))
	for i, e := range recent {
		events[i] = map[string]any{"createdAt": e.CreatedAt, "eventType": e.EventType, "outcome": e.Outcome}
	}
	doc := h.buildSystemDoctor(ctx)
	bundle := SystemSupportBundle{
		Schema:        1,
		GeneratedAt:   time.Now().UTC().UnixMilli(),
		systemRuntime: doc.systemRuntime,
		Connection:    map[string]any{"location": h.instanceLocation, "remoteTransport": h.effectiveRemoteTransport()},
		Doctor:        doc,
		Audit: map[string]any{
			"chainValid":   view.ChainValid,
			"totalEntries": total,
			"recentCount":  len(events),
			"recentEvents": events,
		},
	}
	if !view.ChainValid {
		bundle.Audit["chainError"] = view.ChainError
	}
	if ctrl := h.selfUpdate.Load(); ctrl != nil {
		bundle.SelfUpdate = ctrl.Status(ctx)
	}
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not serialize support bundle")
		return
	}
	ts := time.UnixMilli(bundle.GeneratedAt).UTC().Format("20060102-150405")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="fased-support-%s.json"`, ts))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(raw, '\n'))
}

func (h *HTTPHandler) handleSystemBackupPost(w http.ResponseWriter, r *http.Request, token string) {
	var req struct {
		Mode              string `json:"mode"`
		Passphrase        string `json:"passphrase"`
		IncludeCustody    *bool  `json:"includeCustody"`
		ExcludeVaultKeys  bool   `json:"excludeVaultKeys"`
		IncludeMarketData bool   `json:"includeMarketData"`
	}
	if r.Body != nil {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != io.EOF && (err != nil || dec.Decode(&struct{}{}) != io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid backup request JSON")
			return
		}
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" && req.Passphrase != "" {
		mode = "full"
	}
	parent, timeout := r.Context(), 3*time.Minute
	switch mode {
	case "full":
		if !backup.ValidNewPassphrase(req.Passphrase) {
			writeAuthCodeError(w, http.StatusBadRequest, fmt.Sprintf("backup passphrase must be at least %d characters", backup.MinPassphraseLength), "passphrase_too_short")
			return
		}
		var ok bool
		parent, ok = h.requireStepUpIfOwnerAuthConfigured(w, r, token, "system-backup", "*")
		if !ok {
			return
		}
		timeout = 5 * time.Minute
	case "", "zero_secrets":
	default:
		writeError(w, http.StatusBadRequest, "unsupported backup mode (use full or zero_secrets)")
		return
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	tmp, err := os.CreateTemp(h.store.dir, ".fased-http-backup-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not stage backup")
		return
	}
	defer os.Remove(tmp.Name())

	var written int64
	var manifest backup.ManifestV2
	if mode == "full" {
		written, manifest, err = h.store.CreateFullEncryptedBackupStream(ctx, tmp, FullBackupOptions{
			Passphrase:        req.Passphrase,
			IncludeCustody:    req.IncludeCustody == nil || *req.IncludeCustody,
			ExcludeVaultKeys:  req.ExcludeVaultKeys,
			IncludeMarketData: req.IncludeMarketData,
		}, h.ratePeerKey(r))
	} else {
		written, err = h.store.CreateZeroSecretsBackupStream(ctx, tmp, req.IncludeMarketData)
	}
	if err = errors.Join(err, tmp.Close(), ctx.Err()); err != nil {
		switch {
		case errors.Is(err, backup.ErrWeakPassphrase):
			writeAuthCodeError(w, http.StatusBadRequest, backup.ErrWeakPassphrase.Error(), "passphrase_too_short")
		case errors.Is(err, custody.ErrVaultKeysIncomplete):
			writeAuthCodeError(w, http.StatusConflict, custody.ErrVaultKeysIncomplete.Error(), "vault_keys_incomplete")
		case errors.Is(err, custody.ErrVaultRootIncluded):
			writeAuthCodeError(w, http.StatusConflict, custody.ErrVaultRootIncluded.Error(), "vault_root_included")
		case errors.Is(err, custody.ErrVaultLocked):
			writeAuthCodeError(w, http.StatusLocked, "custody vault is locked; unlock custody before exporting wallets", "custody_locked")
		case errors.Is(err, custody.ErrOwnerAuthRequired):
			writeAuthCodeError(w, http.StatusForbidden, "owner verification required for custody backup", "step_up_required")
		default:
			writeError(w, http.StatusInternalServerError, "could not create state backup")
		}
		return
	}
	f, err := os.Open(tmp.Name())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not open staged backup")
		return
	}
	defer f.Close()
	stop := context.AfterFunc(ctx, func() { _ = f.Close() })
	defer stop()

	ts := time.Now().UTC().Format("20060102-150405")
	filename := "fased-state-" + ts + ".tar.gz"
	contentType, format := "application/gzip", "fased-backup/1-zero-secrets"
	event, detail := "system.backup.downloaded", fmt.Sprintf("mode=zero_secrets bytes=%d", written)
	var record backup.Delivery
	if mode == "full" {
		// Verify the exact encrypted stream before exposing a download or
		// updating freshness. Rewind the same open file, never a replacement.
		checked, checkErr := h.store.VerifyEncryptedBackupStream(ctx, f, req.Passphrase)
		end, posErr := f.Seek(0, io.SeekCurrent)
		_, rewindErr := f.Seek(0, io.SeekStart)
		if checkErr != nil || ctx.Err() != nil || posErr != nil || end != written || rewindErr != nil || !checked.Valid || checked.CustodyIncluded != manifest.CustodyVaultIncluded || checked.VaultKeysExcluded != manifest.VaultKeysExcluded || checked.MarketDataIncluded != manifest.MarketDataIncluded {
			writeError(w, http.StatusInternalServerError, "encrypted backup verification failed")
			return
		}
		w.Header().Set("X-Fased-Archive-SHA256", checked.ArchiveSHA256)
		record = fullBackupRecord(ctx, h.store, manifest)
		if checked.CustodyIncluded && !manifest.VaultKeysExcluded && checked.MarketDataIncluded {
			record.RecoverySHA256 = checked.ArchiveSHA256
		}
		filename = "fased-backup-" + ts + ".fasedbackup"
		contentType, format = "application/octet-stream", backup.FormatV2
		event = "system.backup.encrypted.downloaded"
		detail = fmt.Sprintf("bytes=%d custody=%t excludeVault=%t", written, manifest.CustodyVaultIncluded, manifest.VaultKeysExcluded)
	}
	w.Header().Set("Cache-Control", "no-store")
	if mode != "full" && strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("envelope")), "json") {
		err = writeBackupEnvelope(w, f, filename, written)
	} else {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		length := strconv.FormatInt(written, 10)
		w.Header().Set("Content-Length", length)
		// Preserve decoded size even if the transport encodes the body.
		w.Header().Set("X-Fased-Archive-Bytes", length)
		w.Header().Set("X-Fased-Backup-Format", format)
		w.Header().Set("X-Fased-Custody-Included", strconv.FormatBool(manifest.CustodyVaultIncluded))
		w.WriteHeader(http.StatusOK)
		_, err = io.CopyN(w, f, written)
	}
	// CopyN returns nil only when the writer accepted every archive byte.
	// A disconnect immediately afterwards cannot revoke that completed transfer.
	if mode == "full" && err == nil {
		h.recordEncryptedDelivery(ctx, r, record, event, detail)
		return
	}
	if err != nil || ctx.Err() != nil {
		audit, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer done()
		h.store.RecordSecurityAudit(audit, event, h.ratePeerKey(r), r.URL.Path, "failed", "transfer interrupted")
		return
	}
	h.store.RecordSecurityAudit(ctx, event, h.ratePeerKey(r), r.URL.Path, "ok", detail)
}

func (h *HTTPHandler) recordEncryptedDelivery(ctx context.Context, r *http.Request, record backup.Delivery, event, detail string) {
	// The client can close the request as soon as it receives the final byte.
	// Only a completed transfer reaches this bounded local commit.
	commit, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer done()
	e := h.store.auditEntry(event, h.ratePeerKey(r), r.URL.Path, "ok", detail)
	if err := h.store.commitEncryptedDelivery(commit, record, e); err != nil {
		coreLogger.Warn("backup delivery persistence failed")
		h.store.RecordSecurityAudit(commit, event, h.ratePeerKey(r), r.URL.Path, "failed", "backup delivered, status unavailable")
		return
	}
	coreLogger.Info("security audit", "event", e.EventType, "actor", e.Actor,
		"subject", e.Subject, "outcome", e.Outcome, "detail", e.Detail)
}

func (s *Store) commitEncryptedDelivery(ctx context.Context, record backup.Delivery, e SecurityAuditEntry) error {
	release, err := beginSecurityAudit(ctx, s.db)
	defer release()
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := record.SaveTx(ctx, tx); err != nil {
		return err
	}
	if stage := insertSecurityAudit(ctx, tx, e); stage != "" {
		return fmt.Errorf("backup audit failed at %s", stage)
	}
	return tx.Commit()
}

func writeBackupEnvelope(w http.ResponseWriter, src io.Reader, filename string, size int64) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprintf(w, `{"filename":%q,"contentType":"application/gzip","bytes":%d,"custodyVaultIncluded":false,"zeroSecrets":true,"contentBase64":"`, filename, size); err != nil {
		return err
	}
	encoder := base64.NewEncoder(base64.StdEncoding, w)
	if _, err := io.CopyN(encoder, src, size); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\"}\n")
	return err
}

func (h *HTTPHandler) authorizeBackupRestoreRequest(w http.ResponseWriter, r *http.Request, token string, requireStepUp bool) (context.Context, bool) {
	if !h.binaryMutation(w, r) {
		return nil, false
	}
	if token != "" && h.ownerSession(r, token) {
		if !h.csrf(w, r, token) {
			return nil, false
		}
		if requireStepUp {
			return h.requireStepUpIfOwnerAuthConfigured(w, r, token, "system-restore", "*")
		}
		return r.Context(), true
	}

	// Pre-auth onboarding restore is permitted ONLY when:
	// 1. Workspace is unclaimed AND caller supplies the valid X-Fased-Claim-Code, OR
	// 2. Local OS owner on a brand-new unconfigured workspace with zero password and zero wallets.
	if okRate, wait := h.allowRateWait(r, "system-restore-preauth", 12); !okRate {
		h.writeRateLimitError(w, wait)
		return nil, false
	}
	claimCode := strings.TrimSpace(r.Header.Get("X-Fased-Claim-Code"))
	if claimCode != "" && h.store.VerifyUnclaimedClaimCode(r.Context(), claimCode) {
		if !h.requireOwnerPeer(w, r) {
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

func (h *HTTPHandler) handleSystemRestore(w http.ResponseWriter, r *http.Request, token string) {
	apply := r.URL.Path == "/api/v1/system/restore"
	authCtx, ok := h.authorizeBackupRestoreRequest(w, r, token, apply)
	if !ok {
		return
	}
	plain, encoded := r.Header.Values("X-Fased-Backup-Passphrase"), r.Header.Values("X-Fased-Backup-Passphrase-B64")
	var passphrase string
	// Never choose between conflicting credentials. Legacy clients send plain ASCII.
	if len(plain)+len(encoded) == 1 {
		if len(plain) == 1 {
			passphrase = plain[0]
		} else if b, err := base64.StdEncoding.Strict().DecodeString(encoded[0]); err == nil && utf8.Valid(b) {
			passphrase = string(b)
		}
	}
	if passphrase == "" {
		writeAuthCodeError(w, http.StatusBadRequest, "backup passphrase or 24-word recovery key is required", "missing_passphrase")
		return
	}
	limit := 4 * time.Minute
	if apply {
		limit = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(authCtx, limit)
	defer cancel()

	r.Body = limitRestoreBody(w, r.Body)
	if !apply {
		res, err := h.store.VerifyEncryptedBackupStream(ctx, r.Body, passphrase)
		if err != nil {
			writeRestoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	digests := r.Header.Values("X-Fased-Archive-SHA256")
	if len(digests) != 1 || len(digests[0]) != 64 {
		writeAuthCodeError(w, http.StatusBadRequest, "verify the backup before restoring", "archive_mismatch")
		return
	}
	if _, err := hex.DecodeString(digests[0]); err != nil {
		writeAuthCodeError(w, http.StatusBadRequest, "invalid archive SHA-256", "archive_mismatch")
		return
	}
	release, err := h.store.beginMaintenance(ctx, h)
	if err != nil {
		writeError(w, http.StatusConflict, "restore maintenance busy")
		return
	}
	defer release()
	res, err := h.store.restoreExclusive(ctx, r.Body, passphrase, h.ratePeerKey(r), strings.ToLower(digests[0]))
	if err != nil {
		writeRestoreError(w, err)
		return
	}
	h.revokeWorkspaceAccess("")
	h.store.RecordSecurityAudit(r.Context(), "system.backup.restored", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("files=%d deks=%d custody=%t", res.FileCount, res.AppDEKsResealed, res.CustodyRestored))
	writeJSON(w, http.StatusOK, res)
}

func writeRestoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errArchiveMismatch):
		writeAuthCodeError(w, http.StatusConflict, err.Error(), "archive_mismatch")
	case errors.Is(err, backup.ErrRestoreConflict):
		writeAuthCodeError(w, http.StatusConflict, err.Error(), "restore_conflict")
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

func limitRestoreBody(w http.ResponseWriter, body io.ReadCloser) io.ReadCloser {
	// The HTTP body contains all files. Allow bounded overhead for tar,
	// incompressible gzip blocks and encrypted frames. Extraction enforces
	// the stricter per-entry and cumulative plaintext limits independently.
	return http.MaxBytesReader(w, body, backup.MaxArchiveBytes)
}

// WorkerProbePath is only honored on the private local IPC transport.
const WorkerProbePath = "/api/v1/health?workers=check"

func (s *Store) taskWorkerStatus() TaskWorkerDoctor {
	if engine := s.loadedTasksEngine(); engine != nil {
		state, active := engine.WorkerStatus()
		return TaskWorkerDoctor{State: state, Active: active}
	}
	if !s.closing.Load() && !s.taskSlot.attaching.Load() && !s.taskWorkerExpected.Load() {
		return TaskWorkerDoctor{State: "idle"}
	}
	return TaskWorkerDoctor{State: "unavailable"}
}

func (s *Store) workersHealthy() bool {
	if !s.taskWorkerExpected.Load() || s.closing.Load() || s.restorePending.Load() || s.taskWorkerStatus().State != "running" {
		return false
	}
	_, ok := s.workers.snapshot(time.Now())
	return ok
}
