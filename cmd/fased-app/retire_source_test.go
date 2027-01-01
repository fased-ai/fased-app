package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestRetirePaperSource(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "source")
	st, err := core.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := tasks.NewStore(dir, func() time.Time { return time.Now().Add(-time.Hour) })
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.CreateTask(ctx, tasks.Task{Name: "Offline timer", GoalDomain: tasks.GoalMonitoring, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 60}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, Status: tasks.StatusActive})
	if err != nil || job.Attachments.GrantID == "" || job.NextRunAt <= 0 || job.NextRunAt >= time.Now().Unix() {
		t.Fatal("expected overdue grant", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	command := func(args ...string) error { out.Reset(); return run(args, nil, &out, io.Discard) }
	retire := func() error { return command("backup", "retire-source", "--data-dir", dir) }
	if command("backup", "retire-source") == nil || command("backup", "retire-source", "--data-dir", "relative") == nil {
		t.Fatal("implicit source")
	}
	lock, err := core.LockInstance(filepath.Join(dir, "instance.lock"))
	if err != nil {
		t.Fatal(err)
	}
	busy := retire()
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if busy == nil {
		t.Fatal("retired running source")
	}
	read := func(rel string) []byte {
		b, e := os.ReadFile(filepath.Join(dir, rel))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	before, taskBefore := read("core.sqlite"), read("tasks/tasks.sqlite")
	for range 2 {
		if err = retire(); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("expected retirement refusal, got %v", err)
		}
	}
	for range 2 {
		_, err = core.PrepareInstalled(ctx, dir, "127.0.0.1:0", "", nil)
		refused(err)
		_, err = core.Start(ctx, dir, "127.0.0.1:0", "", nil)
		refused(err)
		_, err = core.OpenStore(dir)
		refused(err)
	}
	if !bytes.Equal(before, read("core.sqlite")) || !bytes.Equal(taskBefore, read("tasks/tasks.sqlite")) {
		t.Fatal("source rewritten")
	}
	t.Setenv("FASED_BACKUP_PASSPHRASE", "disposable-paper-retirement-only")
	archive := filepath.Join(t.TempDir(), "paper.fasedbackup")
	if err = command("backup", "--full", "--include-custody=false", "--data-dir", dir, "--out", archive, "--json"); err != nil {
		t.Fatal(err)
	}
	var receipt struct{ SHA256 string }
	if err = json.Unmarshal(out.Bytes(), &receipt); err != nil || len(receipt.SHA256) != 64 {
		t.Fatal("missing digest", err)
	}
	restore := func(target string, flags ...string) error {
		args := []string{"restore", "--from", archive, "--expect-sha256", receipt.SHA256, "--data-dir", target, "--json"}
		return command(append(args, flags...)...)
	}
	refused(restore(dir, "--force"))
	dst := filepath.Join(t.TempDir(), "target")
	if err = restore(dst); err != nil {
		t.Fatal(err)
	}
	st, err = core.OpenStore(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, root := range []string{dir, dst} {
		store, e := tasks.NewStore(root, time.Now)
		if e != nil {
			t.Fatal(e)
		}
		got, e := store.GetTask(ctx, job.ID)
		store.Close()
		if e != nil || got.RunCount != 0 {
			t.Fatal("missing or replayed timer", e)
		}
		if root == dir {
			if got.Status != tasks.StatusActive || got.Attachments.GrantID != job.Attachments.GrantID || got.NextRunAt != job.NextRunAt || got.PolicyHash != job.PolicyHash {
				t.Fatal("lost source evidence")
			}
		} else if got.Status != tasks.StatusPaused || got.Attachments.GrantID != "" || got.NextRunAt != 0 {
			t.Fatal("restored authority")
		}
	}
	_, err = core.OpenStore(dir)
	refused(err)
}

func TestRetirementMarkerFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if core.RetireSource(dir) == nil {
		t.Fatal("retirement created a profile")
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("missing directory changed")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if core.RetireSource(dir) == nil {
		t.Fatal("empty directory accepted")
	}
	st, err := core.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "executor.retired")
	if err = os.WriteFile(path, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if core.RetireSource(dir) == nil {
		t.Fatal("malformed marker acknowledged")
	}
	if _, err = core.OpenStore(dir); err == nil || !strings.Contains(err.Error(), "retired") {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "incomplete" {
		t.Fatal("marker overwritten", err)
	}
}
