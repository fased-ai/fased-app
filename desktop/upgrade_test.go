package main

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/bundle"
	"github.com/fased-ai/fased-app/internal/localinstall"
)

func TestShouldAutoUpgradeDesktopBundle(t *testing.T) {
	t.Parallel()
	engineName := localinstall.EngineName()
	installed := localinstall.Manifest{
		Version: "0.5.1",
		Files: map[string]string{
			engineName: "aaaa",
		},
	}

	// Signed upgrade advances cleanly.
	signedUpgrade := bundle.Manifest{
		Desktop:             true,
		UnsignedEngineering: false,
		Version:             "0.6.0",
		Files: map[string]bundle.File{
			engineName: {SHA256: "bbbb"},
		},
	}
	if !shouldAutoUpgradeDesktopBundle(installed, signedUpgrade) {
		t.Fatal("expected signed desktop bundle upgrade to be admitted")
	}

	// Unsigned engineering package ALSO upgrades once bundle.Verify succeeds.
	unsignedUpgrade := bundle.Manifest{
		Desktop:             true,
		UnsignedEngineering: true,
		Version:             "0.6.0",
		Files: map[string]bundle.File{
			engineName: {SHA256: "cccc"},
		},
	}
	if !shouldAutoUpgradeDesktopBundle(installed, unsignedUpgrade) {
		t.Fatal("expected UnsignedEngineering desktop bundle upgrade to be admitted")
	}

	// Identical engine digest is skipped.
	sameDigest := unsignedUpgrade
	sameDigest.Files = map[string]bundle.File{engineName: {SHA256: "aaaa"}}
	if shouldAutoUpgradeDesktopBundle(installed, sameDigest) {
		t.Fatal("expected identical digest bundle to be skipped")
	}

	// Non-desktop bundle is skipped.
	nonDesktop := unsignedUpgrade
	nonDesktop.Desktop = false
	if shouldAutoUpgradeDesktopBundle(installed, nonDesktop) {
		t.Fatal("expected non-desktop bundle to be refused")
	}

	// Semver downgrade is refused even when digest differs.
	downgrade := unsignedUpgrade
	downgrade.Version = "0.5.0"
	if shouldAutoUpgradeDesktopBundle(installed, downgrade) {
		t.Fatal("expected semver downgrade to be refused")
	}
}
