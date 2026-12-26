package providers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/localprovider"
)

func TestUniqueJSONAndPartialAIAnswer(t *testing.T) {
	t.Parallel()
	if !UniqueJSON([]byte(`{"ok":true,"n":[1,2]}`)) {
		t.Fatal("rejected valid JSON")
	}
	if UniqueJSON([]byte(`{"a":1,"a":2}`)) || UniqueJSON([]byte(`{"\u0061":1,"a":2}`)) {
		t.Fatal("admitted duplicate object key")
	}
	if UniqueJSON([]byte(strings.Repeat("[", 20) + strings.Repeat("]", 20))) {
		t.Fatal("admitted nesting > 16")
	}
	if got := PartialAIAnswer(`{"answer":"Hello wor`); got != "Hello wor" {
		t.Fatalf("unexpected partial answer: %q", got)
	}
	if got := PartialAIAnswer(`{"status":"pending"}`); got != "" {
		t.Fatalf("expected empty on non-answer key, got %q", got)
	}
}

func TestCLIPathsElectronArgsAndShadowHome(t *testing.T) {
	t.Parallel()
	if ValidCLIConfigDir("../bad") || ValidCustomCLIBinaryPath("a/../../b") {
		t.Fatal("admitted parent traversal path")
	}
	if !ValidCustomCLIBinaryPath("/usr/local/bin/codex") {
		t.Fatal("rejected safe binary path")
	}

	guiDir := t.TempDir()
	guiBin := filepath.Join(guiDir, "antigravity")
	if err := os.WriteFile(guiBin, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(guiDir, "resources.pak"), []byte("pak"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsElectronGUIAntigravity(guiBin) {
		t.Fatal("failed to detect Electron bundle marker")
	}

	args, err := ParseSafeCLILaunchArgs(`--effort "high" -c model_reasoning_effort=high`)
	if err != nil || len(args) != 4 {
		t.Fatalf("expected safe args, got %v err=%v", args, err)
	}
	for _, bad := range []string{
		"--yolo",
		"-s workspace-write",
		"-c sandbox_mode=danger-full-access",
		"-c auth=something",
		"--profile safe-mode",
		"--profile $(id)",
		"positional",
	} {
		if _, err := ParseSafeCLILaunchArgs(bad); err == nil {
			t.Fatalf("admitted unsafe launch args %q", bad)
		}
	}

	baseDir := t.TempDir()
	shadowDir := filepath.Join(t.TempDir(), "shadow")
	if err := os.WriteFile(filepath.Join(baseDir, "config.toml"), []byte("model = \"o3\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baseDir, "auth.json"), []byte(`{"token":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	outDir, err := PrepareCodexShadowHome(baseDir, shadowDir)
	if err != nil || outDir != shadowDir {
		t.Fatalf("PrepareCodexShadowHome failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(shadowDir, "config.toml")); err != nil {
		t.Fatalf("expected config.toml copied to shadow home: %v", err)
	}
	if _, err := os.Stat(filepath.Join(shadowDir, "auth.json")); !os.IsNotExist(err) {
		t.Fatal("auth.json must never be copied into shadow home")
	}
	symBase := t.TempDir()
	_ = os.Symlink(filepath.Join(baseDir, "config.toml"), filepath.Join(symBase, "config.toml"))
	if _, err := PrepareCodexShadowHome(symBase, filepath.Join(t.TempDir(), "sym-shadow")); err == nil {
		t.Fatal("admitted symlink config.toml")
	}
}

func TestNativeLocalProviderRouting(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected credentials")
		}
		io.WriteString(w, r.Method+" "+r.URL.Path)
	}))
	defer server.Close()
	router := NewNativeProviderRouter()
	transport := router.TransportFor("local")
	binding := localprovider.Credential{Version: 1, Endpoint: server.URL + "/v1"}
	for _, target := range []struct{ method, path string }{{"GET", "/v1/models"}, {"POST", "/v1/responses"}} {
		var body io.Reader
		if target.method == http.MethodPost {
			body = strings.NewReader("{}")
		}
		req, err := http.NewRequestWithContext(t.Context(), target.method, localprovider.Origin+target.path, body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := transport.RoundTrip(localprovider.Bind(req, binding))
		if err != nil {
			t.Errorf("%s: %v", target.path, err)
			continue
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || string(got) != target.method+" "+target.path {
			t.Errorf("unexpected mapped request %q: %v", got, err)
		}
	}
	// Cloud providers must retain their public-only dial policy.
	if conn, err := router.TransportFor("openai").Wire.DialContext(t.Context(), "tcp", server.Listener.Addr().String()); err == nil {
		conn.Close()
		t.Fatal("cloud transport dialed local listener")
	}
}

func TestCodexAccountModelsReplaceStaticHints(t *testing.T) {
	v := AIConnectionView{Ref: "example", Provider: "openai", AuthMethod: "cli", Binary: "codex", LiveCallsEnabled: true}
	d := ModelDiscovery{State: "ready", FetchedAt: 100, ExpiresAt: 200, Models: []DiscoveredModel{{ID: "gpt-6.3-astra", Name: "Astra", OwnedBy: "openai"}}}
	c := DiscoveredProviderCatalog(v, d, 101)
	if len(c.Models) != 1 || c.Models[0].ID != "gpt-6.3-astra" || !c.Models[0].Selectable {
		t.Fatalf("got %d choices instead of the CLI list", len(c.Models))
	}
	for _, m := range DiscoveredProviderCatalog(v, d, 201).Models {
		if m.Selectable {
			t.Error("stale CLI model remained selectable")
			break
		}
	}
}

func TestLocalCatalogFollowsServerInventory(t *testing.T) {
	v := AIConnectionView{Ref: "local-1", Provider: "local", AuthMethod: "local", LiveCallsEnabled: true}
	d := ModelDiscovery{State: "ready", FetchedAt: 1800000000, ExpiresAt: 1800000600, Models: []DiscoveredModel{{ID: "qwen2.5-0.5b-instruct", OwnedBy: "local"}}}
	c := DiscoveredProviderCatalog(v, d, d.FetchedAt)
	if len(c.Models) != 1 || c.Models[0].ID != d.Models[0].ID || !c.Models[0].Selectable {
		t.Fatalf("expected only the installed model, got %d choices", len(c.Models))
	}
	d.Models = nil
	if len(DiscoveredProviderCatalog(v, d, d.FetchedAt).Models) != 0 {
		t.Fatal("empty server advertised uninstalled models")
	}
}
