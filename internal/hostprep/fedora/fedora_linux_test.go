package fedora

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPrepareFedora(t *testing.T) {
	const (
		pair    = "fapolicyd-selinux\nfapolicyd\n"
		missing = "LoadState=not-found\nActiveState=inactive"
		masked  = "LoadState=masked\nActiveState=inactive"
		active  = "LoadState=masked\nActiveState=active"
		mask    = "/usr/bin/pkexec --disable-internal-agent /usr/bin/systemctl --system mask fapolicyd.service"
		install = "/usr/bin/pkexec --disable-internal-agent /usr/bin/dnf install --assumeyes --setopt=install_weak_deps=False --setopt=*.includepkgs=fapolicyd,fapolicyd-selinux --setopt=*.gpgcheck=1 fapolicyd fapolicyd-selinux"
		reload  = "/usr/bin/pkexec --disable-internal-agent /usr/bin/systemctl --system daemon-reload"
	)
	for _, tc := range []struct {
		name string
		ok   bool
		want []string
	}{
		{"other", true, nil}, {"root", false, nil}, {"cancel", false, nil}, {"partial", false, nil}, {"policy", false, nil}, {"override", false, nil},
		{"active", false, nil}, {"disabled", false, nil}, {"runtimeMask", false, nil}, {"missingUnit", false, nil}, {"rpmFailure", false, nil}, {"busFailure", false, nil},
		{"existing", true, nil}, {"denied", false, []string{mask}}, {"ignoredMask", false, []string{mask}}, {"changed", false, []string{mask}},
		{"installFailed", false, []string{mask, install}}, {"partialAfter", false, []string{mask, install}},
		{"activated", false, []string{mask, install, reload}}, {"resume", true, []string{install, reload}}, {"fresh", true, []string{mask, install, reload}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, fedoraMask)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			setMask := func() {
				if err := os.Symlink("/dev/null", path); err != nil {
					t.Fatal(err)
				}
			}
			release := "ID=\"fedora\"\n"
			pkgs, unit, uid := "", missing, 1000
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tc.name {
			case "other":
				release = "ID=rocky\nID_LIKE=fedora\n"
			case "root":
				uid = 0
			case "cancel":
				cancel()
			case "partial":
				pkgs = "fapolicyd"
			case "policy", "override":
				name := "etc/fapolicyd"
				if tc.name == "override" {
					name = fedoraMask + ".d"
				}
				if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
					t.Fatal(err)
				}
			case "active":
				unit = active
			case "disabled":
				unit = "LoadState=loaded\nActiveState=inactive"
			case "runtimeMask":
				unit = masked
			case "missingUnit":
				pkgs = pair
			case "existing":
				pkgs = pair
				unit = masked
				setMask()
			case "resume":
				unit = masked
				setMask()
			}
			if err := os.WriteFile(filepath.Join(root, "etc/os-release"), []byte(release), 0600); err != nil {
				t.Fatal(err)
			}
			var got []string
			var checks int
			run := func(_ context.Context, tool string, args ...string) ([]byte, error) {
				line := tool + " " + strings.Join(args, " ")
				switch line {
				case "/usr/bin/rpm -qa --queryformat %{NAME}\\n fapolicyd*":
					if tc.name == "rpmFailure" {
						return nil, errors.New("rpm unavailable")
					}
					return []byte(pkgs), nil
				case "/usr/bin/systemctl --system show --property=LoadState,ActiveState fapolicyd.service":
					checks++
					if tc.name == "busFailure" {
						return nil, errors.New("no system bus")
					}
					return []byte(unit + "\n"), nil
				}
				got = append(got, line)
				switch line {
				case mask:
					if tc.name == "denied" {
						return nil, errors.New("denied")
					}
					if tc.name != "ignoredMask" {
						setMask()
						unit = masked
					}
					if tc.name == "changed" {
						pkgs = "fapolicyd"
					}
				case install:
					if unit != masked || checks == 0 {
						t.Fatal("installed without checking mask")
					}
					if tc.name == "installFailed" {
						return nil, errors.New("dnf failed")
					}
					pkgs = pair
					if tc.name == "partialAfter" {
						pkgs = "fapolicyd-selinux"
					}
				case reload:
					if tc.name == "activated" {
						unit = active
					}
				default:
					t.Fatal("unexpected host command", line)
				}
				return nil, nil
			}
			err := prepareFedora(ctx, root, uid, run)
			if (err == nil) != tc.ok || !slices.Equal(got, tc.want) {
				t.Fatalf("err=%v elevated=%v", err, got)
			}
			if tc.name == "fresh" {
				got = nil
				if err = prepareFedora(ctx, root, uid, run); err != nil || len(got) > 0 {
					t.Fatal("repeat", err, got)
				}
			}
		})
	}
}
