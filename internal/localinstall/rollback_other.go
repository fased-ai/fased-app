//go:build !linux

package localinstall

import (
	"context"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/core"
)

func writeSwapReceipt(m Manifest) error {
	return core.WritePrivateJSON(filepath.Join(m.Root, "install.json"), m)
}

func guardLegacyUpgrade(context.Context, Manifest, Options, map[string]string) (func(context.Context, Manifest, error) error, error) {
	return nil, nil
}

func activationHeld(Manifest) bool { return false }
