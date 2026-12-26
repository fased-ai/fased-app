package wallets

import (
	"context"
	"github.com/fased-ai/fased-app/internal/custody"
	"testing"
)

func TestWalletAccessSweepSource(t *testing.T) {
	b := newSweepDispatch()
	s := Service{Stopped: func(context.Context) bool { return false }, Backend: func() (custody.Backend, error) { return b, nil }}
	plan, err := s.PlanTaskSweep(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	b.wallet.Policy.PolicyHash = "replacement"
	_, err = s.RunSweep(t.Context(), plan, "task", func(context.Context) error { return nil })
	if err == nil || b.sent != 0 {
		t.Error("changed wallet policy reached signer execution")
	}
	for _, role := range []string{custody.RoleWatch, custody.RoleVault} {
		b.wallet.Role = role
		if _, err = s.PlanTaskSweep(t.Context(), "a"); err == nil {
			t.Errorf("automated debit plan for %s", role)
		}
	}
}
