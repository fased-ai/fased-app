package localinstall

import (
	"context"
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
	ok, err := loadedFn(ctx)
	if err != nil || !ok {
		return err
	}
	if err := bootoutFn(ctx); err != nil {
		return err
	}
	for i := 0; i < darwinStopPollLimit; i++ {
		ok, err := loadedFn(ctx)
		if err != nil {
			return err
		}
		if !ok && !aliveFn(ctx) {
			return nil
		}
		if err := sleepFn(ctx, darwinStopPollInterval); err != nil {
			return err
		}
	}
	return ctx.Err()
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
	ok, err := loadedFn(ctx)
	if err != nil {
		return err
	}
	if ok {
		if aliveFn(ctx) {
			return nil
		}
		if err := kickstartFn(ctx); err == nil {
			return nil
		}
		// Unload likely completed mid-call; pause briefly before bootstrapping.
		if err := sleepFn(ctx, darwinKickstartWait); err != nil {
			return err
		}
	}
	var lastErr error
	for i := 0; i < darwinBootstrapTries; i++ {
		if err := bootstrapFn(ctx); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if loadedNow, loadErr := loadedFn(ctx); loadErr == nil && loadedNow {
			if aliveFn(ctx) {
				return nil
			}
			if err := kickstartFn(ctx); err == nil {
				return nil
			}
		}
		if i+1 < darwinBootstrapTries {
			if err := sleepFn(ctx, darwinBootstrapBackoff); err != nil {
				return err
			}
		}
	}
	return lastErr
}
