//go:build linux || darwin

package core

import (
	"net"
	"os"
)

type ipcPeerCredListener struct {
	net.Listener
	allowedUID uint32
}

func wrapIPCPeerCredListener(ln net.Listener) net.Listener {
	return &ipcPeerCredListener{
		Listener:   ln,
		allowedUID: uint32(os.Geteuid()),
	}
}

func (l *ipcPeerCredListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if err := verifyIPCPeerUID(conn, l.allowedUID); err != nil {
			_ = conn.Close()
			continue
		}
		return conn, nil
	}
}
