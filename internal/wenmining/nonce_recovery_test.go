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
