package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (h *Handler) SetArchiveSaver(save func() (string, error)) {
	h.archive.mu.Lock()
	defer h.archive.mu.Unlock()
	h.archive.save = save
}

// Stream encrypted exports to a private sibling. Never replace a file even
// when the OS dialog confirmed overwrite. Only the dialog supplies the path.
func (h *Handler) saveArchive(ctx context.Context, w http.ResponseWriter, r *http.Response) {
	p := &h.archive
	if !p.mu.TryLock() {
		fail(w, 409, "picker busy")
		return
	}
	defer p.mu.Unlock()
	n := r.ContentLength
	digest := r.Header.Get("X-Fased-Archive-SHA256")
	if p.save == nil || n <= 0 || n > maxBackupRestoreUploadBytes || r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("X-Fased-Backup-Format") != "fased-backup/2" || len(r.Header.Values("X-Fased-Archive-Bytes")) != 1 || r.Header.Get("X-Fased-Archive-Bytes") != strconv.FormatInt(n, 10) || len(r.Header.Values("X-Fased-Archive-SHA256")) != 1 || len(digest) != 64 {
		fail(w, 502, "invalid archive")
		return
	}
	path, err := p.save()
	if err != nil || ctx.Err() != nil || !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".fasedbackup") {
		fail(w, 409, "backup not saved")
		return
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".fased-save-*")
	if err != nil {
		fail(w, 500, "backup not saved")
		return
	}
	defer os.Remove(f.Name())
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(r.Body, n+1))
	if err != nil || size != n || hex.EncodeToString(hash.Sum(nil)) != digest {
		f.Close()
		fail(w, 502, "invalid archive")
		return
	}
	if errors.Join(f.Sync(), f.Close(), ctx.Err()) != nil {
		fail(w, 500, "backup not saved")
		return
	}
	if os.Link(f.Name(), path) != nil {
		fail(w, 409, "choose an unused backup filename")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"filename": filepath.Base(path), "bytes": size, "sha256": digest})
}
