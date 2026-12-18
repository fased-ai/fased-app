package wenmining

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

// Use the scheduler itself, including its throttle, SQLite reservations and
// stopping/reveal safeguards. Unavailable proofs must never count as saved.
func TestIdleCostScheduling(t *testing.T) {
	for _, tc := range []struct {
		name    string
		current uint64
		rent    bool
	}{
		{"fees before first settlement", 2, false},
		{"later wallets before rent", 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const now = 5000
			ctx := t.Context()
			var methods []string
			mock := testRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				var req struct {
					Method string
					Params []json.RawMessage
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return nil, err
				}
				methods = append(methods, req.Method)
				if req.Method == "getTransaction" && !strings.Contains(string(req.Params[1]), "finalized") {
					t.Error("unfinalized fee request")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":[]}`))}, nil
			})
			e, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: "https://api.devnet.solana.com", HTTPClient: &http.Client{Transport: mock}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			b := clusterBinding{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, Enabled: true}
			s := historySweep{binding: b, current: tc.current}
			for i := range 6 {
				w := historyWallet{id: string(rune('a' + i)), pub: onchain.Base58(bytes.Repeat([]byte{byte(i + 1)}, 32))}
				s.wallets = append(s.wallets, w)
				e.recordKeeperOpOutcomeWithDelay("history:"+w.id, false, now, 300)
				count := 1
				if i == 2 {
					count = 3
				}
				for j := range count {
					sig := onchain.Base58(bytes.Repeat([]byte{byte(10*i + j + 1)}, 64))
					e.recordEntry(ctx, w.id, b.Cluster, 1, 0, 0, 0, uint64(64+j), false, false, "commit", nil, "wide", .012, 0, 0, "", sig, "confirmed")
					if i < 2 {
						payload, _ := json.Marshal(ExecutionReceipt{Cluster: b.Cluster, WalletID: w.id, Kind: "commit", Status: "confirmed", Slot: 123, RoundSlot: 1, Signature: sig, Deposit: 741600, RentAccounts: map[string]string{onchain.WENMiningDevnetQAMint: "741600"}})
						if _, err := e.db.Exec("INSERT INTO mining_execution_receipts(cluster,program_id,ledger_id,wallet_id,wallet_pubkey,signature,payload_json) VALUES(?,?,?,?,?,?,?)", b.Cluster, b.ProgramID, b.LedgerID, w.id, w.pub, sig, string(payload)); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			if _, err := e.db.Exec("UPDATE mining_entries SET created_at=100"); err != nil {
				t.Fatal(err)
			}
			run := func(at int64) {
				methods = nil
				e.scheduleHistoricalRecovery(s, at)
				e.waitBackgroundSync()
			}
			// No cost traffic in the protected interval before reveal.
			s.nextReveal = e.chainNowUnix() + 150
			run(now - 31)
			if len(methods) > 0 {
				t.Fatalf("read during reveal: %v", methods)
			}
			s.nextReveal = 0
			run(now)
			if strings.Join(methods, ",") != strings.Repeat("getTransaction,", 3)+"getTransaction" {
				t.Fatalf("first idle budget: %v", methods)
			}
			var reserved, largest int
			if err := e.db.QueryRow("SELECT sum(n),max(n) FROM (SELECT count(*) n FROM mining_execution_receipts WHERE payload_json IS NULL GROUP BY wallet_id)").Scan(&reserved, &largest); err != nil || reserved != 4 || largest != 2 {
				t.Fatalf("reservations %d max %d: %v", reserved, largest, err)
			}
			run(now + 29)
			if len(methods) != 0 {
				t.Fatalf("throttle bypassed: %v", methods)
			}
			run(now + 30)
			want := "getTransaction,getTransaction"
			if tc.rent {
				want += ",getSignaturesForAddress"
			}
			if strings.Join(methods, ",") != want {
				t.Fatalf("next sweep: %v", methods)
			}
		})
	}
}

// One wallet has two new commits while an older receipt is outstanding.
// The other wallet's reveal deadline must protect the entire installation.
func TestOverlappingRoundFeeScheduling(t *testing.T) {
	ctx := t.Context()
	var asked []string
	mock := testRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		if req.Method != "getTransaction" || !strings.Contains(string(req.Params[1]), "finalized") {
			t.Errorf("unexpected %v", req.Method)
		}
		var sig string
		if err := json.Unmarshal(req.Params[0], &sig); err != nil {
			return nil, err
		}
		asked = append(asked, sig)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":null}`))}, nil
	})
	e, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: "https://api.devnet.solana.com", HTTPClient: &http.Client{Transport: mock}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	b := clusterBinding{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, Enabled: true}
	w := historyWallet{id: "miner", pub: onchain.Base58(bytes.Repeat([]byte{1}, 32))}
	now := e.chainNowUnix()
	s := historySweep{binding: b, current: 3, wallets: []historyWallet{w}}
	e.recordKeeperOpOutcomeWithDelay("history:"+w.id, false, now, 300)
	var sigs []string
	for i, slot := range []uint64{1, 2, 2, 3} {
		sig := onchain.Base58(bytes.Repeat([]byte{byte(i + 1)}, 64))
		sigs = append(sigs, sig)
		e.recordEntry(ctx, w.id, b.Cluster, slot, 0, 0, 0, uint64(64+i), false, false, "commit", nil, "wide", .012, 0, 0, "", sig, "confirmed")
	}
	if _, err := e.db.Exec("UPDATE mining_entries SET created_at=?+round_slot", now-100); err != nil {
		t.Fatal(err)
	}
	run := func(at int64) { asked = nil; e.scheduleHistoricalRecovery(s, at); e.waitBackgroundSync() }
	s.add(walletSweepResult{activeCommits: 1, nextReveal: now + 420}, "other", "")
	run(now)
	if len(asked) != 2 || asked[0] != sigs[0] {
		t.Fatalf("need oldest fee within two reads, got %d reads", len(asked))
	}
	run(now + 29)
	if len(asked) != 0 {
		t.Fatal("cost throttle bypass")
	}
	run(now + 30)
	if len(asked) != 1 || asked[0] == sigs[3] {
		t.Fatalf("expected one remaining prior-round fee, got %d reads", len(asked))
	}
	if rows := e.executionReceipts(ctx, b, w); len(rows) != 4 || rows[0].Signature != sigs[3] {
		t.Fatal("history must still show newest first")
	}
	s.nextReveal = now + 80
	run(now + 60)
	if len(asked) != 0 {
		t.Fatal("cost reads near reveal")
	}
}

// Continuous new entries on the first wallets must not strand old fees
// on wallets later in the same installation.
func TestFeePriorityAcrossWallets(t *testing.T) {
	ctx := t.Context()
	var got []string
	rpc := testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var arg struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(req.Body).Decode(&arg); err != nil {
			return nil, err
		}
		if arg.Method != "getTransaction" {
			t.Errorf("unexpected RPC %s", arg.Method)
		}
		var sig string
		if err := json.Unmarshal(arg.Params[0], &sig); err != nil {
			return nil, err
		}
		got = append(got, sig)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":null}`))}, nil
	})
	e, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: "https://api.devnet.solana.com", HTTPClient: &http.Client{Transport: rpc}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	now := e.chainNowUnix()
	b := clusterBinding{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, Enabled: true}
	s := historySweep{binding: b, current: 4, nextReveal: now + 400}
	slots := map[string]uint64{}
	for i := range 4 {
		w := historyWallet{id: string(rune('a' + i)), pub: onchain.Base58(bytes.Repeat([]byte{byte(i + 1)}, 32))}
		s.wallets = append(s.wallets, w)
		for j, round := range []uint64{uint64(max(3-i, 1)), 3} {
			sig := onchain.Base58(bytes.Repeat([]byte{byte(2*i + j + 1)}, 64))
			slots[sig] = round
			e.recordEntry(ctx, w.id, b.Cluster, round, 0, 0, 0, uint64(64+j), false, false, "commit", nil, "wide", .012, 0, 0, "", sig, "confirmed")
		}
	}
	e.scheduleHistoricalRecovery(s, now)
	e.waitBackgroundSync()
	if len(got) != 4 {
		t.Fatalf("read count %d", len(got))
	}
	for i, want := range []uint64{1, 1, 2, 3} {
		if slots[got[i]] != want {
			t.Fatalf("fee read %d used round %d, want %d", i, slots[got[i]], want)
		}
	}
}

// A different wallet may have a pending signer review even if its snapshot
// was unavailable to the keeper. Its deadline must win over history reads.
func TestIdleWindowAfterCutoff(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	const slot = 12
	for _, tc := range []struct {
		rem  int64
		want bool
	}{{120, false}, {61, false}, {60, true}, {32, true}, {1, true}, {0, false}} {
		r := RoundTelemetry{RoundSlot: slot, RemainingSec: tc.rem, EndsAt: e.chainNowUnix() + tc.rem}
		if got := e.idleCostWindow(ctx, r); got != tc.want {
			t.Fatalf("remaining %ds: got %t", tc.rem, got)
		}
	}
	r := RoundTelemetry{RoundSlot: slot, RemainingSec: 49, EndsAt: e.chainNowUnix() + 49}
	if _, err := e.db.Exec("INSERT INTO mining_pending_commits(review_id,wallet_id,cluster,round_slot,shard_id,page,entry_row,nonce,selection,salt_hex,created_at) VALUES('review','second','devnet',12,0,0,0,1,1,'',1)"); err != nil {
		t.Fatal(err)
	}
	if e.idleCostWindow(ctx, r) {
		t.Fatal("pending signer review ignored")
	}
	if _, err := e.db.Exec("DELETE FROM mining_pending_commits"); err != nil {
		t.Fatal(err)
	}
	e.recordEntry(ctx, "other", "devnet", slot, 0, 0, 0, 1, false, false, "commit", nil, "wide", .012, 0, 0, "", "commit", "confirmed")
	if e.idleCostWindow(ctx, r) {
		t.Fatal("pending reveal ignored")
	}
	if _, err := e.db.Exec("UPDATE mining_entries SET revealed=1"); err != nil {
		t.Fatal(err)
	}
	if !e.idleCostWindow(ctx, r) {
		t.Fatal("confirmed reveal did not release idle work")
	}
	if _, err := e.db.Exec("DROP TABLE mining_pending_commits"); err != nil {
		t.Fatal(err)
	}
	if e.idleCostWindow(ctx, r) {
		t.Fatal("unknown state cannot be idle")
	}
}

func TestIdleFeeLookahead(t *testing.T) {
	ctx := t.Context()
	var methods []string
	mock := testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		var arg struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(req.Body).Decode(&arg); err != nil {
			return nil, err
		}
		methods = append(methods, arg.Method)
		if arg.Method == "getBlock" && string(arg.Params[0]) != "111" {
			t.Error("lookahead caused extra block read")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":null}`))}, nil
	})
	e, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: "https://api.devnet.solana.com", HTTPClient: &http.Client{Transport: mock}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	b := clusterBinding{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, Enabled: true}
	w := historyWallet{id: "miner", pub: onchain.Base58(bytes.Repeat([]byte{1}, 32))}
	now := e.chainNowUnix()
	e.claimSlots = map[string]uint64{}
	for i, slot := range []uint64{111, 112, 111, 113, 114} {
		sig := onchain.Base58(bytes.Repeat([]byte{byte(i + 1)}, 64))
		e.recordEntry(ctx, w.id, b.Cluster, uint64(i+1), 0, 0, 0, uint64(i), false, false, "claim_sat", nil, "", 0, 1, 0, "", sig, "confirmed")
		e.claimSlots[sig] = slot
	}
	s := historySweep{binding: b, current: 8, wallets: []historyWallet{w}, costWindowEnd: now + 50}
	run := func() { e.scheduleHistoricalRecovery(s, now); e.waitBackgroundSync() }
	s.add(walletSweepResult{activeCommits: 1, nextReveal: now + 50}, "other", "")
	run()
	if len(methods) != 0 {
		t.Fatal("reveal preempted")
	}
	s.nextReveal = 0
	run()
	if strings.Join(methods, ",") != "getBlock,getTransaction" {
		t.Fatalf("two calls with shared slot, got %v", methods)
	}
	if len(e.claimSlots) != 2 {
		t.Fatalf("consumed out-of-budget hints: %d", len(e.claimSlots))
	}
	methods = nil
	run()
	if len(methods) > 0 {
		t.Fatal("bypassed cooldown")
	}
}
