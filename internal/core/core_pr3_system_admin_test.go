package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCorePR3SystemAdminEndpointsAndBackup(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state")
	if err := EnsurePrivateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	code, err := store.IssueClaimCode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	token, err := store.Claim(context.Background(), code.Code, "OwnerPass123!")
	if err != nil {
		t.Fatal(err)
	}
	csrf := store.CSRFToken(token)

	ts := httptest.NewUnstartedServer(nil)
	h, err := NewHTTPHandler(store, "http://"+ts.Listener.Addr().String(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = h
	ts.Start()
	t.Cleanup(ts.Close)

	// 1. Unauthenticated requests rejected.
	for _, path := range []string{"/api/v1/system/doctor", "/api/v1/system/audit-log", "/api/v1/system/support-bundle"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s, got %d", path, resp.StatusCode)
		}
	}

	// 2. GET /api/v1/system/doctor returns valid SQLite health & disk free.
	docResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/system/doctor", ts.URL, token, "", "", "application/json")
	if docResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/system/doctor: %d", docResp.StatusCode)
	}
	var doc SystemDoctorView
	if err := json.NewDecoder(docResp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	_ = docResp.Body.Close()
	if !doc.Healthy || !doc.DataDirPrivate || doc.DiskFreeBytes == 0 || len(doc.Databases) == 0 {
		t.Fatalf("unexpected doctor response: %+v", doc)
	}

	// 3. POST /api/v1/system/backup?envelope=json produces a valid tar.gz containing backup-manifest.json and core.sqlite.
	bkResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/system/backup?envelope=json", ts.URL, token, csrf, "", "application/json")
	if bkResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(bkResp.Body)
		_ = bkResp.Body.Close()
		t.Fatalf("POST /api/v1/system/backup?envelope=json: %d %s", bkResp.StatusCode, string(raw))
	}
	var bk struct {
		Filename             string `json:"filename"`
		Bytes                int    `json:"bytes"`
		ContentBase64        string `json:"contentBase64"`
		CustodyVaultIncluded bool   `json:"custodyVaultIncluded"`
	}
	if err := json.NewDecoder(bkResp.Body).Decode(&bk); err != nil {
		t.Fatal(err)
	}
	_ = bkResp.Body.Close()
	if bk.CustodyVaultIncluded || bk.Bytes == 0 || bk.Filename == "" {
		t.Fatalf("unexpected backup envelope: %+v", bk)
	}
	rawArchive, err := base64.StdEncoding.DecodeString(bk.ContentBase64)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(rawArchive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		seen[hdr.Name] = true
	}
	_ = gz.Close()
	if !seen["backup-manifest.json"] || !seen["core.sqlite"] {
		t.Fatalf("missing expected backup archive entries: %+v", seen)
	}

	// 4. GET /api/v1/system/audit-log shows chainValid=true and the backup download event.
	audResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/system/audit-log?limit=20", ts.URL, token, "", "", "application/json")
	if audResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/system/audit-log: %d", audResp.StatusCode)
	}
	var aud SystemAuditLogView
	if err := json.NewDecoder(audResp.Body).Decode(&aud); err != nil {
		t.Fatal(err)
	}
	_ = audResp.Body.Close()
	if !aud.ChainValid || aud.TotalEntries == 0 || len(aud.Entries) == 0 {
		t.Fatalf("unexpected audit log view: %+v", aud)
	}
	foundBackupEvent := false
	for _, e := range aud.Entries {
		if e.EventType == "system.backup.downloaded" {
			foundBackupEvent = true
		}
	}
	if !foundBackupEvent {
		t.Fatalf("expected system.backup.downloaded in audit entries: %+v", aud.Entries)
	}

	// 5. GET /api/v1/system/support-bundle returns redacted JSON bundle.
	for range 25 {
		store.RecordSecurityAudit(t.Context(), "test.preview", "owner", "", "ok", "private detail")
	}
	sbResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/system/support-bundle", ts.URL, token, "", "", "application/json")
	if sbResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/system/support-bundle: %d", sbResp.StatusCode)
	}
	var sb SystemSupportBundle
	if err := json.NewDecoder(sbResp.Body).Decode(&sb); err != nil {
		t.Fatal(err)
	}
	_ = sbResp.Body.Close()
	events, ok := sb.Audit["recentEvents"].([]any)
	if !ok || len(events) != 25 || sb.Audit["recentCount"] != float64(25) || sb.Audit["totalEntries"] != float64(aud.TotalEntries+25) || sb.Audit["chainValid"] != true {
		t.Fatal("support preview does not match audit history")
	}
	if sb.Schema != 1 || !sb.Doctor.Healthy {
		t.Fatalf("unexpected support bundle: %+v", sb)
	}
}

type interruptedDownload struct {
	header http.Header
	status int
	writes int
}

func (w *interruptedDownload) Header() http.Header    { return w.header }
func (w *interruptedDownload) WriteHeader(status int) { w.status = status }
func (w *interruptedDownload) Write(p []byte) (int, error) {
	w.writes++
	return len(p) / 2, io.ErrClosedPipe
}

func TestF5DownloadFailure(t *testing.T) {
	for _, tc := range []struct{ name, query, body string }{
		{"plain", "", "{}"}, {"json", "?envelope=json", "{}"}, {"encrypted", "", `{"passphrase":"fixture-only-backup","includeCustody":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixtureStore(t)
			h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			w := &interruptedDownload{header: make(http.Header)}
			r := httptest.NewRequest("POST", "/api/v1/system/backup"+tc.query, strings.NewReader(tc.body))
			h.handleSystemBackupPost(w, r, "")
			if w.status != 200 || w.writes != 1 {
				t.Fatalf("unexpected response %d, writes %d", w.status, w.writes)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("cacheable backup")
			}
			if _, fresh := s.loadBackupMetaRecord(t.Context()); fresh {
				t.Error("failed export marked fresh")
			}
			_, entries, chainErr, err := s.readSecurityAudit(t.Context(), 10)
			if chainErr != nil {
				t.Fatal(chainErr)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.HasSuffix(e.EventType, ".downloaded") && e.Outcome == "ok" {
					t.Error("failed write recorded as completed download")
				}
			}
			if left, err := filepath.Glob(filepath.Join(s.dir, ".fased-*backup-*")); err != nil || len(left) > 0 {
				t.Error("backup staging leak", left, err)
			}
			if left, err := filepath.Glob(filepath.Join(s.dir, ".fased-http-*")); err != nil || len(left) > 0 {
				t.Error("HTTP staging leak", left, err)
			}
		})
	}
}

func TestF5BackupRequestBoundary(t *testing.T) {
	s := fixtureStore(t)
	h := &HTTPHandler{store: s}
	for _, body := range []string{"{}{}", "{}" + strings.Repeat(" ", 16<<10), `{"unexpected":true}`, `{"mode":"other"}`, `{"mode":"full","passphrase":"short"}`} {
		r := httptest.NewRequest("POST", "/api/v1/system/backup", strings.NewReader(body))
		w := httptest.NewRecorder()
		h.handleSystemBackupPost(w, r, "")
		if w.Code != 400 {
			t.Errorf("accepted invalid request of length %d, status %d", len(body), w.Code)
		}
	}
}

func TestJ3OwnerReports(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "audit.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Store{db: db, now: time.Now}
	h := &HTTPHandler{store: s}
	ctx := t.Context()
	const audit = "/api/v1/system/audit-log"
	const support = "/api/v1/system/support-bundle"
	request := func(c context.Context, method, path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.systemAdminAPI(w, httptest.NewRequestWithContext(c, method, path, nil), "")
		if w.Code != status {
			t.Fatalf("%s %s: %d", method, path, w.Code)
		}
		return w
	}
	bundle := func(c context.Context) map[string]any {
		t.Helper()
		w := request(c, "GET", support+"?limit=200", 200)
		if w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment; filename=\"fased-support-") || w.Header().Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatal("invalid download headers")
		}
		var b SystemSupportBundle
		if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
			t.Fatal(err)
		}
		if b.Version != Version || b.OS == "" || b.Arch == "" || b.systemRuntime != b.Doctor.systemRuntime {
			t.Error("missing or inconsistent runtime fields")
		}
		if (b.SelfUpdate != nil) != (h.selfUpdate.Load() != nil) {
			t.Error("unexpected self-update status")
		}
		if b.Schema != 1 || b.Connection == nil || strings.Contains(w.Body.String(), "private-marker") {
			t.Error("invalid or overly detailed support download")
		}
		return b.Audit
	}
	for _, path := range []string{audit, support} {
		request(ctx, "POST", path, 405)
	}
	if a := bundle(ctx); a["chainValid"] != true || a["totalEntries"] != float64(0) || a["chainError"] != nil {
		t.Fatal("unverified empty history")
	}
	h.selfUpdate.Store(&SelfUpdateController{status: SelfUpdateStatusView{Phase: "idle"}})
	s.RecordSecurityAudit(ctx, "event", "private-marker", "private-marker", "ok", "private-marker")
	if !strings.Contains(request(ctx, "GET", audit, 200).Body.String(), "private-marker") {
		t.Fatal("missing owner fields")
	}
	a := bundle(ctx)
	events := a["recentEvents"].([]any)
	e := events[0].(map[string]any)
	if len(events) != 1 || len(e) != 3 || e["eventType"] != "event" || e["outcome"] != "ok" || e["createdAt"] == nil {
		t.Fatal("unexpected support projection")
	}
	unavailable := func(c context.Context) {
		t.Helper()
		w := request(c, "GET", audit, 500)
		if !strings.Contains(w.Body.String(), "could not read security audit log") || strings.Contains(w.Body.String(), "private-marker") {
			t.Error("incorrect owner read failure")
		}
		a := bundle(c)
		if a["chainValid"] != false || a["chainError"] != "could not read security audit log" || a["recentCount"] != float64(0) {
			t.Error("expected a generic unavailable report")
		}
	}
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	unavailable(expired)
	if _, err := db.Exec("UPDATE security_audit_log SET created_at='private-marker'"); err != nil {
		t.Fatal(err)
	}
	unavailable(ctx)
	if _, err := db.Exec("UPDATE security_audit_log SET created_at=1"); err != nil {
		t.Fatal(err)
	}
	if a := bundle(ctx); a["chainValid"] != false || a["chainError"] != "security audit hash mismatch at id=1" || a["recentCount"] != float64(1) {
		t.Fatal("missing integrity diagnostic after reload")
	}
}
