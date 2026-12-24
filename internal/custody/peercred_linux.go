//go:build linux

package custody

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

func verifyPeerConnUID(conn net.Conn, allowedUID int) error {
	if allowedUID < 0 {
		return nil
	}
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return fmt.Errorf("expected UnixConn peer, got %T", conn)
	}
	rawConn, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred *unix.Ucred
	var credErr error
	if ctrlErr := rawConn.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); ctrlErr != nil {
		return ctrlErr
	}
	if credErr != nil {
		return credErr
	}
	if cred == nil || int(cred.Uid) != allowedUID {
		gotUID := -1
		if cred != nil {
			gotUID = int(cred.Uid)
		}
		return fmt.Errorf("SO_PEERCRED denied peer uid %d (expected %d)", gotUID, allowedUID)
	}
	return nil
}
