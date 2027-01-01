package quantlab

import (
	"context"
	"testing"
	"time"
)

func TestStudioScriptRevision(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	cfg := Config{DataDir: dir, FixtureMode: true, Now: func() time.Time { return time.Unix(1900000000, 0) }}
	lab, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	empty := "0"
	input := ScriptInput{ID: "sample", Name: "Original", Source: `plot("x", close);`, ExpectedRevision: &empty}
	original, err := lab.SaveScript(ctx, input)
	if err != nil || original.Revision == "" || original.Revision == "0" || original.SourceDigest == "" {
		t.Fatal("missing revision or digest", original.Revision, err)
	}
	if _, err = lab.SaveScript(ctx, input); err == nil {
		t.Fatal("new draft replaced a script")
	}
	input.ExpectedRevision = &original.Revision
	results := make(chan error, 2)
	for _, name := range []string{"First", "Second"} {
		update := input
		update.Name = name
		go func() { _, err := lab.SaveScript(ctx, update); results <- err }()
	}
	if a, b := <-results, <-results; (a == nil) == (b == nil) {
		t.Fatal("competing saves", a, b)
	}
	fresh, ok, err := lab.GetScript(ctx, input.ID)
	if err != nil || !ok || fresh.Revision == original.Revision || fresh.SourceDigest != original.SourceDigest || fresh.UpdatedAt != original.UpdatedAt {
		t.Fatal(fresh, err)
	}
	scripts, err := lab.ListScripts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range scripts {
		if s.ID == input.ID {
			found = s.Revision == fresh.Revision && s.SourceDigest == fresh.SourceDigest
		}
	}
	if !found {
		t.Fatal("list and saved revisions disagree")
	}
	if err = lab.Close(); err != nil {
		t.Fatal(err)
	}
	lab, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	if _, err = lab.SaveScript(ctx, input); err == nil {
		t.Fatal("stale save after restart")
	}
	if _, err = lab.DeleteScript(ctx, input.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = lab.SaveScript(ctx, input); err == nil {
		t.Fatal("stale save recreated deleted script")
	}
	input.ExpectedRevision = &empty
	recreated, err := lab.SaveScript(ctx, input)
	if err != nil || recreated.Revision == original.Revision {
		t.Fatal(recreated, err)
	}
	input.ExpectedRevision = &original.Revision
	if _, err = lab.SaveScript(ctx, input); err == nil {
		t.Fatal("stale save after recreation")
	}
	input.ExpectedRevision = nil
	if _, err = lab.SaveScript(ctx, input); err != nil {
		t.Fatal("legacy save", err)
	}
}

func TestStudioScriptHistoryFault(t *testing.T) {
	ctx := context.Background()
	lab, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	input := ScriptInput{ID: "sample", Name: "Original", Source: `plot("x", close);`}
	original, err := lab.SaveScript(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lab.store.db.Exec(`CREATE TRIGGER fault BEFORE DELETE ON script_versions BEGIN SELECT RAISE(ABORT,'fault'); END;
 CREATE TRIGGER fault2 BEFORE INSERT ON script_versions BEGIN SELECT RAISE(ABORT,'fault'); END;`); err != nil {
		t.Fatal(err)
	}
	input.Name = "Updated"
	if _, err = lab.SaveScript(ctx, input); err == nil {
		t.Fatal("failed history insert accepted")
	}
	if deleted, err := lab.DeleteScript(ctx, input.ID); err == nil || deleted {
		t.Error("deleted script without deleting history")
	}
	current, ok, err := lab.GetScript(ctx, input.ID)
	if err != nil || !ok || current.Name != original.Name {
		t.Fatal("document lost after history fault", err)
	}
}

func TestStudioRestoreDeleteRevision(t *testing.T) {
	ctx := t.Context()
	lab, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	input := ScriptInput{ID: "sample", Name: "Original", Source: `plot("x", close);`, UntrustedHub: true}
	first, err := lab.SaveScript(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	input.Name = "Changed"
	second, err := lab.SaveScript(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	reviewed, err := lab.RestoreScriptVersionAtRevision(ctx, input.ID, 1, &second.Revision)
	if err != nil || reviewed.Name != first.Name || !reviewed.UntrustedHub {
		t.Fatal("restore lost source or trust state", err)
	}
	deleted := make(chan bool, 1)
	go func() {
		ok, err := lab.DeleteScriptAtRevision(ctx, input.ID, &reviewed.Revision)
		deleted <- ok && err == nil
	}()
	restored, restoreErr := lab.RestoreScriptVersionAtRevision(ctx, input.ID, 2, &reviewed.Revision)
	wonDelete := <-deleted
	if wonDelete == (restoreErr == nil) {
		t.Fatal("expected a single winner", wonDelete, restoreErr)
	}
	current, found, err := lab.GetScript(ctx, input.ID)
	if err != nil || found == wonDelete {
		t.Fatal("incorrect final script state", found, err)
	}
	versions, err := lab.ListScriptVersions(ctx, input.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if wonDelete {
		if len(versions) != 0 {
			t.Fatal("deleted script retained history")
		}
	} else if current.Revision != restored.Revision || current.Name != second.Name || !current.UntrustedHub || len(versions) != 4 {
		t.Fatal("competing deletion affected restored script")
	}
}
