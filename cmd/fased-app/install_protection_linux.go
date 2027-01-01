package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/fased-ai/fased-app/internal/localinstall"
)

func installerProtection(ctx context.Context, p localinstall.Paths) error {
	// The shell wizard may pipe stdin and capture stdout/stderr. Keep the
	// consent and file chooser on the controlling terminal.
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return errors.New("open the Local installer in a terminal or use the desktop setup dialog to save your recovery file")
	}
	defer tty.Close()
	fmt.Fprintln(tty, "This step saves recovery material without installing system packages. After setup, create an encrypted backup in System.")
	fmt.Fprintln(tty, "Save the signer recovery file separately on private storage. Never share it. Leave blank to cancel.")
	fmt.Fprint(tty, "New recovery file (absolute path): ")
	line, err := bufio.NewReader(tty).ReadString('\n')
	path := strings.TrimSuffix(line, "\n")
	if err != nil || path == "" {
		return errors.New("local protection setup cancelled")
	}
	return localinstall.PrepareProtection(ctx, p, path)
}

func selectInstallerBackup(ctx context.Context) (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	defer tty.Close()
	fmt.Fprint(tty, "Select the latest verified full backup with custody keys and candle history (absolute path, blank cancels): ")
	line, err := bufio.NewReader(tty).ReadString('\n')
	return strings.TrimSuffix(line, "\n"), err
}
