//go:build !linux

package custody

import (
	"errors"
	"os"
)

func verifySystemdCredentialACL(_ *os.File) error {
	return errors.New("group-readable credential file permissions not permitted on this platform")
}
