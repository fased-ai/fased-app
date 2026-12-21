package wenmining

import (
	"errors"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestMiningTrafficPreservesReservations(t *testing.T) {
	var m trafficMeter
	var releases int
	denied := errors.New("no capacity")
	gate := m.observeSigner(func(host string, cost int64) (custody.MiningRPCBudget, func(custody.MiningRPCUsage), error) {
		if cost > 0 {
			return custody.MiningRPCBudget{}, nil, denied
		}
		if cost < 0 {
			return custody.MiningRPCBudget{}, nil, nil
		}
		return custody.MiningRPCBudget{Credits: 32, Attempts: 16}, func(u custody.MiningRPCUsage) { releases++ }, nil
	})
	if _, _, err := gate("", 1); err != denied {
		t.Fatal("lost rejection")
	}
	if _, f, err := gate("", -1); err != nil || f != nil {
		t.Fatal("probe changed")
	}
	for _, u := range []custody.MiningRPCUsage{{}, {Attempts: 3, Credits: 12, HeliusAttempts: 2, HeliusCredits: 11, Retries: 1, BreakdownKnown: true}, {Attempts: 2, Credits: 2, HeliusCredits: 1}} {
		cap, release, err := gate("", 0)
		if err != nil || cap.Credits != 32 || cap.Attempts != 16 {
			t.Fatal("reservation changed")
		}
		release(u)
	}
	m.record(custody.DirectMiningUsage("https://devnet.helius-rpc.com/path?api-key=secret", 1, false))
	m.record(custody.DirectMiningUsage("https://helius-rpc.com.invalid/", 1, false))
	if got := m.snapshot(); releases != 3 || got.Attempts != 7 || got.HeliusAttempts != 3 || got.Unattributed != 2 || got.Credits != 16 || got.HeliusCredits != 13 || got.Retries != 1 {
		t.Fatalf("releases=%d tally=%+v", releases, got)
	}
}
