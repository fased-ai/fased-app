package wenmining

import (
	"context"
	"testing"
	"time"
)

func TestPriceRecorderRetention365DaysFor1hAnd1d(t *testing.T) {
	t.Parallel()
	now := time.Unix(1796768000, 0).UTC()
	dir := t.TempDir()
	rec, err := newMiningPriceRecorder(dir, nil, true, func() time.Time { return now }, nil, nil)
	if err != nil {
		t.Fatalf("newMiningPriceRecorder: %v", err)
	}
	defer rec.Close()

	ctx := context.Background()
	daySec := int64(86400)
	persistOne := func(iv string, ageDays int64, price float64) {
		ts := now.Unix() - ageDays*daySec
		if err := rec.UpsertPersistedBars(ctx, iv, []CandleBar{
			{Time: ts, Open: price, High: price + 5, Low: price - 5, Close: price, Volume: 1},
		}, "test"); err != nil {
			t.Fatalf("UpsertPersistedBars(%s, %dd): %v", iv, ageDays, err)
		}
	}

	// Seed 180d & 400d bars on 1h/1d, plus 45d bars on 1m/5m/10m and 3d bar on 10s.
	persistOne("1h", 180, 90000)
	persistOne("1h", 400, 70000)
	persistOne("1d", 180, 91000)
	persistOne("1d", 400, 71000)
	persistOne("1m", 45, 85000)
	persistOne("5m", 45, 85100)
	persistOne("10m", 45, 85200)
	persistOne("10s", 3, 85300)

	// Re-run startup retention prune.
	rec.pruneExpired(ctx)

	for _, iv := range []string{"1h", "1d"} {
		bars, err := rec.LoadPersistedBars(ctx, iv, 50)
		if err != nil {
			t.Fatalf("LoadPersistedBars(%s): %v", iv, err)
		}
		if len(bars) != 1 || bars[0].Time != now.Unix()-180*daySec {
			t.Fatalf("expected 180d bar retained and 400d pruned for %s, got %+v", iv, bars)
		}
	}
	for _, iv := range []string{"10s", "1m", "5m", "10m"} {
		bars, err := rec.LoadPersistedBars(ctx, iv, 50)
		if err != nil {
			t.Fatalf("LoadPersistedBars(%s): %v", iv, err)
		}
		if len(bars) != 0 {
			t.Fatalf("expected expired %s bars pruned, got %+v", iv, bars)
		}
	}
}
