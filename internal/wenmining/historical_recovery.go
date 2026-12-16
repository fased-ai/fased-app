package wenmining

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

// Old snapshots may predate public fallback receipts. Only consider a single
// confirmed batch on a single closed-nonce page. Never infer an award from
// missing accounts, the conversion budget, or a wallet balance.
type historicalBatch struct {
	slot                        uint64
	shard                       uint8
	page                        uint32
	mask                        byte
	commit, receipt, settlement string
	principal, sat, budget      uint64
	sole, needsFlags            bool
}
type historyQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func loadHistoricalBatch(ctx context.Context, db historyQuery, b clusterBinding, wid, pub string, slot uint64) (h historicalBatch, ok bool) {
	if !b.Enabled || b.Cluster != "devnet" || b.ProgramID != onchain.WENMiningDevnetQAProgramID || b.LedgerID != onchain.WENMiningDevnetQALedgerID || b.Mint != onchain.WENMiningDevnetQAMint || wid == "" || pub == "" || slot == 0 {
		return
	}
	rows, err := db.QueryContext(ctx, `SELECT m.shard_id,m.page,m.entry_row,m.selection,m.nonce,m.tx_signature,
 cast(round(m.amount_sol*1e9) AS INTEGER),m.status='confirmed' AND m.revealed=1 AND m.nonce_closed=1,
 m.sol_claimed=0 OR m.btc_claimed=0 OR m.sat_claimed=0,l.payload_json,s.payload_json,s.start_sec
 FROM mining_entries m JOIN mining_wallet_ledger l ON l.cluster=m.cluster AND l.round_slot=m.round_slot
 JOIN mining_settled_rounds s ON s.cluster=l.cluster AND s.program_id=l.program_id AND s.ledger_id=l.ledger_id
 AND s.round_slot=l.round_slot AND s.start_sec=l.start_sec AND s.stage=3
 WHERE m.cluster=? AND m.wallet_id=? AND m.round_slot=? AND m.kind='commit' AND m.status!='failed'
 AND l.program_id=? AND l.ledger_id=? AND l.wallet_pubkey=? LIMIT 9`, b.Cluster, wid, slot, b.ProgramID, b.LedgerID, pub)
	if err != nil {
		return
	}
	defer rows.Close()
	h.slot = slot
	var start int64
	var legs [5]uint64
	nonces := map[uint64]bool{}

	for rows.Next() {
		var shard, index, selection uint8
		var page uint32
		var nonce, amount uint64
		var sig string
		var verified, incomplete bool
		if rows.Scan(&shard, &page, &index, &selection, &nonce, &sig, &amount, &verified, &incomplete, &h.receipt, &h.settlement, &start) != nil || !verified || sig == "" || nonce == 0 || nonces[nonce] || index >= 8 || selection >= 5 || amount == 0 || amount > 1<<53 || h.mask&(1<<index) != 0 {
			return
		}
		if h.mask == 0 {
			h.shard, h.page, h.commit = shard, page, sig
		}
		if h.shard != shard || h.page != page || h.commit != sig {
			return
		}
		nonces[nonce] = true
		h.mask |= 1 << index
		legs[selection] += amount
		h.needsFlags = h.needsFlags || incomplete
	}
	if rows.Err() != nil || h.mask == 0 {
		return
	}
	var a ArchivedWalletRound
	var r LeaderboardRound
	if json.Unmarshal([]byte(h.receipt), &a) != nil || json.Unmarshal([]byte(h.settlement), &r) != nil ||
		a.RoundSlot != slot || r.RoundSlot != slot || start <= 0 || a.Start != start || r.Start != start || r.Phase != "normal" || a.Phase != r.Phase ||
		!a.CompletePrincipal || a.Entries != len(nonces) || a.WinningRange == nil || r.WinningRange == nil || *a.WinningRange >= 5 || *a.WinningRange != *r.WinningRange ||
		a.BtcAwarded != 0 || r.MinerBtcTotal != 0 || a.SatAwarded <= 0 || r.MinerBtcSolSOL <= 0 || r.MinerBtcSolSOL*1e9 > 1<<53 || a.SatAwarded*1e9 > 1<<53 ||
		(a.FallbackPaidLamports != "" && a.FallbackPaidLamports != "0") || len(a.RangeStakeLamports) != 5 || len(r.Miners) != int(r.MinerCount) {
		return
	}
	var stake uint64
	for i, v := range legs {
		if a.RangeStakeLamports[i] != strconv.FormatUint(v, 10) || math.Round(a.RangeStakeSOL[i]*1e9) != float64(v) {
			return
		}
		stake += v
	}
	h.principal, err = strconv.ParseUint(a.ReturnedLamports, 10, 64)
	if err != nil || h.principal == 0 || h.principal > stake || stake > 1<<53 || a.StakeLamports != strconv.FormatUint(stake, 10) || math.Round(a.StakeSOL*1e9) != float64(stake) || math.Round(a.ReturnedSOL*1e9) != float64(h.principal) {
		return
	}
	if a.SatAtoms != "" {
		h.sat, err = strconv.ParseUint(a.SatAtoms, 10, 64)
		if err != nil {
			return
		}
	} else if a.SatAwarded*1e9 <= 1<<53 {
		h.sat = uint64(math.Round(a.SatAwarded * 1e9))
	}
	h.budget = uint64(math.Round(r.MinerBtcSolSOL * 1e9))
	h.sole = r.MinerCount == 1
	seen := map[string]bool{}
	count := 0
	for _, m := range r.Miners {
		if m.Address == "" || seen[m.Address] || m.Entries <= 0 || m.EarnedBTC != 0 {
			return
		}
		seen[m.Address] = true
		count += m.Entries
		if m.Address == pub && (m.Entries != a.Entries || m.CommittedSOL != a.StakeSOL || m.ReturnedSOL != a.ReturnedSOL || m.EarnedSAT != a.SatAwarded || m.FallbackPaidLamports != "") {
			return
		}
	}
	return h, seen[pub] && count == int(r.EntryCount) && h.sat > 0 && h.budget > 0
}

type historyRPC func(context.Context, string, string, any) (json.RawMessage, error)

func (e *Engine) reconcileHistoricalRound(ctx context.Context, b clusterBinding, wid, pub string, slot uint64, rpc historyRPC) bool {
	h, ok := loadHistoricalBatch(ctx, e.db, b, wid, pub, slot)
	if !ok {
		return false
	}
	paid := h.finalizedPayout(ctx, b, pub, rpc)
	if paid == 0 {
		return false
	}
	// No database lock during RPC. Re-read the whole binding and the original
	// receipts in the writing transaction so a concurrent import wins.
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return false
	}
	defer tx.Rollback()
	if current, ok := loadHistoricalBatch(ctx, tx, b, wid, pub, slot); !ok || current != h {
		return false
	}
	result, err := tx.ExecContext(ctx, `UPDATE mining_wallet_ledger SET payload_json=json_set(payload_json,'$.fallbackPaidLamports',?),updated_at=?
 WHERE cluster=? AND program_id=? AND ledger_id=? AND wallet_pubkey=? AND round_slot=? AND payload_json=?`, strconv.FormatUint(paid, 10), e.now().Unix(), b.Cluster, b.ProgramID, b.LedgerID, pub, slot, h.receipt)
	if err != nil {
		return false
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return false
	}
	result, err = tx.ExecContext(ctx, `UPDATE mining_entries SET sol_claimed=1,sat_claimed=1,btc_claimed=1
 WHERE cluster=? AND wallet_id=? AND round_slot=? AND kind='commit' AND status='confirmed' AND tx_signature=?
 AND revealed=1 AND nonce_closed=1 AND (sol_claimed=0 OR sat_claimed=0 OR btc_claimed=0)`, b.Cluster, wid, slot, h.commit)
	if err != nil {
		return false
	}
	n, err := result.RowsAffected()
	return err == nil && (n > 0 || !h.needsFlags) && tx.Commit() == nil
}

type historyWallet struct {
	id, pub   string
	postClaim bool
}

// The entry window leads the race by one round. While #2679 accepts
// commits, #2678 is racing and #2677 is the latest possible settlement.
// A zero slot means there is no eligible history yet.
func latestClosedRound(commitSlot uint64) uint64 {
	if commitSlot < 3 {
		return 0
	}
	return commitSlot - 2
}

// This indexed local hint only changes scheduling. Receipt amounts still
// require the bound settlement, matching commits and balanced payouts.
func (e *Engine) recentSettlementConfirmed(ctx context.Context, cluster, wid string, commitSlot uint64, now int64) bool {
	closed := latestClosedRound(commitSlot)
	if closed == 0 || e.fixture || e.db == nil {
		return false
	}
	var confirmed bool
	err := e.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mining_entries
 WHERE wallet_id=? AND cluster=? AND round_slot=? AND status='confirmed' AND tx_signature!=''
 AND kind IN ('claim_sol','claim_sat','claim_btc','close_nonce') AND created_at>=?)`,
		wid, cluster, closed, now-90).Scan(&confirmed)
	return err == nil && confirmed
}

// Collect deadlines even for wallets that cannot contribute a receipt.
// An unknown deadline or a round change defers the entire batch one sweep.
type historySweep struct {
	binding    clusterBinding
	current    uint64
	wallets    []historyWallet
	nextReveal int64
	deferWork  bool
}

func (s *historySweep) add(r walletSweepResult, id, pub string) {
	if r.activeCommits > 0 {
		if r.nextReveal <= 0 {
			s.deferWork = true
		} else if s.nextReveal == 0 || r.nextReveal < s.nextReveal {
			s.nextReveal = r.nextReveal
		}
	}
	if r.historySlot == 0 {
		return
	}
	b := r.historyBinding
	if s.current != 0 && (s.current != r.historySlot || s.binding.Cluster != b.Cluster ||
		s.binding.ProgramID != b.ProgramID || s.binding.LedgerID != b.LedgerID) {
		s.deferWork = true
		return
	}
	s.current, s.binding = r.historySlot, b
	s.wallets = append(s.wallets, historyWallet{id: id, pub: pub, postClaim: r.postClaim})
}

// The longest refresh can take 50s. Keep at least 40s of headroom before
// the earliest reveal and never run historical page RPCs with active commits.
func (e *Engine) scheduleHistoricalRecovery(s historySweep, now int64) {
	if s.deferWork || (s.nextReveal > 0 && s.nextReveal-e.chainNowUnix() <= 90) {
		return
	}
	b, current, wallets := s.binding, s.current, s.wallets
	if e.fixture || !b.Enabled || b.Cluster != "devnet" || b.ProgramID != onchain.WENMiningDevnetQAProgramID || b.LedgerID != onchain.WENMiningDevnetQALedgerID || current < 3 || len(wallets) == 0 {
		return
	}
	const key = "history:recent:devnet"
	e.bgSyncMu.Lock()
	defer e.bgSyncMu.Unlock()
	// Retain the binding and public identities from the last eligible sweep.
	// An independent index refresh can finish the receipts before our timer.
	e.recentHistory = historySweep{binding: b, current: current, nextReveal: s.nextReveal, wallets: append([]historyWallet(nil), wallets...)}
	fast := false
	for _, w := range wallets {
		if w.postClaim && current > e.historyStartedSlot {
			fast = true
			break
		}
	}
	if e.bgSyncCancel == nil || e.historyBusy || (!fast && e.keeperOpBackedOff(key, now)) {
		return
	}
	if fast {
		e.historyStartedSlot = current
	}
	e.historyBusy = true
	e.recordKeeperOpOutcomeWithDelay(key, false, now, indexerPositiveTTLSec)
	base := e.bgSyncCtx
	e.bgSyncWG.Add(1)
	go func() {
		defer e.bgSyncWG.Done()
		defer func() { e.bgSyncMu.Lock(); e.historyBusy = false; e.bgSyncMu.Unlock() }()
		timeout := 25 * time.Second
		if fast {
			timeout = 50 * time.Second
		}
		ctx, cancel := context.WithTimeout(base, timeout)
		defer cancel()
		e.reconcileRecentReceipts(ctx, b, wallets, current, fast)
		if !fast && s.nextReveal == 0 && ctx.Err() == nil && !e.IsMiningStopping() {
			e.recoverOlderReceipts(ctx, b, wallets, current, now)
			// Read finalized metadata only during idle history work. No wallet
			// addresses are sent. Keep a shared ceiling even for large groups.
			left := 4
			for _, wallet := range wallets {
				if ctx.Err() != nil || e.IsMiningStopping() || left == 0 {
					break
				}
				n := e.recoverExecutionReceipts(ctx, b, wallet, now, min(left, 2), e.callSolanaRPCForCluster)
				left -= n
				if n == 0 && left >= 2 && ctx.Err() == nil && !e.IsMiningStopping() {
					left -= e.recoverRentReceipt(ctx, b, wallet, now, e.callSolanaRPCForCluster)
				}
			}
		}
	}()
}

// archiveIndexedPayments runs after the index transaction releases its writer.
// Only materialize newly paid, recent QA rounds. This path is SQLite-only.
// A failed wallet remains eligible for ordinary recovery, including after restart.
func (e *Engine) archiveIndexedPayments(ctx context.Context, b clusterBinding, slots []uint64) {
	e.bgSyncMu.Lock()
	s := e.recentHistory
	e.bgSyncMu.Unlock()
	last := latestClosedRound(s.current)
	if last == 0 || !b.Enabled || b.Cluster != s.binding.Cluster || b.ProgramID != s.binding.ProgramID || b.LedgerID != s.binding.LedgerID ||
		(s.nextReveal > 0 && s.nextReveal-e.chainNowUnix() <= 90) || !e.IsMiningEnabled() || e.IsMiningStopping() {
		return
	}
	for _, slot := range slots {
		if slot == 0 || slot > last || last-slot > 1 {
			continue
		}
		for _, w := range s.wallets {
			if ctx.Err() != nil {
				return
			}
			if err := e.archiveSettlementRange(ctx, b.Cluster, b, w.id, w.pub, fallbackReceipt{}, slot, slot); err != nil && ctx.Err() == nil {
				e.publish(MiningEvent{Event: "receipt.deferred", Cluster: b.Cluster, RoundSlot: slot})
			}
		}
	}
}

func (e *Engine) missingReceipts(ctx context.Context, b clusterBinding, wallets []historyWallet, first, last uint64) []historyWallet {
	var pending []historyWallet
	for _, w := range wallets {
		var missing bool
		err := e.db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM mining_entries m LEFT JOIN mining_wallet_ledger l
 ON l.cluster=m.cluster AND l.round_slot=m.round_slot AND l.wallet_pubkey=? AND l.program_id=? AND l.ledger_id=?
 WHERE m.wallet_id=? AND m.cluster=? AND m.kind='commit' AND m.status='confirmed' AND m.revealed=1
 AND m.round_slot BETWEEN ? AND ?
 AND (coalesce(json_extract(l.payload_json,'$.completePrincipal'),0)=0
 OR (m.btc_claimed=0 AND m.nonce_closed=1 AND m.sol_claimed=1 AND m.sat_claimed=1)
 OR (json_extract(l.payload_json,'$.satAwarded')>0 AND json_extract(l.payload_json,'$.btcAwarded')=0
 AND coalesce(json_extract(l.payload_json,'$.fallbackPaidLamports'),'0')='0'
 AND EXISTS (SELECT 1 FROM mining_settled_rounds s WHERE s.cluster=l.cluster AND s.program_id=l.program_id
 AND s.ledger_id=l.ledger_id AND s.round_slot=l.round_slot AND json_extract(s.payload_json,'$.minerBtcSolSol')>0))))`,
			w.pub, b.ProgramID, b.LedgerID, w.id, b.Cluster, first, last).Scan(&missing)
		if err == nil && missing {
			pending = append(pending, w)
		}
	}
	return pending
}

// Both normal and post-claim sweeps use the same receipt path. Consume
// locally indexed settlements first, then share a single pinned public
// refresh across unresolved wallets. Only the retry schedule differs.
func (e *Engine) reconcileRecentReceipts(ctx context.Context, b clusterBinding, wallets []historyWallet, commitSlot uint64, fast bool) {
	last := latestClosedRound(commitSlot)
	if last == 0 {
		return
	}
	// Keep the ordinary sweep at two rounds without polling an active race.
	first := max(uint64(1), last-1)
	ttl := int64(indexerPositiveTTLSec)
	delays := []time.Duration{0}
	// The first ordinary sweep can land 27s after the last fast probe.
	// Keep the shorter cache age for that unresolved post-claim batch,
	// without restarting the retry train or polling either wallet separately.
	for _, w := range wallets {
		if w.postClaim {
			ttl = 15
			break
		}
	}
	if fast {
		first = last
		delays = []time.Duration{0, 15 * time.Second, 18 * time.Second}
	}
	applyLocal := func(pending []historyWallet) []historyWallet {
		checked := pending[:0]
		for _, w := range pending {
			if ctx.Err() != nil {
				return nil
			}
			// Each wallet commits separately. A failed write remains eligible
			// next sweep and must not block an unrelated wallet.
			if err := e.archiveSettlementRange(ctx, b.Cluster, b, w.id, w.pub, fallbackReceipt{}, first, last); err != nil {
				if ctx.Err() == nil {
					e.publish(MiningEvent{Event: "receipt.deferred", Cluster: b.Cluster})
				}
				continue
			}
			checked = append(checked, w)
		}
		return e.missingReceipts(ctx, b, checked, first, last)
	}
	pending := e.missingReceipts(ctx, b, wallets, first, last)
	for _, delay := range delays {
		if len(pending) == 0 {
			return
		}
		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		if ctx.Err() != nil || e.IsMiningStopping() {
			return
		}
		pending = applyLocal(pending)
		if len(pending) == 0 {
			return
		}
		e.fetchPinnedStatsWithTTL(ctx, b.Cluster, b, ttl)
		pending = applyLocal(pending)
	}
}

func (e *Engine) recoverOlderReceipts(ctx context.Context, b clusterBinding, wallets []historyWallet, current uint64, now int64) {
	for _, w := range wallets {
		if w.postClaim {
			continue
		}
		key := "history:" + w.id
		if e.keeperOpBackedOff(key, now) {
			continue
		}
		e.recordKeeperOpOutcomeWithDelay(key, false, now, 300)
		e.recoverNextHistoricalRound(ctx, b, w.id, w.pub, current, now, e.callSolanaRPCForCluster)
		return
	}
}

func (e *Engine) recoverNextHistoricalRound(ctx context.Context, b clusterBinding, wid, pub string, current uint64, now int64, rpc historyRPC) {
	// An unselected wallet may never open its Journal. Materialize the
	// locally indexed settlement first, including late public fallback
	// receipts. Only gaps left by that pass need a public page lookup.
	if err := e.archiveLocalSettlements(ctx, b.Cluster, b, wid, pub); err != nil {
		return
	}
	key := "history:" + wid
	rows, err := e.db.QueryContext(ctx, `SELECT DISTINCT m.round_slot FROM mining_entries m
 JOIN mining_wallet_ledger l ON l.cluster=m.cluster AND l.round_slot=m.round_slot
 WHERE m.cluster=? AND m.wallet_id=? AND m.kind='commit' AND m.status='confirmed' AND m.revealed=1 AND m.nonce_closed=1
 AND m.round_slot<? AND json_extract(l.payload_json,'$.btcAwarded')=0 AND json_extract(l.payload_json,'$.satAwarded')>0
 AND l.program_id=? AND l.ledger_id=? AND l.wallet_pubkey=? AND coalesce(json_extract(l.payload_json,'$.fallbackPaidLamports'),'0')='0'
 AND NOT EXISTS(SELECT 1 FROM mining_sessions WHERE status!='closed')
 AND NOT EXISTS(SELECT 1 FROM mining_pending_commits)
 ORDER BY m.round_slot DESC LIMIT 64`, b.Cluster, wid, current-1, b.ProgramID, b.LedgerID, pub)
	if err != nil {
		return
	}
	defer rows.Close()
	var slots []uint64
	for rows.Next() {
		var s uint64
		if rows.Scan(&s) != nil {
			return
		}
		slots = append(slots, s)
	}
	if rows.Err() != nil || rows.Close() != nil {
		return
	}
	for _, s := range slots {
		k := fmt.Sprintf("%s:%d", key, s)
		if e.keeperOpBackedOff(k, now) {
			continue
		}
		e.recordKeeperOpOutcomeWithDelay(k, false, now, 86400)
		if _, ok := loadHistoricalBatch(ctx, e.db, b, wid, pub, s); !ok {
			continue
		}
		if e.reconcileHistoricalRound(ctx, b, wid, pub, s, rpc) {
			e.recordKeeperOpOutcome(k, true, now)
			e.publish(MiningEvent{Event: "receipt.updated", Cluster: b.Cluster, RoundSlot: s})
		}
		return
	}
}
