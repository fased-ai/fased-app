package localinstall

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
)

// 0.7.6 has no protected drain protocol. Only migrate a stopped Local pair.
// Roll back program files, never profile bytes. A changed profile needs recovery.
type legacyUpgrade struct {
	prior         Manifest
	next          map[string]string
	dir, identity string
	state         map[string]string
}

func coldPair(m Manifest, f func() error) error {
	lock, err := core.LockInstance(filepath.Join(m.Data, "instance.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	release, err := custody.AcquireSignerLock(m.Data)
	if err != nil {
		return err
	}
	defer release()
	return f()
}

func profileDigests(root string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSocket != 0 {
			return nil
		}
		files[path], err = digest(path)
		return err
	})
	return files, err
}

func copyVerified(from, to, name, hash string, mode os.FileMode) error {
	f, err := os.Open(filepath.Join(from, name))
	if err != nil {
		return err
	}
	defer f.Close()
	return writeNew(filepath.Join(to, name), f, mode, hash)
}

func guardLegacyUpgrade(ctx context.Context, m Manifest, o Options, next map[string]string) (func(context.Context, Manifest, error) error, error) {
	if m.Files[engineName] != released076 || m.Location != "local" || m.ProviderFixture {
		return nil, nil
	}
	protected, err := ProtectedLocalSigner(m.Data)
	if err != nil || !protected {
		return nil, err
	}
	if !o.Start || o.Listen != m.Listen || o.PublicOrigin != m.PublicOrigin {
		return nil, errors.New("protected migration requires startup at the existing address")
	}
	props, err := properties(ctx, m)
	if err != nil {
		return nil, err
	}
	if props["ActiveState"] != "inactive" {
		return nil, errors.New("reconcile work, back up and stop the protected 0.7.6 service before upgrading")
	}
	if err = validateUpdateService(props, m); err != nil {
		return nil, err
	}
	u := &legacyUpgrade{prior: m, next: next, dir: filepath.Join(m.Root, ".rollback-076")}
	err = coldPair(m, func() error {
		if err := backup.CheckColdFinancialWAL(ctx, m.Data); err != nil {
			return err
		}
		var err error
		u.identity, err = backup.RetirementIdentity(filepath.Join(m.Data, "core.sqlite"))
		if err != nil {
			return err
		}
		u.state, err = profileDigests(m.Data)
		if err != nil {
			return err
		}
		return u.stage()
	})
	if err != nil {
		return nil, err
	}
	lease, err := core.LockInstance(filepath.Join(u.dir, "activation.lock"))
	if err != nil {
		return nil, errors.Join(err, u.clean())
	}
	return func(ctx context.Context, m Manifest, cause error) error {
		defer lease.Close()
		return u.finish(ctx, m, cause)
	}, nil
}

// The installed sandbox can only read this file. A prior installer killed
// before confirmation must not authorize a subsequent boot.
func activationHeld(m Manifest) bool {
	if m.Phase != "activating" || m.ProviderFixture || m.Location != "local" || m.Version != core.Version {
		return false
	}
	f, err := os.Open(filepath.Join(m.Root, ".rollback-076", "activation.lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

func (u *legacyUpgrade) stage() error {
	if err := os.Mkdir(u.dir, 0700); err != nil {
		return err
	}
	for name, h := range u.prior.Files {
		if err := copyVerified(u.prior.Root, u.dir, name, h, 0600); err != nil {
			return errors.Join(err, u.clean())
		}
	}
	if err := core.WritePrivateJSON(filepath.Join(u.dir, "install.json"), u.prior); err != nil {
		return errors.Join(err, u.clean())
	}
	return nil
}

func (u *legacyUpgrade) clean() error {
	for name := range u.prior.Files {
		if err := os.Remove(filepath.Join(u.dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Remove(filepath.Join(u.dir, "activation.lock")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(filepath.Join(u.dir, "install.json")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Remove(u.dir)
}

func (u *legacyUpgrade) confirm(ctx context.Context, m Manifest) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		c, err := core.NewClient(ctx, m.Data)
		if err == nil {
			var h core.Health
			err = c.Do(ctx, "GET", core.RestartProbePath, nil, &h)
			c.Close()
			if err == nil {
				if bytesDigest([]byte("core.sqlite\x00"+h.InstanceID)) != u.identity || h.Version != m.Version || h.MiningStartupIssue != "" {
					return errors.New("unexpected Core after upgrade")
				}
				if paperProtectionReady(c.Endpoint.InstanceID, h) {
					return verify(m)
				}
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("protected startup not confirmed")
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (u *legacyUpgrade) restore() error {
	m := u.prior
	now, err := profileDigests(m.Data)
	if err != nil || !maps.Equal(now, u.state) {
		return errors.New("profile changed or unreadable; refusing older reader")
	}
	saved := m
	saved.Root = u.dir
	if err = verify(saved); err != nil {
		return err
	}
	for name, h := range u.next {
		got, e := digest(filepath.Join(m.Root, name))
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || got != h && got != m.Files[name] {
			return errors.New("unexpected installation change during activation")
		}
	}
	for name, h := range m.Files {
		mode := os.FileMode(0600)
		if name == engineName || name == desktopName {
			mode = 0700
		}
		if err = copyVerified(u.dir, m.Root, name, h, mode); err != nil {
			return err
		}
	}
	for name, h := range u.next {
		if _, ok := m.Files[name]; ok {
			continue
		}
		path := filepath.Join(m.Root, name)
		got, e := digest(path)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || got != h {
			return errors.New("unrecognized upgrade file")
		}
		if err = os.Remove(path); err != nil {
			return err
		}
	}
	if err = verify(m); err != nil {
		return err
	}
	return writeSwapReceipt(m)
}

func (u *legacyUpgrade) finish(ctx context.Context, m Manifest, cause error) error {
	if cause == nil {
		cause = u.confirm(ctx, m)
	}
	receipt := filepath.Join(m.Root, "install.json")
	if cause == nil {
		m.Phase = "ready"
		if cause = core.WritePrivateJSON(receipt, m); cause == nil {
			return u.clean()
		}
	}
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	err := stop(recovery, m)
	if err == nil {
		if u.prior.Files[shortcutName] == "" {
			err = removeShortcut(m)
		}
		if err == nil {
			err = coldPair(u.prior, u.restore)
		}
	}
	if err == nil {
		err = register(recovery, u.prior)
	}
	if err == nil && u.prior.Autostart {
		err = enable(recovery, u.prior)
	}
	if err != nil {
		return errors.Join(cause, fmt.Errorf("keep stopped for recovery; retained prior installation in %s: %w", u.dir, err))
	}
	return errors.Join(fmt.Errorf("upgrade failed; restored stopped 0.7.6 installation: %w", cause), u.clean())
}
