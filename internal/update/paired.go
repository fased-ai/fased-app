package update

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// CheckStandaloneUpdate refuses generic replacement of supervisor-managed
// generations. A damaged or dangling enrollment still reserves the profile.
// The signer can live elsewhere, so either marker is sufficient.
func CheckStandaloneUpdate(data string) error {
	data = strings.TrimSpace(data)
	if data == "" {
		return nil
	}
	for _, root := range []string{data, filepath.Join(data, "signer-vault")} {
		if _, err := os.Lstat(filepath.Join(root, "paper.authority")); !errors.Is(err, os.ErrNotExist) {
			return errors.New("Update paused. This profile requires a coordinated paired Paper upgrade of Core, signer and supervisor.")
		}
	}
	return nil
}
