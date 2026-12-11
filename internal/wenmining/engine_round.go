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

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func (e *Engine) CurrentRound(ctx context.Context, cluster string) RoundTelemetry {
	c := normalizeCluster(cluster)
	snap := e.readGlobalOnlySnapshot(ctx, c)
	return e.roundTelemetryFromSnapshot(ctx, c, snap)
}

func (e *Engine) roundTelemetryFromSnapshot(ctx context.Context, cluster string, snap rpcSnapshot) RoundTelemetry {
	c := normalizeCluster(cluster)
	now := e.chainNowUnix()
	prog := nonEmptyStr(snap.ProgramID, custody.EffectiveDevnetProgramID())
	ledger := nonEmptyStr(snap.LedgerID, custody.EffectiveDevnetLedgerID())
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
	bpfVerified := snap.ProgramLive && c == "devnet"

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

	bpfVerified = snap.ProgramLive && (c == "devnet" || snap.MainnetActive)
	deployedSHA := onchain.WENMiningDevnetELFSHA256
	if prog == onchain.WENMiningDevnetQAProgramID {
		deployedSHA = onchain.WENMiningDevnetQAELFSHA256
	} else if c == "mainnet-beta" {
		deployedSHA = onchain.WENMiningMainnetELFSHA256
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
		amt := (total * uint64(w)) / 10_000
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

func selectBestCommitShard(rk *onchain.WENMiningRoundAccount, shards map[uint8]*onchain.WENMiningRoundShardAccount, reqShard uint8, explicit bool, legCount int) (uint8, uint32, error) {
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
		if cnt+uint32(legCount) <= maxShardEntries {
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
		var cnt uint32
		if sh := shards[sid]; sh != nil {
			cnt = sh.Count
		}
		if cnt+uint32(legCount) > maxShardEntries {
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

func isCommitPageCollisionErr(err error) bool {
	if err == nil {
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
	preview := e.PreviewCommit(ctx, req)
	legs := computeCommitLegs(req, preview)

	type pendingLegRecord struct {
		EntryIndex uint32  `json:"entryIndex"`
		Nonce      uint64  `json:"nonce"`
		Selection  uint8   `json:"selection"`
		AmountSOL  float64 `json:"amountSol"`
		SaltSealed string  `json:"saltSealed"`
	}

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
		hasPending := e.db.QueryRowContext(
			ctx,
			`SELECT round_slot, shard_id, page, entry_row, nonce, selection, strategy_id, amount_sol, salt_hex
			 FROM mining_pending_commits WHERE review_id = ? AND wallet_id = ?`,
			rev.ID, req.WalletID,
		).Scan(&pSlot, &pShard, &pPage, &pRow, &pNonce, &pSel, &pStrat, &pAmt, &pSaltSealed) == nil && pSaltSealed != ""
		var waIDs []string
		var streakSlot uint64
		if hasPending {
			streakSlot = uint64(pSlot)
			if strings.HasPrefix(pSaltSealed, "legs:") {
				var savedLegs []pendingLegRecord
				if jErr := json.Unmarshal([]byte(strings.TrimPrefix(pSaltSealed, "legs:")), &savedLegs); jErr == nil && len(savedLegs) > 0 {
					for _, sl := range savedLegs {
						plainSalt, _ := e.openSalt(req.WalletID, c, uint64(pSlot), sl.Nonce, sl.SaltSealed)
						sel := sl.Selection
						id := e.recordEntryWithID(ctx, req.WalletID, c, uint64(pSlot), uint8(pShard), sl.EntryIndex/onchain.WENMiningPageEntries, uint8(sl.EntryIndex%onchain.WENMiningPageEntries), sl.Nonce, false, false, "commit", &sel, pStrat, sl.AmountSOL, 0, 0, plainSalt, "", "broadcasting")
						waIDs = append(waIDs, id)
					}
				}
			} else {
				plainSalt, _ := e.openSalt(req.WalletID, c, uint64(pSlot), uint64(pNonce), pSaltSealed)
				sel := uint8(pSel)
				id := e.recordEntryWithID(ctx, req.WalletID, c, uint64(pSlot), uint8(pShard), pPage, uint8(pRow), uint64(pNonce), false, false, "commit", &sel, pStrat, pAmt, 0, 0, plainSalt, "", "broadcasting")
				waIDs = append(waIDs, id)
			}
		} else {
			streakSlot = round.RoundSlot
			sel := preview.DominantBucket
			id := e.recordEntryWithID(ctx, req.WalletID, c, round.RoundSlot, req.ShardID, 0, 0, req.Nonce, false, false, "commit", &sel, NormalizeSessionStrategyID(req.StrategyID), preview.AmountSOL, 0, 0, req.SaltHex, "", "broadcasting")
			waIDs = append(waIDs, id)
		}
		entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
		wasBroadcast := entry.TxSignature != "" || entry.State == custody.LedgerBroadcast || entry.State == custody.LedgerConfirmed
		if execErr != nil && !wasBroadcast {
			e.cleanupWriteAheadEntries(ctx, waIDs)
			return rev, nil, execErr
		}
		if hasPending {
			_, _ = e.db.ExecContext(ctx, `DELETE FROM mining_pending_commits WHERE review_id = ?`, rev.ID)
		}
		_, _ = e.db.ExecContext(ctx, `UPDATE mining_streak SET user_staked = 1 WHERE round_slot = ?`, int64(streakSlot))
		e.finalizeWriteAheadEntries(ctx, waIDs, entry.TxSignature, entry.State)
		if execErr != nil {
			return rev, &entry, execErr
		}
		if !e.fixture && entry.State == custody.LedgerBroadcast {
			_, _ = e.custody.ReconcileLedgerEntry(ctx, req.WalletID, entry.ID)
		}
		e.advanceClusterSlotFloorFromObserved(c)
		e.invalidateRPCCacheScoped(c, req.WalletID, !req.Autonomous)
		e.publish(MiningEvent{Event: "commit.submitted", Cluster: c, RoundSlot: round.RoundSlot})
		return rev, &entry, nil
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
	shardID, baseEntryIndex, shardErr := selectBestCommitShard(rk, shards, req.ShardID, req.ExplicitShard, len(legs))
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
		var maxNonce int64
		_ = e.db.QueryRowContext(
			ctx,
			`SELECT COALESCE(MAX(nonce), 0) FROM mining_entries WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND kind = 'commit'`,
			req.WalletID, c, int64(round.RoundSlot),
		).Scan(&maxNonce)
		baseNonce = uint64(maxNonce + 1)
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
		rev, err := e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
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
		if !rev.SimulationOK && unopenedRoundErr != nil {
			return rev, nil, unopenedRoundErr
		}
		if req.DryRunPreview {
			// Seal and persist ALL leg salts keyed by reviewID so ONE owner step-up signs & reveals every range.
			nowSec := e.now().UTC().Unix()
			_, _ = e.db.ExecContext(ctx, `DELETE FROM mining_pending_commits WHERE created_at < ?`, nowSec-1800)
			var sealedPayload string
			if len(prepLegs) == 1 {
				sealedPayload, _ = e.sealSalt(req.WalletID, c, round.RoundSlot, prepLegs[0].nonce, prepLegs[0].saltHex)
			} else {
				recs := make([]pendingLegRecord, 0, len(prepLegs))
				for idx, pl := range prepLegs {
					s, sErr := e.sealSalt(req.WalletID, c, round.RoundSlot, pl.nonce, pl.saltHex)
					if sErr == nil && s != "" {
						recs = append(recs, pendingLegRecord{
							EntryIndex: curBaseIdx + uint32(idx),
							Nonce:      pl.nonce,
							Selection:  pl.leg.Selection,
							AmountSOL:  float64(pl.leg.AmountLamports) / 1e9,
							SaltSealed: s,
						})
					}
				}
				if rawLegs, mErr := json.Marshal(recs); mErr == nil {
					sealedPayload = "legs:" + string(rawLegs)
				}
			}
			if sealedPayload != "" {
				_, _ = e.db.ExecContext(
					ctx,
					`INSERT OR REPLACE INTO mining_pending_commits
					 (review_id, wallet_id, cluster, round_slot, shard_id, page, entry_row, nonce, selection, strategy_id, amount_sol, salt_hex, created_at)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					rev.ID, req.WalletID, c, int64(round.RoundSlot), int(shardID), int(curBaseIdx/onchain.WENMiningPageEntries),
					int(curBaseIdx%onchain.WENMiningPageEntries), int64(prepLegs[0].nonce), int(prepLegs[0].leg.Selection), NormalizeSessionStrategyID(req.StrategyID),
					float64(totalLamports)/1e9, sealedPayload, nowSec,
				)
			}
			return rev, nil, nil
		}
		// Persist write-ahead sealed salt(s) BEFORE ExecuteNativeReview so crashes mid-broadcast never forfeit on reveal.
		waIDs := make([]string, 0, len(prepLegs))
		for idx, pl := range prepLegs {
			entryIndex := curBaseIdx + uint32(idx)
			sel := pl.leg.Selection
			id := e.recordEntryWithID(ctx, req.WalletID, c, round.RoundSlot, shardID, entryIndex/onchain.WENMiningPageEntries, uint8(entryIndex%onchain.WENMiningPageEntries), pl.nonce, false, false, "commit", &sel, NormalizeSessionStrategyID(req.StrategyID), float64(pl.leg.AmountLamports)/1e9, 0, 0, pl.saltHex, "", "broadcasting")
			waIDs = append(waIDs, id)
		}
		entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
		wasBroadcast := entry.TxSignature != "" || entry.State == custody.LedgerBroadcast || entry.State == custody.LedgerConfirmed
		if execErr != nil && !wasBroadcast {
			e.cleanupWriteAheadEntries(ctx, waIDs)
			return rev, nil, execErr
		}
		e.finalizeWriteAheadEntries(ctx, waIDs, entry.TxSignature, entry.State)
		if execErr != nil {
			return rev, &entry, execErr
		}
		return rev, &entry, nil
	}

	rev, entryPtr, stepErr := prepareAndExecBatch(baseEntryIndex)
	// Retry once on concurrent page-rollover collision by refreshing RoundShard.Count on-chain.
	if stepErr != nil && !req.DryRunPreview && !e.fixture && isCommitPageCollisionErr(stepErr) {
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
		if rec, rErr := e.custody.ReconcileLedgerEntry(ctx, req.WalletID, entryPtr.ID); rErr == nil {
			entryPtr = &rec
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

func (e *Engine) finalizeWriteAheadEntries(ctx context.Context, ids []string, sig, status string) {
	if e.db == nil {
		return
	}
	for _, id := range ids {
		if id != "" {
			_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET tx_signature = ?, status = ? WHERE id = ?`, sig, status, id)
		}
	}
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
WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND kind = 'commit' AND revealed = 0`,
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
				for _, pgCand := range []uint32{j.Page, j.Page + 1} {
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
				if raws, _, _, fErr := e.fetchAccountsChunked(ctx, c, walletID, addrs); fErr == nil {
					for idx, raw := range raws {
						if idx < len(keys) && len(raw) == onchain.WENMiningSpacePage {
							if dec, dErr := onchain.DecodeWENMiningPage(raw); dErr == nil {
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
		matchedRevealed := false
		for _, pgCand := range []uint32{j.Page, j.Page + 1} {
			pgAcc := onchainPages[pageKey{shard: j.ShardID, page: pgCand}]
			if pgAcc == nil {
				continue
			}
			for rIdx, row := range pgAcc.Rows {
				if row.Owner == walletPubkey && row.Nonce == j.Nonce {
					j.Page = pgCand
					j.EntryRow = uint8(rIdx)
					if row.Selection != nil {
						matchedRevealed = true
					}
					break
				}
			}
			if matchedRevealed {
				break
			}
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
		rev, err = e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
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
