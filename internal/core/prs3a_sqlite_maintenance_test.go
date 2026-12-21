package core

import (
	"github.com/fased-ai/fased-app/internal/agents"

	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

func TestPRS3APolymarketDB23RegisteredAndCheckpointReusesInProcessHandles(t *testing.T) {
	paths := OptionalStateSQLitePaths()
	if !slices.Contains(paths, "predictions/polymarket.sqlite") {
		t.Fatalf("expected predictions/polymarket.sqlite (DB #23) in OptionalStateSQLitePaths(), got %v", paths)
	}

	dir := filepath.Join(t.TempDir(), "state")
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	// Verify core.sqlite is registered in sqliteutil for in-process handle reuse during CheckpointWAL.
	coreDBPath := filepath.Join(dir, "core.sqlite")
	if db := sqliteutil.LookupRegisteredDB(coreDBPath); db == nil {
		t.Fatalf("expected core.sqlite registered in sqliteutil registry")
	}

	// Open DB #23 (predictions/polymarket.sqlite) and verify it registers and checkpoints cleanly.
	pStore, err := predictions.OpenStore(dir)
	if err != nil {
		t.Fatalf("predictions.OpenStore: %v", err)
	}
	defer pStore.Close()
	polyPath := filepath.Join(dir, "predictions", "polymarket.sqlite")
	if db := sqliteutil.LookupRegisteredDB(polyPath); db == nil {
		t.Fatalf("expected predictions/polymarket.sqlite registered in sqliteutil registry")
	}

	ctx := context.Background()
	if err := st.CheckpointWAL(ctx); err != nil {
		t.Fatalf("CheckpointWAL: %v", err)
	}
	if err := st.CheckpointWALOnShutdown(ctx); err != nil {
		t.Fatalf("CheckpointWALOnShutdown: %v", err)
	}
}

func TestPRS3AAgentHistoryRetentionRespectsProfileDaysAndProtectsPinnedThreads(t *testing.T) {
	ctx := context.Background()
	curTime := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	st, err := OpenStore(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()
	st.now = func() time.Time { return curTime }

	// Configure default profile with history_days = 7.
	v2, err := st.ensureAgentV2(ctx)
	if err != nil {
		t.Fatalf("ensureAgentV2: %v", err)
	}
	profID := "prof-retention-test"
	if _, err := v2.DB.ExecContext(ctx,
		`INSERT INTO profiles(id, name, history_days, updated_at) VALUES(?, 'Retention Test', 7, ?)`,
		profID, curTime.Unix(),
	); err != nil {
		t.Fatalf("insert profile: %v", err)
	}

	// Create 3 threads: (1) old normal thread -> pruned; (2) old archived thread -> preserved; (3) recent thread -> preserved.
	oldNormal, err := st.History.CreateThread(ctx, profID, "Old Normal", "", "")
	if err != nil {
		t.Fatalf("CreateThread oldNormal: %v", err)
	}
	oldArchived, err := st.History.CreateThread(ctx, profID, "Old Archived", "", "")
	if err != nil {
		t.Fatalf("CreateThread oldArchived: %v", err)
	}
	archivedTrue := true
	if _, err := st.History.UpdateThread(ctx, oldArchived.ID, agents.ThreadUpdateInput{Archived: &archivedTrue}); err != nil {
		t.Fatalf("UpdateThread archive: %v", err)
	}
	recentThread, err := st.History.CreateThread(ctx, profID, "Recent", "", "")
	if err != nil {
		t.Fatalf("CreateThread recentThread: %v", err)
	}

	// Backdate oldNormal & oldArchived updated_at to 15 days ago.
	oldTs := curTime.Add(-15 * 24 * time.Hour).Unix()
	if _, err := v2.DB.ExecContext(ctx, `UPDATE threads SET updated_at = ? WHERE id IN (?, ?)`, oldTs, oldNormal.ID, oldArchived.ID); err != nil {
		t.Fatalf("backdate threads: %v", err)
	}

	pruned, err := st.History.PruneAgentHistoryByProfile(ctx)
	if err != nil {
		t.Fatalf("PruneAgentHistoryByProfile: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected exactly 1 expired unarchived thread pruned, got %d", pruned)
	}

	remaining, err := st.History.ListThreads(ctx, profID, true)
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	ids := make([]string, 0, len(remaining))
	for _, th := range remaining {
		ids = append(ids, th.ID)
	}
	if slices.Contains(ids, oldNormal.ID) {
		t.Fatalf("expected expired unarchived thread %s to be pruned, remaining=%v", oldNormal.ID, ids)
	}
	if !slices.Contains(ids, oldArchived.ID) || !slices.Contains(ids, recentThread.ID) {
		t.Fatalf("expected archived & recent threads preserved, remaining=%v", ids)
	}
}
