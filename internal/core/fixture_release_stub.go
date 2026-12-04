//go:build fased_release

package core

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"time"
)

var errFixturesDisabled = errors.New("development fixtures are disabled in release builds")

type disabledFixtureRoundTripper struct{}

func (disabledFixtureRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errFixturesDisabled
}

func StartAgentFixture(context.Context, string, string, string, fs.FS) (*Server, error) {
	return nil, errFixturesDisabled
}

func StartInstalledProviderFixture(context.Context, string, string, string, fs.FS, ...string) (*Server, error) {
	return nil, errFixturesDisabled
}

func (s *Store) isFixtureTaskSecrets() bool {
	return false
}

func fixtureSignInModelTransport() http.RoundTripper {
	return disabledFixtureRoundTripper{}
}

func fixtureSignInModelRoundTrip(*http.Request) (*http.Response, error) {
	return nil, errFixturesDisabled
}

func startProviderSignInFixture(*providerSignInAttempt, func() time.Time) (http.RoundTripper, string, error) {
	return nil, "", errFixturesDisabled
}

func startProviderSignInRenewFixture(providerSignInCredential, func() time.Time) (http.RoundTripper, error) {
	return nil, errFixturesDisabled
}

func startGoogleSignInFixture(googleOAuthCredential, string, string, func() time.Time) http.RoundTripper {
	return nil
}
