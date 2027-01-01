package permissions

import (
	"context"
	"testing"
)

func TestIntersection(t *testing.T) {
	for _, op := range []Operation{Disclosure, TaskRun, ToolAccess, AccountBinding, OwnerAccess, WorkflowOrder, WalletAutomation, NotificationDelivery, WalletDebit, Exposure} {
		required := op.required()
		if len(required) < 2 {
			t.Fatal("missing operation contract", op)
		}
		var evidence Evidence
		for _, layer := range required {
			evidence[layer] = Allow
		}
		if d := Evaluate(op, evidence); d.Effect != Allow || d.Reason != 0 {
			t.Fatal(op, d)
		}
		for _, layer := range required {
			for _, x := range []Effect{0, Deny, Confirm, 255} {
				evidence[layer] = x
				expected := Deny
				if x == Confirm {
					expected = Confirm
				}
				if d := Evaluate(op, evidence); d.Effect != expected || d.Reason != layer {
					t.Fatal(op, layer, x, d)
				}
			}
			for _, other := range required {
				if other == layer {
					continue
				}
				evidence[layer], evidence[other] = Confirm, Deny
				if d := Evaluate(op, evidence); d.Effect != Deny || d.Reason != other {
					t.Fatal(op, d)
				}
				evidence[other] = Allow
			}
			evidence[layer] = Allow
		}
	}
	if Evaluate(255, Evidence{}).Effect != Deny {
		t.Fatal("unknown operation")
	}
}

func TestAdditionalRestrictionCannotBeIgnored(t *testing.T) {
	for _, v := range []Effect{Deny, Confirm, 255} {
		if Evaluate(AccountBinding, Evidence{Account: Allow, Policy: Allow, Grant: v}).Effect == Allow {
			t.Fatal("ignored additional restriction")
		}
	}
}

func TestPaidRunBudget(t *testing.T) {
	ctx := t.Context()
	if f, err := ReservePaidAttempt(ctx, 0); err != nil || f != nil {
		t.Fatal("unexpected budget on unrelated request")
	}
	if _, err := ReservePaidAttempt(WithPaidBudget(ctx, nil), 1); err == nil {
		t.Fatal("missing budget authority")
	}
	var held int64
	run := WithPaidBudget(ctx, func(_ context.Context, n int64) (func(int64, bool) error, error) {
		held += n
		return func(actual int64, confirmed bool) error {
			if confirmed {
				held += actual - n
			}
			return nil
		}, nil
	})
	if _, err := ReservePaidAttempt(run, 0); err == nil {
		t.Fatal("unknown price")
	}
	child, cancel := context.WithCancel(run)
	defer cancel()
	f, err := ReservePaidAttempt(child, 50)
	if err != nil || held != 50 {
		t.Fatal(held, err)
	}
	cancel()
	if _, err := ReservePaidAttempt(child, 50); err == nil {
		t.Fatal("cancelled retry")
	}
	if err := f(12, true); err != nil || held != 12 {
		t.Fatal(held, err)
	}
}
