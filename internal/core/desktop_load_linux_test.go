package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
)

// Run separately with GOMAXPROCS=3 and FASED_LOAD_SECONDS=120.
// RSS covers the entire process, including the HTTP client and fixture providers.
func TestIntegratedDesktopLoad(t *testing.T) {
	raw := os.Getenv("FASED_LOAD_SECONDS")
	if raw == "" {
		t.Skip("set FASED_LOAD_SECONDS for the Linux distribution workload")
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 3 || seconds > 120 {
		t.Fatal("expected 3-120 seconds")
	}
	ctx := t.Context()
	s := fixtureStore(t)
	token := claimFixture(t, s)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	h, err := NewHTTPHandler(s, origin, "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	check(err)
	server.Config.Handler = h
	server.Start()
	server.Client().Timeout = 3 * time.Second
	defer server.Close()
	svc, err := s.marketDataService()
	check(err)
	engine, err := s.tasksEngine()
	check(err)
	var task tasks.Task
	for _, tpl := range tasks.BuiltInTemplates() {
		if tpl.ID == "orderflow-liquidation-sentinel" {
			task, err = engine.CreateTask(ctx, tpl.DefaultTask)
			check(err)
			break
		}
	}
	if task.ID == "" {
		t.Fatal("missing workflow")
	}
	cfg := marketdata.RecorderConfig{
		Enabled: true, RecordTrades: true, RecordOrderbook: true,
		Symbols:             []marketdata.RecorderTarget{{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", Base: "BTC"}},
		SnapshotIntervalSec: 2, RetentionDays: 7, MaxDiskMB: 128,
	}
	_, err = svc.UpdateRecorderConfig(ctx, cfg)
	check(err)
	disk := func() int64 {
		var n int64
		check(filepath.Walk(s.dir, func(_ string, fi os.FileInfo, err error) error {
			if err == nil && fi.Mode().IsRegular() {
				n += fi.Size()
			}
			return err
		}))
		return n
	}
	usage := func() (float64, int64) {
		var u syscall.Rusage
		check(syscall.Getrusage(syscall.RUSAGE_SELF, &u))
		return float64(u.Utime.Nano()+u.Stime.Nano()) / 1e9, u.Maxrss
	}
	before := disk()
	cpu, _ := usage()
	start := time.Now().Add(100 * time.Millisecond)
	var wg sync.WaitGroup
	var latencies, actions []time.Duration
	var total int64
	var mu sync.Mutex
	for q, field := range map[string]string{
		"candles?interval=1m&limit=200": "candles",
		"candles?interval=5m&limit=200": "candles",
		"heatmap?limit=20":              "slices",
		"tpo?interval=30m&limit=24":     "poc",
	} {
		wg.Go(func() {
			for i := range seconds * 2 {
				due := start.Add(time.Duration(i) * 500 * time.Millisecond)
				time.Sleep(time.Until(due))
				req, err := http.NewRequestWithContext(ctx, "GET", origin+"/api/v1/market/"+q+"&venue=hyperliquid&symbol=BTC", nil)
				if err != nil {
					t.Error(err)
					return
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Origin", origin)
				resp, e := server.Client().Do(req)
				if e != nil {
					t.Error(e)
					return
				}
				b, e := io.ReadAll(resp.Body)
				resp.Body.Close()
				var payload map[string]json.RawMessage
				if e != nil || resp.StatusCode != 200 || json.Unmarshal(b, &payload) != nil || len(payload[field]) == 0 || string(payload[field]) == "null" {
					t.Errorf("%s status %d size %d: %.130s", q, resp.StatusCode, len(b), b)
					return
				}
				elapsed := time.Since(due)
				mu.Lock()
				latencies = append(latencies, elapsed)
				total += int64(len(b))
				mu.Unlock()
			}
		})
	}
	wg.Go(func() {
		for i := range seconds {
			due := start.Add(time.Duration(i) * time.Second)
			time.Sleep(time.Until(due))
			r, e := engine.RunTaskNow(ctx, task.ID, tasks.RunInput{TriggerSource: "manual"})
			if e != nil || r.Status != "completed" {
				t.Errorf("workflow %s %v", r.Status, e)
				return
			}
			actions = append(actions, time.Since(due))
		}
	})
	for i := range seconds * 10 {
		due := start.Add(time.Duration(i) * 100 * time.Millisecond)
		time.Sleep(time.Until(due))
		svc.Publish(marketdata.Event{
			Type: "trade", Venue: marketdata.VenueHyperliquid, Symbol: "BTC",
			Payload: marketdata.TradeTick{ID: strconv.Itoa(i + 1), Time: due.UnixMilli(), Size: 1, Price: 60000 + float64(i%50), Side: "buy"},
		})
	}
	wg.Wait()
	svc.StopRecorder()
	status, err := svc.RecorderStatus(ctx)
	check(err)
	if status.TotalSnapshots < int64(seconds/2) || status.TotalTrades != int64(seconds*10) || len(status.Gaps) > 0 || status.LastError != "" {
		t.Errorf("trades %d depth %d gaps %+v error %s", status.TotalTrades, status.TotalSnapshots, status.Gaps, status.LastError)
	}
	end, rss := usage()
	stats := func(v []time.Duration, deadline time.Duration) string {
		if len(v) == 0 {
			return "empty"
		}
		sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
		p95 := v[(len(v)*95-1)/100]
		if seconds == 120 && p95 > 50*time.Millisecond {
			t.Errorf("p95 exceeds 50ms for %d samples", len(v))
		}
		if v[len(v)-1] > deadline {
			t.Errorf("late %v", v[len(v)-1])
		}
		return fmt.Sprintf("n=%d p95=%v max=%v", len(v), p95, v[len(v)-1])
	}
	growth := disk() - before
	if seconds == 120 && (end-cpu > 12 || rss > 96*1024 || growth > 16<<20 || total > 32<<20) {
		t.Error("two-minute resource budget exceeded")
	}
	t.Logf("charts %s tasks %s CPU=%.3f RSS=%d KiB disk=%d bytes=%d trades=%d snapshots=%d", stats(latencies, 500*time.Millisecond), stats(actions, time.Second), end-cpu, rss, growth, total, status.TotalTrades, status.TotalSnapshots)
	server.Close()
	check(s.Close())
	reopened := reopenFixtureStore(t, s.dir)
	reopened.providerFixture = true
	m, err := reopened.marketDataService()
	check(err)
	restored, err := m.RecorderStatus(ctx)
	check(err)
	eng, err := reopened.tasksEngine()
	check(err)
	runs, err := eng.Store().ListRuns(ctx, task.ID, seconds+1)
	check(err)
	if restored.TotalTrades != status.TotalTrades || restored.TotalSnapshots < status.TotalSnapshots || len(restored.Gaps) != 0 || len(runs) != seconds {
		t.Errorf("reopened trades=%d snapshots=%d gaps=%+v runs=%d", restored.TotalTrades, restored.TotalSnapshots, restored.Gaps, len(runs))
	}
}
