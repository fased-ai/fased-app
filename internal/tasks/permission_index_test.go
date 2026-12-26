package tasks

import (
	"strconv"
	"testing"
)

func TestPermissionIndexIncludesOlderSchedules(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := t.Context()
	for i := 0; i <= 201; i++ {
		j := Task{ID: strconv.Itoa(i), Name: "Review", GoalDomain: GoalResearch, Status: StatusDraft, UpdatedAt: int64(i), ApprovalPolicy: ApprovalManual, Constraints: TaskConstraints{ExpiresAt: 2000000000}}
		if i == 0 {
			j.Status = StatusActive
		}
		if i == 201 {
			j.GoalDomain = GoalMining
		}
		if err := insertTask(ctx, e.store.db, j); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := e.ReadPermissions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 201 || rows[0].ID != "0" || rows[0].ExpiresAt != 2000000000 {
		t.Fatalf("expected older schedule first and 200 drafts, got %d rows", len(rows))
	}
}
