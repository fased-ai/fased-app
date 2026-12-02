package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestSprint6CSelfUpdateCLIEd25519TarGzAndWindowsZip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tarPayload := buildTestTarGz(t, map[string][]byte{
		"fased-app-linux-amd64/fased-app":    []byte("new-linux-app-v0.6.0"),
		"fased-app-linux-amd64/fased-signer": []byte("new-linux-signer-v0.6.0"),
	})
	zipPayload := buildTestZip(t, map[string][]byte{
		"fased-app-windows-amd64/fased-app.exe":    []byte("new-win-app-v0.6.0"),
		"fased-app-windows-amd64/fased-signer.exe": []byte("new-win-signer-v0.6.0"),
	})
	tarAsset := "fased-cli-0.6.0-linux-amd64.tar.gz"
	zipAsset := "fased-cli-0.6.0-windows-amd64.zip"
	sums := []byte(fmt.Sprintf("%s  %s\n%s  %s\n", shaHex(tarPayload), tarAsset, shaHex(zipPayload), zipAsset))
	tag := "v0.6.0-desktop"
	baseURL := desktopReleaseDownloadBase + tag + "/"
	manifest := DesktopManifest{
		SchemaVersion: 1,
		Version:       "0.6.0",
		ReleaseTag:    tag,
		Source:        strings.Repeat("a", 40),
		Signed:        true,
		Assets: map[string]DesktopAsset{
			tarAsset: {
				URL: baseURL + tarAsset, SHA256: shaHex(tarPayload), Bytes: int64(len(tarPayload)), OS: "linux", Arch: "amd64", Kind: "cli",
			},
			zipAsset: {
				URL: baseURL + zipAsset, SHA256: shaHex(zipPayload), Bytes: int64(len(zipPayload)), OS: "windows", Arch: "amd64", Kind: "cli",
			},
			"SHA256SUMS.txt": {
				URL: baseURL + "SHA256SUMS.txt", SHA256: shaHex(sums), Bytes: int64(len(sums)), OS: "all", Arch: "all", Kind: "checksums",
			},
		},
	}
	rawManifest, _ := json.Marshal(manifest)
	sigB64 := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, rawManifest))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/desktop-release-manifest.json":
			_, _ = w.Write(rawManifest)
		case "/desktop-release-manifest.json.sig":
			_, _ = w.Write([]byte(sigB64))
		case "/SHA256SUMS.txt":
			_, _ = w.Write(sums)
		case "/" + tarAsset:
			_, _ = w.Write(tarPayload)
		case "/" + zipAsset:
			_, _ = w.Write(zipPayload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Linux tar.gz self-update with valid Ed25519 signature swaps both fased-app and fased-signer.
	linuxDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(linuxDir, "fased-app"), []byte("old-app"), 0o755)
	res, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:   "0.5.1",
		TargetDir:        linuxDir,
		GOOS:             "linux",
		GOARCH:           "amd64",
		ManifestURL:      srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   pub,
		HTTPClient:       srv.Client(),
		AllowCustomHosts: true,
	})
	if err != nil {
		t.Fatalf("SelfUpdateCLI(linux): %v", err)
	}
	if !res.Applied || !res.SignatureOK || res.LatestVersion != "0.6.0" || len(res.UpdatedBinaries) != 2 {
		t.Fatalf("unexpected linux self-update result: %+v", res)
	}
	gotApp, _ := os.ReadFile(filepath.Join(linuxDir, "fased-app"))
	gotSig, _ := os.ReadFile(filepath.Join(linuxDir, "fased-signer"))
	if string(gotApp) != "new-linux-app-v0.6.0" || string(gotSig) != "new-linux-signer-v0.6.0" {
		t.Fatalf("unexpected swapped binaries: app=%q signer=%q", gotApp, gotSig)
	}

	// 2. Windows zip self-update swaps fased-app.exe and fased-signer.exe via .old rename pattern.
	winDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(winDir, "fased-app.exe"), []byte("old-win-app"), 0o755)
	winRes, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:   "0.5.1",
		TargetDir:        winDir,
		GOOS:             "windows",
		GOARCH:           "amd64",
		ManifestURL:      srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   pub,
		HTTPClient:       srv.Client(),
		AllowCustomHosts: true,
	})
	if err != nil || !winRes.Applied || len(winRes.UpdatedBinaries) != 2 {
		t.Fatalf("SelfUpdateCLI(windows): res=%+v err=%v", winRes, err)
	}
	gotWinApp, _ := os.ReadFile(filepath.Join(winDir, "fased-app.exe"))
	if string(gotWinApp) != "new-win-app-v0.6.0" {
		t.Fatalf("unexpected swapped windows binary: %q", gotWinApp)
	}

	// 3. Wrong Ed25519 key MUST fail closed!
	wrongPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := SelfUpdateCLI(ctx, CLISelfUpdateOptions{
		CurrentVersion:   "0.5.1",
		TargetDir:        t.TempDir(),
		GOOS:             "linux",
		GOARCH:           "amd64",
		ManifestURL:      srv.URL + "/desktop-release-manifest.json",
		ManifestPubKey:   wrongPub,
		HTTPClient:       srv.Client(),
		AllowCustomHosts: true,
	}); err == nil || !strings.Contains(err.Error(), "Ed25519 signature verification failed") {
		t.Fatalf("expected Ed25519 signature rejection, got %v", err)
	}

	// 4. Path traversal archive MUST fail closed!
	evilTar := buildTestTarGz(t, map[string][]byte{"../../evil/fased-app": []byte("pwn")})
	if _, err := extractBinariesFromTarGz(evilTar, map[string]bool{"fased-app": true}); err == nil || !strings.Contains(err.Error(), "path traversal") {
		t.Fatalf("expected tar-slip rejection, got %v", err)
	}
}
