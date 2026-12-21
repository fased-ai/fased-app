package wenmining

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

// #2730: the principal was known before the external keeper closed nonces.
// A separate balanced fallback arrived while the first proof was still live.
func TestRecentNonceRecovery2730(t *testing.T) {
	ctx := t.Context()
	const end int64 = 1797433200
	var program string
	calls := 0
	live := true
	mock := testRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var req struct{ Method string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		var result string
		switch req.Method {
		case "getSignatureStatuses":
			result = `{"value":[{"slot":100,"confirmationStatus":"finalized","err":null}]}`
		case "getMultipleAccounts":
			account := `{"owner":"` + program + `","lamports":741600}`
			nonce := "null"
			if live {
				nonce = account
			}
			result = `{"context":{"slot":110},"value":[` + account + "," + nonce + `]}`
		default:
			t.Fatal(req.Method)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":` + result + `}`))}, nil
	})
	eng, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: "https://api.devnet.solana.com", HTTPClient: &http.Client{Transport: mock}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	b := eng.resolveClusterBinding(ctx, "devnet")
	program = b.ProgramID
	pubs := map[string]string{"first": onchain.WENMiningDevnetQAMint, "second": onchain.WENMiningDevnetQABTCMint}
	var miners []map[string]any
	for _, wid := range []string{"first", "second"} {
		for i, amount := range []float64{.010002, .010002, .010002, .019284, .010710} {
			sel := uint8(i)
			eng.recordEntry(ctx, wid, "devnet", 2730, 2, 0, sel, uint64(i+1), true, false, "commit", &sel, "trend_up", amount, 0, 0, "", "commit"+wid, custody.LedgerConfirmed)
		}
		miners = append(miners, map[string]any{"wallet": pubs[wid], "entries": 5, "stakeLamports": "60000000", "returnedLamports": "55175132", "rangeStakeLamports": []string{"10002000", "10002000", "10002000", "19284000", "10710000"}, "satAtoms": "342195534", "creditWeight": "23999988000000", "btcAtoms": "0"})
	}
	if _, err = eng.db.Exec("UPDATE mining_entries SET sol_claimed=1,sat_claimed=1,btc_claimed=(selection<3)"); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"roundSlot": "2730", "start": end - 600, "phase": "normal", "winningRange": 4, "winningLetter": "E", "entryCount": 10, "uniqueMiners": 2, "totalStakeLamports": "120000000", "completePrincipal": true, "minerBtcTotalAtoms": "0", "minerBtcSolLamports": "6870697", "totalCreditWeight": "47999976000000", "miners": miners}
	save := func(at int64) {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var row wenProtocolRound
		if err = json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		eng.persistIndexerRounds(ctx, "devnet", b, &wenProtocolStatsPayload{RecentRounds: []wenProtocolRound{row}}, end+at)
	}
	check := func(at int64, wantCalls, wantClosed, wantPaid int) {
		t.Helper()
		for wid, pub := range pubs {
			eng.reconcileSettledNonces(ctx, b, wid, pub, 2732, end+at)
			var closed, paid int
			if err := eng.db.QueryRow("SELECT sum(nonce_closed),sum(btc_claimed) FROM mining_entries WHERE wallet_id=?", wid).Scan(&closed, &paid); err != nil {
				t.Fatal(err)
			}
			if closed != wantClosed || paid != wantPaid {
				t.Fatalf("+%ds %s: closed %d paid %d, want %d/%d; RPCs %d", at, wid, closed, paid, wantClosed, wantPaid, calls)
			}
		}
		if calls != wantCalls {
			t.Fatalf("+%ds: %d calls, want %d", at, calls, wantCalls)
		}
	}
	save(148)
	check(148, 4, 0, 3)
	check(158, 4, 0, 3)
	check(162, 4, 0, 3)
	miners[0]["fallbackPaidLamports"] = "3435348"
	miners[1]["fallbackPaidLamports"] = "3435349"
	save(164)
	for wid, pub := range pubs {
		if err := eng.archiveSettlementRange(ctx, "devnet", b, wid, pub, fallbackReceipt{}, 2730, 2730); err != nil {
			t.Fatal(err)
		}
	}
	live = false
	check(179, 8, 5, 5)
	check(180, 8, 5, 5)
	check(451, 8, 5, 5)
}

func TestDevnetAutomaticNonceCloseGrace2730(t *testing.T) {
	for _, tc := range []struct {
		cluster string
		slot    uint64
		elapsed int64
		want    bool
	}{
		{"devnet", 2730, 158, true}, {"devnet", 2730, 179, true}, {"devnet", 2730, 180, false}, {"devnet", 2729, 158, false}, {"mainnet-beta", 2730, 158, false}, {"devnet", 2730, 590, false},
	} {
		round := RoundTelemetry{RoundSlot: 2732, RemainingSec: 600 - tc.elapsed}
		if got := protocolCleanupWindow(tc.cluster, round, tc.slot); got != tc.want {
			t.Fatalf("%+v: got %v", tc, got)
		}
	}
}

// An installed signer can transition a broadcast to confirmed on a later
// sweep. The whole 64-nonce account closes, even for unvested rewards.
func TestDelayedNonceCloseReceipt(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	add := func(w, c string, slot, nonce uint64, kind, sig, status string) {
		e.recordEntry(ctx, w, c, slot, 0, 0, 0, nonce, false, false, kind, nil, "", 0, 0, 0, "", sig, status)
	}
	for _, n := range []uint64{1, 63, 64, 65, 127, 128} {
		add("a", "devnet", 1, n, "commit", "c", "confirmed")
	}
	add("b", "devnet", 1, 64, "commit", "c2", "confirmed")
	add("a", "devnet", 2, 64, "commit", "c3", "confirmed")
	add("a", "mainnet-beta", 1, 64, "commit", "c4", "confirmed")
	add("a", "devnet", 1, 0, "close_nonce", "empty", "unknown")
	add("a", "devnet", 1, 65, "close_nonce", "close", "unknown")
	add("a", "devnet", 1, 128, "close_nonce", "failed", "broadcast")
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rec := custody.LedgerEntry{Operation: custody.MiningOpCloseNonce, WalletID: "a", Cluster: "devnet", State: custody.LedgerConfirmed, TxSignature: "close"}
	apply := func(r custody.LedgerEntry) {
		t.Helper()
		if err := e.applyMiningReceipts(ctx, "a", []custody.LedgerEntry{r}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int) {
		t.Helper()
		var all, group, other int
		err := e.db.QueryRowContext(ctx, `SELECT sum(nonce_closed),sum(CASE WHEN wallet_id='a' AND cluster='devnet' AND round_slot=1 AND nonce BETWEEN 64 AND 127 THEN nonce_closed ELSE 0 END),sum(sol_claimed+sat_claimed+btc_claimed) FROM mining_entries WHERE kind='commit'`).Scan(&all, &group, &other)
		if err != nil || all != want || group != want || other != 0 {
			t.Fatalf("closed=%d scoped=%d payoutFlags=%d want=%d err=%v", all, group, other, want, err)
		}
	}
	x := rec
	x.State = custody.LedgerBroadcast
	apply(x)
	x = rec
	x.TxSignature = "missing"
	apply(x)
	x = rec
	x.WalletID = "b"
	apply(x)
	x = rec
	x.TxSignature = "empty"
	apply(x)
	x = rec
	x.TxSignature = "failed"
	x.State = custody.LedgerFailed
	apply(x)
	check(0)
	apply(rec)
	check(3)
	apply(rec)
	check(3)
	rec.TxSignature = "failed"
	apply(rec)
	check(3)
}

func TestPreviousConfirmedNonceGroup(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for n, status := range map[uint64]string{0: "confirmed", 65: "confirmed", 128: "failed", 201: "unknown", 267: "broadcast", 320: "confirmed"} {
		sig := "close"
		if n == 320 {
			sig = ""
		}
		e.recordEntry(ctx, "a", "devnet", 3, 0, 0, 0, n, false, false, "close_nonce", nil, "", 0, 0, 0, "", sig, status)
	}
	for _, tc := range []struct {
		w, c    string
		slot, n uint64
		want    bool
	}{
		{"a", "devnet", 3, 64, true}, {"a", "devnet", 3, 127, true}, {"a", "devnet", 3, 1, false}, {"a", "devnet", 3, 128, false},
		{"a", "devnet", 3, 201, false}, {"a", "devnet", 3, 267, false}, {"a", "devnet", 3, 321, false}, {"b", "devnet", 3, 64, false},
		{"a", "mainnet-beta", 3, 64, false}, {"a", "devnet", 4, 64, false},
	} {
		if got, err := e.confirmedNonceGroup(ctx, tc.w, tc.c, tc.slot, tc.n); err != nil || got != tc.want {
			t.Errorf("%+v got %v err=%v", tc, got, err)
		}
	}
}

func TestAutomaticPrincipalDuringLoadedPayout(t *testing.T) {
	for _, tc := range []struct {
		cluster string
		slot    uint64
		elapsed int64
		want    bool
	}{
		{"devnet", 1, 179, true}, {"devnet", 1, 195, true}, {"devnet", 1, 221, true}, {"devnet", 1, 239, true}, {"devnet", 1, 240, false},
		{"devnet", 1, 560, false}, {"devnet", 0, 201, false}, {"devnet", 2, 201, false}, {"mainnet-beta", 1, 201, false},
	} {
		r := RoundTelemetry{RoundSlot: 3, RemainingSec: 600 - tc.elapsed}
		if got := protocolPayoutWindow(tc.cluster, r, tc.slot); got != tc.want {
			t.Errorf("payout %+v: got %v", tc, got)
		}
	}
}
