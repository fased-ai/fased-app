//go:build linux

package core

import (
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func ipcPeer(conn net.Conn) (*unix.Ucred, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, fmt.Errorf("expected unix ipc connection")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return nil, err
	}
	var ucred *unix.Ucred
	var ctlErr error
	if err := rc.Control(func(fd uintptr) {
		ucred, ctlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	return ucred, ctlErr
}

func verifyIPCPeerUID(conn net.Conn, allowedUID uint32) error {
	ucred, err := ipcPeer(conn)
	if err != nil {
		return err
	}
	if ucred == nil || (ucred.Uid != allowedUID && ucred.Uid != 0) {
		return fmt.Errorf("ipc peer uid denied")
	}
	return nil
}

// SameIPCExecutable checks the kernel peer of this exact connection.
func SameIPCExecutable(conn net.Conn) bool {
	cred, err := ipcPeer(conn)
	if err != nil || cred == nil || cred.Pid <= 0 || cred.Uid != uint32(os.Geteuid()) {
		return false
	}
	live, e := os.Stat(fmt.Sprintf("/proc/%d/exe", cred.Pid))
	called, f := os.Stat("/proc/self/exe")
	return e == nil && f == nil && os.SameFile(live, called)
}
