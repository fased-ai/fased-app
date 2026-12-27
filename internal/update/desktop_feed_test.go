package update

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func desktopManifestFixture() DesktopManifest {
	return DesktopManifest{
		SchemaVersion: 1,
		Version:       "0.1.37",
		ReleaseTag:    "v0.1.37-desktop",
		Source:        strings.Repeat("a", 40),
		Signed:        false,
		Assets: map[string]DesktopAsset{
			"fased-app-0.1.37-linux-amd64.AppImage": {
				URL:    "https://github.com/fased-ai/fased-app/releases/download/v0.1.37-desktop/fased-app-0.1.37-linux-amd64.AppImage",
				SHA256: strings.Repeat("b", 64),
				Bytes:  55966200,
				OS:     "linux",
				Arch:   "amd64",
				Kind:   "desktop",
			},
			"SHA256SUMS.txt": {
				URL:    "https://github.com/fased-ai/fased-app/releases/download/v0.1.37-desktop/SHA256SUMS.txt",
				SHA256: strings.Repeat("c", 64),
				Bytes:  1400,
				OS:     "all",
				Arch:   "all",
				Kind:   "checksums",
			},
		},
	}
}

func TestParseDesktopManifestValidAndUpdateComparison(t *testing.T) {
	t.Parallel()
	want := desktopManifestFixture()
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDesktopManifest(raw)
	if err != nil {
		t.Fatalf("ParseDesktopManifest rejected valid manifest: %v", err)
	}
	if got.Version != want.Version || got.ReleaseTag != want.ReleaseTag || len(got.Assets) != 2 {
		t.Fatalf("unexpected parsed manifest: %+v", got)
	}
	for _, tc := range []struct {
		current string
		newer   bool
	}{
		{"0.1.36", true},
		{"v0.1.36-desktop", true},
		{"0.1.37", false},
		{"v0.1.37-desktop", false},
		{"0.1.38", false},
		{"0.2.0", false},
	} {
		avail, err := DesktopUpdateAvailable(tc.current, got)
		if err != nil || avail != tc.newer {
			t.Fatalf("DesktopUpdateAvailable(%q) = (%v, %v), want (%v, nil)", tc.current, avail, err, tc.newer)
		}
	}
}

func TestParseDesktopManifestRejectsTamperingAndAmbiguity(t *testing.T) {
	t.Parallel()
	base := desktopManifestFixture()
	validRaw, _ := json.Marshal(base)

	badMutations := []struct {
		name   string
		mutate func(*DesktopManifest)
	}{
		{"wrong schemaVersion", func(m *DesktopManifest) { m.SchemaVersion = 2 }},
		{"bad semver", func(m *DesktopManifest) { m.Version = "0.01.37"; m.ReleaseTag = "v0.01.37-desktop" }},
		{"mismatched releaseTag", func(m *DesktopManifest) { m.ReleaseTag = "v0.1.37" }},
		{"bad source commit", func(m *DesktopManifest) { m.Source = "not-a-commit" }},
		{"empty assets", func(m *DesktopManifest) { m.Assets = map[string]DesktopAsset{} }},
		{"too many assets", func(m *DesktopManifest) {
			for i := 0; i <= MaxDesktopAssets; i++ {
				name := string(rune('a'+i%26)) + "-" + string(rune('0'+i/26)) + ".tar.gz"
				m.Assets[name] = DesktopAsset{
					URL:    desktopReleaseDownloadBase + m.ReleaseTag + "/" + name,
					SHA256: strings.Repeat("d", 64),
					Bytes:  1024,
					OS:     "linux",
					Arch:   "amd64",
					Kind:   "cli",
				}
			}
		}},
		{"url host tampering", func(m *DesktopManifest) {
			a := m.Assets["fased-app-0.1.37-linux-amd64.AppImage"]
			a.URL = "https://evil.example/fased-app-0.1.37-linux-amd64.AppImage"
			m.Assets["fased-app-0.1.37-linux-amd64.AppImage"] = a
		}},
		{"path traversal name", func(m *DesktopManifest) {
			a := m.Assets["SHA256SUMS.txt"]
			delete(m.Assets, "SHA256SUMS.txt")
			m.Assets["../evil"] = a
		}},
		{"bad sha256", func(m *DesktopManifest) {
			a := m.Assets["SHA256SUMS.txt"]
			a.SHA256 = strings.Repeat("Z", 64)
			m.Assets["SHA256SUMS.txt"] = a
		}},
		{"zero bytes", func(m *DesktopManifest) {
			a := m.Assets["SHA256SUMS.txt"]
			a.Bytes = 0
			m.Assets["SHA256SUMS.txt"] = a
		}},
	}
	for _, tc := range badMutations {
		m := desktopManifestFixture()
		tc.mutate(&m)
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseDesktopManifest(raw); err == nil {
			t.Fatalf("%s unexpectedly accepted", tc.name)
		}
	}

	unknownField := bytes.Replace(validRaw, []byte(`"signed":false`), []byte(`"signed":false,"extra":1`), 1)
	if _, err := ParseDesktopManifest(unknownField); err == nil {
		t.Fatal("unknown field accepted")
	}
	oversized := append(bytes.Repeat([]byte(" "), MaxDesktopDocument), validRaw...)
	if _, err := ParseDesktopManifest(oversized); err == nil {
		t.Fatal("oversized manifest accepted")
	}
}

func TestParseDesktopManifestSigningByPlatformPreservesFalseFields(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"schemaVersion": 1,
		"version": "0.2.5",
		"releaseTag": "v0.2.5-desktop",
		"source": "` + strings.Repeat("a", 40) + `",
		"signed": false,
		"signingByPlatform": {
			"darwin": { "signed": false, "notarized": false },
			"windows": { "signed": false },
			"linux": { "signed": false, "attested": true }
		},
		"assets": {
			"SHA256SUMS.txt": {
				"url": "https://github.com/fased-ai/fased-app/releases/download/v0.2.5-desktop/SHA256SUMS.txt",
				"sha256": "` + strings.Repeat("c", 64) + `",
				"bytes": 1400,
				"os": "all",
				"arch": "all",
				"kind": "checksums"
			}
		}
	}`)
	got, err := ParseDesktopManifest(raw)
	if err != nil {
		t.Fatalf("ParseDesktopManifest rejected signingByPlatform with explicit false fields: %v", err)
	}
	if got.SigningByPlatform["darwin"].Notarized == nil || *got.SigningByPlatform["darwin"].Notarized {
		t.Fatalf("expected darwin.notarized=false, got %+v", got.SigningByPlatform["darwin"])
	}
	if got.SigningByPlatform["windows"].Notarized != nil || got.SigningByPlatform["windows"].Attested != nil {
		t.Fatalf("expected omitted optional fields on windows, got %+v", got.SigningByPlatform["windows"])
	}
	if got.SigningByPlatform["linux"].Attested == nil || !*got.SigningByPlatform["linux"].Attested {
		t.Fatalf("expected linux.attested=true, got %+v", got.SigningByPlatform["linux"])
	}

	falseAttested := bytes.Replace(raw, []byte(`"attested": true`), []byte(`"attested": false`), 1)
	gotFalse, err := ParseDesktopManifest(falseAttested)
	if err != nil {
		t.Fatalf("ParseDesktopManifest rejected attested=false: %v", err)
	}
	if gotFalse.SigningByPlatform["linux"].Attested == nil || *gotFalse.SigningByPlatform["linux"].Attested {
		t.Fatalf("expected linux.attested=false, got %+v", gotFalse.SigningByPlatform["linux"])
	}

	canonicalRaw := bytes.ReplaceAll(raw, []byte("v0.2.5-desktop"), []byte("v0.2.5"))
	canonicalGot, err := ParseDesktopManifest(canonicalRaw)
	if err != nil {
		t.Fatalf("ParseDesktopManifest rejected canonical v0.2.5 releaseTag: %v", err)
	}
	avail, err := DesktopUpdateAvailable("0.2.4", canonicalGot)
	if err != nil || !avail {
		t.Fatalf("DesktopUpdateAvailable failed on canonical v0.2.5 manifest: avail=%v err=%v", avail, err)
	}
}

func TestParseVerifiedDesktopManifestFailClosedInReleaseBuild(t *testing.T) {
	orig := onchain.FasedReleaseBuild
	onchain.FasedReleaseBuild = "true"
	t.Cleanup(func() { onchain.FasedReleaseBuild = orig })

	if !RequireManifestSignature() {
		t.Fatal("expected RequireManifestSignature() == true in release build")
	}
	raw, err := json.Marshal(desktopManifestFixture())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseVerifiedDesktopManifest(raw, nil, nil); err == nil {
		t.Fatal("expected ParseVerifiedDesktopManifest to fail closed without key/signature in release build")
	}
}

func releaseDoc(t *testing.T) map[string]any {
	t.Helper()
	raw, err := json.Marshal(desktopManifestFixture())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestSignedManifestFreshnessAndPinReplacement(t *testing.T) {
	old, oldKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	next, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for _, tc := range []struct {
		label      string
		start, end int64
		allow      bool
	}{
		{"current", now - 60, now + 3600, true}, {"expired", now - 120, now - 60, false}, {"future", now + 600, now + 3600, false}, {"undated", 0, 0, false}, {"incomplete", 0, now + 500, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			doc := releaseDoc(t)
			if tc.start != 0 {
				doc["issuedAt"] = tc.start
			}
			if tc.end != 0 {
				doc["expiresAt"] = tc.end
			}
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			sig := ed25519.Sign(key, raw)
			_, err = ParseVerifiedDesktopManifest(raw, sig, next)
			if (err == nil) != tc.allow {
				t.Fatalf("expected accepted=%v, got %v", tc.allow, err)
			}
			if !tc.allow {
				return
			}
			oldSig := ed25519.Sign(oldKey, raw)
			if _, err = ParseVerifiedDesktopManifest(raw, oldSig, old); err != nil {
				t.Fatal(err)
			}
			if _, err = ParseVerifiedDesktopManifest(raw, oldSig, next); err == nil {
				t.Fatal("retired key accepted with replacement pin")
			}
			if _, err = ParseVerifiedDesktopManifest(raw, sig, old); err == nil {
				t.Fatal("unknown successor accepted")
			}
		})
	}
}

func TestDesktopManifestRPMInventory(t *testing.T) {
	const certificate = "fased-rpm-signing-key.asc"
	for _, tc := range []struct {
		label    string
		fp       any
		cert, ok bool
	}{
		{"unsigned", nil, false, true}, {"signed", strings.Repeat("A", 40), true, true}, {"missing-key", strings.Repeat("B", 40), false, false}, {"unbound", nil, true, false}, {"invalid", "short", true, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			doc := releaseDoc(t)
			linux := map[string]any{"signed": false, "attested": true}
			if tc.fp != nil {
				linux["rpmSigner"] = tc.fp
			}
			doc["signingByPlatform"] = map[string]any{"linux": linux}
			if tc.cert {
				doc["assets"].(map[string]any)[certificate] = DesktopAsset{URL: desktopReleaseDownloadBase + desktopManifestFixture().ReleaseTag + "/" + certificate, SHA256: strings.Repeat("a", 64), Bytes: 40, OS: "linux", Arch: "all", Kind: "signing-key"}
			}
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := ParseDesktopManifest(raw)
			if (err == nil) != tc.ok {
				t.Fatalf("expected accepted=%v, got %v", tc.ok, err)
			}
			if err == nil && slices.Contains(parsed.AssetsFor("linux", "amd64"), certificate) {
				t.Error("certificate shown as application download")
			}
		})
	}
}

func TestDesktopManifestDarwinMatchesInstaller(t *testing.T) {
	m := desktopManifestFixture()
	const base = "fased-app-darwin-arm64"
	m.Assets = map[string]DesktopAsset{}
	for _, ext := range []string{".tar.gz", ".zip"} {
		m.Assets[base+ext] = DesktopAsset{Kind: "cli", OS: "darwin", Arch: "arm64"}
		if name, _, err := SelectCLIAsset(m, "darwin", "arm64"); err != nil || name != base+ext {
			t.Fatalf("selected %q, want %s: %v", name, base+ext, err)
		}
	}
}
