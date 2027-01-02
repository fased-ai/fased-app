// Package localinstall owns ordinary-user installation and the authenticated
// app-only replacement adapter. Install retry never selects another release;
// replacement requires the separate typed controller/fence transaction. The
// package never runs as root or restores application/signer data.
package localinstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/privateaccess"
)

var ErrRecoveryRequired = errors.New("Upgrade paused before stopping services. Use System to save a new verified encrypted backup with custody keys and candle history. Keep the protected signer and Paper Core running. If this version cannot confirm the backup, preserve the existing installation.")

type Paths struct{ Root, Data string }
type Options struct {
	SetupProtection                                 func(context.Context, Paths) error
	SelectBackup                                    func(context.Context) (string, error)
	ApplicationSequence                             uint64
	ApplicationReleaseSHA256                        string
	Engine, Desktop, Listen, PublicOrigin, Location string
	EngineSHA256, DesktopSHA256                     string
	Start, Autostart                                bool
	Upgrade                                         bool
	AllowDowngrade                                  bool
	ProviderFixture                                 bool // Controlled installer harness only; never a wizard choice.
}
type Manifest struct {
	ApplicationSequence      uint64            `json:"applicationSequence,omitempty"`
	ApplicationReleaseSHA256 string            `json:"applicationReleaseSha256,omitempty"`
	Location                 string            `json:"location,omitempty"`
	Schema                   int               `json:"schema"`
	Phase                    string            `json:"phase"`
	Version                  string            `json:"version"`
	Root                     string            `json:"root"`
	Data                     string            `json:"data"`
	Files                    map[string]string `json:"files"`
	Autostart                bool              `json:"autostart"`
	Listen                   string            `json:"listen,omitempty"`
	PublicOrigin             string            `json:"publicOrigin,omitempty"`
	ProviderFixture          bool              `json:"providerFixture,omitempty"`
}
type State struct {
	ReadOnly      bool   `json:"readOnly,omitempty"`
	LegacyReceipt string `json:"legacyReceipt,omitempty"`
	UpdateBlocked bool   `json:"-"`
	Installed     bool   `json:"installed"`
	Active        bool   `json:"active"`
	Autostart     bool   `json:"autostart"`
	Location      string `json:"location,omitempty"`
	URL           string `json:"url,omitempty"`
}

// Validate rejects bad paths/listeners before an installer authorizes OS work.
func Validate(p Paths, o Options) error {
	if err := validateProviderFixtureOptions(o); err != nil {
		return err
	}
	p, e := normalize(p)
	if e != nil {
		return e
	}
	_, e = definition(p, o)
	return e
}

func validateProviderFixtureOptions(o Options) error {
	if o.ProviderFixture && (runtime.GOOS != "linux" || o.Location == "remote" || o.PublicOrigin != "") {
		return errors.New("provider fixture requires an isolated Linux Local installation")
	}
	return nil
}

func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	data, err := core.DefaultDataDir()
	if err != nil {
		return Paths{}, err
	}
	return Paths{Root: defaultRoot(home), Data: data}, nil
}
func normalize(p Paths) (Paths, error) {
	var err error
	p.Root, err = filepath.Abs(p.Root)
	if err != nil {
		return p, err
	}
	p.Data, err = filepath.Abs(p.Data)
	if err != nil {
		return p, err
	}
	if strings.ContainsAny(p.Root+p.Data, "\r\n\x00") || p.Root == string(filepath.Separator) || p.Root == p.Data {
		return p, errors.New("installation and data must be separate explicit directories")
	}
	for _, pair := range [][2]string{{p.Root, p.Data}, {p.Data, p.Root}} {
		rel, e := filepath.Rel(pair[0], pair[1])
		if e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return p, errors.New("application and data directories must not contain one another")
		}
	}
	return p, nil
}
func digest(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("refusing a non-regular installation file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func bytesDigest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func validExpectedDigest(value string) bool {
	if len(value) != sha256.Size*2 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

var errLegacySigner = errors.New("0.1.10 signer installation is read-only; automatic changes are unsupported")

func Load(paths Paths) (Manifest, error) {
	p, err := normalize(paths)
	if err != nil {
		return Manifest{}, err
	}
	data, err := core.ReadPrivateFile(filepath.Join(p.Root, "install.json"))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if json.Unmarshal(data, &m) != nil || m.Schema != 1 || (m.Location != "" && m.Location != "local" && m.Location != "remote") || m.Root != p.Root || m.Data != p.Data || (m.Phase != "preparing" && m.Phase != "activating" && m.Phase != "ready" && m.Phase != "removing") {
		return m, errors.New("unknown installation receipt; refusing mutation")
	}
	if (m.ApplicationSequence == 0) != (m.ApplicationReleaseSHA256 == "") || m.ApplicationReleaseSHA256 != "" && !validExpectedDigest(m.ApplicationReleaseSHA256) {
		return m, errors.New("invalid installed application release identity")
	}
	legacy := runtime.GOOS == "linux" && m.Version == "0.1.10" && m.Location == "local" && m.Phase == "ready" && !m.ProviderFixture && m.PublicOrigin == "" && m.Files["fased-signer"] != ""
	for name := range m.Files {
		if legacy && name == "fased-signer" {
			continue
		}
		if name != engineName && name != desktopName && name != definitionName && name != shortcutName {
			return m, errors.New("unknown installation file in receipt")
		}
	}
	if m.Files[engineName] == "" || m.Files[definitionName] == "" {
		return m, errors.New("incomplete installation identity")
	}
	if legacy {
		if err := verify(m); err != nil {
			return m, err
		}
		return m, errLegacySigner
	}
	return m, nil
}
func verify(m Manifest) error {
	for name, want := range m.Files {
		got, err := digest(filepath.Join(m.Root, name))
		if err != nil || got != want {
			return fmt.Errorf("installed %s changed or is missing; refusing service mutation", name)
		}
	}
	return nil
}

// The launcher invokes this only after enforcing the installed namespace.
// A flag alone cannot adopt a writable/unclassified application as a fixture.
func CheckProviderFixture(paths Paths, requested bool) error {
	image, err := os.Executable()
	if err != nil {
		return err
	}
	return checkProviderFixture(paths, requested, image)
}

func checkProviderFixture(paths Paths, requested bool, image string) error {
	m, err := Load(paths)
	if err != nil {
		return err
	}
	if (m.Phase != "ready" && !activationHeld(m)) || m.ProviderFixture != requested || requested && (m.Location == "remote" || m.PublicOrigin != "") || image != filepath.Join(m.Root, engineName) {
		return errors.New("provider fixture differs from the immutable Local installation")
	}
	if requested {
		unit, err := definition(Paths{Root: m.Root, Data: m.Data}, Options{Listen: m.Listen, PublicOrigin: m.PublicOrigin, Location: m.Location, ProviderFixture: true})
		if err != nil || bytesDigest(unit) != m.Files[definitionName] {
			return errors.New("provider fixture differs from the generated Local service")
		}
	}
	return verify(m)
}
func parseSemverTriple(v string) ([3]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	if out == ([3]int{0, 0, 0}) {
		return [3]int{}, false
	}
	return out, true
}

func isSemverDowngrade(current, next string) bool {
	cur, okCur := parseSemverTriple(current)
	nxt, okNxt := parseSemverTriple(next)
	if !okCur || !okNxt {
		return false
	}
	for i := 0; i < 3; i++ {
		if nxt[i] != cur[i] {
			return nxt[i] < cur[i]
		}
	}
	return false
}

// CheckRollbackState runs before service shutdown or replacement. A valid
// generation digest does not establish reader or protected signer compatibility.
func CheckRollbackState(data, previous string) error {
	if err := core.CheckStandaloneUpdate(data); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(data, "core.sqlite")); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		if _, ok := parseSemverTriple(previous); !ok || isSemverDowngrade("0.1.11", previous) {
			return errors.New("previous reader is incompatible with current Core state")
		}
	}
	protected, err := ProtectedLocalSigner(data)
	if err != nil {
		return err
	}
	if protected {
		if _, ok := parseSemverTriple(previous); !ok || isSemverDowngrade("0.7.7", previous) {
			return errors.New("previous Linux Local version cannot safely recover the protected signer")
		}
	}
	return nil
}

func ProtectedLocalSigner(data string) (bool, error) {
	if runtime.GOOS != "linux" {
		return false, nil
	}
	_, err := os.Lstat(filepath.Join(data, "signer-vault", "signer-master.key.sealed"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func Install(ctx context.Context, paths Paths, options Options) (result Manifest, resultErr error) {
	if err := validateProviderFixtureOptions(options); err != nil {
		return Manifest{}, err
	}
	if (options.ApplicationSequence == 0) != (options.ApplicationReleaseSHA256 == "") || options.ApplicationReleaseSHA256 != "" && !validExpectedDigest(options.ApplicationReleaseSHA256) {
		return Manifest{}, errors.New("paired authenticated initial release identity required")
	}
	if err := supported(); err != nil {
		return Manifest{}, err
	}
	p, err := normalize(paths)
	if err != nil {
		return Manifest{}, err
	}
	if err := core.CheckStandaloneUpdate(p.Data); err != nil {
		return Manifest{}, err
	}
	if options.Listen == "" {
		options.Listen = "127.0.0.1:7331"
	}
	unit, err := definition(p, options)
	if err != nil {
		return Manifest{}, err
	}
	engineHash, err := digest(options.Engine)
	if err != nil {
		return Manifest{}, err
	}
	if options.EngineSHA256 != "" && (!validExpectedDigest(options.EngineSHA256) || engineHash != options.EngineSHA256) {
		return Manifest{}, errors.New("application differs from the verified bundle; acquire the same intact bundle before retrying")
	}
	if options.DesktopSHA256 != "" && (options.Desktop == "" || !validExpectedDigest(options.DesktopSHA256)) {
		return Manifest{}, errors.New("verified desktop digest requires the selected desktop binary")
	}
	files := map[string]string{engineName: engineHash, definitionName: bytesDigest(unit)}
	if options.Desktop != "" {
		files[desktopName], err = digest(options.Desktop)
		if err != nil {
			return Manifest{}, err
		}
		if options.DesktopSHA256 != "" && files[desktopName] != options.DesktopSHA256 {
			return Manifest{}, errors.New("desktop differs from the verified bundle; acquire the same intact bundle before retrying")
		}
		if b := shortcutDefinition(p); len(b) > 0 {
			files[shortcutName] = bytesDigest(b)
		}
	}
	// Verification precedes every installation/state mutation. Keep the chosen
	// source digests through staged copying so later source replacement cannot
	// widen the caller's verified bundle selection.
	if err = core.EnsurePrivateDirectory(p.Root); err != nil {
		return Manifest{}, err
	}
	lock, err := core.LockInstance(filepath.Join(p.Root, "install.lock"))
	if err != nil {
		return Manifest{}, errors.New("another installation operation is active")
	}
	defer lock.Close()
	if err = core.EnsurePrivateDirectory(p.Data); err != nil {
		return Manifest{}, err
	}
	upgrading := false
	var finish func(context.Context, Manifest, error) error
	var oldFiles map[string]string
	var oldManifest Manifest
	m, loadErr := Load(p)
	if loadErr == nil {
		if _, pending := os.Lstat(filepath.Join(p.Root, ".rollback-076")); m.Phase == "activating" || !os.IsNotExist(pending) {
			return m, errors.New("unconfirmed installation; keep stopped for recovery")
		}
		if m.ProviderFixture != options.ProviderFixture {
			return m, errors.New("installation provider mode differs; preserve the existing installation")
		}
		if options.ApplicationSequence != 0 && (m.ApplicationSequence != options.ApplicationSequence || m.ApplicationReleaseSHA256 != options.ApplicationReleaseSHA256) {
			return m, errors.New("existing installation release identity differs; use authenticated update, never relabel install retry")
		}
		if m.Phase == "removing" {
			return m, errors.New("unfinished uninstall; resume uninstall before installing")
		}
		filesMatch := sameFiles(m.Files, files)
		if !filesMatch {
			if !options.Upgrade {
				return m, errors.New("installation differs; use --upgrade with a verified bundle to replace the existing installation")
			}
			if m.Phase != "ready" {
				return m, errors.New("existing installation is not ready; resolve it before upgrading")
			}
			if m.Location != options.Location {
				return m, errors.New("installation location differs; preserve the existing installation")
			}
			if !options.AllowDowngrade {
				if isSemverDowngrade(m.Version, core.Version) {
					return m, fmt.Errorf("refusing downgrade from %s to %s without explicit downgrade authorization", m.Version, core.Version)
				}
				if options.ApplicationSequence != 0 && m.ApplicationSequence != 0 && options.ApplicationSequence < m.ApplicationSequence {
					return m, fmt.Errorf("refusing application sequence rollback from %d to %d", m.ApplicationSequence, options.ApplicationSequence)
				}
			}
			if err = verify(m); err != nil {
				return m, err
			}
			if options.Location == "local" && !options.ProviderFixture && options.SelectBackup != nil {
				if err = checkUpgradeBackup(ctx, p, options.SelectBackup); err != nil {
					return m, err
				}
			}
			finish, err = guardLegacyUpgrade(ctx, m, options, files)
			if err != nil {
				return m, err
			}
			if finish != nil {
				defer func() {
					resultErr = finish(ctx, m, resultErr)
					if resultErr == nil {
						result.Phase = "ready"
					}
				}()
			}
			if options.Start || options.Autostart || m.Autostart {
				if m.Files[definitionName] != files[definitionName] {
					if err = unregister(ctx, m); err != nil {
						return m, err
					}
				} else if err = stop(ctx, m); err != nil {
					return m, err
				}
			}
			oldFiles = m.Files
			oldManifest = m
			preserveAutostart := !options.Autostart && oldManifest.Autostart && oldFiles[definitionName] == files[definitionName]
			m.Phase = "preparing"
			m.Version = core.Version
			m.Files = files
			m.Listen = options.Listen
			m.PublicOrigin = options.PublicOrigin
			m.Autostart = preserveAutostart
			if err = core.WritePrivateJSON(filepath.Join(p.Root, "install.json"), m); err != nil {
				return m, err
			}
			upgrading = true
		} else if m.Phase == "preparing" && options.Upgrade {
			upgrading = true
		}
	} else {
		if !errors.Is(loadErr, os.ErrNotExist) {
			return m, loadErr
		}
		entries, err := os.ReadDir(p.Root)
		if err != nil {
			return m, err
		}
		for _, entry := range entries {
			// Private access removal leaves its lock inode behind. Reuse it
			// only while idle, without unlinking a concurrent writer's lock.
			if entry.Name() == "access.lock" {
				info, err := entry.Info()
				if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
					return m, errors.New("unexpected private access lock")
				}
				access, err := core.LockInstance(filepath.Join(p.Root, entry.Name()))
				if err != nil {
					return m, fmt.Errorf("cannot lock private access during reinstall: %w", err)
				}
				defer access.Close()
				continue
			}
			if entry.Name() != "install.lock" {
				return m, errors.New("installation directory contains unclassified files; refusing adoption")
			}
		}
		// Only prompt after the package, target and both private directories
		// have passed validation. No manifest or service on refusal.
		if options.Location == "local" && (options.Start || options.Autostart) && !options.ProviderFixture {
			if err = localProtection(ctx, p, options); err != nil {
				return m, err
			}
		}
		m = Manifest{ApplicationSequence: options.ApplicationSequence, ApplicationReleaseSHA256: options.ApplicationReleaseSHA256, Schema: 1, Phase: "preparing", Version: core.Version, Root: p.Root, Data: p.Data, Files: files, Listen: options.Listen, PublicOrigin: options.PublicOrigin, Location: options.Location, ProviderFixture: options.ProviderFixture}
		if err = core.WritePrivateJSON(filepath.Join(p.Root, "install.json"), m); err != nil {
			return m, err
		}
	}
	if m.Phase == "preparing" {
		for name, hash := range files {
			target := filepath.Join(p.Root, name)
			if got, err := digest(target); err == nil {
				if got == hash {
					continue
				}
				if !upgrading {
					return m, errors.New("partial installation differs; preserve it for inspection")
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return m, err
			}
			if name == definitionName || name == shortcutName {
				b := unit
				if name == shortcutName {
					b = shortcutDefinition(p)
				}
				err = writeNew(target, strings.NewReader(string(b)), 0600, hash)
			} else {
				source := options.Engine
				if name == desktopName {
					source = options.Desktop
				}
				var f *os.File
				f, err = os.Open(source)
				if err == nil {
					err = writeNew(target, f, 0700, hash)
					f.Close()
				}
			}
			if err != nil {
				return m, err
			}
			if got, err := digest(target); err != nil || got != hash {
				return m, errors.New("copied application identity mismatch")
			}
		}
		if len(oldFiles) > 0 {
			if oldFiles[shortcutName] != "" && files[shortcutName] == "" {
				_ = removeShortcut(oldManifest)
			}
			for name := range oldFiles {
				if files[name] == "" {
					if err = removeInstalledFile(filepath.Join(p.Root, name)); err != nil {
						return m, err
					}
				}
			}
		}
		m.Phase = "ready"
		if finish != nil {
			m.Phase = "activating"
		}
		if err = core.WritePrivateJSON(filepath.Join(p.Root, "install.json"), m); err != nil {
			return m, err
		}
	}
	if err = verify(m); err != nil {
		return m, err
	}
	if err = registerShortcut(m); err != nil {
		return m, err
	}
	if options.Start || options.Autostart {
		if err = register(ctx, m); err != nil {
			return m, err
		}
	}
	if options.Autostart {
		if err = enable(ctx, m); err != nil {
			return m, err
		}
		m.Autostart = true
		if err = core.WritePrivateJSON(filepath.Join(p.Root, "install.json"), m); err != nil {
			return m, err
		}
	}
	if options.Start {
		err = start(ctx, m)
	}
	return m, err
}
func writeNew(path string, in io.Reader, mode os.FileMode, expected string) (result error) {
	if !validExpectedDigest(expected) {
		return errors.New("verified installation digest required before staging")
	}
	stage := filepath.Join(filepath.Dir(path), ".staging-"+filepath.Base(path))
	// A preparing receipt owns this exact staging name. A killed first install
	// may leave an incomplete copy; retry removes it without touching app data.
	if info, err := os.Lstat(stage); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return errors.New("unclassified installation staging file")
		}
		if err = os.Remove(stage); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() {
		if result != nil {
			_ = os.Remove(stage)
		}
	}()
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), in)
	if err = errors.Join(copyErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return errors.New("source changed while copying; no application file was published; retry the verified bundle")
	}
	return replaceFile(stage, path)
}

func sameFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func replaceFile(stage, target string) error {
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 30
	}
	var err error
	for i := 0; i < attempts; i++ {
		if err = os.Rename(stage, target); err == nil {
			return nil
		}
		if runtime.GOOS == "windows" {
			backup := target + ".old"
			_ = os.Remove(backup)
			if moveErr := os.Rename(target, backup); moveErr == nil {
				if err = os.Rename(stage, target); err == nil {
					_ = os.Remove(backup)
					return nil
				}
				_ = os.Rename(backup, target)
			}
		}
		if i+1 < attempts {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return err
}
func Start(ctx context.Context, paths Paths) error {
	m, lock, err := locked(paths)
	if err != nil {
		return err
	}
	defer lock.Close()
	if m.Phase != "ready" {
		return errors.New("installation is not complete")
	}
	if err = register(ctx, m); err != nil {
		return err
	}
	return start(ctx, m)
}
func Stop(ctx context.Context, paths Paths) error {
	m, lock, err := locked(paths)
	if err != nil {
		return err
	}
	defer lock.Close()
	return stop(ctx, m)
}
func locked(paths Paths) (Manifest, *core.InstanceLock, error) {
	p, err := normalize(paths)
	if err != nil {
		return Manifest{}, nil, err
	}
	if err = core.EnsurePrivateDirectory(p.Root); err != nil {
		return Manifest{}, nil, err
	}
	lock, err := core.LockInstance(filepath.Join(p.Root, "install.lock"))
	if err != nil {
		return Manifest{}, nil, errors.New("another installation operation is active")
	}
	m, err := Load(p)
	if err == nil {
		err = verify(m)
	}
	if err != nil {
		lock.Close()
		return m, nil, err
	}
	return m, lock, nil
}
func Status(ctx context.Context, paths Paths) (State, error) {
	m, err := Load(paths)
	if err != nil {
		return State{}, err
	}
	if err = verify(m); err != nil {
		return State{}, err
	}
	result, e := status(ctx, m)
	result.Location = m.Location
	return result, e
}

// RecordEngineSwap updates install.json atomically under install.lock after an
// authenticated self-update swaps the installed engine binary on disk.
func RecordEngineSwap(paths Paths, newVersion, newEngineSHA256 string) (Manifest, error) {
	wantDigest := strings.ToLower(strings.TrimSpace(newEngineSHA256))
	if !validExpectedDigest(wantDigest) {
		return Manifest{}, errors.New("valid 64-hex SHA-256 digest required for swapped engine")
	}
	p, err := normalize(paths)
	if err != nil {
		return Manifest{}, err
	}
	lock, err := core.LockInstance(filepath.Join(p.Root, "install.lock"))
	if err != nil {
		return Manifest{}, errors.New("another installation operation is active")
	}
	defer lock.Close()
	m, err := Load(p)
	if err != nil {
		return Manifest{}, err
	}
	actual, err := digest(filepath.Join(m.Root, engineName))
	if err != nil {
		return Manifest{}, err
	}
	if actual != wantDigest {
		return Manifest{}, fmt.Errorf("on-disk %s digest mismatch after swap: got %s want %s", engineName, actual, wantDigest)
	}
	if m.Files == nil {
		m.Files = make(map[string]string)
	}
	m.Files[engineName] = wantDigest
	if trimmed := strings.TrimSpace(newVersion); trimmed != "" {
		m.Version = trimmed
	}
	if err := verify(m); err != nil {
		return Manifest{}, err
	}
	if err := writeSwapReceipt(m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}
func Uninstall(ctx context.Context, paths Paths) error {
	m, err := Load(paths)
	if err != nil {
		return err
	}
	lockPath := filepath.Join(m.Root, "install.lock")
	lock, err := core.LockInstance(lockPath)
	if err != nil {
		return err
	}
	lockClosed := false
	defer func() {
		if !lockClosed {
			_ = lock.Close()
		}
	}()
	if m.Phase != "removing" {
		if err = verify(m); err != nil {
			return err
		}
		if err = privateaccess.System().Remove(ctx, m.Root); err != nil {
			return err
		}
		if err = removeShortcut(m); err != nil {
			return err
		}
		if err = unregister(ctx, m); err != nil {
			return err
		}
		m.Phase = "removing"
		if err = core.WritePrivateJSON(filepath.Join(m.Root, "install.json"), m); err != nil {
			return err
		}
	} else {
		for name, want := range m.Files {
			got, e := digest(filepath.Join(m.Root, name))
			if errors.Is(e, os.ErrNotExist) {
				continue
			}
			if e != nil || got != want {
				return errors.New("remaining uninstall file differs; refusing removal")
			}
		}
	}
	// Only digest-verified application files are removed. The SQLite directory and
	// unclassified files are deliberately outside this deletion inventory.
	for name := range m.Files {
		if err = removeInstalledFile(filepath.Join(m.Root, name)); err != nil {
			return err
		}
	}
	if err = os.Remove(filepath.Join(m.Root, "install.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = lock.Close()
	lockClosed = true
	_ = os.Remove(lockPath)
	_ = os.Remove(m.Root)
	return nil
}

func removeInstalledFile(path string) error {
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 30
	}
	var err error
	for i := 0; i < attempts; i++ {
		err = os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if i+1 < attempts {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return err
}

func EngineName() string  { return engineName }
func DesktopName() string { return desktopName }
