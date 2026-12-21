package localinstall

import (
	"context"
	"errors"
	"time"
)

const (
	darwinStopPollLimit    = 50
	darwinStopPollInterval = 100 * time.Millisecond
	darwinKickstartWait    = 150 * time.Millisecond
	darwinBootstrapTries   = 10
	darwinBootstrapBackoff = 200 * time.Millisecond
)

// sleepContext waits for d or returns early if ctx is cancelled.
func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// darwinStop unloads the launch agent and waits until launchd finishes tearing
// down the job and core process so an immediate start or restart does not race.
func darwinStop(
	ctx context.Context,
	loadedFn func(context.Context) (bool, error),
	aliveFn func(context.Context) bool,
	bootoutFn func(context.Context) error,
	sleepFn func(context.Context, time.Duration) error,
) error {
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		loaded, err := loadedFn(ctx)
		if err != nil {
			return err
		}
		// The job may already be gone while its engine is still exiting.
		if !loaded && !aliveFn(ctx) {
			return ctx.Err()
		}
		if i == 0 && loaded {
			if err := bootoutFn(ctx); err != nil {
				return err
			}
			continue
		}
		if i >= darwinStopPollLimit {
			return errors.New("timed out waiting for the launch agent and engine to stop")
		}
		if err := sleepFn(ctx, darwinStopPollInterval); err != nil {
			return err
		}
	}
}

// darwinStart starts the launch agent reliably even if launchd is still
// finishing an asynchronous bootout from a recent stop or restart.
func darwinStart(
	ctx context.Context,
	loadedFn func(context.Context) (bool, error),
	aliveFn func(context.Context) bool,
	kickstartFn func(context.Context) error,
	bootstrapFn func(context.Context) error,
	sleepFn func(context.Context, time.Duration) error,
) error {
	var lastErr error
	for attempts := 0; ; attempts++ {
		// Recheck ownership after each failed bootstrap. A different job may
		// have claimed this label while launchd was unloading the previous one.
		loaded, err := loadedFn(ctx)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if loaded {
			if aliveFn(ctx) {
				return ctx.Err()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := kickstartFn(ctx); err == nil {
				return nil
			}
		}
		if attempts == darwinBootstrapTries {
			return lastErr
		}
		if attempts > 0 || loaded {
			wait := darwinBootstrapBackoff
			if attempts == 0 {
				wait = darwinKickstartWait
			}
			if err := sleepFn(ctx, wait); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		lastErr = bootstrapFn(ctx)
		if lastErr == nil {
			return nil
		}
	}
}
