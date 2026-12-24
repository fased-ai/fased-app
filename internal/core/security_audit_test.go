package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestJ1AuditHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.sqlite")
	open := func() *Store {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return &Store{db: db, now: func() time.Time { return time.Unix(1700000000, 0) }}
	}
	s := open()
	read := func(ctx context.Context, limit string, status int) SystemAuditLogView {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/system/audit-log?limit="+limit, nil)
		(&HTTPHandler{store: s}).systemAdminAPI(w, r, "")
		if w.Code != status {
			t.Fatalf("status %d, want %d", w.Code, status)
		}
		var v SystemAuditLogView
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
			if v.Entries == nil {
				t.Fatal("missing entries")
			}
		}
		return v
	}
	ctx := t.Context()
	if v := read(ctx, "1", 200); !v.ChainValid || v.TotalEntries != 0 || len(v.Entries) != 0 {
		t.Fatal("invalid empty history")
	}
	appendEvent := func() { s.RecordSecurityAudit(ctx, "test", "owner", "subject", "ok", "detail") }
	appendEvent()
	// Pin the existing v1 format independently of the shared writer and reader.
	const firstHash = "e28c9bc8d5267e5677b83d3e7f4687d603c4812ef3d52fdca40c288035472feb"
	if v := read(ctx, "1", 200); len(v.Entries) != 1 || v.Entries[0].EntryHash != firstHash {
		t.Fatal("audit history encoding changed")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 206 {
			appendEvent()
		}
	}()
	defer func() { <-done }()
	for range 80 {
		v := read(ctx, "1", 200)
		if !v.ChainValid || len(v.Entries) != 1 || v.Entries[0].ID != int64(v.TotalEntries) {
			t.Fatalf("split snapshot: total %d, recent %v", v.TotalEntries, v.Entries)
		}
	}
	<-done
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	read(cancelCtx, "1", 500)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	read(ctx, "1", 500)
	s = open()
	for _, limit := range []string{"1", "25", "50", "200", "-1", "0", "201", "bad", ""} {
		want, _ := strconv.Atoi(limit)
		if want < 1 || want > 200 {
			want = 50
		}
		v := read(ctx, limit, 200)
		if !v.ChainValid || v.TotalEntries != 207 || len(v.Entries) != want {
			t.Fatalf("limit %q: count %d, entries %d", limit, v.TotalEntries, len(v.Entries))
		}
		for i, e := range v.Entries {
			if e.ID != int64(207-i) || e.CreatedAt != 1700000000 {
				t.Fatalf("unexpected row %d: %+v", i, e)
			}
		}
	}
	for _, tc := range []struct{ field, msg string }{{"detail", "hash mismatch"}, {"prev_hash", "chain break"}} {
		if _, err := s.db.ExecContext(ctx, "UPDATE security_audit_log SET "+tc.field+"='changed' WHERE id=3"); err != nil {
			t.Fatal(err)
		}
		v := read(ctx, "25", 200)
		if v.ChainValid || v.TotalEntries != 2 || !strings.Contains(v.ChainError, tc.msg+" at id=3") || len(v.Entries) != 25 || v.Entries[0].ID != 207 {
			t.Fatalf("invalid prefix or page: %d %q", v.TotalEntries, v.ChainError)
		}
	}
}

func TestJ2AuditPersistence(t *testing.T) {
	var logs bytes.Buffer
	prev := coreLogger
	coreLogger = newRedactingLogger(&logs)
	t.Cleanup(func() { coreLogger = prev })
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "audit.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Store{db: db, now: time.Now}
	run := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	failed := func(c context.Context, stage string) {
		t.Helper()
		logs.Reset()
		s.RecordSecurityAudit(c, "test", "owner", "", "ok", "password=hidden-marker")
		out := logs.String()
		if strings.Count(out, "security audit persistence failed") != 1 || !strings.Contains(out, "stage="+stage) || strings.Contains(out, "hidden-marker") || len(out) > 512 {
			t.Errorf("missing or unsafe %s diagnostic: %s", stage, out)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	failed(cancelled, "setup")
	run("CREATE TABLE security_audit_log(id INTEGER PRIMARY KEY, created_at INTEGER)")
	failed(ctx, "previous")
	run("ALTER TABLE security_audit_log ADD COLUMN entry_hash TEXT")
	run("INSERT INTO security_audit_log(id, created_at) VALUES (1, 1)")
	failed(ctx, "previous")
	run("DROP TABLE security_audit_log")
	s.RecordSecurityAudit(ctx, " ", "\n", "password=hidden-marker", " ", "first")
	for _, action := range []string{"ABORT, 'hidden-marker'", "IGNORE"} {
		run("CREATE TRIGGER reject BEFORE INSERT ON security_audit_log BEGIN SELECT RAISE(" + action + "); END")
		failed(ctx, "insert")
		run("DROP TRIGGER reject")
	}
	logs.Reset()
	s.RecordSecurityAudit(ctx, "test", "owner", "", "ok", "password=hidden-marker")
	n, page, chainErr, err := s.readSecurityAudit(ctx, 10)
	if err != nil || chainErr != nil || n != 2 || len(page) != 2 || page[0].Detail != "[REDACTED]" || page[1].Subject != "[REDACTED]" || page[1].EventType != "security.event" || page[1].Actor != "system" || page[1].Outcome != "recorded" || strings.Contains(logs.String(), "hidden-marker") || strings.Contains(logs.String(), "persistence failed") {
		t.Fatal("committed entry or retry lost, duplicated, or incorrectly sanitized")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	failed(ctx, "setup")
}

func TestJ2AuditRestart(t *testing.T) {
	// Exit without closing SQLite after a committed append and an unfinished transaction.
	child := os.Getenv("FASED_J2_CHILD") == "1"
	path := "audit.sqlite"
	if !child {
		dir := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run=^TestJ2AuditRestart$")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "FASED_J2_CHILD=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, output)
		}
		path = filepath.Join(dir, path)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Store{db: db, now: time.Now}
	ctx := t.Context()
	if child {
		s.RecordSecurityAudit(ctx, "start", "owner", "", "ok", "committed")
		if _, err := db.ExecContext(ctx, "BEGIN; UPDATE security_audit_log SET detail='uncommitted'"); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() { s.RecordSecurityAudit(ctx, "append", "owner", "", "ok", strconv.Itoa(i)) })
	}
	wg.Wait()
	n, page, chainErr, err := s.readSecurityAudit(ctx, 50)
	if err != nil || chainErr != nil || n != 33 || len(page) != 33 || page[32].Detail != "committed" {
		t.Fatalf("recovery: %d %v %v", n, chainErr, err)
	}
	seen := map[string]bool{}
	for _, e := range page {
		if seen[e.Detail] {
			t.Fatal("duplicate append")
		}
		seen[e.Detail] = true
	}
}

func TestAuditQueuedCancellation(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "audit.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	// Hold the only connection so the first append waits inside audit admission.
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var pending sync.WaitGroup
	appendOne := func(ctx context.Context) { s.RecordSecurityAudit(ctx, "append", "owner", "", "ok", "") }
	pending.Go(func() { appendOne(t.Context()) })
	until := time.Now().Add(3 * time.Second)
	for db.Stats().WaitCount == 0 {
		if time.Now().After(until) {
			t.Fatal("first append did not reach database")
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	read := make(chan error, 1)
	wrote := make(chan struct{})
	pending.Go(func() { _, _, _, err := s.readSecurityAudit(ctx, 25); read <- err })
	pending.Go(func() { appendOne(ctx); close(wrote) })
	select {
	case err := <-read:
		if err != context.DeadlineExceeded {
			t.Errorf("queued read: %v", err)
		}
	case <-time.After(time.Second):
		t.Error("queued read ignored deadline")
	}
	select {
	case <-wrote:
	case <-time.After(time.Second):
		t.Error("queued append ignored deadline")
	}
	conn.Close()
	pending.Wait()
	n, _, chainErr, err := s.readSecurityAudit(t.Context(), 25)
	if err != nil || chainErr != nil || n != 1 {
		t.Fatalf("after cancellation: %d, %v, %v", n, chainErr, err)
	}
}
