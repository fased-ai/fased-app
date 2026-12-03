//go:build !windows

package main

func attachChildKillOnExit(_ int) func() {
	return nil
}
