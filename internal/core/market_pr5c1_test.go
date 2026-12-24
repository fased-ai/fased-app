package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"context"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR5C1RecorderAutoResumeStartup(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	assets := fstest.MapFS{"index.html": {Data: []byte("<html>ok</html>")}}

	// 1. Fresh directory with NO recorder config keeps zero-by-default (marketDataSvc stays lazy nil).
	srv1, err := Start(ctx, dir, "127.0.0.1:0", "", assets)
	if err != nil {
		t.Fatalf("Start #1: %v", err)
	}
	if srv1.Store.marketData.current.Load() != nil {
		_ = srv1.Close(ctx)
		t.Fatalf("expected marketDataSvc nil when recorder disabled by default")
	}

	// Enable 24/7 recorder via marketDataService and persist to meta.sqlite.
	on := true
	if _, err := srv1.Store.feeds.UpdateDataPlugin(t.Context(), marketdata.VenueHyperliquid, dataplugins.DataPluginPatch{Enabled: &on, DataFeedEnabled: &on}); err != nil {
		_ = srv1.Close(ctx)
		t.Fatal(err)
	}
	svc1, err := srv1.Store.marketDataService()
	if err != nil || svc1 == nil {
		_ = srv1.Close(ctx)
		t.Fatalf("expected marketDataService initialization: err=%v", err)
	}
	st, err := svc1.UpdateRecorderConfig(ctx, marketdata.RecorderConfig{
		Enabled:             true,
		Symbols:             []marketdata.RecorderTarget{{Venue: marketdata.VenueHyperliquid, Symbol: "BTC", Base: "BTC"}},
		SnapshotIntervalSec: 5,
		RetentionDays:       14,
		MaxDiskMB:           128,
		RecordTrades:        true,
		RecordOrderbook:     false,
		RecordDerivatives:   false,
		RecordLiquidations:  true,
	})
	if err != nil || !st.Running {
		_ = srv1.Close(ctx)
		t.Fatalf("UpdateRecorderConfig: err=%v status=%+v", err, st)
	}
	closeCtx, cancel1 := context.WithTimeout(ctx, 5*time.Second)
	if err := srv1.Close(closeCtx); err != nil {
		cancel1()
		t.Fatalf("Close #1: %v", err)
	}
	cancel1()

	// 2. Restart on same dir: persisted opt-in wakes the service and resumes the recorder.
	srv2, err := Start(ctx, dir, "127.0.0.1:0", "", assets)
	if err != nil {
		t.Fatalf("Start #2: %v", err)
	}
	defer func() {
		c2, cancel2 := context.WithTimeout(ctx, 5*time.Second)
		_ = srv2.Close(c2)
		cancel2()
	}()

	svc2 := srv2.Store.marketData.current.Load()
	if svc2 == nil {
		t.Fatalf("expected persisted opt-in to initialize marketDataSvc on restart")
	}
	st2, err := svc2.RecorderStatus(ctx)
	if err != nil || !st2.Enabled || !st2.Running {
		t.Fatalf("expected recorder enabled & running after restart, got err=%v enabled=%v running=%v", err, st2.Enabled, st2.Running)
	}
}

func TestMarketRecorderDisabledRestartStaysLazy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	svc, err := marketdata.NewService(marketdata.Config{DataDir: dir, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.UpdateRecorderConfig(t.Context(), marketdata.DefaultRecorderConfig()); err != nil {
		t.Fatal(err)
	}
	if err = svc.Close(); err != nil {
		t.Fatal(err)
	}
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", fstest.MapFS{"index.html": {Data: []byte("ok")}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	if srv.Store.marketData.current.Load() != nil {
		t.Fatal("disabled recorder woke market service")
	}
}
