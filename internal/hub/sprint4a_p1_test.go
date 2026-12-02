package hub

import "testing"

func TestSprint4AProductionModeDoesNotSeedFixturePackages(t *testing.T) {
	t.Parallel()
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	view, err := svc.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Packages) != 0 {
		t.Fatalf("FixtureMode=false must not seed deterministic fixture packages, got %d (%+v)", len(view.Packages), view.Packages)
	}
}
