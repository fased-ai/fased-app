package wenmining

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

func (e *Engine) CurrentRound(ctx context.Context, cluster string) RoundTelemetry {
	c := normalizeCluster(cluster)
	snap := e.readGlobalOnlySnapshot(ctx, c)
	return e.roundTelemetryFromSnapshot(ctx, c, snap)
}

func (e *Engine) roundTelemetryFromSnapshot(ctx context.Context, cluster string, snap rpcSnapshot) RoundTelemetry {
	c := normalizeCluster(cluster)
	now := e.chainNowUnix()
	prog, ledger := snap.ProgramID, snap.LedgerID
	if c == "devnet" {
		prog = nonEmptyStr(prog, custody.EffectiveDevnetProgramID())
		ledger = nonEmptyStr(ledger, custody.EffectiveDevnetLedgerID())
	}
	slot := snap.RoundSlot
	endsAt := snap.EndsAt
	rem := int64(0)
	phase := "commit"
	if snap.Source == "stopped" || snap.Source == "gated" {
		slot = 0
		endsAt = 0
		if snap.Source == "gated" {
			phase = "gated"
		} else {
			phase = "offline"
		}
	} else {
		if endsAt == 0 {
			slot, endsAt = deriveWENMiningSlot(now, snap.Runtime)
		}
		rem = max(0, endsAt-now)
		if rem <= 30 {
			if snap.Round != nil && snap.Round.Stage >= 3 {
				phase = "settled"
			} else if rem == 0 {
				phase = "settling"
			} else {
				phase = "observe"
			}
		} else if rem <= 60 {
			phase = "reveal"
		}
	}

	source := snap.Source
	if source == "" {
		source = "simulation"
	}

	openPrice := 0.0
	markPrice := 0.0
	moveBps := 0
	if e.fixture {
		openPrice = 94250.0
		markPrice = 94265.0
		moveBps = 2
	}
	if liveOpen, liveMark, liveBps, ok := e.liveBTCPrices(ctx); ok {
		openPrice = liveOpen
		markPrice = liveMark
		moveBps = liveBps
	}

	var crowdPool [5]float64
	modelProb := [5]float64{0.14, 0.22, 0.30, 0.21, 0.13}
	var totalPool float64
	var minerCount uint32
	innerBps := 5
	outerBps := 20
	var btcVaultSat uint64
	crowdHidden := !e.fixture
	if e.fixture {
		crowdPool = [5]float64{0.34, 0.58, 0.92, 0.64, 0.38}
		for _, p := range crowdPool {
			totalPool += p
		}
		minerCount = 18
		btcVaultSat = 125_000
	}

	if snap.Round != nil {
		// On-chain Round.ActiveStake is staked WENSAT atoms, NOT committed SOL!
		// Real committed SOL lives in AcceptedStake (summed across unmerged RoundShards)
		// or TotalStake once settlement scans complete (Stage >= 2).
		var poolLamports uint64
		if snap.Round.Stage >= 2 && snap.Round.TotalStake > 0 {
			poolLamports = snap.Round.TotalStake
			minerCount = snap.Round.Count
		} else {
			poolLamports = snap.Round.AcceptedStake
			minerCount = snap.Round.Count
			if snap.Round.ShardCount > 0 && len(snap.Shards) > 0 {
				for sid, sh := range snap.Shards {
					if sh == nil || sh.Merged {
						continue
					}
					if sid < 32 && (snap.Round.MergedShardsMask&(1<<sid)) != 0 {
						continue
					}
					poolLamports += sh.AcceptedStake
					minerCount += sh.Count
				}
			}
		}
		totalPool = float64(poolLamports) / 1e9
		if snap.Round.RangeInnerBps >= 4 {
			innerBps = int(snap.Round.RangeInnerBps)
		}
		if snap.Round.RangeOuterBps >= uint16(innerBps*2) {
			outerBps = int(snap.Round.RangeOuterBps)
		}
		if snap.Round.MinerBtcTotal > 0 {
			btcVaultSat = snap.Round.MinerBtcTotal
		}
	}

	bpfVerified := snap.ProgramLive && c == "devnet"
	deployedSHA := onchain.WENMiningDevnetELFSHA256
	if qa8.Enabled && prog == qa8.Program {
		deployedSHA = qa8.Digest
	} else if prog == onchain.WENMiningDevnetQAProgramID {
		bpfVerified = c == "devnet" && snap.qaVerified(e.now().UTC().Unix())
		deployedSHA = ""
		if bpfVerified {
			deployedSHA = onchain.WENMiningDevnetQAELFSHA256
		}
	} else if c == "mainnet-beta" {
		deployedSHA = "" // Mainnet proof belongs to the selected signer wallet.
	}

	var oracleThreshold, oracleOpenVotes, oracleCloseVotes uint8
	oracleHealthy := false
	if snap.Runtime != nil {
		oracleThreshold = snap.Runtime.QuorumThreshold
	}
	voteSource := snap.LiveRaceRound
	if voteSource == nil {
		voteSource = snap.Round
	}
	if voteSource != nil {
		oracleOpenVotes = uint8(bits.OnesCount8(voteSource.OpenVotes.VotedMask & 0x07))
		oracleCloseVotes = uint8(bits.OnesCount8(voteSource.CloseVotes.VotedMask & 0x07))
	}
	if oracleThreshold > 0 {
		oracleHealthy = oracleOpenVotes >= oracleThreshold || oracleCloseVotes >= oracleThreshold || (voteSource != nil && voteSource.Stage >= 3)
	}
	if e.fixture {
		if oracleThreshold == 0 {
			oracleThreshold = 2
		}
		if oracleOpenVotes == 0 {
			oracleOpenVotes = 3
		}
		oracleHealthy = true
	}

	var epoch int64
	if snap.Runtime != nil {
		epoch = snap.Runtime.Epoch
	}
	var liveRaceSlot uint64
	if slot > 0 {
		liveRaceSlot = slot - 1
	}
	livePool := snap.LivePool
	if livePool != nil && livePool.RoundSlot != liveRaceSlot {
		livePool = nil
	}
	liveRaceEndSec := endsAt
	liveRaceStartSec := endsAt - onchain.WENMiningRoundIntervalSec
	if liveRaceStartSec < 0 {
		liveRaceStartSec = 0
	}
	var liveOracleOpenUSD float64
	liveRaceInnerBps := innerBps
	liveRaceOuterBps := outerBps
	if snap.LiveRaceRound != nil {
		if snap.LiveRaceRound.Open != nil && *snap.LiveRaceRound.Open > 0 {
			liveOracleOpenUSD = float64(*snap.LiveRaceRound.Open) / 100.0
		}
		if snap.LiveRaceRound.RangeInnerBps >= 4 {
			liveRaceInnerBps = int(snap.LiveRaceRound.RangeInnerBps)
		}
		if snap.LiveRaceRound.RangeOuterBps >= uint16(liveRaceInnerBps*2) {
			liveRaceOuterBps = int(snap.LiveRaceRound.RangeOuterBps)
		}
		if liveOracleOpenUSD > 0 && markPrice > 0 {
			openPrice = liveOracleOpenUSD
			moveBps = int(math.Round(((markPrice - liveOracleOpenUSD) / liveOracleOpenUSD) * 10000.0))
		}
	}

	dynamicLabels := [5]string{
		fmt.Sprintf("Strong down (<-%dbps)", outerBps),
		fmt.Sprintf("Down (-%d..-%dbps)", outerBps, innerBps),
		fmt.Sprintf("Center (-%d..+%dbps)", innerBps, innerBps),
		fmt.Sprintf("Up (+%d..+%dbps)", innerBps, outerBps),
		fmt.Sprintf("Strong up (>+%dbps)", outerBps),
	}

	crowdDenom := totalPool
	if !e.fixture && snap.Round != nil && rem <= 60 && totalPool > 0 {
		if pools, revealedSum, hasRevealed := e.readRevealedCrowdDepth(ctx, c, snap.Round, snap.Shards); hasRevealed {
			crowdPool = pools
			crowdHidden = false
			if revealedSum > crowdDenom {
				crowdDenom = revealedSum
			}
		}
	}

	buckets := make([]RoundBucket, 5)
	for i := range 5 {
		share := 0.0
		ev := 0.0
		poolI := 0.0
		if !crowdHidden {
			poolI = crowdPool[i]
			share = poolI / maxFloat(crowdDenom, 1e-9)
			if share > 0 {
				ev = modelProb[i] / share
			}
		}
		buckets[i] = RoundBucket{
			Index:      uint8(i),
			Code:       BucketCodes[i],
			Label:      dynamicLabels[i],
			PoolSOL:    poolI,
			CrowdShare: share,
			ModelProb:  modelProb[i],
			EVMultiple: float64(int(ev*100)) / 100.0,
		}
	}

	roundAvailable := e.fixture || snap.Round != nil
	canOpenRound := false
	var publicOpenInSec int64
	if !e.fixture && snap.Round == nil && snap.Runtime != nil {
		rt := snap.Runtime
		nowSec := e.chainNowUnix()
		phaseOK := isOpenRoundPhaseEligible(rt, slot)
		latestOK := rt.Issuance.LatestSlot == nil || slot > *rt.Issuance.LatestSlot
		if !rt.Paused && phaseOK && rt.Epoch > 0 && latestOK {
			startSec := rt.Epoch + int64(slot)*onchain.WENMiningRoundIntervalSec
			cutSec := startSec - onchain.WENMiningRoundIntervalSec
			if nowSec < cutSec+onchain.WENMiningOpenRoundPublicDelaySec {
				publicOpenInSec = max(int64(1), cutSec+onchain.WENMiningOpenRoundPublicDelaySec-nowSec)
			} else if nowSec < cutSec+onchain.WENMiningOpenRoundWindowSec {
				canOpenRound = true
			}
		}
	}

	return RoundTelemetry{
		Cluster:               c,
		ProgramID:             prog,
		LedgerID:              ledger,
		Epoch:                 epoch,
		RoundSlot:             slot,
		Phase:                 phase,
		EndsAt:                endsAt,
		RemainingSec:          rem,
		LiveRaceSlot:          liveRaceSlot,
		LivePool:              livePool,
		LiveRaceStartSec:      liveRaceStartSec,
		LiveRaceEndSec:        liveRaceEndSec,
		LiveOracleOpenUSD:     liveOracleOpenUSD,
		LiveRaceInnerBps:      liveRaceInnerBps,
		LiveRaceOuterBps:      liveRaceOuterBps,
		OpenPriceUSD:          openPrice,
		MarkPriceUSD:          markPrice,
		MoveBps:               moveBps,
		InnerBps:              innerBps,
		OuterBps:              outerBps,
		TotalPoolSOL:          totalPool,
		MinerCount:            minerCount,
		BTCVaultSat:           btcVaultSat,
		CrowdHidden:           crowdHidden,
		Buckets:               buckets,
		Source:                source,
		BPFVerified:           bpfVerified,
		DeployedSHA256:        deployedSHA,
		RoundAvailable:        roundAvailable,
		CanOpenRound:          canOpenRound,
		PublicOpenInSec:       publicOpenInSec,
		OracleQuorumThreshold: oracleThreshold,
		OracleOpenVotes:       oracleOpenVotes,
		OracleCloseVotes:      oracleCloseVotes,
		OracleHealthy:         oracleHealthy,
		UsingPublicFallback:   snap.UsingPublicFallback,
		DevnetProfile:         e.DevnetProfile(),
	}
}

func (e *Engine) ListStreak(ctx context.Context, limit int) ([]StreakEntry, error) {
	return e.ListStreakForWallet(ctx, limit, "")
}

func (e *Engine) ListStreakForWallet(ctx context.Context, limit int, walletID string) ([]StreakEntry, error) {
	if limit <= 0 || limit > 48 {
		limit = 24
	}
	wid := strings.TrimSpace(walletID)
	walletSlots := map[uint64]bool{}
	walletSelections := map[uint64]map[uint8]bool{}
	if wid != "" {
		if wRows, wErr := e.db.QueryContext(ctx, `SELECT round_slot, COALESCE(selection, 255) FROM mining_entries WHERE wallet_id = ? AND kind = 'commit'`, wid); wErr == nil {
			for wRows.Next() {
				var sl uint64
				var sel uint8
				if wRows.Scan(&sl, &sel) == nil {
					walletSlots[sl] = true
					if sel <= 4 {
						if walletSelections[sl] == nil {
							walletSelections[sl] = map[uint8]bool{}
						}
						walletSelections[sl][sel] = true
					}
				}
			}
			_ = wRows.Close()
		}
	}
	rows, err := e.db.QueryContext(
		ctx,
		`SELECT round_slot, winning_range, code, move_bps, pool_sol, user_staked, user_won, sat_reward, settled_at, COALESCE(inner_bps, 5), COALESCE(outer_bps, 20) FROM mining_streak ORDER BY round_slot DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rev []StreakEntry
	for rows.Next() {
		var item StreakEntry
		var staked, won int
		if err := rows.Scan(&item.RoundSlot, &item.WinningRange, &item.Code, &item.MoveBps, &item.PoolSOL, &staked, &won, &item.SatReward, &item.SettledAt, &item.InnerBps, &item.OuterBps); err != nil {
			return nil, err
		}
		if wid != "" {
			item.UserStaked = walletSlots[item.RoundSlot]
			if sels := walletSelections[item.RoundSlot]; len(sels) > 0 {
				item.UserWon = sels[item.WinningRange]
			} else {
				item.UserWon = won == 1 && item.UserStaked
			}
		} else {
			item.UserStaked = staked == 1
			item.UserWon = won == 1
		}
		if item.InnerBps < 4 {
			item.InnerBps = 5
		}
		if item.OuterBps <= item.InnerBps {
			item.OuterBps = 20
		}
		rev = append(rev, item)
	}
	out := make([]StreakEntry, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out, rows.Err()
}

// ListSettledRounds loads full persisted on-chain settled round records for one (cluster, program, ledger),
// ordered newest-first by round_slot DESC.
func (e *Engine) ListSettledRounds(ctx context.Context, cluster, programID, ledgerID string, limit int) ([]LeaderboardRound, error) {
	return e.listSettledRoundsSince(ctx, cluster, programID, ledgerID, 0, limit)
}

func (e *Engine) listSettledRoundsSince(ctx context.Context, cluster, programID, ledgerID string, minSettledAt int64, limit int) ([]LeaderboardRound, error) {
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	var (
		rows *sql.Rows
		err  error
	)
	if minSettledAt > 0 {
		rows, err = e.db.QueryContext(
			ctx,
			`SELECT payload_json FROM mining_settled_rounds WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage = 3 AND settled_at >= ? ORDER BY round_slot DESC LIMIT ?`,
			normalizeCluster(cluster), programID, ledgerID, minSettledAt, limit,
		)
	} else {
		rows, err = e.db.QueryContext(
			ctx,
			`SELECT payload_json FROM mining_settled_rounds WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage = 3 ORDER BY round_slot DESC LIMIT ?`,
			normalizeCluster(cluster), programID, ledgerID, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LeaderboardRound, 0, min(limit, 144))
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var r LeaderboardRound
		if json.Unmarshal([]byte(raw), &r) == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// lookupSettledWinningRangesBySlots reads only the lightweight winning_range column for the
// specified settled round slots without deserializing Miners[] JSON payloads.
func (e *Engine) lookupSettledWinningRangesBySlots(ctx context.Context, cluster, programID, ledgerID string, slots []uint64) map[uint64]*uint8 {
	out := make(map[uint64]*uint8, len(slots))
	if e == nil || e.db == nil || len(slots) == 0 {
		return out
	}
	c := normalizeCluster(cluster)
	const chunkSize = 200
	for start := 0; start < len(slots); start += chunkSize {
		chunk := slots[start:min(len(slots), start+chunkSize)]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, 3+len(chunk))
		args = append(args, c, programID, ledgerID)
		for _, sl := range chunk {
			args = append(args, int64(sl))
		}
		rows, err := e.db.QueryContext(
			ctx,
			`SELECT round_slot, COALESCE(NULLIF(winning_range, -1), json_extract(payload_json, '$.winningRange'))
			 FROM mining_settled_rounds
			 WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage = 3 AND round_slot IN (`+placeholders+`)`,
			args...,
		)
		if err != nil {
			continue
		}
		for rows.Next() {
			var sl uint64
			var wr sql.NullInt64
			if rows.Scan(&sl, &wr) == nil && wr.Valid && wr.Int64 >= 0 && wr.Int64 <= 4 {
				v := uint8(wr.Int64)
				out[sl] = &v
			}
		}
		_ = rows.Close()
	}
	return out
}

// lookupSettledRoundsBySlots loads full LeaderboardRound payloads strictly for the requested slots
// (used only as a sparse fallback when local claim rows are missing).
func (e *Engine) lookupSettledRoundsBySlots(ctx context.Context, cluster, programID, ledgerID string, slots []uint64) map[uint64]LeaderboardRound {
	out := make(map[uint64]LeaderboardRound, len(slots))
	if e == nil || e.db == nil || len(slots) == 0 {
		return out
	}
	c := normalizeCluster(cluster)
	const chunkSize = 100
	for start := 0; start < len(slots); start += chunkSize {
		chunk := slots[start:min(len(slots), start+chunkSize)]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, 3+len(chunk))
		args = append(args, c, programID, ledgerID)
		for _, sl := range chunk {
			args = append(args, int64(sl))
		}
		rows, err := e.db.QueryContext(
			ctx,
			`SELECT payload_json FROM mining_settled_rounds
			 WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage = 3 AND round_slot IN (`+placeholders+`)`,
			args...,
		)
		if err != nil {
			continue
		}
		for rows.Next() {
			var raw string
			if rows.Scan(&raw) == nil {
				var r LeaderboardRound
				if json.Unmarshal([]byte(raw), &r) == nil {
					out[r.RoundSlot] = r
				}
			}
		}
		_ = rows.Close()
	}
	return out
}

func (e *Engine) sumSettledVolume24h(ctx context.Context, cluster, programID, ledgerID string, cutoffSec int64) (float64, bool) {
	if e == nil || e.db == nil {
		return 0, false
	}
	var cnt int64
	var sum sql.NullFloat64
	err := e.db.QueryRowContext(
		ctx,
		`SELECT COUNT(1), SUM(CASE WHEN pool_sol > 0 THEN pool_sol ELSE COALESCE(CAST(json_extract(payload_json, '$.poolSol') AS REAL), 0) END)
		 FROM mining_settled_rounds
		 WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage = 3 AND settled_at >= ?`,
		normalizeCluster(cluster), programID, ledgerID, cutoffSec,
	).Scan(&cnt, &sum)
	if err != nil || cnt == 0 {
		return 0, false
	}
	return sum.Float64, true
}

func (e *Engine) latestSettledRoundSummary(ctx context.Context, cluster, programID, ledgerID string) (slot uint64, winRange uint8, moveBps int, ok bool) {
	if e == nil || e.db == nil {
		return 0, 2, 0, false
	}
	var (
		sl uint64
		wr sql.NullInt64
		mv sql.NullInt64
	)
	err := e.db.QueryRowContext(
		ctx,
		`SELECT round_slot,
		        COALESCE(NULLIF(winning_range, -1), json_extract(payload_json, '$.winningRange')),
		        CASE WHEN winning_range >= 0 THEN move_bps ELSE COALESCE(json_extract(payload_json, '$.moveBps'), 0) END
		 FROM mining_settled_rounds
		 WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage = 3
		 ORDER BY round_slot DESC LIMIT 1`,
		normalizeCluster(cluster), programID, ledgerID,
	).Scan(&sl, &wr, &mv)
	if err != nil || !wr.Valid || wr.Int64 < 0 || wr.Int64 > 4 {
		return 0, 2, 0, false
	}
	return sl, uint8(wr.Int64), int(mv.Int64), true
}

type commitLeg struct {
	Selection      uint8
	AmountLamports uint64
}

func computeCommitLegs(req CommitRequest, preview CommitPreview) []commitLeg {
	// Respect multi-bucket BucketWeights even if a caller also populates a default Selection;
	// only collapse to a single explicit Selection when BucketWeights is absent or single-bucket.
	multiBucket := false
	if req.BucketWeights != nil {
		nonZero := 0
		for _, w := range *req.BucketWeights {
			if w > 0 {
				nonZero++
			}
		}
		multiBucket = nonZero >= 2
	}
	if !multiBucket && req.Selection != nil && *req.Selection <= 4 {
		return []commitLeg{{Selection: *req.Selection, AmountLamports: preview.AmountLamports}}
	}
	weights := preview.BucketWeights
	if req.BucketWeights != nil {
		weights = *req.BucketWeights
	}
	total := preview.AmountLamports
	if total < 2*onchain.WENMiningMinCommitLamports {
		return []commitLeg{{Selection: preview.DominantBucket, AmountLamports: total}}
	}
	legs := make([]commitLeg, 0, 5)
	var allocated uint64
	maxWeightIdx := -1
	var maxWeight uint16
	for b := range uint8(5) {
		w := weights[b]
		if w == 0 {
			continue
		}
		amt := total/10_000*uint64(w) + (total%10_000)*uint64(w)/10_000
		if amt < onchain.WENMiningMinCommitLamports {
			continue
		}
		if maxWeightIdx == -1 || w > maxWeight {
			maxWeightIdx = len(legs)
			maxWeight = w
		}
		legs = append(legs, commitLeg{Selection: b, AmountLamports: amt})
		allocated += amt
	}
	if len(legs) == 0 {
		return []commitLeg{{Selection: preview.DominantBucket, AmountLamports: total}}
	}
	if total > allocated && maxWeightIdx >= 0 {
		legs[maxWeightIdx].AmountLamports += total - allocated
	}
	return legs
}

// Reserve only during planning and submission. Never hold the lock over
// RPC or signing. The durable write-ahead entries take over after release.
type taskShardKey struct {
	cluster string
	slot    uint64
	shard   uint8
}

var ErrTaskShardBusy = errors.New("mining shard waiting for prior local allocations")

func (e *Engine) reserveTaskShard(ctx context.Context, cluster string, slot uint64, rk *onchain.WENMiningRoundAccount, shards map[uint8]*onchain.WENMiningRoundShardAccount, legs int) (uint8, uint32, func(), error) {
	e.taskShardMu.Lock()
	defer e.taskShardMu.Unlock()
	if e.taskShards == nil {
		e.taskShards = make(map[taskShardKey]bool)
	}
	busy := map[uint8]bool{}
	for k := range e.taskShards {
		if k.cluster == cluster && k.slot == slot {
			busy[k.shard] = true
		}
	}
	// A concurrent caller can hold an older RPC snapshot after a transaction
	// lands. Never guess the next index from an unconfirmed transaction.
	rows, err := e.db.QueryContext(ctx, `SELECT shard_id,max(page*?+entry_row+1),min(status='confirmed')
 FROM mining_entries WHERE cluster=? AND round_slot=? AND kind='commit' AND status!='failed' GROUP BY shard_id`, onchain.WENMiningPageEntries, cluster, slot)
	if err != nil {
		return 0, 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint8
		var end, count uint32
		var confirmed bool
		if err = rows.Scan(&id, &end, &confirmed); err != nil {
			return 0, 0, nil, err
		}
		if sh := shards[id]; sh != nil {
			count = sh.Count
		} else if rk != nil && rk.ShardCount == 0 {
			count = rk.Count
		}
		if !confirmed || end > count {
			busy[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, nil, err
	}
	if rk == nil || rk.ShardCount == 0 {
		if len(busy) > 0 {
			return 0, 0, nil, ErrTaskShardBusy
		}
	} else if busy[onchain.WENMiningUnshardedShardID] {
		return 0, 0, nil, ErrTaskShardBusy
	}
	if mixedTaskEnabled(cluster) {
		busy = mixedTaskBusy(rk, busy)
	}
	id, idx, err := selectAvailableCommitShard(rk, shards, 0, false, legs, busy)
	if err != nil {
		return 0, 0, nil, err
	}
	if rk == nil {
		id = onchain.WENMiningUnshardedShardID
	}
	key := taskShardKey{cluster, slot, id}
	e.taskShards[key] = true
	release := func() { e.taskShardMu.Lock(); delete(e.taskShards, key); e.taskShardMu.Unlock() }
	return id, idx, release, nil
}

func selectBestCommitShard(rk *onchain.WENMiningRoundAccount, shards map[uint8]*onchain.WENMiningRoundShardAccount, reqShard uint8, explicit bool, legCount int) (uint8, uint32, error) {
	return selectAvailableCommitShard(rk, shards, reqShard, explicit, legCount, nil)
}

func selectAvailableCommitShard(rk *onchain.WENMiningRoundAccount, shards map[uint8]*onchain.WENMiningRoundShardAccount, reqShard uint8, explicit bool, legCount int, busy map[uint8]bool) (uint8, uint32, error) {
	if qa8.Enabled {
		if rk == nil || rk.ShardCount != 8 || rk.Ledger != qa8.Ledger || reqShard != 0 || legCount != 5 || busy[0] {
			return 0, 0, ErrTaskShardBusy
		}
		// Private benchmark reserves shard zero for the independent clients.
		explicit = true
	}
	if rk == nil {
		return reqShard, 0, nil
	}
	if rk.ShardCount == 0 {
		maxUnshardedEntries := uint32(onchain.WENMiningMaxUnshardedPages * onchain.WENMiningPageEntries)
		if rk.Count+uint32(legCount) > maxUnshardedEntries {
			return onchain.WENMiningUnshardedShardID, rk.Count, fmt.Errorf("round is at capacity (%d/%d entries)", rk.Count, maxUnshardedEntries)
		}
		return onchain.WENMiningUnshardedShardID, rk.Count, nil
	}
	maxShardEntries := uint32(onchain.WENMiningMaxPagesPerShard * onchain.WENMiningPageEntries)
	if explicit || reqShard != 0 {
		sid := reqShard % rk.ShardCount
		var cnt uint32
		if sh := shards[sid]; sh != nil {
			cnt = sh.Count
		}
		if legCount > 0 && cnt <= maxShardEntries && legCount <= int(maxShardEntries-cnt) {
			return sid, cnt, nil
		}
		if explicit {
			return sid, cnt, fmt.Errorf("shard %d is at capacity (%d/%d entries)", sid, cnt, maxShardEntries)
		}
	}
	// Prefer shards where all legs fit on the same 8-row page (single-tx RevealPageBatch)
	// with minimum load, breaking ties randomly across equally loaded shards.
	type cand struct {
		sid   uint8
		count uint32
		fits  bool
	}
	var cands []cand
	bestFits := false
	bestCount := uint32(math.MaxUint32)
	for sid := uint8(0); sid < rk.ShardCount; sid++ {
		if busy[sid] {
			continue
		}
		var cnt uint32
		if sh := shards[sid]; sh != nil {
			cnt = sh.Count
		}
		if legCount <= 0 || cnt > maxShardEntries || legCount > int(maxShardEntries-cnt) {
			continue
		}
		remOnPage := int(onchain.WENMiningPageEntries) - int(cnt%uint32(onchain.WENMiningPageEntries))
		fits := legCount <= remOnPage
		if (fits && !bestFits) || (fits == bestFits && cnt < bestCount) {
			bestFits = fits
			bestCount = cnt
			cands = cands[:0]
			cands = append(cands, cand{sid: sid, count: cnt, fits: fits})
		} else if fits == bestFits && cnt == bestCount {
			cands = append(cands, cand{sid: sid, count: cnt, fits: fits})
		}
	}
	if len(cands) == 0 && len(busy) > 0 {
		return 0, 0, ErrTaskShardBusy
	}
	if len(cands) == 0 {
		return 0, 0, fmt.Errorf("all %d shards in this round are at capacity (%d entries/shard)", rk.ShardCount, maxShardEntries)
	}
	pick := 0
	if len(cands) > 1 {
		var rb [1]byte
		_, _ = rand.Read(rb[:])
		pick = int(rb[0]) % len(cands)
	}
	return cands[pick].sid, cands[pick].count, nil
}

func isOpenRoundPhaseEligible(rt *onchain.WENMiningRuntimeAccount, roundSlot uint64) bool {
	if rt == nil {
		return false
	}
	if rt.Phase == 0 {
		return true
	}
	if rt.Phase == 1 {
		return rt.Issuance.BoostRetired && roundSlot >= rt.NormalFrom
	}
	return false
}

// An interrupted signer connection cannot establish that nothing was sent.
func commitResultUncertain(ctx context.Context, entry custody.LedgerEntry, err error) bool {
	if entry.State == custody.LedgerUnknown || ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	return entry.State != custody.LedgerFailed && !errors.Is(err, custody.ErrPolicyDenied) && !isCommitPageCollisionErr(err)
}

func isCommitPageCollisionErr(err error) bool {
	if err == nil || errors.Is(err, errFunding) {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "page") ||
		strings.Contains(msg, "simulation") ||
		strings.Contains(msg, "custom program error") ||
		strings.Contains(msg, "account")
}

// SubmitCommit prepares and (when owner/auto-authorized) executes a RoleMining WEN mining commit,
// splitting multi-bucket strategy distributions cleanly into per-bucket commits with sealed salts.
func formatUnopenedRoundWindowError(rt *onchain.WENMiningRuntimeAccount, roundSlot uint64, nowSec int64) error {
	if rt == nil || rt.Paused || !isOpenRoundPhaseEligible(rt, roundSlot) || rt.Epoch <= 0 {
		return nil
	}
	if rt.Issuance.LatestSlot != nil && roundSlot <= *rt.Issuance.LatestSlot {
		return nil
	}
	startSec := rt.Epoch + int64(roundSlot)*onchain.WENMiningRoundIntervalSec
	cutSec := startSec - onchain.WENMiningRoundIntervalSec
	if nowSec < cutSec+onchain.WENMiningOpenRoundPublicDelaySec {
		waitSec := max(int64(1), cutSec+onchain.WENMiningOpenRoundPublicDelaySec-nowSec)
		return fmt.Errorf("round #%d is opening on-chain — public entry opens in %ds", roundSlot, waitSec)
	}
	if nowSec >= cutSec+onchain.WENMiningOpenRoundWindowSec {
		nextOpenSec := max(int64(1), startSec-nowSec)
		return fmt.Errorf("round #%d was not opened on-chain during its 30s open window — next round #%d opens in %ds", roundSlot, roundSlot+1, nextOpenSec)
	}
	return nil
}

type pendingLegRecord struct {
	EntryIndex uint32  `json:"entryIndex"`
	Nonce      uint64  `json:"nonce"`
	Selection  uint8   `json:"selection"`
	AmountSOL  float64 `json:"amountSol"`
	SaltSealed string  `json:"saltSealed"`
}

// The signer may run only after every reveal record is durable. A failed leg
// rolls back the entire batch, including any prior successful inserts.
func (e *Engine) persistCommitBatch(ctx context.Context, walletID, cluster string, slot uint64, shard uint8, strategy, reviewID string, amount uint64, legs []pendingLegRecord, limit *TaskLimit) ([]string, error) {
	if len(legs) == 0 || len(legs) > 5 || amount == 0 || reviewID == "" {
		return nil, errors.New("missing mining allocation")
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	taskID := ""
	if limit != nil {
		used, pending, err := taskCommitUsage(ctx, tx, walletID, *limit)
		if err != nil {
			return nil, err
		}
		if cluster != "devnet" || amount != limit.Amount || !limit.permits(slot) || used >= limit.Rounds || pending {
			return nil, errors.New("mining task budget exhausted or awaiting confirmation")
		}
		taskID = limit.ID
	}
	// Check inside the same SQLite transaction as the first durable leg.
	// Concurrent writers either see the reservation or fail to promote their snapshot.
	var occupied bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mining_entries WHERE wallet_id=? AND cluster=? AND round_slot=? AND kind='commit' AND COALESCE(status,'')!='failed')`, walletID, cluster, int64(slot)).Scan(&occupied); err != nil {
		return nil, err
	}
	if occupied {
		return nil, fmt.Errorf("wallet already has a pending or confirmed allocation for round #%d", slot)
	}
	ids := make([]string, 0, len(legs))
	left := amount
	seen := map[uint64]bool{}
	for i, leg := range legs {
		value := math.Round(leg.AmountSOL * 1e9)
		if leg.Selection >= 5 || seen[leg.Nonce] || value <= 0 || value > float64(left) || leg.EntryIndex != legs[0].EntryIndex+uint32(i) {
			return nil, errors.New("inconsistent mining allocation")
		}
		seen[leg.Nonce] = true
		left -= uint64(value)
		plain, err := e.openSalt(walletID, cluster, slot, leg.Nonce, leg.SaltSealed)
		if err != nil || plain == "" {
			return nil, errors.New("mining reveal record unavailable")
		}
		id, err := e.insertEntry(ctx, tx, walletID, cluster, slot, shard, leg.EntryIndex/onchain.WENMiningPageEntries, uint8(leg.EntryIndex%onchain.WENMiningPageEntries), leg.Nonce, false, false, "commit", &leg.Selection, strategy, leg.AmountSOL, 0, 0, leg.SaltSealed, "", "broadcasting", claimMetadata{})
		if err != nil {
			return nil, fmt.Errorf("save mining reveal record: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE mining_entries SET review_id=?,mining_task_id=? WHERE id=?", reviewID, taskID, id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if left != 0 {
		return nil, errors.New("incomplete mining allocation")
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ids, nil
}

func (e *Engine) SubmitCommit(ctx context.Context, req CommitRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if !e.IsMiningEnabled() {
		return custody.WalletReview{}, nil, errors.New("activate mining before submitting commits")
	}
	if e.IsMiningStopping() {
		return custody.WalletReview{}, nil, errors.New("mining is stopping; resume mining before submitting new commits")
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	if err := e.CheckAutomation(ctx); err != nil {
		return custody.WalletReview{}, nil, err
	}
	if !req.DryRunPreview {
		defer e.trackInFlightTx()()
	}
	if wid := strings.TrimSpace(req.WalletID); wid != "" {
		if w, wErr := e.custody.GetWallet(ctx, wid); wErr == nil {
			if w.Policy.Archived {
				return custody.WalletReview{}, nil, fmt.Errorf("%w: wallet is archived", custody.ErrPolicyDenied)
			}
			if w.Policy.Draining {
				return custody.WalletReview{}, nil, fmt.Errorf("%w: wallet is draining from mining; new commits are disabled", custody.ErrPolicyDenied)
			}
		}
	}
	round := e.CurrentRound(ctx, c)
	if req.ExpectedRound != 0 && req.ExpectedRound != round.RoundSlot {
		return custody.WalletReview{}, nil, errors.New("mining round changed, refresh the allocation")
	}
	preview := e.PreviewCommit(ctx, req)
	if round.RoundSlot == 0 || preview.RoundSlot != round.RoundSlot {
		return custody.WalletReview{}, nil, errors.New("mining round unavailable or changed")
	}
	if req.Autonomous && req.Selection == nil && req.ReviewID == "" {
		if err := ValidateFixedAllocation(preview.AmountLamports, preview.BucketWeights); err != nil {
			return custody.WalletReview{}, nil, err
		}
	}
	legs := computeCommitLegs(req, preview)

	if strings.TrimSpace(req.ReviewID) != "" {
		revID := strings.TrimSpace(req.ReviewID)
		rev, err := e.custody.GetReview(ctx, req.WalletID, revID)
		if err != nil {
			return custody.WalletReview{}, nil, err
		}
		if req.DryRunPreview {
			return rev, nil, nil
		}
		if !e.fixture && round.EndsAt > 0 && rev.MiningRoundSlot > 0 {
			nowSec := e.chainNowUnix()
			if rev.MiningRoundSlot < round.RoundSlot || (rev.MiningRoundSlot == round.RoundSlot && nowSec >= round.EndsAt-60) {
				return rev, nil, fmt.Errorf("round #%d entry window closed while confirming — start a fresh entry in round #%d", rev.MiningRoundSlot, rev.MiningRoundSlot+1)
			}
		}
		// Persist write-ahead sealed salt(s) BEFORE ExecuteNativeReview so crashes mid-broadcast never forfeit on reveal.
		var pSlot, pNonce, pSel int64
		var pShard, pRow int
		var pPage uint32
		var pStrat, pSaltSealed string
		var pAmt float64
		err = e.db.QueryRowContext(ctx,
			`SELECT round_slot, shard_id, page, entry_row, nonce, selection, strategy_id, amount_sol, salt_hex
             FROM mining_pending_commits WHERE review_id = ? AND wallet_id = ? AND cluster = ?`,
			rev.ID, req.WalletID, c,
		).Scan(&pSlot, &pShard, &pPage, &pRow, &pNonce, &pSel, &pStrat, &pAmt, &pSaltSealed)
		if err != nil || pSaltSealed == "" || rev.Operation != custody.MiningOpCommit || rev.MiningCluster != c || rev.MiningRoundSlot != uint64(pSlot) {
			return rev, nil, errors.New("mining review no longer matches saved reveal data. Preview again")
		}
		streakSlot := uint64(pSlot)
		savedLegs := []pendingLegRecord{{EntryIndex: pPage*onchain.WENMiningPageEntries + uint32(pRow), Nonce: uint64(pNonce), Selection: uint8(pSel), AmountSOL: pAmt, SaltSealed: pSaltSealed}}
		if strings.HasPrefix(pSaltSealed, "legs:") {
			savedLegs = nil
			if err := json.Unmarshal([]byte(strings.TrimPrefix(pSaltSealed, "legs:")), &savedLegs); err != nil {
				return rev, nil, errors.New("invalid saved reveal data")
			}
		}
		if len(savedLegs) == 0 {
			return rev, nil, errors.New("empty saved reveal data")
		}
		plan := fundingPlan{slot: streakSlot, shard: uint8(pShard), index: savedLegs[0].EntryIndex, nonce: savedLegs[0].Nonce, legs: len(savedLegs), open: uint8(pShard) == onchain.WENMiningUnshardedShardID}
		if err := e.checkCommitFunding(ctx, c, req.WalletID, plan, rev.AmountRaw); err != nil {
			return rev, nil, err
		}
		waIDs, err := e.persistCommitBatch(ctx, req.WalletID, c, streakSlot, uint8(pShard), pStrat, rev.ID, rev.AmountRaw, savedLegs, nil)
		if err != nil {
			return rev, nil, err
		}
		entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
		wasBroadcast := entry.TxSignature != "" || entry.State == custody.LedgerBroadcast || entry.State == custody.LedgerConfirmed
		if execErr != nil && !wasBroadcast {
			if commitResultUncertain(ctx, entry, execErr) {
				return rev, &entry, fmt.Errorf("mining submission uncertain, reconcile before retry: %w", execErr)
			}
			e.cleanupWriteAheadEntries(ctx, waIDs)
			return rev, nil, execErr
		}
		_, _ = e.db.ExecContext(ctx, `DELETE FROM mining_pending_commits WHERE review_id = ?`, rev.ID)
		_, _ = e.db.ExecContext(ctx, `UPDATE mining_streak SET user_staked = 1 WHERE round_slot = ?`, int64(streakSlot))
		if err := e.finalizeWriteAheadEntries(ctx, waIDs, entry.TxSignature, entry.State); err != nil {
			return rev, &entry, fmt.Errorf("mining submission needs reconciliation, do not resubmit: %w", err)
		}
		if execErr != nil {
			return rev, &entry, execErr
		}
		if !e.fixture && entry.State == custody.LedgerBroadcast {
			if rec, err := e.custody.ReconcileLedgerEntry(custody.WithMiningRPC(ctx, e.miningRPCGate), req.WalletID, entry.ID); err == nil {
				entry = rec
				_ = e.applyMiningReceipts(ctx, req.WalletID, []custody.LedgerEntry{rec})
			}
		}
		e.advanceClusterSlotFloorFromObserved(c)
		e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
		e.publish(MiningEvent{Event: "commit.submitted", Cluster: c, RoundSlot: round.RoundSlot})
		return rev, &entry, nil
	}

	if req.taskActive != nil && round.TaskWindowClosed() {
		return custody.WalletReview{}, nil, ErrTaskWindowClosed
	}
	if !e.fixture && round.EndsAt > 0 && e.chainNowUnix() >= round.EndsAt-60 {
		return custody.WalletReview{}, nil, fmt.Errorf("round #%d entry window closed (reveal phase active) — wait for round #%d", round.RoundSlot, round.RoundSlot+1)
	}

	// Read fresh non-cached Round + Shards before committing to pick least-loaded shard & accurate page index.
	var rk *onchain.WENMiningRoundAccount
	var shards map[uint8]*onchain.WENMiningRoundShardAccount
	var snap rpcSnapshot
	if !e.fixture {
		rk, shards = e.readFreshRoundAndShards(ctx, c, req.WalletID, round.ProgramID, round.LedgerID, round.RoundSlot)
	}
	if rk == nil {
		snap = e.readSnapshot(ctx, c, req.WalletID)
		rk = snap.Round
		shards = snap.Shards
	}
	var shardID uint8
	var baseEntryIndex uint32
	var shardErr error
	if req.taskLimit != nil {
		// The offline signer has no RPC snapshot. Model a sharded round
		// while running the same capacity and stale-read checks as live.
		if e.fixture && rk == nil {
			rk = &onchain.WENMiningRoundAccount{ShardCount: 8}
		}
		var release func()
		shardID, baseEntryIndex, release, shardErr = e.reserveTaskShard(ctx, c, round.RoundSlot, rk, shards, len(legs))
		if shardErr == nil {
			defer release()
		}
	} else {
		shardID, baseEntryIndex, shardErr = selectBestCommitShard(rk, shards, req.ShardID, req.ExplicitShard, len(legs))
	}
	if shardErr != nil {
		return custody.WalletReview{}, nil, shardErr
	}
	prependOpenRound := false
	govConfigAddr := ""
	var unopenedRoundErr error
	if !e.fixture && rk == nil && snap.Runtime != nil {
		rt := snap.Runtime
		nowSec := e.chainNowUnix()
		startSec := rt.Epoch + int64(round.RoundSlot)*onchain.WENMiningRoundIntervalSec
		cutSec := startSec - onchain.WENMiningRoundIntervalSec
		latestOK := rt.Issuance.LatestSlot == nil || round.RoundSlot > *rt.Issuance.LatestSlot
		if !rt.Paused && isOpenRoundPhaseEligible(rt, round.RoundSlot) && rt.Epoch > 0 && latestOK && nowSec >= cutSec+onchain.WENMiningOpenRoundPublicDelaySec && nowSec < cutSec+onchain.WENMiningOpenRoundWindowSec {
			prependOpenRound = true
			shardID = onchain.WENMiningUnshardedShardID
			baseEntryIndex = 0
			if rt.HasGovConfig {
				if addr, gErr := onchain.WENMiningGovernanceConfigPDA(round.ProgramID, round.LedgerID); gErr == nil {
					govConfigAddr = addr
				}
			}
		} else {
			unopenedRoundErr = formatUnopenedRoundWindowError(rt, round.RoundSlot, nowSec)
		}
	}

	baseNonce := req.Nonce
	if baseNonce == 0 {
		var err error
		baseNonce, err = e.nextMiningNonce(ctx, req.WalletID, c, round.RoundSlot)
		if err != nil {
			return custody.WalletReview{}, nil, err
		}
	}

	// Generate cryptographically secure per-leg salts once so dry-run & execution share exact commitments.
	type preparedLeg struct {
		leg     commitLeg
		nonce   uint64
		saltHex string
	}
	prepLegs := make([]preparedLeg, 0, len(legs))
	var totalLamports uint64
	for idx, leg := range legs {
		nonce := baseNonce + uint64(idx)
		saltHex := ""
		if idx == 0 && len(legs) == 1 && strings.TrimSpace(req.SaltHex) != "" {
			saltHex = strings.TrimSpace(req.SaltHex)
		} else {
			var salt [32]byte
			_, _ = rand.Read(salt[:])
			saltHex = hex.EncodeToString(salt[:])
		}
		totalLamports += leg.AmountLamports
		prepLegs = append(prepLegs, preparedLeg{leg: leg, nonce: nonce, saltHex: saltHex})
	}

	prepareAndExecBatch := func(curBaseIdx uint32) (custody.WalletReview, *custody.LedgerEntry, error) {
		plan := fundingPlan{slot: round.RoundSlot, shard: shardID, index: curBaseIdx, nonce: baseNonce, legs: len(prepLegs), open: prependOpenRound}
		if err := e.checkCommitFunding(ctx, c, req.WalletID, plan, totalLamports, req.taskLimit); err != nil {
			return custody.WalletReview{}, nil, err
		}
		wmReq := &custody.WENMiningRequest{
			Cluster:              c,
			ProgramID:            round.ProgramID,
			LedgerID:             round.LedgerID,
			RoundSlot:            round.RoundSlot,
			ShardID:              shardID,
			EntryIndex:           curBaseIdx,
			Page:                 curBaseIdx / onchain.WENMiningPageEntries,
			EntryRow:             uint8(curBaseIdx % onchain.WENMiningPageEntries),
			Nonce:                prepLegs[0].nonce,
			Selection:            prepLegs[0].leg.Selection,
			AmountLamports:       totalLamports,
			SaltHex:              prepLegs[0].saltHex,
			PrependOpenRound:     prependOpenRound,
			GovernanceConfigAddr: govConfigAddr,
			StrategyID:           NormalizeSessionStrategyID(req.StrategyID),
		}
		if len(prepLegs) > 1 {
			wmReq.CommitItems = make([]custody.WENMiningCommitItem, 0, len(prepLegs))
			for idx, pl := range prepLegs {
				wmReq.CommitItems = append(wmReq.CommitItems, custody.WENMiningCommitItem{
					EntryIndex:     curBaseIdx + uint32(idx),
					Nonce:          pl.nonce,
					Selection:      pl.leg.Selection,
					AmountLamports: pl.leg.AmountLamports,
					SaltHex:        pl.saltHex,
				})
			}
		}
		rev, err := e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   custody.MiningOpCommit,
			AmountRaw:   totalLamports,
			IsBotOrAuto: req.Autonomous,
			Venue:       "wen-mining",
			WENMining:   wmReq,
		})
		if err != nil {
			if unopenedRoundErr != nil && strings.Contains(strings.ToLower(err.Error()), "simulation failed") {
				return custody.WalletReview{}, nil, unopenedRoundErr
			}
			return custody.WalletReview{}, nil, err
		}
		// Custody also rechecks the review policy hash immediately before signing.
		if req.sessionPolicyHash != "" && rev.PolicyHash != req.sessionPolicyHash {
			return rev, nil, fmt.Errorf("%w: mining session policy changed", custody.ErrPolicyDenied)
		}
		if !rev.SimulationOK && unopenedRoundErr != nil {
			return rev, nil, unopenedRoundErr
		}
		recs := make([]pendingLegRecord, 0, len(prepLegs))
		for idx, pl := range prepLegs {
			sealed, err := e.sealSalt(req.WalletID, c, round.RoundSlot, pl.nonce, pl.saltHex)
			if err != nil || sealed == "" {
				return rev, nil, errors.New("unable to protect mining reveal data")
			}
			recs = append(recs, pendingLegRecord{EntryIndex: curBaseIdx + uint32(idx), Nonce: pl.nonce, Selection: pl.leg.Selection, AmountSOL: float64(pl.leg.AmountLamports) / 1e9, SaltSealed: sealed})
		}
		if req.DryRunPreview {
			nowSec := e.now().UTC().Unix()
			_, _ = e.db.ExecContext(ctx, `DELETE FROM mining_pending_commits WHERE created_at < ?`, nowSec-1800)
			sealedPayload := recs[0].SaltSealed
			if len(recs) > 1 {
				raw, err := json.Marshal(recs)
				if err != nil {
					return rev, nil, err
				}
				sealedPayload = "legs:" + string(raw)
			}
			_, err := e.db.ExecContext(ctx, `INSERT OR REPLACE INTO mining_pending_commits
                (review_id,wallet_id,cluster,round_slot,shard_id,page,entry_row,nonce,selection,strategy_id,amount_sol,salt_hex,created_at)
                VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, rev.ID, req.WalletID, c, int64(round.RoundSlot), int(shardID), int(curBaseIdx/onchain.WENMiningPageEntries), int(curBaseIdx%onchain.WENMiningPageEntries), int64(prepLegs[0].nonce), int(prepLegs[0].leg.Selection), NormalizeSessionStrategyID(req.StrategyID), float64(totalLamports)/1e9, sealedPayload, nowSec)
			if err != nil {
				return rev, nil, fmt.Errorf("save mining preview: %w", err)
			}
			return rev, nil, nil
		}
		// The funding read and simulation may outlast a stop request or the
		// session entry window. Check again before writing any commit intent.
		if req.taskActive != nil {
			if !e.IsMiningEnabled() || e.IsMiningStopping() || !e.IsSelfKeeperEnabled() {
				return rev, nil, errors.New("recurring mining or self-keeper disabled")
			}
			if round.EndsAt <= e.chainNowUnix()+sessionEntryCutoffSec {
				return rev, nil, ErrTaskWindowClosed
			}
			if err := req.taskActive(); err != nil {
				return rev, nil, err
			}
		}
		if req.sessionID != "" {
			var active int
			if err := e.db.QueryRowContext(ctx, `SELECT 1 FROM mining_sessions WHERE id=? AND wallet_id=? AND cluster=? AND status='active'`, req.sessionID, req.WalletID, c).Scan(&active); err != nil {
				return rev, nil, fmt.Errorf("mining session no longer active: %w", err)
			}
			if round.EndsAt <= e.chainNowUnix()+sessionEntryCutoffSec {
				return rev, nil, fmt.Errorf("round #%d session entry window closed", round.RoundSlot)
			}
		}
		waIDs, err := e.persistCommitBatch(ctx, req.WalletID, c, round.RoundSlot, shardID, NormalizeSessionStrategyID(req.StrategyID), rev.ID, rev.AmountRaw, recs, req.taskLimit)
		if err != nil {
			return rev, nil, err
		}
		entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
		wasBroadcast := entry.TxSignature != "" || entry.State == custody.LedgerBroadcast || entry.State == custody.LedgerConfirmed
		if execErr != nil && !wasBroadcast {
			if commitResultUncertain(ctx, entry, execErr) {
				return rev, &entry, fmt.Errorf("mining submission uncertain, reconcile before retry: %w", execErr)
			}
			e.cleanupWriteAheadEntries(ctx, waIDs)
			return rev, nil, execErr
		}
		if err := e.finalizeWriteAheadEntries(ctx, waIDs, entry.TxSignature, entry.State); err != nil {
			return rev, &entry, fmt.Errorf("mining submission needs reconciliation, do not resubmit: %w", err)
		}
		if execErr != nil {
			return rev, &entry, execErr
		}
		return rev, &entry, nil
	}

	rev, entryPtr, stepErr := prepareAndExecBatch(baseEntryIndex)
	// Retry once on concurrent page-rollover collision by refreshing RoundShard.Count on-chain.
	if stepErr != nil && entryPtr == nil && !req.DryRunPreview && !e.fixture && isCommitPageCollisionErr(stepErr) {
		if freshRk, freshShards := e.readFreshRoundAndShards(ctx, c, req.WalletID, round.ProgramID, round.LedgerID, round.RoundSlot); freshRk != nil {
			var refreshedIdx uint32
			if freshRk.ShardCount == 0 {
				refreshedIdx = freshRk.Count
			} else if sh := freshShards[shardID]; sh != nil {
				refreshedIdx = sh.Count
			}
			if refreshedIdx > baseEntryIndex {
				baseEntryIndex = refreshedIdx
				rev, entryPtr, stepErr = prepareAndExecBatch(baseEntryIndex)
			}
		}
	}
	if stepErr != nil {
		return rev, entryPtr, stepErr
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	if !e.fixture && entryPtr.State == custody.LedgerBroadcast {
		if rec, rErr := e.custody.ReconcileLedgerEntry(custody.WithMiningRPC(ctx, e.miningRPCGate), req.WalletID, entryPtr.ID); rErr == nil {
			entryPtr = &rec
			_ = e.applyMiningReceipts(ctx, req.WalletID, []custody.LedgerEntry{rec})
		}
	}
	if entryPtr.State == custody.LedgerFailed {
		_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET status = 'failed' WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND tx_signature = ? AND kind = 'commit'`, req.WalletID, c, int64(round.RoundSlot), entryPtr.TxSignature)
		errMsg := strings.TrimSpace(entryPtr.Error)
		if errMsg == "" {
			errMsg = entryPtr.State
		}
		e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
		return rev, entryPtr, fmt.Errorf("commit transaction failed on-chain: %s", errMsg)
	}
	_, _ = e.db.ExecContext(ctx, `UPDATE mining_streak SET user_staked = 1 WHERE round_slot = ?`, int64(round.RoundSlot))
	e.advanceClusterSlotFloorFromObserved(c)
	e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
	e.publish(MiningEvent{Event: "commit.submitted", Cluster: c, RoundSlot: round.RoundSlot})
	return rev, entryPtr, nil
}

func (e *Engine) cleanupWriteAheadEntries(ctx context.Context, ids []string) {
	if e.db == nil {
		return
	}
	for _, id := range ids {
		if id != "" {
			_, _ = e.db.ExecContext(ctx, `DELETE FROM mining_entries WHERE id = ?`, id)
		}
	}
}

// Finish the local receipt even if the browser disconnects during submission.
// One statement covers the entire batch. Never retry a submission on a local error.
func (e *Engine) finalizeWriteAheadEntries(ctx context.Context, ids []string, sig, status string) error {
	if len(ids) == 0 || e.db == nil {
		return errors.New("missing mining entries")
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	// Recovery may have committed the receipt before the send reply arrived.
	// Accept an identical replay, but never replace a signature or roll a
	// terminal state back. A missing or conflicting leg aborts the whole batch.
	tx, err := e.db.BeginTx(saveCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	args := []any{sig, status, sig, status, status}
	for _, id := range ids {
		args = append(args, id)
	}
	result, err := tx.ExecContext(saveCtx, `UPDATE mining_entries
 SET tx_signature=?, status=CASE WHEN status IN ('confirmed','failed') THEN status ELSE ? END
 WHERE (tx_signature='' OR tx_signature=?)
 AND (status NOT IN ('confirmed','failed') OR ? NOT IN ('confirmed','failed') OR status=?)
 AND id IN (?`+strings.Repeat(",?", len(ids)-1)+")", args...)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != int64(len(ids)) {
		return errors.New("incomplete or conflicting mining receipt")
	}
	return tx.Commit()
}

type groupedRevealJob struct {
	ID        string
	ShardID   uint8
	Page      uint32
	EntryRow  uint8
	Nonce     uint64
	Selection uint8
	SaltHex   string
}

type groupedRevealBatch struct {
	Request RevealRequest
	Jobs    []groupedRevealJob
}

type groupedRevealPlan struct {
	Batches         []groupedRevealBatch
	AlreadyRevealed int
	UnsealErr       error
}

func revealCandidatePages(first uint32) []uint32 {
	if !qa8.Enabled {
		return []uint32{first, first + 1}
	}
	if first >= onchain.WENMiningMaxPagesPerShard {
		return nil
	}
	// The validator may append anywhere within the signed contiguous page window.
	count := min(uint32(onchain.WENMiningWidePageWindow), onchain.WENMiningMaxPagesPerShard-first)
	pages := make([]uint32, count)
	for i := range pages {
		pages[i] = first + uint32(i)
	}
	return pages
}

// buildGroupedRevealRequests loads unrevealed commit rows for a round, reconciles page/row coordinates
// against on-chain Page accounts when live, unseals salts, and emits sorted per-(shard, page) RevealRequests.
func (e *Engine) buildGroupedRevealRequests(ctx context.Context, walletID, cluster string, roundSlot uint64) (groupedRevealPlan, error) {
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	var plan groupedRevealPlan
	if e.db == nil {
		return plan, errors.New("mining database unavailable")
	}
	rows, err := e.db.QueryContext(ctx, `
SELECT id, shard_id, page, entry_row, nonce, COALESCE(selection, 2), salt_hex
FROM mining_entries
WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND kind = 'commit' AND revealed = 0 AND COALESCE(status, '') != 'failed'`,
		walletID, c, int64(roundSlot),
	)
	if err != nil {
		return plan, err
	}
	var jobs []groupedRevealJob
	for rows.Next() {
		var j groupedRevealJob
		if rows.Scan(&j.ID, &j.ShardID, &j.Page, &j.EntryRow, &j.Nonce, &j.Selection, &j.SaltHex) == nil {
			jobs = append(jobs, j)
		}
	}
	_ = rows.Close()
	if len(jobs) == 0 {
		return plan, nil
	}

	walletPubkey := ""
	if !e.fixture && e.custody != nil {
		if w, wErr := e.custody.GetWallet(ctx, walletID); wErr == nil {
			walletPubkey = strings.TrimSpace(w.PublicKey)
		}
	}

	type pageKey struct {
		shard uint8
		page  uint32
	}
	onchainPages := make(map[pageKey]*onchain.WENMiningPageAccount)
	if !e.fixture && walletPubkey != "" {
		if rkAddr, rkErr := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, roundSlot); rkErr == nil {
			var keys []pageKey
			var addrs []string
			seenPK := make(map[pageKey]bool)
			for _, j := range jobs {
				for _, pgCand := range revealCandidatePages(j.Page) {
					pk := pageKey{shard: j.ShardID, page: pgCand}
					if seenPK[pk] {
						continue
					}
					seenPK[pk] = true
					var pAddr string
					var pErr error
					if j.ShardID == onchain.WENMiningUnshardedShardID {
						pAddr, pErr = onchain.WENMiningPagePDA(bind.ProgramID, rkAddr, pgCand)
					} else {
						pAddr, pErr = onchain.WENMiningShardPagePDA(bind.ProgramID, rkAddr, j.ShardID, pgCand)
					}
					if pErr == nil && pAddr != "" {
						keys = append(keys, pk)
						addrs = append(addrs, pAddr)
					}
				}
			}
			if len(addrs) > 0 {
				var raws [][]byte
				var owners []string
				var fErr error
				if qa8.Enabled {
					raws, owners, _, _, fErr = e.fetchAccountsWithOwners(ctx, c, walletID, addrs)
				} else {
					raws, _, _, fErr = e.fetchAccountsChunked(ctx, c, walletID, addrs)
				}
				if fErr == nil {
					for idx, raw := range raws {
						if idx < len(keys) && len(raw) == onchain.WENMiningSpacePage {
							if dec, dErr := onchain.DecodeWENMiningPage(raw); dErr == nil {
								if qa8.Enabled && (idx >= len(owners) || owners[idx] != bind.ProgramID || dec.Ledger != bind.LedgerID || dec.Slot != roundSlot || keys[idx].shard != 0 || dec.Index != keys[idx].page) {
									continue
								}
								cp := dec
								onchainPages[keys[idx]] = &cp
							}
						}
					}
				}
			}
		}
	}

	grouped := make(map[pageKey][]groupedRevealJob)
	var groupOrder []pageKey
	for _, j := range jobs {
		matchedRevealed, found := false, false
		for _, pgCand := range revealCandidatePages(j.Page) {
			pgAcc := onchainPages[pageKey{shard: j.ShardID, page: pgCand}]
			if pgAcc == nil {
				continue
			}
			for rIdx, row := range pgAcc.Rows {
				if row.Owner == walletPubkey && row.Nonce == j.Nonce {
					found = true
					j.Page = pgCand
					j.EntryRow = uint8(rIdx)
					if row.Selection != nil {
						matchedRevealed = true
					}
					break
				}
			}
			if matchedRevealed || (qa8.Enabled && found) {
				break
			}
		}
		if qa8.Enabled && !found {
			return groupedRevealPlan{}, errors.New("QA8 committed nonce absent from the signed page window")
		}
		if matchedRevealed {
			_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET revealed = 1, page = ?, entry_row = ? WHERE id = ?`, int(j.Page), int(j.EntryRow), j.ID)
			plan.AlreadyRevealed++
			continue
		}
		pk := pageKey{shard: j.ShardID, page: j.Page}
		if _, exists := grouped[pk]; !exists {
			groupOrder = append(groupOrder, pk)
		}
		grouped[pk] = append(grouped[pk], j)
	}

	for _, pk := range groupOrder {
		pgJobs := grouped[pk]
		sort.Slice(pgJobs, func(a, b int) bool { return pgJobs[a].EntryRow < pgJobs[b].EntryRow })
		var items []RevealItem
		var batchJobs []groupedRevealJob
		seenRow := make(map[uint8]bool)
		for _, j := range pgJobs {
			if seenRow[j.EntryRow] {
				continue
			}
			plainHex, oErr := e.openSalt(walletID, c, roundSlot, j.Nonce, j.SaltHex)
			if oErr != nil || plainHex == "" {
				if oErr != nil {
					plan.UnsealErr = oErr
				}
				continue
			}
			seenRow[j.EntryRow] = true
			items = append(items, RevealItem{
				EntryRow:  j.EntryRow,
				Selection: j.Selection,
				SaltHex:   plainHex,
			})
			batchJobs = append(batchJobs, j)
		}
		if len(items) == 0 {
			continue
		}
		plan.Batches = append(plan.Batches, groupedRevealBatch{
			Request: RevealRequest{
				WalletID:  walletID,
				Cluster:   c,
				RoundSlot: roundSlot,
				ShardID:   pk.shard,
				Page:      pk.page,
				EntryRow:  items[0].EntryRow,
				Selection: items[0].Selection,
				SaltHex:   items[0].SaltHex,
				Items:     items,
			},
			Jobs: batchJobs,
		})
	}
	return plan, nil
}

// SubmitReveal prepares and executes an WEN mining RevealBatch (7) or batched RevealPageBatch (37) transaction.
// When SaltHex and Items are empty, it auto-resolves, unseals, reconciles, and reveals every unrevealed commit for RoundSlot.
func (e *Engine) SubmitReveal(ctx context.Context, req RevealRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	if !req.DryRunPreview {
		defer e.trackInFlightTx()()
	}
	if wid := strings.TrimSpace(req.WalletID); wid != "" {
		if w, wErr := e.custody.GetWallet(ctx, wid); wErr == nil && w.Policy.Archived {
			return custody.WalletReview{}, nil, fmt.Errorf("%w: wallet is archived", custody.ErrPolicyDenied)
		}
	}

	if strings.TrimSpace(req.SaltHex) == "" && len(req.Items) == 0 && req.RoundSlot > 0 {
		if !req.DryRunPreview && !e.fixture {
			e.invalidateRPCCacheScoped(c, req.WalletID, false)
		}
		plan, pErr := e.buildGroupedRevealRequests(ctx, req.WalletID, c, req.RoundSlot)
		if pErr != nil {
			return custody.WalletReview{}, nil, pErr
		}
		if len(plan.Batches) == 0 {
			if plan.AlreadyRevealed > 0 {
				return custody.WalletReview{}, nil, errors.New("all commits in this round are already revealed on-chain")
			}
			if plan.UnsealErr != nil {
				return custody.WalletReview{}, nil, plan.UnsealErr
			}
			return custody.WalletReview{}, nil, errors.New("no unrevealed commits found for round")
		}
		if req.DryRunPreview {
			dryReq := plan.Batches[0].Request
			dryReq.DryRunPreview = true
			dryReq.Autonomous = req.Autonomous
			dryReq.TaskID = req.TaskID
			dryReq.ReviewID = req.ReviewID
			return e.submitRevealBatchWithJobs(ctx, c, bind, dryReq, plan.Batches[0].Jobs)
		}
		var lastRev custody.WalletReview
		var lastLed *custody.LedgerEntry
		for i, batch := range plan.Batches {
			bReq := batch.Request
			bReq.Autonomous = req.Autonomous
			bReq.TaskID = req.TaskID
			if i == 0 {
				bReq.ReviewID = req.ReviewID
			}
			rev, led, err := e.submitRevealBatchWithJobs(ctx, c, bind, bReq, batch.Jobs)
			lastRev = rev
			lastLed = led
			if err != nil {
				return rev, led, err
			}
		}
		return lastRev, lastLed, nil
	}

	return e.submitRevealBatchWithJobs(ctx, c, bind, req, nil)
}

func (e *Engine) submitRevealBatchWithJobs(ctx context.Context, c string, bind clusterBinding, req RevealRequest, jobs []groupedRevealJob) (custody.WalletReview, *custody.LedgerEntry, error) {

	items := req.Items
	if len(items) == 0 {
		items = []RevealItem{{
			EntryRow:  req.EntryRow,
			Selection: req.Selection,
			SaltHex:   req.SaltHex,
		}}
	}
	custItems := make([]custody.WENMiningRevealItem, len(items))
	for i, it := range items {
		custItems[i] = custody.WENMiningRevealItem{
			EntryRow:  it.EntryRow,
			Selection: it.Selection,
			SaltHex:   it.SaltHex,
		}
	}

	var rev custody.WalletReview
	var err error
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err = e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
	} else {
		rev, err = e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   custody.MiningOpReveal,
			IsBotOrAuto: req.Autonomous,
			Venue:       "wen-mining",
			WENMining: &custody.WENMiningRequest{
				Cluster:     c,
				ProgramID:   bind.ProgramID,
				LedgerID:    bind.LedgerID,
				RoundSlot:   req.RoundSlot,
				ShardID:     req.ShardID,
				Page:        req.Page,
				EntryRow:    items[0].EntryRow,
				Selection:   items[0].Selection,
				SaltHex:     items[0].SaltHex,
				RevealItems: custItems,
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
	if !e.fixture && entry.State == custody.LedgerBroadcast {
		e.reconcileWalletPending(ctx, req.WalletID)
		if recent, lErr := e.custody.ListLedgerEntries(ctx, req.WalletID, 12, 0, ""); lErr == nil {
			for _, rec := range recent {
				if rec.ID == entry.ID || (entry.TxSignature != "" && rec.TxSignature == entry.TxSignature) {
					entry = rec
					break
				}
			}
		}
	}
	confirmedReveal := entry.State == custody.LedgerConfirmed
	if len(jobs) > 0 {
		for _, j := range jobs {
			if confirmedReveal {
				_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET revealed = 1, page = ?, entry_row = ? WHERE id = ?`, int(j.Page), int(j.EntryRow), j.ID)
			} else {
				_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET page = ?, entry_row = ? WHERE id = ?`, int(j.Page), int(j.EntryRow), j.ID)
			}
		}
	}
	for _, it := range items {
		if confirmedReveal {
			_, _ = e.db.ExecContext(
				ctx,
				`UPDATE mining_entries SET revealed = 1
				 WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND shard_id = ? AND page = ? AND entry_row = ?`,
				req.WalletID, c, int64(req.RoundSlot), int(req.ShardID), int(req.Page), int(it.EntryRow),
			)
		}
		sel := it.Selection
		e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, req.ShardID, req.Page, it.EntryRow, 0, confirmedReveal, false, "reveal", &sel, "", 0, 0, 0, "", entry.TxSignature, entry.State)
	}
	e.advanceClusterSlotFloorFromObserved(c)
	e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
	e.publish(MiningEvent{Event: "reveal.submitted", Cluster: c, RoundSlot: req.RoundSlot})
	return rev, &entry, nil
}
