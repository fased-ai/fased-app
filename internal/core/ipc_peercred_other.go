//go:build !linux && !darwin

package core

import (
	"fmt"
	"net"
)

type failClosedIPCPeerCredListener struct {
	net.Listener
}

func wrapIPCPeerCredListener(ln net.Listener) net.Listener {
	return &failClosedIPCPeerCredListener{Listener: ln}
}

func (l *failClosedIPCPeerCredListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	_ = conn.Close()
	return nil, fmt.Errorf("unix ipc peer credential verification unsupported on this platform")
}
