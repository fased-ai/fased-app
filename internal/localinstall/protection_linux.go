//go:build linux

package localinstall

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hostplatform"
	"github.com/fased-ai/fased-app/internal/hostprep/fedora"
)

// Managed Local uses the same data root for the child signer. A dedicated
// server signer has a different lifecycle and must never be initialized here.
func PrepareProtection(ctx context.Context, p Paths, output string) error {
	return prepareProtection(ctx, p, output, custody.PrepareInstallRecovery)
}

func prepareProtection(ctx context.Context, p Paths, output string, save func(context.Context, string, string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if os.Geteuid() == 0 {
		return errors.New("run Local setup as your desktop user")
	}
	if !filepath.IsAbs(output) || filepath.Clean(output) != output {
		return errors.New("choose an absolute recovery file path")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(output))
	if err != nil || parent != filepath.Dir(output) {
		return errors.New("choose a private recovery folder without links")
	}
	if info, err := os.Stat(parent); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("choose a private recovery folder accessible only to your account")
	}
	for _, dir := range []string{p.Root, p.Data} {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return errors.New("cannot verify installation folders")
		}
		if rel, err := filepath.Rel(real, output); err != nil || filepath.IsLocal(rel) {
			return errors.New("choose a recovery file outside the installation and data folders")
		}
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		return errors.New("choose a new recovery filename")
	}
	if _, err := os.Lstat(filepath.Join(p.Data, "core.sqlite")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("existing local profile detected. Preserve it and verify its backup before migration")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	lock, err := core.LockInstance(filepath.Join(p.Data, "instance.lock"))
	if err != nil {
		return errors.New("local profile is busy")
	}
	defer lock.Close()
	if _, err := os.Lstat(filepath.Join(p.Data, "core.sqlite")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("local profile changed during preparation")
	}
	if err := save(ctx, p.Data, output); err != nil {
		return errors.New("could not verify the signer recovery file. Preserve any saved copy and check private storage and the desktop keyring")
	}
	return ctx.Err()
}

func localProtection(ctx context.Context, p Paths, o Options) error {
	if o.SetupProtection == nil {
		return nil
	}
	platform, err := hostplatform.Current()
	if err != nil {
		return err
	}
	if platform.ID != "fedora" {
		return nil
	}
	return o.SetupProtection(ctx, p)
}

// Compare only a digest via private IPC. No archive path or password goes to the running Core.
func checkUpgradeBackup(ctx context.Context, p Paths, choose func(context.Context) (string, error)) error {
	platform, err := hostplatform.Current()
	if err != nil {
		return err
	}
	if platform.ID != "fedora" {
		return nil
	}
	client, err := core.NewClient(ctx, p.Data)
	if err != nil {
		return ErrRecoveryRequired
	}
	defer client.Close()
	path, err := choose(ctx)
	if err != nil || !filepath.IsAbs(path) {
		return ErrRecoveryRequired
	}
	hash, err := digest(path)
	if err != nil || ctx.Err() != nil {
		return ErrRecoveryRequired
	}
	var health core.Health
	err = client.DoWithHeaders(ctx, "GET", core.RestartProbePath, map[string]string{"X-Fased-Archive-SHA256": hash, "X-Fased-Instance": client.Endpoint.InstanceID}, nil, &health)
	if err != nil || !upgradeReady(client.Endpoint.InstanceID, health) {
		return ErrRecoveryRequired
	}
	return nil
}

func upgradeReady(id string, h core.Health) bool {
	return h.Capabilities["recoveryVerified"] && paperProtectionReady(id, h)
}

func paperProtectionReady(id string, h core.Health) bool {
	c := h.Capabilities
	_, hasSigner := c["walletSigner"]
	_, hasExecution := c["financialExecution"]
	return !h.InFlightMining && hasSigner && hasExecution && h.Status == "ok" && id != "" && h.InstanceID == id && c["restartReady"] && c["protectedSigner"] && c["workersHealthy"] && !c["walletSigner"] && !c["financialExecution"]
}

// DeviceProtection remains an explicit, separate administrator action.
// Neither normal installation nor a version check calls it.
func DeviceProtection(standalone bool) error {
	return fedora.DeviceDialog(protectionPreflight(standalone))
}

// CheckInstalledVersion is independent of install/start. A migrated service pair
// and a managed Local bundle have different receipts and signer layouts.
func CheckInstalledVersion(standalone bool) error {
	return fedora.VersionDialog(protectionPreflight(standalone))
}
func protectionPreflight(standalone bool) func() error {
	var expected string
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var data string
		if standalone {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			if err = fedora.MigratedOwner(home); err != nil {
				return err
			}
			data = filepath.Join(home, ".local/share/fased-app-v2")
		} else {
			p, err := DefaultPaths()
			if err != nil {
				return err
			}
			m, err := Load(p)
			if err != nil || m.Phase != "ready" || m.Location != "local" || m.ProviderFixture || m.PublicOrigin != "" || verify(m) != nil || m.Files[desktopName] == "" || fedora.IsRetired(m.Files[engineName]) {
				return ErrRecoveryRequired
			}
			self, err := os.Executable()
			if err != nil || self != filepath.Join(p.Root, desktopName) {
				return ErrRecoveryRequired
			}
			b, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "--user", "show", "-p", "ExecStart", "--value", unitName).Output()
			if err != nil || !strings.HasPrefix(string(b), "{ path="+filepath.Join(p.Root, engineName)+" ;") || strings.Count(string(b), "{ path=") != 1 {
				return ErrRecoveryRequired
			}
			data = p.Data
		}
		c, err := core.NewClient(ctx, data)
		if err != nil {
			return err
		}
		defer c.Close()
		id := c.Endpoint.InstanceID
		if id == "" || expected != "" && expected != id {
			return ErrRecoveryRequired
		}
		var h core.Health
		if c.DoWithHeaders(ctx, "GET", core.RestartProbePath, map[string]string{"X-Fased-Instance": id}, nil, &h) != nil || !paperProtectionReady(id, h) {
			return ErrRecoveryRequired
		}
		expected = id
		return nil
	}
}
