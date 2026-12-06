package main

import (
	"io"
	"os"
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
	for _, want := range []string{
		`iif "lo" accept`,
		`iifname "tailscale0" accept`,
		`udp dport 41641 accept`,
		`policy drop`,
	} {
		if !strings.Contains(conf, want) {
			t.Fatalf("nftables config missing %q:\n%s", want, conf)
		}
	}

	sshConf := buildSSHTailscaleHardeningConf()
	for _, want := range []string{
		"PasswordAuthentication no",
		"KbdInteractiveAuthentication no",
		"PermitRootLogin prohibit-password",
		"Match Address 100.64.0.0/10",
	} {
		if !strings.Contains(sshConf, want) {
			t.Fatalf("ssh hardening config missing %q:\n%s", want, sshConf)
		}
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
