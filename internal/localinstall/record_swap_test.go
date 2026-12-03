package localinstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestRecordEngineSwapUpdatesManifestAndVerify(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "app")
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	enginePath := filepath.Join(root, engineName)
	unitPath := filepath.Join(root, definitionName)
	v1Bytes := []byte("engine-v1")
	v2Bytes := []byte("engine-v2-upgraded")
	unitBytes := []byte("[Unit]\nDescription=test\n")
	if err := os.WriteFile(enginePath, v1Bytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unitPath, unitBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	shaHex := func(b []byte) string {
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}

	m := Manifest{
		Schema:   1,
		Phase:    "ready",
		Version:  "0.5.1",
		Root:     root,
		Data:     data,
		Listen:   "127.0.0.1:7331",
		Location: "local",
		Files: map[string]string{
			engineName:     shaHex(v1Bytes),
			definitionName: shaHex(unitBytes),
		},
	}
	if err := core.WritePrivateJSON(filepath.Join(root, "install.json"), m); err != nil {
		t.Fatal(err)
	}

	// Swap the binary on disk to v2.
	if err := os.WriteFile(enginePath, v2Bytes, 0o755); err != nil {
		t.Fatal(err)
	}

	// Mismatched digest MUST fail without altering install.json.
	if _, err := RecordEngineSwap(Paths{Root: root, Data: data}, "0.6.0", strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected digest mismatch error, got %v", err)
	}

	updated, err := RecordEngineSwap(Paths{Root: root, Data: data}, "0.6.0", shaHex(v2Bytes))
	if err != nil {
		t.Fatalf("RecordEngineSwap: %v", err)
	}
	if updated.Version != "0.6.0" || updated.Files[engineName] != shaHex(v2Bytes) {
		t.Fatalf("unexpected updated manifest: %+v", updated)
	}
	reloaded, err := Load(Paths{Root: root, Data: data})
	if err != nil {
		t.Fatalf("Load after RecordEngineSwap: %v", err)
	}
	if err := verify(reloaded); err != nil {
		t.Fatalf("verify after RecordEngineSwap: %v", err)
	}
	_ = context.Background()
}
