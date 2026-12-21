//go:build fased_release

package core

import (
	"context"
	"errors"
	"io/fs"
)

var errFixturesDisabled = errors.New("development fixtures are disabled in release builds")

func StartAgentFixture(context.Context, string, string, string, fs.FS) (*Server, error) {
	return nil, errFixturesDisabled
}

func StartInstalledProviderFixture(context.Context, string, string, string, fs.FS, ...string) (*Server, error) {
	return nil, errFixturesDisabled
}

func (s *Store) isFixtureTaskSecrets() bool {
	return false
}
