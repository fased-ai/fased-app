//go:build linux

package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

func TestInstalledProviderFixtureNativeFailClosed(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "/not-a-systemd-credential-directory")
	dir := fixtureDir(t)
	s, err := StartInstalledProviderFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if _, ok := s.Store.taskSecrets.(providersecrets.Native); !ok || !s.agentFixture || !s.Store.providerOnlyFixture {
		t.Fatal("installed fixture replaced the Native source or selected a general fixture")
	}
	if s.Store.AI.State.ApiCredentials || s.Store.AI.ProbeTaskSecrets(t.Context()) {
		t.Fatal("provider fixture widened permission or fell back to a test key")
	}
	connection := saveTestConnection(t, s.Store)
	if connection.Ref == "" || connection.OSProtected {
		t.Fatal("missing OS protection unexpectedly marked OSProtected")
	}
	standalone, err := StartAgentFixture(t.Context(), fixtureDir(t), "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer standalone.Close(context.Background())
	if _, ok := standalone.Store.taskSecrets.(fixtureTaskSecrets); !ok || standalone.Store.providerOnlyFixture {
		t.Fatal("installed mode changed the existing standalone fixture")
	}
}

func installedProviderCredentialJourney(t *testing.T, start func(string) (*Server, error)) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var current *Server
	t.Cleanup(func() {
		if current != nil {
			_ = current.Close(context.Background())
		}
	})
	halt := func(s *Server) { s.taskCancel(); <-s.taskDone }
	restart := func() *Server {
		if current != nil {
			if err := current.Close(context.Background()); err != nil {
				t.Fatal(err)
			}
			current = nil
		}
		var err error
		current, err = start(dir)
		if err != nil {
			t.Fatal(err)
		}
		halt(current)
		return current
	}
	s := restart()
	connection := saveTestConnection(t, s.Store)
	res, err := runV2TestTurn(t, s.Store, connection.Ref, providers.AdmittedOpenAIModel, "Installed provider turn", providers.FixtureAITransport{})
	if err != nil || res.LastMessage == nil {
		t.Fatalf("installed provider V2 turn failed: %v", err)
	}
	s.Store.AI.LogoutAIConnections()
	s = restart()
	view, err := s.Store.AI.AIConnection(connection.Ref)
	if err != nil || !view.Locked || s.Store.AI.AiConnectionValid(connection.Ref) {
		t.Fatal("restart unlocked credential after logout", err)
	}
	if _, err = s.Store.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: connection.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	if s.Store.AI.State.ApiCredentials {
		t.Fatal("installed provider fixture enabled non-test API credentials")
	}
	_ = time.Second
}

func TestInstalledProviderFixtureCredentialRestartWorker(t *testing.T) {
	t.Parallel()
	key := &testTaskSecrets{key: bytes.Repeat([]byte{71}, 32)}
	installedProviderCredentialJourney(t, func(dir string) (*Server, error) {
		return startModesWithTaskSecrets(t.Context(), dir, "127.0.0.1:0", "", nil, true, key, true)
	})
}

// The existing disposable Ubuntu Native harness supplies a host-encrypted key.
// This exercises the production constructor, not a patched source selector.
func TestInstalledProviderFixtureNativeRuntime(t *testing.T) {
	expected := os.Getenv("FASED_NATIVE_EXPECTED_SHA256")
	if expected == "" {
		t.Skip("requires the existing protected Ubuntu credential harness")
	}
	key, err := (providersecrets.Native{}).Key(t.Context(), "disposable-installed-provider", false)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(key)
	clear(key)
	if hex.EncodeToString(h[:]) != expected {
		t.Fatal("unexpected Native credential identity")
	}
	installedProviderCredentialJourney(t, func(dir string) (*Server, error) {
		return StartInstalledProviderFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	})
}
