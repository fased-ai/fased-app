//go:build !windows

package custody

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultAppEndpoint returns the default app-facing Unix socket path for dataDir.
func DefaultAppEndpoint(dataDir string) string {
	return filepath.Join(strings.TrimSpace(dataDir), vaultDirName, "app.sock")
}

// DefaultOwnerEndpoint returns the default owner-only Unix socket path for dataDir.
func DefaultOwnerEndpoint(dataDir string) string {
	return filepath.Join(strings.TrimSpace(dataDir), vaultDirName, "owner.sock")
}

func defaultCustodyEndpoint(vaultDir string, isOwner bool) string {
	name := "app.sock"
	if isOwner {
		name = "owner.sock"
	}
	return filepath.Join(vaultDir, name)
}

func listenCustodyTransportWithRole(target string, allowedPeerUID int, mode os.FileMode, socketGID int, _ bool) (net.Listener, string, error) {
	return listenCustodyTransport(target, allowedPeerUID, mode, socketGID)
}

func listenCustodyTransport(target string, allowedPeerUID int, mode os.FileMode, socketGID int) (net.Listener, string, error) {
	clean := strings.TrimSpace(target)
	if clean == "" {
		return nil, "", errors.New("custody socket path required")
	}
	if mode == 0 {
		mode = 0o600
	}
	parent := filepath.Dir(clean)
	dirPerm := os.FileMode(0o700)
	if socketGID >= 0 {
		dirPerm = 0o750
	}
	if err := os.MkdirAll(parent, dirPerm); err != nil {
		return nil, "", err
	}
	if parent != "/" && parent != "/tmp" && parent != "/run" && parent != "/var/run" {
		if socketGID >= 0 {
			_ = os.Chown(parent, -1, socketGID)
			_ = os.Chmod(parent, 0o750)
		} else if st, sErr := os.Stat(parent); sErr == nil && st.Mode().Perm()&0o027 != 0 {
			_ = os.Chmod(parent, 0o700)
		}
	}
	if st, sErr := os.Lstat(clean); sErr == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, "", errors.New("refusing to unlink non-socket file at custody socket path")
		}
		if rErr := os.Remove(clean); rErr != nil {
			return nil, "", rErr
		}
	} else if !os.IsNotExist(sErr) {
		return nil, "", sErr
	}
	rawLn, err := net.Listen("unix", clean)
	if err != nil {
		return nil, "", err
	}
	if socketGID >= 0 {
		if err := os.Chown(clean, -1, socketGID); err != nil {
			_ = rawLn.Close()
			_ = os.Remove(clean)
			return nil, "", fmt.Errorf("chgrp custody socket: %w", err)
		}
	}
	if err := os.Chmod(clean, mode); err != nil {
		_ = rawLn.Close()
		_ = os.Remove(clean)
		return nil, "", err
	}
	return newPeerCredListener(rawLn, allowedPeerUID), clean, nil
}

func dialCustodyTransport(ctx context.Context, target string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", strings.TrimSpace(target))
}

func cleanupCustodyTransport(target string) {
	if clean := strings.TrimSpace(target); clean != "" {
		_ = os.Remove(clean)
	}
}
