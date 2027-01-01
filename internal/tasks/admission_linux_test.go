package tasks

import (
	"context"
	"slices"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Measure from offer to runner entry and through receipt commit. The fixture
// waits for each receipt so an in-flight skip cannot improve the numbers.
func BenchmarkTaskEventFanout(b *testing.B) {
	var effects atomic.Int64
	entered := make(chan time.Time, 1)
	e, err := NewEngine(Config{DataDir: b.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		effects.Add(1)
		entered <- time.Now()
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		b.Fatal(err)
	}
	defer e.Close()
	ctx := b.Context()
	for i := range 100 {
		filter := "news.fast"
		if i == 0 {
			filter = "market.trade"
		}
		if _, err := e.CreateTask(ctx, Task{Name: "subscriber " + strconv.Itoa(i), GoalDomain: GoalMonitoring, Status: StatusActive,
			ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: filter}}); err != nil {
			b.Fatal(err)
		}
	}
	cpu := func() int64 {
		var r syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &r); err != nil {
			b.Fatal(err)
		}
		return r.Utime.Nano() + r.Stime.Nano()
	}
	ev := Observation{Topic: "market.trade", Source: "market:test", Payload: []byte("{}")}
	latency := make([]time.Duration, b.N)
	b.ResetTimer()
	startCPU := cpu()
	for i := range b.N {
		ev.Timestamp = 1900000000000 + int64(i)
		start := time.Now()
		if n := e.Observe(ctx, ev); n != 1 {
			b.Fatal("admissions", n)
		}
		e.wg.Wait()
		select {
		case arrival := <-entered:
			latency[i] = arrival.Sub(start)
		default:
			b.Fatal("missing effect")
		}
	}
	cost := cpu() - startCPU
	b.StopTimer()
	slices.Sort(latency)
	b.ReportMetric(float64(cost)/float64(b.N)/1000, "cpu-us/op")
	b.ReportMetric(float64(latency[(b.N-1)*95/100].Microseconds()), "p95-us")
	b.ReportMetric(float64(latency[(b.N-1)*99/100].Microseconds()), "p99-us")
	b.ReportMetric(float64(effects.Load()), "effects")
}
