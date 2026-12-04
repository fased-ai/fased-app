package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestSection3ALoadProxySharedSecretFileAndEndpoints(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Missing file fails closed.
	if _, err := loadProxySharedSecretFile(filepath.Join(dir, "missing.secret")); err == nil {
		t.Fatalf("expected missing proxy secret file to error")
	}

	// 2. Short secret (<16 chars) fails closed.
	shortPath := filepath.Join(dir, "short.secret")
	if err := os.WriteFile(shortPath, []byte("short-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadProxySharedSecretFile(shortPath); err == nil {
		t.Fatalf("expected short proxy secret (<16 chars) to be rejected")
	}

	// 3. Symlink file fails closed.
	goodPath := filepath.Join(dir, "good.secret")
	if err := os.WriteFile(goodPath, []byte("proxy-secret-value-at-least-16\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "link.secret")
	if err := os.Symlink(goodPath, linkPath); err == nil {
		if _, err := loadProxySharedSecretFile(linkPath); err == nil {
			t.Fatalf("expected symlink proxy secret file to be rejected")
		}
	}

	// 4. Broad permissions (0644) fail closed on Unix; 0600 succeeds cleanly.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(goodPath, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadProxySharedSecretFile(goodPath); err == nil {
			t.Fatalf("expected broad 0644 proxy secret file to be rejected")
		}
		if err := os.Chmod(goodPath, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := loadProxySharedSecretFile(goodPath)
	if err != nil || got != "proxy-secret-value-at-least-16" {
		t.Fatalf("expected valid trimmed secret, got %q err=%v", got, err)
	}

	// 5. custody.DefaultOwnerEndpoint is platform-aware.
	ep := custody.DefaultOwnerEndpoint(dir)
	if runtime.GOOS == "windows" {
		if !strings.HasPrefix(strings.ToLower(ep), `\\.\pipe\`) {
			t.Fatalf("expected Windows Named Pipe endpoint, got %q", ep)
		}
	} else {
		if !strings.HasSuffix(ep, string(filepath.Separator)+"owner.sock") {
			t.Fatalf("expected Unix owner.sock endpoint, got %q", ep)
		}
	}
}
