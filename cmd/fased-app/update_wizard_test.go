package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/update"
)

func TestSetupMenuHasUpdate(t *testing.T) {
	var out bytes.Buffer
	choice, e := installationChoice(bufio.NewReader(strings.NewReader("update\n")), &out)
	if e != nil || choice != "update" || !strings.Contains(out.String(), "Update") {
		t.Fatal(choice, e, out.String())
	}
}

func TestFormatDesktopReleaseSummary(t *testing.T) {
	t.Parallel()

	t.Run("current", func(t *testing.T) {
		var out bytes.Buffer
		formatDesktopReleaseSummary(&out, core.DesktopReleaseCheckView{
			InstalledVersion: "0.2.4",
			LatestVersion:    "0.2.4",
			UpdateAvailable:  false,
		})
		if !strings.Contains(out.String(), "Already current (0.2.4)") {
			t.Fatalf("unexpected stdout: %q", out.String())
		}
	})

	t.Run("available", func(t *testing.T) {
		var out bytes.Buffer
		formatDesktopReleaseSummary(&out, core.DesktopReleaseCheckView{
			InstalledVersion: "0.2.4",
			LatestVersion:    "0.2.5",
			ReleaseTag:       "v0.2.5-desktop",
			ReleaseURL:       "https://github.com/fased-ai/fased-app/releases/tag/v0.2.5-desktop",
			UpdateAvailable:  true,
		})
		if !strings.Contains(out.String(), "Update available: 0.2.4 -> 0.2.5") || !strings.Contains(out.String(), "v0.2.5-desktop") {
			t.Fatalf("unexpected stdout: %q", out.String())
		}
	})
}

func TestSelfUpdateCLIValidationAndLoopbackMirrorRollback(t *testing.T) {
	// Refuse overriding compiled-in release key.
	prevKey := update.ManifestPubKeyHex
	update.ManifestPubKeyHex = strings.Repeat("11", 32)
	defer func() { update.ManifestPubKeyHex = prevKey }()

	var out, errOut bytes.Buffer
	if err := selfUpdateCLICommand([]string{"--pubkey-hex", strings.Repeat("22", 32)}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "cannot override compiled-in") {
		t.Fatalf("expected override refusal, got %v", err)
	}
	update.ManifestPubKeyHex = ""

	if err := selfUpdateCLICommand([]string{"--allow-loopback-mirror"}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "requires an Ed25519") {
		t.Fatalf("expected missing pubkey error, got %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)

	// Build a failing candidate binary whose `version` command exits 2, triggering auto-rollback.
	badBinary := []byte("#!/bin/sh\nexit 2\n")
	var tarBuf bytes.Buffer
	gz := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gz)
	binEntry := fmt.Sprintf("fased-app-%s-%s/fased-app", runtime.GOOS, runtime.GOARCH)
	_ = tw.WriteHeader(&tar.Header{Name: binEntry, Mode: 0o755, Size: int64(len(badBinary)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(badBinary)
	_ = tw.Close()
	_ = gz.Close()
	tarBytes := tarBuf.Bytes()

	sumTar := sha256.Sum256(tarBytes)
	tarHex := hex.EncodeToString(sumTar[:])
	assetName := fmt.Sprintf("fased-app-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	sums := []byte(fmt.Sprintf("%s  %s\n", tarHex, assetName))
	sumSums := sha256.Sum256(sums)

	manifest := update.DesktopManifest{
		SchemaVersion: 1,
		Version:       "9.9.9",
		ReleaseTag:    "v9.9.9-desktop",
		Source:        strings.Repeat("c", 40),
		Signed:        true,
		Assets: map[string]update.DesktopAsset{
			assetName: {
				URL:    "https://github.com/fased-ai/fased-app/releases/download/v9.9.9-desktop/" + assetName,
				SHA256: tarHex,
				Bytes:  int64(len(tarBytes)),
				OS:     runtime.GOOS,
				Arch:   runtime.GOARCH,
				Kind:   "cli",
			},
			"SHA256SUMS.txt": {
				URL:    "https://github.com/fased-ai/fased-app/releases/download/v9.9.9-desktop/SHA256SUMS.txt",
				SHA256: hex.EncodeToString(sumSums[:]),
				Bytes:  int64(len(sums)),
				OS:     "all",
				Arch:   "all",
				Kind:   "checksums",
			},
		},
	}
	rawManifest, _ := json.Marshal(manifest)
	sigB64 := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, rawManifest))

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/desktop-release-manifest.json":
			_, _ = w.Write(rawManifest)
		case "/desktop-release-manifest.json.sig":
			_, _ = w.Write([]byte(sigB64))
		case "/SHA256SUMS.txt":
			_, _ = w.Write(sums)
		case "/" + assetName:
			_, _ = w.Write(tarBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	targetDir := t.TempDir()
	priorApp := []byte("#!/bin/sh\necho 0.5.1\n")
	if err := os.WriteFile(filepath.Join(targetDir, "fased-app"), priorApp, 0o755); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errOut.Reset()
	update.ManifestPubKeyHex = strings.Repeat("11", 32)
	err = selfUpdateCLICommand([]string{
		"--manifest-url", srv.URL + "/desktop-release-manifest.json",
		"--target-dir", targetDir,
		"--data-dir", t.TempDir(),
		"--check",
		"--allow-loopback-mirror",
		"--ca-cert", caPath,
		"--pubkey-hex", pubHex,
		"--json",
	}, &out, &errOut)
	if err != nil {
		t.Fatalf("expected --allow-loopback-mirror --check to allow ephemeral pubkey override when compiled-in key is set, got %v (out=%q err=%q)", err, out.String(), errOut.String())
	}
	var checkRes update.CLISelfUpdateResult
	if jErr := json.Unmarshal(out.Bytes(), &checkRes); jErr != nil || !checkRes.SignatureOK || !checkRes.UpdateAvailable || checkRes.Applied {
		t.Fatalf("expected verified check result with loopback mirror key, jErr=%v out=%q", jErr, out.String())
	}
	update.ManifestPubKeyHex = ""

	out.Reset()
	errOut.Reset()
	err = selfUpdateCLICommand([]string{
		"--manifest-url", srv.URL + "/desktop-release-manifest.json",
		"--target-dir", targetDir,
		"--data-dir", t.TempDir(),
		"--no-restart",
		"--allow-loopback-mirror",
		"--ca-cert", caPath,
		"--pubkey-hex", pubHex,
		"--json",
	}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback error, got %v (out=%q)", err, out.String())
	}
	var parsed update.CLISelfUpdateResult
	if jErr := json.Unmarshal(out.Bytes(), &parsed); jErr != nil || !parsed.RolledBack || parsed.Applied {
		t.Fatalf("expected rolledBack JSON output, jErr=%v out=%q", jErr, out.String())
	}
	gotApp, _ := os.ReadFile(filepath.Join(targetDir, "fased-app"))
	if !bytes.Equal(gotApp, priorApp) {
		t.Fatalf("binary not restored on rollback: got=%q want=%q", gotApp, priorApp)
	}
}

func TestHardenedFallbackDiscoveryForSudoSelfUpdate(t *testing.T) {
	if runtime.GOOS != "linux" {
		return
	}
	prevFallback := hardenedServerFallbackDir
	t.Cleanup(func() { hardenedServerFallbackDir = prevFallback })

	fallbackDir := filepath.Join(t.TempDir(), "app-data")
	sudoRootDir := t.TempDir()
	binDir := t.TempDir()
	hardenedServerFallbackDir = fallbackDir

	if err := core.WritePrivateJSON(filepath.Join(fallbackDir, serverConfigFile), serverConfig{
		Version:    1,
		Hardened:   true,
		Listen:     "127.0.0.1:7331",
		DataDir:    fallbackDir,
		BinaryPath: filepath.Join(binDir, "fased-app"),
	}); err != nil {
		t.Fatal(err)
	}

	before, after, rollback := buildSelfUpdateLifecycleHooks(sudoRootDir, binDir)
	if before == nil || after == nil || rollback == nil {
		t.Fatalf("expected sudo data-dir fallback to find hardened server-config.json in %s", fallbackDir)
	}

	// Symlinked targetDir resolves to BinaryPath dir; validHardenedConfigStats allows 0750/0640 and rejects world/group-write.
	symlinkBinDir := filepath.Join(t.TempDir(), "bin-link")
	if err := os.Symlink(binDir, symlinkBinDir); err != nil {
		t.Fatal(err)
	}
	before2, after2, rollback2 := buildSelfUpdateLifecycleHooks(sudoRootDir, symlinkBinDir)
	if before2 == nil || after2 == nil || rollback2 == nil {
		t.Fatalf("expected symlink targetDir to discover hardened server-config.json")
	}
	cfgPath := filepath.Join(fallbackDir, serverConfigFile)
	if err := os.Chmod(fallbackDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfgPath, 0o640); err != nil {
		t.Fatal(err)
	}
	dInfo, _ := os.Lstat(fallbackDir)
	fInfo, _ := os.Lstat(cfgPath)
	if !validHardenedConfigStats(dInfo, fInfo) {
		t.Fatal("expected validHardenedConfigStats to accept 0750 dir and 0640 config")
	}
	_ = os.Chmod(cfgPath, 0o644)
	fInfoWorld, _ := os.Lstat(cfgPath)
	if validHardenedConfigStats(dInfo, fInfoWorld) {
		t.Fatal("expected validHardenedConfigStats to reject world-readable config")
	}
}
