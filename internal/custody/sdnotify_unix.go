//go:build !windows

package custody

import (
	"net"
	"os"
	"strings"
)

// sdNotifyReady sends systemd Type=notify readiness ("READY=1") over NOTIFY_SOCKET
// when started under systemd without pulling in external dependencies.
func sdNotifyReady() {
	sock := strings.TrimSpace(os.Getenv("NOTIFY_SOCKET"))
	if sock == "" || (!strings.HasPrefix(sock, "/") && !strings.HasPrefix(sock, "@")) {
		return
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		return
	}
	_, _ = conn.Write([]byte("READY=1\n"))
	_ = conn.Close()
}
