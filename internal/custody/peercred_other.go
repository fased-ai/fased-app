//go:build !linux && !darwin

package custody

import (
	"errors"
	"net"
)

func verifyPeerConnUID(_ net.Conn, _ int) error {
	return errors.New("OS unix socket peer UID verification unsupported on this platform; failing closed")
}
