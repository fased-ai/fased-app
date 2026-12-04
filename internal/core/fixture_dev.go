//go:build !fased_release

package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"net/http"
	"runtime"
	"time"

	"github.com/fased-ai/fased-app/internal/providersecrets"
)

// StartAgentFixture enables only compiled, in-process model fixtures; bound
// disposable credentials may exercise authentication without contacting OpenAI.
func StartAgentFixture(ctx context.Context, dir, listen, publicOrigin string, assets fs.FS) (*Server, error) {
	return startModesWithTaskSecrets(ctx, dir, listen, publicOrigin, assets, true, fixtureTaskSecrets{}, false)
}

// StartInstalledProviderFixture is the installed launcher composition after
// identity/sandbox validation. Only compiled provider transports are selected;
// credentials use the OS source before restoration, never the standalone key.
func StartInstalledProviderFixture(ctx context.Context, dir, listen, publicOrigin string, assets fs.FS, custodyConfig ...string) (*Server, error) {
	if len(custodyConfig) != 0 {
		return nil, errors.New("installed provider fixture cannot configure a signer")
	}
	return startModesWithTaskSecrets(ctx, dir, listen, publicOrigin, assets, true, providersecrets.Native{}, true)
}

type fixtureTaskSecrets struct{}

func (fixtureTaskSecrets) Key(_ context.Context, instance string, _ bool) ([]byte, error) {
	if runtime.GOOS != "linux" {
		return nil, providersecrets.ErrUnavailable
	}
	key := sha256.Sum256([]byte("fased-disposable-task-secret-v1:" + instance))
	return append([]byte(nil), key[:]...), nil
}

func (s *Store) isFixtureTaskSecrets() bool {
	_, ok := s.taskSecrets.(fixtureTaskSecrets)
	return ok
}

func fixtureSignInModelTransport() http.RoundTripper {
	return providerSignInModelFixture{}
}

func fixtureSignInModelRoundTrip(r *http.Request) (*http.Response, error) {
	return (providerSignInModelFixture{}).RoundTrip(r)
}

func startProviderSignInFixture(a *providerSignInAttempt, now func() time.Time) (http.RoundTripper, string, error) {
	f, err := newProviderSignInFixture(a, now)
	if err != nil {
		return nil, "", err
	}
	return f, f.clientID, nil
}

func startProviderSignInRenewFixture(c providerSignInCredential, now func() time.Time) (http.RoundTripper, error) {
	return newProviderSignInRenewFixture(c, now)
}

func startGoogleSignInFixture(c googleOAuthCredential, nonce, verifier string, now func() time.Time) http.RoundTripper {
	f, err := newGoogleOAuthFixture(c, nonce, verifier, now)
	if err != nil {
		return nil
	}
	return f
}
