package wenmining

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
)

// applyMiningReceipts mirrors only terminal states proven by the signer.
// A single transaction can fund multiple entries. Never infer payout flags from a signature.
func (e *Engine) applyMiningReceipts(ctx context.Context, wid string, receipts []custody.LedgerEntry) error {
	if e.db == nil || wid == "" {
		return nil
	}
	// A five-leg batch has one signature. Refresh once per changed cluster,
	// including delayed signer confirmations, never on an unchanged replay.
	changed := make(map[string]bool, 2)
	defer func() {
		for cluster := range changed {
			e.invalidateRPCCacheScoped(cluster, wid, false)
			e.publish(MiningEvent{Event: "receipt.updated", Cluster: cluster})
		}
	}()
	update := func(cluster, query string, args ...any) error {
		result, err := e.db.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if n > 0 {
			changed[cluster] = true
		}
		return err
	}
	for _, r := range receipts {
		if r.WalletID != wid || r.TxSignature == "" || !strings.HasPrefix(r.Operation, "mining.wen.") ||
			(r.Cluster != "devnet" && r.Cluster != "mainnet-beta") ||
			(r.State != custody.LedgerConfirmed && r.State != custody.LedgerFailed) {
			continue
		}
		if r.State == custody.LedgerConfirmed {
			if r.Cluster == "devnet" && r.ObservedSlot != 0 && (r.Operation == custody.MiningOpClaimSatBatch || r.Operation == custody.MiningOpClaimSat) {
				e.cacheMu.Lock()
				if e.claimSlots == nil || len(e.claimSlots) >= 2048 {
					e.claimSlots = make(map[string]uint64)
				}
				e.claimSlots[r.TxSignature] = r.ObservedSlot
				e.cacheMu.Unlock()
			}
			var kind string
			switch r.Operation {
			case custody.MiningOpCloseNonce:
				// Apply the group before retiring the pending row. If the
				// process stops here, signer replay can safely finish it.
				if err := update(r.Cluster, `UPDATE mining_entries AS m SET nonce_closed=1 FROM mining_entries AS c
 WHERE c.wallet_id=? AND c.cluster=? AND c.kind='close_nonce' AND c.tx_signature=?
 AND c.status IN ('broadcast','unknown','broadcasting','reserved','confirmed') AND c.nonce>0
 AND m.wallet_id=c.wallet_id AND m.cluster=c.cluster AND m.round_slot=c.round_slot
 AND m.kind='commit' AND m.status='confirmed' AND m.nonce>0 AND m.nonce/64=c.nonce/64 AND m.nonce_closed=0`, wid, r.Cluster, r.TxSignature); err != nil {
					return err
				}
			case custody.MiningOpClaim:
				kind = "claim_sol"
			case custody.MiningOpClaimSat, custody.MiningOpClaimSatBatch:
				kind = "claim_sat"
			case custody.MiningOpClaimBtc, custody.MiningOpClaimBtcBatch:
				kind = "claim_btc"
			}
			if kind != "" {
				if err := e.completeClaimRows(ctx, wid, r.Cluster, kind, r.TxSignature); err != nil {
					return err
				}
			}
		}
		if r.Operation == custody.MiningOpCommit && r.ReviewID != "" {
			// The signer may have persisted a receipt before the app recorded its signature.
			if err := update(r.Cluster, `UPDATE mining_entries SET status=?,tx_signature=?
                WHERE wallet_id=? AND cluster=? AND kind='commit' AND review_id=? AND tx_signature='' AND status IN ('broadcast','unknown','broadcasting','reserved')`, r.State, r.TxSignature, wid, r.Cluster, r.ReviewID); err != nil {
				return err
			}
		}
		if err := update(r.Cluster, `UPDATE mining_entries SET status=?
   WHERE wallet_id=? AND cluster=? AND tx_signature=? AND tx_signature<>'' AND status IN ('broadcast','unknown','broadcasting','reserved')`, r.State, wid, r.Cluster, r.TxSignature); err != nil {
			return err
		}
	}
	return nil
}

// Recover the narrow window where custody finalized before the mining write, or
// before a restart. The fallback reads the local signer ledger, never an RPC.
func (e *Engine) recoverMiningReceipts(ctx context.Context, wid string) {
	if e.db == nil || e.custody == nil || wid == "" {
		return
	}
	now := e.now().Unix()
	e.cacheMu.Lock()
	if last := e.receiptReplayAt[wid]; last > 0 && now >= last && now-last < 30 {
		e.cacheMu.Unlock()
		return
	}
	if e.receiptReplayAt == nil {
		e.receiptReplayAt = make(map[string]int64)
	}
	e.receiptReplayAt[wid] = now
	e.cacheMu.Unlock()
	var pending int
	if err := e.db.QueryRowContext(ctx, `SELECT 1 FROM mining_entries WHERE wallet_id=? AND status IN ('broadcast','unknown','broadcasting','reserved') AND (tx_signature<>'' OR review_id<>'') LIMIT 1`, wid).Scan(&pending); err != nil {
		return
	}
	recent, err := e.custody.ListLedgerEntries(ctx, wid, 128, 0, "")
	if err == nil {
		_ = e.applyMiningReceipts(ctx, wid, recent)
	}
}

// Materialize complete per-miner results from the existing bound settlement
// index. This also repairs pre-upgrade wallets whose pages have already closed.
// No wallet address leaves the device. A BTC conversion budget is not proof of payment.
func (e *Engine) archiveLocalSettlements(ctx context.Context, c string, bind clusterBinding, wid, pub string) error {
	return e.archiveSettlements(ctx, c, bind, wid, pub, fallbackReceipt{})
}

// Only a confirmed transaction whose SOL source is the bound round can
// supply this receipt. Never derive it from a historical claim estimate.
type fallbackReceipt struct {
	slot      uint64
	signature string
	lamports  uint64
}

func (e *Engine) archiveSettlements(ctx context.Context, c string, bind clusterBinding, wid, pub string, payment fallbackReceipt) error {
	first, last := uint64(0), uint64(math.MaxInt64)
	if payment.slot != 0 {
		first, last = payment.slot, payment.slot
	}
	return e.archiveSettlementRange(ctx, c, bind, wid, pub, payment, first, last)
}

func (e *Engine) archiveSettlementRange(ctx context.Context, c string, bind clusterBinding, wid, pub string, payment fallbackReceipt, first, last uint64) error {
	if wid == "" || pub == "" || bind.ProgramID == "" || bind.LedgerID == "" {
		return nil
	}
	rows, err := e.db.QueryContext(ctx, `WITH commits AS (
 SELECT round_slot,count(*) n,sum(round(amount_sol*1000000000)) stake,
   count(distinct nonce)=count(*) AND min(case when status='confirmed' AND revealed=1
     AND nonce>0 AND selection BETWEEN 0 AND 4 AND round(amount_sol*1000000000)>0
     THEN 1 ELSE 0 END) AS verified,
   min(status='confirmed' AND tx_signature!='' AND revealed=1 AND sol_claimed=1
       AND sat_claimed=1 AND nonce_closed=1)=1 AND min(btc_claimed)=0 AS needs_fallback,
   sum(case when selection=0 then cast(round(amount_sol*1000000000) as integer) else 0 end) r0,
   sum(case when selection=1 then cast(round(amount_sol*1000000000) as integer) else 0 end) r1,
   sum(case when selection=2 then cast(round(amount_sol*1000000000) as integer) else 0 end) r2,
   sum(case when selection=3 then cast(round(amount_sol*1000000000) as integer) else 0 end) r3,
   sum(case when selection=4 then cast(round(amount_sol*1000000000) as integer) else 0 end) r4
 FROM mining_entries WHERE wallet_id=? AND cluster=? AND kind='commit' AND status!='failed'
 AND round_slot BETWEEN ? AND ?
 GROUP BY round_slot ORDER BY round_slot DESC LIMIT 500)
 SELECT s.round_slot,s.payload_json,x.n,cast(x.stake AS INTEGER),x.verified,x.needs_fallback,x.r0,x.r1,x.r2,x.r3,x.r4
 FROM commits x JOIN mining_settled_rounds s ON s.round_slot=x.round_slot
 WHERE s.cluster=? AND s.program_id=? AND s.ledger_id=? AND s.stage=3
 AND NOT EXISTS (SELECT 1 FROM mining_wallet_ledger l WHERE l.cluster=s.cluster
 AND l.program_id=s.program_id AND l.ledger_id=s.ledger_id AND l.wallet_pubkey=? AND l.round_slot=s.round_slot
 AND json_extract(l.payload_json,'$.completePrincipal')=1
 AND ((coalesce(json_extract(l.payload_json,'$.fallbackPaidLamports'),'0')!='0' AND NOT (x.verified AND x.needs_fallback))
      OR (s.round_slot!=? AND instr(s.payload_json,'"fallbackPaidLamports":')=0)))`, wid, c, first, last, c, bind.ProgramID, bind.LedgerID, pub, payment.slot)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ready []ArchivedWalletRound
	terminal := make(map[uint64]bool)
	for rows.Next() {
		var slot, stake uint64
		var raw string
		var count int
		var verified, needsFallback bool
		var legs [5]uint64
		if err = rows.Scan(&slot, &raw, &count, &stake, &verified, &needsFallback, &legs[0], &legs[1], &legs[2], &legs[3], &legs[4]); err != nil {
			return err
		}
		var round LeaderboardRound
		if json.Unmarshal([]byte(raw), &round) != nil || round.RoundSlot != slot || round.WinningRange == nil || *round.WinningRange >= 5 || round.Start <= 0 || count <= 0 || stake == 0 {
			continue
		}
		for _, miner := range round.Miners {
			if miner.Address != pub || miner.Entries != count || miner.ReturnedSOL < 0 || miner.ReturnedSOL > miner.CommittedSOL || miner.EarnedSAT < 0 || miner.EarnedBTC < 0 || math.Round(miner.CommittedSOL*1e9) != float64(stake) || stake > 1<<53 {
				continue
			}
			// New indexer rows carry integer amounts. Use the float adapter
			// only for older snapshots that predate those fields.
			if miner.StakeLamports != "" && miner.StakeLamports != strconv.FormatUint(stake, 10) {
				continue
			}
			returned := uint64(math.Round(miner.ReturnedSOL * 1e9))
			if miner.ReturnedLamports != "" {
				n, parseErr := strconv.ParseUint(miner.ReturnedLamports, 10, 64)
				if parseErr != nil || n > stake {
					continue
				}
				returned = n
			}
			// Older snapshots contain exact wallet totals but no A–E amounts.
			// Recover only the split from confirmed, distinct reveals. Never use
			// stake proportions to estimate an award or overwrite a partial split.
			if miner.RangeStakeSOL == ([5]float64{}) && verified {
				winner := legs[*round.WinningRange]
				if (winner > 0) != (miner.ExactHits > 0) || (miner.ExactStakeSOL != 0 && math.Round(miner.ExactStakeSOL*1e9) != float64(winner)) {
					continue
				}
				for i, amount := range legs {
					miner.RangeStakeSOL[i] = float64(amount) / 1e9
				}
				miner.ExactStakeSOL = float64(winner) / 1e9
			}
			var ranges []string
			var sum uint64
			for _, value := range miner.RangeStakeSOL {
				if value < 0 || value > miner.CommittedSOL {
					break
				}
				v := uint64(math.Round(value * 1e9))
				sum += v
				ranges = append(ranges, strconv.FormatUint(v, 10))
			}
			if len(miner.RangeStakeLamports) > 0 {
				if len(miner.RangeStakeLamports) != 5 {
					continue
				}
				left := stake
				for _, amount := range miner.RangeStakeLamports {
					n, err := strconv.ParseUint(amount, 10, 64)
					if err != nil || n > left {
						left = ^uint64(0)
						break
					}
					left -= n
				}
				if left != 0 {
					continue
				}
				ranges = miner.RangeStakeLamports
				sum = stake
			}
			if len(ranges) != 5 || sum != stake {
				continue
			}
			if payment.slot != 0 {
				// A single payment can prove the whole round only for the sole
				// miner and the exact full pool. Split payouts require reconciliation.
				if slot != payment.slot || payment.lamports == 0 || payment.lamports > 1<<53 ||
					round.MinerCount != 1 || len(round.Miners) != 1 || int(round.EntryCount) != count ||
					round.MinerBtcTotal != 0 || miner.EarnedBTC != 0 || miner.FallbackPaidLamports != "" ||
					math.Round(round.MinerBtcSolSOL*1e9) != float64(payment.lamports) {
					continue
				}
				miner.FallbackPaidLamports = strconv.FormatUint(payment.lamports, 10)
			}
			// A missing nonce alone says nothing about payment. A bound, fully
			// reconciled zero-BTC settlement must also agree with every local leg.
			paid, parseErr := strconv.ParseUint(miner.FallbackPaidLamports, 10, 64)
			if verified && needsFallback && parseErr == nil && paid > 0 && miner.EarnedBTC == 0 &&
				round.MinerBtcTotal == 0 && round.Phase == "normal" && round.fullFallbackPaid() {
				terminal[slot] = true
				for i, v := range legs {
					if ranges[i] != strconv.FormatUint(v, 10) {
						terminal[slot] = false
						break
					}
				}
			}
			var timing *ReceiptTiming
			if payment.slot == 0 && round.PayoutObservedAtMs > 0 && paid > 0 && parseErr == nil {
				timing = &ReceiptTiming{ObservedAtMs: round.PayoutObservedAtMs}
			}
			if miner.ReturnedIncludesFallback && (parseErr != nil || paid == 0 || paid > returned) {
				continue
			}
			ready = append(ready, ArchivedWalletRound{
				SatAtoms: miner.SatAtoms, BtcAtoms: miner.BtcAtoms, ReturnedIncludesFallback: miner.ReturnedIncludesFallback,
				ReturnComplete:       paid > 0 || round.MinerBtcSolSOL == 0 || round.MinerBtcTotal > 0,
				Timing:               timing,
				FallbackPaidLamports: miner.FallbackPaidLamports,
				CompletePrincipal:    true, RoundSlot: slot, Entries: count, Start: round.Start, Phase: round.Phase, WinningRange: round.WinningRange, WinningLetter: round.Code, MoveBps: round.MoveBps,
				RangeInnerBps: round.InnerBps, RangeOuterBps: round.OuterBps, RangeStakeSOL: miner.RangeStakeSOL, RangeStakeLamports: ranges, ExactHits: miner.ExactHits, FavoriteRange: miner.FavoriteRange,
				StakeSOL: miner.CommittedSOL, StakeLamports: strconv.FormatUint(stake, 10), ReturnedSOL: miner.ReturnedSOL, ReturnedLamports: strconv.FormatUint(returned, 10),
				ExactStakeSOL: miner.ExactStakeSOL, SatAwarded: miner.EarnedSAT, BtcAwarded: miner.EarnedBTC})
			break
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil || len(ready) == 0 {
		return err
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if payment.slot != 0 {
		var found bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mining_entries
 WHERE cluster=? AND wallet_id=? AND round_slot=? AND tx_signature=? AND tx_signature!=''
 AND kind='claim_btc' AND status='confirmed' AND sol_escape=1 AND amount_btc=0 AND round(amount_sol*1e9)=?)`,
			c, wid, payment.slot, payment.signature, payment.lamports).Scan(&found); err != nil || !found {
			return err
		}
	}
	// Only bounded keeper sweeps send refreshes. History reads already
	// return their own writes and must never trigger a reload loop.
	var changed []uint64
	for _, a := range ready {
		writeAt := e.now()
		if a.Timing != nil {
			a.Timing.WriteAtMs = writeAt.UnixMilli()
			if a.Timing.WriteAtMs < a.Timing.ObservedAtMs {
				a.Timing = nil
			}
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO mining_wallet_ledger(cluster,program_id,ledger_id,wallet_pubkey,round_slot,start_sec,payload_json,updated_at)
 VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(cluster,program_id,ledger_id,wallet_pubkey,round_slot)
 DO UPDATE SET payload_json=CASE WHEN json_extract(mining_wallet_ledger.payload_json,'$.completePrincipal')=1
 THEN json_set(mining_wallet_ledger.payload_json,'$.fallbackPaidLamports',json_extract(excluded.payload_json,'$.fallbackPaidLamports'),
 '$.returnComplete',json('true'),'$.receiptTiming',json_extract(excluded.payload_json,'$.receiptTiming'))
 ELSE excluded.payload_json END,updated_at=excluded.updated_at,start_sec=excluded.start_sec
 WHERE coalesce(json_extract(mining_wallet_ledger.payload_json,'$.fallbackPaidLamports'),'0')='0'
 AND (coalesce(json_extract(mining_wallet_ledger.payload_json,'$.completePrincipal'),0)=0 OR
 (json_extract(excluded.payload_json,'$.fallbackPaidLamports') IS NOT NULL
 AND coalesce(json_extract(mining_wallet_ledger.payload_json,'$.returnedIncludesFallback'),0)=coalesce(json_extract(excluded.payload_json,'$.returnedIncludesFallback'),0)
 AND mining_wallet_ledger.start_sec=excluded.start_sec
 AND json_extract(mining_wallet_ledger.payload_json,'$.btcAwarded')=0
 AND json_extract(mining_wallet_ledger.payload_json,'$.winningRange')=json_extract(excluded.payload_json,'$.winningRange')
 AND json_extract(mining_wallet_ledger.payload_json,'$.stakeLamports')=json_extract(excluded.payload_json,'$.stakeLamports')
 AND json_extract(mining_wallet_ledger.payload_json,'$.returnedLamports')=json_extract(excluded.payload_json,'$.returnedLamports')
 AND json_extract(mining_wallet_ledger.payload_json,'$.rangeStakeLamports')=json_extract(excluded.payload_json,'$.rangeStakeLamports')))`, c, bind.ProgramID, bind.LedgerID, pub, a.RoundSlot, a.Start, string(raw), writeAt.Unix())
		if err != nil {
			return err
		}
		if payment.slot == 0 && last != math.MaxInt64 {
			if n, err := result.RowsAffected(); err != nil {
				return err
			} else if n > 0 {
				changed = append(changed, a.RoundSlot)
			}
		}
		if terminal[a.RoundSlot] {
			// Only reconcile the already recorded payment. No token amount,
			// claim transaction or other wallet's flags are created here.
			_, err = tx.ExecContext(ctx, `UPDATE mining_entries SET btc_claimed=1
 WHERE cluster=? AND wallet_id=? AND round_slot=? AND kind='commit' AND btc_claimed=0
 AND status='confirmed' AND tx_signature!='' AND revealed=1 AND nonce_closed=1 AND sol_claimed=1 AND sat_claimed=1
 AND EXISTS (SELECT 1 FROM mining_wallet_ledger l
 WHERE l.cluster=mining_entries.cluster AND l.round_slot=mining_entries.round_slot AND l.program_id=? AND l.ledger_id=?
 AND l.wallet_pubkey=? AND l.start_sec=? AND json_extract(l.payload_json,'$.completePrincipal')=1
 AND json_extract(l.payload_json,'$.btcAwarded')=0
 AND json_extract(l.payload_json,'$.fallbackPaidLamports')=? AND json_extract(l.payload_json,'$.stakeLamports')=?
 AND json_extract(l.payload_json,'$.returnedLamports')=? AND json_extract(l.payload_json,'$.winningRange')=?
 AND json_extract(l.payload_json,'$.rangeStakeLamports')=json_extract(?,'$.rangeStakeLamports'))`,
				c, wid, a.RoundSlot, bind.ProgramID, bind.LedgerID, pub, a.Start, a.FallbackPaidLamports, a.StakeLamports, a.ReturnedLamports, *a.WinningRange, string(raw))
			if err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, slot := range changed {
		e.publish(MiningEvent{Event: "receipt.updated", Cluster: c, RoundSlot: slot})
	}
	return nil
}

// Recheck persisted public receipts before using them for completion flags.
// A pool budget, an incomplete recipient list or a partial payout is insufficient.
func (r LeaderboardRound) fullFallbackPaid() bool {
	if r.MinerCount == 0 || int(r.MinerCount) != len(r.Miners) || r.MinerBtcSolSOL <= 0 || r.MinerBtcSolSOL*1e9 > 1<<53 {
		return false
	}
	left := uint64(math.Round(r.MinerBtcSolSOL * 1e9))
	seen := make(map[string]bool, len(r.Miners))
	entries := int(r.EntryCount)
	for _, m := range r.Miners {
		if m.Address == "" || seen[m.Address] || m.EarnedBTC != 0 || m.Entries <= 0 || m.Entries > entries {
			return false
		}
		seen[m.Address] = true
		entries -= m.Entries
		if m.FallbackPaidLamports == "" {
			continue
		}
		paid, err := strconv.ParseUint(m.FallbackPaidLamports, 10, 64)
		if err != nil || paid == 0 || paid > left {
			return false
		}
		left -= paid
	}
	return left == 0 && entries == 0
}

// Reject contradictory receipts before beginning the atomic archive import.
// Older incomplete rows may omit the per-range breakdown.
func (p *wenWalletLedgerPayload) validateRounds() error {
	seen := make(map[flexUint64]bool)
	for _, r := range p.Rounds {
		if r.RoundSlot == 0 || r.RoundSlot > math.MaxInt64 || seen[r.RoundSlot] || r.Entries <= 0 || r.ExactHits < 0 || r.ExactHits > r.Entries || (r.WinningRange != nil && *r.WinningRange > 4) {
			return fmt.Errorf("invalid receipt for round #%d", r.RoundSlot)
		}
		seen[r.RoundSlot] = true
		stake, err := strconv.ParseUint(r.StakeLamports, 10, 64)
		if err != nil || stake == 0 {
			return fmt.Errorf("invalid receipt for round #%d", r.RoundSlot)
		}
		returned, err := strconv.ParseUint(r.ReturnedLamports, 10, 64)
		if err != nil || returned > stake {
			return fmt.Errorf("invalid receipt for round #%d", r.RoundSlot)
		}
		for _, field := range []string{r.FallbackPaidLamports, r.SatAtoms, r.BtcAtoms, r.ExactStakeLamports} {
			if field != "" {
				if _, err := strconv.ParseUint(field, 10, 64); err != nil {
					return fmt.Errorf("invalid receipt for round #%d", r.RoundSlot)
				}
			}
		}
		fallback, _ := strconv.ParseUint(r.FallbackPaidLamports, 10, 64)
		btc, _ := strconv.ParseUint(r.BtcAtoms, 10, 64)
		if fallback > 0 && btc > 0 || r.ReturnedIncludesFallback && (fallback == 0 || fallback > returned) {
			return fmt.Errorf("invalid receipt for round #%d", r.RoundSlot)
		}
		if len(r.RangeStakeLamports) == 0 && !r.CompletePrincipal {
			continue
		}
		if len(r.RangeStakeLamports) != 5 {
			return fmt.Errorf("invalid receipt for round #%d", r.RoundSlot)
		}
		left := stake
		for _, a := range r.RangeStakeLamports {
			n, err := strconv.ParseUint(a, 10, 64)
			if err != nil || n > left {
				return fmt.Errorf("invalid receipt for round #%d", r.RoundSlot)
			}
			left -= n
		}
		if left != 0 {
			return fmt.Errorf("invalid receipt for round #%d", r.RoundSlot)
		}
	}
	return nil
}

// Use the original wallet, page and proven completed subset on both immediate
// and delayed confirmation. Old receipts have a zero mask and prove no rows.
func (e *Engine) completeClaimRows(ctx context.Context, wid, cluster, kind, sig string) error {
	if sig == "" {
		return nil
	}
	var column string
	switch kind {
	case "claim_sol":
		column = "sol_claimed"
	case "claim_sat":
		column = "sat_claimed"
	case "claim_btc":
		column = "btc_claimed"
	default:
		return nil
	}
	_, err := e.db.ExecContext(ctx, `UPDATE mining_entries AS m SET `+column+`=1 FROM mining_entries AS c
 WHERE c.wallet_id=? AND c.cluster=? AND c.kind=? AND c.tx_signature=? AND c.status!='failed'
 AND m.kind='commit' AND m.status='confirmed' AND m.wallet_id=c.wallet_id AND m.cluster=c.cluster
 AND m.round_slot=c.round_slot AND m.shard_id=c.shard_id AND m.page=c.page AND m.entry_row BETWEEN 0 AND 7
 AND (c.claim_complete_mask & (1 << m.entry_row)) != 0 AND m.`+column+`=0`, wid, cluster, kind, sig)
	return err
}
