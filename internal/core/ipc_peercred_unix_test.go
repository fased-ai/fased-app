//go:build linux || darwin

package core

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestSprint4AIPCPeerCredUnixAcceptsSameUIDAndRejectsForeignUID(t *testing.T) {
	t.Parallel()
	sockPath := filepath.Join(t.TempDir(), "ipc-test.sock")
	rawLn, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	ln := wrapIPCPeerCredListener(rawLn)
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		if c, aErr := ln.Accept(); aErr == nil {
			accepted <- c
		}
	}()

	clientConn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial unix socket: %v", err)
	}
	defer clientConn.Close()

	serverConn := <-accepted
	defer serverConn.Close()

	// Same UID passes, mismatched UID fails cleanly.
	if err := verifyIPCPeerUID(serverConn, uint32(os.Geteuid())); err != nil {
		t.Fatalf("same-UID peer cred rejected: %v", err)
	}
	if os.Geteuid() != 0 {
		if err := verifyIPCPeerUID(serverConn, uint32(os.Geteuid())+9999); err == nil {
			t.Fatal("expected mismatched UID to be denied")
		}
	}
}
