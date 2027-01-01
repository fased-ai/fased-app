//go:build linux

package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/fased-ai/fased-app/internal/localinstall"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

func desktopProtection(ctx context.Context, paths localinstall.Paths) error {
	return guideProtection(ctx, paths, runtime.MessageDialog, runtime.SaveFileDialog, localinstall.PrepareProtection)
}

func guideProtection(ctx context.Context, paths localinstall.Paths,
	ask func(context.Context, runtime.MessageDialogOptions) (string, error),
	save func(context.Context, runtime.SaveDialogOptions) (string, error),
	prepare func(context.Context, localinstall.Paths, string) error,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	answer, err := ask(ctx, runtime.MessageDialogOptions{
		Type: runtime.QuestionDialog, Title: "Protect your local installation",
		Message: "Save a private signer recovery file in a private folder outside Fased and your backups. Anyone with this file and your signer backup could recover your signer. Never share the file.\n\nNo administrator password is needed for this step. Your desktop keyring may ask to unlock.\n\nAfter first use, create and verify a backup. The recovery file alone cannot restore your data. Continue?",
		Buttons: []string{"Yes", "No"}, DefaultButton: "No", CancelButton: "No",
	})
	if err != nil || answer != "Yes" || ctx.Err() != nil {
		return errors.New("Local setup stopped before protection was prepared.")
	}
	output, err := save(ctx, runtime.SaveDialogOptions{
		Title:           "Save signer recovery file on separate offline storage",
		DefaultFilename: "fased-owner-recovery.key",
	})
	if err != nil || output == "" || ctx.Err() != nil {
		return errors.New("Local setup stopped. A signer recovery file is required.")
	}
	// The installer validates the destination before saving recovery material.
	if err := prepare(ctx, paths, output); err != nil {
		return err
	}
	return ctx.Err()
}

// Automatic upgrade runs before Wails initializes. Only ask for a local
// archive path here. Passwords remain in the existing backup flow.
func selectDesktopBackup(ctx context.Context) (string, error) {
	b, err := exec.CommandContext(ctx, "/usr/bin/zenity", "--file-selection", "--title=Select your latest verified full Fased backup to upgrade", "--file-filter=*.fasedbackup").Output()
	return strings.TrimSuffix(string(b), "\n"), err
}

func checkInstalledVersion() error { return localinstall.CheckInstalledVersion(false) }

func enableDeviceProtection() error { return localinstall.DeviceProtection(false) }
