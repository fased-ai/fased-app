package tasks

import (
	"context"
	"slices"
	"testing"
	"time"
)

// Isolate task overhead from provider, market-data and HTTP latency. Every
// timed dispatch still performs the production FULL receipt commit.
func BenchmarkSentinelDispatch(b *testing.B) {
	for _, part := range []string{"hold", "dispatch"} {
		b.Run(part, func(b *testing.B) {
			ctx := b.Context()
			e, err := NewEngine(Config{DataDir: b.TempDir(), ReadPaperExposure: flatPaperExposure(time.Now), RoutineRunsMuted: func() bool { return true }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { return RunOutput{Status: "completed"}, nil }})
			if err != nil {
				b.Fatal(err)
			}
			defer e.Close()
			job, err := e.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", Task{Status: StatusDraft, ExecMode: ExecStandalone})
			if err != nil {
				b.Fatal(err)
			}
			var syncMode int
			if err = e.store.db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil || syncMode != 2 {
				b.Fatal("FULL required", err)
			}
			samples := make([]int64, b.N)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range samples {
				start := time.Now()
				if part == "hold" {
					if err = e.store.checkPaidHold(ctx, job.ID, false); err != nil {
						b.Fatal(err)
					}
				} else if r, err := e.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"}); err != nil || r.Status != "completed" {
					b.Fatal(r.Status, err)
				}
				samples[i] = time.Since(start).Nanoseconds()
			}
			b.StopTimer()
			slices.Sort(samples)
			b.ReportMetric(float64(samples[(len(samples)*95-1)/100])/1000, "us/p95")
			if part == "dispatch" {
				var runs, logs int
				if err = e.store.db.QueryRow("SELECT (SELECT COUNT(*) FROM task_runs WHERE task_id=?1),(SELECT COUNT(*) FROM task_logs WHERE task_id=?1)", job.ID).Scan(&runs, &logs); err != nil || runs != b.N || logs != min(2*b.N, maxLogsPerTask) {
					b.Fatal(runs, logs, err)
				}
			}
		})
	}
}
