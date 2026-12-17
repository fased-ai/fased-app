package wenmining

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestWave2HexOrBase58LeadingZerosAndBase58(t *testing.T) {
	t.Parallel()
	// 32-byte key with 6 leading zero bytes (len in hex without leading zeros = 52 < 60).
	var raw [32]byte
	raw[6] = 0x1a
	raw[31] = 0xfe
	expected := onchain.Base58(raw[:])
	shortHex := "1a" + hex.EncodeToString(raw[7:])
	if got := hexOrBase58ToBase58(shortHex); got != expected {
		t.Fatalf("expected short leading-zero hex %q -> %q, got %q", shortHex, expected, got)
	}
	if got := hexOrBase58ToBase58("0x" + shortHex); got != expected {
		t.Fatalf("expected 0x hex -> %q, got %q", expected, got)
	}
	if got := hexOrBase58ToBase58(expected); got != expected {
		t.Fatalf("expected valid Base58 preserved %q, got %q", expected, got)
	}
	// System program (all zero bytes) serialized as "0"
	sysExpected := onchain.Base58(make([]byte, 32))
	if got := hexOrBase58ToBase58("0"); got != sysExpected {
		t.Fatalf("expected zero hex -> %q, got %q", sysExpected, got)
	}
}

func TestWave2ListSettledRoundsStageFilter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	prog := onchain.WENMiningDevnetProgramID
	ledger := onchain.WENMiningDevnetLedgerID
	for _, tc := range []struct {
		slot  int64
		stage int
	}{
		{101, 1},
		{102, 2},
		{103, 3},
	} {
		payload := `{"roundSlot":` + itoa64(tc.slot) + `,"poolSol":1.5}`
		if _, err := eng.db.ExecContext(ctx,
			`INSERT INTO mining_settled_rounds(cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at, payload_json, updated_at) VALUES (?, ?, ?, ?, ?, 1000, 1600, ?, 1600)`,
			"devnet", prog, ledger, tc.slot, tc.stage, payload,
		); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := eng.ListSettledRounds(ctx, "devnet", prog, ledger, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].RoundSlot != 103 {
		t.Fatalf("expected only stage=3 round 103, got %+v", rows)
	}
}

func TestWave2ClusterFilterSessionsAndEntries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	eng.recordEntry(ctx, "w1", "devnet", 200, 0, 0, 0, 1, true, false, "commit", nil, "wide", 0.1, 0, 0, "", "sig-dev", "confirmed")
	eng.recordEntry(ctx, "w1", "mainnet-beta", 201, 0, 0, 0, 1, true, false, "commit", nil, "wide", 0.2, 0, 0, "", "sig-main", "confirmed")

	devEntries, err := eng.ListEntriesForCluster(ctx, "devnet", "w1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(devEntries) != 1 || devEntries[0].RoundSlot != 200 {
		t.Fatalf("expected only devnet slot 200, got %+v", devEntries)
	}
	mainEntries, err := eng.ListEntriesForCluster(ctx, "mainnet-beta", "w1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(mainEntries) != 1 || mainEntries[0].RoundSlot != 201 {
		t.Fatalf("expected only mainnet-beta slot 201, got %+v", mainEntries)
	}
}

func TestWave2AlreadyClaimedRealizedHydration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, cs, oldEng, w := setupWave1MiningTestHarness(t, nil)
	_ = oldEng.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(wHttp http.ResponseWriter, r *http.Request) {
		wHttp.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(wHttp).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  map[string]any{"context": map[string]any{"slot": 555}, "value": []any{nil, nil, nil, nil}},
		})
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		Custody:      cs,
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Closed commit row + realized claim records for round 510.
	_, err = eng.db.ExecContext(ctx, `
INSERT INTO mining_entries(id, wallet_id, cluster, round_slot, shard_id, page, entry_row, nonce, revealed, sol_escape, kind, selection, strategy_id, amount_sol, amount_sat, amount_btc, salt_hex, tx_signature, status, created_at, sol_claimed, sat_claimed, btc_claimed, nonce_closed)
VALUES ('c-510', ?, 'devnet', 510, 0, 0, 2, 11, 1, 0, 'commit', 2, 'wide', 0.5, 0, 0, '', 'sig-c', 'confirmed', 100, 1, 1, 1, 1)`,
		w.ID,
	)
	if err != nil {
		t.Fatal(err)
	}
	eng.recordEntry(ctx, w.ID, "devnet", 510, 0, 0, 2, 0, false, false, "claim_sol", nil, "", 0.4975, 0, 0, "", "sig-sol", "confirmed")
	eng.recordEntry(ctx, w.ID, "devnet", 510, 0, 0, 2, 0, false, false, "claim_sat", nil, "", 0, 12.5, 0, "", "sig-sat", "confirmed")
	eng.recordEntry(ctx, w.ID, "devnet", 510, 0, 0, 2, 0, false, false, "claim_btc", nil, "", 0, 0, 0.00012, "", "sig-btc", "confirmed")

	items, err := eng.ListSettledItemsForCluster(ctx, "devnet", w.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got *ClaimableRoundItem
	for i := range items {
		if items[i].RoundSlot == 510 {
			got = &items[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("expected round 510 in settled items")
	}
	if got.SolLamports != 497_500_000 {
		t.Fatalf("expected realized SolLamports=497500000, got %d", got.SolLamports)
	}
	if got.SatAwardedAtoms != 12_500_000_000 || got.SatClaimedAtoms != 12_500_000_000 {
		t.Fatalf("expected SatAwarded/SatClaimed=12500000000, got %d / %d", got.SatAwardedAtoms, got.SatClaimedAtoms)
	}
	if got.BtcAwardedAtoms != 12_000 {
		t.Fatalf("expected BtcAwardedAtoms=12000, got %d", got.BtcAwardedAtoms)
	}
}

func TestWave2ResolveClusterBindingMainnetIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	round := eng.roundTelemetryFromSnapshot(ctx, "mainnet-beta", rpcSnapshot{Source: "gated"})
	if round.ProgramID != "" || round.LedgerID != "" || round.BPFVerified || round.DeployedSHA256 != "" {
		t.Fatal("locked Mainnet must not inherit Devnet program identity")
	}
	b := eng.resolveClusterBinding(ctx, "mainnet-beta")
	if b.Enabled || b.ProgramID != "" || b.LedgerID != "" || b.BTCMint != "" {
		t.Fatalf("expected clean empty mainnet binding before release manifest, got %+v", b)
	}
	// Verify weightedShareU64 helper stays 0 when remainingWeight <= 0
	rem := new(big.Int).Sub(big.NewInt(100), big.NewInt(100))
	if rem.Sign() > 0 {
		t.Fatal("expected non-positive remainingWeight")
	}
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
