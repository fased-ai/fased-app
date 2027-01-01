package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestDoctorExternalProcess(t *testing.T) {
	if dir := os.Getenv("FASED_TEST_DOCTOR_CHILD"); dir != "" {
		if run([]string{"doctor", "--data-dir", dir, "--json", "--require-running"}, os.Stdin, os.Stdout, os.Stderr) != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	dir := shortFixtureDir(t, "fd-")
	probe := func(want string, success bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDoctorExternalProcess$")
		cmd.Env = append(os.Environ(), "FASED_TEST_DOCTOR_CHILD="+dir, "HOME="+t.TempDir())
		raw, err := cmd.Output()
		var rep struct {
			State   string `json:"state"`
			Healthy bool   `json:"healthy"`
		}
		if ctx.Err() != nil || json.Unmarshal(raw, &rep) != nil || rep.State != want || rep.Healthy != success || (err == nil) != success {
			t.Fatalf("want %q, got %q, exit %v", want, raw, err)
		}
	}
	probe("offline", false)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("cold probe wrote state")
	}
	srv, err := core.StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	probe("unresponsive", false)
	go func() { _ = srv.Serve() }()
	probe("running", true)
	path := filepath.Join(dir, "endpoint.json")
	changed := srvEndpoint(t, path)
	original := changed
	changed.InstanceID += "x"
	if err := core.WritePrivateJSON(path, changed); err != nil {
		t.Fatal(err)
	}
	probe("unverified", false)
	if err := core.WritePrivateJSON(path, original); err != nil {
		t.Fatal(err)
	}
	probe("running", true)
	if err := srv.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	probe("offline", false)
	// A crashed daemon can leave its descriptor behind.
	if err := core.WritePrivateJSON(path, original); err != nil {
		t.Fatal(err)
	}
	probe("unresponsive", false)
}

func srvEndpoint(t *testing.T, path string) core.Endpoint {
	t.Helper()
	var endpoint core.Endpoint
	raw, err := core.ReadPrivateFile(path)
	if err != nil || json.Unmarshal(raw, &endpoint) != nil {
		t.Fatal("endpoint unavailable")
	}
	return endpoint
}

func TestDoctorPartitionEvidence(t *testing.T) {
	const name = "marketdata/candles_2026_12.sqlite"
	good := core.SQLiteHealthReport{Name: name, Exists: true, Healthy: true, QuickCheck: "ok"}
	bad := good
	bad.Healthy = false
	bad.QuickCheck = "unverified-wal"
	other := good
	other.Name = "marketdata/recorder_2026_12_31.sqlite"
	damaged := bad
	damaged.QuickCheck = "failed"
	for _, remote := range [][]core.SQLiteHealthReport{nil, {other}, {bad}, {good, good}, {good, bad}, {bad, good}} {
		local := []core.SQLiteHealthReport{bad}
		applyPartitionChecks(local, remote)
		if local[0] != bad {
			t.Fatal("inconclusive check overwritten")
		}
	}
	local := []core.SQLiteHealthReport{bad, damaged}
	applyPartitionChecks(local, []core.SQLiteHealthReport{good})
	if local[0] != good || local[1] != damaged {
		t.Fatal(local)
	}
}
