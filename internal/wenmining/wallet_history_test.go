package wenmining

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestWalletHistoryAfterPageClosure2339(t *testing.T) {
	ctx := t.Context()
	cs, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	w, err := cs.CreateNativeWallet(ctx, "History", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg := Config{DataDir: dir, Custody: cs, FixtureMode: true}
	eng, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { eng.Close() }()
	bind := eng.resolveClusterBinding(ctx, "devnet")
	win := uint8(1)
	for i := uint8(0); i < 5; i++ {
		eng.recordEntry(ctx, w.ID, "devnet", 2339, 2, 0, i, 64+uint64(i), true, false, "commit", &i, "wide", 0.012, 0, 0, "", "batch", custody.LedgerBroadcast)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	var one, two string
	if err := eng.db.QueryRow("SELECT min(id),max(id) FROM mining_entries").Scan(&one, &two); err != nil {
		t.Fatal(err)
	}
	if err := eng.finalizeWriteAheadEntries(canceled, []string{one, two}, "batch", custody.LedgerBroadcast); err != nil {
		t.Fatal(err)
	}
	if err := eng.finalizeWriteAheadEntries(ctx, []string{"missing"}, "batch", custody.LedgerBroadcast); err == nil {
		t.Fatal("missing receipt accepted")
	}
	eng.recordEntry(ctx, "other", "devnet", 2339, 2, 0, 0, 80, true, false, "commit", &win, "wide", 0.012, 0, 0, "", "batch", custody.LedgerBroadcast)
	receipt := custody.LedgerEntry{WalletID: w.ID, Cluster: "mainnet-beta", TxSignature: "batch", Operation: custody.MiningOpCommit, State: custody.LedgerConfirmed}
	assertStatus := func(wid, status string, count int) {
		var n int
		if err := eng.db.QueryRowContext(ctx, "SELECT count(*) FROM mining_entries WHERE wallet_id=? AND status=?", wid, status).Scan(&n); err != nil || n != count {
			t.Fatalf("receipt scope %s got %d want %d", status, n, count)
		}
	}
	updates, unsubscribe := eng.Subscribe()
	defer unsubscribe()
	if err = eng.applyMiningReceipts(ctx, w.ID, []custody.LedgerEntry{receipt}); err != nil {
		t.Fatal(err)
	}
	assertStatus(w.ID, "broadcast", 5)
	receipt.Cluster = "devnet"
	if err = eng.applyMiningReceipts(ctx, w.ID, []custody.LedgerEntry{receipt}); err != nil {
		t.Fatal(err)
	}
	assertStatus(w.ID, "confirmed", 5)
	assertStatus("other", "broadcast", 1)
	// #2350: the initial UI fetch can precede signer confirmation. Exactly
	// one refresh should follow the five-leg transition, with no replay storm.
	if err = eng.applyMiningReceipts(ctx, w.ID, []custody.LedgerEntry{receipt}); err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 {
		t.Fatalf("expected one receipt update, got %d", len(updates))
	}
	if ev := <-updates; ev.Event != "receipt.updated" || ev.Cluster != "devnet" {
		t.Fatalf("wrong receipt update: %+v", ev)
	}

	miner := RoundMinerEntry{Address: w.PublicKey, Entries: 5, CommittedSOL: 0.06, ReturnedSOL: 0.055592508, EarnedSAT: 0.342195534, ExactStakeSOL: 0.012, ExactHits: 1, RangeStakeSOL: [5]float64{0.012, 0.012, 0.012, 0.012, 0.012}}
	rec := LeaderboardRound{RoundSlot: 2339, Start: 1797198000, Phase: "normal", WinningRange: &win, Code: "B", EntryCount: 5, MinerCount: 1, PoolSOL: 0.06, MinerBtcSolSOL: 0.003130194, Miners: []RoundMinerEntry{miner}}
	save := func() {
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		_, err = eng.db.ExecContext(ctx, `INSERT OR REPLACE INTO mining_settled_rounds(cluster,program_id,ledger_id,round_slot,stage,start_sec,settled_at,payload_json,updated_at) VALUES (?,?,?,2339,3,1797198000,1797198600,?,1797198700)`, "devnet", bind.ProgramID, bind.LedgerID, string(raw))
		if err != nil {
			t.Fatal(err)
		}
	}
	rec.Miners[0].Entries = 4
	save()
	if got, err := eng.ListArchivedWalletRounds(ctx, "devnet", w.ID, 200); err != nil || len(got) != 0 {
		t.Fatalf("partial page became a receipt %v", err)
	}
	rec.Miners[0] = miner
	save()
	check := func() {
		rows, err := eng.ListArchivedWalletRounds(ctx, "devnet", w.ID, 200)
		if err != nil || len(rows) != 1 {
			t.Fatalf("lost closed round, rows=%d err=%v", len(rows), err)
		}
		a := rows[0]
		if a.Entries != 5 || a.StakeLamports != "60000000" || a.ReturnedLamports != "55592508" || a.SatAwarded != 0.342195534 || a.FallbackPaidLamports != "" || !a.CompletePrincipal || len(a.RangeStakeLamports) != 5 {
			t.Fatalf("inaccurate settlement: %+v", a)
		}
	}
	check()
	if _, err = eng.db.ExecContext(ctx, "DELETE FROM mining_settled_rounds"); err != nil {
		t.Fatal(err)
	}
	eng.Close()
	eng, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	check()
	if rows, err := eng.ListArchivedWalletRounds(ctx, "mainnet-beta", w.ID, 200); err != nil || len(rows) != 0 {
		t.Fatal("cross-network history")
	}
}

func TestWalletArchiveAdmission(t *testing.T) {
	var p wenWalletLedgerPayload
	if err := json.Unmarshal([]byte(`{"rounds":[{"roundSlot":"2339","start":1797198000,"winningRange":1,"entries":5,"completePrincipal":true,"stakeLamports":"60000000","returnedLamports":"55592508","fallbackPaidLamports":"3130194","rangeStakeLamports":["12000000","12000000","12000000","12000000","12000000"]}]}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.validateRounds() != nil {
		t.Fatal("balanced round rejected")
	}
	p.Rounds[0].BtcAtoms = "10"
	if p.validateRounds() == nil {
		t.Fatal("accepted both BTC and fallback")
	}
	p.Rounds[0].BtcAtoms = "0"
	p.Rounds[0].RangeStakeLamports[0] = "11999999"
	if p.validateRounds() == nil {
		t.Fatal("accepted incomplete allocation")
	}
}

func TestLatePublicFallback2350(t *testing.T) {
	ctx := t.Context()
	cs, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), Custody: cs, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	bind := eng.resolveClusterBinding(ctx, "devnet")
	var ids []string
	var miners []map[string]any
	for _, name := range []string{"first", "second"} {
		w, err := cs.CreateNativeWallet(ctx, name, custody.RoleMining, "https://api.devnet.solana.com")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, w.ID)
		for i := uint8(0); i < 5; i++ {
			eng.recordEntry(ctx, w.ID, "devnet", 2350, 2, 0, i, 64+uint64(i), true, false, "commit", &i, "wide", 0.012, 0, 0, "", name, custody.LedgerConfirmed)
		}
		miners = append(miners, map[string]any{"wallet": w.PublicKey, "entries": 5, "stakeLamports": "60000000", "returnedLamports": "55740000", "rangeStakeLamports": []string{"12000000", "12000000", "12000000", "12000000", "12000000"}, "satAtoms": "342195534", "creditWeight": "23999988000000", "btcAtoms": "0"})
	}
	r := map[string]any{"roundSlot": "2350", "start": 1797204600, "phase": "normal", "winningRange": 2, "winningLetter": "C", "entryCount": 10, "uniqueMiners": 2, "totalStakeLamports": "120000000", "completePrincipal": true, "minerBtcTotalAtoms": "0", "minerBtcSolLamports": "6048000", "totalCreditWeight": "47999976000000", "miners": miners}
	save := func() {
		t.Helper()
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var row wenProtocolRound
		if err = json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		eng.persistIndexerRounds(ctx, "devnet", bind, &wenProtocolStatsPayload{RecentRounds: []wenProtocolRound{row}}, 1797205352)
	}
	check := func(id, want string) {
		t.Helper()
		got, err := eng.ListArchivedWalletRounds(ctx, "devnet", id, 200)
		if err != nil || len(got) != 1 || got[0].FallbackPaidLamports != want || got[0].ReturnedLamports != "55740000" || got[0].SatAwarded != 0.342195534 {
			t.Fatalf("want fallback %q, got %+v, err %v", want, got, err)
		}
	}
	// #2448 closed the nonce before Fased saw all external fallback credits.
	// Only two of five entries were initially terminal for each wallet.
	if _, err = eng.db.Exec(`UPDATE mining_entries SET sol_claimed=1,sat_claimed=1,nonce_closed=1,btc_claimed=(selection>=3) WHERE round_slot=2350 AND kind='commit'`); err != nil {
		t.Fatal(err)
	}
	flags := func(id string, want int) {
		t.Helper()
		var n int
		if err := eng.db.QueryRow("SELECT sum(btc_claimed) FROM mining_entries WHERE round_slot=2350 AND wallet_id=? AND kind='commit'", id).Scan(&n); err != nil || n != want {
			t.Fatalf("got %d complete, want %d: %v", n, want, err)
		}
	}
	save()
	check(ids[0], "")
	miners[0]["fallbackPaidLamports"] = "3024000"
	save()
	check(ids[0], "")
	miners[1]["fallbackPaidLamports"] = "3024000"
	r["minerBtcTotalAtoms"] = "1"
	save()
	check(ids[0], "")
	r["minerBtcTotalAtoms"] = "0"
	original := miners[1]["wallet"]
	miners[1]["wallet"] = miners[0]["wallet"]
	save()
	check(ids[0], "")
	miners[1]["wallet"] = original
	r["completePrincipal"] = false
	save()
	check(ids[0], "")
	flags(ids[0], 2)
	flags(ids[1], 2)
	if _, err = eng.db.Exec("UPDATE mining_entries SET nonce_closed=0 WHERE wallet_id=? AND selection=0", ids[1]); err != nil {
		t.Fatal(err)
	}
	r["completePrincipal"] = true
	// A richer pre-payment snapshot must not hide the late payment.
	if _, err := eng.db.Exec("UPDATE mining_settled_rounds SET payload_json=json_set(payload_json,'$.extra',printf('%0200d',1)) WHERE round_slot=2350"); err != nil {
		t.Fatal(err)
	}
	save()
	check(ids[0], "3024000")
	flags(ids[0], 5)
	flags(ids[1], 2)
	check(ids[1], "3024000")
	flags(ids[1], 2)
	if _, err = eng.db.Exec("UPDATE mining_entries SET nonce_closed=1 WHERE wallet_id=?", ids[1]); err != nil {
		t.Fatal(err)
	}
	check(ids[1], "3024000")
	flags(ids[1], 5)
	var before, after int64
	if err := eng.db.QueryRow("SELECT total_changes()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	save()
	check(ids[0], "3024000")
	if err := eng.db.QueryRow("SELECT total_changes()").Scan(&after); err != nil || after != before {
		t.Fatalf("replay wrote again: %d -> %d (%v)", before, after, err)
	}
	delete(miners[0], "fallbackPaidLamports")
	delete(miners[1], "fallbackPaidLamports")
	save()
	check(ids[0], "3024000")
	check(ids[1], "3024000")
}

// Legacy leaderboard snapshots have the wallet total but no per-range stake.
// A batch receipt attached to one entry must never be added to prorated awards.
func TestLegacyWalletSettlement475(t *testing.T) {
	ctx := t.Context()
	_, _, e, w := setupWave1MiningTestHarness(t, nil)
	bind := e.resolveClusterBinding(ctx, "devnet")
	win := uint8(4)
	for i := uint8(0); i < 5; i++ {
		e.recordEntry(ctx, w.ID, "devnet", 475, 0, 0, i, 64+uint64(i), true, false, "commit", &i, "wide", .01, 0, 0, "", "batch", "confirmed")
	}
	e.recordEntry(ctx, w.ID, "devnet", 475, 0, 0, 3, 0, false, false, "claim_sat", nil, "", 0, .073568602, 0, "", "one", "confirmed")
	e.recordEntry(ctx, w.ID, "devnet", 475, 0, 0, 4, 0, false, false, "claim_sat", nil, "", 0, .211594343, 0, "", "two", "confirmed")
	miner := RoundMinerEntry{Address: w.PublicKey, Entries: 5, CommittedSOL: .05, ReturnedSOL: .046123844, EarnedSAT: .285162945, ExactHits: 1}
	save := func() {
		raw, err := json.Marshal(LeaderboardRound{RoundSlot: 475, WinningRange: &win, Start: 1796079600, Phase: "normal", Miners: []RoundMinerEntry{miner}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.db.ExecContext(ctx, `INSERT OR REPLACE INTO mining_settled_rounds(cluster,program_id,ledger_id,round_slot,stage,start_sec,settled_at,payload_json,updated_at) VALUES(?,?,?,475,3,1796079600,1796080200,?,1796080200)`, "devnet", bind.ProgramID, bind.LedgerID, string(raw))
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func() []ArchivedWalletRound {
		rows, err := e.ListArchivedWalletRounds(ctx, "devnet", w.ID, 200)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	miner.RangeStakeSOL[0] = .01
	save()
	if len(read()) != 0 {
		t.Fatal("partial range source accepted")
	}
	miner.RangeStakeSOL = [5]float64{}
	save()
	for _, change := range []string{"status='unknown'", "selection=NULL", "nonce=65", "revealed=0"} {
		if _, err := e.db.Exec("UPDATE mining_entries SET " + change + " WHERE entry_row=0 AND kind='commit'"); err != nil {
			t.Fatal(err)
		}
		if len(read()) != 0 {
			t.Fatalf("accepted %s", change)
		}
		if _, err := e.db.Exec("UPDATE mining_entries SET status='confirmed', selection=0, nonce=64, revealed=1 WHERE entry_row=0 AND kind='commit'"); err != nil {
			t.Fatal(err)
		}
	}
	rows := read()
	if len(rows) != 1 || rows[0].ReturnedLamports != "46123844" || rows[0].SatAwarded != .285162945 || rows[0].ExactStakeSOL != .01 || rows[0].RangeStakeLamports[4] != "10000000" || rows[0].FallbackPaidLamports != "" {
		t.Fatalf("wrong legacy totals %+v", rows)
	}
}

// The keeper can learn a terminal result while the original commit call
// is still waiting for the signer, including across a process restart.
func TestCommitReceiptOrdering(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if e != nil {
			e.Close()
		}
	}()
	legs := make([]pendingLegRecord, 5)
	for i := range legs {
		nonce := 64 + uint64(i)
		salt, err := e.sealSalt("one", "devnet", 2339, nonce, strings.Repeat("ab", 32))
		if err != nil {
			t.Fatal(err)
		}
		legs[i] = pendingLegRecord{EntryIndex: uint32(i), Nonce: nonce, Selection: uint8(i), AmountSOL: 0.012, SaltSealed: salt}
	}
	ids, err := e.persistCommitBatch(ctx, "one", "devnet", 2339, 2, "wide", "rev", 60_000_000, legs, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, last := ids[0], ids[4]
	if err := e.finalizeWriteAheadEntries(ctx, []string{first, "missing"}, "partial", custody.LedgerConfirmed); err == nil {
		t.Fatal("partial batch accepted")
	}
	if err := e.finalizeWriteAheadEntries(ctx, []string{first}, "batch", custody.LedgerReserved); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec := custody.LedgerEntry{WalletID: "one", Cluster: "devnet", Operation: custody.MiningOpCommit, ReviewID: "rev", TxSignature: "batch", State: custody.LedgerConfirmed}
	if err := e.applyMiningReceipts(ctx, "one", []custody.LedgerEntry{rec}); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		var count int
		if err := e.db.QueryRow("SELECT count(*) FROM mining_entries WHERE status='confirmed' AND tx_signature='batch'").Scan(&count); err != nil || count != 5 {
			t.Fatalf("got %d of 5 confirmed entries: %v", count, err)
		}
	}
	check()
	if err := e.finalizeWriteAheadEntries(ctx, []string{first, last}, "batch", custody.LedgerBroadcast); err != nil {
		t.Fatal(err)
	}
	check()
	if err := e.finalizeWriteAheadEntries(ctx, []string{first, last}, "other", custody.LedgerFailed); err == nil {
		t.Fatal("conflicting signature accepted")
	}
	check()
	if err := e.finalizeWriteAheadEntries(ctx, []string{first, last}, "batch", custody.LedgerFailed); err == nil {
		t.Fatal("conflicting terminal state accepted")
	}
	check()
}
