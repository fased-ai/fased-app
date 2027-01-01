package desktop

import (
	"context"
	"encoding/json"
	"github.com/fased-ai/fased-app/internal/core"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeArchiveSelection(t *testing.T) {
	h := NewHandler(t.TempDir(), nil)
	path := filepath.Join(t.TempDir(), "test.fasedbackup")
	if err := os.WriteFile(path, []byte("Paper"), 0600); err != nil {
		t.Fatal(err)
	}
	selected := path
	h.SetArchivePicker(func() (string, error) { return selected, nil })
	request := func(route, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "wails://wails/api/v1/"+route, nil)
		r.Header.Set("Content-Type", "application/octet-stream")
		if token != "" {
			r.Header.Set("X-Fased-Archive-Selection", token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	pick := func() string {
		w := request("installation/backup-file", "")
		var entry struct {
			Selection string
			Size      int
		}
		if w.Code != 200 || strings.Contains(w.Body.String(), filepath.Dir(path)) || json.Unmarshal(w.Body.Bytes(), &entry) != nil || entry.Size != 5 || entry.Selection == "" {
			t.Fatal("selection", w.Code)
		}
		return entry.Selection
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, e := io.ReadAll(r.Body)
		if e != nil || string(b) != "Paper" || r.Header.Get("X-Fased-Archive-Selection") != "" {
			t.Error("invalid stream")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, "{}")
	}))
	defer mock.Close()
	h.newClient = func(context.Context, string) (*core.Client, bool, json.RawMessage, error) {
		return &core.Client{Endpoint: core.Endpoint{URL: mock.URL, InstanceID: "i"}, HTTP: mock.Client()}, false, nil, nil
	}
	token := pick()
	const verify = "system/restore/verify"
	if request(verify, token).Code != 200 || request("system/restore", token).Code != 200 {
		t.Fatal("stream refused")
	}
	selected = ""
	if request("installation/backup-file", "").Code != 204 || request(verify, token).Code != 409 {
		t.Fatal("cancel")
	}
	selected = path
	token = pick()
	h.archive.expires = time.Now().Add(-time.Minute)
	if request(verify, token).Code != 409 {
		t.Fatal("expired")
	}
	token = pick()
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("Other"), 0600); err != nil {
		t.Fatal(err)
	}
	if request(verify, token).Code != 409 {
		t.Fatal("replacement")
	}
}
