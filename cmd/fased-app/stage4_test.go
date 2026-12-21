package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestServeStage4FlagsValidation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "invalid profile",
			args: []string{"serve", "--execution-profile", "mainnet"},
			want: "execution profile must be off, testnet, or mainnet-capped",
		},
		{
			name: "vault flag requires testnet or mainnet-capped profile",
			args: []string{"serve", "--agent-vault-id", strings.Repeat("a", 32)},
			want: "--agent-vault-id requires --execution-profile=testnet or mainnet-capped",
		},
		{
			name: "rpc flag requires testnet profile",
			args: []string{"serve", "--solana-devnet-rpc", "https://api.devnet.solana.com"},
			want: "--solana-devnet-rpc requires --execution-profile=testnet",
		},
		{
			name: "mainnet rpc flag requires mainnet-capped profile",
			args: []string{"serve", "--execution-profile", "testnet", "--solana-mainnet-rpc", "https://api.mainnet-beta.solana.com"},
			want: "--solana-mainnet-rpc requires --execution-profile=mainnet-capped",
		},
		{
			name: "mainnet-capped requires agent-vault-id",
			args: []string{"serve", "--execution-profile", "mainnet-capped", "--confirm-mainnet-capped"},
			want: "--execution-profile=mainnet-capped requires --agent-vault-id",
		},
		{
			name: "mainnet-capped requires confirm-mainnet-capped",
			args: []string{"serve", "--execution-profile", "mainnet-capped", "--agent-vault-id", strings.Repeat("a", 32)},
			want: "requires explicit owner confirmation",
		},
		{
			name: "mainnet-capped enforces $250 order ceiling",
			args: []string{"serve", "--execution-profile", "mainnet-capped", "--confirm-mainnet-capped", "--agent-vault-id", strings.Repeat("a", 32), "--mainnet-max-order-micro-usd", "300000000"},
			want: "250000000",
		},
		{
			name: "testnet profile rejects ai-fixture mode",
			args: []string{"serve", "--execution-profile", "testnet", "--ai-fixture"},
			want: "requires serve with no development fixture modes",
		},
		{
			name: "testnet profile rejects status subcommand",
			args: []string{"status", "--execution-profile", "testnet"},
			want: "requires serve with no development fixture modes",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := run(tc.args, nil, &out, &errOut)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("args=%v: got err=%v, want substring %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestDistributionCustodyRequiresExplicitOptIn(t *testing.T) {
	for cmd, option := range map[string]string{"serve": "allow-live-custody", "signer-daemon": "allow-mainnet-custody"} {
		var out bytes.Buffer
		_ = run([]string{cmd, "--help"}, nil, &out, &out)
		_, tail, ok := strings.Cut(out.String(), "  -"+option+"\n")
		line, _, _ := strings.Cut(tail, "\n")
		if !ok || strings.Contains(line, "(default true)") {
			t.Errorf("%s must default %s off: %s", cmd, option, line)
		}
	}
}
func TestDistributionReleaseRejectsDevelopmentFlags(t *testing.T) {
	prev := onchain.FasedReleaseBuild
	onchain.FasedReleaseBuild = "true"
	t.Cleanup(func() { onchain.FasedReleaseBuild = prev })
	t.Setenv("FASED_ALLOW_LOOPBACK_RPC", "")
	for _, tc := range [][]string{{"serve", "--allow-loopback-rpc", "--execution-profile=invalid"}, {"serve", "--ai-fixture", "--execution-profile=invalid"}, {"signer-daemon", "--allow-loopback-rpc", "--fixture-rpc", "--data-dir", t.TempDir()}} {
		var out bytes.Buffer
		if err := run(tc, nil, &out, &out); err == nil || !strings.Contains(err.Error(), tc[1]+" is disabled in release builds") {
			t.Errorf("%s %s: %v", tc[0], tc[1], err)
		}
	}
	t.Setenv("FASED_ALLOW_LOOPBACK_RPC", "1")
	var out bytes.Buffer
	_ = run([]string{"serve", "--help"}, nil, &out, &out)
	_, tail, ok := strings.Cut(out.String(), "  -allow-loopback-rpc\n")
	line, _, _ := strings.Cut(tail, "\n")
	if !ok || strings.Contains(line, "(default true)") {
		t.Error("release inherited a development RPC setting")
	}
}
