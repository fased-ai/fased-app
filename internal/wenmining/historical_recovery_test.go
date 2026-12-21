package wenmining

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

// Reproduce the split, permissionless claims in #475 without real wallet
// identities, RPC credentials, or a live signer.
func TestHistoricalRecovery475(t *testing.T) {
	ctx := t.Context()
	_, _, e, w := setupWave1MiningTestHarness(t, nil)
	b := clusterBinding{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, Mint: onchain.WENMiningDevnetQAMint, Enabled: true}
	win := uint8(4)
	for i := uint8(0); i < 5; i++ {
		e.recordEntry(ctx, w.ID, "devnet", 475, 1, 0, i, 64+uint64(i), true, false, "commit", &i, "wide", .01, 0, 0, "", "commit", "confirmed")
	}
	if _, err := e.db.Exec("UPDATE mining_entries SET revealed=1,nonce_closed=1,sat_claimed=(entry_row>=3)"); err != nil {
		t.Fatal(err)
	}
	r := LeaderboardRound{RoundSlot: 475, Start: 1796079600, Phase: "normal", WinningRange: &win, EntryCount: 10, MinerCount: 2, MinerBtcSolSOL: .005509664, Miners: []RoundMinerEntry{
		{Address: w.PublicKey, Entries: 5, CommittedSOL: .05, ReturnedSOL: .046123844, EarnedSAT: .285162945, ExactHits: 1},
		{Address: "other", Entries: 5, CommittedSOL: .05, ReturnedSOL: .046123844, EarnedSAT: .285162945, ExactHits: 1}}}
	raw, _ := json.Marshal(r)
	if _, err := e.db.Exec("INSERT INTO mining_settled_rounds(cluster,program_id,ledger_id,round_slot,stage,start_sec,settled_at,payload_json,updated_at) VALUES(?,?,?,475,3,1796079600,1796080200,?,1796080200)", b.Cluster, b.ProgramID, b.LedgerID, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := e.archiveLocalSettlements(ctx, b.Cluster, b, w.ID, w.PublicKey); err != nil {
		t.Fatal(err)
	}
	rt, _ := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	round, _ := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, 475)
	page, _ := onchain.WENMiningShardPagePDA(b.ProgramID, round, 1, 0)
	vault, _ := onchain.WENMiningMinerBTCVaultPDA(b.ProgramID, b.LedgerID)
	ata, _ := onchain.WENMiningAssociatedTokenAddress(w.PublicKey, b.Mint)
	issuance, _ := onchain.WENMiningIssuancePDA(b.ProgramID, b.LedgerID)
	shard, _ := onchain.WENMiningShardPDA(b.ProgramID, round, 1)
	var mode string
	var calls int
	rpc := func(_ context.Context, cluster, method string, params any) (json.RawMessage, error) {
		calls++
		key := params.([]any)[0].(string)
		if cluster != "devnet" || key == w.PublicKey {
			t.Fatal("wrong RPC scope")
		}
		names := []string{"close", "sat4", "btc4", "btc3", "sat3", "principal", "commit"}
		if method == "getSignaturesForAddress" {
			if key != page {
				t.Fatal("wrong page")
			}
			var rows []any
			for i, s := range names {
				if s == mode {
					continue
				}
				rows = append(rows, map[string]any{"signature": s, "slot": 100 - i, "confirmationStatus": "finalized", "err": nil})
			}
			if mode == "duplicate" {
				rows = append([]any{rows[0]}, rows...)
			}
			return json.Marshal(rows)
		}
		if method != "getTransaction" {
			t.Fatal(method)
		}
		if mode == "quota" {
			return nil, fmt.Errorf("quota exhausted")
		}
		i := 0
		for names[i] != key {
			i++
		}
		keys := []string{"payer", rt, round, page, w.PublicKey, vault, custody.SolanaTokenProgram, b.Mint, issuance, ata, b.ProgramID, shard}
		pre := []int{10000, 1, 50000000, 1, 1000, 1, 1, 1, 1, 1, 1, 1}
		post := append([]int{}, pre...)
		post[0] -= 5000
		data := make([]byte, 20)
		copy(data, "LV1X\x01")
		binary.LittleEndian.PutUint64(data[6:], 475)
		data[14] = 1
		accounts := []int{1, 2, 3}
		meta := map[string]any{"err": nil, "preBalances": pre, "postBalances": post, "fee": 5000}
		switch key {
		case "close":
			data[5] = 46
			data = data[:19]
			accounts = []int{1, 2, 11, 3, 4}
			post[3] = 0
			post[4]++
		case "principal":
			data[5], data[19] = 42, 31
			accounts = append(accounts, 4, 4, 4, 4, 4)
			post[2] -= 46123844
			post[4] += 46123844
			if mode == "wrong-mask" {
				data[19] = 15
			}
		case "btc3", "btc4":
			data[5], data[19] = 44, key[3]-'0'
			accounts = append(accounts, 5, 4, 6)
			amount := map[string]int{"btc3": 710713, "btc4": 2044119}[key]
			post[2] -= amount
			post[4] += amount
			switch mode {
			case "wrong-source":
				post[2]++
			case "wrong-owner":
				keys[4] = "other"
			case "wrong-program":
				keys[10] = "other"
			case "failed":
				meta["err"] = "failed"
			case "wrong-page":
				data[15] = 1
			case "over-budget":
				post[2] -= 4000000
				post[4] += 4000000
			}
		case "sat3", "sat4":
			data[5], data[19] = 52, 1<<(key[3]-'0')
			accounts = append(accounts, 7, 8, 9, 6)
			amount := map[string]int{"sat3": 73568602, "sat4": 211594343}[key]
			if mode == "short" {
				amount--
			}
			tb := func(v int) []any {
				return []any{map[string]any{"accountIndex": 9, "owner": w.PublicKey, "mint": b.Mint, "uiTokenAmount": map[string]any{"amount": fmt.Sprint(v)}}}
			}
			meta["preTokenBalances"] = tb(10)
			meta["postTokenBalances"] = tb(10 + amount)
		default:
			t.Fatal("unexpected lookup", key)
		}
		ix := map[string]any{"programIdIndex": 10, "accounts": accounts, "data": onchain.Base58(data)}
		return json.Marshal(map[string]any{"slot": 100 - i, "meta": meta, "transaction": map[string]any{"signatures": []string{key}, "message": map[string]any{"accountKeys": keys, "instructions": []any{ix}}}})
	}
	check := func(paid string, missing int) {
		t.Helper()
		var actual string
		var flags int
		if err := e.db.QueryRow("SELECT coalesce(json_extract(payload_json,'$.fallbackPaidLamports'),'') FROM mining_wallet_ledger WHERE round_slot=475").Scan(&actual); err != nil {
			t.Fatal(err)
		}
		if err := e.db.QueryRow("SELECT sum(3-sol_claimed-sat_claimed-btc_claimed) FROM mining_entries WHERE kind='commit'").Scan(&flags); err != nil {
			t.Fatal(err)
		}
		if actual != paid || flags != missing {
			t.Fatalf("%s: paid %q missing %d", mode, actual, flags)
		}
	}
	run := func() bool { return e.reconcileHistoricalRound(ctx, b, w.ID, w.PublicKey, 475, rpc) }
	check("", 13)
	for _, bad := range []string{"close", "btc3", "sat4", "principal", "commit", "duplicate", "quota", "short", "wrong-mask", "wrong-source", "wrong-owner", "wrong-program", "failed", "wrong-page", "over-budget"} {
		mode = bad
		if run() {
			t.Fatal("accepted", bad)
		}
		check("", 13)
	}
	mode = ""
	exec := func(query string) {
		t.Helper()
		if _, err := e.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMP TRIGGER fail_flags BEFORE UPDATE OF btc_claimed ON mining_entries BEGIN SELECT RAISE(ABORT,'fixture'); END")
	if run() {
		t.Fatal("partial commit")
	}
	check("", 13)
	exec("DROP TRIGGER fail_flags")
	mainnet := b
	mainnet.Cluster = "mainnet-beta"
	calls = 0
	if e.reconcileHistoricalRound(ctx, mainnet, w.ID, w.PublicKey, 475, rpc) || calls != 0 {
		t.Fatal("wrong network")
	}
	next := func(current uint64, now int64) {
		e.recoverNextHistoricalRound(ctx, b, w.ID, w.PublicKey, current, now, rpc)
	}
	next(476, 10)
	if calls != 0 {
		t.Fatal("recent round queried")
	}
	mode = "quota"
	next(480, 20)
	if calls == 0 {
		t.Fatal("historical candidate skipped")
	}
	check("", 13)
	mode = ""
	calls = 0
	next(480, 321)
	if calls != 0 {
		t.Fatal("failed page retried during backoff")
	}
	next(480, 90000)
	check("2754832", 0)
	calls = 0
	if run() || calls != 0 {
		t.Fatal("completed round re-read")
	}
	check("2754832", 0)
	exec("UPDATE mining_wallet_ledger SET payload_json=json_remove(payload_json,'$.fallbackPaidLamports')")
	if !run() {
		t.Fatal("receipt-only recovery failed")
	}
	check("2754832", 0)

	// A wallet whose Journal was never opened must also pick up the local
	// indexed payment, without spending RPC credits or rewriting history.
	exec("DELETE FROM mining_wallet_ledger WHERE round_slot=475")
	exec(`UPDATE mining_settled_rounds SET payload_json=json_set(payload_json,'$.miners[0].fallbackPaidLamports','2754832','$.miners[1].fallbackPaidLamports','2754832') WHERE round_slot=475`)
	calls = 0
	next(481, 190000)
	check("2754832", 0)
	next(482, 191000)
	check("2754832", 0)
	if calls != 0 {
		t.Fatal("indexed payment triggered a page lookup")
	}
}

// The public keeper scanned, allocated and paid both #2456 pages together.
// Each page proof must attribute only its own share of the round debit.
func TestHistoricalSharedPrincipal2456(t *testing.T) {
	b := onchain.WENMiningDevnetQAProgramID
	ledger := onchain.WENMiningDevnetQALedgerID
	rt, _ := onchain.WENMiningRuntimePDA(b, ledger)
	rk, _ := onchain.WENMiningRoundPDA(b, ledger, 2456)
	page1, _ := onchain.WENMiningShardPagePDA(b, rk, 1, 0)
	page3, _ := onchain.WENMiningShardPagePDA(b, rk, 3, 0)
	sh1, _ := onchain.WENMiningShardPDA(b, rk, 1)
	sh3, _ := onchain.WENMiningShardPDA(b, rk, 3)
	keys := []string{"payer", b, rt, rk, page1, page3, "first", "second", sh1, sh3}
	sig := pageSignature{Signature: "shared", Slot: 533055123}
	for _, mode := range []string{"valid", "wrong-other-page", "unbalanced", "same-recipient", "mismatched-tag", "outside-credit", "wrong-mask", "other-round", "duplicate-page", "wrong-shard"} {
		for _, tag := range []byte{40, 41, 42} {
			p := pageProof{historicalBatch: historicalBatch{slot: 2456, shard: 1, mask: 31, principal: 55440001}, program: b, owner: "first", runtime: rt, roundKey: rk, shardKey: sh1, pageKey: page1, closed: true}
			pre := []int{10000, 1, 1, 120000000, 1, 1, 100, 100, 1, 1}
			post := append([]int{}, pre...)
			post[0] -= 5000
			if tag == 42 {
				post[3] -= 110880002
				post[6] += 55440001
				post[7] += 55440001
			}
			var ixs []any
			for i := 0; i < 2; i++ {
				data := make([]byte, 20)
				copy(data, "LV1X\x01")
				data[5] = tag
				binary.LittleEndian.PutUint64(data[6:], 2456)
				data[14] = byte(i*2 + 1)
				data[19] = 1
				ac := []int{2, 3, 8 + i, 4 + i}
				if tag == 42 {
					data[19] = 31
					ac = []int{2, 3, 4 + i, 6 + i, 6 + i, 6 + i, 6 + i, 6 + i}
				}
				if i == 1 {
					switch mode {
					case "wrong-other-page":
						data[15] = 1
					case "unbalanced":
						post[3]++
					case "same-recipient":
						ac[3] = 6
					case "mismatched-tag":
						data[5] = 53
					case "outside-credit":
						post[7]--
						post[9]++
					case "wrong-mask":
						data[19] = 3
					case "other-round":
						data[6]++
					case "duplicate-page":
						data[14] = 1
						ac[2] = 4
					case "wrong-shard":
						data[14] = 2
					}
				}
				ixs = append(ixs, map[string]any{"programIdIndex": 1, "accounts": ac, "data": onchain.Base58(data)})
			}
			raw, _ := json.Marshal(map[string]any{"slot": sig.Slot, "transaction": map[string]any{"signatures": []string{sig.Signature}, "message": map[string]any{"accountKeys": keys, "instructions": ixs}}, "meta": map[string]any{"err": nil, "preBalances": pre, "postBalances": post, "fee": 5000}})
			if p.consume(raw, sig) != (mode == "valid") {
				t.Fatalf("%s tag %d", mode, tag)
			}
			if mode == "valid" && tag == 42 && (p.solMask != 31 || p.returned != 55440001) {
				t.Fatal("credited the other wallet")
			}
		}
	}
}

type roundStatsTransport func(*http.Request) (*http.Response, error)

func (f roundStatsTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// No portfolio read, wallet selection or archive sync may be needed to persist
// the two different payments from #2500, even during historical RPC backoff.
func TestUnattendedReceipts2500(t *testing.T) {
	testUnattendedReceipts(t, false, 2, false)
}

// In #2504 the first indexed snapshot only had principal. A successful
// claim should make the next refresh independent of the idle sweep timer.
func TestPostClaimReceipts2504(t *testing.T) {
	for _, paidAt := range []int{1, 2, 3, 4, 0} {
		t.Run(fmt.Sprintf("paidOnRequest%d", paidAt), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { testUnattendedReceipts(t, true, paidAt, false) })
		})
	}
}

// Replay the two equal payouts from #2706 with an independent index refresh.
// Use real SQLite and wall time here, without waiting for a keeper sweep.
func TestIndexedPayout2706(t *testing.T) {
	testUnattendedReceipts(t, true, 1, true)
}

func testUnattendedReceipts(t *testing.T, postClaim bool, paidAt int, replay2706 bool) {
	ctx := t.Context()
	b := clusterBinding{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, Mint: onchain.WENMiningDevnetQAMint, Enabled: true}
	wallets := []historyWallet{{id: "one", pub: onchain.WENMiningDevnetQAProgramID}, {id: "two", pub: onchain.WENMiningDevnetQALedgerID}}
	amounts := [5]float64{.010002, .010002, .010002, .019284, .01071}
	var miners []map[string]any
	var now int64
	started := time.Now()
	slot, principal, budget, paid1, paid2 := uint64(2500), "56259600", "5247331", "2623666", "2623665"
	if postClaim {
		slot, principal, budget, paid1, paid2 = 2504, "55451789", "6477409", "3238704", "3238705"
	}
	if replay2706 {
		slot, principal, budget, paid1, paid2 = 2706, "55864191", "5883550", "2941775", "2941775"
	}
	calls := 0
	var indexed wenProtocolStatsPayload
	const endpoint = "https://rounds.invalid/protocol-stats"
	client := &http.Client{Transport: roundStatsTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if postClaim && calls > 1 {
			// A partial multi-recipient response must never complete either wallet.
			miners[0]["fallbackPaidLamports"] = paid1
		}
		if paidAt > 1 && calls == paidAt {
			// A request start must not be reported as observing a verified payout.
			if postClaim {
				now += 2
			}
			miners[0]["fallbackPaidLamports"] = paid1
			miners[1]["fallbackPaidLamports"] = paid2
		}
		if req.Method != "GET" || req.URL.String() != endpoint || req.Body != nil {
			return nil, fmt.Errorf("unexpected request")
		}
		r := map[string]any{"roundSlot": fmt.Sprint(slot), "start": 1797294600, "phase": "normal", "winningRange": 3, "winningLetter": "D", "entryCount": 10, "uniqueMiners": 2, "totalStakeLamports": "120000000", "completePrincipal": true, "minerBtcTotalAtoms": "0", "minerBtcSolLamports": budget, "totalCreditWeight": "2", "miners": miners}
		if postClaim {
			r["start"], r["winningRange"], r["winningLetter"] = 1797297000, 2, "C"
		}
		if replay2706 {
			r["start"] = 1797418200
		}
		raw, err := json.Marshal(map[string]any{"schema": wenProtocolStatsSchema, "identity": map[string]any{"binding": map[string]string{"program": b.ProgramID, "ledger": b.LedgerID}}, "rounds": []any{r}})
		if paidAt == 1 && calls == 1 && err == nil {
			err = json.Unmarshal(raw, &indexed)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, err
	})}
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0).Add(time.Since(started)) }, HTTPClient: client, ProtocolStatsURLs: map[string][]string{"devnet": {endpoint}}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if e != nil {
			e.Close()
		}
	}()
	for i, w := range wallets {
		for j, amount := range amounts {
			sel := uint8(j)
			e.recordEntry(ctx, w.id, b.Cluster, slot, uint8(i+1), 0, sel, 64+uint64(j), true, false, "commit", &sel, "custom", amount, 0, 0, "", "batch"+w.id, custody.LedgerConfirmed)
		}
		miners = append(miners, map[string]any{"wallet": w.pub, "entries": 5, "stakeLamports": "60000000", "returnedLamports": principal, "rangeStakeLamports": []string{"10002000", "10002000", "10002000", "19284000", "10710000"}, "satAtoms": "342195534", "creditWeight": "1", "btcAtoms": "0"})
		e.recordKeeperOpOutcomeWithDelay("history:"+w.id, false, 100, 300)
	}
	if _, err := e.db.Exec("UPDATE mining_entries SET revealed=1,nonce_closed=1,sol_claimed=1,sat_claimed=1,btc_claimed=0 WHERE round_slot=?", slot); err != nil {
		t.Fatal(err)
	}
	check := func(w historyWallet, want string, flags int) {
		t.Helper()
		var paid, gotPrincipal string
		var n int
		if err := e.db.QueryRow("SELECT coalesce(json_extract(payload_json,'$.fallbackPaidLamports'),''),json_extract(payload_json,'$.returnedLamports') FROM mining_wallet_ledger WHERE wallet_pubkey=? AND round_slot=?", w.pub, slot).Scan(&paid, &gotPrincipal); err != nil {
			t.Fatal(err)
		}
		if err := e.db.QueryRow("SELECT sum(btc_claimed) FROM mining_entries WHERE wallet_id=? AND round_slot=? AND kind='commit'", w.id, slot).Scan(&n); err != nil {
			t.Fatal(err)
		}
		var observed, written, indexedAt int64
		if err := e.db.QueryRow(`SELECT coalesce(json_extract(l.payload_json,'$.receiptTiming.observedAtMs'),0),
 coalesce(json_extract(l.payload_json,'$.receiptTiming.writeAtMs'),0),s.updated_at
 FROM mining_wallet_ledger l JOIN mining_settled_rounds s USING(cluster,program_id,ledger_id,round_slot)
 WHERE l.wallet_pubkey=? AND l.round_slot=?`, w.pub, slot).Scan(&observed, &written, &indexedAt); err != nil {
			t.Fatal(err)
		}
		if want == "" && (observed != 0 || written != 0) {
			t.Fatal("timing attributed to an incomplete payout")
		}
		if want != "" && postClaim {
			expected := int64(118000) + time.Since(started).Milliseconds()
			expectedWrite := expected
			if paidAt == 1 {
				expected, expectedWrite = 115000, 115000
				if w.id == wallets[0].id {
					expectedWrite = 147000
				}
			}
			if replay2706 {
				if observed < 115000 || written < observed || written-observed >= 1000 {
					t.Fatalf("unexpected archive delay observed=%d written=%d", observed, written)
				}
			} else if observed != expected || written != expectedWrite || indexedAt != observed/1000 {
				t.Fatalf("receipt timing observed=%d expected=%d written=%d indexed=%d", observed, expected, written, indexedAt)
			}
			t.Logf("receipt timing observed=%d write=%d delay=%dms", observed, written, written-observed)
		}
		if paid != want || gotPrincipal != principal || n != flags {
			t.Fatalf("%s paid %q principal %s flags %d", w.id, paid, gotPrincipal, n)
		}
	}
	run := func(at int64) {
		now = at
		// Reproduce #2677: the claim arrives while #2678 races and
		// #2679 accepts commits. Use the same clock as the production sweep.
		interval := onchain.WENMiningRoundIntervalSec
		commitSlot, _ := deriveWENMiningSlot(int64(slot+1)*interval+147, nil)
		if commitSlot != slot+2 {
			t.Fatalf("unexpected commit window %d for settled round %d", commitSlot, slot)
		}
		for i, w := range wallets {
			wallets[i].postClaim = e.recentSettlementConfirmed(ctx, b.Cluster, w.id, commitSlot, now)
		}
		var sweep historySweep
		for i, w := range wallets {
			result := walletSweepResult{historySlot: commitSlot, historyBinding: b, postClaim: w.postClaim}
			if postClaim && i == 0 {
				// A new round on the first wallet must not starve the second.
				result.activeCommits, result.nextReveal = 5, now+300
			}
			sweep.add(result, w.id, w.pub)
		}
		e.scheduleHistoricalRecovery(sweep, now)
		e.waitBackgroundSync()
	}
	updates, unsubscribe := e.Subscribe()
	defer func() { unsubscribe() }()
	restart := func() {
		t.Helper()
		unsubscribe()
		e.Close()
		e, err = NewEngine(cfg)
		if err != nil {
			t.Fatal(err)
		}
		updates, unsubscribe = e.Subscribe()
	}
	checkEvents := func(want int) {
		t.Helper()
		n := 0
		for len(updates) > 0 {
			ev := <-updates
			if ev.Event == "receipt.updated" {
				if ev.RoundSlot != slot || ev.Cluster != b.Cluster {
					t.Fatalf("wrong receipt event: %+v", ev)
				}
				n++
			}
		}
		if n != want {
			t.Fatalf("got %d receipt notifications, want %d for committed wallets", n, want)
		}
	}
	run(101)
	checkEvents(2)
	check(wallets[0], "", 0)
	check(wallets[1], "", 0)
	if postClaim {
		w := wallets[1]
		e.recordEntry(ctx, w.id, b.Cluster, slot, 2, 0, 0, 0, false, false, "claim_sat", nil, "", 0, 0, 0, "", "claim", custody.LedgerBroadcast)
		run(106)
		checkEvents(0)
		if wallets[1].postClaim || calls != 1 {
			t.Fatal("unconfirmed claim bypassed the normal cooldown")
		}
		if _, err := e.db.Exec("UPDATE mining_entries SET status='confirmed' WHERE tx_signature='claim'"); err != nil {
			t.Fatal(err)
		}
		if paidAt == 1 {
			// Analytics already fetched the complete public result. Rebuild
			// both receipts locally, even with the network unavailable.
			indexed.Rounds[0].Miners[0].FallbackPaidLamports = paid1
			indexed.Rounds[0].Miners[1].FallbackPaidLamports = paid2
			if replay2706 {
				now = 115
				begin := time.Now()
				e.persistIndexerRounds(ctx, b.Cluster, b, &indexed, now)
				elapsed := time.Since(begin)
				check(wallets[0], paid1, 5)
				check(wallets[1], paid2, 5)
				checkEvents(2)
				if calls != 1 || elapsed >= time.Second {
					t.Fatalf("refresh calls=%d elapsed=%s", calls, elapsed)
				}
				t.Logf("index commit and both wallet writes in %s", elapsed)
				restart()
				check(wallets[0], paid1, 5)
				check(wallets[1], paid2, 5)
				return
			}
			// Only the first wallet fails to write. No additional HTTP request
			// can fix that. The next ordinary sweep must use the local data.
			if _, err := e.db.Exec(`CREATE TRIGGER fail_first BEFORE UPDATE ON mining_wallet_ledger
 WHEN OLD.wallet_pubkey='` + wallets[0].pub + `' BEGIN SELECT RAISE(ABORT,'test failure'); END`); err != nil {
				t.Fatal(err)
			}
			// #2706: analytics can observe a balanced payment between sweeps.
			// No timer, wallet history read or further HTTP request should be needed.
			now = 115
			e.persistIndexerRounds(ctx, b.Cluster, b, &indexed, now)
			check(wallets[1], paid2, 5)
			checkEvents(1)
		}
		run(116)
		if paidAt == 1 {
			checkEvents(0)
		}
		if wallets[0].postClaim || !wallets[1].postClaim {
			t.Fatal("wrong wallet or missed delayed confirmation")
		}
		if paidAt == 1 {
			check(wallets[0], "", 0)
			check(wallets[1], paid2, 5)
			if calls != 1 {
				t.Fatalf("unexpected network when settlement is local: %d calls", calls)
			}
			if _, err := e.db.Exec("DROP TRIGGER fail_first"); err != nil {
				t.Fatal(err)
			}
			// Crash after only wallet two archived. No UI or additional RPC
			// should be required to finish the first wallet from local evidence.
			restart()
			run(147)
		}
		if paidAt == 0 {
			check(wallets[0], "", 0)
			check(wallets[1], "", 0)
			run(120)
			checkEvents(0)
			if calls != 4 || time.Since(started) != 33*time.Second {
				t.Fatalf("unbounded or duplicate refreshes: requests=%d elapsed=%s", calls, time.Since(started))
			}
			// A regular sweep 60s after confirmation is only 27s after
			// the last fast probe. Do not reuse an incomplete response.
			time.Sleep(23 * time.Second) // run(120) advanced the injected clock by 4s.
			e.reconcileRecentReceipts(ctx, b, wallets, slot+2, false)
			if calls != 5 {
				t.Fatalf("regular sweep reused partial payout: %d requests", calls)
			}
			check(wallets[0], "", 0)
			check(wallets[1], "", 0)
			return
		}
		if want := map[int]time.Duration{2: 0, 3: 15 * time.Second, 4: 33 * time.Second}[paidAt]; time.Since(started) != want {
			t.Fatalf("post-claim refresh took %s, want %s", time.Since(started), want)
		}
	} else {
		run(132)
	}
	check(wallets[0], paid1, 5)
	check(wallets[1], paid2, 5)
	if paidAt == 1 {
		checkEvents(1)
	} else {
		checkEvents(2)
	}
	if paidAt == 1 {
		restart()
	}
	run(163)
	checkEvents(0)
	if paidAt == 1 {
		check(wallets[0], paid1, 5)
		check(wallets[1], paid2, 5)
	}
	if calls != paidAt {
		t.Fatalf("expected %d shared refreshes and no completed replay, got %d", paidAt, calls)
	}
}

func TestReceiptSweepRevealPriority(t *testing.T) {
	const now = 1000
	b := clusterBinding{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, Mint: onchain.WENMiningDevnetQAMint, Enabled: true}
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	eligible := walletSweepResult{historySlot: 2505, historyBinding: b, postClaim: true}
	for _, tc := range []struct {
		name  string
		other walletSweepResult
	}{
		{"unknown deadline", walletSweepResult{activeCommits: 1}},
		{"approaching reveal", walletSweepResult{activeCommits: 5, nextReveal: now + 90}},
		{"round changed", walletSweepResult{historySlot: 2506, historyBinding: b}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var batch historySweep
			batch.add(eligible, "one", "a")
			batch.add(tc.other, "two", "b")
			batch.add(walletSweepResult{activeCommits: 5, nextReveal: now + 300}, "three", "c")
			e.scheduleHistoricalRecovery(batch, now)
			e.waitBackgroundSync()
			if e.historyStartedSlot != 0 || e.keeperOpBackedOff("history:recent:devnet", now) {
				t.Fatal("unsafe sweep consumed the receipt refresh")
			}
		})
	}
	var safe historySweep
	safe.add(walletSweepResult{historySlot: 2505, historyBinding: b, activeCommits: 5, nextReveal: now + 300}, "one", "a")
	e.scheduleHistoricalRecovery(safe, now)
	e.waitBackgroundSync()
	if !e.keeperOpBackedOff("history:recent:devnet", now) || e.keeperOpBackedOff("history:one", now) {
		t.Fatal("expected only recent receipt checks while a commit is active")
	}
}

func TestQuietWalletKeeperDelay(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1797418800, 0)
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.lastKeeperStatus = SelfKeeperStatus{Cluster: "devnet", SweptWallets: 2, LastSweepSummary: "idle", LastSweepAt: now.Unix()}
	check := func(want time.Duration) {
		t.Helper()
		if d := e.nextKeeperDelay(ctx, 10*time.Second); d != want {
			t.Fatalf("got %v, want %v", d, want)
		}
	}
	check(30 * time.Second)
	e.markWSHealthy("devnet", 90*time.Second)
	check(60 * time.Second)
	e.clearWSHealthy("devnet")
	check(30 * time.Second)
	e.markWSHealthy("devnet", 90*time.Second)
	targets := []sweepTarget{{cluster: "devnet"}, {cluster: "devnet"}}
	for i := range targets {
		targets[i].wallet.Policy.Mining = &custody.MiningPolicy{Cluster: "devnet", AutoClaim: true}
	}
	if needsKeeperCadence(targets) {
		t.Fatal("idle claim wallets require unnecessary polling")
	}
	targets[1].wallet.Policy.Mining.AllowFallbackCrank = true
	e.keeperNeedsCadence = needsKeeperCadence(targets)
	check(30 * time.Second)
	e.keeperNeedsCadence = false
	e.lastKeeperStatus.ActiveRoundCommits = 1
	e.lastKeeperStatus.NextRevealAt = now.Unix() + 8
	check(3 * time.Second)
	e.lastKeeperStatus.ActiveRoundCommits = 0
	e.lastKeeperStatus.NextRevealAt = 0
	e.lastKeeperStatus.PendingClaimsCount = 1
	check(10 * time.Second)
	e.lastKeeperStatus.PendingClaimsCount = 0
	e.recordEntry(ctx, "second", "devnet", 2706, 0, 0, 0, 1, false, false, "commit", nil, "", 0, 0, 0, "", "pending", custody.LedgerBroadcast)
	check(30 * time.Second)
}

func TestFundedKeeperDelay(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1797427900, 0)
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, wid := range []string{"one", "two"} {
		for i := uint8(0); i < 5; i++ {
			e.recordEntry(ctx, wid, "devnet", 2723, 1, 0, i, 64+uint64(i), false, false, "commit", &i, "custom", .012, 0, 0, "", "batch"+wid, custody.LedgerConfirmed)
		}
	}
	e.lastKeeperStatus = SelfKeeperStatus{Cluster: "devnet", SweptWallets: 2, LastSweepSummary: "idle", ActiveRoundCommits: 10, NextRevealAt: now.Unix() + 300}
	check := func(sec int) {
		t.Helper()
		if got := e.nextKeeperDelay(ctx, 10*time.Second); got != time.Duration(sec)*time.Second {
			t.Fatalf("got %s want %ds", got, sec)
		}
	}
	check(10)
	e.markWSHealthy("devnet", 90*time.Second)
	check(60)
	e.lastKeeperStatus.PendingClaimsCount = 1
	check(10)
	e.lastKeeperStatus.PendingClaimsCount = 0
	e.keeperNeedsCadence = true
	check(10)
	e.keeperNeedsCadence = false
	e.lastKeeperStatus.NextRevealAt = now.Unix() + 95
	check(10)
	e.lastKeeperStatus.NextRevealAt = now.Unix() + 8
	check(3)
	e.lastKeeperStatus.NextRevealAt = now.Unix() + 300
	e.recordEntry(ctx, "one", "devnet", 2722, 1, 0, 1, 88, true, false, "claim_sat", nil, "", 0, 0, 0, "", "pending", custody.LedgerBroadcast)
	check(10)
	if _, err := e.db.Exec("UPDATE mining_entries SET status='failed' WHERE tx_signature='pending'"); err != nil {
		t.Fatal(err)
	}
	check(60)
	e.recordEntry(ctx, "two", "devnet", 2722, 1, 0, 1, 99, true, false, "commit", nil, "", .01, 0, 0, "", "older", custody.LedgerConfirmed)
	check(10)
}
