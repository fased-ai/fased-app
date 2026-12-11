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

// winPipeDuplexAccess grants read/write + pipe-instance creation for the local server accept loop
// without granting WRITE_DAC or WRITE_OWNER (0x0012019f = STANDARD_RIGHTS_READ | SYNCHRONIZE |
// FILE_READ_DATA | FILE_WRITE_DATA | FILE_CREATE_PIPE_INSTANCE | FILE_READ_EA | FILE_WRITE_EA |
// FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES).
const (
	winPipeDuplexAccess        = "0x0012019f"
	winPipeRejectRemoteClients = uint32(0x00000008) // PIPE_REJECT_REMOTE_CLIENTS
)

func buildWindowsPipeSDDL(userSID string, isOwner bool) string {
	// Explicitly deny Network Logon (NU) and Anonymous (AN) SIDs at the DACL layer in addition
	// to FILE_PIPE_REJECT_REMOTE_CLIENTS enforced by go-winio. Owner pipes strictly exclude SYSTEM.
	if isOwner {
		return "D:P(D;;GA;;;NU)(D;;GA;;;AN)(A;;" + winPipeDuplexAccess + ";;;" + userSID + ")"
	}
	return "D:P(D;;GA;;;NU)(D;;GA;;;AN)(A;;" + winPipeDuplexAccess + ";;;" + userSID + ")(A;;" + winPipeDuplexAccess + ";;;SY)"
}

func listenCustodyTransport(target string, allowedPeerUID int, mode os.FileMode, socketGID int) (net.Listener, string, error) {
	return listenCustodyTransportWithRole(target, allowedPeerUID, mode, socketGID, false)
}

func listenCustodyTransportWithRole(target string, _ int, _ os.FileMode, _ int, isOwner bool) (net.Listener, string, error) {
	pipeName := normalizeWindowsPipeEndpoint(target)
	tokUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, "", err
	}
	// Reference winPipeRejectRemoteClients explicitly; go-winio sets FILE_PIPE_REJECT_REMOTE_CLIENTS
	// (NT equivalent of PIPE_REJECT_REMOTE_CLIENTS) on every server pipe handle.
	_ = winPipeRejectRemoteClients
	sddl := buildWindowsPipeSDDL(tokUser.User.Sid.String(), isOwner)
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
