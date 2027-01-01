package permissions

import (
	"context"
	"errors"
)

type paidBudgetKey struct{}
type reserveAttempt func(context.Context, int64) (func(int64, bool) error, error)

// WithPaidBudget binds a run's durable spending check to its child requests.
// Bind only on runs with a hard budget. A missing callback must not lift it.
func WithPaidBudget(ctx context.Context, reserve func(context.Context, int64) (func(int64, bool) error, error)) context.Context {
	return context.WithValue(ctx, paidBudgetKey{}, reserveAttempt(reserve))
}

// ReservePaidAttempt returns nil for unmetered callers. Otherwise finish once
// with confirmed usage, confirmed zero before dispatch, or unconfirmed usage.
func ReservePaidAttempt(ctx context.Context, boundMicroUSD int64) (func(int64, bool) error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reserve, bound := ctx.Value(paidBudgetKey{}).(reserveAttempt)
	if !bound {
		return nil, nil
	}
	if reserve == nil || boundMicroUSD <= 0 {
		return nil, errors.New("task requires a verified maximum request cost")
	}
	finish, err := reserve(ctx, boundMicroUSD)
	if err == nil && finish == nil {
		return nil, errors.New("task budget reservation unavailable")
	}
	return finish, err
}

// ErrPaidAttemptUnresolved blocks workflow fallback after a paid dispatch
// without a usable decision. Preserve any separately verified usage.
var ErrPaidAttemptUnresolved = errors.New("paid attempt requires reconciliation before retry")
