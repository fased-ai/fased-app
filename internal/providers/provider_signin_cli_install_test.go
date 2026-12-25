package providers

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func privateCLIHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, home)
	}
	t.Setenv("PATH", home)
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	return managedCodexPath()
}

func TestManagedCodexPreservesPriorOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	dest := privateCLIHome(t)
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("previous"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []string{"bad digest", "unexpected filename", "wrong version", "cancel", "ok"} {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		w := tar.NewWriter(gz)
		name := "codex"
		if tc == "unexpected filename" {
			name = "../codex"
		}
		script := "#!/bin/sh\necho codex-cli " + codexVersion
		if tc == "wrong version" {
			script += "0"
		}
		if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(len(script)), Mode: 0700}); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(script))
		w.Close()
		gz.Close()
		a := codexArtifact{"codex", fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))}
		if tc == "bad digest" {
			a.digest = ""
		}
		ctx, cancel := context.WithCancel(t.Context())
		if tc == "cancel" {
			cancel()
		}
		err := a.install(ctx, OsCLIRunner{}, &b, dest)
		cancel()
		if (err == nil) != (tc == "ok") {
			t.Fatalf("%s: %v", tc, err)
		}
		if got, _ := os.ReadFile(dest); tc != "ok" && string(got) != "previous" {
			t.Fatalf("%s replaced previous installation", tc)
		}
		if files, _ := os.ReadDir(filepath.Dir(dest)); len(files) != 1 {
			t.Fatal("staging leak")
		}
	}
	if got := FindCLIInManagedDirs("codex"); got != dest {
		t.Fatalf("managed path %q", got)
	}
}

func TestHeadlessCodexRelease(t *testing.T) {
	path := os.Getenv("FASED_TEST_CODEX_ARCHIVE")
	if path == "" {
		t.Skip("supply the official pinned archive for this platform")
	}
	dest := privateCLIHome(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	a := codexArtifacts[runtime.GOOS+"/"+runtime.GOARCH]
	if err := a.install(t.Context(), OsCLIRunner{}, f, dest); err != nil {
		t.Fatal(err)
	}
	_, st, _ := resolveCLIConnectTarget(t.Context(), OsCLIRunner{}, "openai", "codex", "", "")
	if !st.Managed || st.Version != codexVersion || st.Authenticated || st.Problem != "" || st.CanAutoInstall {
		t.Fatalf("unexpected managed status %+v", st)
	}
	if out, _, code, err := (OsCLIRunner{}).Run(t.Context(), dest, []string{"login", "--help"}, ""); err != nil || code != 0 || !strings.Contains(string(out), "--device-auth") {
		t.Fatal("device flow unavailable")
	}
}

func TestManagedCodexHomeIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	dest := privateCLIHome(t)
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("#!/bin/sh\necho \"$CODEX_HOME\""), 0700); err != nil {
		t.Fatal(err)
	}
	native := OsCLIRunner{}
	home, _, _, err := native.Run(t.Context(), dest, nil, "")
	if err != nil || strings.TrimSpace(string(home)) != filepath.Join(filepath.Dir(filepath.Dir(dest)), "account") {
		t.Fatal("managed CLI would share ambient credentials")
	}
	custom := t.TempDir()
	actual, _, _, err := native.RunWithEnv(t.Context(), dest, nil, "", []string{"CODEX_HOME=" + custom})
	if err != nil || strings.TrimSpace(string(actual)) != custom {
		t.Fatal("explicit account lost")
	}
}

func TestSetupHostBoundaries(t *testing.T) {
	for _, origin := range []string{"https://accounts.google.com/device", "https://auth.openai.com:8080/device", "https://console.anthropic.com/login"} {
		if u, _ := ParseDeviceAuthLine(origin); u != "" {
			t.Errorf("unexpected sign-in destination %q", u)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	privateCLIHome(t)
	home := t.TempDir()
	t.Setenv("PATH", home)
	for _, bin := range []string{"codex", "claude"} {
		path := filepath.Join(home, bin)
		if err := os.WriteFile(path, []byte("#!/bin/sh\ncase \"$*\" in\n --version) echo codex-cli 0.1.0;;\n 'login status') echo 'Logged in using ChatGPT';;\n *) echo unsupported;; esac\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if bin == "claude" {
			if _, err := resolveCLIBinary(OsCLIRunner{}, cliProviderCredential{Binary: bin, BinaryPath: path}); err == nil {
				t.Error("embedded Claude launch allowed")
			}
			continue
		}
		spec, _ := cliSpecForTarget("openai", bin)
		st := probeSingleCLIWithConfig(t.Context(), OsCLIRunner{}, spec, path, home)
		if !st.Installed || st.Authenticated || st.Problem == "" {
			t.Error("incompatible manual Codex accepted")
		}
	}
}

func TestCodexDesktopDefaultNodeInstallation(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("Linux Node package layout")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin")
	alias := filepath.Join(home, ".nvm", "alias", "default")
	if err := os.MkdirAll(filepath.Dir(alias), 0700); err != nil {
		t.Fatal(err)
	}
	arch, triple := "x64", "x86_64"
	if runtime.GOARCH == "arm64" {
		arch, triple = "arm64", "aarch64"
	}
	exe := filepath.Join(home, ".nvm/versions/node/v24.10.0/lib/node_modules/@openai/codex/node_modules/@openai", "codex-linux-"+arch, "vendor", triple+"-unknown-linux-musl/bin/codex")
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("test"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"24.10.0", "v24.10.0", "../v24.10.0", "node", "24.10.0/../v24.10.0"} {
		if err := os.WriteFile(alias, []byte(v+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		got := FindCLIInManagedDirs("codex")
		if (got == exe) != (v == "24.10.0" || v == "v24.10.0") {
			t.Errorf("unexpected default lookup for %s", v)
		}
	}
}

func TestCodexNoSyntheticReadiness(t *testing.T) {
	v := AIConnectionView{Ref: "saved", Provider: "openai", Binary: "codex", AuthMethod: "cli", LiveCallsEnabled: true}
	c := DiscoveredProviderCatalog(v, ModelDiscovery{}, 101)
	if c.State == "ready" || len(c.Models) > 0 {
		t.Error("static models passed as connected account")
	}
	d := ModelDiscovery{State: "ready", Source: "codex:model/list", FetchedAt: 100, ExpiresAt: 200, Models: []DiscoveredModel{{ID: "gpt-6.3-astra", OwnedBy: "openai"}}}
	c = DiscoveredProviderCatalog(v, d, 101)
	if len(c.Models) != 1 || c.Models[0].Policy == nil || c.Models[0].Policy.ModelSource != d.Source {
		t.Error("Codex policy attributed to API key endpoint")
	}
}
