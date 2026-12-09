package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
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
				rep.Signer.Error = sanitizeDiagValue(err.Error(), 160)
			}
		} else if st, sErr := cs.SecurityStatus(ctx); sErr != nil {
			rep.Signer.Error = sanitizeDiagValue(sErr.Error(), 160)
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
			view.ChainError = sanitizeDiagValue(chainErr.Error(), 180)
		}
		writeJSON(w, http.StatusOK, view)
		return

	case "/api/v1/system/backup":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		archiveBytes, err := h.buildStateBackupArchive(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not create state backup")
			return
		}
		h.store.RecordSecurityAudit(r.Context(), "system.backup.downloaded", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("bytes=%d", len(archiveBytes)))
		ts := time.Now().UTC().Format("20060102-150405")
		filename := fmt.Sprintf("fased-state-%s.tar.gz", ts)
		if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("envelope")), "json") {
			writeJSON(w, http.StatusOK, map[string]any{
				"filename":             filename,
				"contentType":          "application/gzip",
				"bytes":                len(archiveBytes),
				"contentBase64":        base64.StdEncoding.EncodeToString(archiveBytes),
				"custodyVaultIncluded": false,
			})
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.Header().Set("X-Fased-Custody-Included", "false")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(archiveBytes)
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
			auditSummary["chainError"] = sanitizeDiagValue(chainErr.Error(), 180)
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

func (h *HTTPHandler) buildStateBackupArchive(ctx context.Context) ([]byte, error) {
	if h.store == nil || strings.TrimSpace(h.store.dir) == "" {
		return nil, errors.New("state directory unavailable")
	}
	absData := h.store.dir
	coreDBPath := filepath.Join(absData, "core.sqlite")
	if _, err := os.Stat(coreDBPath); err != nil {
		return nil, err
	}
	stageDir, err := os.MkdirTemp(absData, ".fased-web-backup-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0o700)

	manifest := coreBackupManifest{
		Schema:               1,
		Version:              Version,
		CreatedAt:            time.Now().UTC().Unix(),
		Files:                map[string]string{},
		CustodyVaultIncluded: false,
	}

	hashFile := func(p string) (string, error) {
		f, err := os.Open(p)
		if err != nil {
			return "", err
		}
		defer f.Close()
		sum := sha256.New()
		if _, err := io.Copy(sum, f); err != nil {
			return "", err
		}
		return hex.EncodeToString(sum.Sum(nil)), nil
	}

	dbPaths := append([]string{"core.sqlite", "agents.sqlite"}, DiscoverOptionalStateSQLitePaths(absData)...)
	for _, relPath := range dbPaths {
		src := filepath.Join(absData, filepath.FromSlash(relPath))
		if _, statErr := os.Stat(src); errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		dst := filepath.Join(stageDir, filepath.FromSlash(relPath))
		if mkErr := os.MkdirAll(filepath.Dir(dst), 0o700); mkErr != nil {
			return nil, mkErr
		}
		if err := SnapshotSQLite(ctx, src, dst); err != nil {
			return nil, err
		}
		sum, err := hashFile(dst)
		if err != nil {
			return nil, err
		}
		manifest.Files[relPath] = sum
	}

	for _, name := range []string{"server-config.json", "model-manifest.json", "ai-credentials.json"} {
		src := filepath.Join(absData, name)
		info, statErr := os.Lstat(src)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if name == "ai-credentials.json" {
			manifest.HasAIVault = true
		}
		raw, rErr := os.ReadFile(src)
		if rErr != nil {
			return nil, rErr
		}
		dst := filepath.Join(stageDir, name)
		if wErr := os.WriteFile(dst, raw, 0o600); wErr != nil {
			return nil, wErr
		}
		sum, err := hashFile(dst)
		if err != nil {
			return nil, err
		}
		manifest.Files[name] = sum
	}

	manifestRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(stageDir, "backup-manifest.json")
	if err := os.WriteFile(manifestPath, append(manifestRaw, '\n'), 0o600); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	names := make([]string, 0, len(manifest.Files)+1)
	names = append(names, "backup-manifest.json")
	for k := range manifest.Files {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		srcPath := filepath.Join(stageDir, filepath.FromSlash(name))
		info, sErr := os.Stat(srcPath)
		if sErr != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, sErr
		}
		hdr := &tar.Header{
			Name:    name,
			Mode:    0o600,
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, err
		}
		f, oErr := os.Open(srcPath)
		if oErr != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, oErr
		}
		_, cErr := io.Copy(tw, f)
		_ = f.Close()
		if cErr != nil {
			_ = tw.Close()
			_ = gz.Close()
			return nil, cErr
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
