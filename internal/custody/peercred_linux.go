//go:build linux

package custody

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func verifyPeerConnUID(conn net.Conn, allowedUID int) error {
	if allowedUID < 0 {
		return nil
	}
	_, err := peerPID(conn, allowedUID)
	return err
}

func peerPID(conn net.Conn, allowedUID int) (int32, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, fmt.Errorf("expected UnixConn peer, got %T", conn)
	}
	rawConn, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	if ctrlErr := rawConn.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); ctrlErr != nil {
		return 0, ctrlErr
	}
	if credErr != nil {
		return 0, credErr
	}
	if cred == nil || int(cred.Uid) != allowedUID {
		gotUID := -1
		if cred != nil {
			gotUID = int(cred.Uid)
		}
		return 0, fmt.Errorf("SO_PEERCRED denied peer uid %d (expected %d)", gotUID, allowedUID)
	}
	return cred.Pid, nil
}

// A 0.7.6 Core can answer signer status itself before its child starts.
// Require one separate signer for both channels, running the same image.
func VerifyLocalSignerProcess(ctx context.Context, dir string) error {
	var dial net.Dialer
	var pid [3]int32
	for i, path := range []string{filepath.Join(dir, "core.sock"), DefaultAppEndpoint(dir), DefaultOwnerEndpoint(dir)} {
		conn, err := dial.DialContext(ctx, "unix", path)
		if err != nil {
			return err
		}
		pid[i], err = peerPID(conn, os.Getuid())
		conn.Close()
		if err != nil {
			return err
		}
	}
	if pid[0] <= 0 || pid[1] <= 0 || pid[0] == pid[1] || pid[1] != pid[2] {
		return fmt.Errorf("expected one signer separate from Core")
	}
	core, err := os.Stat(fmt.Sprintf("/proc/%d/exe", pid[0]))
	if err != nil {
		return err
	}
	signer, err := os.Stat(fmt.Sprintf("/proc/%d/exe", pid[1]))
	if err != nil {
		return err
	}
	if !os.SameFile(core, signer) {
		return fmt.Errorf("signer and Core images differ")
	}
	return nil
}
