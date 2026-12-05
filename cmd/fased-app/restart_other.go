//go:build !unix

package main

import "errors"

var errProcessRestartRequested = errors.New("restart requested")

func restartProcessInPlace(_ string, _, _ []string) error {
	return errProcessRestartRequested
}
