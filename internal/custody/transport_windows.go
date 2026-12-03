//go:build windows

package custody

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func windowsPipeNameFor(seed, suffix string) string {
	clean := filepath.Clean(strings.TrimSpace(seed))
	sum := sha256.Sum256([]byte("fased-signer-pipe:v1\x00" + clean))
	return `\\.\pipe\fased-signer-` + hex.EncodeToString(sum[:8]) + "-" + suffix
}

func normalizeWindowsPipeEndpoint(target string) string {
	clean := strings.TrimSpace(target)
	if strings.HasPrefix(strings.ToLower(clean), `\\.\pipe\`) {
		return clean
	}
	return windowsPipeNameFor(clean, "custom")
}

// DefaultAppEndpoint returns the default app-facing Windows Named Pipe for dataDir.
func DefaultAppEndpoint(dataDir string) string {
	return windowsPipeNameFor(filepath.Join(strings.TrimSpace(dataDir), vaultDirName), "app")
}

// DefaultOwnerEndpoint returns the default owner-only Windows Named Pipe for dataDir.
func DefaultOwnerEndpoint(dataDir string) string {
	return windowsPipeNameFor(filepath.Join(strings.TrimSpace(dataDir), vaultDirName), "owner")
}

func defaultCustodyEndpoint(vaultDir string, isOwner bool) string {
	suffix := "app"
	if isOwner {
		suffix = "owner"
	}
	return windowsPipeNameFor(vaultDir, suffix)
}

func listenCustodyTransport(target string, _ int, _ os.FileMode, _ int) (net.Listener, string, error) {
	pipeName := normalizeWindowsPipeEndpoint(target)
	tokUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, "", err
	}
	sddl := "D:P(A;;GA;;;SY)(A;;GA;;;" + tokUser.User.Sid.String() + ")"
	ln, err := winio.ListenPipe(pipeName, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		MessageMode:        false,
		InputBufferSize:    65536,
		OutputBufferSize:   65536,
	})
	if err != nil {
		return nil, "", err
	}
	return ln, pipeName, nil
}

func dialCustodyTransport(ctx context.Context, target string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, normalizeWindowsPipeEndpoint(target))
}

func cleanupCustodyTransport(_ string) {}
