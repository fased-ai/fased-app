//go:build !linux

package localinstall

import (
	"github.com/fased-ai/fased-app/internal/core"
	"path/filepath"
)

func writeSwapReceipt(m Manifest) error {
	return core.WritePrivateJSON(filepath.Join(m.Root, "install.json"), m)
}
