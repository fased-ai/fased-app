//go:build darwin

package core

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

func verifyIPCPeerUID(conn net.Conn, allowedUID uint32) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return fmt.Errorf("expected unix ipc connection")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred *unix.Xucred
	var ctlErr error
	if err := rc.Control(func(fd uintptr) {
		cred, ctlErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return err
	}
	if ctlErr != nil {
		return ctlErr
	}
	if cred == nil || (cred.Uid != allowedUID && cred.Uid != 0) {
		return fmt.Errorf("ipc peer uid denied")
	}
	return nil
}
