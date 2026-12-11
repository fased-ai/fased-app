package wenmining

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestPRS3bWSDirectBase64DecodeUpdatesCacheAndRejectsStaleSlot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	prog := custody.EffectiveDevnetProgramID()
	ledger := custody.EffectiveDevnetLedgerID()
	globalKey := "devnet:" + prog + ":" + ledger
	nowSec := eng.now().UTC().Unix()

	initialRoundFrame := buildTestRoundFrame(ledger, 500, nowSec-120, 0, 1_000_000_000, 0, 0, 0, 9500000, 0)
	initialRound, err := onchain.DecodeWENMiningRound(initialRoundFrame)
	if err != nil {
		t.Fatalf("decode initial round: %v", err)
	}

	eng.cacheMu.Lock()
	eng.globalCache[globalKey] = cachedGlobalSnapshot{
		cluster:       "devnet",
		fetchedAt:     nowSec,
		fullFetchedAt: nowSec,
		roundSlot:     1000,
		data: rpcSnapshot{
			ProgramID: prog,
			LedgerID:  ledger,
			RoundSlot: 500,
			Runtime:   &onchain.WENMiningRuntimeAccount{Ledger: ledger, Epoch: 1},
			Round:     &initialRound,
		},
	}
	eng.cacheMu.Unlock()

	target := wsSubTarget{addr: "round-500", kind: wsSubKindRound, slot: 500}

	// 1. Newer context.slot patches globalCache in place without RPC round-trip.
	updatedFrame := buildTestRoundFrame(ledger, 500, nowSec-120, 1, 3_500_000_000, 0, 0, 0, 9500000, 0)
	b64Updated := base64.StdEncoding.EncodeToString(updatedFrame)
	if ok := eng.applyWSAccountNotification(ctx, "devnet", target, 1050, prog, []string{b64Updated, "base64"}); !ok {
		t.Fatal("expected newer WS base64 frame to patch globalCache in place")
	}
	eng.cacheMu.RLock()
	cur := eng.globalCache[globalKey]
	eng.cacheMu.RUnlock()
	if cur.roundSlot != 1050 || cur.data.Round == nil || cur.data.Round.TotalStake != 3_500_000_000 {
		t.Fatalf("unexpected patched round snapshot: slot=%d round=%+v", cur.roundSlot, cur.data.Round)
	}

	// 2. Stale context.slot (< prevRoleSlot) is ignored cleanly without rolling back TotalStake.
	staleFrame := buildTestRoundFrame(ledger, 500, nowSec-120, 0, 500_000_000, 0, 0, 0, 9500000, 0)
	b64Stale := base64.StdEncoding.EncodeToString(staleFrame)
	if ok := eng.applyWSAccountNotification(ctx, "devnet", target, 1020, prog, []string{b64Stale, "base64"}); !ok {
		t.Fatal("expected stale context.slot to be handled (ignored) without triggering fallback invalidation")
	}
	eng.cacheMu.RLock()
	afterStale := eng.globalCache[globalKey]
	eng.cacheMu.RUnlock()
	if afterStale.roundSlot != 1050 || afterStale.data.Round.TotalStake != 3_500_000_000 {
		t.Fatalf("stale WS frame overwrote newer snapshot: slot=%d stake=%d", afterStale.roundSlot, afterStale.data.Round.TotalStake)
	}

	// 3. Wrong account owner is rejected (returns false -> caller falls back to scheduled invalidation).
	if ok := eng.applyWSAccountNotification(ctx, "devnet", target, 1090, "WrongOwner111111111111111111111111111111111", []string{b64Updated, "base64"}); ok {
		t.Fatal("expected wrong owner to be rejected by applyWSAccountNotification")
	}

	// 4. Stale fullFetchedAt (>= 180s) returns false so periodic full refresh covers unsubscribed accounts.
	eng.cacheMu.Lock()
	c := eng.globalCache[globalKey]
	c.fullFetchedAt = nowSec - wsDirectPatchMaxAgeSec - 5
	eng.globalCache[globalKey] = c
	eng.cacheMu.Unlock()
	if ok := eng.applyWSAccountNotification(ctx, "devnet", target, 1100, prog, []string{b64Updated, "base64"}); ok {
		t.Fatal("expected direct patch to yield to full refresh once fullFetchedAt ceiling exceeded")
	}
}

func TestPRS3bSettingsCacheBarsCountAndLegacyTableDrop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()

	eng, err := NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Write-through RAM cache for mining_settings.
	if err := eng.writeSetting(ctx, "prs3b_key", "val-1"); err != nil {
		t.Fatalf("writeSetting: %v", err)
	}
	if got, ok := eng.readSettingCached("prs3b_key"); !ok || got != "val-1" {
		t.Fatalf("expected cached setting val-1, got %q (ok=%v)", got, ok)
	}
	// Mutating SQLite directly proves readSettingCached serves from RAM without hitting SQLite.
	if _, err := eng.db.ExecContext(ctx, `UPDATE mining_settings SET value = 'db-only' WHERE key = 'prs3b_key'`); err != nil {
		t.Fatal(err)
	}
	if got, ok := eng.readSettingCached("prs3b_key"); !ok || got != "val-1" {
		t.Fatalf("expected readSettingCached to read from RAM cache, got %q (ok=%v)", got, ok)
	}
	// writeSetting updates both SQLite and RAM cache.
	if err := eng.writeSetting(ctx, "prs3b_key", "val-2"); err != nil {
		t.Fatalf("writeSetting 2: %v", err)
	}
	if got, ok := eng.readSettingCached("prs3b_key"); !ok || got != "val-2" {
		t.Fatalf("expected updated cached setting val-2, got %q (ok=%v)", got, ok)
	}

	// Legacy mining_btc_bars table should NOT be created on fresh installs and gets dropped after migration.
	if _, err := eng.db.ExecContext(ctx, `CREATE TABLE mining_btc_bars (
		interval TEXT NOT NULL, ts_sec INTEGER NOT NULL,
		open REAL NOT NULL, high REAL NOT NULL, low REAL NOT NULL, close REAL NOT NULL,
		volume REAL NOT NULL DEFAULT 0, source TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (interval, ts_sec)
	)`); err != nil {
		t.Fatalf("seed legacy table: %v", err)
	}
	nowBar := time.Now().UTC().Unix()
	if _, err := eng.db.ExecContext(ctx, `INSERT INTO mining_btc_bars (interval, ts_sec, open, high, low, close, volume, source, updated_at) VALUES ('1m', ?, 95000, 95100, 94900, 95050, 12, 'legacy', ?)`, nowBar-120, nowBar); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}

	rec, err := newMiningPriceRecorder(t.TempDir(), eng.db, false, eng.now, nil, nil)
	if err != nil {
		t.Fatalf("newMiningPriceRecorder: %v", err)
	}
	defer func() { _ = rec.Close() }()
	if got := rec.barsCount(ctx); got < 1 {
		t.Fatalf("expected migrated bar in barsCount, got %d", got)
	}
	// Verify legacy table was dropped cleanly.
	var tbl string
	err = eng.db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='mining_btc_bars'`).Scan(&tbl)
	if err == nil {
		t.Fatalf("expected legacy mining_btc_bars table to be dropped after migration, found %q", tbl)
	}

	// First upsert warms lastMaxBarTs["1m"]; refresh cached count, then a steady-state same-timestamp update preserves barsCountValid.
	if err := rec.UpsertPersistedBars(ctx, "1m", []CandleBar{{Time: nowBar - 120, Open: 95000, High: 95200, Low: 94900, Close: 95150, Volume: 15}}, "kraken"); err != nil {
		t.Fatalf("UpsertPersistedBars warm: %v", err)
	}
	if got := rec.barsCount(ctx); got != 1 {
		t.Fatalf("expected barsCount == 1 after same-ts warm upsert, got %d", got)
	}
	if err := rec.UpsertPersistedBars(ctx, "1m", []CandleBar{{Time: nowBar - 120, Open: 95000, High: 95250, Low: 94900, Close: 95200, Volume: 18}}, "kraken"); err != nil {
		t.Fatalf("UpsertPersistedBars steady-state: %v", err)
	}
	rec.barsCountMu.Lock()
	validAfterSame := rec.barsCountValid
	rec.barsCountMu.Unlock()
	if !validAfterSame {
		t.Fatal("expected steady-state same-timestamp upsert to preserve barsCountValid")
	}

	// Upserting a brand-new timestamp dirties barsCountValid and bumps count.
	if err := rec.UpsertPersistedBars(ctx, "1m", []CandleBar{{Time: nowBar - 60, Open: 95150, High: 95300, Low: 95100, Close: 95250, Volume: 20}}, "kraken"); err != nil {
		t.Fatalf("UpsertPersistedBars new ts: %v", err)
	}
	if got := rec.barsCount(ctx); got < 2 {
		t.Fatalf("expected barsCount >= 2 after new bar timestamp, got %d", got)
	}
}

func TestPRS3bLightweightSettledRoundQueries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	eng, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	prog := custody.EffectiveDevnetProgramID()
	ledger := custody.EffectiveDevnetLedgerID()
	nowSec := time.Now().UTC().Unix()

	// Insert settled rounds directly using lightweight columns with minimal payload_json (no Miners[] array).
	_, err = eng.db.ExecContext(ctx, `
		INSERT INTO mining_settled_rounds (
			cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at,
			winning_range, move_bps, pool_sol, exact_win_stake_sol, miner_sat, miner_btc, total_credit_weight,
			payload_json, updated_at
		) VALUES
			('devnet', ?, ?, 801, 3, ?, ?, 1, -12, 4.5, 1.2, 28.5, 0.001, '1000', '{"roundSlot":801,"winningRange":1,"moveBps":-12,"poolSol":4.5}', ?),
			('devnet', ?, ?, 802, 3, ?, ?, 3, 14, 7.25, 2.5, 28.5, 0.002, '2000', '{"roundSlot":802,"winningRange":3,"moveBps":14,"poolSol":7.25}', ?),
			('devnet', ?, ?, 750, 3, ?, ?, 2, 1, 99.0, 10.0, 28.5, 0.003, '3000', '{"roundSlot":750,"winningRange":2,"moveBps":1,"poolSol":99.0}', ?)
	`,
		prog, ledger, nowSec-1800, nowSec-1200, nowSec,
		prog, ledger, nowSec-1200, nowSec-600, nowSec,
		prog, ledger, nowSec-48*3600-600, nowSec-48*3600, nowSec,
	)
	if err != nil {
		t.Fatalf("seed settled rounds: %v", err)
	}

	winMap := eng.lookupSettledWinningRangesBySlots(ctx, "devnet", prog, ledger, []uint64{801, 802, 999})
	if len(winMap) != 2 || winMap[801] == nil || *winMap[801] != 1 || winMap[802] == nil || *winMap[802] != 3 {
		t.Fatalf("unexpected lookupSettledWinningRangesBySlots: %+v", winMap)
	}

	vol24h, ok := eng.sumSettledVolume24h(ctx, "devnet", prog, ledger, nowSec-86400)
	if !ok || vol24h < 11.74 || vol24h > 11.76 {
		t.Fatalf("expected 24h volume 11.75 SOL (excluding 48h-old slot 750), got %v ok=%v", vol24h, ok)
	}

	slot, winRange, moveBps, latestOK := eng.latestSettledRoundSummary(ctx, "devnet", prog, ledger)
	if !latestOK || slot != 802 || winRange != 3 || moveBps != 14 {
		t.Fatalf("unexpected latestSettledRoundSummary: slot=%d win=%d bps=%d ok=%v", slot, winRange, moveBps, latestOK)
	}

	recent, err := eng.listSettledRoundsSince(ctx, "devnet", prog, ledger, nowSec-86400, 10)
	if err != nil || len(recent) != 2 || recent[0].RoundSlot != 802 || recent[1].RoundSlot != 801 {
		t.Fatalf("unexpected listSettledRoundsSince: len=%d err=%v rows=%+v", len(recent), err, recent)
	}
}
