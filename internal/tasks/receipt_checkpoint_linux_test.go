package tasks

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMutedReceiptCheckpointAfterPruning(t *testing.T) {
	// Measured HTTP warmup lengths, then a larger summary and result to
	// exercise the previous cadence at the automatic checkpoint boundary.
	t.Run("sentinel", func(t *testing.T) { checkMutedReceiptFrames(t, 1400, 586) })
	t.Run("larger", func(t *testing.T) { checkMutedReceiptFrames(t, 1626, 840) })
}

func checkMutedReceiptFrames(t *testing.T, resultBytes, summaryBytes int) {
	ctx := t.Context()
	dir := t.TempDir()
	stamp := time.Unix(1800000000, 0)
	now := func() time.Time { return stamp }
	// The summary is stored in both the receipt and result log.
	const prefix, suffix = `{"context":{"summary":"`, `"}}`
	out := RunOutput{
		Status: "completed", ActionTaken: "workflow_graph_executed",
		DecisionSummary: strings.Repeat("s", summaryBytes),
		ResultJSON:      prefix + strings.Repeat("x", resultBytes-len(prefix)-len(suffix)) + suffix,
	}
	e, err := NewEngine(Config{DataDir: dir, Now: now, ReadPaperExposure: flatPaperExposure(now), RoutineRunsMuted: func() bool { return true }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { return out, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", Task{Status: StatusDraft, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	// Retain startup WAL frames as the HTTP fixture does.
	// Test only. Reading the quiescent WAL index does not checkpoint or
	// reset the WAL. mxFrame and nBackfill use native byte order.
	shm, err := os.Open(filepath.Join(dir, "tasks", "tasks.sqlite-shm"))
	if err != nil {
		t.Fatal(err)
	}
	defer shm.Close()
	var hdr [100]byte
	var peak, pre, post, auto int
	for i := 1; i <= 601; i++ {
		stamp = stamp.Add(time.Second)
		run, err := e.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"})
		if err != nil || run.Status != "completed" {
			t.Fatal(i, run.Status, err)
		}
		e.wg.Wait()
		if _, err = shm.ReadAt(hdr[:], 0); err != nil {
			t.Fatal(err)
		}
		frames := int(binary.NativeEndian.Uint32(hdr[16:]))
		copied := int(binary.NativeEndian.Uint32(hdr[96:]))
		if frames <= 0 || copied > frames {
			t.Fatal(i, frames, copied)
		}
		peak = max(peak, frames)
		if frames >= 1000 {
			auto++
			t.Log("automatic threshold", i, frames, copied)
		}
		if (copied == frames) != (i%40 == 0) {
			t.Errorf("unexpected checkpoint cadence at %d: frames=%d copied=%d", i, frames, copied)
		}
		if copied == frames {
			t.Log("checkpoint", i, frames)
			if i <= maxLogsPerTask/2 {
				pre++
			} else {
				post++
			}
		}
	}
	t.Log("peak,pre,post,automatic", peak, pre, post, auto)
	if auto != 0 || pre != 6 || post != 9 {
		t.Fatal("foreground checkpoint or changed maintenance cadence")
	}
	var runs, logs, syncLevel, safety int
	if err = e.store.db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM task_runs),(SELECT COUNT(*) FROM task_logs)").Scan(&runs, &logs); err != nil || runs != 601 || logs != maxLogsPerTask {
		t.Fatal(runs, logs, err)
	}
	if err = e.store.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&syncLevel); err != nil || syncLevel != 2 {
		t.Fatal(syncLevel, err)
	}
	if err = e.store.db.QueryRowContext(ctx, "PRAGMA wal_autocheckpoint").Scan(&safety); err != nil || safety != 1000 {
		t.Fatal(safety, err)
	}
}
