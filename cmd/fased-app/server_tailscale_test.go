package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseTailscaleStatusJSONAndNftablesConf(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"BackendState":"Running","Self":{"DNSName":"box.tail40fcde.ts.net.","TailscaleIPs":["100.1.2.3"]}}`)
	st, err := parseTailscaleStatusJSON(raw)
	if err != nil {
		t.Fatalf("parseTailscaleStatusJSON: %v", err)
	}
	if st.BackendState != "Running" || st.Self.DNSName != "box.tail40fcde.ts.net" {
		t.Fatalf("unexpected parsed status: %+v", st)
	}

	conf := buildTailscaleOnlyNftablesConf()
	if strings.Contains(conf, "flush ruleset") || strings.Contains(conf, "chain forward") {
		t.Fatalf("scoped nftables ruleset must never flush global ruleset or drop forward:\n%s", conf)
	}
	for _, want := range []string{
		`table inet fased_filter`,
		`delete table inet fased_filter`,
		`iif "lo" accept`,
		`iifname "tailscale0" accept`,
		`udp dport 41641 accept`,
		`packet-too-big`,
		`udp dport 546`,
		`policy drop`,
	} {
		if !strings.Contains(conf, want) {
			t.Fatalf("nftables config missing %q:\n%s", want, conf)
		}
	}

	// Host with password auth enabled preserves Tailscale password + kbd-interactive without 127.0.0.1.
	pwAuth := parseSSHDEffectiveAuth([]byte("passwordauthentication yes\nkbdinteractiveauthentication yes\npermitrootlogin yes\n"))
	sshConf := buildSSHTailscaleHardeningConf(pwAuth)
	if strings.Contains(sshConf, "127.0.0.1") || strings.Contains(sshConf, "::1") {
		t.Fatalf("SSH Match Address must not include loopback:\n%s", sshConf)
	}
	for _, want := range []string{
		"PasswordAuthentication no",
		"KbdInteractiveAuthentication no",
		"PermitRootLogin prohibit-password",
		"Match Address 100.64.0.0/10,fd7a:115c:a1e0::/48",
		"PasswordAuthentication yes",
		"KbdInteractiveAuthentication yes",
		"PermitRootLogin yes",
	} {
		if !strings.Contains(sshConf, want) {
			t.Fatalf("ssh hardening config missing %q:\n%s", want, sshConf)
		}
	}

	// Key-only host must NOT re-enable PasswordAuthentication or root password on Tailscale.
	keyOnly := parseSSHDEffectiveAuth([]byte("passwordauthentication no\nkbdinteractiveauthentication no\npermitrootlogin prohibit-password\n"))
	sshKeyOnly := buildSSHTailscaleHardeningConf(keyOnly)
	if strings.Contains(sshKeyOnly, "PasswordAuthentication yes") || strings.Contains(sshKeyOnly, "PermitRootLogin yes") {
		t.Fatalf("key-only host must not re-enable password auth on Tailscale:\n%s", sshKeyOnly)
	}

	validPair := parseIssuedPairURL([]byte(`{"url":"https://fased-vps.ts.net/?instance=id123#pair=abc"}`))
	if validPair != "https://fased-vps.ts.net/?instance=id123#pair=abc" {
		t.Fatalf("unexpected parseIssuedPairURL valid output: %q", validPair)
	}
	for _, bad := range [][]byte{
		[]byte(`{}`),
		[]byte(`{"url":"http://127.0.0.1:7331/#pair=abc"}`),
		[]byte(`{"url":"https://fased-vps.ts.net/#setup=abc"}`),
	} {
		if got := parseIssuedPairURL(bad); got != "" {
			t.Fatalf("parseIssuedPairURL(%s) = %q, want empty", string(bad), got)
		}
	}
}

func TestNftablesIncludePersistenceAndDnfAutomatic(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	sysConf := filepath.Join(dir, "nftables.conf")
	fasedConf := filepath.Join(dir, "fased-nft.conf")
	bakConf := filepath.Join(dir, "nftables.conf.bak")
	origRules := "#!/usr/sbin/nft -f\ntable inet user_custom { }\n"
	if err := os.WriteFile(sysConf, []byte(origRules), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fasedConf, []byte(buildTailscaleOnlyNftablesConf()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureNftablesInclude(sysConf, fasedConf, bakConf); err != nil {
		t.Fatalf("ensureNftablesInclude(1): %v", err)
	}
	// Idempotent second call.
	if err := ensureNftablesInclude(sysConf, fasedConf, bakConf); err != nil {
		t.Fatalf("ensureNftablesInclude(2): %v", err)
	}
	bakRaw, err := os.ReadFile(bakConf)
	if err != nil || string(bakRaw) != origRules {
		t.Fatalf("expected backup of original nftables.conf, err=%v got=%q", err, string(bakRaw))
	}
	curRaw, _ := os.ReadFile(sysConf)
	if strings.Count(string(curRaw), fasedConf) != 1 || !strings.Contains(string(curRaw), "table inet user_custom") {
		t.Fatalf("unexpected nftables.conf after include:\n%s", string(curRaw))
	}

	if err := removeNftablesInclude(sysConf, fasedConf); err != nil {
		t.Fatalf("removeNftablesInclude: %v", err)
	}
	if _, err := os.Stat(fasedConf); !os.IsNotExist(err) {
		t.Fatalf("expected fased nftables.conf removed on reset, got %v", err)
	}
	afterRaw, _ := os.ReadFile(sysConf)
	if strings.Contains(string(afterRaw), fasedConf) || !strings.Contains(string(afterRaw), "table inet user_custom") {
		t.Fatalf("unexpected nftables.conf after reset:\n%s", string(afterRaw))
	}

	// Clean system with no prior nftables.conf removes sysConf completely on reset.
	freshSys := filepath.Join(dir, "fresh.conf")
	if err := ensureNftablesInclude(freshSys, fasedConf, ""); err != nil {
		t.Fatal(err)
	}
	if err := removeNftablesInclude(freshSys, fasedConf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(freshSys); !os.IsNotExist(err) {
		t.Fatalf("expected fresh nftables.conf removed completely on reset, got %v", err)
	}

	dnfPath := filepath.Join(dir, "automatic.conf")
	if err := os.WriteFile(dnfPath, []byte("[commands]\nupgrade_type = security\napply_updates = no\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := configureDnfAutomaticConf(dnfPath); err != nil {
		t.Fatalf("configureDnfAutomaticConf: %v", err)
	}
	dnfGot, _ := os.ReadFile(dnfPath)
	if !strings.Contains(string(dnfGot), "apply_updates = yes") || strings.Contains(string(dnfGot), "apply_updates = no") {
		t.Fatalf("unexpected dnf automatic.conf:\n%s", string(dnfGot))
	}
}

func TestHardenedPairRootDelegationResolution(t *testing.T) {
	if runtime.GOOS != "linux" {
		return
	}
	prevCfgDir := hardenedServerConfigDir
	t.Cleanup(func() { hardenedServerConfigDir = prevCfgDir })

	cfgDir := t.TempDir()
	hardenedServerConfigDir = cfgDir
	if err := os.WriteFile(filepath.Join(cfgDir, serverConfigFile), []byte(`{"hardened":true,"dataDir":"/var/lib/fased-app"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, childArgs, ok := resolveHardenedPairDelegation([]string{"--no-qr", "--ttl", "30m"})
	if !ok || dir != "/var/lib/fased-app" {
		t.Fatalf("expected delegation to /var/lib/fased-app, got ok=%v dir=%q", ok, dir)
	}
	wantJoined := "pair --data-dir /var/lib/fased-app --no-qr --ttl 30m"
	if gotJoined := strings.Join(childArgs, " "); gotJoined != wantJoined {
		t.Fatalf("childArgs = %q, want %q", gotJoined, wantJoined)
	}

	dirList, listArgs, okList := resolveHardenedPairDelegation([]string{"list", "--json"})
	if !okList || dirList != "/var/lib/fased-app" || strings.Join(listArgs, " ") != "pair list --data-dir /var/lib/fased-app --json" {
		t.Fatalf("unexpected list delegation: ok=%v dir=%q args=%v", okList, dirList, listArgs)
	}
	if _, _, okCustom := resolveHardenedPairDelegation([]string{"--data-dir", "/tmp/other-instance"}); okCustom {
		t.Fatal("must not override explicit custom --data-dir")
	}
}

func TestServerFirewallRequiresActionOrRoot(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	for _, args := range [][]string{nil, {"--keep-public-ssh", "--no-os-updates"}} {
		if err := serverTailscaleCommand(args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "sudo") {
			t.Fatalf("expected non-root sudo error from serverTailscaleCommand(%v), got %v", args, err)
		}
	}
	if err := serverFirewallCommand([]string{"--lock-public"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Fatalf("expected non-root sudo error from serverFirewallCommand, got %v", err)
	}
}

func TestBuildTailscaleServerDetails(t *testing.T) {
	t.Parallel()

	lines := buildTailscaleServerDetails("box.tail40fcde.ts.net.", []string{"fd7a:115c:a1e0::1", "100.64.10.25"}, "ubuntu")
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"https://box.tail40fcde.ts.net",
		"ssh ubuntu@box.tail40fcde.ts.net",
		"ssh ubuntu@100.64.10.25",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("buildTailscaleServerDetails missing %q in:\n%s", want, joined)
		}
	}

	fallbackLines := buildTailscaleServerDetails("vps.tailnet.ts.net", nil, "")
	if got := strings.Join(fallbackLines, "\n"); !strings.Contains(got, "ssh root@vps.tailnet.ts.net") {
		t.Fatalf("expected root fallback in %q", got)
	}
}
