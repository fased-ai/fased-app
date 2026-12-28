package core

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tailnet"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestRestoredAuthorityIsInactive(t *testing.T) {
	ctx := t.Context()
	src, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if _, err = src.NewSession(ctx); err != nil {
		t.Fatal(err)
	}
	schedule, err := tasks.NewStore(src.dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer schedule.Close()
	db := sqliteutil.LookupRegisteredDB(filepath.Join(src.dir, "tasks", "tasks.sqlite"))
	var syncMode int
	if err = db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil || syncMode != 2 {
		t.Errorf("Task durability %d: %v", syncMode, err)
	}
	job, err := schedule.CreateTask(ctx, tasks.Task{Name: "Local timer", GoalDomain: tasks.GoalMonitoring, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 3600}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, Status: tasks.StatusActive})
	if err != nil || job.Attachments.GrantID == "" {
		t.Fatal("source timer", err)
	}
	var buf bytes.Buffer
	const pass = "Synthetic-restore-test-only"
	if _, _, err = src.CreateFullEncryptedBackupStream(ctx, &buf, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
		t.Fatal(err)
	}
	dst, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if _, err = dst.ApplyEncryptedBackupRestore(ctx, &buf, pass, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, e := dst.Tokens.ListMCPTokens(ctx); e != nil || dst.AI.Db != dst.db {
		t.Error("stale Core database after restore", e)
	}
	var n int
	if err = dst.db.QueryRow("SELECT count(*) FROM sessions").Scan(&n); err != nil || n != 0 {
		t.Errorf("restored %d source sessions: %v", n, err)
	}
	restored, err := tasks.NewStore(dst.dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	task, err := restored.GetTask(ctx, job.ID)
	if err != nil || task.Status != tasks.StatusPaused || task.NextRunAt != 0 || task.Attachments.GrantID != "" || task.PolicyHash != tasks.ComputeTaskPolicyHash(task) {
		t.Errorf("restored timer status %s, authorized %t, coherent policy %t: %v", task.Status, task.Attachments.GrantID != "", task.PolicyHash == tasks.ComputeTaskPolicyHash(task), err)
	}
	if current, err := schedule.GetTask(ctx, job.ID); err != nil || current.Status != tasks.StatusActive || current.Attachments.GrantID != job.Attachments.GrantID {
		t.Error("backup changed source timer", err)
	}
}
func TestRestoreBusyReaderLeavesOriginal(t *testing.T) {
	s, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := s.instanceID
	r, err := s.readDB.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Rollback()
	var id string
	if err = r.QueryRow("select instance_id from instance").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("PRAGMA busy_timeout=30; UPDATE instance SET revision=revision+1"); err != nil {
		t.Fatal(err)
	}
	src, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	const pass = "Synthetic-restore-busy-check"
	var buf bytes.Buffer
	if _, _, err = src.CreateFullEncryptedBackupStream(t.Context(), &buf, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err = s.ApplyEncryptedBackupRestore(ctx, bytes.NewReader(buf.Bytes()), pass, "owner"); err == nil || s.instanceID != old {
		t.Fatal("replacement while WAL pinned", err)
	}
	if err = r.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ApplyEncryptedBackupRestore(t.Context(), &buf, pass, "owner"); err != nil || s.instanceID != src.instanceID {
		t.Fatal("retry after reader drained", err)
	}
}

func TestInterruptedRestoreRequiresRecovery(t *testing.T) {
	dir := fixtureDir(t)
	dst := filepath.Join(dir, "core.sqlite")
	if os.Getenv("FASED_TEST_INTERRUPT") != "" {
		t.Fatal("child process only")
	}
	src := filepath.Join(dir, "verified")
	s, e := OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	id := s.instanceID
	s.Close()
	if e = SnapshotSQLite(t.Context(), dst, src); e != nil {
		t.Fatal(e)
	}
	c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInterruptRestoreChild$")
	c.Env = append(os.Environ(), "FASED_TEST_INTERRUPT="+dir)
	var status *exec.ExitError
	if e = c.Run(); !errors.As(e, &status) || status.ExitCode() != 42 {
		t.Fatal("child did not interrupt", e)
	}
	if opened, e := OpenStore(dir); e == nil {
		opened.Close()
		t.Errorf("started after interrupted file replacement")
	}
	var retry backup.Restore
	retry.Add(src, dst, -1, -1, true)
	if e = retry.Apply(t.Context(), nil); e != nil {
		t.Fatal(e)
	}
	s, e = OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if s.instanceID != id {
		t.Error("wrong instance after verified retry")
	}
}
func TestInterruptRestoreChild(t *testing.T) {
	dir := os.Getenv("FASED_TEST_INTERRUPT")
	if dir == "" {
		return
	}
	var plan backup.Restore
	plan.Add(filepath.Join(dir, "verified"), filepath.Join(dir, "core.sqlite"), -1, -1, true)
	if err := plan.Apply(t.Context(), func() error { os.Exit(42); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRemoteRequiresNewDeviceBinding(t *testing.T) {
	ctx := t.Context()
	s, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	device := tailnet.Identity{UserID: 29, NodeID: "source", Login: "fixture@example.test"}
	code, err := s.IssueRemoteClaim(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.remoteSession(ctx, device, code.Code, ""); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	const pass = "Separate-test-archive-only"
	if _, _, err = s.CreateFullEncryptedBackupStream(ctx, &buf, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
		t.Fatal(err)
	}
	dst, err := OpenStore(fixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if _, err = dst.ApplyEncryptedBackupRestore(ctx, &buf, pass, "owner"); err != nil {
		t.Fatal(err)
	}
	owner, err := readRemoteOwner(ctx, dst.db)
	if err != nil || owner.UserID != device.UserID || owner.Allows(device) || owner.InviteHash != "" {
		t.Fatal("unexpected remote enrollment", err)
	}
	if _, err = dst.remoteSession(ctx, device, "", ""); err == nil {
		t.Fatal("previous device still authorized")
	}
	newDevice := device
	newDevice.NodeID = "destination"
	other := device
	other.UserID++
	if _, err = dst.restoreDeviceCode(ctx, other); err == nil {
		t.Fatal("different owner")
	}
	next, err := dst.restoreDeviceCode(ctx, newDevice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dst.remoteSession(ctx, device, next, ""); err == nil {
		t.Fatal("wrong device")
	}
	if _, err = dst.remoteSession(ctx, newDevice, next, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = dst.restoreDeviceCode(ctx, device); err == nil {
		t.Fatal("setup continued after recovery")
	}
}

func TestRecoveryNeedsExistingCore(t *testing.T) {
	dir := fixtureDir(t)
	if err := RecoverPassword(t.Context(), dir, "synthetic-password"); err == nil {
		t.Fatal("recovered empty directory")
	}
	if _, err := os.Stat(filepath.Join(dir, "core.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recovery created a new profile")
	}
}

func TestRestoreDisarmsOptionalModules(t *testing.T) {
	dir := fixtureDir(t)
	for _, tc := range []struct{ name, seed, check string }{
		{"agents.sqlite", `CREATE TABLE approvals(status TEXT); INSERT INTO approvals VALUES('pending'), ('approved'); CREATE TABLE tool_calls(status TEXT); INSERT INTO tool_calls VALUES('awaiting_approval'),('completed');`,
			`SELECT (SELECT count(*) FROM approvals WHERE status='expired')=1 AND (SELECT count(*) FROM approvals WHERE status='approved')=1 AND (SELECT count(*) FROM tool_calls WHERE status='rejected')=1 AND (SELECT count(*) FROM tool_calls WHERE status='completed')=1`},
		{"automation/automation.sqlite", `CREATE TABLE triggers(enabled INTEGER); INSERT INTO triggers VALUES(1); CREATE TABLE control_state(paused INTEGER); INSERT INTO control_state VALUES(0)`, `SELECT NOT enabled AND paused FROM triggers,control_state`},
		{"trade/trade.sqlite", `CREATE TABLE trade_bots(status TEXT,payload_json TEXT); INSERT INTO trade_bots VALUES('running','{"status":"running","deploymentId":"prior"}'); CREATE TABLE trade_kill(id INTEGER PRIMARY KEY,active INTEGER,reason TEXT,updated_at INTEGER)`, `SELECT active AND status='paused' AND json_extract(payload_json,'$.status')='paused' AND json_extract(payload_json,'$.deploymentId') IS NULL FROM trade_bots,trade_kill`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", sqliteutil.FileURI(path, "mode=rwc"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(tc.seed); err != nil {
				t.Fatal(err)
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			if err = PrepareRestoredState(t.Context(), new(backup.Restore), dir, fixtureDir(t), []string{tc.name}); err != nil {
				t.Fatal(err)
			}
			db, err = sql.Open("sqlite", sqliteutil.FileURI(path, "mode=ro"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var ok bool
			if err = db.QueryRow(tc.check).Scan(&ok); err != nil || !ok {
				t.Fatal("unexpected restored authority", err)
			}
		})
	}
}

func TestCompletion2RestoreRequiresExistingDatabase(t *testing.T) {
	dir := fixtureDir(t)
	s := &Store{dir: dir}
	if err := s.reopenRestoreDB(t.Context()); err == nil {
		t.Fatal("accepted a missing replacement")
	}
	if _, err := os.Stat(filepath.Join(dir, "core.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore created a blank replacement: %v", err)
	}
}

func TestCompletion2RestoredSchemaMatchesStartup(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	id := s.instanceID
	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER update_pause_instance; DROP TABLE update_pause; PRAGMA user_version=35;"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, restored, err := openCoreDB(ctx, filepath.Join(s.dir, "core.sqlite"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var phase string
	if err := db.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); err != nil || phase != "idle" || restored != id {
		t.Fatalf("restored identity or migration failed: %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE update_pause SET phase='paused'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE instance SET revision=revision+1"); err == nil {
		t.Fatal("restore did not install the metadata pause guard")
	}
}

func TestRestoreCannotInheritDestinationSchedule(t *testing.T) {
	ctx := t.Context()
	src, dst := fixtureStore(t), fixtureStore(t)
	old := dst.instanceID
	const pass = "synthetic-archive-passphrase"
	var archive bytes.Buffer
	if _, _, err := src.CreateFullEncryptedBackupStream(ctx, &archive, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
		t.Fatal(err)
	}
	s, err := tasks.NewStore(dst.dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.CreateTask(ctx, tasks.Task{Name: "Destination only", GoalDomain: tasks.GoalMonitoring, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 3600}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, Status: tasks.StatusActive})
	if err != nil || job.Attachments.GrantID == "" {
		t.Fatal("missing destination grant", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = dst.ApplyEncryptedBackupRestore(ctx, &archive, pass, "owner")
	if !errors.Is(err, backup.ErrRestoreConflict) || dst.instanceID != old {
		t.Fatal("replaced owner while keeping destination schedule", err)
	}
	s, err = tasks.NewStore(dst.dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if kept, err := s.GetTask(ctx, job.ID); err != nil || kept.Attachments.GrantID != job.Attachments.GrantID || kept.Status != tasks.StatusActive {
		t.Fatal("failed restore changed destination", err)
	}
}
