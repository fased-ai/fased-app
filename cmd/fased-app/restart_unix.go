//go:build unix

package main

import (
	"errors"
	"syscall"
)

var errProcessRestartRequested = errors.New("restart requested")

func restartProcessInPlace(exePath string, argv, env []string) error {
	return syscall.Exec(exePath, argv, env)
}
