package wenmining

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

// The remote keeper pays its own fee. Bind a refund to a previously funded
// account, the authorized close instruction and the wallet's actual credit.
// Batches may close multiple accounts for the same recipient.
func proveRentReturn(raw json.RawMessage, b clusterBinding, pub, address string, deposit uint64, commit ExecutionReceipt, s pageSignature) bool {
	var tx pageTransaction
	if s.Slot <= commit.Slot || s.ConfirmationStatus != "finalized" || string(s.Err) != "null" || json.Unmarshal(raw, &tx) != nil || tx.Slot != s.Slot || string(tx.Meta.Err) != "null" || len(tx.Transaction.Signatures) != 1 || tx.Transaction.Signatures[0] != s.Signature {
		return false
	}
	msg, m := tx.Transaction.Message, tx.Meta
	keys := append(append(msg.AccountKeys, m.LoadedAddresses.Writable...), m.LoadedAddresses.Readonly...)
	owner := slices.Index(keys, pub)
	if owner <= 0 || len(keys) != len(m.PreBalances) || len(keys) != len(m.PostBalances) || m.PostBalances[owner] <= m.PreBalances[owner] {
		return false
	}
	runtime, _ := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	round, _ := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, commit.RoundSlot)
	closed := map[string]bool{}
	var sum uint64
	for _, ix := range msg.Instructions {
		if ix.ProgramIDIndex < 0 || ix.ProgramIDIndex >= len(keys) {
			return false
		}
		if keys[ix.ProgramIDIndex] == custody.SolanaComputeBudget {
			continue
		}
		if keys[ix.ProgramIDIndex] != b.ProgramID || len(ix.Data) > 100 {
			return false
		}
		data, err := onchain.DecodeBase58(ix.Data)
		if err != nil || len(data) < 14 || string(data[:5]) != "LV1X\x01" || binary.LittleEndian.Uint64(data[6:]) != commit.RoundSlot {
			return false
		}
		var ac []string
		for _, i := range ix.Accounts {
			if i < 0 || i >= len(keys) {
				return false
			}
			ac = append(ac, keys[i])
		}
		if len(ac) < 4 || ac[0] != runtime || ac[1] != round {
			return false
		}
		var account string
		switch data[5] {
		case onchain.WENMiningTagCloseNonce:
			if len(data) != 54 || onchain.Base58(data[14:46]) != ac[len(ac)-1] {
				return false
			}
			account, _ = onchain.WENMiningNoncePDA(b.ProgramID, round, ac[len(ac)-1], binary.LittleEndian.Uint64(data[46:]))
		case onchain.WENMiningTagClosePage:
			if len(data) != 18 {
				return false
			}
			account, _ = onchain.WENMiningPagePDA(b.ProgramID, round, binary.LittleEndian.Uint32(data[14:]))
		case onchain.WENMiningTagCloseShardPage:
			if len(data) != 19 {
				return false
			}
			account, _ = onchain.WENMiningShardPagePDA(b.ProgramID, round, data[14], binary.LittleEndian.Uint32(data[15:]))
		case onchain.WENMiningTagCloseShard:
			if len(data) != 15 {
				return false
			}
			account, _ = onchain.WENMiningShardPDA(b.ProgramID, round, data[14])
		default:
			return false
		}
		if ac[len(ac)-1] != pub {
			continue
		}
		if account == "" || account != ac[len(ac)-2] || closed[account] {
			return false
		}
		i := ix.Accounts[len(ac)-2]
		value := m.PreBalances[i]
		if m.PostBalances[i] != 0 || value == 0 || value > ^uint64(0)-sum || account == address && value != deposit {
			return false
		}
		closed[account] = true
		sum += value
	}
	return closed[address] && sum == m.PostBalances[owner]-m.PreBalances[owner]
}

// At most two reads in the idle history budget. Use the mining account,
// never the wallet address. Do not fetch again once proof is durable.
func (e *Engine) recoverRentReceipt(ctx context.Context, b clusterBinding, w historyWallet, now int64, rpc historyRPC) int {
	// Don't consume the retry window before settlement. A missing index row
	// may be a delayed index or an old commit. In that case wait through the
	// possible entry and racing windows, but never require a public index.
	const grace = 180 // seconds after close, including the QA settlement delay
	var payload, addr, amount string
	var closedAt int64
	err := e.db.QueryRowContext(ctx, `SELECT x.payload_json,a.key,a.value,
 COALESCE(NULLIF(s.start_sec,0)+?,(SELECT min(created_at)+? FROM mining_entries
 WHERE cluster=x.cluster AND wallet_id=x.wallet_id AND kind='commit'
 AND round_slot=json_extract(x.payload_json,'$.roundSlot') AND tx_signature=x.signature),0) AS closed_at
 FROM mining_execution_receipts x JOIN json_each(x.payload_json,'$.rentAccounts') a
 LEFT JOIN mining_settled_rounds s ON s.cluster=x.cluster AND s.program_id=x.program_id AND s.ledger_id=x.ledger_id
 AND s.round_slot=json_extract(x.payload_json,'$.roundSlot') AND s.stage=3
 WHERE closed_at<=? AND x.cluster=? AND x.program_id=? AND x.ledger_id=? AND x.wallet_id=? AND x.wallet_pubkey=?
 AND x.payload_json IS NOT NULL AND x.retry_after<=?
 AND json_extract(x.payload_json,'$.kind')='commit' AND json_extract(x.payload_json,'$.status')='confirmed'
 AND CAST(json_extract(x.payload_json,'$.rentDepositedLamports') AS INTEGER)>CAST(json_extract(x.payload_json,'$.rentRefundedLamports') AS INTEGER)
 AND NOT EXISTS
 (SELECT 1 FROM mining_execution_receipts y, json_each(y.payload_json,'$.refundProofs') p
 WHERE y.cluster=x.cluster AND y.program_id=x.program_id AND y.ledger_id=x.ledger_id
 AND y.wallet_id=x.wallet_id AND y.wallet_pubkey=x.wallet_pubkey AND p.key=a.key)
 ORDER BY x.retry_after, json_extract(x.payload_json,'$.slot') DESC,a.key<=x.last_account,a.key LIMIT 1`,
		onchain.WENMiningRoundIntervalSec, 2*onchain.WENMiningRoundIntervalSec, now-grace, b.Cluster, b.ProgramID, b.LedgerID, w.id, w.pub, now).Scan(&payload, &addr, &amount, &closedAt)
	var r ExecutionReceipt
	deposit, parseErr := strconv.ParseUint(amount, 10, 64)
	if err != nil || parseErr != nil || deposit == 0 || addr == w.pub || json.Unmarshal([]byte(payload), &r) != nil || r.Kind != "commit" || r.Status != "confirmed" || r.WalletID != w.id || r.Cluster != b.Cluster || r.Slot == 0 || r.Deposit < r.Refund || r.Deposit-r.Refund < deposit {
		return 0
	}
	key := []any{b.Cluster, b.ProgramID, b.LedgerID, w.id, w.pub, r.Signature, payload}
	const match = ` WHERE cluster=? AND program_id=? AND ledger_id=? AND wallet_id=? AND wallet_pubkey=? AND signature=? AND payload_json=?`
	retry := int64(1800)
	if closedAt > 0 && now-closedAt < 600 {
		retry = 90
	}
	res, err := e.db.ExecContext(ctx, `UPDATE mining_execution_receipts SET last_account=?,retry_after=?`+match+" AND retry_after<=?", append(append([]any{addr, now + retry}, key...), now)...)
	if err != nil {
		return 0
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0
	}
	raw, err := rpc(ctx, b.Cluster, "getSignaturesForAddress", []any{addr, map[string]any{"limit": 8, "commitment": "finalized"}})
	var history []pageSignature
	if err != nil || json.Unmarshal(raw, &history) != nil || len(history) > 8 {
		return 1
	}
	for _, s := range history {
		if s.Signature == "" || s.ConfirmationStatus != "finalized" || string(s.Err) != "null" || s.Slot <= r.Slot {
			continue
		}
		raw, err = rpc(ctx, b.Cluster, "getTransaction", []any{s.Signature, map[string]any{"encoding": "json", "maxSupportedTransactionVersion": 0, "commitment": "finalized"}})
		if err != nil || !proveRentReturn(raw, b, w.pub, addr, deposit, r, s) {
			return 2
		}
		if r.RefundProofs == nil {
			r.RefundProofs = map[string]string{}
		}
		r.RefundProofs[addr] = s.Signature
		r.Refund += deposit
		updated, err := json.Marshal(r)
		if err != nil {
			return 2
		}
		saved, err := e.db.ExecContext(ctx, `UPDATE mining_execution_receipts SET payload_json=?,retry_after=?`+match, append([]any{string(updated), now}, key...)...)
		if err == nil {
			if n, _ := saved.RowsAffected(); n == 1 {
				e.publish(MiningEvent{Event: "receipt.updated", Cluster: b.Cluster, RoundSlot: r.RoundSlot})
			}
		}
		return 2
	}
	return 1
}
