//go:build !linux

package main

import (
	"context"
	"github.com/fased-ai/fased-app/internal/localinstall"
)

func installerProtection(context.Context, localinstall.Paths) error { return nil }

func selectInstallerBackup(context.Context) (string, error) {
	return "", localinstall.ErrRecoveryRequired
}
