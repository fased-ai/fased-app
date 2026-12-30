//go:build !linux

package core

import "net"

// No executable identity claim without a kernel peer check.
func SameIPCExecutable(net.Conn) bool { return false }
