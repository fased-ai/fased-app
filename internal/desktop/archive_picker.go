package desktop

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Linux WebKit can crash constructing a scheme request from a file-backed
// Blob. Only the OS dialog supplies a path. The page receives a short-lived
// reference, never pathname access or the contents of the selected file.
type archivePicker struct {
	mu          sync.Mutex
	save        func() (string, error)
	choose      func() (string, error)
	token, path string
	info        os.FileInfo
	expires     time.Time
}

func (h *Handler) SetArchivePicker(choose func() (string, error)) {
	h.archive.mu.Lock()
	defer h.archive.mu.Unlock()
	h.archive.choose = choose
}

func (p *archivePicker) selectFile(w http.ResponseWriter) {
	if !p.mu.TryLock() {
		fail(w, 409, "picker busy")
		return
	}
	defer p.mu.Unlock()
	p.token, p.path, p.info = "", "", nil
	if p.choose == nil {
		fail(w, 503, "picker unavailable")
		return
	}
	path, err := p.choose()
	if err != nil {
		fail(w, 400, "selection failed")
		return
	}
	if path == "" {
		w.WriteHeader(204)
		return
	}
	info, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".fasedbackup") || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxBackupRestoreUploadBytes {
		fail(w, 400, "invalid archive")
		return
	}
	p.token, p.path, p.info, p.expires = rand.Text(), path, info, time.Now().Add(30*time.Minute)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"selection": p.token, "name": info.Name(), "size": info.Size()})
}

func (p *archivePicker) open(token string) *os.File {
	if !p.mu.TryLock() {
		return nil
	}
	defer p.mu.Unlock()
	if token == "" || token != p.token || !time.Now().Before(p.expires) {
		return nil
	}
	info, err := os.Lstat(p.path)
	if err != nil || !os.SameFile(info, p.info) || info.Size() != p.info.Size() || !info.ModTime().Equal(p.info.ModTime()) {
		return nil
	}
	f, err := os.Open(p.path)
	if err != nil {
		return nil
	}
	if st, e := f.Stat(); e != nil || !os.SameFile(info, st) {
		f.Close()
		return nil
	}
	return f
}
