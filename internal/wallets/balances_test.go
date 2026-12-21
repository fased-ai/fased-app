package wallets

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestWalletBalanceIsolated(t *testing.T) {
	var c snapshots
	w := custody.WalletPublic{ID: "id", PublicKey: "address"}
	w.RPC.Cluster = "devnet"
	px := 2.0
	b := custody.BalanceResult{WalletID: "id", PublicKey: "address", Cluster: "devnet", SOLChange24hPct: &px, Tokens: []custody.TokenBalance{{Mint: "token", PriceUSD: 4, OrganicScore: &px}}}
	c.save(c.version(), w, b, false)
	b.Tokens[0].PriceUSD = 8
	px = 7
	for range 2 {
		got, ok := c.get(w, false)
		if !ok || len(got.Tokens) != 1 || got.Tokens[0].PriceUSD != 4 || *got.Tokens[0].OrganicScore != 2 || *got.SOLChange24hPct != 2 {
			t.Fatal("balance snapshot aliases caller")
		}
		got.Tokens[0].PriceUSD = 5
		*got.Tokens[0].OrganicScore = 0
		*got.SOLChange24hPct = 0
	}

	w.RPC.Cluster = "mainnet-beta"
	if _, ok := c.get(w, false); ok {
		t.Fatal("reused other network")
	}
	w.RPC.Cluster = "devnet"
	if _, ok := c.get(w, true); ok {
		t.Fatal("full balance populated summary")
	}
	epoch := c.version()
	c.invalidate(w.ID)
	c.save(epoch, w, b, false)
	if _, ok := c.get(w, false); ok {
		t.Fatal("stale fetch refilled invalidated balance")
	}
}
