package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custodyinstall"
	"github.com/fased-ai/fased-app/internal/update"
)

const packageVerifyCacheTTL = 30 * time.Second

type verifiedPackageEntry struct {
	fingerprint string
	verifiedAt  time.Time
}

var (
	packageVerifyMu    sync.Mutex
	packageVerifyCache = map[string]verifiedPackageEntry{}
)

func packageFileStamp(p string) string {
	info, err := os.Stat(p)
	if err != nil {
		return "missing"
	}
	return strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
}

func packageVerifyFingerprint(m custodyinstall.Manifest) string {
	return strings.Join([]string{
		m.Root,
		m.ID,
		strconv.Itoa(m.Owner),
		strconv.Itoa(m.App.UID),
		strconv.Itoa(m.Signer.UID),
		m.CoreHash,
		m.SignerHash,
		packageFileStamp(filepath.Join(m.Root, "install.json")),
		packageFileStamp(filepath.Join(m.Root, "enrollment-ready.json")),
	}, "|")
}

func verifyPackageInstanceCached(ctx context.Context, m custodyinstall.Manifest) error {
	fp := packageVerifyFingerprint(m)
	now := time.Now()
	packageVerifyMu.Lock()
	if ent, ok := packageVerifyCache[m.Root]; ok && ent.fingerprint == fp && now.Sub(ent.verifiedAt) < packageVerifyCacheTTL {
		packageVerifyMu.Unlock()
		return nil
	}
	packageVerifyMu.Unlock()
	if err := custodyinstall.VerifyPackageInstance(m); err != nil {
		return err
	}
	if err := (&custodyinstall.System{}).EnsureNativeRunning(ctx, m); err != nil {
		return err
	}
	packageVerifyMu.Lock()
	packageVerifyCache[m.Root] = verifiedPackageEntry{fingerprint: fp, verifiedAt: now}
	packageVerifyMu.Unlock()
	return nil
}

// Start the predecessor only when the source directory is not fenced by an
// enrollment. A damaged or pending fence must fail closed, not revive it.
func OriginalLocalStartAllowed(data string, owner int) (bool, error) {
	if runtime.GOOS != "linux" {
		return true, nil
	}
	err := CheckLegacyEnrollmentFence(data, owner)
	if err == nil {
		return false, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// NewPublicClient reuses the installed Local OS-owner transport for native UI
// and ordinary CLI. It grants no signer or administrative operation.
func NewPublicClient(ctx context.Context, dir string) (*core.Client, bool, error) {
	c, enrolled, _, err := newPublicClient(ctx, dir)
	return c, enrolled, err
}

// newPublicClient also returns the freshly verified health response for the
// native handler. It is never reused across requests or used as authority.
func newPublicClient(ctx context.Context, dir string) (*core.Client, bool, json.RawMessage, error) {
	if runtime.GOOS != "linux" {
		c, err := core.NewClient(ctx, dir)
		return c, false, nil, err
	}
	// CLI callers may use a relative data directory. Resolve it before the
	// enrolled-target inspection, which intentionally requires an absolute path
	// and still checks for symlinks, exact ownership and the source fence.
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, false, nil, err
	}
	root, packaged, err := PackageLocalDataRoot(dir, os.Getuid())
	if err != nil {
		return nil, false, nil, err
	}
	if !packaged {
		// A symbolic link must not make a package instance look like an
		// unenrolled, ordinary directory and bypass its owner transport.
		if real, e := filepath.EvalSymlinks(dir); e == nil && real != dir {
			if _, isPackage, _ := PackageLocalDataRoot(real, os.Getuid()); isPackage {
				return nil, false, nil, errors.New("use the original package data directory, not a symbolic link")
			}
		}
	}
	if !packaged {
		if err = CheckLegacyEnrollmentFence(dir, os.Getuid()); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				return nil, false, nil, errors.New("legacy enrollment fence present; preserve state")
			}
			return nil, false, nil, err
		}
		c, err := core.NewClient(ctx, dir)
		return c, false, nil, err
	}
	m, err := custodyinstall.LoadPackageInstance(os.Getuid(), root)
	if err != nil {
		return nil, false, nil, err
	}
	if m.Location != "local" || m.Owner != os.Getuid() {
		return nil, false, nil, errors.New("protected Local native enrollment required")
	}
	// VerifyPackageInstance & EnsureNativeRunning are cached briefly by exact
	// install.json + binary stat fingerprints; any update/change re-verifies immediately.
	if err = verifyPackageInstanceCached(ctx, m); err != nil {
		return nil, false, nil, err
	}
	commit, err := custodyinstall.ReadEnrollmentCommit(m)
	if err != nil {
		if _, statErr := os.Lstat(filepath.Join(root, "enrollment-ready.json")); !errors.Is(statErr, os.ErrNotExist) {
			return nil, false, nil, err
		}
		if err = probePackageOwner(ctx, m); err != nil {
			return nil, false, nil, err
		}
		commit, err = custodyinstall.ReadEnrollmentCommit(m)
	}
	if err != nil {
		return nil, false, nil, err
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		// A paired update may replace the two executable hashes while retaining
		// the same enrolled instance. Reload only the root-owned manifest and
		// require the original topology and enrollment commit before redialing.
		current, err := custodyinstall.LoadPackageInstance(m.Owner, m.Root)
		if err != nil {
			return nil, err
		}
		currentCommit, err := custodyinstall.ReadEnrollmentCommit(current)
		if err != nil || !sameNativeEnrollment(m, current, commit, currentCommit) {
			return nil, errors.New("native owner instance changed")
		}
		return (&custodyinstall.System{}).NativeChannel(ctx, current)
	}}
	c := &core.Client{Endpoint: core.Endpoint{URL: "http://" + m.Listen, InstanceID: commit.InstanceID}, HTTP: &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects refused") }}}
	healthCtx, cancelHealth := context.WithTimeout(ctx, 10*time.Second)
	health, err := verifiedNativeHealth(healthCtx, c, commit.InstanceID, m.Owner)
	cancelHealth()
	if err != nil {
		c.Close()
		return nil, false, nil, err
	}
	return c, true, health, nil
}

// PackageLocalDataRoot recognizes only an owner's exact Local package state.
// A path within the package tree can never fall back to legacy owner state.
func PackageLocalDataRoot(dir string, owner int) (string, bool, error) {
	const base = "/var/lib/fased-app-package"
	if dir != base && !strings.HasPrefix(dir, base+string(filepath.Separator)) {
		return "", false, nil
	}
	parts := strings.Split(strings.TrimPrefix(dir, base+string(filepath.Separator)), string(filepath.Separator))
	if len(parts) != 4 || parts[0] != strconv.Itoa(owner) || parts[1] != "local" || parts[3] != "app-state" {
		return "", true, errors.New("exact Local package data directory required")
	}
	root, err := update.PackageInstanceRoot(owner, parts[1], parts[2])
	if err != nil || dir != filepath.Join(root, "app-state") {
		return "", true, errors.New("exact Local package data directory required")
	}
	return root, true, nil
}

// The fixed helper performs the initial health probe and records the actual
// core identity before it forwards this read-only request.
func probePackageOwner(ctx context.Context, m custodyinstall.Manifest) error {
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&custodyinstall.System{}).NativeChannel(ctx, m)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects refused") }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+m.Listen+"/api/v1/health", nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	n, err := io.Copy(io.Discard, io.LimitReader(response.Body, 32*1024+1))
	if err != nil || n > 32*1024 || response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") {
		return errors.New("Local package owner is unavailable")
	}
	return nil
}

func sameNativeEnrollment(original, current custodyinstall.Manifest, originalCommit, currentCommit custodyinstall.EnrollmentCommit) bool {
	return custodyinstall.EnrollmentIdentity(original) == custodyinstall.EnrollmentIdentity(current) && originalCommit == currentCommit
}

func verifiedNativeHealth(ctx context.Context, c *core.Client, instance string, owner int) (json.RawMessage, error) {
	if c == nil || c.HTTP == nil || instance == "" || owner <= 0 || c.Endpoint.InstanceID != instance {
		return nil, errors.New("native owner instance mismatch")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint.URL+"/api/v1/health", nil)
	if err != nil {
		return nil, err
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") {
		return nil, errors.New("invalid native owner health response")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 32*1024+1))
	var health core.Health
	if err != nil || len(data) > 32*1024 || json.Unmarshal(data, &health) != nil || health.Status != "ok" || health.APIVersion != core.APIVersion || health.InstanceID != instance || health.Connection == nil || health.Connection.Location != "local" || health.Connection.Transport != "loopback" || health.Connection.OwnerUID != owner {
		return nil, errors.New("native owner instance mismatch")
	}
	return data, nil
}
