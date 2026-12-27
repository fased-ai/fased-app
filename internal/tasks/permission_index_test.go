package tasks

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/permissions"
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
	rows, err := e.ReadPermissions(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 201 || rows[0].ID != "0" || rows[0].ExpiresAt != 2000000000 {
		t.Fatalf("expected older schedule first and 200 drafts, got %d rows", len(rows))
	}
}

func TestPermissionIndexComparesSharedSchedules(t *testing.T) {
	now := time.Unix(1900000000, 0)
	until := now.Unix() + 300
	shared := true
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, ResearchTarget: testLocalTarget,
		ModelAccess: func(ref, model string) permissions.ModelAccess {
			if ref == "acct" && model == "local1" {
				return permissions.ModelAccess{Research: true, Shared: shared, Until: until}
			}
			return permissions.ModelAccess{Research: true, Shared: true}
		},
	}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()
	var ids []string
	for i, seconds := range []int64{600, 240, 900} {
		j := grantDraft(t, e)
		j.Constraints.ExpiresAt = now.Unix() + seconds
		j.ScheduleSpec.WaitFirstInterval = true
		if i == 1 {
			j.ScheduleSpec.IntervalSec = 120
		}
		if i == 2 {
			j.WorkflowGraph.Nodes[1].Config = map[string]any{"provider": "other", "model": "local1"}
		}
		j, err = e.SaveEdit(t.Context(), j)
		if err != nil {
			t.Fatal(err)
		}
		j = grantReview(t, e, j)
		ids = append(ids, j.ID)
	}
	read := func() map[string]TaskPermission {
		t.Helper()
		rows, err := e.ReadPermissions(t.Context(), "", "")
		if err != nil || len(rows) != 3 {
			t.Fatal(rows, err)
		}
		raw, _ := json.Marshal(rows)
		if strings.Contains(string(raw), "grant_") || strings.Contains(string(raw), "Review news") {
			t.Fatal("private task data in permissions")
		}
		out := map[string]TaskPermission{}
		for _, row := range rows {
			out[row.ID] = row
		}
		return out
	}
	rows := read()
	a, b, c := rows[ids[0]], rows[ids[1]], rows[ids[2]]
	if a.NextRunAt != until || a.EffectiveUntil != until || a.Limit != "sharing" || a.BlockedBy != "sharing expiry" || b.EffectiveUntil != now.Unix()+240 || b.Limit != "task" || b.BlockedBy != "" || c.BlockedBy != "" || c.Limit != "task" {
		t.Fatal("next run must precede both deadlines", rows)
	}
	if !a.Routes[0].Inherited || c.Routes[0].Inherited || c.Routes[0].Ref != "other" {
		t.Fatal("incorrect route origin", rows)
	}
	for _, tc := range []struct {
		ref, model string
		count      int
	}{
		{"acct", "local1", 2}, {"acct", "", 2}, {"other", "local1", 1}, {"acct", "local2", 0},
	} {
		impact, err := e.ReadPermissions(t.Context(), tc.ref, tc.model)
		if err != nil || len(impact) != tc.count {
			t.Fatalf("wrong scoped impact: %v %d", err, len(impact))
		}
		for _, p := range impact {
			expected := rows[p.ID]
			if !p.Grant || len(p.Routes) == 0 || p.Routes[0].Ref != tc.ref || p.EffectiveUntil != expected.EffectiveUntil || p.BlockedBy != expected.BlockedBy || p.Limit != expected.Limit {
				t.Fatal("review differs from effective permissions")
			}
		}
	}
	e.Close()
	shared = false
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rows = read()
	if rows[ids[0]].BlockedBy != "sharing" || rows[ids[1]].BlockedBy != "sharing" || rows[ids[2]].BlockedBy != "" {
		t.Fatal("lost consent should affect just two jobs", rows)
	}
}
