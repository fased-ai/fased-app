package fedora

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const currentEngine = "57fd8e73aa7d6e0a4edc53ea96ebb8650d7d30de3ba3a82b453955129cded9a2"
const backupEngine = "235329475755c7971b0936ac00dbfa21f36e3c130383214e925bedae151d6a77"

func serviceState() (string, error) {
	out, err := exec.Command(fedoraSystemctl, "--system", "show", "-p", "LoadState", "-p", "ActiveState", "-p", "UnitFileState", "-p", "FragmentPath", "-p", "DropInPaths", fedoraUnit).Output()
	if err != nil {
		return "", err
	}
	return classify(string(out))
}
func classify(raw string) (string, error) {
	fields := map[string]string{}
	for line := range strings.Lines(raw) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			return "", errors.New("unexpected unit data")
		}
		if _, dup := fields[k]; dup {
			return "", errors.New("duplicate field")
		}
		fields[k] = v
	}
	for _, key := range []string{"LoadState", "ActiveState", "UnitFileState", "FragmentPath", "DropInPaths"} {
		if _, ok := fields[key]; !ok {
			return "", errors.New("incomplete unit data")
		}
	}
	if v, ok := fields["DropInPaths"]; !ok || v != "" {
		return "", errors.New("administrator overrides present")
	}
	switch fields["LoadState"] + " " + fields["UnitFileState"] + " " + fields["ActiveState"] + " " + fields["FragmentPath"] {
	case "not-found  inactive ":
		return "not-found inactive", nil
	case "masked masked inactive /etc/systemd/system/fapolicyd.service", "masked masked inactive /dev/null":
		return "masked inactive", nil
	case "loaded enabled active /usr/lib/systemd/system/fapolicyd.service":
		return "enabled active", nil
	}
	return "", errors.New("unrecognized service configuration")
}

func pinned(path, pin string) bool {
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
		return false
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 128<<20 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return err == nil && fmt.Sprintf("%x", h.Sum(nil)) == pin
}

// MigratedOwner checks the reviewed standalone migration. The separate signer does not necessarily use the Core path. Refuse indirection,
// multiple commands and unreviewed migrations. No owner profile is opened.
func MigratedOwner(home string) error {
	root := filepath.Join(home, ".local")
	for unit, path := range map[string]string{
		"fased-app.service":    filepath.Join(root, "bin/fased-app"),
		"fased-signer.service": filepath.Join(root, "libexec/fased-signer-"+currentEngine),
	} {
		b, err := exec.Command(fedoraSystemctl, "--user", "show", "-p", "ExecStart", "--value", unit).Output()
		if err != nil || !strings.HasPrefix(string(b), "{ path="+path+" ;") || strings.Count(string(b), "{ path=") != 1 || !pinned(path, currentEngine) {
			return errors.New("installed engine mismatch")
		}
	}
	if !pinned(filepath.Join(root, "share/fased-maintenance/077073a-235329475755/fased-app.offline"), backupEngine) {
		return errors.New("fallback unavailable")
	}
	return nil
}

func zenity(mode, body string) error {
	args := []string{mode, "--no-markup", "--title=Fased · Device protection", "--width=490", "--text=" + body}
	if mode == "--question" {
		args = append(args, "--default-cancel", "--ok-label=Enable device protection", "--cancel-label=Cancel")
	}
	return exec.Command("/usr/bin/zenity", args...).Run()
}

// Dismissing an error dialog confirms only that the message was shown.
// Both desktop entrypoints use the returned error to set their exit status.
func reportFailure(show func(string, string) error, message string) error {
	if err := show("--error", message); err != nil {
		return err
	}
	return errors.New(message)
}

func guideDevice(d device, ask func(string, string) error) error {
	state, err := d.state()
	if err != nil || d.check() != nil {
		return reportFailure(ask, "Protection paused. This installer requires the reviewed Fedora 45 Paper installation, its approved Core, signer and fallback, and an unchanged service configuration.")
	}
	if state != "enabled active" {
		if err := ask("--question", "Block the retired Fased engine 48af0fa715c6… on monitored filesystems for all users? Other builds and already running processes are outside this check.\n\nFedora may ask for administrator authentication several times. Setup installs fapolicyd, preserves the inactive Fedora rules separately and starts a targeted policy now and at boot. It checks a harmless file in your home folder.\n\nContinue only if your backup is verified and you have independent administrator recovery access. No Fased services will restart."); err != nil {
			return err
		}
	}
	if state == "enabled active" {
		err = d.verify()
	} else {
		err = d.enable()
	}
	if err != nil {
		msg := "Protection could not be verified. Keep retired copies offline. Setup may have left packages or rules staged. No Fased data was changed."
		if errors.Is(err, errUnconfirmed) {
			msg = "Protection status unknown. Setup could not confirm that the service stopped. Keep this session open and use administrator recovery before restarting."
		}
		return reportFailure(ask, msg)
	}
	return ask("--info", "Device protection is active and enabled at boot. The retired engine rules match. Fedora blocked the test file and allowed the control in your home folder. Other drives, unknown builds and a restart have not been tested.")
}

// DeviceDialog is a separate interactive installer action. It never starts
// Fased, requests owner credentials, or accepts network or profile arguments.
func DeviceDialog(check func() error) error {
	if os.Geteuid() == 0 {
		return errors.New("use the desktop account")
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return errors.New("private home unavailable")
	}
	release, err := os.ReadFile("/etc/os-release")
	if err != nil || !strings.Contains(string(release), "\nID=fedora\n") || !strings.Contains(string(release), "\nVERSION_ID=45\n") {
		return reportFailure(zenity, "Device protection requires Fedora 45.")
	}
	dir, err := os.Open(home)
	if err != nil {
		return err
	}
	defer dir.Close()
	if syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return reportFailure(zenity, "A protection check is already in progress.")
	}
	d := device{state: serviceState, run: authorize, check: check, test: func(b bool) error { return testMount(home, b) }, stage: func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		if err := PrepareFedora(ctx); err != nil {
			return err
		}
		b, err := exec.Command("/usr/bin/rpm", "-q", "fapolicyd").Output()
		if err != nil || strings.TrimSpace(string(b)) != "fapolicyd-2.0.2-1.fc45.x86_64" {
			return fmt.Errorf("unsupported package")
		}
		return nil
	}}
	return guideDevice(d, zenity)
}

// VersionDialog only reads the current install and private health status.
// It cannot stage packages, authorize a command or start a second instance.
func VersionDialog(check func() error) error {
	if os.Geteuid() == 0 {
		return errors.New("use the desktop account")
	}
	return showVersion(check, func(mode, body string) error {
		return exec.Command("/usr/bin/zenity", mode, "--no-markup", "--title=Fased · Installed version", "--width=430", "--text="+body).Run()
	})
}

func showVersion(check func() error, show func(string, string) error) error {
	if err := check(); err != nil {
		return reportFailure(show, "Could not confirm the current installation and Paper status. No settings were changed.")
	}
	return show("--info", "The installed Core matches the verified version. Paper services are healthy and financial execution is disabled. The browser and desktop share one local Core.")
}
