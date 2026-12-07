package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestTermWizardExtractURLAndPlainRendering(t *testing.T) {
	t.Parallel()

	sample := "\nTo authenticate, visit:\n\n\thttps://login.tailscale.com/a/g27cd33cb2619b29b\n\n"
	got := extractTailscaleAuthURL(sample)
	if got != "https://login.tailscale.com/a/g27cd33cb2619b29b" {
		t.Fatalf("extractTailscaleAuthURL = %q", got)
	}
	if extractTailscaleAuthURL("no link here https://example.com") != "" {
		t.Fatal("expected non-tailscale URL to return empty")
	}

	var buf bytes.Buffer
	w := newTermWizard(&buf)
	if w.color {
		t.Fatal("bytes.Buffer wizard must disable ANSI escapes")
	}
	w.Banner("SERVER WIZARD", "Hardened 24/7", "0.7.5")
	w.StepOK(1, 6, "Installed Fased Core")
	w.ActionBox("ACTION REQUIRED", []string{"Open:", "https://login.tailscale.com/a/abc"})
	w.SummaryCard("FASED IS READY & LOCKED DOWN", []wizardSection{
		{Heading: "WHAT HAPPENS NEXT", Lines: []string{"1. Open link", "2. Set Owner Password"}},
	})

	rendered := buf.String()
	for _, want := range []string{
		"SERVER WIZARD",
		"v0.7.5",
		"[1/6] ✓ Installed Fased Core",
		"ACTION REQUIRED",
		"https://login.tailscale.com/a/abc",
		"FASED IS READY & LOCKED DOWN",
		"WHAT HAPPENS NEXT",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered wizard missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "\033[") {
		t.Fatalf("non-TTY buffer output must not contain ANSI escapes:\n%q", rendered)
	}
}
