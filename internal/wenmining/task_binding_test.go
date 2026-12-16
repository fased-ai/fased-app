package wenmining

import (
	"errors"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestMiningGroupDailyLimits(t *testing.T) {
	for _, c := range [][3]uint64{{0, 0, 0}, {100, 0, 100}, {0, 100, 100}, {100, 90, 90}, {90, 100, 90}} {
		if got := taskDailyLimit(c[0], c[1]); got != c[2] {
			t.Fatalf("limits %v returned %d", c, got)
		}
	}
}

func TestMiningGroupPendingReceiptBlocksNextRound(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := t.Context()
	limit := TaskLimit{ID: "pair-a", Amount: 60000000, Rounds: 1}
	for _, id := range []string{"leg1", "leg2"} {
		if _, err = e.db.Exec(`INSERT INTO mining_entries(id,wallet_id,cluster,round_slot,kind,amount_sol,status,created_at,review_id,mining_task_id) VALUES(?,'a','devnet',12,'commit',0.03,'broadcasting',1,'review','pair-a')`, id); err != nil {
			t.Fatal(err)
		}
	}
	n, pending, err := e.TaskCommitUsage(ctx, "a", limit)
	if err != nil || n != 0 || !pending {
		t.Fatal(n, pending, err)
	}
	if _, err := e.persistCommitBatch(ctx, "a", "devnet", 13, 0, "wide", "other", limit.Amount, []pendingLegRecord{{}}, &limit); err == nil || !strings.Contains(err.Error(), "awaiting confirmation") {
		t.Fatal("second entry during ambiguous send", err)
	}
	if _, err = e.db.Exec("UPDATE mining_entries SET status='confirmed',tx_signature='signature'"); err != nil {
		t.Fatal(err)
	}
	if n, pending, err = e.TaskCommitUsage(ctx, "a", limit); err != nil || n != 1 || pending {
		t.Fatal(n, pending, err)
	}
	if _, _, err = e.TaskCommitUsage(ctx, "b", limit); err == nil {
		t.Fatal("cross-wallet receipt")
	}
	if _, err = e.db.Exec("UPDATE mining_entries SET status='failed'"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.persistCommitBatch(ctx, "a", "devnet", 13, 0, "wide", "next", limit.Amount, []pendingLegRecord{{}}, &limit); !errors.Is(err, ErrTaskCommitFailed) {
		t.Fatal("failed signed commit allowed another entry", err)
	}
	if _, err = e.db.Exec("UPDATE mining_entries SET status='confirmed'"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.Exec("UPDATE mining_entries SET amount_sol=.029999999 WHERE id='leg1'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.TaskCommitUsage(ctx, "a", limit); err == nil {
		t.Fatal("partial receipt accepted")
	}
}

func TestMiningGroupShardReservation(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	// Both miners see the same empty round before either signs.
	rk := &onchain.WENMiningRoundAccount{ShardCount: 2}
	type result struct {
		shard   uint8
		release func()
		err     error
	}
	ch := make(chan result, 2)
	for range 2 {
		go func() {
			sid, _, release, err := e.reserveTaskShard(ctx, "devnet", 2624, rk, nil, 5)
			ch <- result{sid, release, err}
		}()
	}
	a, b := <-ch, <-ch
	if a.err != nil || b.err != nil || a.shard == b.shard {
		t.Fatal("overlapping local allocations", a.shard, b.shard, a.err, b.err)
	}
	if _, _, _, err = e.reserveTaskShard(ctx, "devnet", 2624, rk, nil, 5); !errors.Is(err, ErrTaskShardBusy) {
		t.Fatal("overbooked both shards", err)
	}
	// Once the process releases its reservation the local receipt must
	// still outrank stale RPC state, including across an engine restart.
	for j := 0; j < 5; j++ {
		_, err = e.db.Exec(`INSERT INTO mining_entries(id,wallet_id,cluster,round_slot,shard_id,page,entry_row,kind,amount_sol,status,tx_signature,review_id,mining_task_id,created_at)
 VALUES(?,'wallet','devnet',2624,?,0,?,'commit',.012,'broadcast','tx','review','first',1)`, j, a.shard, j)
		if err != nil {
			t.Fatal(err)
		}
	}
	a.release()
	if _, _, _, err = e.reserveTaskShard(ctx, "devnet", 2624, rk, nil, 5); !errors.Is(err, ErrTaskShardBusy) {
		t.Fatal("pending transaction reused", err)
	}
	if _, err = e.db.Exec("UPDATE mining_entries SET status='confirmed'"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = e.reserveTaskShard(ctx, "devnet", 2624, rk, nil, 5); !errors.Is(err, ErrTaskShardBusy) {
		t.Fatal("stale RPC count reused", err)
	}
	b.release()
	sid, idx, release, err := e.reserveTaskShard(ctx, "devnet", 2624, rk, nil, 5)
	if err != nil || sid != b.shard || idx != 0 {
		t.Fatal("expected free shard", sid, idx, err)
	}
	release()
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	// Reopening with a stale snapshot must exclude the occupied shard.
	sid, _, release, err = reopened.reserveTaskShard(ctx, "devnet", 2624, rk, nil, 5)
	if err != nil || sid != b.shard {
		t.Fatal("reopened stale plan reused the previous page", sid, err)
	}
	defer release()
	fresh := map[uint8]*onchain.WENMiningRoundShardAccount{a.shard: {ShardID: a.shard, Count: 5}}
	sid, idx, release, err = reopened.reserveTaskShard(ctx, "devnet", 2624, rk, fresh, 5)
	if err != nil || sid != a.shard || idx != 5 {
		t.Fatal("expected the confirmed chain index", sid, idx, err)
	}
	release()
}

func TestMiningGroupFundingLimits(t *testing.T) {
	q := FundingQuote{Balance: 100000000, Fees: 100000, Rent: 7000000}
	e := &Engine{fixture: true, fixtureFunding: func(string) FundingQuote { return q }}
	l := &TaskLimit{FeeLimit: 100000, RentLimit: 7000000}
	check := func() error { return e.checkCommitFunding(t.Context(), "devnet", "test", fundingPlan{}, 60000000, l) }
	if err := check(); err != nil {
		t.Fatal(err)
	}
	q.Fees++
	if !errors.Is(check(), ErrTaskCostLimit) {
		t.Fatal("fee overflow")
	}
	q.Fees--
	q.Rent++
	if !errors.Is(check(), ErrTaskCostLimit) {
		t.Fatal("rent overflow")
	}
	q.Rent--
	q.Balance = 67099999
	var short *FundingShortfall
	if !errors.As(check(), &short) || short.Short != 1 {
		t.Fatal("one lamport short must block")
	}
}
