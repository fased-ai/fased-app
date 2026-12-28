package providers

import (
	"context"

	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResearchGoogleIsolation(t *testing.T) {
	for _, host := range []string{"example.com:443", "127.0.0.1:7332", "oauth2.googleapis.com:80", "oauth2.googleapis.com.evil:443", ""} {
		if googleResearchHost(host) {
			t.Fatal(host)
		}
	}
	if !googleResearchHost("oauth2.googleapis.com:443") {
		t.Fatal("provider authentication denied")
	}
	if _, err := googleResearchProfile(t.TempDir()); err == nil {
		t.Fatal("missing official profile")
	}
}

func TestResearchGoogleInstalled(t *testing.T) {
	if os.Getenv("FASED_TEST_GOOGLE_PLAN") != "status" {
		t.Skip("explicit owner metadata check only")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	p, err := googleResearchProfile(filepath.Join(h, ".local/share/fased-app-v2"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err = p.identity(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateGoogleKeyring(t *testing.T) {
	if os.Getenv("FASED_TEST_GOOGLE_PLAN") != "keyring" {
		t.Skip("requires explicit owner consent")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	p, err := googleResearchProfile(filepath.Join(home, ".local/share/fased-app-v2"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, create := range []bool{true, false} {
		stop, err := p.openKeyring(ctx, t.TempDir(), create)
		if err != nil {
			t.Fatal(err)
		}
		stop()
	}
}

func TestPrivateGoogleEnrollment(t *testing.T) {
	if os.Getenv("FASED_TEST_GOOGLE_PLAN") != "enroll" {
		t.Skip("interactive owner sign-in only")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	p, err := googleResearchProfile(filepath.Join(home, ".local/share/fased-app-v2"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	cmd, clean, err := p.command(ctx, "login", "--no-browser")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err = cmd.Run()
	clean()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.identity(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateGoogleDiscovery(t *testing.T) {
	if os.Getenv("FASED_TEST_GOOGLE_PLAN") != "discovery" {
		t.Skip("owner authorized metadata only")
	}
	home, _ := os.UserHomeDir()
	p, err := googleResearchProfile(filepath.Join(home, ".local/share/fased-app-v2"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 24*time.Second)
	defer cancel()
	id, err := p.identity(ctx)
	if err != nil {
		t.Fatal("login unavailable")
	}
	bound, e := os.ReadFile(filepath.Join(filepath.Dir(p.root), "connection"))
	if e != nil || len(bound) != 108 || string(bound[44:]) != id {
		t.Fatal("login identity changed")
	}
	d := discoverGoogleResearch(ctx, filepath.Dir(filepath.Dir(p.root)), id)
	if len(d.models) == 0 {
		t.Fatal("no included models")
	}
}

func TestResearchCatalogSeparateFromChat(t *testing.T) {
	v := AIConnectionView{Ref: "p", Provider: "google", AuthMethod: "cli", LiveCallsEnabled: true}
	v.Catalog.State = "failed"
	v.Capabilities = accountCapabilities(v)
	v.applyResearchModels([]string{"one", "two"}, []string{"two"})
	if v.Capabilities.Chat || v.Capabilities.TaskCandidate || !v.Capabilities.ResearchCandidate || len(v.Catalog.Models) != 0 || !v.researchModel("one") || v.researchModel("two") {
		t.Fatal("wrong task catalog")
	}
	if len(v.ResearchModels) != 2 || !v.ResearchModels[1].Disabled || v.ResearchModels[1].Selectable {
		t.Fatal("disabled research-only model unavailable for re-enabling")
	}
	v.ResearchModels = nil
	v.applyResearchModels([]string{"two"}, []string{"two"})
	if v.Capabilities.ResearchCandidate {
		t.Fatal("all research models disabled")
	}

}

func TestGoogleLoginAccountLookup(t *testing.T) {
	const host = "www.googleapis.com:443"
	if !googleAllowedHost(host, true) || googleAllowedHost(host, false) || googleAllowedHost("www.googleapis.com:80", true) || googleAllowedHost("www.googleapis.com.evil:443", true) {
		t.Fatal("account lookup must be limited to sign-in")
	}
}
