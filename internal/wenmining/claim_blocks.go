package wenmining

import (
	"context"
	"encoding/json"

	"github.com/fased-ai/fased-app/internal/onchain"
)

type feeCandidate struct {
	wallet  historyWallet
	receipt ExecutionReceipt
}

// Only the first two candidates per wallet can trigger RPC. Later claims
// can consume proofs already present in the same block.
// A slot from signer reconciliation is a hint. A missing, oversized or
// unsupported block falls back to individual reads on the next sweep.
func (e *Engine) recoverFeeCandidates(ctx context.Context, b clusterBinding, fees []feeCandidate, now int64, rpc historyRPC, lookahead ...feeCandidate) int {
	groups := make(map[uint64][]feeCandidate)
	hints := make(map[string]uint64)
	e.cacheMu.RLock()
	for _, f := range fees {
		r := f.receipt
		if r.Kind != "claim_sat" || r.Status != "confirmed" || b.Cluster != "devnet" {
			continue
		}
		slot := e.claimSlots[r.Signature]
		if slot != 0 {
			groups[slot] = append(groups[slot], f)
			hints[r.Signature] = slot
		}
	}
	for _, f := range lookahead {
		r := f.receipt
		slot := e.claimSlots[r.Signature]
		if slot != 0 && groups[slot] != nil && r.Kind == "claim_sat" && r.Status == "confirmed" {
			groups[slot] = append(groups[slot], f)
		}
	}
	e.cacheMu.RUnlock()
	left := 4
	for _, f := range fees {
		if left == 0 || ctx.Err() != nil || e.IsMiningStopping() {
			break
		}
		slot := hints[f.receipt.Signature]
		group := groups[slot]
		if slot != 0 && group == nil {
			continue
		}
		if slot != 0 {
			delete(groups, slot)
			e.cacheMu.Lock()
			for _, item := range group {
				delete(e.claimSlots, item.receipt.Signature)
			}
			e.cacheMu.Unlock()
		}
		if len(group) < 2 {
			left -= e.saveExecutionReceipts(ctx, b, f.wallet, now, []ExecutionReceipt{f.receipt}, rpc)
			continue
		}
		left--
		raw, err := rpc(ctx, b.Cluster, "getBlock", finalizedBlockParams(slot))
		if err != nil {
			continue
		}
		e.saveBlockClaims(ctx, b, group, slot, raw, now)
	}
	return left
}

func (e *Engine) saveBlockClaims(ctx context.Context, b clusterBinding, group []feeCandidate, slot uint64, raw json.RawMessage, now int64) {
	var block finalizedBlock
	if slot == 0 || len(raw) > 4<<20 || json.Unmarshal(raw, &block) != nil {
		return
	}
	wanted := make(map[string]feeCandidate, len(group))
	for _, f := range group {
		r := f.receipt
		if r.Kind != "claim_sat" || r.Status != "confirmed" || r.WalletID != f.wallet.id || r.Cluster != b.Cluster {
			continue
		}
		sig, err := onchain.DecodeBase58(r.Signature)
		if err == nil && len(sig) == 64 {
			wanted[r.Signature] = f
		}
	}
	matches := make(map[string]json.RawMessage)
	for _, row := range block.Transactions {
		var tx struct{ Signatures []string }
		if json.Unmarshal(row.Transaction, &tx) != nil || len(tx.Signatures) != 1 {
			continue
		}
		sig := tx.Signatures[0]
		if _, ok := wanted[sig]; !ok {
			continue
		}
		if _, dup := matches[sig]; dup {
			matches[sig] = nil
			continue
		}
		matches[sig], _ = json.Marshal(map[string]any{"slot": slot, "transaction": row.Transaction, "meta": row.Meta})
	}
	for sig, raw := range matches {
		if ctx.Err() != nil || e.IsMiningStopping() {
			return
		}
		f := wanted[sig]
		proof, ok := proveExecution(raw, b, f.wallet.pub, f.receipt)
		if !ok {
			continue
		}
		data, err := json.Marshal(proof)
		if err != nil {
			continue
		}
		saved, err := e.db.ExecContext(ctx, `INSERT INTO mining_execution_receipts(cluster,program_id,ledger_id,wallet_id,wallet_pubkey,signature,payload_json,retry_after)
 VALUES(?,?,?,?,?,?,?,0) ON CONFLICT DO UPDATE SET payload_json=excluded.payload_json,retry_after=0 WHERE payload_json IS NULL AND retry_after<=?`, b.Cluster, b.ProgramID, b.LedgerID, f.wallet.id, f.wallet.pub, sig, string(data), now)
		if err == nil {
			if n, _ := saved.RowsAffected(); n == 1 {
				e.publish(MiningEvent{Event: "receipt.updated", Cluster: b.Cluster, RoundSlot: proof.RoundSlot})
			}
		}
	}
}

type finalizedBlock struct {
	Transactions []struct {
		Transaction json.RawMessage
		Meta        json.RawMessage
	}
}

func finalizedBlockParams(slot uint64) []any {
	return []any{slot, map[string]any{"encoding": "json", "commitment": "finalized", "transactionDetails": "full", "maxSupportedTransactionVersion": 0, "rewards": false}}
}
