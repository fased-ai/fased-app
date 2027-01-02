package providers

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/fased-ai/fased-app/internal/agents"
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

func TestPaidStreamEvidence(t *testing.T) {
	const start = "data: " + `{"type":"message_start","message":{"id":"a","model":"m","usage":{"input_tokens":8}}}` + "\n\n"
	const delta = "data: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}` + "\n\n"
	const stop = "data: " + `{"type":"message_stop"}` + "\n\n"
	const usage = "data: " + `{"id":"a","model":"m","usage":{"prompt_tokens":8,"completion_tokens":4}}` + "\n\n"
	const done = "data: [DONE]\n\n"
	const created = "data: " + `{"type":"response.created","response":{"id":"a","model":"m"}}` + "\n\n"
	const terminal = "data: " + `{"type":"response.completed","response":{"id":"a","model":"m","usage":{"input_tokens":8,"output_tokens":4}}}` + "\n\n"
	for _, tc := range []struct {
		name  string
		parse func(io.Reader, agents.Callbacks) (Result, error)
		body  string
		valid bool
	}{
		{"native", ParseAnthropicV2SSE, start + delta + stop, true},
		{"matching final counters", ParseAnthropicV2SSE, start + strings.Replace(delta, `"output_tokens":4`, `"input_tokens":8,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"output_tokens":4`, 1) + stop, true},
		{"repeated cached counters", ParseAnthropicV2SSE, strings.Replace(start, `"input_tokens":8`, `"input_tokens":6,"cache_read_input_tokens":2`, 1) + strings.Replace(delta, `"output_tokens":4`, `"input_tokens":6,"cache_read_input_tokens":2,"output_tokens":4`, 1) + stop, true},
		{"different final input", ParseAnthropicV2SSE, start + strings.Replace(delta, `"output_tokens":4`, `"input_tokens":9,"output_tokens":4`, 1) + stop, false},
		{"different final cache", ParseAnthropicV2SSE, start + strings.Replace(delta, `"output_tokens":4`, `"cache_read_input_tokens":3,"output_tokens":4`, 1) + stop, false},
		{"late cache write", ParseAnthropicV2SSE, start + strings.Replace(delta, `"output_tokens":4`, `"cache_creation_input_tokens":3,"output_tokens":4`, 1) + stop, false},
		{"input overflow", ParseAnthropicV2SSE, strings.Replace(start, `"input_tokens":8`, `"input_tokens":9223372036854775807,"cache_read_input_tokens":2`, 1) + delta + stop, false},
		{"negative initial output", ParseAnthropicV2SSE, strings.Replace(start, `"input_tokens":8`, `"input_tokens":8,"output_tokens":-1`, 1) + delta + stop, false},
		{"regressed output", ParseAnthropicV2SSE, strings.Replace(start, `"input_tokens":8`, `"input_tokens":8,"output_tokens":5`, 1) + delta + stop, false},
		{"second charge in stop", ParseAnthropicV2SSE, start + delta + strings.Replace(stop, `"message_stop"`, `"message_stop","usage":{"output_tokens":19}`, 1), false},
		{"native disconnect", ParseAnthropicV2SSE, start + delta, false},
		{"second start", ParseAnthropicV2SSE, start + start + delta + stop, false},
		{"repeated delta", ParseAnthropicV2SSE, start + delta + strings.Replace(delta, ":4", ":1", 1) + stop, false},
		{"native duplicate", ParseAnthropicV2SSE, strings.Replace(start, `"input_tokens":8`, `"input_tokens":8,"INPUT_TOKENS":1`, 1) + delta + stop, false},
		{"compatible", ParseCompatibleV2SSE, usage + done, true},
		{"compatible disconnect", ParseCompatibleV2SSE, usage, false},
		{"two totals", ParseCompatibleV2SSE, usage + strings.Replace(usage, ":8", ":1", 1) + done, false},
		{"mixed IDs", ParseCompatibleV2SSE, "data: {\"id\":\"b\"}\n\n" + usage + done, false},
		{"after done", ParseCompatibleV2SSE, done + usage, false},
		{"responses", ParseResponsesV2SSE, created + terminal, true},
		{"different ID", ParseResponsesV2SSE, strings.Replace(created, `"a"`, `"b"`, 1) + terminal, false},
		{"different model", ParseResponsesV2SSE, strings.Replace(created, `"m"`, `"x"`, 1) + terminal, false},
		{"duplicate terminal", ParseResponsesV2SSE, created + terminal + terminal, false},
		{"two values", ParseResponsesV2SSE, created + strings.Replace(terminal, `"input_tokens":8`, `"input_tokens":8,"input_tokens":1`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := tc.parse(strings.NewReader(tc.body), agents.Callbacks{})
			if !tc.valid {
				if err == nil {
					t.Fatalf("ambiguous settlement accepted for %d/%d", result.InputTokens, result.OutputTokens)
				}
				return
			}
			// A read failure after a complete receipt is still an application error.
			// Keep only the billable facts from this response, never its answer or tools.
			late, lateErr := tc.parse(io.MultiReader(strings.NewReader(tc.body), iotest.ErrReader(io.ErrUnexpectedEOF)), agents.Callbacks{})
			if !errors.Is(lateErr, io.ErrUnexpectedEOF) || late.ResponseID != "a" || late.ReportedModel != "m" || late.InputTokens != 8 || late.OutputTokens != 4 || late.Text != "" || len(late.ToolCalls) != 0 {
				t.Errorf("lost terminal receipt: %d/%d %v", late.InputTokens, late.OutputTokens, lateErr)
			}
			if err != nil || result.InputTokens != 8 || result.OutputTokens != 4 || result.ReportedModel != "m" {
				t.Fatal("valid usage lost", err)
			}
		})
	}
}

func TestGuardedBillingReceipt(t *testing.T) {
	const key = "synthetic-private-token"
	const receipt = "data: " + `{"id":"a","model":"m","usage":{"prompt_tokens":8,"completion_tokens":4}}` + "\n\ndata: [DONE]\n\n"
	for _, tc := range []struct {
		name, tail string
		complete   bool
	}{
		{"complete", receipt, true},
		{"partial", strings.TrimSuffix(receipt, "\n\n"), false},
		{"refused", receipt + key + "\n\n", false},
		{"error after terminal", receipt + "data: {", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &guardedAIBody{key: []byte(key), body: io.NopCloser(io.MultiReader(iotest.OneByteReader(strings.NewReader(tc.tail)), iotest.ErrReader(errors.New(key))))}
			defer r.Close()
			result, err := ParseCompatibleV2SSE(r, agents.Callbacks{})
			if err == nil || strings.Contains(err.Error(), key) || result.Text != "" || (result.InputTokens == 8 && result.OutputTokens == 4) != tc.complete {
				t.Fatal("unexpected metering or unsafe response")
			}
		})
	}
}

func TestBillingFieldIdentity(t *testing.T) {
	const raw = `{"id":"a","model":"m","usage":{"prompt_tokens":8,"prompt_token\u017f":2,"completion_tokens":4}}`
	result, _ := ParseCompatibleV2SSE(strings.NewReader("data: "+raw+"\n\ndata: [DONE]\n\n"), agents.Callbacks{})
	if result.InputTokens != 0 || result.OutputTokens != 0 {
		t.Fatalf("accepted ambiguous usage: %d input, %d output", result.InputTokens, result.OutputTokens)
	}
	if !UniqueJSON([]byte(raw)) || !uniqueReceipt(`{"i":1,"\u0130":2}`) {
		t.Fatal("distinct field names rejected")
	}
}
