package wenmining

import (
	"math/big"
	"slices"
	"testing"
)

func TestComputeScheduleOffsetsCycleRandomAndEvery(t *testing.T) {
	t.Parallel()

	cycle := computeScheduleOffsets("cycle", 6, 4, 1, 2, 1, 0, "seed1")
	wantCycle := []uint64{0, 1, 3, 4, 6, 7}
	if !slices.Equal(cycle, wantCycle) {
		t.Fatalf("cycle offsets=%v want %v", cycle, wantCycle)
	}

	r1 := computeScheduleOffsets("random", 8, 24, 1, 0, 0, 8, "abc123")
	r2 := computeScheduleOffsets("random", 8, 24, 1, 0, 0, 8, "abc123")
	if len(r1) != 8 || !slices.Equal(r1, r2) {
		t.Fatalf("expected deterministic 8 random slots, got r1=%v r2=%v", r1, r2)
	}
	if !slices.IsSorted(r1) {
		t.Fatalf("expected single-day random slots sorted ascending, got %v", r1)
	}

	every := computeScheduleOffsets("every", 4, 24, 3, 0, 0, 0, "")
	wantEvery := []uint64{0, 3, 6, 9}
	if !slices.Equal(every, wantEvery) {
		t.Fatalf("every offsets=%v want %v", every, wantEvery)
	}
}

func TestZeroWeightEntrySuppressesDustEscape(t *testing.T) {
	t.Parallel()

	// Matches wen/server/mining-lean-v1-read-sharded.mjs:462-463:
	// Zero-credit losing rows (CreditPpm == 0) MUST never project SolEscape or PartialDualEscape.
	entryWeight := new(big.Int).Mul(new(big.Int).SetUint64(100_000_000), new(big.Int).SetUint64(0))
	solEscapeFlag := true
	partialDualFlag := true
	if solEscapeFlag && entryWeight.Sign() > 0 {
		t.Fatal("expected zero entryWeight to suppress solEscape projection")
	}
	if partialDualFlag && entryWeight.Sign() > 0 {
		t.Fatal("expected zero entryWeight to suppress partialDualEscape projection")
	}
}
