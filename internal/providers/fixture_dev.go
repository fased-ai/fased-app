//go:build !fased_release

package providers

import (
	"net/http"
	"time"
)

func fixtureSignInModelTransport() http.RoundTripper {
	return providerSignInModelFixture{}
}

func fixtureSignInModelRoundTrip(r *http.Request) (*http.Response, error) {
	return (providerSignInModelFixture{}).RoundTrip(r)
}

func startProviderSignInFixture(a *ProviderSignInAttempt, now func() time.Time) (http.RoundTripper, string, error) {
	f, err := newProviderSignInFixture(a, now)
	if err != nil {
		return nil, "", err
	}
	return f, f.clientID, nil
}

func StartProviderSignInRenewFixture(c ProviderSignInCredential, now func() time.Time) (http.RoundTripper, error) {
	return newProviderSignInRenewFixture(c, now)
}

func StartGoogleSignInFixture(c googleOAuthCredential, nonce, verifier string, now func() time.Time) http.RoundTripper {
	f, err := newGoogleOAuthFixture(c, nonce, verifier, now)
	if err != nil {
		return nil
	}
	return f
}
