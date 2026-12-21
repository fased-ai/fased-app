package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestInstalledCoreColdStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if !waitForInstalledCore(t.Context(), false, func() bool { return time.Since(start) >= 30*time.Second }) {
			t.Fatalf("abandoned a cold start after %s", time.Since(start))
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if waitForInstalledCore(ctx, false, func() bool { t.Fatal("probed after cancellation"); return true }) {
			t.Fatal("cancelled start succeeded")
		}
		start = time.Now()
		if waitForInstalledCore(t.Context(), false, func() bool { return false }) || time.Since(start) > time.Minute {
			t.Fatal("failed startup must remain bounded")
		}
	})
}
