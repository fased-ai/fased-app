package core

import (
	"crypto/sha256"
	"fmt"
	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/custody"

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
	"strconv"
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
			if s.BuildBackupStatus(t.Context()).LastBackupAt != 0 {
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

func TestDoctorSignerEvidence(t *testing.T) {
	ctx := context.Background()
	h := &HTTPHandler{}
	if h.buildSystemDoctor(ctx).Healthy {
		t.Error("healthy without storage")
	}
	s := fixtureStore(t)
	h.store = s
	if !s.hasCustodyState() {
		h.buildSystemDoctor(ctx)
		if s.hasCustodyState() {
			t.Error("doctor initialized a local vault")
		}
	}
	s.custodyMu.Lock()
	s.custodyUnavailableReason = "private-fixture-path"
	s.custodyMu.Unlock()
	report := h.buildSystemDoctor(ctx)
	if report.Healthy || report.Signer.Connected || report.Signer.Error == "" || len(report.Warnings) == 0 || strings.Contains(report.Signer.Error, "private-fixture-path") {
		t.Error("missing or unsanitized signer failure")
	}
}

func TestBackupArchiveLength(t *testing.T) {
	s := fixtureStore(t)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"{}", `{"mode":"full","passphrase":"fixture-passphrase","includeCustody":false}`} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/v1/system/backup", strings.NewReader(body))
		h.handleSystemBackupPost(w, r, "")
		if body != "{}" && w.Header().Get("X-Fased-Archive-SHA256") != fmt.Sprintf("%x", sha256.Sum256(w.Body.Bytes())) {
			t.Error("full backup missing verified archive digest")
		}
		if w.Code != 200 || w.Body.Len() == 0 || w.Header().Get("X-Fased-Archive-Bytes") != strconv.Itoa(w.Body.Len()) || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
			t.Errorf("status %d, declared %q for %d archive bytes", w.Code, w.Header().Get("X-Fased-Archive-Bytes"), w.Body.Len())
		}
	}
}

type interruptedInventory struct{ custody.Backend }

func (interruptedInventory) ListLighterAPIKeys(context.Context) ([]custody.LighterKeyPublic, error) {
	return nil, io.ErrUnexpectedEOF
}

func TestBackupInventoryReadFailure(t *testing.T) {
	s := fixtureStore(t)
	c, err := s.funds.Backend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("INSERT OR REPLACE INTO instance_security_meta(k,v) VALUES('backup_status_json',?)", `{"lastBackupAt":1}`); err != nil {
		t.Fatal(err)
	}
	if got := s.BuildBackupStatus(t.Context()); !got.StaleWarning || got.StaleReason != "delivery_unavailable" || got.LastBackupAt != 0 {
		t.Fatalf("damaged receipt: %+v", got)
	}
	if err = (backup.Delivery{LastBackupAt: s.now().UnixMilli(), CustodyIncluded: true, Mode: "full", Version: Version}).Save(t.Context(), s.db); err != nil {
		t.Fatal(err)
	}
	if got := s.BuildBackupStatus(t.Context()); got.StaleWarning {
		t.Fatalf("intact control: %+v", got)
	}
	s.funds.Backend = func() (custody.Backend, error) { return interruptedInventory{c}, nil }
	if got := s.BuildBackupStatus(t.Context()); !got.CustodyAvailable || !got.StaleWarning || got.StaleReason != "inventory_unavailable" {
		t.Fatalf("missing inventory: %+v", got)
	}
}

func TestMixedVaultRecoveryDisclosure(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, backup.CustodyArchiveEntry)
	if err := EnsurePrivateDirectory(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE wallets(id,role,custody,hd_root_id,derivation_path);
 CREATE TABLE wallet_keys(wallet_id,key_nonce,key_ciphertext);
 CREATE TABLE evm_wallets(role,custody,key_nonce,key_ciphertext);
 CREATE TABLE hd_roots(id);CREATE TABLE hyperliquid_keys(id);CREATE TABLE lighter_keys(id);
 INSERT INTO hd_roots VALUES('root');
 INSERT INTO wallets VALUES('sol','vault','native_signer','root','child');
 INSERT INTO wallet_keys VALUES('sol',X'',X'');
 INSERT INTO evm_wallets VALUES('vault','native_signer',X'',X'');`)
	if e := db.Close(); e != nil || err != nil {
		t.Fatal(err, e)
	}
	meta := backup.CustodyMeta{SolanaWallets: 1, EVMWallets: 1, HDRoots: 1, VaultWallets: 2, VaultKeysExcluded: true}
	archive := &backup.VerifiedArchive{Keybag: &backup.PortableKeybag{}, Manifest: backup.ManifestV2{CustodyVaultIncluded: true, VaultKeysExcluded: true, CustodyMeta: &meta, Files: map[string]backup.FileRecord{backup.CustodyArchiveEntry: {}}}}
	_, review, err := ValidateBackupFiles(ctx, dir, archive, func(context.Context, string, []byte) (custody.CustodyBackupMeta, error) {
		return custody.CustodyBackupMeta(meta), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	warnings := strings.Join(review.Warnings, " ")
	if review.VaultKeysExcluded || review.CustodyMeta.VaultKeysExcluded || !strings.Contains(warnings, "full secret backup") || !strings.Contains(warnings, "outside the retained HD root") {
		t.Fatalf("mixed inventory: %+v", review)
	}
}

func TestDoctorTaskWorker(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	h := &HTTPHandler{store: s}
	check := func(want string) {
		t.Helper()
		rep := h.buildSystemDoctor(ctx)
		wire, err := json.Marshal(rep)
		if err != nil || !strings.Contains(string(wire), `"taskWorker":{"state":"`+want+`","active":0}`) {
			t.Fatalf("missing worker state %s", want)
		}
		if (want == "stopped" || want == "unavailable") && rep.Healthy {
			t.Fatal("reported healthy without required worker")
		}
	}
	check("idle")
	s.taskWorkerExpected.Store(true)
	check("unavailable")
	if s.loadedTasksEngine() != nil {
		t.Fatal("diagnostics started Tasks")
	}
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	e.Start(ctx)
	check("running")
	e.Stop()
	check("stopped")
	e.Start(ctx)
	check("running")
	s.closing.Store(true)
	defer s.closing.Store(false)
	check("unavailable")
}

func TestEncryptedDeliveryAuditAfterDisconnect(t *testing.T) {
	s := fixtureStore(t)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/system/backup", nil)
	record := backup.Delivery{Mode: "full", Version: Version, LastBackupAt: s.now().UnixMilli()}
	cancel() // the complete transfer was already checked
	const event = "system.backup.encrypted.downloaded"
	h.recordEncryptedDelivery(ctx, r, record, event, "custody=false")
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM security_audit_log WHERE event_type=? AND outcome='ok'", event).Scan(&count); err != nil || count != 1 || backup.LastDelivery(t.Context(), s.db).LastBackupAt != record.LastBackupAt {
		t.Fatalf("missing completed delivery or audit: %v, audit count %d", err, count)
	}
}

func TestEncryptedDeliveryAuditRollback(t *testing.T) {
	s := fixtureStore(t)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/system/backup", nil)
	const event = "system.backup.encrypted.downloaded"
	record := backup.Delivery{Mode: "full", Version: Version, LastBackupAt: s.now().UnixMilli()}
	h.recordEncryptedDelivery(ctx, r, record, event, "custody=false")
	check := func(want int64, count int) {
		t.Helper()
		var n int
		err := s.db.QueryRow("SELECT count(*) FROM security_audit_log WHERE event_type=? AND outcome='ok'", event).Scan(&n)
		if got := backup.LastDelivery(ctx, s.db).LastBackupAt; err != nil || n != count || got != want {
			t.Fatalf("last delivery %d want %d, success audits %d want %d, err %v", got, want, n, count, err)
		}
	}
	check(record.LastBackupAt, 1)
	if _, err := s.db.Exec(`CREATE TRIGGER skip_delivery BEFORE INSERT ON security_audit_log
		WHEN NEW.outcome='ok' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	record.LastBackupAt++
	h.recordEncryptedDelivery(ctx, r, record, event, "custody=false")
	check(record.LastBackupAt-1, 1)
	if _, err := s.db.Exec("DROP TRIGGER skip_delivery"); err != nil {
		t.Fatal(err)
	}
	h.recordEncryptedDelivery(ctx, r, record, event, "custody=false")
	check(record.LastBackupAt, 2)
}

type finalByteWriter struct {
	http.ResponseWriter
	cancel    context.CancelFunc
	sent      int
	interrupt bool
}

func (w *finalByteWriter) Write(b []byte) (int, error) {
	size, err := strconv.Atoi(w.Header().Get("Content-Length"))
	if err != nil {
		return 0, err
	}
	if w.sent+len(b) == size {
		defer w.cancel()
		if w.interrupt {
			n, _ := w.ResponseWriter.Write(b[:len(b)-1])
			return n, io.ErrUnexpectedEOF
		}
	}
	n, err := w.ResponseWriter.Write(b)
	w.sent += n
	return n, err
}

func TestEncryptedDeliveryBoundary(t *testing.T) {
	for _, interrupt := range []bool{true, false} {
		t.Run(fmt.Sprintf("interrupt=%v", interrupt), func(t *testing.T) {
			s := fixtureStore(t)
			h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/system/backup", strings.NewReader(`{"mode":"full","passphrase":"fixture-passphrase","includeCustody":false}`))
			recorder := httptest.NewRecorder()
			w := &finalByteWriter{ResponseWriter: recorder, cancel: cancel, interrupt: interrupt}
			h.handleSystemBackupPost(w, r, "")
			n, err := strconv.Atoi(recorder.Header().Get("Content-Length"))
			if interrupt {
				n--
			}
			if err != nil || n < 2 || ctx.Err() == nil || recorder.Code != 200 || recorder.Body.Len() != n {
				t.Fatal("did not reach final byte")
			}
			var outcome string
			err = s.db.QueryRow("SELECT outcome FROM security_audit_log WHERE event_type='system.backup.encrypted.downloaded'").Scan(&outcome)
			if err != nil || outcome != map[bool]string{true: "failed", false: "ok"}[interrupt] || (backup.LastDelivery(t.Context(), s.db).LastBackupAt > 0) == interrupt {
				t.Errorf("unexpected delivery outcome %q, err %v", outcome, err)
			}
		})
	}
}
