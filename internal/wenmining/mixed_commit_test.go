package wenmining

import (
	"github.com/fased-ai/fased-app/internal/onchain"
	"testing"
	"time"
)

func TestMixedCommitLanes(t *testing.T) {
	t.Setenv("FASED_WEN_MIXED_FOUR", "1")
	if !mixedTaskEnabled("devnet") || mixedTaskEnabled("mainnet") {
		t.Fatal("expected Devnet only")
	}
	d := mixedCommitDelay("one", 9)
	if d != mixedCommitDelay("one", 9) || d == mixedCommitDelay("two", 9) || d >= 20*time.Second || d < 0 {
		t.Fatal(d)
	}
	rk := &onchain.WENMiningRoundAccount{ShardCount: 4}
	busy := mixedTaskBusy(rk, map[uint8]bool{0: true})
	if _, _, err := selectAvailableCommitShard(rk, nil, 0, false, 5, busy); err != ErrTaskShardBusy {
		t.Fatal(err)
	}
	id, _, err := selectAvailableCommitShard(rk, nil, 0, false, 5, mixedTaskBusy(rk, nil))
	if id != 0 || err != nil {
		t.Fatal(id, err)
	}
	rk.ShardCount = 8
	if len(mixedTaskBusy(rk, nil)) != 0 {
		t.Fatal("unexpected change to other rounds")
	}
}

func TestMixedCommitReservation(t *testing.T) {
	t.Setenv("FASED_WEN_MIXED_FOUR", "1")
	e, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rk := &onchain.WENMiningRoundAccount{ShardCount: 4}
	id, _, release, err := e.reserveTaskShard(t.Context(), "devnet", 11, rk, nil, 5)
	if err != nil || id != 0 {
		t.Fatal(id, err)
	}
	if _, _, _, err = e.reserveTaskShard(t.Context(), "devnet", 11, rk, nil, 5); err != ErrTaskShardBusy {
		t.Fatal("second client must wait for its lane", err)
	}
	release()
	shards := map[uint8]*onchain.WENMiningRoundShardAccount{0: {Count: 1020}}
	if _, _, _, err = e.reserveTaskShard(t.Context(), "devnet", 11, rk, shards, 5); err != ErrTaskShardBusy {
		t.Fatal("lane capacity must not overflow onto Managed shards", err)
	}
	t.Setenv("FASED_WEN_MIXED_FOUR", "")
	id, _, release, err = e.reserveTaskShard(t.Context(), "devnet", 11, rk, shards, 5)
	if err != nil || id == 0 {
		t.Fatal("legacy selection should be available with mixed mode off", id, err)
	}
	release()
}

func TestMixedPageRetry(t *testing.T) {
	if !mixedPageRetry(0, 5, 3, 1, 11, 12, 0, 6*time.Second) {
		t.Fatal("first wrong page at leg four")
	}
	if mixedPageRetry(0, 5, 2, 1, 11, 12, 0, 6*time.Second) || mixedPageRetry(0, 5, 3, 1, 11, 10, 0, 6*time.Second) ||
		mixedPageRetry(0, 5, 3, 1, 11, 12, 1, 6*time.Second) || mixedPageRetry(0, 5, 3, 1, 11, 12, 0, time.Second) ||
		mixedPageRetry(0, 5, 3, 3, 11, 12, 0, 6*time.Second) || mixedPageRetry(0, 5, 3, 1, 0, 12, 0, 6*time.Second) ||
		mixedPageRetry(0, 1, 0, 1, 11, 12, 0, 6*time.Second) {
		t.Fatal("uncertain, late or unproven collision retried")
	}
}
