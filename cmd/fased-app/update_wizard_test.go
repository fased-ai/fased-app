package main

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/core"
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
