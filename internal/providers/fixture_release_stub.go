//go:build fased_release

package providers

import (
	"errors"
	"net/http"
	"time"
)

var errFixturesDisabled = errors.New("development fixtures are disabled in release builds")

type disabledFixtureRoundTripper struct{}

func (disabledFixtureRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errFixturesDisabled
}

func fixtureSignInModelTransport() http.RoundTripper {
	return disabledFixtureRoundTripper{}
}

func fixtureSignInModelRoundTrip(*http.Request) (*http.Response, error) {
	return nil, errFixturesDisabled
}

func startProviderSignInFixture(*ProviderSignInAttempt, func() time.Time) (http.RoundTripper, string, error) {
	return nil, "", errFixturesDisabled
}

func StartProviderSignInRenewFixture(ProviderSignInCredential, func() time.Time) (http.RoundTripper, error) {
	return nil, errFixturesDisabled
}

func StartGoogleSignInFixture(googleOAuthCredential, string, string, func() time.Time) http.RoundTripper {
	return nil
}
