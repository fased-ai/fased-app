//go:build fased_release

package providers

import (
	"errors"
	"testing"
)

func TestDistributionReleaseExcludesProviderFixture(t *testing.T) {
	if _, err := fixtureSignInModelTransport().RoundTrip(nil); !errors.Is(err, errFixturesDisabled) {
		t.Fatal("fixture transport available")
	}
}
