package localinstall

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDarwinStopWaitsForUnloadAndProcessExit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	polls := 0
	bootoutCalls := 0
	sleepCalls := 0

	err := darwinStop(
		ctx,
		func(context.Context) (bool, error) {
			// Initial check -> loaded; polls 1..2 -> still loaded; poll 3 -> unloaded.
			polls++
			return polls <= 3, nil
		},
		func(context.Context) bool {
			// Alive on poll 3, gone by poll 4.
			return polls <= 3
		},
		func(context.Context) error {
			bootoutCalls++
			return nil
		},
		func(context.Context, time.Duration) error {
			sleepCalls++
			return nil
		},
	)
	if err != nil {
		t.Fatalf("darwinStop returned error: %v", err)
	}
	if bootoutCalls != 1 {
		t.Fatalf("bootoutCalls = %d, want 1", bootoutCalls)
	}
	if sleepCalls != 2 {
		t.Fatalf("sleepCalls = %d, want 2", sleepCalls)
	}
}

func TestDarwinStartReturnsImmediatelyWhenLoadedAndAlive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	kickstarts := 0
	bootstraps := 0

	err := darwinStart(
		ctx,
		func(context.Context) (bool, error) { return true, nil },
		func(context.Context) bool { return true },
		func(context.Context) error { kickstarts++; return nil },
		func(context.Context) error { bootstraps++; return nil },
		func(context.Context, time.Duration) error { return nil },
	)
	if err != nil {
		t.Fatalf("darwinStart returned error: %v", err)
	}
	if kickstarts != 0 || bootstraps != 0 {
		t.Fatalf("unexpected calls: kickstarts=%d bootstraps=%d", kickstarts, bootstraps)
	}
}

func TestDarwinStartKickstartsOrFallsBackToBootstrap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("kickstarts when loaded but not alive", func(t *testing.T) {
		kickstarts := 0
		bootstraps := 0
		err := darwinStart(
			ctx,
			func(context.Context) (bool, error) { return true, nil },
			func(context.Context) bool { return false },
			func(context.Context) error { kickstarts++; return nil },
			func(context.Context) error { bootstraps++; return nil },
			func(context.Context, time.Duration) error { return nil },
		)
		if err != nil {
			t.Fatalf("darwinStart returned error: %v", err)
		}
		if kickstarts != 1 || bootstraps != 0 {
			t.Fatalf("kickstarts=%d bootstraps=%d, want 1 and 0", kickstarts, bootstraps)
		}
	})

	t.Run("falls back to bootstrap when kickstart fails after unload", func(t *testing.T) {
		kickstarts := 0
		bootstraps := 0
		sleeps := 0
		err := darwinStart(
			ctx,
			func(context.Context) (bool, error) { return true, nil },
			func(context.Context) bool { return false },
			func(context.Context) error { kickstarts++; return errors.New("not loaded") },
			func(context.Context) error { bootstraps++; return nil },
			func(context.Context, time.Duration) error { sleeps++; return nil },
		)
		if err != nil {
			t.Fatalf("darwinStart returned error: %v", err)
		}
		if kickstarts != 1 || bootstraps != 1 || sleeps != 1 {
			t.Fatalf("kickstarts=%d bootstraps=%d sleeps=%d, want 1/1/1", kickstarts, bootstraps, sleeps)
		}
	})
}

func TestDarwinStartRetriesTransientBootstrapError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bootstraps := 0
	sleeps := 0

	err := darwinStart(
		ctx,
		func(context.Context) (bool, error) { return false, nil },
		func(context.Context) bool { return false },
		func(context.Context) error { return nil },
		func(context.Context) error {
			bootstraps++
			if bootstraps < 3 {
				return errors.New("user launch agent refused bootstrap")
			}
			return nil
		},
		func(context.Context, time.Duration) error { sleeps++; return nil },
	)
	if err != nil {
		t.Fatalf("darwinStart returned error: %v", err)
	}
	if bootstraps != 3 {
		t.Fatalf("bootstraps = %d, want 3", bootstraps)
	}
	if sleeps != 2 {
		t.Fatalf("sleeps = %d, want 2", sleeps)
	}
}
