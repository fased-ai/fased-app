package core

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestWave2SessionBoundedAutoRequiresStepUp(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)
	csrf := csrfToken(token)

	// Activate mining (Stage 1); fixtureDir already enrolls owner password so autonomous sessions require step-up.
	act := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/lifecycle/activate", `{}`, token, srv.URL, csrf)
	if act.Code != http.StatusOK {
		t.Fatalf("activate mining failed (%d): %s", act.Code, act.Body.String())
	}

	// Sending mode="bounded_auto" MUST hit owner step-up just like mode="auto".
	resp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/sessions",
		`{"walletId":"wal_dummy","cluster":"devnet","mode":"bounded_auto","perRoundSol":0.02,"roundsCount":2}`,
		token, srv.URL, csrf)
	if resp.Code == http.StatusCreated || !strings.Contains(resp.Body.String(), "step_up_required") {
		t.Fatalf("expected step_up_required on mode=bounded_auto session creation, got (%d): %s", resp.Code, resp.Body.String())
	}
}

func TestWave2ClaimMiningTaskSlotPersistsAcrossReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	taskDir := t.TempDir()

	st1, err := tasks.NewStore(taskDir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	taskRec, err := st1.CreateTask(ctx, tasks.Task{
		Name:           "Wave2 Slot Dedupe",
		GoalDomain:     tasks.GoalMining,
		ScheduleKind:   tasks.ScheduleInterval,
		ScheduleSpec:   tasks.ScheduleSpec{IntervalSec: 30},
		ApprovalPolicy: tasks.ApprovalAuto,
		ExecMode:       tasks.ExecStandalone,
	})
	if err != nil {
		_ = st1.Close()
		t.Fatal(err)
	}

	// First claim for slot 101 wins; second attempt on same slot loses.
	ok, err := st1.ClaimMiningTaskSlot(ctx, taskRec.ID, "devnet", 101)
	if err != nil || !ok {
		_ = st1.Close()
		t.Fatalf("expected initial ClaimMiningTaskSlot(101)=true, got ok=%v err=%v", ok, err)
	}
	dup1, err := st1.ClaimMiningTaskSlot(ctx, taskRec.ID, "devnet", 101)
	if err != nil || dup1 {
		_ = st1.Close()
		t.Fatalf("expected duplicate ClaimMiningTaskSlot(101)=false, got dup=%v err=%v", dup1, err)
	}
	_ = st1.Close()

	// Reopen Store from same disk path (simulating daemon restart) -> slot 101 MUST stay claimed!
	st2, err := tasks.NewStore(taskDir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	dupAfterRestart, err := st2.ClaimMiningTaskSlot(ctx, taskRec.ID, "devnet", 101)
	if err != nil || dupAfterRestart {
		t.Fatalf("expected post-restart ClaimMiningTaskSlot(101)=false, got ok=%v err=%v", dupAfterRestart, err)
	}

	// Releasing a failed commit frees slot 101; advancing to 102 also succeeds.
	if err := st2.ReleaseMiningTaskSlot(ctx, taskRec.ID, "devnet", 101); err != nil {
		t.Fatalf("ReleaseMiningTaskSlot: %v", err)
	}
	reclaimed, err := st2.ClaimMiningTaskSlot(ctx, taskRec.ID, "devnet", 101)
	if err != nil || !reclaimed {
		t.Fatalf("expected ClaimMiningTaskSlot(101)=true after release, got ok=%v err=%v", reclaimed, err)
	}
	nextSlot, err := st2.ClaimMiningTaskSlot(ctx, taskRec.ID, "devnet", 102)
	if err != nil || !nextSlot {
		t.Fatalf("expected ClaimMiningTaskSlot(102)=true, got ok=%v err=%v", nextSlot, err)
	}
}
