package desktop

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeArchiveSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.fasedbackup")
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"short", "ab", 502}, {"changed", "abd", 502}, {"long", "abcd", 502}, {"cancel", "abc", 409}, {"saved", "abc", 200}, {"collision", "xyz", 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(t.TempDir(), nil)
			h.SetArchiveSaver(func() (string, error) {
				if tc.name == "cancel" {
					return "", nil
				}
				return path, nil
			})
			w := httptest.NewRecorder()
			r := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body)), ContentLength: 3}
			r.Header.Set("Content-Type", "application/octet-stream")
			r.Header.Set("X-Fased-Backup-Format", "fased-backup/2")
			r.Header.Set("X-Fased-Archive-Bytes", "3")
			digest := sha256.Sum256([]byte("abc"))
			if tc.name == "collision" {
				digest = sha256.Sum256([]byte(tc.body))
			}
			r.Header.Set("X-Fased-Archive-SHA256", fmt.Sprintf("%x", digest))
			h.saveArchive(context.Background(), w, r)
			if w.Code != tc.status || strings.Contains(w.Body.String(), dir) {
				t.Fatal(w.Code, w.Body.String())
			}
			entries, e := os.ReadDir(dir)
			if e != nil {
				t.Fatal(e)
			}
			if tc.name == "saved" || tc.name == "collision" {
				b, e := os.ReadFile(path)
				st, err := os.Stat(path)
				if e != nil || err != nil || len(entries) != 1 || string(b) != "abc" || st.Mode().Perm() != 0600 {
					t.Fatal("wrong content, permission or leftover file")
				}
			} else if len(entries) != 0 {
				t.Fatal("partial save")
			}
		})
	}
}
