package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/localinstall"
	"github.com/fased-ai/fased-app/internal/miningcompat"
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

	// Reject the verified but incompatible candidate before stopping or swapping.
	badBinary := []byte("#!/bin/sh\nexit 2\n")
	mirror := func(payload []byte) *httptest.Server {
		t.Helper()
		var tarBuf bytes.Buffer
		gz := gzip.NewWriter(&tarBuf)
		tw := tar.NewWriter(gz)
		binEntry := fmt.Sprintf("fased-app-%s-%s/fased-app", runtime.GOOS, runtime.GOARCH)
		_ = tw.WriteHeader(&tar.Header{Name: binEntry, Mode: 0o755, Size: int64(len(payload)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(payload)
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
			IssuedAt:      time.Now().Add(-time.Minute).Unix(),
			ExpiresAt:     time.Now().Add(time.Hour).Unix(),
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
		t.Cleanup(srv.Close)
		return srv

	}
	srv := mirror(badBinary)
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
	if err == nil || !strings.Contains(err.Error(), "blocked before service stop") {
		t.Fatalf("expected capability preflight rejection, got %v (out=%q)", err, out.String())
	}
	var parsed update.CLISelfUpdateResult
	if jErr := json.Unmarshal(out.Bytes(), &parsed); jErr != nil || parsed.PreflightError == "" || parsed.RolledBack || parsed.Applied {
		t.Fatalf("expected no rollback or swap, jErr=%v out=%q", jErr, out.String())
	}
	gotApp, _ := os.ReadFile(filepath.Join(targetDir, "fased-app"))
	if !bytes.Equal(gotApp, priorApp) {
		t.Fatalf("preflight changed installed binary: got=%q want=%q", gotApp, priorApp)
	}
	if runtime.GOOS == "linux" {
		t.Run("installed receipt rollback", func(t *testing.T) {
			// Only the version probe runs. No service manager or owner profile.
			raw, err := json.Marshal(map[string]any{"version": "9.9.9", "maintenanceProtocol": 1, "miningCompatibility": miningcompat.Current()})
			if err != nil {
				t.Fatal(err)
			}
			candidate := []byte("#!/bin/sh\n[ \"$1\" = version ] || exit 2\necho '" + string(raw) + "'\n")
			good := mirror(candidate)
			ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: good.Certificate().Raw})
			dir := t.TempDir()
			p := localinstall.Paths{Root: filepath.Join(dir, "app"), Data: filepath.Join(dir, "data")}
			hash := func(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
			m, err := localinstall.Install(t.Context(), p, localinstall.Options{
				Engine: filepath.Join(targetDir, "fased-app"), EngineSHA256: hash(priorApp), Location: "local",
			})
			if err != nil {
				t.Fatal(err)
			}
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			receipt := filepath.Join(p.Root, "install.json")
			original := read(receipt)
			engine := filepath.Join(p.Root, localinstall.EngineName())
			state := filepath.Join(p.Data, "paper-test-record")
			if err := os.WriteFile(state, []byte("before"), 0600); err != nil {
				t.Fatal(err)
			}
			rejected := errors.New("injected post-swap readiness failure")
			for _, fail := range []bool{true, false} {
				_, activate, recoverPrior := buildSelfUpdateLifecycleHooks(p.Data, p.Root, true)
				updated := false
				result, err := update.SelfUpdateCLI(t.Context(), update.CLISelfUpdateOptions{
					CurrentVersion: m.Version, TargetDir: p.Root, ManifestURL: good.URL + "/desktop-release-manifest.json",
					ManifestPubKey: pub, AllowLoopbackMirror: true, CACertPEM: ca, KeepPrevBackup: true,
					VerifyNew: update.VerifyMiningBinary, VerifyStaged: update.VerifyMiningBinary, DataDir: p.Data,
					AfterRollback: recoverPrior,
					AfterSwap: func(ctx context.Context, running bool, version string, digests map[string]string) error {
						if err := activate(ctx, running, version, digests); err != nil {
							return err
						}
						got, err := localinstall.Load(p)
						if err != nil || got.Version != "9.9.9" || got.Files[localinstall.EngineName()] != hash(candidate) || !bytes.Equal(read(engine), candidate) {
							return errors.New("candidate receipt and bytes disagree")
						}
						updated = true
						if fail {
							if err := os.WriteFile(state, []byte("later receipt"), 0600); err != nil {
								return err
							}
							return rejected
						}
						return nil
					},
				})
				if !updated || !result.SignatureOK || result.Applied == fail || result.RolledBack != fail {
					t.Fatalf("fail=%v result=%+v err=%v", fail, result, err)
				}
				if fail {
					if !errors.Is(err, rejected) || !bytes.Equal(read(receipt), original) || !bytes.Equal(read(engine), priorApp) {
						t.Fatalf("previous installation not restored: %v", err)
					}
					if info, statErr := os.Stat(engine); statErr != nil || info.Mode().Perm()&0100 == 0 {
						t.Fatal("restored engine is not executable")
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					info, err := os.Stat(engine + ".prev")
					if err != nil || info.Mode().Perm() != 0600 || !bytes.Equal(read(engine+".prev"), priorApp) {
						t.Fatal("invalid retained backup")
					}
				}
				if string(read(state)) != "later receipt" {
					t.Fatal("rollback rewound data")
				}
			}
		})
	}
}

func TestHardenedFallbackDiscoveryForSudoSelfUpdate(t *testing.T) {
	if runtime.GOOS != "linux" {
		return
	}
	prevFallback := hardenedServerFallbackDir
	t.Cleanup(func() { hardenedServerFallbackDir = prevFallback })

	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.Header().Set("X-Fased-Drain", "held")
		}
		io.WriteString(w, `{"status":"ok","instanceId":"prior","version":"0.7.7","capabilities":{"restartReady":true,"protectedSigner":true}}`)
	}))
	defer fixture.Close()
	fallbackDir := filepath.Join(t.TempDir(), "app-data")
	sudoRootDir := t.TempDir()
	binDir := t.TempDir()
	hardenedServerFallbackDir = fallbackDir

	if err := core.WritePrivateJSON(filepath.Join(fallbackDir, serverConfigFile), serverConfig{
		Version:    1,
		Hardened:   true,
		Listen:     fixture.Listener.Addr().String(),
		DataDir:    fallbackDir,
		BinaryPath: filepath.Join(binDir, "fased-app"),
	}); err != nil {
		t.Fatal(err)
	}

	before, after, rollback := buildSelfUpdateLifecycleHooks(sudoRootDir, binDir, false)
	if before == nil || after == nil || rollback == nil {
		t.Fatalf("expected sudo data-dir fallback to find hardened server-config.json in %s", fallbackDir)
	}

	// A failed app activation can leave the candidate signer running.
	oldCtl, oldProbe := serverSystemctlSystem, serverHardenedHealthProbe
	t.Cleanup(func() { serverSystemctlSystem, serverHardenedHealthProbe = oldCtl, oldProbe })
	var calls []string
	serverSystemctlSystem = func(_ context.Context, args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	serverHardenedHealthProbe = func(context.Context, string, time.Duration) error {
		calls = append(calls, "health")
		return nil
	}
	if ok, err := before(t.Context()); err != nil || !ok {
		t.Fatalf("preflight: %v", err)
	}
	calls = nil
	if err := rollback(t.Context(), false); err != nil || len(calls) != 0 {
		t.Fatalf("stopped server changed during recovery: %v %v", calls, err)
	}
	if err := rollback(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, ","); got != "stop fased-app.service,stop fased-signer.service,start fased-signer.service,start fased-app.service,health" {
		t.Fatalf("rollback must replace both running processes before readiness: %s", got)
	}

	// Symlinked targetDir resolves to BinaryPath dir; validHardenedConfigStats allows 0750/0640 and rejects world/group-write.
	symlinkBinDir := filepath.Join(t.TempDir(), "bin-link")
	if err := os.Symlink(binDir, symlinkBinDir); err != nil {
		t.Fatal(err)
	}
	before2, after2, rollback2 := buildSelfUpdateLifecycleHooks(sudoRootDir, symlinkBinDir, false)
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

func TestHardenedSecurityBoundedReadsTriggerUnlinkAndMiningWait(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. readRegularNoFollowBounded rejects symlinks and oversized files.
	target := filepath.Join(dir, "real.json")
	if err := os.WriteFile(target, []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, sym); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readRegularNoFollowBounded(sym, 64*1024); err == nil {
		t.Fatal("expected readRegularNoFollowBounded to reject symlink")
	}
	bigFile := filepath.Join(dir, "big.json")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte("a"), 128), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readRegularNoFollowBounded(bigFile, 64); err == nil {
		t.Fatal("expected readRegularNoFollowBounded to reject oversized file")
	}

	// 2. selfUpdateCLICommand unlinks symlink trigger file instead of leaving spin-loop trigger behind.
	if runtime.GOOS != "windows" {
		trigLink := filepath.Join(dir, "update-request.json")
		if err := os.Symlink(target, trigLink); err != nil {
			t.Fatal(err)
		}
		prevKey := update.ManifestPubKeyHex
		update.ManifestPubKeyHex = ""
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		var out, errOut bytes.Buffer
		err := selfUpdateCLICommand([]string{
			"--pubkey-hex", hex.EncodeToString(pub),
			"--target-dir", dir,
			"--data-dir", dir,
			"--trigger-file", trigLink,
		}, &out, &errOut)
		update.ManifestPubKeyHex = prevKey
		if err == nil || !strings.Contains(err.Error(), "non-regular trigger file") {
			t.Fatalf("expected non-regular trigger error, got %v", err)
		}
		if _, statErr := os.Lstat(trigLink); !os.IsNotExist(statErr) {
			t.Fatalf("expected bad symlink trigger file to be unlinked, got %v", statErr)
		}
	}

	// 3. waitForServerRestartReady defers cleanly when /api/v1/health reports inFlightMining=true.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","inFlightMining":true}`))
	}))
	defer srv.Close()
	listenAddr := strings.TrimPrefix(srv.URL, "http://")
	if _, err := waitForServerRestartReady(t.Context(), listenAddr, 100*time.Millisecond); err == nil || !strings.Contains(err.Error(), "mining transaction in flight") {
		t.Fatalf("expected mining deferral error, got %v", err)
	}

	// 4. writeExternalUpdateStatus writes atomic 0600 JSON.
	statusOut := filepath.Join(dir, "priv-status", "update-status.json")
	writeExternalUpdateStatus(statusOut, core.SelfUpdateStatusView{CanApply: true, Phase: "up_to_date", CurrentVersion: "0.7.4"})
	if info, err := os.Lstat(statusOut); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 update-status.json, err=%v info=%v", err, info)
	}

	// 5. externalAutoCheckRecentlyChecked prevents redundant hourly GitHub calls within 5h45m of up_to_date.
	now := time.Now().UTC()
	writeExternalUpdateStatus(statusOut, core.SelfUpdateStatusView{
		CanApply:       true,
		Phase:          "up_to_date",
		CurrentVersion: "0.7.6",
		LastCheckedAt:  now.Add(-2 * time.Hour).UnixMilli(),
	})
	if !externalAutoCheckRecentlyChecked(statusOut, now) {
		t.Fatal("expected recent up_to_date status (2h ago) to skip redundant check")
	}
	if externalAutoCheckRecentlyChecked(statusOut, now.Add(4*time.Hour)) {
		t.Fatal("expected 6h-old up_to_date status to allow fresh check")
	}
	writeExternalUpdateStatus(statusOut, core.SelfUpdateStatusView{
		CanApply:       true,
		Phase:          "error",
		CurrentVersion: "0.7.6",
		LastCheckedAt:  now.Add(-1 * time.Hour).UnixMilli(),
	})
	if externalAutoCheckRecentlyChecked(statusOut, now) {
		t.Fatal("expected error status not to suppress next retry")
	}
}

func TestDistributionRollbackBindsPendingGeneration(t *testing.T) {
	for _, mode := range []string{"missing", "modified", "wrong-version", "verified", "old-reader", "protected-signer", "paired"} {
		t.Run(mode, func(t *testing.T) {
			dir, data := t.TempDir(), t.TempDir()
			if err := os.Chmod(data, 0700); err != nil {
				t.Fatal(err)
			}
			name := "fased-app"
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			dst := filepath.Join(dir, name)
			write := func(file, body string) {
				if err := os.WriteFile(file, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write(dst, "current")
			write(dst+".prev", "old")
			version := core.Version
			if mode == "wrong-version" {
				version += "-unrelated"
			}
			digest := sha256.Sum256([]byte("old"))
			record := filepath.Join(data, "update-pending.json")
			previous := "0.1.0"
			switch mode {
			case "paired":
				previous = core.Version
				write(filepath.Join(data, "paper.authority"), "/controlled/epoch\n")
				if err := os.Chmod(filepath.Join(data, "paper.authority"), 0600); err != nil {
					t.Fatal(err)
				}
			case "old-reader":
				previous = "0.1.10"
				write(filepath.Join(data, "core.sqlite"), "current")
			case "protected-signer":
				if runtime.GOOS != "linux" {
					t.Skip("Linux protected profile")
				}
				previous = "0.7.6"
				vault := filepath.Join(data, "signer-vault")
				if err := os.Mkdir(vault, 0700); err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(vault, "signer-master.key.sealed"), "protected")
			}
			if mode != "missing" {
				raw, _ := json.Marshal(map[string]any{"targetVersion": version, "previousVersion": previous, "previousMiningPair": map[string]string{name: hex.EncodeToString(digest[:])}})
				write(record, string(raw))
			}
			if mode == "modified" {
				write(dst+".prev", "other")
			}
			var out bytes.Buffer
			err := rollbackCLICommand([]string{"--data-dir", data, "--target-dir", dir, "--no-restart"}, &out, &out)
			got, readErr := os.ReadFile(dst)
			if mode == "verified" {
				if err != nil || readErr != nil || string(got) != "old" {
					t.Fatalf("valid rollback failed: %v %v", err, readErr)
				}
			} else if err == nil || readErr != nil || string(got) != "current" {
				t.Errorf("unverified rollback replaced current binary: %v %v", err, readErr)
			}
		})
	}
}

func TestManagedUpdateRejectsUnknownService(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux user service manager")
	}
	root, data := t.TempDir(), t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "absent"))
	files := map[string]string{}
	for _, name := range []string{"fased-app", "fased-app.service"} {
		body := []byte("test-" + name)
		if err := os.WriteFile(filepath.Join(root, name), body, 0700); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		files[name] = hex.EncodeToString(sum[:])
	}
	receipt := filepath.Join(root, "install.json")
	m := localinstall.Manifest{Schema: 1, Root: root, Data: data, Phase: "ready", Version: "0.7.4", Files: files}
	for _, phase := range []string{"ready", "removing", "invalid"} {
		t.Run(phase, func(t *testing.T) {
			m.Phase = phase
			if err := core.WritePrivateJSON(receipt, m); err != nil {
				t.Fatal(err)
			}
			before, _, _ := buildSelfUpdateLifecycleHooks(data, root, false)
			if before == nil {
				t.Fatal("managed target treated as unmanaged")
			}
			if running, err := before(t.Context()); err == nil || running {
				t.Fatalf("swap allowed while status unknown: %v, %v", running, err)
			}
		})
	}
}

func TestN3DurableConsumption(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	req, status := filepath.Join(dir, "request.json"), filepath.Join(dir, "status.json")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	prev := update.ManifestPubKeyHex
	update.ManifestPubKeyHex = ""
	defer func() { update.ManifestPubKeyHex = prev }()
	run := func() error {
		var out bytes.Buffer
		return selfUpdateCLICommand([]string{"--pubkey-hex", hex.EncodeToString(pub), "--target-dir", dir, "--data-dir", dir, "--trigger-file", req, "--status-file", status, "--respect-policy", "--from-archive", filepath.Join(dir, "absent")}, &out, &out)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(core.WritePrivateJSON(req, map[string]any{"requestId": "attempt-one", "lastAttemptAt": time.Now().UnixMilli()}))
	check(os.Mkdir(req+".ack", 0700))
	if err := run(); err == nil {
		t.Error("ack failure ignored")
	}
	if _, err := os.Stat(req); err != nil {
		t.Fatal("lost request before acknowledgement")
	}
	check(os.Remove(req + ".ack"))
	check(os.Mkdir(status, 0700))
	if err := run(); err == nil {
		t.Fatal("publication failure ignored")
	}
	if _, err := os.Stat(req + ".ack"); err != nil {
		t.Fatal("lost ack after publication failure")
	}
	check(os.Remove(status))
	check(run())
	if _, err := os.Stat(status); !os.IsNotExist(err) {
		t.Fatal("ack replayed")
	}
	check(core.WritePrivateJSON(req, map[string]any{"requestId": "attempt-two", "lastAttemptAt": time.Now().UnixMilli()}))
	if err := run(); err == nil {
		t.Fatal("missing archive accepted")
	}
	raw, err := core.ReadPrivateFile(status)
	check(err)
	var result struct{ RequestID, Phase string }
	check(json.Unmarshal(raw, &result))
	if result.RequestID != "attempt-two" || result.Phase != "error" {
		t.Fatalf("uncorrelated terminal %+v", result)
	}
	if _, err := os.Stat(req + ".ack"); !os.IsNotExist(err) {
		t.Fatal("ack retained after terminal")
	}
}

func TestProtectedLocalRecoveryHealth(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux Local")
	}
	dir := shortFixtureDir(t, "rb-")
	srv, err := core.Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	defer srv.Close(context.Background())
	if err := waitForHealthyCore(t.Context(), dir, 3*time.Second, core.Version, false, ""); err != nil {
		t.Fatal(err)
	}
	if err := waitForHealthyCore(t.Context(), dir, time.Second, "wrong-generation", false, ""); err == nil {
		t.Fatal("accepted the rejected Core generation")
	}
	if err := waitForHealthyCore(t.Context(), dir, 400*time.Millisecond, core.Version, true, ""); !errors.Is(err, errLocalSignerOffline) {
		t.Fatalf("Core alone passed protected recovery: %v", err)
	}
}

func TestRestoredLocalRestart(t *testing.T) {
	for _, tc := range []struct {
		first, second error
		calls         int
	}{
		{nil, nil, 1},
		{errors.New("stop refused"), nil, 1},
		{fmt.Errorf("restart: %w", errLocalSignerOffline), nil, 2},
		{errLocalSignerOffline, errLocalSignerOffline, 2},
	} {
		calls := 0
		err := restartRestoredLocal(t.Context(), func(context.Context) error {
			calls++
			if calls == 1 {
				return tc.first
			}
			return tc.second
		})
		want := tc.first
		if tc.calls == 2 {
			want = tc.second
		}
		if calls != tc.calls || err != want {
			t.Fatalf("calls %d, error %v", calls, err)
		}
	}
}

func TestCoreReviewDoctorAndRestartProbe(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Local Linux")
	}
	dir := shortFixtureDir(t, "doc-")
	srv, err := core.Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	defer srv.Close(context.Background())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	if err := os.WriteFile(filepath.Join(home, "fased"), []byte("foreign"), 0700); err != nil {
		t.Fatal(err)
	}
	apps := filepath.Join(home, ".local", "share", "applications")
	if err := os.MkdirAll(apps, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"org.fased.app.desktop", "org.fased.other.desktop"} {
		if err := os.WriteFile(filepath.Join(apps, name), []byte("[Desktop Entry]\nName=Fased\nExec=/opt/fased\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Old endpoint descriptors have no PID. Match the process serving
	// the probe, independent of any PID claimed in the file.
	path := filepath.Join(dir, "endpoint.json")
	data, err := core.ReadPrivateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var endpoint map[string]any
	if err = json.Unmarshal(data, &endpoint); err != nil {
		t.Fatal(err)
	}
	delete(endpoint, "pid")
	if err = core.WritePrivateJSON(path, endpoint); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := doctorCommand([]string{"--data-dir", dir, "--json"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var info struct {
		Installation struct {
			CLIConflict, RunningEngineMatch     bool
			DesktopLaunchers                    int
			Engine, UpdateOwner, RunningVersion string
		}
	}
	if err = json.Unmarshal(out.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	i := info.Installation
	if !i.RunningEngineMatch && runtime.GOOS == "linux" || !i.CLIConflict || i.DesktopLaunchers < 2 || i.Engine == "" || i.UpdateOwner == "" || i.RunningVersion != core.Version {
		t.Errorf("missing installation identity: %+v", i)
	}
	c, err := core.NewClient(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, probe := range []bool{false, true} {
		var h core.Health
		path := "/api/v1/health"
		if probe {
			path += "?restart=check"
		}
		if err := c.Do(t.Context(), http.MethodGet, path, nil, &h); err != nil {
			t.Fatal(err)
		}
		if _, ok := h.Capabilities["restartReady"]; ok != probe || probe && !h.Capabilities["restartReady"] {
			t.Errorf("restart probe=%v: %+v", probe, h.Capabilities)
		}
	}
}

func TestCoreReviewMissingRestartEvidence(t *testing.T) {
	for _, body := range []string{`{"status":"ok"}`, `{"status":"ok","instanceId":"x","version":"1","capabilities":{"restartReady":false}}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
		_, err := waitForServerRestartReady(t.Context(), strings.TrimPrefix(srv.URL, "http://"), time.Millisecond*40)
		srv.Close()
		if err == nil {
			t.Error("unknown or held activity admitted")
		}
	}
}

func TestCoreReviewRestartContinuity(t *testing.T) {
	h := core.Health{Status: "ok", InstanceID: "previous", Version: "0.7.7", Capabilities: map[string]bool{"restartReady": true}}
	if matchRestart(h, "other", "0.7.7", false) == nil || matchRestart(h, "previous", "0.7.8", false) == nil || matchRestart(h, "previous", "0.7.7", true) == nil {
		t.Fatal("restart accepted a different instance, version or missing protection")
	}
	h.Capabilities["protectedSigner"] = true
	if err := matchRestart(h, "previous", "v0.7.7", true); err != nil {
		t.Fatal(err)
	}
}

func TestCoreMaintenanceLease(t *testing.T) {
	dir := shortFixtureDir(t, "hold-")
	srv, err := core.Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	defer srv.Close(context.Background())
	c, err := core.NewClient(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	post := func(client *http.Client, id string) *http.Response {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, c.Endpoint.URL+"/api/v1/health?restart=hold", nil)
		req.Header.Set("X-Fased-Instance", id)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	for _, tc := range []struct {
		client *http.Client
		id     string
	}{{http.DefaultClient, c.Endpoint.InstanceID}, {c.HTTP, "different"}} {
		r := post(tc.client, tc.id)
		r.Body.Close()
		if r.StatusCode == 200 {
			t.Fatal("untrusted maintenance")
		}
	}
	r := post(c.HTTP, c.Endpoint.InstanceID)
	defer r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("maintenance handshake: %s", r.Status)
	}
	if err := c.Do(t.Context(), "GET", "/api/v1/health", nil, nil); err == nil {
		t.Fatal("admitted during drain")
	}
	r.Body.Close()
	deadline := time.Now().Add(time.Second)
	for c.Do(t.Context(), "GET", "/api/v1/health", nil, nil) != nil {
		if time.Now().After(deadline) {
			t.Fatal("abandoned maintenance did not release")
		}
		time.Sleep(time.Millisecond * 5)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	h, stopped, err := stopReadyCore(ctx, dir, "", false, func() error {
		if err := c.Do(ctx, http.MethodGet, "/api/v1/health", nil, nil); err == nil {
			t.Fatal("admitted work before stop")
		}
		return srv.Close(ctx)
	})
	if err != nil || !stopped || h.InstanceID != c.Endpoint.InstanceID {
		t.Fatalf("held shutdown stopped=%t err=%v", stopped, err)
	}
}
