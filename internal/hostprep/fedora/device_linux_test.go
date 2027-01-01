package fedora

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Digest inventory from the signature-checked Fedora 45 x86_64 2.0.2-1 RPM.
const stockList = `
89299866fdb5eab35f8ae091e70e4e00c36c5f81359e83df8c3eb8c78270b0f8  /etc/fapolicyd/rules.d/10-languages.rules
84407f705ce9fc2ad7983b1fecf3f1fe4c465217f1b3ce006d60ca2038d0c914  /etc/fapolicyd/rules.d/20-dracut.rules
8c5c6095d92dc60f0d6f1ac534f8ba6ed105459fbc941dc5c5769d380d84e35e  /etc/fapolicyd/rules.d/21-updaters.rules
d839f0eee4626cab2f2525c0ad65ea9e2f23ec99d8e108012483c61c6cbe8332  /etc/fapolicyd/rules.d/30-patterns.rules
69d367328eb4b92392f8deb1339bf72be024fe051e72f1d842840d00e522cb10  /etc/fapolicyd/rules.d/40-bad-elf.rules
7eae78f6452ab78fb143c8e3de14c60c97ebe2fbc779ccc378c2925f3b8ce473  /etc/fapolicyd/rules.d/41-shared-obj.rules
9222842ad601a0d31d6cb1044b27505fced4cfab16d14af6b30cb801565dff1c  /etc/fapolicyd/rules.d/42-trusted-elf.rules
5b059bc347f5b81eb3393b56f41d29a787eed2e77720bc15bc5848a26737d031  /etc/fapolicyd/rules.d/70-trusted-lang.rules
c8dc63bcc2561f720ed860318ebc555784ef1012ae282f1c1cd5ed3de1fd8231  /etc/fapolicyd/rules.d/72-shell.rules
bc8d3a7338c1370a3c94c53bb5e26b1ce13b69fb6d33c9d2a38aaac97429d083  /etc/fapolicyd/rules.d/90-deny-execute.rules
239244b65287a349ba51c01820db8e6f38ce839ea2ff9406cc738d5b65bc45bd  /etc/fapolicyd/rules.d/95-allow-open.rules
`

func TestDeviceProtection(t *testing.T) {
	for _, fault := range []string{"ok", "retry", "cancel", "denied", "extra", "editedcompiled", "badconfig", "parser", "wrongcompiled", "changed", "noexec", "permissive", "maskfailure", "enablefailure", "verifyOnly", "activeMismatch", "interrupted"} {
		t.Run(fault, func(t *testing.T) {
			state := "not-found inactive"
			swapped, written, staged, started := false, false, false, false
			verifyOnly := fault == "verifyOnly" || fault == "activeMismatch"
			if verifyOnly {
				state = "enabled active"
				swapped = true
			}
			if fault == "retry" {
				state = "masked inactive"
				swapped = true
			}
			if fault == "interrupted" {
				state = "masked inactive"
				written = true
			}
			refused := errors.New("refused")
			checks := 0
			compiled := fault == "verifyOnly"
			d := device{stage: func() error { staged = true; state = "masked inactive"; return nil }, state: func() (string, error) { return state, nil },
				check: func() error {
					checks++
					if fault == "changed" && checks >= 3 {
						return refused
					}
					return nil
				},
				test: func(block bool) error {
					if !block && fault == "noexec" || block && (fault == "permissive" || fault == "maskfailure") {
						return refused
					}
					return nil
				}}
			d.run = func(input, tool string, a ...string) (string, error) {
				if verifyOnly && tool != "/usr/bin/sha256sum" && tool != "/usr/bin/find" {
					t.Fatal("attempted change")
				}
				switch tool {
				case "/usr/bin/find":
					if a[0] == base {
						list := "d rules.d\n"
						if swapped || written {
							list += "d fased-reserve\n"
						}
						return list, nil
					}
					if a[0] == active && swapped || a[0] == spare && !swapped && written {
						return "f 01-fased.rules\n", nil
					}
					var list string
					for _, line := range strings.Split(strings.TrimSpace(stockList), "\n") {
						list += "f " + filepath.Base(line) + "\n"
					}
					if fault == "extra" {
						list += "f local.rules\n"
					}
					return list, nil
				case "/usr/bin/sha256sum":
					if len(a) == 11 {
						return strings.ReplaceAll(stockList[1:], active, filepath.Dir(a[0])), nil
					}
					if len(a) == 2 {
						if fault == "badconfig" {
							return "", nil
						}
						return "e3a2760774c6f947a66545a7bb4406e8551d602b14445d92cb46041dcabc5e12  " + a[0] + "\n7dcf82d01db5e992072f19c0f23b1350da675f87bd1f0ea42a36027bbcc25316  " + a[1] + "\n", nil
					}
					if a[0] == base+"compiled.rules" && !compiled {
						if fault == "editedcompiled" {
							return "local override", nil
						}
						return "9854e7e3f66518727d4785b483492af37c8eaeccde2ca5a137a60e07237a80d9  " + a[0] + "\n", nil
					}
					content := policy()
					if a[0] == base+"compiled.rules" && fault != "wrongcompiled" {
						content = header + content
					}
					return digest(content) + "  " + a[0] + "\n", nil
				case "/usr/bin/mkdir":
					if written || swapped {
						return "", refused
					}
				case "/usr/bin/dd":
					if written || input != policy() || a[1] != "conv=excl,fsync" {
						t.Fatal("unsafe write")
					}
					written = true
				case cli:
					if fault == "parser" {
						return "", refused
					}
				case "/usr/bin/mv":
					if !written || swapped || state != "masked inactive" {
						t.Fatal("unsafe exchange")
					}
					swapped = true
				case "/usr/bin/restorecon":
				case "/usr/bin/fagenrules":
					compiled = true
				case fedoraSystemctl:
					switch a[1] {
					case "unmask":
						if fault == "denied" {
							return "", refused
						}
						state = "disabled inactive"
					case "enable":
						if !swapped {
							t.Fatal("premature start")
						}
						if fault == "enablefailure" {
							return "", refused
						}
						started = true
						state = "enabled active"
					case "disable":
						state = "disabled inactive"
					case "mask":
						if fault == "maskfailure" {
							return "", refused
						}
						state = "masked inactive"
					default:
						t.Fatal(a)
					}
				default:
					t.Fatal(tool)
				}
				return "", nil
			}
			var last, body string
			dialogs := 0
			err := guideDevice(d, func(m, b string) error {
				dialogs++
				last = m
				body = b
				if fault == "cancel" {
					return refused
				}
				return nil
			})
			if verifyOnly && (staged || started || dialogs != 1 || state != "enabled active") {
				t.Fatal("active verification changed state or prompted twice")
			}
			if fault == "activeMismatch" {
				if err == nil || last != "--error" {
					t.Fatal("dismissing the error must not certify a stale policy")
				}
				return
			}
			if fault == "cancel" {
				if err == nil || staged || started {
					t.Fatal("cancel reported success or mutated")
				}
				return
			}
			if fault == "ok" || fault == "retry" || fault == "interrupted" || fault == "verifyOnly" {
				if err != nil {
					t.Fatal(err)
				}
				if last != "--info" || state != "enabled active" {
					t.Fatal(last, state)
				}
				return
			}
			if err == nil || last != "--error" || state == "enabled active" {
				t.Fatal(last, state)
			}
			if fault == "maskfailure" {
				if !strings.Contains(body, "unknown") {
					t.Fatal(body)
				}
			} else if started && state != "masked inactive" {
				t.Fatal(state)
			}
		})
	}
}
func TestDeviceState(t *testing.T) {
	raw := "LoadState=not-found\nActiveState=inactive\nFragmentPath=\nDropInPaths=\nUnitFileState=\n"
	if _, err := classify(raw); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{strings.Replace(raw, "DropInPaths=", "DropInPaths=x", 1), strings.Replace(raw, "UnitFileState=\n", "", 1), raw + raw} {
		if _, err := classify(s); err == nil {
			t.Fatal("ambiguous state")
		}
	}
}
func TestDeviceProbe(t *testing.T) {
	dir := t.TempDir()
	if err := testMount(dir, false); err != nil {
		t.Fatal(err)
	}
	if err := testMount(dir, true); err == nil {
		t.Fatal("no actual denial")
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatal("left probe")
	}
}
func TestDeviceRules(t *testing.T) {
	if strings.Count(policy(), "filehash=") != 4 || strings.Contains(policy(), "allow") {
		t.Fatal(policy())
	}
	if tool := os.Getenv("FASED_TEST_FEDORA_PARSER"); tool != "" {
		path := filepath.Join(t.TempDir(), "test.rules")
		if err := os.WriteFile(path, []byte(header+policy()), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(tool, "--check-rules", path).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		} else {
			t.Log(string(out))
		}
	}
}

func TestCheckOnly(t *testing.T) {
	for _, ok := range []bool{false, true} {
		checks, dialogs := 0, 0
		err := showVersion(func() error {
			checks++
			if !ok {
				return errors.New("private detail")
			}
			return nil
		}, func(mode, body string) error {
			dialogs++
			if ok && mode != "--info" || !ok && mode != "--error" || strings.Contains(body, "private detail") {
				t.Fatal(mode, body)
			}
			return nil
		})
		if (err == nil) != ok || dialogs != 1 || checks != 1 {
			t.Fatal(checks, dialogs, err)
		}
	}
}
