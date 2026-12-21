//go:build fased_release

package core

import (
	"context"
	"errors"
	"testing"
)

// Shared test helpers reference the development key source. A release-tagged
// test binary must compile without acquiring the ability to mint fixture keys.
type fixtureTaskSecrets struct{}

func (fixtureTaskSecrets) Key(context.Context, string, bool) ([]byte, error) {
	return nil, errFixturesDisabled
}

func TestDistributionReleaseExcludesFixtureAuthority(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	if server, err := StartAgentFixture(ctx, dir, "127.0.0.1:0", "", nil); server != nil || !errors.Is(err, errFixturesDisabled) {
		t.Fatal("standalone fixture available")
	}
	if server, err := StartInstalledProviderFixture(ctx, dir, "127.0.0.1:0", "", nil); server != nil || !errors.Is(err, errFixturesDisabled) {
		t.Fatal("installed fixture available")
	}
}
