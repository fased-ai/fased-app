package wenmining

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

type nonceGroup struct{ slot, idx uint64 }

// Leave the initial post-race settlement window to the protocol keeper.
const externalCleanupGraceSec = 180

// The entry window ends one interval after the latest race closed. This
// grace only affects automatic Devnet cleanup, never a manual claim or close.
func protocolCleanupWindow(cluster string, round RoundTelemetry, slot uint64) bool {
	return inProtocolGrace(cluster, round, slot, externalCleanupGraceSec)
}

// At 5,000 entries the sponsor finished paying principal around +200s
// and finalized around +220s. Allow the next keeper sweep to observe it.
// This only delays automatic SOL recovery for the latest closed Devnet round.
func protocolPayoutWindow(cluster string, round RoundTelemetry, slot uint64) bool {
	return inProtocolGrace(cluster, round, slot, 240)
}

func inProtocolGrace(cluster string, round RoundTelemetry, slot uint64, seconds int64) bool {
	return cluster == "devnet" && slot != 0 && slot == latestClosedRound(round.RoundSlot) &&
		round.RemainingSec > onchain.WENMiningRoundIntervalSec-seconds && round.RemainingSec <= onchain.WENMiningRoundIntervalSec
}

// A keeper outside this process can close the whole nonce group. A missing
// page or cached history alone is never sufficient evidence of rent recovery.
// A late BTC fallback can finish after the local page disappears. A finalized
// missing nonce proves closure only. Preserve every independent claim flag.
func (e *Engine) reconcileSettledNonces(ctx context.Context, b clusterBinding, walletID, pub string, current uint64, now int64) (closed map[nonceGroup]bool) {
	if current < 3 || walletID == "" || pub == "" || !b.Enabled || e.fixture {
		return
	}
	rows, err := e.db.QueryContext(ctx, `SELECT m.round_slot, m.nonce/64, MIN(m.tx_signature)
 FROM mining_entries m JOIN mining_settled_rounds s ON s.cluster=m.cluster AND s.round_slot=m.round_slot
 WHERE m.cluster=? AND m.wallet_id=? AND s.program_id=? AND s.ledger_id=? AND s.stage>=3
 AND m.round_slot<? AND m.kind='commit' AND m.nonce>0 AND m.nonce_closed=0 AND m.status!='failed'
 GROUP BY m.round_slot,m.nonce/64
 HAVING MIN(m.status='confirmed' AND m.tx_signature!='' AND m.revealed=1 AND m.sol_claimed=1 AND m.sat_claimed=1)=1 AND COUNT(DISTINCT m.tx_signature)=1
 ORDER BY m.round_slot DESC LIMIT 99`, b.Cluster, walletID, b.ProgramID, b.LedgerID, current-1)
	if err != nil {
		return
	}
	defer rows.Close()

	var groups []nonceGroup
	var sigs []string
	for rows.Next() {
		var g nonceGroup
		var sig string
		if rows.Scan(&g.slot, &g.idx, &sig) != nil {
			return
		}
		groups = append(groups, g)
		sigs = append(sigs, sig)
	}
	if rows.Err() != nil || len(groups) == 0 {
		return
	}
	// A live nonce immediately after settlement is normal. Retry on ordinary
	// sweeps (15, 30, 60, 120, 240s), independently of old history. Reserve
	// the read atomically so an open Journal cannot duplicate keeper RPCs.
	key := "nonce-proof:" + b.Cluster + ":" + b.ProgramID + ":" + b.LedgerID + ":" + walletID
	recent := b.Cluster == "devnet" && groups[0].slot == latestClosedRound(current)
	delay := int64(300)
	if recent {
		key += ":recent"
		delay = 0
	}
	e.keeperMu.Lock()
	if now < e.keeperFailBackoff[key].nextTryAt {
		e.keeperMu.Unlock()
		return
	}
	e.recordKeeperOpOutcomeLocked(key, false, now, delay)
	e.keeperMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	raw, err := e.callSolanaRPCForCluster(ctx, b.Cluster, "getSignatureStatuses", []any{sigs, map[string]any{"searchTransactionHistory": true}})
	var statuses struct {
		Value []*struct {
			Slot               uint64
			ConfirmationStatus string
			Err                json.RawMessage
		}
	}
	if err != nil || json.Unmarshal(raw, &statuses) != nil || len(statuses.Value) != len(groups) {
		return
	}
	runtime, err := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	if err != nil {
		return
	}
	addrs := []string{runtime}
	var verified []int
	var floor uint64
	for i, s := range statuses.Value {
		if s == nil || s.Slot == 0 || s.ConfirmationStatus != "finalized" || !bytes.Equal(s.Err, []byte("null")) {
			continue
		}
		g := groups[i]
		round, err := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, g.slot)
		if err != nil {
			return
		}
		nonce, err := onchain.WENMiningNoncePDA(b.ProgramID, round, pub, g.idx)
		if err != nil {
			return
		}
		floor = max(floor, s.Slot)
		verified = append(verified, i)
		addrs = append(addrs, nonce)
	}
	if len(verified) == 0 {
		return
	}
	raw, err = e.callSolanaRPCForCluster(ctx, b.Cluster, "getMultipleAccounts", []any{addrs, map[string]any{"commitment": "finalized", "minContextSlot": floor, "encoding": "base64", "dataSlice": map[string]int{"offset": 0, "length": 0}}})
	var proof struct {
		Context struct{ Slot uint64 }
		Value   []*struct {
			Owner    string
			Lamports uint64
		}
	}
	if err != nil || json.Unmarshal(raw, &proof) != nil || proof.Context.Slot < floor || len(proof.Value) != len(addrs) {
		return
	}
	if rt := proof.Value[0]; rt == nil || rt.Owner != b.ProgramID || rt.Lamports == 0 {
		return
	}
	closed = make(map[nonceGroup]bool)
	for i, index := range verified {
		g := groups[index]
		if proof.Value[i+1] != nil {
			continue
		}
		_, err = e.db.ExecContext(ctx, `UPDATE mining_entries SET nonce_closed=1 WHERE wallet_id=? AND cluster=? AND round_slot=? AND nonce/64=? AND nonce>0 AND kind='commit' AND status='confirmed' AND revealed=1 AND sol_claimed=1 AND sat_claimed=1 AND tx_signature=? AND nonce_closed=0`, walletID, b.Cluster, g.slot, g.idx, sigs[index])
		if err != nil {
			return
		}
		closed[g] = true
	}
	if recent && len(closed) == len(groups) {
		e.recordKeeperOpOutcome(key, true, now)
	}
	if recent && len(closed) > 0 {
		// Reuse the bound, balanced settlement immediately. A missing nonce
		// is never evidence of a fallback payment. Ordinary sweeps retry gaps.
		slot := groups[0].slot
		if err := e.archiveSettlementRange(ctx, b.Cluster, b, walletID, pub, fallbackReceipt{}, slot, slot); err != nil {
			e.publish(MiningEvent{Event: "receipt.deferred", Cluster: b.Cluster, RoundSlot: slot})
		}
	}
	return closed
}

// A stale page snapshot or an older installation can leave the commit flag
// unset even after this wallet has a confirmed close. Check once per group
// before preparing a new review. This says nothing about payout or rent.
func (e *Engine) confirmedNonceGroup(ctx context.Context, wid, cluster string, slot, nonce uint64) (bool, error) {
	var done bool
	err := e.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mining_entries
 WHERE wallet_id=? AND cluster=? AND round_slot=? AND kind='close_nonce'
 AND status='confirmed' AND tx_signature<>'' AND nonce>0 AND nonce/64=?)`, wid, cluster, slot, nonce/64).Scan(&done)
	return done, err
}
