package fedora

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// PrepareFedora stages the distribution packages only. A successful return
// does not authorize loading rules, changing enforcement or starting a daemon.
func PrepareFedora(ctx context.Context) error {
	return prepareFedora(ctx, "/", os.Geteuid(), func(ctx context.Context, path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Dir = "/"
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin", "LC_ALL=C"}
		return cmd.Output()
	})
}

const (
	fedoraUnit      = "fapolicyd.service"
	fedoraMask      = "etc/systemd/system/" + fedoraUnit
	fedoraSystemctl = "/usr/bin/systemctl"
)

type fedoraRunner func(context.Context, string, ...string) ([]byte, error)

func prepareFedora(ctx context.Context, root string, uid int, run fedoraRunner) error {
	release, err := os.ReadFile(filepath.Join(root, "etc/os-release"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	id := ""
	for _, line := range strings.Split(string(release), "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "ID="); ok {
			if id != "" || value == "" {
				return errors.New("ambiguous OS release identity")
			}
			id = value
		}
	}
	switch id {
	case "fedora", "'fedora'", `"fedora"`:
	default:
		return nil
	}
	if uid == 0 {
		return errors.New("Fedora preparation must run as an unprivileged desktop user")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	packages := func() (bool, error) {
		raw, err := run(ctx, "/usr/bin/rpm", "-qa", "--queryformat", "%{NAME}\\n", "fapolicyd*")
		if err != nil {
			return false, fmt.Errorf("cannot inspect Fedora packages: %w", err)
		}
		switch strings.TrimSpace(string(raw)) {
		case "":
			return false, nil
		case "fapolicyd\nfapolicyd-selinux", "fapolicyd-selinux\nfapolicyd":
			return true, nil
		default:
			return false, errors.New("partial or unexpected fapolicyd installation; preserve it for administrator review")
		}
	}
	masked := func() (bool, error) {
		raw, err := run(ctx, fedoraSystemctl, "--system", "show", "--property=LoadState,ActiveState", fedoraUnit)
		if err != nil {
			return false, fmt.Errorf("cannot inspect fapolicyd service: %w", err)
		}
		target, linkErr := os.Readlink(filepath.Join(root, fedoraMask))
		switch strings.TrimSpace(string(raw)) {
		case "LoadState=masked\nActiveState=inactive", "ActiveState=inactive\nLoadState=masked":
			if linkErr == nil && target == "/dev/null" {
				return true, nil
			}
		case "LoadState=not-found\nActiveState=inactive", "ActiveState=inactive\nLoadState=not-found":
			if errors.Is(linkErr, os.ErrNotExist) {
				return false, nil
			}
		}
		return false, errors.New("fapolicyd active, configured or not persistently masked; preserving existing service state")
	}
	installed, err := packages()
	if err != nil {
		return err
	}
	protected, err := masked()
	if err != nil {
		return err
	}
	if installed {
		if !protected {
			return errors.New("installed fapolicyd service missing its persistent mask")
		}
		return nil
	}
	// Refuse local policy and unit overrides even if no RPM owns them.
	checkClean := func() error {
		for _, name := range []string{"etc/fapolicyd", "etc/sysconfig/fapolicyd", "var/lib/fapolicyd", "etc/systemd/system/fapolicyd.service.d", "run/systemd/system/fapolicyd.service.d", "run/systemd/system/fapolicyd.service", "usr/local/lib/systemd/system/fapolicyd.service", "usr/lib/systemd/system/fapolicyd.service"} {
			if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
				return errors.New("existing or unreadable fapolicyd configuration requires administrator review")
			}
		}
		return nil
	}
	if err = checkClean(); err != nil {
		return err
	}
	// No shell, text password prompt or fallback to an elevated installer.
	authorize := func(tool string, args ...string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := run(ctx, "/usr/bin/pkexec", append([]string{"--disable-internal-agent", tool}, args...)...)
		if err != nil {
			return fmt.Errorf("Fedora staging canceled or failed for %s; leave any mask in place: %w", tool, err)
		}
		return nil
	}
	if !protected {
		if err = authorize(fedoraSystemctl, "--system", "mask", fedoraUnit); err != nil {
			return err
		}
		if ok, err := masked(); err != nil || !ok {
			return errors.New("persistent inactive fapolicyd mask not confirmed before installation")
		}
		if err = checkClean(); err != nil {
			return err
		}
		if present, err := packages(); err != nil || present {
			return errors.New("Fedora package inventory changed during preparation")
		}
	}
	// Restrict available candidates to the requested pair. Missing dependencies
	// outside that set must stop the transaction, not widen the installation.
	if err = authorize("/usr/bin/dnf", "install", "--assumeyes", "--setopt=install_weak_deps=False", "--setopt=*.includepkgs=fapolicyd,fapolicyd-selinux", "--setopt=*.gpgcheck=1", "fapolicyd", "fapolicyd-selinux"); err != nil {
		return err
	}
	if ok, err := packages(); err != nil || !ok {
		return errors.New("Fedora package pair unconfirmed; leave the service masked")
	}
	if err = authorize(fedoraSystemctl, "--system", "daemon-reload"); err != nil {
		return err
	}
	if ok, err := masked(); err != nil || !ok {
		return errors.New("fapolicyd staging incomplete: verify persistent mask and inactive state")
	}
	return nil
}
