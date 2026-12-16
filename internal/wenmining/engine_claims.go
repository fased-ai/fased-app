package wenmining

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func (e *Engine) ListClaimableItems(ctx context.Context, walletID string) ([]ClaimableRoundItem, error) {
	return e.ListClaimableItemsForCluster(ctx, "devnet", walletID)
}

func (e *Engine) ListClaimableItemsForCluster(ctx context.Context, cluster, walletID string) ([]ClaimableRoundItem, error) {
	return e.listRoundItemsForCluster(ctx, cluster, walletID, false)
}

func (e *Engine) ListSettledItemsForCluster(ctx context.Context, cluster, walletID string) ([]ClaimableRoundItem, error) {
	return e.listRoundItemsForCluster(ctx, cluster, walletID, true)
}

// computeClaimEscapeFlags mirrors on-chain Lean V1 claims.rs escape & partial-dual-escape rules.
func computeClaimEscapeFlags(snap rpcSnapshot, rk onchain.WENMiningRoundAccount, nowSec int64) (solEscape, partialDualEscape bool) {
	// - Freeze grace window is round_start + 720 (600s round + 120s reveal) + 86_400 (24h).
	// - Frozen miner_btc_vault unlocks sol_escape only when miner_btc_total == 0 or grace elapsed,
	//   and strictly disables partial_dual_escape (!miner_btc_vault_frozen required).
	freezeGraceElapsed := (snap.Runtime != nil && snap.Runtime.Phase == 3) || (rk.Start > 0 && nowSec >= rk.Start+720+86_400)
	frozenVaultEscape := snap.MinerBTCVaultFrozen && (rk.MinerBtcTotal == 0 || freezeGraceElapsed)
	allocWeightPos := rk.MinerBtcAllocatedWeight != nil && rk.MinerBtcAllocatedWeight.Sign() > 0
	timeoutOrDustEscape := rk.MinerBtcRemaining > 0 && rk.MinerBtcTotal == 0 && (freezeGraceElapsed || frozenVaultEscape || rk.MinerBtcRemaining < 10_000_000)
	solEscape = frozenVaultEscape || (rk.MinerBtcTotal == 0 && rk.MinerBtcRemaining > 0 && allocWeightPos) || timeoutOrDustEscape
	partialDualEscape = !solEscape && !snap.MinerBTCVaultFrozen && rk.MinerBtcTotal > 0 && rk.MinerBtcRemaining > 0 && (freezeGraceElapsed || allocWeightPos)
	return solEscape, partialDualEscape
}

func weightedShareU64(pool uint64, weight, totalWeight *big.Int) uint64 {
	if pool == 0 || weight == nil || totalWeight == nil || weight.Sign() <= 0 || totalWeight.Sign() <= 0 {
		return 0
	}
	num := new(big.Int).Mul(new(big.Int).SetUint64(pool), weight)
	q := new(big.Int).Div(num, totalWeight)
	if !q.IsUint64() {
		return pool
	}
	return q.Uint64()
}

func selectRoundItemsCopy(entry cachedRoundItems, includeClaimed bool) []ClaimableRoundItem {
	src := entry.claimableItems
	if includeClaimed {
		src = entry.allItems
	}
	cp := make([]ClaimableRoundItem, len(src))
	copy(cp, src)
	return cp
}

func (e *Engine) listRoundItemsForCluster(ctx context.Context, cluster, walletID string, includeClaimed bool) ([]ClaimableRoundItem, error) {
	c := normalizeCluster(cluster)
	wid := strings.TrimSpace(walletID)
	nowSec := e.now().UTC().Unix()
	cacheKey := c + ":" + wid
	if !e.fixture {
		e.cacheMu.RLock()
		hit, ok := e.roundItemsCache[cacheKey]
		e.cacheMu.RUnlock()
		if ok && nowSec >= hit.fetchedAt && nowSec-hit.fetchedAt < roundItemsCacheTTLSec {
			return selectRoundItemsCopy(hit, includeClaimed), nil
		}
		entry, err := e.roundItemsFlight.Do(cacheKey, func() (cachedRoundItems, error) {
			nowInner := e.now().UTC().Unix()
			e.cacheMu.RLock()
			if innerHit, ok := e.roundItemsCache[cacheKey]; ok && nowInner >= innerHit.fetchedAt && nowInner-innerHit.fetchedAt < roundItemsCacheTTLSec {
				e.cacheMu.RUnlock()
				return innerHit, nil
			}
			e.cacheMu.RUnlock()
			allItems, claimableItems, err := e.listRoundItemsForClusterUncached(ctx, c, wid)
			if err != nil {
				return cachedRoundItems{}, err
			}
			res := cachedRoundItems{
				fetchedAt:      e.now().UTC().Unix(),
				cluster:        c,
				walletID:       wid,
				allItems:       allItems,
				claimableItems: claimableItems,
			}
			e.cacheMu.Lock()
			if len(e.roundItemsCache) > 128 {
				clear(e.roundItemsCache)
			}
			e.roundItemsCache[cacheKey] = res
			e.cacheMu.Unlock()
			return res, nil
		})
		if err != nil {
			return nil, err
		}
		return selectRoundItemsCopy(entry, includeClaimed), nil
	}
	allItems, claimableItems, err := e.listRoundItemsForClusterUncached(ctx, c, wid)
	if err != nil {
		return nil, err
	}
	if includeClaimed {
		return allItems, nil
	}
	return claimableItems, nil
}

const settledBootstrapEntryTTLSec int64 = 6 * 3600

type cachedSettledBootstrapEntry struct {
	selection         uint8
	winningRange      int
	exact             bool
	revealed          bool
	amountLamports    uint64
	solLamports       uint64
	satAwardedAtoms   uint64
	satClaimedAtoms   uint64
	btcAwardedAtoms   uint64
	escapeSolLamports uint64
	nonce             uint64
	sessionRef        uint64
	returnToBudget    bool
	hasLPContribution bool
	lpReclaimed       bool
}

func (e *Engine) loadSettledBootstrapEntries(ctx context.Context, c, progID, ledgerID, walletID string, nowSec int64) map[string]cachedSettledBootstrapEntry {
	if e.db == nil || walletID == "" || progID == "" || ledgerID == "" {
		return nil
	}
	minUpdated := nowSec - settledBootstrapEntryTTLSec
	rows, err := e.db.QueryContext(ctx, `
SELECT round_slot, shard_id, page, entry_row, selection, winning_range, exact, revealed,
       amount_lamports, sol_lamports, sat_awarded_atoms, sat_claimed_atoms, btc_awarded_atoms,
       escape_sol_lamports, nonce, session_ref, return_to_budget, has_lp_contribution, lp_reclaimed
FROM mining_settled_entries
WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND wallet_id = ? AND is_bootstrap = 1 AND updated_at > ?`,
		c, progID, ledgerID, walletID, minUpdated,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := make(map[string]cachedSettledBootstrapEntry)
	for rows.Next() {
		var slot uint64
		var shard uint8
		var pg uint32
		var rowIdx uint8
		var sel uint8
		var winR, ex, rev, retB, hasLP, lpRec int
		var amt, solL, satA, satC, btcA, escL, nonce, sessRef uint64
		if rows.Scan(&slot, &shard, &pg, &rowIdx, &sel, &winR, &ex, &rev,
			&amt, &solL, &satA, &satC, &btcA, &escL, &nonce, &sessRef, &retB, &hasLP, &lpRec) != nil {
			continue
		}
		k := fmt.Sprintf("%d:%d:%d:%d", slot, shard, pg, rowIdx)
		out[k] = cachedSettledBootstrapEntry{
			selection:         sel,
			winningRange:      winR,
			exact:             ex == 1,
			revealed:          rev == 1,
			amountLamports:    amt,
			solLamports:       solL,
			satAwardedAtoms:   satA,
			satClaimedAtoms:   satC,
			btcAwardedAtoms:   btcA,
			escapeSolLamports: escL,
			nonce:             nonce,
			sessionRef:        sessRef,
			returnToBudget:    retB == 1,
			hasLPContribution: hasLP == 1,
			lpReclaimed:       lpRec == 1,
		}
	}
	return out
}

func (e *Engine) upsertSettledBootstrapEntry(ctx context.Context, c, progID, ledgerID, walletID string, slot uint64, shard uint8, pg uint32, rowIdx uint8, se cachedSettledBootstrapEntry, nowSec int64) {
	if e.db == nil || walletID == "" || progID == "" || ledgerID == "" {
		return
	}
	b2i := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	_, _ = e.db.ExecContext(ctx, `
INSERT INTO mining_settled_entries (
	cluster, program_id, ledger_id, wallet_id, round_slot, shard_id, page, entry_row,
	selection, winning_range, exact, revealed, is_bootstrap,
	amount_lamports, sol_lamports, sat_awarded_atoms, sat_claimed_atoms, btc_awarded_atoms,
	escape_sol_lamports, nonce, session_ref, return_to_budget, has_lp_contribution, lp_reclaimed, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(cluster, program_id, ledger_id, wallet_id, round_slot, shard_id, page, entry_row) DO UPDATE SET
	selection = excluded.selection,
	winning_range = excluded.winning_range,
	exact = excluded.exact,
	revealed = excluded.revealed,
	amount_lamports = excluded.amount_lamports,
	sol_lamports = excluded.sol_lamports,
	sat_awarded_atoms = excluded.sat_awarded_atoms,
	sat_claimed_atoms = excluded.sat_claimed_atoms,
	btc_awarded_atoms = excluded.btc_awarded_atoms,
	escape_sol_lamports = excluded.escape_sol_lamports,
	nonce = excluded.nonce,
	session_ref = excluded.session_ref,
	return_to_budget = excluded.return_to_budget,
	has_lp_contribution = excluded.has_lp_contribution,
	lp_reclaimed = excluded.lp_reclaimed,
	updated_at = excluded.updated_at`,
		c, progID, ledgerID, walletID, int64(slot), int(shard), int(pg), int(rowIdx),
		int(se.selection), se.winningRange, b2i(se.exact), b2i(se.revealed),
		int64(se.amountLamports), int64(se.solLamports), int64(se.satAwardedAtoms), int64(se.satClaimedAtoms), int64(se.btcAwardedAtoms),
		int64(se.escapeSolLamports), int64(se.nonce), int64(se.sessionRef), b2i(se.returnToBudget), b2i(se.hasLPContribution), b2i(se.lpReclaimed), nowSec,
	)
}

func (e *Engine) deleteSettledBootstrapEntry(ctx context.Context, c, walletID string, slot uint64, shard uint8, pg uint32, rowIdx uint8) {
	if e.db == nil || walletID == "" {
		return
	}
	_, _ = e.db.ExecContext(ctx, `
DELETE FROM mining_settled_entries
WHERE cluster = ? AND wallet_id = ? AND round_slot = ? AND shard_id = ? AND page = ? AND entry_row = ?`,
		c, walletID, int64(slot), int(shard), int(pg), int(rowIdx),
	)
}

func (e *Engine) listRoundItemsForClusterUncached(ctx context.Context, c, walletID string) (allOut []ClaimableRoundItem, claimableOut []ClaimableRoundItem, retErr error) {
	query := `SELECT round_slot, shard_id, page, entry_row, nonce, COALESCE(selection, 2), amount_sol, revealed, sol_claimed, sat_claimed, btc_claimed, nonce_closed FROM mining_entries WHERE kind = 'commit' AND cluster = ? AND COALESCE(status, '') != 'failed'`
	args := []any{c}
	if clean := strings.TrimSpace(walletID); clean != "" {
		query += ` AND wallet_id = ?`
		args = append(args, clean)
	}
	query += ` ORDER BY round_slot DESC LIMIT 500`
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	type localCommitRow struct {
		slot       uint64
		shardID    uint8
		page       uint32
		entryRow   uint8
		nonce      uint64
		selection  uint8
		amountSOL  float64
		revealed   bool
		solClaimed bool
		satClaimed bool
		btcClaimed bool
		nonceClose bool
		discovered bool
	}
	var locals []localCommitRow
	localKeys := make(map[string]bool)
	localSlots := make(map[uint64]bool)
	for rows.Next() {
		var r localCommitRow
		var rev, solC, satC, btcC, nc int
		if err := rows.Scan(&r.slot, &r.shardID, &r.page, &r.entryRow, &r.nonce, &r.selection, &r.amountSOL, &rev, &solC, &satC, &btcC, &nc); err != nil {
			return nil, nil, err
		}
		r.revealed = rev == 1
		r.solClaimed = solC == 1
		r.satClaimed = satC == 1
		r.btcClaimed = btcC == 1
		r.nonceClose = nc == 1
		locals = append(locals, r)
		localSlots[r.slot] = true
		localKeys[fmt.Sprintf("%d:%d:%d:%d", r.slot, r.shardID, r.page, r.entryRow)] = true
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	if e.fixture {
		allOut = make([]ClaimableRoundItem, 0, len(locals))
		claimableOut = make([]ClaimableRoundItem, 0, len(locals))
		for _, r := range locals {
			mask := uint8(1 << (r.entryRow % 8))
			lamports := uint64(r.amountSOL * 0.90 * 1e9)
			satAwarded := uint64(r.amountSOL * 200.0 * 1e9)
			var satRemaining, satClaimedAmt uint64
			if r.satClaimed {
				satClaimedAmt = satAwarded
			} else {
				satRemaining = satAwarded
			}
			btcAwarded := uint64(r.amountSOL * 1200.0)
			var btcRemaining uint64
			if !r.btcClaimed {
				btcRemaining = btcAwarded
			}
			win := uint8(r.slot % 5)
			exact := r.selection == win
			if exact {
				lamports = uint64(r.amountSOL * 0.995 * 1e9)
			}
			winCopy := win
			item := ClaimableRoundItem{
				RoundSlot:       r.slot,
				ShardID:         r.shardID,
				Page:            r.page,
				EntryRow:        r.entryRow,
				EntriesMask:     mask,
				Selection:       r.selection,
				SelectionCod:    BucketCodes[r.selection%5],
				SolLamports:     lamports,
				SatAtoms:        satRemaining,
				VestedAtoms:     satRemaining,
				SatAwardedAtoms: satAwarded,
				SatClaimedAtoms: satClaimedAmt,
				BtcAtoms:        btcRemaining,
				BtcAwardedAtoms: btcAwarded,
				SolClaimed:      r.solClaimed,
				BtcClaimed:      r.btcClaimed,
				StakedSOL:       r.amountSOL,
				Nonce:           r.nonce,
				Revealed:        r.revealed,
				NonceClosed:     r.nonceClose,
				Exact:           exact,
				WinningRange:    &winCopy,
				IsBootstrap:     true,
			}
			allOut = append(allOut, item)
			if !(r.solClaimed && r.satClaimed && r.btcClaimed && r.nonceClose) {
				claimableOut = append(claimableOut, item)
			}
		}
		return allOut, claimableOut, nil
	}

	pub := e.resolveWalletPublicKey(ctx, walletID)
	if pub == "" {
		return []ClaimableRoundItem{}, []ClaimableRoundItem{}, nil
	}
	bind := e.resolveClusterBinding(ctx, c)
	nowSec := e.now().UTC().Unix()
	snap := e.readSnapshot(ctx, c, walletID)

	roundSet := make(map[uint64]string)
	pageSet := make(map[string]string)
	var fetchAddrs []string
	addAddr := func(a string) {
		if a != "" {
			fetchAddrs = append(fetchAddrs, a)
		}
	}
	pageKey := func(slot uint64, shard uint8, pg uint32) string {
		return fmt.Sprintf("%d:%d:%d", slot, shard, pg)
	}
	tombPrefix := c + ":" + bind.ProgramID + ":" + bind.LedgerID + ":"
	discPrefix := tombPrefix + pub + ":"
	hasTombstone := func(slot uint64) bool {
		e.cacheMu.RLock()
		ok := e.nilSlotTombstones[tombPrefix+strconv.FormatUint(slot, 10)]
		e.cacheMu.RUnlock()
		return ok
	}
	hasEmptyDiscovery := func(slot uint64) bool {
		e.cacheMu.RLock()
		ok := e.emptyDiscoverySlots[discPrefix+strconv.FormatUint(slot, 10)]
		e.cacheMu.RUnlock()
		return ok
	}
	cleanWalletID := strings.TrimSpace(walletID)
	isWindDownGlobal := snap.Runtime != nil && snap.Runtime.Phase == 3
	var settledBootstrap map[string]cachedSettledBootstrapEntry
	if snap.Runtime != nil && cleanWalletID != "" && bind.ProgramID != "" && bind.LedgerID != "" {
		settledBootstrap = e.loadSettledBootstrapEntries(ctx, c, bind.ProgramID, bind.LedgerID, cleanWalletID, nowSec)
	}
	type localCachedBootstrap struct {
		row   localCommitRow
		entry cachedSettledBootstrapEntry
	}
	alreadyClaimed := make([]localCommitRow, 0)
	cachedBootstrap := make([]localCachedBootstrap, 0)
	pendingRPC := make([]localCommitRow, 0, len(locals))
	var recovered map[nonceGroup]bool
	for _, r := range locals {
		// Keep historical repair away from the keeper's time-sensitive reveal window.
		if snap.EndsAt-nowSec <= 90 {
			break
		}
		if r.revealed && r.solClaimed && r.satClaimed && !r.nonceClose && r.nonce > 0 && r.slot+1 < snap.RoundSlot {
			recovered = e.reconcileSettledNonces(ctx, bind, cleanWalletID, pub, snap.RoundSlot, nowSec)
			break
		}
	}
	for _, r := range locals {
		if recovered[nonceGroup{r.slot, r.nonce / 64}] && r.revealed && r.solClaimed && r.satClaimed && r.nonce > 0 {
			r.nonceClose = true
		}
		if (r.solClaimed && r.satClaimed && r.btcClaimed && r.nonceClose) || hasTombstone(r.slot) {
			alreadyClaimed = append(alreadyClaimed, r)
			continue
		}
		if r.solClaimed && r.btcClaimed && r.nonceClose && !r.satClaimed && len(settledBootstrap) > 0 {
			rk := fmt.Sprintf("%d:%d:%d:%d", r.slot, r.shardID, r.page, r.entryRow)
			if se, ok := settledBootstrap[rk]; ok && se.satAwardedAtoms > se.satClaimedAtoms && !(isWindDownGlobal && se.hasLPContribution && !se.lpReclaimed) {
				cachedBootstrap = append(cachedBootstrap, localCachedBootstrap{row: r, entry: se})
				continue
			}
		}
		pendingRPC = append(pendingRPC, r)
	}

	// Sovereign on-chain discovery for imported / restored / web-committed wallets:
	// inspect recent or ledger-indexed candidate slots not already present in local mining_entries.
	// Pre-seed already-fetched Round & LiveRaceRound (slot-1) so unsettled rounds skip redundant RPC fetches.
	roundsBySlot := make(map[uint64]onchain.WENMiningRoundAccount, len(locals)+2)
	if snap.Round != nil && snap.Round.Slot > 0 {
		roundsBySlot[snap.Round.Slot] = *snap.Round
	}
	if snap.LiveRaceRound != nil && snap.LiveRaceRound.Slot > 0 {
		roundsBySlot[snap.LiveRaceRound.Slot] = *snap.LiveRaceRound
	}
	pagesByKey := make(map[string]onchain.WENMiningPageAccount, len(locals))
	if bind.Enabled && bind.ProgramID != "" && bind.LedgerID != "" {
		candSlots := make([]uint64, 0, 12)
		candSeen := make(map[uint64]bool)
		addCand := func(slot uint64) {
			if slot == 0 || localSlots[slot] || candSeen[slot] || hasTombstone(slot) || hasEmptyDiscovery(slot) || len(candSlots) >= 12 {
				return
			}
			candSeen[slot] = true
			candSlots = append(candSlots, slot)
		}
		// 1. Wallet ledger entries previously indexed for this wallet.
		if wlRows, wlErr := e.db.QueryContext(ctx, `SELECT round_slot FROM mining_wallet_ledger WHERE cluster = ? AND wallet_pubkey = ? ORDER BY round_slot DESC LIMIT 12`, c, pub); wlErr == nil {
			for wlRows.Next() {
				var sInt int64
				if wlRows.Scan(&sInt) == nil && sInt > 0 {
					addCand(uint64(sInt))
				}
			}
			_ = wlRows.Close()
		}
		// 2. Any cached protocol-stats rounds mentioning pub (0 extra HTTP).
		idxKey := c + ":" + bind.ProgramID + ":" + bind.LedgerID
		e.cacheMu.RLock()
		idxHit := e.indexerCache[idxKey]
		e.cacheMu.RUnlock()
		if idxHit.payload != nil {
			for _, pr := range idxHit.payload.RecentRounds {
				for _, m := range pr.Miners {
					if m.Wallet == pub && pr.RoundSlot > 0 {
						addCand(uint64(pr.RoundSlot))
						break
					}
				}
			}
		}
		// 3. Last 4 settled window slots so commits placed in WEN web show up immediately.
		floor := e.clusterSlotFloorValue(c)
		for back := uint64(1); back <= 4 && snap.RoundSlot > back; back++ {
			if c == "devnet" && snap.ProgramID == bind.ProgramID && snap.LedgerID == bind.LedgerID && snap.skipEmptyProbe(back, nowSec, floor) {
				continue
			}
			addCand(snap.RoundSlot - back)
		}

		if len(candSlots) > 0 {
			candAddrBySlot := make(map[uint64]string, len(candSlots))
			candValidSlots := make([]uint64, 0, len(candSlots))
			candFetchAddrs := make([]string, 0, len(candSlots))
			candFetchSlots := make([]uint64, 0, len(candSlots))
			for _, s := range candSlots {
				rkAddr, rkErr := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, s)
				if rkErr != nil || rkAddr == "" {
					continue
				}
				candAddrBySlot[s] = rkAddr
				candValidSlots = append(candValidSlots, s)
				if _, preloaded := roundsBySlot[s]; preloaded {
					continue
				}
				candFetchAddrs = append(candFetchAddrs, rkAddr)
				candFetchSlots = append(candFetchSlots, s)
			}
			fetchOK := true
			var emptyReclaimed []uint64
			if len(candFetchAddrs) > 0 {
				if rkRaws, _, _, rkErr := e.fetchAccounts(ctx, c, walletID, candFetchAddrs); rkErr == nil {
					for idx, s := range candFetchSlots {
						raw := []byte(nil)
						if idx < len(rkRaws) {
							raw = rkRaws[idx]
						}
						if len(raw) != onchain.WENMiningSpaceRound {
							if snap.RoundSlot > 2 && s+2 < snap.RoundSlot {
								emptyReclaimed = append(emptyReclaimed, s)
							}
							continue
						}
						if rk, dErr := onchain.DecodeWENMiningRound(raw); dErr == nil {
							roundsBySlot[s] = rk
						}
					}
				} else {
					fetchOK = false
				}
			}
			if fetchOK && len(candValidSlots) > 0 {
				type pageRef struct {
					slot  uint64
					shard uint8
					page  uint32
					addr  string
				}
				var pageRefs []pageRef
				for _, s := range candValidSlots {
					rk, ok := roundsBySlot[s]
					if !ok || rk.Stage < 3 || rk.Count == 0 {
						continue
					}
					rkAddr := candAddrBySlot[s]
					if rk.ShardCount > 0 {
						maxSh := min(int(rk.ShardCount), onchain.WENMiningMaxShards)
						for sh := 0; sh < maxSh && len(pageRefs) < 48; sh++ {
							if rk.ActiveShardsMask != 0 && (rk.ActiveShardsMask&(1<<sh)) == 0 {
								continue
							}
							for pg := uint32(0); pg < 2 && len(pageRefs) < 48; pg++ {
								if pAddr, pErr := onchain.WENMiningShardPagePDA(bind.ProgramID, rkAddr, uint8(sh), pg); pErr == nil && pAddr != "" {
									pageRefs = append(pageRefs, pageRef{slot: s, shard: uint8(sh), page: pg, addr: pAddr})
								}
							}
						}
					} else {
						pages := (rk.Count + uint32(onchain.WENMiningPageEntries) - 1) / uint32(onchain.WENMiningPageEntries)
						if pages == 0 {
							pages = 1
						}
						if pages > 16 {
							pages = 16
						}
						for pg := uint32(0); pg < pages && len(pageRefs) < 48; pg++ {
							if pAddr, pErr := onchain.WENMiningPagePDA(bind.ProgramID, rkAddr, pg); pErr == nil && pAddr != "" {
								pageRefs = append(pageRefs, pageRef{slot: s, shard: onchain.WENMiningUnshardedShardID, page: pg, addr: pAddr})
							}
						}
					}
				}
				if len(emptyReclaimed) > 0 {
					e.cacheMu.Lock()
					if len(e.nilSlotTombstones) > 2048 {
						clear(e.nilSlotTombstones)
					}
					for _, s := range emptyReclaimed {
						e.nilSlotTombstones[tombPrefix+strconv.FormatUint(s, 10)] = true
					}
					e.cacheMu.Unlock()
				}
				var emptyWalletSlots []uint64
				slotHasPages := make(map[uint64]bool)
				slotHadWalletEntry := make(map[uint64]bool)
				for _, pr := range pageRefs {
					slotHasPages[pr.slot] = true
				}
				if len(pageRefs) > 0 {
					pAddrs := make([]string, len(pageRefs))
					for i, pr := range pageRefs {
						pAddrs[i] = pr.addr
					}
					if pRaws, _, _, pErr := e.fetchAccounts(ctx, c, walletID, pAddrs); pErr == nil {
						for i, pr := range pageRefs {
							if i >= len(pRaws) || len(pRaws[i]) != onchain.WENMiningSpacePage {
								continue
							}
							pgAcc, dErr := onchain.DecodeWENMiningPage(pRaws[i])
							if dErr != nil {
								continue
							}
							pk := pageKey(pr.slot, pr.shard, pr.page)
							pagesByKey[pk] = pgAcc
							for rowIdx, row := range pgAcc.Rows {
								if row.Owner != pub || row.Amount == 0 {
									continue
								}
								slotHadWalletEntry[pr.slot] = true
								k := fmt.Sprintf("%d:%d:%d:%d", pr.slot, pr.shard, pr.page, rowIdx)
								if localKeys[k] {
									continue
								}
								localKeys[k] = true
								sel := uint8(2)
								if row.Selection != nil && *row.Selection <= 4 {
									sel = *row.Selection
								}
								pendingRPC = append(pendingRPC, localCommitRow{
									slot:       pr.slot,
									shardID:    pr.shard,
									page:       pr.page,
									entryRow:   uint8(rowIdx),
									nonce:      row.Nonce,
									selection:  sel,
									amountSOL:  float64(row.Amount) / 1e9,
									revealed:   row.Selection != nil,
									solClaimed: row.SolClaimed,
									satClaimed: row.Sat > 0 && row.SatClaimedAmount >= row.Sat,
									btcClaimed: row.BtcClaimed,
									nonceClose: row.Nonce == 0,
									discovered: true,
								})
							}
						}
						for _, s := range candValidSlots {
							if rk, ok := roundsBySlot[s]; ok && rk.Stage >= 3 && (rk.Count == 0 || (slotHasPages[s] && !slotHadWalletEntry[s])) {
								emptyWalletSlots = append(emptyWalletSlots, s)
							}
						}
					}
				} else {
					for _, s := range candValidSlots {
						if rk, ok := roundsBySlot[s]; ok && rk.Stage >= 3 && rk.Count == 0 {
							emptyWalletSlots = append(emptyWalletSlots, s)
						}
					}
				}
				if len(emptyWalletSlots) > 0 {
					e.cacheMu.Lock()
					if len(e.emptyDiscoverySlots) > 4096 {
						clear(e.emptyDiscoverySlots)
					}
					for _, s := range emptyWalletSlots {
						e.emptyDiscoverySlots[discPrefix+strconv.FormatUint(s, 10)] = true
					}
					e.cacheMu.Unlock()
				}
			}
		}
	}

	for _, r := range pendingRPC {
		if r.discovered {
			continue
		}
		if rk, hasR := roundsBySlot[r.slot]; hasR && rk.Stage < 3 {
			continue
		}
		rkAddr, rkErr := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, r.slot)
		if rkErr != nil {
			continue
		}
		if _, hasR := roundsBySlot[r.slot]; !hasR {
			if _, ok := roundSet[r.slot]; !ok {
				roundSet[r.slot] = rkAddr
				addAddr(rkAddr)
			}
		}
		pk := pageKey(r.slot, r.shardID, r.page)
		if _, hasP := pagesByKey[pk]; !hasP {
			if _, ok := pageSet[pk]; !ok {
				var pAddr string
				var pErr error
				if r.shardID == onchain.WENMiningUnshardedShardID {
					pAddr, pErr = onchain.WENMiningPagePDA(bind.ProgramID, rkAddr, r.page)
				} else {
					pAddr, pErr = onchain.WENMiningShardPagePDA(bind.ProgramID, rkAddr, r.shardID, r.page)
				}
				if pErr == nil && pAddr != "" {
					pageSet[pk] = pAddr
					addAddr(pAddr)
				}
			}
		}
	}

	acctData := make(map[string][]byte, len(fetchAddrs))
	rpcFailed := false
	for start := 0; start < len(fetchAddrs); start += 100 {
		end := min(len(fetchAddrs), start+100)
		chunk := fetchAddrs[start:end]
		raws, _, _, fErr := e.fetchAccounts(ctx, c, walletID, chunk)
		if fErr != nil {
			rpcFailed = true
			continue
		}
		for i, a := range chunk {
			if i < len(raws) && len(raws[i]) > 0 {
				acctData[a] = raws[i]
			}
		}
	}

	var reclaimedSlots []uint64
	for slot, addr := range roundSet {
		if raw, ok := acctData[addr]; ok && len(raw) == onchain.WENMiningSpaceRound {
			if rk, dErr := onchain.DecodeWENMiningRound(raw); dErr == nil {
				roundsBySlot[slot] = rk
			}
		} else if !ok && !rpcFailed && snap.RoundSlot > 2 && slot+2 < snap.RoundSlot {
			reclaimedSlots = append(reclaimedSlots, slot)
		}
	}
	if len(reclaimedSlots) > 0 {
		e.cacheMu.Lock()
		if len(e.nilSlotTombstones) > 2048 {
			clear(e.nilSlotTombstones)
		}
		for _, slot := range reclaimedSlots {
			e.nilSlotTombstones[tombPrefix+strconv.FormatUint(slot, 10)] = true
		}
		e.cacheMu.Unlock()
	}
	// Apply newly retired slots on the cold read too, so a second read
	// cannot turn absent accounts into apparent claims.
	if len(reclaimedSlots) > 0 {
		retired := make(map[uint64]bool, len(reclaimedSlots))
		for _, slot := range reclaimedSlots {
			retired[slot] = true
		}
		for _, r := range pendingRPC {
			if retired[r.slot] {
				alreadyClaimed = append(alreadyClaimed, r)
			}
		}
	}
	sessionRefSet := make(map[uint64]string)
	for pk, addr := range pageSet {
		if raw, ok := acctData[addr]; ok && len(raw) == onchain.WENMiningSpacePage {
			if pg, dErr := onchain.DecodeWENMiningPage(raw); dErr == nil {
				pagesByKey[pk] = pg
			}
		}
	}
	for _, pg := range pagesByKey {
		for _, row := range pg.Rows {
			if row.Owner == pub && row.SessionRef != 0 {
				if _, seen := sessionRefSet[row.SessionRef]; !seen {
					if sAddr, sErr := onchain.WENMiningSessionPDA(bind.ProgramID, bind.LedgerID, pub, row.SessionRef); sErr == nil && sAddr != "" {
						sessionRefSet[row.SessionRef] = sAddr
					}
				}
			}
		}
	}
	sessionReturnByRef := make(map[uint64]bool, len(sessionRefSet))
	if len(sessionRefSet) > 0 {
		sessRefs := make([]uint64, 0, len(sessionRefSet))
		sessAddrs := make([]string, 0, len(sessionRefSet))
		for ref, addr := range sessionRefSet {
			sessRefs = append(sessRefs, ref)
			sessAddrs = append(sessAddrs, addr)
		}
		if raws, _, _, sErr := e.fetchAccountsChunked(ctx, c, walletID, sessAddrs); sErr == nil {
			for i, ref := range sessRefs {
				if i < len(raws) && len(raws[i]) == onchain.WENMiningSpaceSessionState {
					if st, dErr := onchain.DecodeWENMiningSessionState(raws[i]); dErr == nil {
						sessionReturnByRef[ref] = st.ReturnToBudget
					}
				}
			}
		}
	}

	allOut = make([]ClaimableRoundItem, 0, len(locals))
	claimableOut = make([]ClaimableRoundItem, 0, len(pendingRPC))
	if len(alreadyClaimed) > 0 {
		distinctSlotSet := make(map[uint64]struct{}, len(alreadyClaimed))
		distinctSlots := make([]uint64, 0, len(alreadyClaimed))
		for _, r := range alreadyClaimed {
			if _, seen := distinctSlotSet[r.slot]; !seen {
				distinctSlotSet[r.slot] = struct{}{}
				distinctSlots = append(distinctSlots, r.slot)
			}
		}
		// Query lightweight winning_range column ONLY for claimed slots (avoids decoding 2,000 Miners[] blobs).
		settledWinBySlot := e.lookupSettledWinningRangesBySlots(ctx, c, bind.ProgramID, bind.LedgerID, distinctSlots)
		type realizedClaimTotals struct {
			solLamports    uint64
			satAtoms       uint64
			btcAtoms       uint64
			escapeLamports uint64
		}
		byRowClaim := make(map[string]realizedClaimTotals)
		bySlotClaim := make(map[uint64]realizedClaimTotals)
		cQuery := `SELECT round_slot, shard_id, page, entry_row, sol_escape, kind, amount_sol, amount_sat, amount_btc FROM mining_entries WHERE cluster = ? AND kind IN ('claim_sol', 'claim_sat', 'claim_btc') AND status = 'confirmed'`
		cArgs := []any{c}
		if clean := strings.TrimSpace(walletID); clean != "" {
			cQuery += ` AND wallet_id = ?`
			cArgs = append(cArgs, clean)
		}
		if cRows, cErr := e.db.QueryContext(ctx, cQuery+` ORDER BY created_at DESC LIMIT 2000`, cArgs...); cErr == nil {
			for cRows.Next() {
				var sl uint64
				var sh uint8
				var pg uint32
				var rw uint8
				var esc int
				var kd string
				var aSol, aSat, aBtc float64
				if cRows.Scan(&sl, &sh, &pg, &rw, &esc, &kd, &aSol, &aSat, &aBtc) != nil {
					continue
				}
				k := fmt.Sprintf("%d:%d:%d:%d", sl, sh, pg, rw)
				rt := byRowClaim[k]
				st := bySlotClaim[sl]
				switch kd {
				case "claim_sol":
					l := uint64(math.Round(max(0, aSol) * 1e9))
					rt.solLamports += l
					st.solLamports += l
				case "claim_sat":
					a := uint64(math.Round(max(0, aSat) * 1e9))
					rt.satAtoms += a
					st.satAtoms += a
				case "claim_btc":
					b := uint64(math.Round(max(0, aBtc) * 1e8))
					rt.btcAtoms += b
					st.btcAtoms += b
					if esc == 1 || aSol > 0 {
						el := uint64(math.Round(max(0, aSol) * 1e9))
						rt.escapeLamports += el
						st.escapeLamports += el
					}
				}
				byRowClaim[k] = rt
				bySlotClaim[sl] = st
			}
			_ = cRows.Close()
		}
		slotCommitCount := make(map[uint64]int)
		for _, r := range locals {
			slotCommitCount[r.slot]++
		}
		// Only fetch Miners[] JSON for the sparse subset of slots lacking local claim rows.
		var fallbackSlots []uint64
		if pub != "" {
			fallbackSeen := make(map[uint64]struct{})
			for _, r := range alreadyClaimed {
				rowKey := fmt.Sprintf("%d:%d:%d:%d", r.slot, r.shardID, r.page, r.entryRow)
				// A miner total is a per-entry amount only for single-entry rounds.
				// Multiple entries use the bound wallet archive in Portfolio instead.
				if slotCommitCount[r.slot] != 1 {
					continue
				}
				rc, hasRow := byRowClaim[rowKey]
				if !hasRow && slotCommitCount[r.slot] <= 1 {
					if sc, ok := bySlotClaim[r.slot]; ok {
						rc = sc
					}
				}
				if rc.solLamports == 0 && rc.satAtoms == 0 && rc.btcAtoms == 0 && rc.escapeLamports == 0 {
					if _, seen := fallbackSeen[r.slot]; !seen {
						fallbackSeen[r.slot] = struct{}{}
						fallbackSlots = append(fallbackSlots, r.slot)
					}
				}
			}
		}
		var settledBySlot map[uint64]LeaderboardRound
		if len(fallbackSlots) > 0 {
			settledBySlot = e.lookupSettledRoundsBySlots(ctx, c, bind.ProgramID, bind.LedgerID, fallbackSlots)
		}
		for _, r := range alreadyClaimed {
			winPtr := settledWinBySlot[r.slot]
			exact := winPtr != nil && *winPtr == r.selection
			mask := uint8(1 << (r.entryRow % 8))
			rowKey := fmt.Sprintf("%d:%d:%d:%d", r.slot, r.shardID, r.page, r.entryRow)
			rc, hasRow := byRowClaim[rowKey]
			if !hasRow && slotCommitCount[r.slot] <= 1 {
				if sc, ok := bySlotClaim[r.slot]; ok {
					rc = sc
					hasRow = true
				}
			}
			solLamps := rc.solLamports
			satAwarded := rc.satAtoms
			btcAwarded := rc.btcAtoms
			escLamps := rc.escapeLamports
			if sr, hasSet := settledBySlot[r.slot]; hasSet && pub != "" && (solLamps == 0 && satAwarded == 0 && btcAwarded == 0 && escLamps == 0) {
				for _, m := range sr.Miners {
					if m.Address == pub && m.Entries == 1 && slotCommitCount[r.slot] == 1 && math.Round(r.amountSOL*1e9) == math.Round(m.CommittedSOL*1e9) {
						if m.ReturnedSOL > 0 {
							solLamps = uint64(math.Round(m.ReturnedSOL * 1e9))
						}
						if m.EarnedSAT > 0 {
							satAwarded = uint64(math.Round(m.EarnedSAT * 1e9))
						}
						if m.EarnedBTC > 0 {
							btcAwarded = uint64(math.Round(m.EarnedBTC * 1e8))
						}
						break
					}
				}
			}
			var satClaimedAtoms uint64
			if r.satClaimed && satAwarded > 0 {
				satClaimedAtoms = satAwarded
			}
			allOut = append(allOut, ClaimableRoundItem{
				HistoryOnly:       true,
				RoundSlot:         r.slot,
				ShardID:           r.shardID,
				Page:              r.page,
				EntryRow:          r.entryRow,
				EntriesMask:       mask,
				Selection:         r.selection,
				SelectionCod:      BucketCodes[r.selection%5],
				SolLamports:       solLamps,
				SatAwardedAtoms:   satAwarded,
				SatClaimedAtoms:   satClaimedAtoms,
				BtcAwardedAtoms:   btcAwarded,
				EscapeSolLamports: escLamps,
				SolClaimed:        r.solClaimed,
				BtcClaimed:        r.btcClaimed,
				StakedSOL:         r.amountSOL,
				Nonce:             r.nonce,
				Revealed:          r.revealed,
				NonceClosed:       r.nonceClose,
				Exact:             exact,
				WinningRange:      winPtr,
			})
		}
	}
	for _, cb := range cachedBootstrap {
		r := cb.row
		se := cb.entry
		satTotal := se.satAwardedAtoms - se.satClaimedAtoms
		vestedTotal := onchain.WENMiningVestedBootstrapSat(se.satAwardedAtoms, snap.Runtime.Phase, snap.Runtime.GraduatedAt, nowSec, snap.Runtime.VestingDuration, snap.Runtime.TGEBps)
		var vestedAtoms uint64
		if vestedTotal > se.satClaimedAtoms {
			vestedAtoms = vestedTotal - se.satClaimedAtoms
		}
		var winPtr *uint8
		if se.winningRange >= 0 && se.winningRange <= 4 {
			wCopy := uint8(se.winningRange)
			winPtr = &wCopy
		}
		item := ClaimableRoundItem{
			RoundSlot:         r.slot,
			ShardID:           r.shardID,
			Page:              r.page,
			EntryRow:          r.entryRow,
			EntriesMask:       uint8(1 << (r.entryRow % 8)),
			Selection:         se.selection,
			SelectionCod:      BucketCodes[se.selection%5],
			SolLamports:       se.solLamports,
			SatAtoms:          satTotal,
			VestedAtoms:       vestedAtoms,
			SatAwardedAtoms:   se.satAwardedAtoms,
			SatClaimedAtoms:   se.satClaimedAtoms,
			BtcAwardedAtoms:   se.btcAwardedAtoms,
			EscapeSolLamports: se.escapeSolLamports,
			SolClaimed:        true,
			BtcClaimed:        true,
			StakedSOL:         float64(se.amountLamports) / 1e9,
			Nonce:             se.nonce,
			Revealed:          se.revealed,
			NonceClosed:       true,
			Exact:             se.exact,
			WinningRange:      winPtr,
			IsBootstrap:       true,
			SessionRef:        se.sessionRef,
			ReturnToBudget:    se.returnToBudget,
			LpReclaimed:       se.lpReclaimed,
		}
		allOut = append(allOut, item)
		if vestedAtoms > 0 {
			claimableOut = append(claimableOut, item)
		}
	}
	for _, r := range pendingRPC {
		rk, hasRound := roundsBySlot[r.slot]
		if !hasRound || rk.Stage < 3 {
			continue
		}
		pg, hasPage := pagesByKey[pageKey(r.slot, r.shardID, r.page)]
		if !hasPage {
			continue
		}
		var matched *onchain.WENMiningPageRow
		var rowIdx uint8
		if int(r.entryRow) < len(pg.Rows) && pg.Rows[r.entryRow].Owner == pub && (r.nonce == 0 || pg.Rows[r.entryRow].Nonce == r.nonce) {
			matched = &pg.Rows[r.entryRow]
			rowIdx = r.entryRow
		} else {
			for j := range pg.Rows {
				if pg.Rows[j].Owner == pub && (r.nonce == 0 || pg.Rows[j].Nonce == r.nonce) {
					matched = &pg.Rows[j]
					rowIdx = uint8(j)
					break
				}
			}
		}
		if matched == nil {
			continue
		}
		solClaimed := matched.SolClaimed || r.solClaimed
		btcClaimed := matched.BtcClaimed || r.btcClaimed
		var satTotal uint64
		if matched.Sat > matched.SatClaimedAmount {
			satTotal = matched.Sat - matched.SatClaimedAmount
		}
		vestedAtoms := satTotal
		if rk.OriginalPhase == 0 && snap.Runtime != nil {
			vestedTotal := onchain.WENMiningVestedBootstrapSat(matched.Sat, snap.Runtime.Phase, snap.Runtime.GraduatedAt, nowSec, snap.Runtime.VestingDuration, snap.Runtime.TGEBps)
			if vestedTotal > matched.SatClaimedAmount {
				vestedAtoms = vestedTotal - matched.SatClaimedAmount
			} else {
				vestedAtoms = 0
			}
		}
		solEscape, partialDualEscape := computeClaimEscapeFlags(snap, rk, nowSec)

		entryWeight := new(big.Int).Mul(new(big.Int).SetUint64(matched.Amount), new(big.Int).SetUint64(uint64(matched.CreditPpm)))
		var btcAwarded uint64
		if !solEscape && !snap.MinerBTCVaultFrozen && (rk.MinerBtcRemaining == 0 || partialDualEscape) && rk.MinerBtcTotal > 0 && matched.CreditPpm > 0 {
			btcAwarded = weightedShareU64(rk.MinerBtcTotal, entryWeight, rk.CreditWeight)
		}
		var escapeSol uint64
		if (solEscape || partialDualEscape) && rk.MinerBtcRemaining > 0 && matched.CreditPpm > 0 {
			remainingWeight := new(big.Int)
			if rk.CreditWeight != nil {
				remainingWeight.Set(rk.CreditWeight)
			}
			if rk.MinerBtcAllocatedWeight != nil && rk.MinerBtcAllocatedWeight.Sign() > 0 {
				remainingWeight.Sub(remainingWeight, rk.MinerBtcAllocatedWeight)
			}
			if remainingWeight.Sign() > 0 {
				escapeSol = weightedShareU64(rk.MinerBtcRemaining, entryWeight, remainingWeight)
			}
		}
		var btcAtoms uint64
		var unclaimedEscapeSol uint64
		if !btcClaimed {
			btcAtoms = btcAwarded
			unclaimedEscapeSol = escapeSol
		}
		solLamps := matched.Principal + matched.StakingRefund
		solDone := solClaimed || solLamps == 0
		btcDone := btcClaimed || rk.OriginalPhase == 0 || matched.CreditPpm == 0 || (rk.MinerBtcRemaining == 0 && btcAwarded == 0 && escapeSol == 0)
		satDone := satTotal == 0
		nonceDone := r.nonceClose || matched.Nonce == 0
		// Persist proven terminal completion flags back to SQLite so future sweeps skip settled/bootstrap rows with 0 RPC.
		if !r.discovered && ((solDone && !r.solClaimed) || (satDone && !r.satClaimed) || (btcDone && !r.btcClaimed) || (nonceDone && !r.nonceClose)) {
			b2i := func(v bool) int {
				if v {
					return 1
				}
				return 0
			}
			_, _ = e.db.ExecContext(ctx, `
UPDATE mining_entries
SET sol_claimed = MAX(sol_claimed, ?),
    sat_claimed = MAX(sat_claimed, ?),
    btc_claimed = MAX(btc_claimed, ?),
    nonce_closed = MAX(nonce_closed, ?)
WHERE kind = 'commit' AND cluster = ? AND wallet_id = ? AND round_slot = ? AND shard_id = ? AND page = ? AND entry_row = ?`,
				b2i(solDone), b2i(satDone), b2i(btcDone), b2i(nonceDone),
				c, walletID, int64(r.slot), int(r.shardID), int(r.page), int(r.entryRow),
			)
		}
		isWindDown := snap.Runtime != nil && snap.Runtime.Phase == 3
		canReclaimLp := isWindDown && !matched.LpReclaimed && (matched.LPSolContribution > 0 || matched.LPSatContribution > 0)
		isClaimable := !(solDone && btcDone && vestedAtoms == 0 && nonceDone && !canReclaimLp)
		sel := r.selection
		if matched.Selection != nil && *matched.Selection <= 4 {
			sel = *matched.Selection
		}
		var winPtr *uint8
		if rk.Open != nil && rk.Close != nil && *rk.Open > 0 {
			inner := rk.RangeInnerBps
			outer := rk.RangeOuterBps
			if inner < 1 {
				inner = 5
			}
			if outer <= inner {
				outer = 20
			}
			if w, _, ok := onchain.WENMiningClassifyOpenClose(*rk.Open, *rk.Close, inner, outer); ok {
				wCopy := w
				winPtr = &wCopy
			}
		}
		var returnToBudget bool
		if matched.SessionRef != 0 {
			if rb, ok := sessionReturnByRef[matched.SessionRef]; ok {
				returnToBudget = rb
			} else {
				returnToBudget = true
			}
		}
		item := ClaimableRoundItem{
			RoundSlot:         r.slot,
			ShardID:           r.shardID,
			Page:              r.page,
			EntryRow:          rowIdx,
			EntriesMask:       uint8(1 << (rowIdx % 8)),
			Selection:         sel,
			SelectionCod:      BucketCodes[sel%5],
			SolLamports:       solLamps,
			SatAtoms:          satTotal,
			VestedAtoms:       vestedAtoms,
			SatAwardedAtoms:   matched.Sat,
			SatClaimedAtoms:   matched.SatClaimedAmount,
			BtcAtoms:          btcAtoms,
			BtcAwardedAtoms:   btcAwarded,
			SolClaimed:        solClaimed,
			BtcClaimed:        btcClaimed,
			StakedSOL:         float64(matched.Amount) / 1e9,
			Nonce:             matched.Nonce,
			SolEscape:         solEscape && entryWeight.Sign() > 0,
			PartialDualEscape: partialDualEscape && entryWeight.Sign() > 0,
			EscapeSolLamports: unclaimedEscapeSol,
			Revealed:          matched.Selection != nil,
			NonceClosed:       nonceDone,
			Exact:             matched.Exact,
			WinningRange:      winPtr,
			IsBootstrap:       rk.OriginalPhase == 0,
			SessionRef:        matched.SessionRef,
			ReturnToBudget:    returnToBudget,
			LpReclaimed:       matched.LpReclaimed,
			CanReclaimLp:      canReclaimLp,
		}
		if !r.discovered && cleanWalletID != "" && bind.ProgramID != "" && bind.LedgerID != "" {
			if solDone && btcDone && nonceDone && rk.OriginalPhase == 0 && satTotal > 0 {
				winR := -1
				if winPtr != nil {
					winR = int(*winPtr)
				}
				e.upsertSettledBootstrapEntry(ctx, c, bind.ProgramID, bind.LedgerID, cleanWalletID, r.slot, r.shardID, r.page, rowIdx, cachedSettledBootstrapEntry{
					selection:         sel,
					winningRange:      winR,
					exact:             matched.Exact,
					revealed:          matched.Selection != nil,
					amountLamports:    matched.Amount,
					solLamports:       solLamps,
					satAwardedAtoms:   matched.Sat,
					satClaimedAtoms:   matched.SatClaimedAmount,
					btcAwardedAtoms:   btcAwarded,
					escapeSolLamports: unclaimedEscapeSol,
					nonce:             matched.Nonce,
					sessionRef:        matched.SessionRef,
					returnToBudget:    returnToBudget,
					hasLPContribution: matched.LPSolContribution > 0 || matched.LPSatContribution > 0,
					lpReclaimed:       matched.LpReclaimed,
				}, nowSec)
			} else if satDone {
				e.deleteSettledBootstrapEntry(ctx, c, cleanWalletID, r.slot, r.shardID, r.page, rowIdx)
			}
		}
		allOut = append(allOut, item)
		if isClaimable {
			claimableOut = append(claimableOut, item)
		}
	}
	return allOut, claimableOut, nil
}

// A BTC claim may credit SOL, BTC or both. Bind the read to the signed
// claim and the paying wallet before using either balance change.
func confirmedBTCPayout(bind clusterBinding, req ClaimRequest, sig string, d custody.TxBalanceDeltas) (lamports, atoms uint64) {
	if !d.Confirmed || d.Err != "" || d.Slot == 0 || !d.OwnerFeePayer || sig == "" || d.Signature != sig {
		return 0, 0
	}
	if bind.BTCMint != "" && (!req.SolEscape || req.PartialDualEscape) {
		if amount := d.TokenDeltasByMint[bind.BTCMint]; amount > 0 {
			atoms = uint64(amount)
		}
	}
	if (!req.SolEscape && !req.PartialDualEscape) || (!req.PartialDualEscape && d.ATARentLamports != 0) {
		return 0, atoms
	}
	round, err := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, req.RoundSlot)
	if err == nil && round == d.SoleSOLSource {
		gross := d.SolDeltaLamports + int64(d.FeeLamports) + int64(d.ATARentLamports)
		if gross > 0 {
			lamports = uint64(gross)
		}
	}
	return lamports, atoms
}

// SubmitClaim prepares and executes an WEN mining SOL, SAT, or cbBTC claim transaction via Custody V2.
func (e *Engine) SubmitClaim(ctx context.Context, req ClaimRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	op := custody.MiningOpClaim
	kind := "claim_sol"
	useBatch := req.Batch || req.EntriesMask != 0
	switch strings.ToLower(strings.TrimSpace(req.Asset)) {
	case "sat":
		if useBatch {
			op = custody.MiningOpClaimSatBatch
		} else {
			op = custody.MiningOpClaimSat
		}
		kind = "claim_sat"
	case "btc", "cbbtc":
		if useBatch {
			op = custody.MiningOpClaimBtcBatch
		} else {
			op = custody.MiningOpClaimBtc
		}
		kind = "claim_btc"
	}
	mask := req.EntriesMask
	if mask == 0 {
		mask = uint8(1 << (req.EntryRow % 8))
	}
	// Snapshot claimable items BEFORE executing so post-claim cache invalidation or RPC lag never loses fallback amounts.
	preClaimItems := req.preClaimItems
	if len(preClaimItems) == 0 && !e.fixture {
		if items, lErr := e.ListClaimableItemsForCluster(ctx, c, req.WalletID); lErr == nil {
			preClaimItems = items
		}
	}
	claimDests := req.ClaimDests
	if len(claimDests) == 0 && op == custody.MiningOpClaim && len(preClaimItems) > 0 {
		for _, it := range preClaimItems {
			if it.RoundSlot == req.RoundSlot && it.ShardID == req.ShardID && it.Page == req.Page && (mask&(1<<(it.EntryRow&7))) != 0 && it.SessionRef != 0 {
				claimDests = append(claimDests, custody.WENMiningClaimDest{
					Row:            it.EntryRow,
					SessionRef:     it.SessionRef,
					ReturnToBudget: it.ReturnToBudget,
				})
			}
		}
	}
	var rev custody.WalletReview
	var err error
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err = e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
	} else {
		rev, err = e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   op,
			IsBotOrAuto: req.Autonomous,
			Venue:       "wen-mining",
			WENMining: &custody.WENMiningRequest{
				Cluster:           c,
				ProgramID:         bind.ProgramID,
				LedgerID:          bind.LedgerID,
				RoundSlot:         req.RoundSlot,
				ShardID:           req.ShardID,
				Page:              req.Page,
				EntryRow:          req.EntryRow,
				EntriesMask:       mask,
				ClaimDests:        claimDests,
				BtcMint:           bind.BTCMint,
				CreateATA:         req.CreateATA && (!req.SolEscape || req.PartialDualEscape),
				SolEscape:         req.SolEscape,
				PartialDualEscape: req.PartialDualEscape,
			},
		})
	}
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		if entry.TxSignature != "" {
			e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, 0, 0, 0, 0, false, false, kind, nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
		}
		return rev, nil, execErr
	}
	if !e.fixture && entry.State == custody.LedgerBroadcast {
		if rec, rErr := e.custody.ReconcileLedgerEntry(custody.WithMiningRPC(ctx, e.miningRPCGate), req.WalletID, entry.ID); rErr == nil {
			entry = rec
		}
	}
	if entry.State == custody.LedgerFailed {
		if kind == "claim_sat" {
			for row := uint8(0); row < 8; row++ {
				if mask&(1<<row) != 0 {
					e.deleteSettledBootstrapEntry(ctx, c, req.WalletID, req.RoundSlot, req.ShardID, req.Page, row)
				}
			}
		}
		e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, req.ShardID, req.Page, req.EntryRow, 0, false, req.SolEscape, kind, nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
		errMsg := strings.TrimSpace(entry.Error)
		if errMsg == "" {
			errMsg = entry.State
		}
		return rev, &entry, fmt.Errorf("claim transaction failed on-chain: %s", errMsg)
	}
	rowsMask := req.EntriesMask
	if rowsMask == 0 {
		rowsMask = uint8(1 << (req.EntryRow & 7))
	}
	var claimedSol, claimedSat, claimedBtc float64
	var matchedMask uint8
	fullyVestedRows := make(map[uint8]bool)
	partiallyVestedRows := make(map[uint8]bool)
	checkedSatVesting := false
	fallbackItems := preClaimItems
	if len(fallbackItems) == 0 {
		if items, cErr := e.ListClaimableItemsForCluster(ctx, c, req.WalletID); cErr == nil {
			fallbackItems = items
		}
	}
	for _, it := range fallbackItems {
		if it.RoundSlot != req.RoundSlot || it.ShardID != req.ShardID || it.Page != req.Page {
			continue
		}
		bit := uint8(1 << (it.EntryRow & 7))
		if rowsMask&bit == 0 {
			continue
		}
		matchedMask |= bit
		switch kind {
		case "claim_sol":
			claimedSol += float64(it.SolLamports) / 1e9
		case "claim_sat":
			checkedSatVesting = true
			vSat := float64(it.VestedAtoms) / 1e9
			if vSat <= 0 {
				vSat = float64(it.SatAtoms) / 1e9
			}
			claimedSat += vSat
			// Bootstrap SAT vests linearly over 30d; only mark sat_claimed=1 once all awarded SAT is vested.
			if it.SatAtoms <= it.VestedAtoms {
				fullyVestedRows[it.EntryRow] = true
			} else {
				partiallyVestedRows[it.EntryRow] = true
			}
		case "claim_btc":
			if e.fixture {
				claimedBtc += float64(it.BtcAtoms) / 1e8
				claimedSol += float64(it.EscapeSolLamports) / 1e9
			}
		}
	}
	// Principal and vested WENSAT are fixed per row. BTC uses cumulative
	// weights and a SOL fallback floors the batch once, not once per row.
	// Never treat the preview of either as a receipt.
	hasComputedPayout := matchedMask == rowsMask && ((kind == "claim_sol" && claimedSol > 0) ||
		(kind == "claim_sat" && claimedSat > 0))
	var fallbackOwner string
	var paidFallback uint64
	if !hasComputedPayout && !e.fixture && entry.State == custody.LedgerConfirmed && entry.TxSignature != "" {
		ownerPub := e.resolveWalletPublicKey(ctx, req.WalletID)
		if ownerPub != "" {
			if deltas, dErr := e.readTxBalanceDeltas(ctx, c, req.WalletID, entry.TxSignature, ownerPub); dErr == nil {
				if deltas.Err != "" {
					e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, req.ShardID, req.Page, req.EntryRow, 0, false, req.SolEscape, kind, nil, "", 0, 0, 0, "", entry.TxSignature, custody.LedgerFailed)
					return rev, &entry, fmt.Errorf("claim transaction failed on-chain: %s", deltas.Err)
				}
				if deltas.Slot > 0 {
					e.advanceClusterSlotFloor(c, deltas.Slot)
				}
				if kind == "claim_sol" {
					grossSolLamports := deltas.SolDeltaLamports + int64(deltas.FeeLamports) + int64(deltas.ATARentLamports)
					if grossSolLamports > 0 {
						claimedSol = float64(grossSolLamports) / 1e9
					}
				}
				if kind == "claim_sat" && bind.Mint != "" {
					if satDelta := deltas.TokenDeltasByMint[bind.Mint]; satDelta > 0 {
						claimedSat = float64(satDelta) / 1e9
					}
				}
				if kind == "claim_btc" {
					var paidAtoms uint64
					paidFallback, paidAtoms = confirmedBTCPayout(bind, req, entry.TxSignature, deltas)
					fallbackOwner = ownerPub
					claimedSol = float64(paidFallback) / 1e9
					claimedBtc = float64(paidAtoms) / 1e8
				}
			}
		}
	}
	completeMask := rowsMask
	if kind == "claim_sat" {
		for row := uint8(0); row < 8; row++ {
			if rowsMask&(1<<row) == 0 {
				continue
			}
			e.deleteSettledBootstrapEntry(ctx, c, req.WalletID, req.RoundSlot, req.ShardID, req.Page, row)
			if !fullyVestedRows[row] && (checkedSatVesting || partiallyVestedRows[row]) {
				completeMask &^= 1 << row
			}
		}
	}
	// A submitted batch can be pending for multiple sweeps. Keep the original
	// page and fully vested row mask, but never spend a pending receipt twice.
	_, saveErr := e.insertEntry(ctx, e.db, req.WalletID, c, req.RoundSlot, req.ShardID, req.Page, req.EntryRow, 0, false, req.SolEscape, kind, nil, "", claimedSol, claimedSat, claimedBtc, "", entry.TxSignature, entry.State, claimMetadata{req.Autonomous, completeMask})
	if saveErr != nil {
		return rev, &entry, fmt.Errorf("claim submitted, local receipt unavailable: %w", saveErr)
	}
	if entry.State == custody.LedgerConfirmed {
		if err := e.completeClaimRows(ctx, req.WalletID, c, kind, entry.TxSignature); err != nil {
			return rev, &entry, err
		}
	}
	if paidFallback > 0 && req.SolEscape && !req.PartialDualEscape {
		// The transaction has already succeeded. Missing settlement evidence
		// must never cause the keeper to resubmit it.
		_ = e.archiveSettlements(ctx, c, bind, req.WalletID, fallbackOwner, fallbackReceipt{req.RoundSlot, entry.TxSignature, paidFallback})
	}
	e.advanceClusterSlotFloorFromObserved(c)
	if !req.skipCacheInvalidate {
		e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
	}
	e.publish(MiningEvent{Event: "claim.submitted", Cluster: c, RoundSlot: req.RoundSlot})
	return rev, &entry, nil
}

// SubmitCloseNonce reclaims SOL rent from a settled round's nonce PDA via CloseNonce (Tag 18).
func (e *Engine) SubmitCloseNonce(ctx context.Context, req CloseNonceRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	var rev custody.WalletReview
	var err error
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err = e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
	} else {
		rev, err = e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   custody.MiningOpCloseNonce,
			IsBotOrAuto: req.Autonomous,
			Venue:       "wen-mining",
			WENMining: &custody.WENMiningRequest{
				Cluster:   c,
				ProgramID: bind.ProgramID,
				LedgerID:  bind.LedgerID,
				RoundSlot: req.RoundSlot,
				Nonce:     req.Nonce,
			},
		})
	}
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		if entry.TxSignature != "" {
			e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, 0, 0, 0, 0, false, false, "close_nonce", nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
		}
		return rev, nil, execErr
	}
	if !e.fixture && entry.State == custody.LedgerBroadcast {
		if rec, rErr := e.custody.ReconcileLedgerEntry(custody.WithMiningRPC(ctx, e.miningRPCGate), req.WalletID, entry.ID); rErr == nil {
			entry = rec
		}
	}
	if entry.State == custody.LedgerFailed {
		e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, 0, 0, 0, req.Nonce, false, false, "close_nonce", nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
		errMsg := strings.TrimSpace(entry.Error)
		if errMsg == "" {
			errMsg = entry.State
		}
		return rev, &entry, fmt.Errorf("close-nonce transaction failed on-chain: %s", errMsg)
	}
	// On-chain CloseNonce closes an entire 64-nonce group PDA (nonce / 64). Only mark closed after confirmation.
	if e.fixture || entry.State == custody.LedgerConfirmed {
		nonceGroup := int64(req.Nonce / 64)
		_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET nonce_closed = 1 WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND (nonce / 64) = ?`, req.WalletID, c, int64(req.RoundSlot), nonceGroup)
	}
	e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, 0, 0, 0, req.Nonce, false, false, "close_nonce", nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
	e.advanceClusterSlotFloorFromObserved(c)
	if !req.skipCacheInvalidate {
		e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
	}
	return rev, &entry, nil
}

// SubmitFallbackSettle advances Tier 2 stalled-round settlement strictly within custody's daily cap.
func (e *Engine) SubmitFallbackSettle(ctx context.Context, req FallbackSettleRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	rev, err := e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
		WalletID:    req.WalletID,
		Operation:   custody.MiningOpFallbackSettle,
		IsBotOrAuto: req.Autonomous,
		Venue:       "wen-mining",
		WENMining: &custody.WENMiningRequest{
			Cluster:             c,
			ProgramID:           bind.ProgramID,
			LedgerID:            bind.LedgerID,
			RoundSlot:           req.RoundSlot,
			FallbackStep:        req.FallbackStep,
			ShardID:             req.ShardID,
			ShardIDs:            req.ShardIDs,
			StartPage:           req.StartPage,
			PageCount:           uint8(req.PageCount),
			AddressLookupTables: req.AddressLookupTables,
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	return rev, &entry, nil
}

// SubmitOracleReports submits 1..3 oracle price-window reports for on-chain SubmitPriceWindow (Tag 8) verification.
func (e *Engine) SubmitOracleReports(ctx context.Context, req OracleSubmitRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	rev, err := e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
		WalletID:    req.WalletID,
		Operation:   custody.MiningOpSubmitPriceWindow,
		IsBotOrAuto: req.Autonomous,
		Venue:       "wen-mining",
		WENMining: &custody.WENMiningRequest{
			Cluster:          c,
			ProgramID:        bind.ProgramID,
			LedgerID:         bind.LedgerID,
			RoundSlot:        req.RoundSlot,
			OracleReports:    req.OracleReports,
			RuntimeRecorders: req.RuntimeRecorders,
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	return rev, &entry, nil
}

// SubmitOpenRound opens an upcoming or ready mining round via Custody RoleMining policy.
func (e *Engine) SubmitOpenRound(ctx context.Context, req OpenRoundRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	rev, err := e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
		WalletID:    req.WalletID,
		Operation:   custody.MiningOpOpenRound,
		IsBotOrAuto: req.Autonomous,
		Venue:       "wen-mining",
		WENMining: &custody.WENMiningRequest{
			Cluster:              c,
			ProgramID:            bind.ProgramID,
			LedgerID:             bind.LedgerID,
			RoundSlot:            req.RoundSlot,
			OpenShardCount:       req.ShardCount,
			OpenInnerBps:         req.InnerBps,
			OpenOuterBps:         req.OuterBps,
			GovernanceConfigAddr: req.GovernanceConfigAddr,
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	return rev, &entry, nil
}

// SubmitReclaimRent reclaims rent from settled rounds/shards/pages back to the rent payer.
func (e *Engine) SubmitReclaimRent(ctx context.Context, req ReclaimRentRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	rev, err := e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
		WalletID:    req.WalletID,
		Operation:   custody.MiningOpReclaimRent,
		IsBotOrAuto: req.Autonomous,
		Venue:       "wen-mining",
		WENMining: &custody.WENMiningRequest{
			Cluster:             c,
			ProgramID:           bind.ProgramID,
			LedgerID:            bind.LedgerID,
			RoundSlot:           req.RoundSlot,
			ReclaimAction:       req.Action,
			ShardID:             req.ShardID,
			ShardIDs:            req.ShardIDs,
			ReclaimPages:        req.Pages,
			ReclaimRentPayer:    req.RentPayer,
			AddressLookupTables: req.AddressLookupTables,
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if entry.TxSignature != "" {
		e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, req.ShardID, 0, 0, 0, false, false, "reclaim_rent", nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
	}
	if execErr != nil {
		return rev, nil, execErr
	}
	return rev, &entry, nil
}

// SubmitReclaimLp reclaims trapped bootstrap LP SOL/WENSAT during WindDown via ReclaimLp (Tag 17/45).
func (e *Engine) SubmitReclaimLp(ctx context.Context, req ClaimRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	var rev custody.WalletReview
	var err error
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err = e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
	} else {
		rev, err = e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   custody.MiningOpReclaimLp,
			IsBotOrAuto: req.Autonomous,
			Venue:       "wen-mining",
			WENMining: &custody.WENMiningRequest{
				Cluster:   c,
				ProgramID: bind.ProgramID,
				LedgerID:  bind.LedgerID,
				RoundSlot: req.RoundSlot,
				ShardID:   req.ShardID,
				Page:      req.Page,
				EntryRow:  req.EntryRow,
				CreateATA: req.CreateATA,
			},
		})
	}
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	e.deleteSettledBootstrapEntry(ctx, c, req.WalletID, req.RoundSlot, req.ShardID, req.Page, req.EntryRow)
	e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, req.ShardID, req.Page, req.EntryRow, 0, false, false, "reclaim_lp", nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
	e.advanceClusterSlotFloorFromObserved(c)
	e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
	e.publish(MiningEvent{Event: "claim.submitted", Cluster: c, RoundSlot: req.RoundSlot})
	return rev, &entry, nil
}

type coalescedClaimBatch struct {
	RoundSlot         uint64
	ShardID           uint8
	Page              uint32
	FirstEntryRow     uint8
	EntriesMask       uint8
	ClaimDests        []custody.WENMiningClaimDest
	SolEscape         bool
	PartialDualEscape bool
}

// coalesceClaimItemsByPage folds multiple claimable entries sharing the same (slot, shard, page, escape mode)
// into a single 8-bit EntriesMask batch transaction, cutting claim fees & RPC calls by up to 8x.
func coalesceClaimItemsByPage(items []ClaimableRoundItem, asset string) []coalescedClaimBatch {
	norm := strings.ToLower(strings.TrimSpace(asset))
	type batchKey struct {
		slot    uint64
		shard   uint8
		page    uint32
		solEsc  bool
		dualEsc bool
	}
	order := make([]batchKey, 0, len(items))
	byKey := make(map[batchKey]*coalescedClaimBatch, len(items))
	for _, it := range items {
		switch norm {
		case "sol":
			if it.SolClaimed || it.SolLamports == 0 {
				continue
			}
		case "sat":
			if it.VestedAtoms == 0 {
				continue
			}
		case "btc":
			if it.BtcClaimed || (it.BtcAtoms == 0 && it.EscapeSolLamports == 0) {
				continue
			}
		default:
			continue
		}
		solEsc := norm == "btc" && it.SolEscape
		dualEsc := norm == "btc" && it.PartialDualEscape
		k := batchKey{slot: it.RoundSlot, shard: it.ShardID, page: it.Page, solEsc: solEsc, dualEsc: dualEsc}
		mask := it.EntriesMask
		if mask == 0 {
			mask = uint8(1 << (it.EntryRow & 7))
		}
		var destEntry *custody.WENMiningClaimDest
		if norm == "sol" && it.SessionRef != 0 {
			destEntry = &custody.WENMiningClaimDest{
				Row:            it.EntryRow & 7,
				SessionRef:     it.SessionRef,
				ReturnToBudget: it.ReturnToBudget,
			}
		}
		if cur, ok := byKey[k]; ok {
			cur.EntriesMask |= mask
			if destEntry != nil {
				cur.ClaimDests = append(cur.ClaimDests, *destEntry)
			}
		} else {
			order = append(order, k)
			var dests []custody.WENMiningClaimDest
			if destEntry != nil {
				dests = []custody.WENMiningClaimDest{*destEntry}
			}
			byKey[k] = &coalescedClaimBatch{
				RoundSlot:         it.RoundSlot,
				ShardID:           it.ShardID,
				Page:              it.Page,
				FirstEntryRow:     it.EntryRow,
				EntriesMask:       mask,
				ClaimDests:        dests,
				SolEscape:         solEsc,
				PartialDualEscape: dualEsc,
			}
		}
	}
	out := make([]coalescedClaimBatch, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out
}

// SubmitClaimAll claims across claimable rounds for requested assets (default SOL, SAT, BTC),
// coalescing multiple rows on the same round/shard/page into single batch claim transactions.
func (e *Engine) SubmitClaimAll(ctx context.Context, req ClaimAllRequest) ([]custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	items, err := e.ListClaimableItemsForCluster(ctx, c, req.WalletID)
	if err != nil {
		return nil, err
	}
	if req.RoundSlot > 0 {
		filtered := make([]ClaimableRoundItem, 0, len(items))
		for _, it := range items {
			if it.RoundSlot == req.RoundSlot {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	assets := req.Assets
	if len(assets) == 0 {
		assets = []string{"sol", "sat", "btc"}
	}
	// Pre-check whether SAT/BTC ATAs already exist on-chain in 1 batch RPC call to avoid redundant CreateIdempotent costs.
	needCreateSatATA := true
	needCreateBtcATA := true
	if !e.fixture && e.custody != nil && strings.TrimSpace(req.WalletID) != "" {
		bind := e.resolveClusterBinding(ctx, c)
		if w, wErr := e.custody.GetWallet(ctx, req.WalletID); wErr == nil && strings.TrimSpace(w.PublicKey) != "" {
			var ataAddrs []string
			satIdx, btcIdx := -1, -1
			if bind.Mint != "" {
				if addr, aErr := onchain.WENMiningAssociatedTokenAddress(w.PublicKey, bind.Mint); aErr == nil && addr != "" {
					satIdx = len(ataAddrs)
					ataAddrs = append(ataAddrs, addr)
				}
			}
			if bind.BTCMint != "" {
				if addr, aErr := onchain.WENMiningAssociatedTokenAddress(w.PublicKey, bind.BTCMint); aErr == nil && addr != "" {
					btcIdx = len(ataAddrs)
					ataAddrs = append(ataAddrs, addr)
				}
			}
			if len(ataAddrs) > 0 {
				if raws, _, _, fErr := e.fetchAccounts(ctx, c, req.WalletID, ataAddrs); fErr == nil {
					if satIdx >= 0 && satIdx < len(raws) && len(raws[satIdx]) > 0 {
						needCreateSatATA = false
					}
					if btcIdx >= 0 && btcIdx < len(raws) && len(raws[btcIdx]) > 0 {
						needCreateBtcATA = false
					}
				}
			}
		}
	}
	var out []custody.LedgerEntry
	var errs []error
	claimedRoundTx := 0
	for _, a := range assets {
		norm := strings.ToLower(strings.TrimSpace(a))
		batches := coalesceClaimItemsByPage(items, norm)
		for _, b := range batches {
			createATA := (norm == "sat" && needCreateSatATA) || (norm == "btc" && needCreateBtcATA && (!b.SolEscape || b.PartialDualEscape))
			_, led, err := e.SubmitClaim(ctx, ClaimRequest{
				WalletID:            req.WalletID,
				Cluster:             c,
				Asset:               norm,
				RoundSlot:           b.RoundSlot,
				ShardID:             b.ShardID,
				Page:                b.Page,
				EntryRow:            b.FirstEntryRow,
				EntriesMask:         b.EntriesMask,
				ClaimDests:          b.ClaimDests,
				Batch:               true,
				SolEscape:           b.SolEscape,
				PartialDualEscape:   b.PartialDualEscape,
				CreateATA:           createATA,
				Autonomous:          req.Autonomous,
				TaskID:              req.TaskID,
				skipCacheInvalidate: true,
				preClaimItems:       items,
			})
			if err != nil {
				errs = append(errs, fmt.Errorf("%s round #%d: %w", norm, b.RoundSlot, err))
				continue
			}
			claimedRoundTx++
			if norm == "sat" && createATA {
				needCreateSatATA = false
			}
			if norm == "btc" && createATA {
				needCreateBtcATA = false
			}
			if led != nil {
				out = append(out, *led)
				if awaitingConfirmation(led) {
					e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
					return out, errors.Join(errs...)
				}
			}
		}
	}
	if claimedRoundTx > 0 {
		e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
	}
	if req.IncludeStaking {
		snap := e.readSnapshot(ctx, c, req.WalletID)
		var rtPhase uint8 = 1
		if snap.Runtime != nil {
			rtPhase = snap.Runtime.Phase
		}
		if computeClaimableStakingBtcAtomsForPhase(snap.Staking, snap.StakePos, e.chainNowUnix(), rtPhase) > 0 {
			_, stLed, sErr := e.submitStakingOpWithAuth(
				ctx,
				StakeActionRequest{WalletID: req.WalletID, Cluster: c, CreateATA: needCreateBtcATA},
				custody.MiningOpClaimStaking,
				"claim_staking",
				req.Autonomous,
				req.TaskID,
			)
			if sErr != nil {
				errs = append(errs, fmt.Errorf("staking btc claim: %w", sErr))
			} else if stLed != nil {
				out = append(out, *stLed)
			}
		}
	}
	return out, errors.Join(errs...)
}

func (e *Engine) SubmitStake(ctx context.Context, req StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOp(ctx, req, custody.MiningOpStake, "stake")
}

func (e *Engine) SubmitActivateStake(ctx context.Context, req StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOp(ctx, req, custody.MiningOpActivateStake, "activate_stake")
}

func (e *Engine) SubmitUnstake(ctx context.Context, req StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOp(ctx, req, custody.MiningOpUnstake, "unstake")
}

func (e *Engine) SubmitClaimStaking(ctx context.Context, req StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOp(ctx, req, custody.MiningOpClaimStaking, "claim_staking")
}

func (e *Engine) submitStakingOp(ctx context.Context, req StakeActionRequest, op, kind string) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOpWithAuth(ctx, req, op, kind, false, "")
}

func (e *Engine) submitStakingOpWithAuth(ctx context.Context, req StakeActionRequest, op, kind string, autonomous bool, taskID string) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	var atoms uint64
	if rawAtoms := strings.TrimSpace(req.AmountAtoms); rawAtoms != "" {
		parsed, pErr := strconv.ParseUint(rawAtoms, 10, 64)
		if pErr != nil || parsed == 0 {
			return custody.WalletReview{}, nil, errors.New("amountAtoms must be a positive base-10 integer")
		}
		atoms = parsed
		if req.AmountSAT <= 0 {
			req.AmountSAT = float64(atoms) / 1e9
		}
	} else {
		atoms = uint64(math.Round(req.AmountSAT * 1e9))
	}
	var rev custody.WalletReview
	var err error
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err = e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
	} else {
		rev, err = e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   op,
			IsBotOrAuto: autonomous,
			Venue:       "wen-mining",
			WENMining: &custody.WENMiningRequest{
				Cluster:        c,
				ProgramID:      bind.ProgramID,
				LedgerID:       bind.LedgerID,
				SatAmountAtoms: atoms,
				BtcMint:        bind.BTCMint,
				CreateATA:      req.CreateATA,
			},
		})
	}
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(autonomous, taskID))
	if execErr != nil {
		if entry.TxSignature != "" {
			e.recordEntry(ctx, req.WalletID, c, 0, 0, 0, 0, 0, false, false, kind, nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
		}
		return rev, nil, execErr
	}
	if autonomous && !e.fixture && entry.State == custody.LedgerBroadcast {
		if rec, err := e.custody.ReconcileLedgerEntry(custody.WithMiningRPC(ctx, e.miningRPCGate), req.WalletID, entry.ID); err == nil {
			entry = rec
		}
	}
	e.recordEntry(ctx, req.WalletID, c, 0, 0, 0, 0, 0, false, false, kind, nil, "", 0, req.AmountSAT, 0, "", entry.TxSignature, entry.State)
	if entry.State == custody.LedgerFailed {
		return rev, &entry, fmt.Errorf("staking transaction failed on-chain: %s", entry.Error)
	}
	e.advanceClusterSlotFloorFromObserved(c)
	e.invalidateRPCCacheScoped(c, req.WalletID, !autonomous)
	e.publish(MiningEvent{Event: "stake.updated", Cluster: c})
	return rev, &entry, nil
}
