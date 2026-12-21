package core

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenStoreWithSpacesInPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Fased App #1")
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore(%q): %v", dir, err)
	}
	defer s.Close()
	if !strings.HasPrefix(sqliteDSN(filepath.Join(dir, "core.sqlite")), "file:///") {
		t.Fatalf("expected triple-slash file URI for absolute path")
	}
}
