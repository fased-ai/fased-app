package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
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
	sbResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/system/support-bundle", ts.URL, token, "", "", "application/json")
	if sbResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/system/support-bundle: %d", sbResp.StatusCode)
	}
	var sb SystemSupportBundle
	if err := json.NewDecoder(sbResp.Body).Decode(&sb); err != nil {
		t.Fatal(err)
	}
	_ = sbResp.Body.Close()
	if sb.Schema != 1 || !sb.Doctor.Healthy {
		t.Fatalf("unexpected support bundle: %+v", sb)
	}
}
