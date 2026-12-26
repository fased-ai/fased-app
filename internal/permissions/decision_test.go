package permissions

import "testing"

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
