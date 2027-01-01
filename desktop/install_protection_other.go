//go:build !linux

package main

import (
	"context"

	"github.com/fased-ai/fased-app/internal/localinstall"
)

func desktopProtection(context.Context, localinstall.Paths) error { return nil }

func selectDesktopBackup(context.Context) (string, error) {
	return "", localinstall.ErrRecoveryRequired
}

func checkInstalledVersion() error { return localinstall.ErrRecoveryRequired }

func enableDeviceProtection() error { return localinstall.ErrRecoveryRequired }
