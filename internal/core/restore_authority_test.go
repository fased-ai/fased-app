package core

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tailnet"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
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
	reports := InspectStateSQLiteHealth(t.Context(), dir)
	if len(reports) != 1 || reports[0].Healthy || reports[0].QuickCheck != "interrupted-restore" || len(InspectStorage(dir, reports).Warnings) == 0 {
		t.Error("doctor accepted interrupted replacement", reports)
	}
	if _, err := StageStateFilesForBackup(t.Context(), dir, t.TempDir(), false, true, ""); err == nil || !strings.Contains(err.Error(), "interrupted restore") {
		t.Error("backup accepted interrupted replacement", err)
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
	if reports := InspectStateSQLiteHealth(t.Context(), dir); len(reports) == 0 || !reports[0].Healthy {
		t.Fatal("doctor refused verified recovery", reports)
	}
	if _, err := StageStateFilesForBackup(t.Context(), dir, t.TempDir(), false, true, ""); err != nil {
		t.Fatal("backup refused verified recovery", err)
	}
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
		{"automation/automation.sqlite", `CREATE TABLE triggers(enabled INTEGER); INSERT INTO triggers VALUES(1); CREATE TABLE control_state(id INTEGER PRIMARY KEY, paused INTEGER); INSERT INTO control_state VALUES(1,0)`, `SELECT NOT enabled AND paused FROM triggers,control_state`},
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

func TestQuotaBackupSnapshot(t *testing.T) {
	ctx := t.Context()
	const pass = "synthetic-meter-backup"
	src := fixtureStore(t)
	// Ensure the scheduled flush cannot happen to win the race.
	src.Quotas = providers.NewQuotaBook(src.dir, time.Hour)
	if _, err := src.Quotas.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "openai", Category: "ai_provider", MaxDailyUSD: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Quotas.RecordServiceUsage(ctx, "openai", 1, 42); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if _, _, err := src.CreateFullEncryptedBackupStream(ctx, &archive, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
		t.Fatal(err)
	}
	dst := fixtureStore(t)
	if _, err := dst.ApplyEncryptedBackupRestore(ctx, &archive, pass, "owner"); err != nil {
		t.Fatal(err)
	}
	if d, err := dst.Quotas.CheckServiceQuota(ctx, "openai"); err != nil || d.Allowed {
		t.Errorf("reopened exhausted daily cap: %+v %v", d, err)
	}
	if _, err := src.Quotas.RecordServiceUsage(ctx, "openai", 0.5, 1); err != nil {
		t.Fatal(err)
	}
	block := filepath.Join(src.dir, "service-quotas.json.tmp")
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	archive.Reset()
	if _, _, err := src.CreateFullEncryptedBackupStream(ctx, &archive, FullBackupOptions{Passphrase: pass}, "owner"); err == nil || archive.Len() != 0 {
		t.Error("encrypted backup ignored unflushed usage")
	}
	archive.Reset()
	if _, err := src.CreateZeroSecretsBackupStream(ctx, &archive, false); err == nil || archive.Len() != 0 {
		t.Error("plain backup ignored unflushed usage")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	archive.Reset()
	if _, err := src.CreateZeroSecretsBackupStream(ctx, &archive, false); err != nil {
		t.Fatal(err)
	}
	reopened := providers.NewQuotaBook(src.dir, time.Hour)
	defer reopened.Close()
	rules, err := reopened.ListServiceQuotas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.ServiceID == "openai" && r.SpentTodayUSD == 1.5 && r.CreditsToday == 43 {
			return
		}
	}
	t.Fatal("successful retry lost usage")
}

func TestInvalidQuotaRestoreRefused(t *testing.T) {
	stage, dst := t.TempDir(), t.TempDir()
	const name = "service-quotas.json"
	if err := os.WriteFile(filepath.Join(stage, name), []byte(`[{"serviceId":"openai","paused":false},{"serviceId":"openai","paused":true}]`), 0600); err != nil {
		t.Fatal(err)
	}
	files := backup.Inventory{}
	if err := files.Record(stage, name); err != nil {
		t.Fatal(err)
	}
	v := &backup.VerifiedArchive{Manifest: backup.ManifestV2{Files: files}, Keybag: &backup.PortableKeybag{}}
	if _, _, err := ValidateBackupFiles(t.Context(), stage, v, nil); !errors.Is(err, backup.ErrArchiveCorrupt) {
		t.Errorf("ambiguous quota verified: %v", err)
	}
	if err := PrepareRestoredState(t.Context(), new(backup.Restore), stage, dst, []string{name}); err == nil {
		t.Error("ambiguous plain restore accepted")
	}
}

// The archive remains valid for a clean profile. In-place replacement must
// preserve evidence created after the snapshot or stop before any file swap.
func TestRestoreAfterFinancialActivity(t *testing.T) {
	for _, kind := range []string{"trade", "task", "provider", "webhook", "allowance"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			s := fixtureStore(t)
			const pass = "synthetic-restore-after-snapshot"
			var archive bytes.Buffer
			var job tasks.Task
			switch kind {
			case "trade":
				svc, err := trade.NewService(trade.Config{DataDir: s.dir, FixtureMode: true})
				if err != nil {
					t.Fatal(err)
				}
				if err = svc.Close(); err != nil {
					t.Fatal(err)
				}
			case "task", "webhook", "allowance":
				st, err := tasks.NewStore(s.dir, time.Now)
				if err != nil {
					t.Fatal(err)
				}
				job, err = st.CreateTask(ctx, tasks.Task{Name: "Monitor", GoalDomain: tasks.GoalMonitoring, ScheduleKind: tasks.ScheduleOnce, ExecMode: tasks.ExecStandalone})
				if err != nil {
					t.Fatal(err)
				}
				if err = st.Close(); err != nil {
					t.Fatal(err)
				}
			case "provider":
				if _, err := s.Quotas.UpsertServiceQuota(ctx, ServiceQuotaRule{ServiceID: "openai", Category: "ai_provider", MaxDailyUSD: 1}); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := s.CreateFullEncryptedBackupStream(ctx, &archive, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "trade":
				db, err := sqliteutil.Open(filepath.Join(s.dir, "trade", "trade.sqlite"), sqliteutil.OpenOptions{})
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.ExecContext(ctx, "INSERT INTO trade_reservations(id,account,network,symbol,story,cluster,amount,kind,created_at) VALUES('unsettled','fixture','testnet','BTC','','',1,'submit',123)")
				if err = errors.Join(err, db.Close()); err != nil {
					t.Fatal(err)
				}
			case "task", "webhook", "allowance":
				st, err := tasks.NewStore(s.dir, time.Now)
				if err != nil {
					t.Fatal(err)
				}
				if kind == "webhook" {
					var first bool
					first, err = st.ClaimTaskSignal(ctx, job.ID, "@source:webhook:tradingview:fixture", 1, "event")
					if !first {
						t.Error("missing first claim", err)
					}
				} else if kind == "allowance" {
					_, err = st.RecordRun(ctx, tasks.TaskRun{ID: "finished", TaskID: job.ID, Status: "completed", TriggerSource: "manual", ExecMode: tasks.ExecStandalone}, 0)
				} else {
					_, err = st.RecordRun(ctx, tasks.TaskRun{ID: "lost", TaskID: job.ID, Status: "uncertain", ActionTaken: "run_admitted", CostMicroUSD: 80}, 0)
				}
				if err = errors.Join(err, st.Close()); err != nil {
					t.Fatal(err)
				}
			case "provider":
				if _, err := s.Quotas.RecordServiceUsage(ctx, "openai", 1, 42); err != nil {
					t.Fatal(err)
				}
			}
			key, err := s.NewSession(ctx)
			if err != nil || key == "" {
				t.Fatal("session", err)
			}
			if _, err = s.ApplyEncryptedBackupRestore(ctx, bytes.NewReader(archive.Bytes()), pass, "owner"); !errors.Is(err, backup.ErrRestoreConflict) {
				t.Errorf("stale replacement accepted or wrong error: %v", err)
			}
			var n int
			if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&n); err != nil || n == 0 {
				t.Error("destination changed on conflict", err)
			}
			switch kind {
			case "trade":
				if (*trade.Service)(nil).RestartReady(ctx, s.dir) {
					t.Error("lost reservation")
				}
			case "task", "webhook", "allowance":
				st, err := tasks.NewStore(s.dir, time.Now)
				if err != nil {
					t.Fatal(err)
				}

				if kind == "webhook" {
					if first, err := st.ClaimTaskSignal(ctx, job.ID, "@source:webhook:tradingview:fixture", 1, "event"); first || err != nil {
						t.Error("replay after stale restore", err)
					}
				} else if kind == "allowance" {
					if got, err := st.GetTask(ctx, job.ID); err != nil || got.RunCount != 1 {
						t.Error("lost consumed allowance", got.RunCount, err)
					}
				} else if cost, err := st.CumulativeCostMicroUSD(ctx, job.ID); err != nil || cost != 80 {
					t.Error("lost admission", cost, err)
				}
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
			case "provider":
				if d, err := s.Quotas.CheckServiceQuota(ctx, "openai"); err != nil || d.Allowed {
					t.Error("reopened daily allowance", err)
				}
			}
			// The original archive remains usable on a clean destination.
			fresh := fixtureStore(t)
			if _, err = fresh.ApplyEncryptedBackupRestore(ctx, bytes.NewReader(archive.Bytes()), pass, "owner"); err != nil {
				t.Fatal("fresh restore", err)
			}
			archive.Reset()
			if _, _, err = s.CreateFullEncryptedBackupStream(ctx, &archive, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
				t.Fatal(err)
			}
			if _, err = s.ApplyEncryptedBackupRestore(ctx, bytes.NewReader(archive.Bytes()), pass, "owner"); err != nil {
				t.Fatal("matching restore", err)
			}
		})
	}
}

func TestRestorePredictionEvidence(t *testing.T) {
	const name = "predictions/polymarket.sqlite"
	for _, tc := range []struct{ label, change string }{
		{"same", ""},
		{"hold", "UPDATE polygon_holds SET settled=1"},
		{"fill", "DELETE FROM polygon_fills"},
		{"order", "UPDATE polymarket_orders SET status='cancelled'"},
		{"redemption", "UPDATE polymarket_redemptions SET balance_after='2'"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			stage, dir := t.TempDir(), t.TempDir()
			ctx := t.Context()
			for _, root := range []string{stage, dir} {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				db, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.ExecContext(ctx, `CREATE TABLE polygon_holds(id TEXT PRIMARY KEY,settled INTEGER); INSERT INTO polygon_holds VALUES('o',0);
 CREATE TABLE polygon_fills(tx TEXT,idx INTEGER,fee INTEGER,PRIMARY KEY(tx,idx)); INSERT INTO polygon_fills VALUES('t',1,2);
 CREATE TABLE polymarket_orders(id TEXT PRIMARY KEY,execution_mode TEXT,status TEXT); INSERT INTO polymarket_orders VALUES('o','live','cancel_pending');
 CREATE TABLE polymarket_redemptions(address TEXT,network TEXT,condition TEXT,entry INTEGER,balance_after TEXT,PRIMARY KEY(address,network,condition,entry)); INSERT INTO polymarket_redemptions VALUES('a','n','c',10,NULL);`)
				if err == nil && root == stage && tc.change != "" {
					_, err = db.ExecContext(ctx, tc.change)
				}
				if err = errors.Join(err, db.Close()); err != nil {
					t.Fatal(err)
				}
			}
			var plan backup.Restore
			plan.Add(filepath.Join(stage, name), filepath.Join(dir, name), -1, -1, true)
			if err := PrepareRestoredState(ctx, &plan, stage, dir, []string{name}); err != nil {
				t.Fatal(err)
			}
			accepted := false
			err := plan.Apply(ctx, func() error { accepted = true; return nil })
			if tc.change == "" {
				if err != nil || !accepted {
					t.Fatal("identical evidence blocked", err)
				}
			} else if !errors.Is(err, backup.ErrRestoreConflict) || accepted {
				t.Fatal("conflicting evidence installed", err)
			}
		})
	}
}

func TestRestoreDisarmWriteFault(t *testing.T) {
	for _, tc := range []struct{ name, file, seed, action string }{
		{"device", "core.sqlite", `PRAGMA user_version=38; CREATE TABLE instance(claim_hash,claim_expires); CREATE TABLE remote_owner(id INTEGER PRIMARY KEY, document TEXT); INSERT INTO remote_owner VALUES(1,'{"userId":29,"devices":[{"userId":29,"nodeId":"old","login":"fixture"}]}')`, "UPDATE ON remote_owner"},
		{"session", "core.sqlite", "CREATE TABLE instance(claim_hash,claim_expires); CREATE TABLE sessions(id); INSERT INTO sessions VALUES(1)", "DELETE ON sessions"},
		{"claim", "core.sqlite", "CREATE TABLE instance(claim_hash,claim_expires); INSERT INTO instance VALUES('fixture',1)", "UPDATE ON instance"},
		{"approval", "agents.sqlite", "CREATE TABLE approvals(status); INSERT INTO approvals VALUES('pending')", "UPDATE ON approvals"},
		{"tool", "agents.sqlite", "CREATE TABLE tool_calls(status); INSERT INTO tool_calls VALUES('awaiting_approval')", "UPDATE ON tool_calls"},
		{"bot", "trade/trade.sqlite", "CREATE TABLE trade_kill(id INTEGER PRIMARY KEY,active,reason,updated_at); CREATE TABLE trade_bots(status,payload_json); INSERT INTO trade_bots VALUES('running','{}')", "UPDATE ON trade_bots"},
		{"kill", "trade/trade.sqlite", "CREATE TABLE trade_kill(id INTEGER PRIMARY KEY,active,reason,updated_at)", "INSERT ON trade_kill"},
		{"paused", "automation/automation.sqlite", "CREATE TABLE control_state(id INTEGER PRIMARY KEY,paused); INSERT INTO control_state VALUES(1,0)", "UPDATE ON control_state"},
		{"trigger", "automation/automation.sqlite", "CREATE TABLE control_state(id INTEGER PRIMARY KEY,paused); INSERT INTO control_state VALUES(1,1); CREATE TABLE triggers(enabled); INSERT INTO triggers VALUES(1)", "UPDATE ON triggers"},
		{"task", "tasks/tasks.sqlite", "", "UPDATE ON tasks"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			stage := t.TempDir()
			if tc.name == "task" {
				st, err := tasks.NewStore(stage, time.Now)
				if err != nil {
					t.Fatal(err)
				}
				_, err = st.CreateTask(ctx, tasks.Task{Name: "timer", GoalDomain: tasks.GoalMonitoring, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 3600}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, Status: tasks.StatusActive})
				if err = errors.Join(err, st.Close()); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(stage, tc.file)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(tc.seed + "; CREATE TRIGGER skipped BEFORE " + tc.action + " BEGIN SELECT RAISE(IGNORE); END")
			if err = errors.Join(err, db.Close()); err != nil {
				t.Fatal(err)
			}
			if err = PrepareRestoredState(ctx, new(backup.Restore), stage, t.TempDir(), []string{tc.file}); !errors.Is(err, errRestoreAuthority) {
				t.Fatalf("expected authority rejection, got %v", err)
			}
		})
	}
}

func TestRestoreMissingControl(t *testing.T) {
	for _, tc := range []struct{ label, file, seed string }{
		{"active plan without halt", "trade/trade.sqlite", "CREATE TABLE trade_plans(status); INSERT INTO trade_plans VALUES('active')"},
		{"missing automation pause", "automation/automation.sqlite", "CREATE TABLE triggers(enabled); INSERT INTO triggers VALUES(1)"},
		{"session spelling", "core.sqlite", "CREATE TABLE instance(claim_hash,claim_expires); CREATE TABLE Sessions(id); INSERT INTO Sessions VALUES(1)"},
		{"mixed case task table", "tasks/tasks.sqlite", "CREATE TABLE Tasks(status,attachments_json); INSERT INTO Tasks VALUES('active','{}')"},
		{"wrong pause owner", "automation/automation.sqlite", "CREATE TABLE control_state(id INTEGER PRIMARY KEY,paused); INSERT INTO control_state VALUES(2,1)"},
		{"extra halt", "trade/trade.sqlite", "CREATE TABLE trade_kill(id INTEGER PRIMARY KEY,active,reason,updated_at); INSERT INTO trade_kill VALUES(1,1,'',0),(2,0,'',0)"},
		{"decoy halt", "trade/trade.sqlite", "CREATE VIEW trade_kill AS SELECT 1 AS active,1 AS id"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			stage := t.TempDir()
			path := filepath.Join(stage, tc.file)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(tc.seed)
			if err = errors.Join(err, db.Close()); err != nil {
				t.Fatal(err)
			}
			if err = PrepareRestoredState(t.Context(), new(backup.Restore), stage, t.TempDir(), []string{tc.file}); !errors.Is(err, errRestoreAuthority) {
				t.Fatalf("expected rejection before replacement, got %v", err)
			}
		})
	}
}

func TestRestoreJournalCorrection(t *testing.T) {
	const name = "desk/desk.sqlite"
	for _, change := range []string{"cycle", "revision", "omitted", "equal", "resaved", "changed_note"} {
		t.Run(change, func(t *testing.T) {
			stage, dir := t.TempDir(), t.TempDir()
			for _, root := range []string{stage, dir} {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				db, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.Exec(`CREATE TABLE desk_journal(id TEXT PRIMARY KEY,cycle_id TEXT,seat TEXT,ticket_id TEXT,updated_at INTEGER,notes TEXT); INSERT INTO desk_journal VALUES('j','verified','polymarket','',1,'note');
 CREATE TABLE desk_journal_revisions(revision INTEGER PRIMARY KEY,journal_id TEXT); INSERT INTO desk_journal_revisions VALUES(1,'j')`)
				if err == nil && root == stage {
					switch change {
					case "resaved":
						_, err = db.Exec("UPDATE desk_journal SET updated_at=2")
					case "changed_note":
						_, err = db.Exec("UPDATE desk_journal SET notes='old'")
					case "cycle":
						_, err = db.Exec("UPDATE desk_journal SET cycle_id='gross'")
					case "revision":
						_, err = db.Exec("DELETE FROM desk_journal_revisions")
					}
				}
				if err = errors.Join(err, db.Close()); err != nil {
					t.Fatal(err)
				}
			}
			var plan backup.Restore
			var names []string
			if change != "omitted" {
				names = []string{name}
				plan.Add(filepath.Join(stage, name), filepath.Join(dir, name), -1, -1, true)
			}
			if err := PrepareRestoredState(t.Context(), &plan, stage, dir, names); err != nil {
				t.Fatal(err)
			}
			applied := false
			err := plan.Apply(t.Context(), func() error { applied = true; return nil })
			if change == "equal" || change == "resaved" {
				if err != nil || !applied {
					t.Fatal("intact journal refused", err)
				}
			} else if !errors.Is(err, backup.ErrRestoreConflict) || applied {
				t.Fatal("stale journal reached replacement", err)
			}
		})
	}
}

func TestRestoreDestinationOnlyAccounts(t *testing.T) {
	ctx := t.Context()
	const pass = "fixture recovery credentials"
	src := fixtureStore(t)
	var archive bytes.Buffer
	if _, _, err := src.CreateFullEncryptedBackupStream(ctx, &archive, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"venue-accounts.json.pending", "predictions/wallet-config.json", "ai-roles.json", "wallet-clusters.json.tmp", "service-quotas.json"} {
		t.Run(rel, func(t *testing.T) {
			dst := fixtureStore(t)
			id := dst.instanceID
			path := filepath.Join(dst.dir, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := dst.ApplyEncryptedBackupRestore(ctx, bytes.NewReader(archive.Bytes()), pass, "owner")
			if !errors.Is(err, backup.ErrRestoreConflict) || dst.instanceID != id {
				t.Errorf("expected refusal before replacement, changed=%v err=%v", dst.instanceID != id, err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "{}" {
				t.Fatal("destination evidence changed")
			}
		})
	}
}
func TestBackupPendingClusterRecovery(t *testing.T) {
	s := fixtureStore(t)
	if err := os.WriteFile(filepath.Join(s.dir, "wallet-clusters.json.tmp"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	_, _, err := s.CreateFullEncryptedBackupStream(t.Context(), &b, FullBackupOptions{Passphrase: "fixture recovery credentials"}, "owner")
	if !errors.Is(err, backup.ErrRestoreConflict) || b.Len() != 0 {
		t.Fatalf("pending recovery omitted, wrote %d bytes, err=%v", b.Len(), err)
	}
}

func TestRestoreExecutorIsolation(t *testing.T) {
	ctx := t.Context()
	src := fixtureStore(t)
	schedule, err := tasks.NewStore(src.dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer schedule.Close()
	job, err := schedule.CreateTask(ctx, tasks.Task{Name: "Source timer", GoalDomain: tasks.GoalMonitoring, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 60}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalManual, Status: tasks.StatusActive})
	if err != nil || job.Attachments.GrantID == "" {
		t.Fatal("source grant", err)
	}
	if _, err = src.automationService(); err != nil {
		t.Fatal(err)
	}
	if _, err = src.tradeService(); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	const pass = "synthetic-isolation-test"
	if _, _, err = src.CreateFullEncryptedBackupStream(ctx, &archive, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		dst := fixtureStore(t)
		review, err := dst.VerifyEncryptedBackupStream(ctx, bytes.NewReader(archive.Bytes()), pass)
		if err != nil {
			t.Fatal(err)
		}
		res, err := dst.ApplyEncryptedBackupRestore(ctx, bytes.NewReader(archive.Bytes()), pass, "owner")
		if err != nil {
			t.Fatal(err)
		}
		for _, warnings := range [][]string{review.Warnings, res.Warnings} {
			text := strings.Join(warnings, " ")
			if strings.Count(text, "Keep the old executor offline.") != 1 || strings.Contains(text, "signer is frozen") {
				t.Error("missing or inaccurate executor warning", warnings)
			}
		}
		if err = dst.Close(); err != nil {
			t.Fatal(err)
		}
		cold := reopenFixtureStore(t, dst.dir)
		automation, err := cold.automationService()
		if err != nil {
			t.Fatal(err)
		}
		if st, err := automation.GetState(ctx); err != nil || !st.Paused {
			t.Fatal("automation not paused", err)
		}
		tr, err := cold.tradeService()
		if err != nil || !tr.IsKillSwitchActive(ctx) {
			t.Fatal("trade not stopped", err)
		}
		eng, err := cold.tasksEngine()
		if err != nil {
			t.Fatal(err)
		}
		eng.Tick(ctx)
		restored, err := eng.GetTask(ctx, job.ID)
		if err != nil || restored.Status != tasks.StatusPaused || restored.RunCount != 0 || restored.Attachments.GrantID != "" || restored.NextRunAt != 0 {
			t.Fatal("restored timer regained authority", err)
		}
	}
	current, err := schedule.GetTask(ctx, job.ID)
	if err != nil || current.Status != tasks.StatusActive || current.Attachments.GrantID != job.Attachments.GrantID {
		t.Fatal("source grant changed", err)
	}
}
