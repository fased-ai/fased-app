package core

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tasks"
)

// Filled only by scripts/workflow-commit-overlay.mjs.
var receiptCommitSample func(string) (time.Time, time.Duration, bool)

// Opt in on disk-backed temporary storage. This covers the HTTP service
// workload only. Installed browser, signer and idle budgets remain separate.
func TestWorkflowMinuteBudget(t *testing.T) {
	if os.Getenv("FASED_WORKFLOW_BUDGET") != "1" {
		t.Skip("set FASED_WORKFLOW_BUDGET=1 for the minute budget test")
	}
	minutes := 4
	switch os.Getenv("FASED_WORKFLOW_MINUTES") {
	case "", "4":
	case "10":
		minutes = 10
	default:
		t.Fatal("FASED_WORKFLOW_MINUTES must be 4 or 10")
	}
	expected := 1 + minutes*60 // include the warm-up
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var fs unix.Statfs_t
	check(unix.Statfs(t.TempDir(), &fs))
	if fs.Type == unix.TMPFS_MAGIC {
		t.Fatal("use disk-backed TMPDIR for the durable receipt workload")
	}
	lock, err := os.CreateTemp(t.TempDir(), "sync")
	check(err)
	sqliteutil.ConfigureCoreSync(lock)
	check(lock.Close())
	s := fixtureStore(t)
	token := claimFixture(t, s)
	_, err = s.tradeService()
	check(err)
	_, err = s.automationService()
	check(err)
	eng, err := s.tasksEngine()
	check(err)
	taskDB := filepath.Join(s.dir, "tasks", "tasks.sqlite")
	checkWriter := func() {
		t.Helper()
		db := sqliteutil.LookupRegisteredDB(taskDB)
		if db == nil {
			t.Fatal("expected registered Tasks writer")
		}
		var mode string
		var syncLevel int
		check(db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode))
		check(db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&syncLevel))
		if mode != "wal" || syncLevel != 2 {
			t.Fatalf("expected WAL and FULL, got %s and %d", mode, syncLevel)
		}
	}
	checkWriter()
	task, err := eng.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", tasks.Task{Status: tasks.StatusDraft, ExecMode: tasks.ExecStandalone})
	check(err)
	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	h, err := NewHTTPHandler(s, origin, "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	check(err)
	srv.Config.Handler = h
	srv.Start()
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 3 * time.Second
	csrf := csrfToken(token)
	paths := []string{"tasks/" + task.ID + "/run", "tasks", "trade/accounts", "wallets", "trade/state"}
	ids := make(map[string]int, expected)
	var commit, before, after time.Duration
	request := func(i int) time.Duration {
		method, body := "GET", ""
		if i == 0 {
			method, body = "POST", "{}"
		}
		req, err := http.NewRequestWithContext(ctx, method, origin+"/api/v1/"+paths[i], strings.NewReader(body))
		if err != nil {
			t.Error(err)
			return 0
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Origin", origin)
		if i == 0 {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-CSRF-Token", csrf)
		}
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return 0
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		elapsed := time.Since(start)
		if err != nil || resp.StatusCode != 200 || !json.Valid(b) {
			t.Errorf("%s HTTP %d: %v", paths[i], resp.StatusCode, err)
			return 0
		}
		if i == 0 {
			var r struct{ Run tasks.TaskRun }
			if json.Unmarshal(b, &r) != nil || r.Run.TaskID != task.ID || r.Run.ID == "" || ids[r.Run.ID] != 0 || r.Run.Status != "completed" || r.Run.CostMicroUSD != 0 {
				t.Errorf("invalid workflow receipt %q", r.Run.Status)
				return 0
			}
			ids[r.Run.ID] = len(ids) + 1
			if receiptCommitSample != nil {
				var ok bool
				var began time.Time
				began, commit, ok = receiptCommitSample(r.Run.ID)
				before = began.Sub(start)
				after = elapsed - before - commit
				if !ok || commit <= 0 || before < 0 || after < 0 {
					t.Error("missing or invalid receipt commit time")
					return 0
				}
			}
		}
		return elapsed
	}
	request(0)
	if t.Failed() {
		return
	}
	start := time.Now()
	for minute := range minutes {
		var samples [8][60]time.Duration
		for j := range 60 {
			due := start.Add(time.Duration(60*minute+j) * time.Second)
			time.Sleep(time.Until(due))
			var wg sync.WaitGroup
			for i := range paths {
				wg.Go(func() {
					samples[i][j] = request(i)
					if i == 0 && time.Since(due) > time.Second || i != 0 && samples[i][j] > 500*time.Millisecond {
						t.Errorf("deadline missed for %s", paths[i])
					}
				})
			}
			wg.Wait()
			// Pair timestamps before sorting. Subtracting p95s mixes requests.
			samples[5][j], samples[6][j], samples[7][j] = commit, before, after
			if samples[0][j] == 0 {
				t.FailNow()
			}
		}
		for i, times := range samples {
			var route string
			if i < len(paths) {
				route = paths[i]
			} else if receiptCommitSample == nil {
				continue
			} else {
				route = [...]string{"sqlite.commit", "workflow.before_commit", "workflow.after_commit"}[i-len(paths)]
			}
			slices.Sort(times[:])
			// Nearest rank: ceil(60*0.95) is sample 57.
			p95 := times[56]
			firstLate, _ := slices.BinarySearch(times[:], 50*time.Millisecond)
			t.Logf("minute=%d route=%s n=60 p95=%s max=%s at_or_above_50ms=%d", minute+1, route, p95, times[59], len(times)-firstLate)
			if p95 >= 50*time.Millisecond {
				t.Errorf("minute %d %s p95 exceeded budget", minute+1, route)
			}
		}
	}
	checkWriter()
	srv.Close()
	check(s.Close())
	db, err := sql.Open("sqlite", sqliteutil.FileURI(taskDB, "mode=ro"))
	check(err)
	defer db.Close()
	var integrity string
	check(db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&integrity))
	var count, next int
	check(db.QueryRowContext(ctx, "SELECT run_count,next_run_at FROM tasks WHERE id=?", task.ID).Scan(&count, &next))
	if integrity != "ok" || count != expected || next != 0 {
		t.Errorf("integrity %s count %d next %d", integrity, count, next)
	}
	// Tasks retains the last 500 log rows. Verify all receipts and exactly
	// the retained suffix, including the transition through the first prune.
	const logLimit = 500
	var logs int
	check(db.QueryRowContext(ctx, "SELECT count(*) FROM task_logs WHERE task_id=?", task.ID).Scan(&logs))
	if logs != min(expected*2, logLimit) {
		t.Fatalf("unexpected retained log count %d", logs)
	}
	rows, err := db.QueryContext(ctx, `SELECT r.id, r.status, r.cost_microusd,
		count(*) FILTER (WHERE l.seq=1 AND l.stage=r.exec_mode),
		count(*) FILTER (WHERE l.seq=2 AND l.stage='result')
		FROM task_runs r LEFT JOIN task_logs l ON r.id=l.run_id AND r.task_id=l.task_id
		WHERE r.task_id=? GROUP BY r.id`, task.ID)
	check(err)
	defer rows.Close()
	n := len(ids)
	for rows.Next() {
		var id, status string
		var cost int64
		var starts, results int
		check(rows.Scan(&id, &status, &cost, &starts, &results))
		position := ids[id]
		want := 0
		if position > expected-logLimit/2 {
			want = 1
		}
		if position == 0 || status != "completed" || cost != 0 || starts != want || results != want {
			t.Fatal("cold receipt or log pair did not match response")
		}
		delete(ids, id)
	}
	check(rows.Err())
	if n != expected || len(ids) != 0 {
		t.Fatalf("received %d, missing %d after reopen", n, len(ids))
	}
	t.Logf("cold check %s count %d matched %d next %d logs %d", integrity, count, n, next, logs)
}
