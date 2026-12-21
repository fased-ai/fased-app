package wenmining

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestExecutionReceiptsTwoWallets(t *testing.T) {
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
	b := e.resolveClusterBinding(ctx, "devnet")
	const slot = 2504
	round, _ := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, slot)
	runtime, _ := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	page, _ := onchain.WENMiningPagePDA(b.ProgramID, round, 0)
	wallets := []historyWallet{{id: "one", pub: onchain.Base58(bytes.Repeat([]byte{1}, 32))}, {id: "two", pub: onchain.Base58(bytes.Repeat([]byte{2}, 32))}}
	txs := map[string]json.RawMessage{}
	sig := func(n int) string { return onchain.Base58(bytes.Repeat([]byte{byte(n + 3)}, 64)) }
	for i, w := range wallets {
		nonce, _ := onchain.WENMiningNoncePDA(b.ProgramID, round, w.pub, 1)
		keys := []string{w.pub, b.ProgramID, runtime, round, page, nonce}
		add := func(signature string, ix []any, pre, post []uint64, failure any, fee int) {
			raw, err := json.Marshal(map[string]any{"slot": 123, "transaction": map[string]any{"signatures": []string{signature}, "message": map[string]any{"accountKeys": keys, "instructions": ix}}, "meta": map[string]any{"err": failure, "fee": fee, "preBalances": pre, "postBalances": post}})
			if err != nil {
				t.Fatal(err)
			}
			txs[signature] = raw
		}
		var ixs []any
		for j, amt := range []uint64{10002000, 10002000, 10002000, 19284000, 10710000} {
			data := make([]byte, 62)
			copy(data, "LV1X\x01")
			data[5] = onchain.WENMiningTagCommit
			binary.LittleEndian.PutUint64(data[6:], slot)
			binary.LittleEndian.PutUint64(data[14:], amt)
			binary.LittleEndian.PutUint64(data[22:], 64+uint64(j))
			ixs = append(ixs, map[string]any{"programIdIndex": 1, "accounts": []int{2, 3, 4, 5, 0, 0, 1}, "data": onchain.Base58(data)})
			sel := uint8(j)
			e.recordEntry(ctx, w.id, b.Cluster, slot, 0, 0, sel, 64+uint64(j), true, false, "commit", &sel, "trend_up", float64(amt)/1e9, 0, 0, "", sig(i), "confirmed")
		}
		add(sig(i), ixs, []uint64{100000000, 1, 1, 1, 1, 0}, []uint64{38967500, 1, 1, 1, 1, 1000000}, nil, 32500)
		closeData := make([]byte, 54)
		copy(closeData, "LV1X\x01")
		closeData[5] = onchain.WENMiningTagCloseNonce
		binary.LittleEndian.PutUint64(closeData[6:], slot)
		owner, _ := onchain.DecodeBase58(w.pub)
		copy(closeData[14:], owner)
		binary.LittleEndian.PutUint64(closeData[46:], 1)
		closeIx := map[string]any{"programIdIndex": 1, "accounts": []int{2, 3, 5, 0}, "data": onchain.Base58(closeData)}
		add(sig(i+2), []any{closeIx}, []uint64{38967500, 1, 1, 1, 1, 1000000}, []uint64{39962500, 1, 1, 1, 1, 0}, nil, 5000)
		e.recordEntry(ctx, w.id, b.Cluster, slot, 0, 0, 0, 64, false, false, "close_nonce", nil, "", 0, 0, 0, "", sig(i+2), "confirmed")
		if i == 0 {
			add(sig(4), ixs, []uint64{100000000, 1, 1, 1, 1, 0}, []uint64{99967500, 1, 1, 1, 1, 0}, "InstructionError", 32500)
			for j := range 5 {
				e.recordEntry(ctx, w.id, b.Cluster, slot, 0, 0, uint8(j), 128+uint64(j), false, false, "commit", nil, "wide", .012, 0, 0, "", sig(4), "failed")
			}
		}
	}
	rpc := func(_ context.Context, c, method string, args any) (json.RawMessage, error) {
		p := args.([]any)
		if c != b.Cluster || method != "getTransaction" || p[1].(map[string]any)["commitment"] != "finalized" {
			t.Fatal("unexpected RPC")
		}
		return txs[p[0].(string)], nil
	}
	for i, w := range wallets {
		if n := e.recoverExecutionReceipts(ctx, b, w, 100, 2, rpc); n != 2 {
			t.Fatalf("budget %d", n)
		}
		if n := e.recoverExecutionReceipts(ctx, b, w, 101, 2, rpc); n != 1-i {
			t.Fatalf("remaining %d", n)
		}
	}
	e.Close()
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i, w := range wallets {
		if n := e.recoverExecutionReceipts(ctx, b, w, 2000, 4, rpc); n != 0 {
			t.Fatalf("replayed %d RPCs after restart", n)
		}
		if e.recoverRentReceipt(ctx, b, w, 2001, rpc) != 0 {
			t.Fatal("already refunded locally")
		}
		var fee, deposited, refunded, stake uint64
		rows := e.executionReceipts(ctx, b, w)
		for _, r := range rows {
			if r.WalletID != w.id || r.Slot != 123 {
				t.Fatalf("missing or mixed proof: %+v", r)
			}
			fee += r.Fee
			deposited += r.Deposit
			refunded += r.Refund
			stake += r.Committed
		}
		if len(rows) != 3-i || stake != 60000000 || deposited != 1000000 || refunded != 1000000 || fee != []uint64{70000, 37500}[i] {
			t.Fatalf("wallet %s: %+v", w.id, rows)
		}
	}
	r := ExecutionReceipt{WalletID: "one", RoundSlot: slot, Kind: "commit", Status: "confirmed", Signature: sig(0), Cluster: b.Cluster}
	for name, change := range map[string]func(*ExecutionReceipt){"wrong round": func(v *ExecutionReceipt) { v.RoundSlot++ }, "wrong signature": func(v *ExecutionReceipt) { v.Signature = sig(2) }, "wrong status": func(v *ExecutionReceipt) { v.Status = "failed" }, "wrong operation": func(v *ExecutionReceipt) { v.Kind = "reveal" }} {
		other := r
		change(&other)
		if _, ok := proveExecution(txs[sig(0)], b, wallets[0].pub, other); ok {
			t.Error(name)
		}
	}
	if _, ok := proveExecution(txs[sig(0)], b, wallets[1].pub, r); ok {
		t.Fatal("accepted someone else's fee")
	}
}

func TestFinalizedTokenAccounting(t *testing.T) {
	b := clusterBinding{Cluster: "devnet", ProgramID: onchain.WENMiningDevnetQAProgramID, LedgerID: onchain.WENMiningDevnetQALedgerID, Mint: onchain.WENMiningDevnetQAMint, BTCMint: onchain.WENMiningDevnetQABTCMint, Enabled: true}
	pub := onchain.Base58(bytes.Repeat([]byte{44}, 32))
	runtime, _ := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	position, _ := onchain.WENMiningStakePositionPDA(b.ProgramID, b.LedgerID, pub)
	staking, _ := onchain.WENMiningStakingStatePDA(b.ProgramID, b.LedgerID)
	for _, tc := range []struct {
		kind                      string
		tag                       byte
		mint, pre, post, sat, btc string
	}{
		{"stake", onchain.WENMiningTagStake, b.Mint, "9007199254740993", "9007198954740993", "-300000000", "0"},
		{"unstake", onchain.WENMiningTagUnstake, b.Mint, "9007198954740993", "9007198954740994", "1", "0"},
		{"claim_staking", onchain.WENMiningTagClaimStakingReward, b.BTCMint, "19", "142", "0", "123"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			ata, _ := onchain.WENMiningAssociatedTokenAddress(pub, tc.mint)
			token := func(amount string) []any {
				return []any{map[string]any{"accountIndex": 5, "owner": pub, "mint": tc.mint, "uiTokenAmount": map[string]string{"amount": amount}}}
			}
			data := append([]byte("LV1X\x01"), tc.tag)
			if tc.kind != "claim_staking" {
				v := uint64(300000000)
				if tc.kind == "unstake" {
					v = 1
				}
				data = binary.LittleEndian.AppendUint64(data, v)
			}
			ix := map[string]any{"programIdIndex": 1, "accounts": []int{2, 3, 4, 5, 0}, "data": onchain.Base58(data)}
			tx := map[string]any{"signatures": []string{"test"}, "message": map[string]any{"accountKeys": []string{pub, b.ProgramID, runtime, staking, position, ata}, "instructions": []any{ix}}}
			meta := map[string]any{"fee": 5001, "err": nil, "preBalances": []uint64{20000, 1, 1, 1, 1, 1}, "postBalances": []uint64{14999, 1, 1, 1, 1, 1}, "preTokenBalances": token(tc.pre), "postTokenBalances": token(tc.post)}
			prove := func() (ExecutionReceipt, bool) {
				raw, _ := json.Marshal(map[string]any{"slot": 352, "transaction": tx, "meta": meta})
				return proveExecution(raw, b, pub, ExecutionReceipt{Cluster: b.Cluster, Kind: tc.kind, Signature: "test", Status: "confirmed"})
			}
			if r, ok := prove(); !ok || r.SatDelta != tc.sat || r.BtcDelta != tc.btc || r.Fee != 5001 {
				t.Fatalf("invalid token credit: %+v", r)
			}
			meta["postTokenBalances"] = token("18446744073709551616")
			if _, ok := prove(); ok {
				t.Fatal("overflow accepted")
			}
			delete(meta, "postTokenBalances")
			if _, ok := prove(); ok {
				t.Fatal("missing token history treated as a withdrawal")
			}
		})
	}
}

func TestExternalRentReturn(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	b := e.resolveClusterBinding(ctx, "devnet")
	const slot = 2504
	round, _ := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, slot)
	runtime, _ := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	keys := []string{"keeper", b.ProgramID, runtime, round}
	var ixs []map[string]any
	for i := range 2 {
		owner := bytes.Repeat([]byte{byte(1 + i)}, 32)
		pub := onchain.Base58(owner)
		nonce, _ := onchain.WENMiningNoncePDA(b.ProgramID, round, pub, 1)
		keys = append(keys, nonce, pub)
		data := make([]byte, 54)
		copy(data, "LV1X\x01")
		data[5] = onchain.WENMiningTagCloseNonce
		binary.LittleEndian.PutUint64(data[6:], slot)
		copy(data[14:], owner)
		binary.LittleEndian.PutUint64(data[46:], 1)
		ixs = append(ixs, map[string]any{"programIdIndex": 1, "accounts": []int{2, 3, 4 + 2*i, 5 + 2*i}, "data": onchain.Base58(data)})
	}
	w := historyWallet{id: "one", pub: keys[5]}
	sig := pageSignature{Slot: 124, Signature: "external", Err: json.RawMessage("null"), ConfirmationStatus: "finalized"}
	proof := func(credit int) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"slot": 124, "transaction": map[string]any{"signatures": []string{"external"}, "message": map[string]any{"accountKeys": keys, "instructions": ixs}}, "meta": map[string]any{"err": nil, "fee": 5000, "preBalances": []int{50000, 1, 1, 1, 741600, 0, 741600, 1}, "postBalances": []int{45000, 1, 1, 1, 0, credit, 0, 741601}}})
		return raw
	}
	r := ExecutionReceipt{Cluster: b.Cluster, WalletID: w.id, Kind: "commit", Status: "confirmed", Slot: 123, RoundSlot: slot, Signature: "commit", Deposit: 741600, RentAccounts: map[string]string{keys[4]: "741600"}}
	if proveRentReturn(proof(741599), b, w.pub, keys[4], 741600, r, sig) || proveRentReturn(proof(741600), b, w.pub, keys[6], 741600, r, sig) {
		t.Fatal("accepted another wallet or incorrect credit")
	}
	payload, _ := json.Marshal(r)
	_, err = e.db.ExecContext(ctx, "INSERT INTO mining_execution_receipts(cluster,program_id,ledger_id,wallet_id,wallet_pubkey,signature,payload_json) VALUES(?,?,?,?,?,?,?)", b.Cluster, b.ProgramID, b.LedgerID, w.id, w.pub, r.Signature, string(payload))
	if err != nil {
		t.Fatal(err)
	}
	rpc := func(_ context.Context, cluster, method string, args any) (json.RawMessage, error) {
		key := args.([]any)[0]
		if method == "getSignaturesForAddress" && key == keys[4] {
			return json.Marshal([]pageSignature{sig})
		}
		if method == "getTransaction" && key == sig.Signature {
			return proof(741600), nil
		}
		t.Fatal("unexpected RPC")
		return nil, nil
	}
	// A pre-settlement read used to hold this entire receipt for 30 minutes.
	e.recordEntry(ctx, w.id, b.Cluster, slot, 0, 0, 0, 1, false, false, "commit", nil, "", 0, 0, 0, "", r.Signature, "confirmed")
	if _, err := e.db.Exec("UPDATE mining_entries SET created_at=400 WHERE tx_signature=?", r.Signature); err != nil {
		t.Fatal(err)
	}
	if n := e.recoverRentReceipt(ctx, b, w, 1650, rpc); n != 0 {
		t.Fatalf("premature rent reads before indexing: %d", n)
	}
	if _, err := e.db.Exec(`INSERT INTO mining_settled_rounds(cluster,program_id,ledger_id,round_slot,stage,start_sec,settled_at,payload_json,updated_at) VALUES(?,?,?,?,3,1000,1600,'{}',1600)`, b.Cluster, b.ProgramID, b.LedgerID, slot); err != nil {
		t.Fatal(err)
	}
	if n := e.recoverRentReceipt(ctx, b, w, 1650, rpc); n != 0 {
		t.Fatalf("premature rent reads: %d", n)
	}
	missed := func(context.Context, string, string, any) (json.RawMessage, error) { return json.RawMessage("[]"), nil }
	if n := e.recoverRentReceipt(ctx, b, w, 1800, missed); n != 1 {
		t.Fatalf("first eligible read: %d", n)
	}
	if n := e.recoverRentReceipt(ctx, b, w, 1810, rpc); n != 0 {
		t.Fatal("retried too soon")
	}
	// A locally closed nonce with unpaid vesting must not burn the
	// long page retry window. An external close becomes visible right after
	// the final payout, even if the round closed over half an hour ago.
	if _, err := e.db.Exec("UPDATE mining_entries SET nonce_closed=1,sat_claimed=0 WHERE kind='commit'"); err != nil {
		t.Fatal(err)
	}
	e.recordEntry(ctx, w.id, b.Cluster, slot, 0, 0, 0, 1, false, false, "close_nonce", nil, "", 0, 0, 0, "", "ownclose", "confirmed")
	if n := e.recoverRentReceipt(ctx, b, w, 4000, missed); n != 0 {
		t.Fatalf("read locked deposit: %d", n)
	}
	if _, err := e.db.Exec("UPDATE mining_entries SET sat_claimed=1 WHERE kind='commit'"); err != nil {
		t.Fatal(err)
	}
	e.recordEntry(ctx, w.id, b.Cluster, slot, 0, 0, 0, 0, false, false, "claim_sat", nil, "", 0, 1, 0, "", "vested", "confirmed")
	if _, err := e.db.Exec("UPDATE mining_entries SET created_at=4001 WHERE kind='claim_sat'"); err != nil {
		t.Fatal(err)
	}
	if n := e.recoverRentReceipt(ctx, b, w, 4010, missed); n != 1 {
		t.Fatalf("missing payout read: %d", n)
	}
	if n := e.recoverRentReceipt(ctx, b, w, 4020, rpc); n != 0 {
		t.Fatalf("early retry: %d", n)
	}
	if e.recoverRentReceipt(ctx, b, w, 4110, rpc) != 2 || e.recoverRentReceipt(ctx, b, w, 6000, rpc) != 0 {
		t.Fatal("refund reads repeated")
	}
	var stored string
	if err = e.db.QueryRow("SELECT payload_json FROM mining_execution_receipts").Scan(&stored); err != nil || json.Unmarshal([]byte(stored), &r) != nil || r.Refund != 741600 || r.RefundProofs[keys[4]] != sig.Signature || r.Fee != 0 {
		t.Fatal("missing refund or charged keeper fee")
	}
}

func TestFinalizedClaimBlock(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	b := e.resolveClusterBinding(ctx, "devnet")
	runtime, _ := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	round, _ := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, 5)
	var txs []any
	var fees []feeCandidate
	e.claimSlots = map[string]uint64{}
	for n := range 6 {
		pub := onchain.Base58(bytes.Repeat([]byte{byte(n + 1)}, 32))
		ata, _ := onchain.WENMiningAssociatedTokenAddress(pub, b.Mint)
		sig := onchain.Base58(bytes.Repeat([]byte{byte(n + 1)}, 64))
		token := func(amount string) []any {
			return []any{map[string]any{"accountIndex": 4, "owner": pub, "mint": b.Mint, "uiTokenAmount": map[string]string{"amount": amount}}}
		}
		data := binary.LittleEndian.AppendUint64(append([]byte("LV1X\x01"), onchain.WENMiningTagClaimSatBatch), 5)
		ix := map[string]any{"programIdIndex": 1, "accounts": []int{2, 3, 4, 0}, "data": onchain.Base58(data)}
		tx := map[string]any{"signatures": []string{sig}, "message": map[string]any{"accountKeys": []string{pub, b.ProgramID, runtime, round, ata}, "instructions": []any{ix}}}
		meta := map[string]any{"fee": 5000, "err": nil, "preBalances": []int{15000, 1, 1, 1, 1}, "postBalances": []int{10000, 1, 1, 1, 1}, "preTokenBalances": token("12"), "postTokenBalances": token("23")}
		w := historyWallet{id: pub, pub: pub}
		fees = append(fees, feeCandidate{w, ExecutionReceipt{Cluster: b.Cluster, WalletID: pub, RoundSlot: 5, Signature: sig, Kind: "claim_sat", Status: "confirmed"}})
		e.claimSlots[sig] = 111
		if n == 5 {
			continue
		} // absent signature
		if n == 4 {
			meta["postTokenBalances"] = token("10")
		} // wrong transfer direction
		txs = append(txs, map[string]any{"transaction": tx, "meta": meta})
	}
	txs = append(txs, txs[3]) // ambiguous evidence
	calls := 0
	mock := func(_ context.Context, c, method string, p any) (json.RawMessage, error) {
		calls++
		params := p.([]any)
		if c != "devnet" || params[1].(map[string]any)["commitment"] != "finalized" {
			t.Fatal("unbound reads")
		}
		if calls == 1 {
			if method != "getBlock" || params[0] != uint64(111) {
				t.Fatal(method)
			}
			return json.Marshal(map[string]any{"transactions": txs})
		}
		if method != "getTransaction" {
			t.Fatal("fallback", method)
		}
		return json.RawMessage("null"), nil
	}
	if e.recoverFeeCandidates(ctx, b, fees, 200, mock) != 3 || calls != 1 {
		t.Fatal("not coalesced")
	}
	var count, total int
	if err := e.db.QueryRow("SELECT count(*),sum(json_extract(payload_json,'$.feeLamports')) FROM mining_execution_receipts WHERE payload_json IS NOT NULL").Scan(&count, &total); err != nil || count != 3 || total != 15000 {
		t.Fatal(err, count, total)
	}
	if e.recoverFeeCandidates(ctx, b, fees[3:], 240, mock) != 1 || calls != 4 {
		t.Fatal("retry failed")
	}
}

func TestIdleRentBlock(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	b := e.resolveClusterBinding(ctx, "devnet")
	round, _ := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, 5)
	runtime, _ := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	var ws []historyWallet
	var txs []any
	var sigs []string
	for i := range 4 {
		pub := onchain.Base58(bytes.Repeat([]byte{byte(i + 1)}, 32))
		w := historyWallet{id: pub, pub: pub}
		ws = append(ws, w)
		key, _ := onchain.WENMiningShardPagePDA(b.ProgramID, round, 0, uint32(i))
		sig := onchain.Base58(bytes.Repeat([]byte{byte(i + 11)}, 64))
		sigs = append(sigs, sig)
		data := binary.LittleEndian.AppendUint64(append([]byte("LV1X\x01"), onchain.WENMiningTagCloseShardPage), 5)
		data = binary.LittleEndian.AppendUint32(append(data, 0), uint32(i))
		ix := map[string]any{"programIdIndex": 1, "accounts": []int{2, 3, 4, 5}, "data": onchain.Base58(data)}
		tx := map[string]any{"signatures": []string{sig}, "message": map[string]any{"accountKeys": []string{"keeper", b.ProgramID, runtime, round, key, pub}, "instructions": []any{ix}}}
		credit := 741600
		if i == 2 {
			credit--
		}
		meta := map[string]any{"err": nil, "preBalances": []int{5000, 1, 1, 1, 741600, 0}, "postBalances": []int{0, 1, 1, 1, 0, credit}}
		txs = append(txs, map[string]any{"transaction": tx, "meta": meta})
		r := ExecutionReceipt{Cluster: b.Cluster, WalletID: w.id, RoundSlot: 5, Slot: 40, Signature: "deposit" + pub, Kind: "commit", Status: "confirmed", Deposit: 741600, RentAccounts: map[string]string{key: "741600"}}
		raw, _ := json.Marshal(r)
		if _, err := e.db.Exec("INSERT INTO mining_execution_receipts(cluster,program_id,ledger_id,wallet_id,wallet_pubkey,signature,payload_json) VALUES(?,?,?,?,?,?,?)", b.Cluster, b.ProgramID, b.LedgerID, w.id, w.pub, r.Signature, string(raw)); err != nil {
			t.Fatal(err)
		}
		e.recordEntry(ctx, w.id, b.Cluster, 5, 0, 0, 0, 0, false, false, "claim_sat", nil, "", 0, 1, 0, "", "paid"+pub, "confirmed")
	}
	if _, err := e.db.Exec("UPDATE mining_entries SET created_at=4001"); err != nil {
		t.Fatal(err)
	}
	txs = append(txs, txs[3])
	calls := 0
	rpc := func(_ context.Context, cluster, method string, params any) (json.RawMessage, error) {
		calls++
		if cluster != b.Cluster || params.([]any)[1].(map[string]any)["commitment"] != "finalized" {
			t.Fatal("wrong binding")
		}
		if method == "getSignaturesForAddress" {
			return json.Marshal([]pageSignature{{Slot: 82, Signature: sigs[0], Err: json.RawMessage("null"), ConfirmationStatus: "finalized"}})
		}
		if method != "getBlock" || params.([]any)[0] != uint64(82) {
			t.Fatal(method)
		}
		return json.Marshal(map[string]any{"transactions": txs})
	}
	if e.recoverRentReceipt(ctx, b, ws[0], 4010, rpc, ws[1:]...) != 2 || calls != 2 {
		t.Fatal("read budget")
	}
	for i, w := range ws {
		var raw string
		var r ExecutionReceipt
		if err := e.db.QueryRow("SELECT payload_json FROM mining_execution_receipts WHERE wallet_id=?", w.id).Scan(&raw); err != nil || json.Unmarshal([]byte(raw), &r) != nil {
			t.Fatal(err)
		}
		if (i < 2 && (r.Refund != 741600 || len(r.RefundProofs) != 1)) || (i >= 2 && r.Refund != 0) {
			t.Fatalf("wallet %d refund %d", i, r.Refund)
		}
	}
}
