package wenmining

import (
	"context"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func phaseLabel(p uint8) string {
	switch p {
	case 0:
		return "Bootstrap"
	case 1:
		return "Graduated"
	case 2:
		return "Draining"
	case 3:
		return "Wind-down"
	default:
		return "Bootstrap"
	}
}

func feeSplitForPhase(phase uint8) [4]int {
	if phase == 0 || phase == 2 {
		return [4]int{90, 10, 0, 0}
	}
	return [4]int{72, 13, 10, 5}
}

func (e *Engine) resolveWalletPublicKey(ctx context.Context, walletID string) string {
	clean := strings.TrimSpace(walletID)
	if clean == "" || e.custody == nil {
		return ""
	}
	if w, err := e.custody.GetWallet(ctx, clean); err == nil {
		return w.PublicKey
	}
	return ""
}

// projectStakingStream linearly advances streamRemainingBtc into totalBtcDistributed up to nowSec,
// matching WEN's mining-lean-v1-read-staking.mjs & on-chain staking.rs:37-44 live projection.
func projectStakingStream(distributedAtoms, remainingAtoms uint64, streamLastTs, streamEndTs, nowSec int64) (projDistAtoms, projRemAtoms uint64) {
	return projectStakingStreamWithActive(distributedAtoms, remainingAtoms, 1, streamLastTs, streamEndTs, nowSec)
}

func projectStakingStreamWithActive(distributedAtoms, remainingAtoms, totalActiveStake uint64, streamLastTs, streamEndTs, nowSec int64) (projDistAtoms, projRemAtoms uint64) {
	return projectStakingStreamWithActiveForPhase(distributedAtoms, remainingAtoms, totalActiveStake, streamLastTs, streamEndTs, nowSec, 0)
}

func projectStakingStreamWithActiveForPhase(distributedAtoms, remainingAtoms, totalActiveStake uint64, streamLastTs, streamEndTs, nowSec int64, phase uint8) (projDistAtoms, projRemAtoms uint64) {
	projDistAtoms = distributedAtoms
	projRemAtoms = remainingAtoms
	effectiveEndTs := streamEndTs
	if phase == 3 {
		// In WindDown (phase 3), any remaining BTC reward stream releases immediately.
		effectiveEndTs = nowSec
	}
	if remainingAtoms == 0 || totalActiveStake == 0 || (nowSec <= streamLastTs && nowSec < effectiveEndTs) {
		return projDistAtoms, projRemAtoms
	}
	var released uint64
	if nowSec >= effectiveEndTs || effectiveEndTs <= streamLastTs {
		released = remainingAtoms
	} else {
		elapsed := nowSec - streamLastTs
		dur := effectiveEndTs - streamLastTs
		if elapsed > 0 && dur > 0 {
			num := new(big.Int).Mul(new(big.Int).SetUint64(remainingAtoms), big.NewInt(elapsed))
			released = new(big.Int).Div(num, big.NewInt(dur)).Uint64()
		}
	}
	if released > remainingAtoms {
		released = remainingAtoms
	}
	return distributedAtoms + released, remainingAtoms - released
}

var stakingAccScaleE18 = big.NewInt(1_000_000_000_000_000_000)

// computeClaimableStakingBtcAtoms computes UnclaimedBtc + MasterChef pending BTC reward
// ((activeStake * projectedAccBtcPerSatE18 - rewardDebtBtc) / 1e18), matching
// wen/server/mining-lean-v1-read-staking.mjs:113-143 and on-chain staking.rs:22-72, 111-120.
func computeClaimableStakingBtcAtoms(st *onchain.WENMiningStakingStateAccount, pos *onchain.WENMiningStakePositionAccount, nowSec int64) uint64 {
	return computeClaimableStakingBtcAtomsForPhase(st, pos, nowSec, 0)
}

func computeClaimableStakingBtcAtomsForPhase(st *onchain.WENMiningStakingStateAccount, pos *onchain.WENMiningStakePositionAccount, nowSec int64, phase uint8) uint64 {
	if pos == nil {
		return 0
	}
	total := pos.UnclaimedBtc
	if st == nil || pos.ActiveStake == 0 {
		return total
	}
	projAcc := new(big.Int)
	if st.AccBtcPerSatE18 != nil {
		projAcc.Set(st.AccBtcPerSatE18)
	}
	if st.StreamRemainingBtc > 0 && st.TotalActiveStake > 0 && (nowSec > st.StreamLastTs || phase == 3 || nowSec >= st.StreamEndTs) {
		projDist, _ := projectStakingStreamWithActiveForPhase(
			st.TotalBtcDistributed, st.StreamRemainingBtc, st.TotalActiveStake,
			st.StreamLastTs, st.StreamEndTs, nowSec, phase,
		)
		if projDist > st.TotalBtcDistributed {
			released := projDist - st.TotalBtcDistributed
			deltaAcc := new(big.Int).Mul(new(big.Int).SetUint64(released), stakingAccScaleE18)
			deltaAcc.Div(deltaAcc, new(big.Int).SetUint64(st.TotalActiveStake))
			projAcc.Add(projAcc, deltaAcc)
		}
	}
	grossE18 := new(big.Int).Mul(new(big.Int).SetUint64(pos.ActiveStake), projAcc)
	debtE18 := new(big.Int)
	if pos.RewardDebtBtc != nil {
		debtE18.Set(pos.RewardDebtBtc)
	}
	if grossE18.Cmp(debtE18) > 0 {
		deltaE18 := new(big.Int).Sub(grossE18, debtE18)
		pending := new(big.Int).Div(deltaE18, stakingAccScaleE18)
		if pending.IsUint64() {
			total += pending.Uint64()
		}
	}
	return total
}

// ProtocolStats aggregates global Lean V1 supply, BTC treasury, staking, LP market, all 15 contracts,
// and bootstrap/graduation state.
func (e *Engine) ProtocolStats(ctx context.Context, cluster string) (ProtocolStats, error) {
	c := normalizeCluster(cluster)
	snap := e.readGlobalOnlySnapshot(ctx, c)
	return e.protocolStatsFromSnapshot(ctx, c, snap)
}

func (e *Engine) protocolStatsFromSnapshot(ctx context.Context, c string, snap rpcSnapshot) (ProtocolStats, error) {
	nowSec := e.now().UTC().Unix()
	bind := e.resolveClusterBinding(ctx, c)
	prog := snap.ProgramID
	ledger := snap.LedgerID
	rtAddr, _ := onchain.WENMiningRuntimePDA(prog, ledger)
	issAddr, _ := onchain.WENMiningIssuancePDA(prog, ledger)
	mintAddr := nonEmptyStr(snap.Mint, func() string { m, _ := onchain.WENMiningMintPDA(prog, ledger); return m }())
	lpSolAddr, _ := onchain.WENMiningLPSolPDA(prog, ledger)
	lpSatAddr, _ := onchain.WENMiningLPSatPDA(prog, ledger)
	stAddr, _ := onchain.WENMiningStakingStatePDA(prog, ledger)
	stVaultAddr, _ := onchain.WENMiningStakingVaultPDA(prog, ledger)
	stBtcVaultAddr, _ := onchain.WENMiningStakingBTCVaultPDA(prog, ledger)
	trAddr, _ := onchain.WENMiningTreasuryStatePDA(prog, ledger)
	minerBtcVaultAddr, _ := onchain.WENMiningMinerBTCVaultPDA(prog, ledger)

	btcFallback := onchain.WENMiningDevnetBTCMint
	if c == "mainnet-beta" {
		btcFallback = ""
	}
	out := ProtocolStats{
		Cluster:                c,
		ProgramID:              prog,
		LedgerID:               ledger,
		RuntimeAddress:         rtAddr,
		IssuanceAddress:        issAddr,
		UpgradeAuthority:       snap.UpgradeAuthority,
		UpgradeAuthorityKnown:  snap.UpgradeAuthorityKnown,
		MintAddress:            mintAddr,
		BTCMintAddress:         nonEmptyStr(snap.BTCMint, btcFallback),
		LPSolVaultAddress:      lpSolAddr,
		LPSatVaultAddress:      lpSatAddr,
		StakingAddress:         stAddr,
		StakingVaultAddress:    stVaultAddr,
		StakingBTCVaultAddress: stBtcVaultAddr,
		TreasuryAddress:        trAddr,
		MinerBTCVaultAddress:   minerBtcVaultAddr,
		Phase:                  0,
		PhaseName:              phaseLabel(0),
		MaxSupplySat:           float64(onchain.WENMiningLifetimeSatAtoms) / 1e9,
		LPSolMin:               float64(onchain.WENMiningDefaultLPSolMin) / 1e9,
		LPSatMin:               float64(onchain.WENMiningDefaultLPSatMin) / 1e9,
		BoostMultiplier:        uint8(onchain.WENMiningDefaultBoostMult),
		BoostBudgetSat:         uint32(onchain.WENMiningDefaultBoostBudget),
		TGEBps:                 onchain.WENMiningDefaultTGEBps,
		VestingDurationSec:     onchain.WENMiningBootstrapVestingSec,
		RoundIntervalSec:       onchain.WENMiningRoundIntervalSec,
		FeeSplit:               feeSplitForPhase(0),
		Source:                 snap.Source,
		ObservedAt:             nowSec,
	}

	if snap.Runtime == nil && (snap.Source == "stopped" || snap.Source == "gated") {
		out.Phase = 255
		if snap.Source == "gated" {
			out.PhaseName = "gated"
		} else {
			out.PhaseName = "offline"
		}
		out.LPSolMin = 0
		out.LPSatMin = 0
		out.BoostMultiplier = 0
		out.BoostBudgetSat = 0
		out.FeeSplit = [4]int{}
	}

	if snap.Runtime != nil {
		rt := snap.Runtime
		out.Phase = rt.Phase
		out.PhaseName = phaseLabel(rt.Phase)
		out.FeeSplit = feeSplitForPhase(rt.Phase)
		out.Paused = rt.Paused
		out.BootstrapWinddown = rt.BootstrapWinddown
		if rt.BTCMint != "" {
			out.BTCMintAddress = rt.BTCMint
		}
		out.PoolAddress = rt.Pool
		out.MintedSat = float64(rt.Issuance.Awarded) / 1e9
		out.BoostAwardedSat = float64(rt.Issuance.BoostAwarded) / 1e9
		out.LPSol = float64(rt.LPSol) / 1e9
		out.LPSolMin = float64(rt.LPSolMin) / 1e9
		out.LPSat = float64(rt.LPSat) / 1e9
		out.LPSatMin = float64(rt.LPSatMin) / 1e9
		out.GraduatedAt = rt.GraduatedAt
		out.Epoch = rt.Epoch
		out.TGEBps = rt.TGEBps
		out.VestingDurationSec = rt.VestingDuration
		out.BoostBudgetSat = rt.BoostBudgetSat
		out.BoostMultiplier = rt.BoostMultiplier
	} else if e.fixture {
		out.MintedSat = 148_250.0
		out.CirculatingSupplySat = 148_250.0
		out.BoostAwardedSat = 18_420.0
		out.LPSol = 18.45
		out.LPSat = 6_240.0
		out.UpgradeAuthorityKnown = true
	}

	if snap.SupplyAtoms > 0 {
		out.CirculatingSupplySat = float64(snap.SupplyAtoms) / 1e9
	} else if out.CirculatingSupplySat <= 0 {
		out.CirculatingSupplySat = out.MintedSat
	}

	if snap.Treasury != nil {
		out.BTCTreasurySat = snap.Treasury.TotalBtcBought
		burnedLP := float64(snap.Treasury.TotalLpBurned) / 1e9
		out.LPBurnedLP = burnedLP
		out.LPBurnedSOL = burnedLP
		out.TreasuryBtcSolPending = float64(snap.Treasury.BtcSolPending) / 1e9
		out.TreasuryLpSolPending = float64(snap.Treasury.LpSolPending) / 1e9
	} else if e.fixture {
		out.BTCTreasurySat = 125_000
		out.LPBurnedLP = 2.6
		out.LPBurnedSOL = 2.6
	}

	if snap.Staking != nil {
		out.TotalStakedSat = float64(snap.Staking.TotalActiveStake+snap.Staking.TotalPendingStake) / 1e9
	} else if e.fixture {
		out.TotalStakedSat = 42_500.0
	}
	supplyDenom := out.CirculatingSupplySat
	if supplyDenom <= 0 {
		supplyDenom = out.MintedSat
	}
	if supplyDenom > 0 {
		out.StakedPct = math.Round((out.TotalStakedSat/supplyDenom)*10000) / 100.0
	}

	// Enrich from pinned WEN protocol-stats indexer when reachable (addresses, lpMarket, real 24h volume).
	if idx := e.fetchPinnedProtocolStats(ctx, c, bind); idx != nil {
		if idx.Addresses != nil {
			strAddr := func(k string) string {
				if p := idx.Addresses[k]; p != nil {
					return strings.TrimSpace(*p)
				}
				return ""
			}
			if v := strAddr("issuance"); v != "" {
				out.IssuanceAddress = v
			}
			if _, hasAuth := idx.Addresses["upgradeAuthority"]; hasAuth {
				out.UpgradeAuthorityKnown = true
				out.UpgradeAuthority = strAddr("upgradeAuthority")
			}
			if v := strAddr("raydiumPool"); v != "" && out.PoolAddress == "" {
				out.PoolAddress = v
			}
			if v := strAddr("lpSolVault"); v != "" {
				out.LPSolVaultAddress = v
			}
			if v := strAddr("lpSatVault"); v != "" {
				out.LPSatVaultAddress = v
			}
			if v := strAddr("minerBtcVault"); v != "" {
				out.MinerBTCVaultAddress = v
			}
			if v := strAddr("stakingVault"); v != "" {
				out.StakingVaultAddress = v
			}
			if v := strAddr("stakingBtcVault"); v != "" {
				out.StakingBTCVaultAddress = v
			}
		}
		if idx.LPMarket != nil {
			out.LPMarket = idx.LPMarket
		}
		if idx.Totals24h != nil {
			out.Volume24hSOL = math.Round(parseAtomsFloat(idx.Totals24h.TotalStakeLamports, 1e9)*1000) / 1000
			return out, nil
		}
	}

	if out.LPMarket == nil && out.PoolAddress != "" {
		out.LPMarket = e.fetchDexScreenerMarket(ctx, c, out.PoolAddress, out.MintAddress)
	}

	if !e.fixture {
		if vol24h, ok := e.sumSettledVolume24h(ctx, c, prog, ledger, nowSec-86_400); ok {
			out.Volume24hSOL = math.Round(vol24h*1000) / 1000
			return out, nil
		}
	}

	streak, _ := e.ListStreak(ctx, 48)
	var vol float64
	cutoff := nowSec - 86_400
	for _, s := range streak {
		if e.fixture || s.SettledAt >= cutoff {
			vol += s.PoolSOL
		}
	}
	out.Volume24hSOL = math.Round(vol*1000) / 1000
	return out, nil
}

// buildFixtureLeaderboard provides realistic multi-window data in demo/fixture mode only.
func (e *Engine) buildFixtureLeaderboard(ctx context.Context, cluster, window string, nowSec int64) (LeaderboardResponse, error) {
	streak, err := e.ListStreak(ctx, 48)
	if err != nil {
		return LeaderboardResponse{}, err
	}
	// Deterministic non-flat crowd profiles matching realistic mining behavior.
	crowdPatterns := [][5]float64{
		{0.10, 0.21, 0.37, 0.22, 0.10},
		{0.14, 0.24, 0.30, 0.20, 0.12},
		{0.08, 0.18, 0.42, 0.23, 0.09},
		{0.18, 0.20, 0.26, 0.20, 0.16},
	}
	demoWallets := []struct {
		addr string
		fav  uint8
	}{
		{"7SZLdemoMinerAlpha11111111111111111111111dFzp", 2},
		{"3fMademoMinerBravo22222222222222222222222zXLC", 1},
		{"9pQrdemoMinerGamma33333333333333333333333kLmN", 3},
	}
	// Include any local custody mining wallet first if present in fixture.
	if e.custody != nil {
		if wallets, wErr := e.custody.ListWallets(ctx); wErr == nil {
			for _, w := range wallets {
				if w.Role == custody.RoleMining && w.PublicKey != "" {
					demoWallets[0].addr = w.PublicKey
					break
				}
			}
		}
	}

	roundsDesc := make([]LeaderboardRound, 0, len(streak))
	for i := len(streak) - 1; i >= 0; i-- {
		s := streak[i]
		w := s.WinningRange
		msat := s.MinerSat
		if msat <= 0 {
			msat = 115.0 + float64(i%5)*12.5
		}
		pat := crowdPatterns[i%len(crowdPatterns)]
		var rangeStake [5]float64
		for b := 0; b < 5; b++ {
			rangeStake[b] = math.Round(s.PoolSOL*pat[b]*1e4) / 1e4
		}
		exactStake := rangeStake[w]
		exactWinBps := 0
		if s.PoolSOL > 0 {
			exactWinBps = int(math.Round((exactStake / s.PoolSOL) * 10000.0))
		}
		forf := math.Round((s.PoolSOL-exactStake)*0.10*1e4) / 1e4
		roundBtc := 0.000045
		miners := make([]RoundMinerEntry, 0, len(demoWallets))
		for mi, dw := range demoWallets {
			share := []float64{0.45, 0.35, 0.20}[mi]
			comm := math.Round(s.PoolSOL*share*1e4) / 1e4
			hit := dw.fav == w || (mi == 0 && i%3 == 0)
			exactHits := 0
			ret := comm * 0.90
			mForf := comm * 0.10
			mSat := 0.0
			mBtc := 0.0
			if hit {
				exactHits = 1
				ret = comm * 1.06
				mForf = 0
				mSat = math.Round(msat*share*100) / 100
				mBtc = math.Round(roundBtc*share*1e8) / 1e8
			}
			net := math.Round((ret-comm)*1e4) / 1e4
			roiBps := 0
			if comm > 0 {
				roiBps = int(math.Round((net / comm) * 10000.0))
			}
			favCopy := dw.fav
			miners = append(miners, RoundMinerEntry{
				Address:       dw.addr,
				ShortAddress:  shortB58(dw.addr),
				Entries:       3,
				ExactHits:     exactHits,
				CommittedSOL:  comm,
				ReturnedSOL:   math.Round(ret*1e4) / 1e4,
				NetSOL:        net,
				ForfeitedSOL:  math.Round(mForf*1e4) / 1e4,
				ROIBps:        roiBps,
				EarnedSAT:     mSat,
				EarnedBTC:     mBtc,
				FavoriteRange: &favCopy,
			})
		}
		roundsDesc = append(roundsDesc, LeaderboardRound{
			RoundSlot:        s.RoundSlot,
			Start:            s.SettledAt - onchain.WENMiningRoundIntervalSec,
			Phase:            "bootstrap",
			WinningRange:     &w,
			Code:             s.Code,
			MoveBps:          s.MoveBps,
			InnerBps:         5,
			OuterBps:         20,
			PoolSOL:          s.PoolSOL,
			ExactWinStakeSOL: exactStake,
			ExactWinRateBps:  exactWinBps,
			ForfeituresSOL:   forf,
			EntryCount:       uint32(len(miners) * 3),
			MinerCount:       uint32(len(miners)),
			MinerSat:         msat,
			MinerBtcTotal:    roundBtc,
			MinerBtcSolSOL:   math.Round(forf*0.72*1e6) / 1e6,
			StakingSolSOL:    math.Round(forf*0.13*1e6) / 1e6,
			RangeStakeSOL:    rangeStake,
			CrowdShares:      pat,
			Miners:           miners,
			SettledAt:        s.SettledAt,
		})
	}
	return buildLeaderboardFromSettledRounds(cluster, window, roundsDesc, nowSec, "simulation"), nil
}

// Leaderboard returns protocol & miner rankings across 24h | 7d | 30d | all.
func (e *Engine) Leaderboard(ctx context.Context, cluster, rawWindow string) (LeaderboardResponse, error) {
	c := normalizeCluster(cluster)
	window := strings.ToLower(strings.TrimSpace(rawWindow))
	if window != "24h" && window != "7d" && window != "30d" && window != "all" {
		window = "24h"
	}
	nowSec := e.now().UTC().Unix()
	if e.fixture {
		return e.buildFixtureLeaderboard(ctx, c, window, nowSec)
	}

	bind := e.resolveClusterBinding(ctx, c)
	// 1. Prefer pinned WEN protocol-stats/1 indexer when reachable & binding-verified.
	if idx := e.fetchPinnedProtocolStats(ctx, c, bind); idx != nil {
		return buildLeaderboardFromIndexer(c, window, idx, nowSec), nil
	}

	// 2. Sovereign Solana RPC + SQLite settled ledger fallback (identical WEN math & schema).
	var minSettledAt int64
	switch window {
	case "24h":
		minSettledAt = nowSec - 86_400
	case "7d":
		minSettledAt = nowSec - 7*86_400
	case "30d":
		minSettledAt = nowSec - 30*86_400
	}
	settled, err := e.listSettledRoundsSince(ctx, c, bind.ProgramID, bind.LedgerID, minSettledAt, 2000)
	if err != nil {
		return LeaderboardResponse{}, err
	}
	if len(settled) == 0 {
		// Trigger one fresh on-chain snapshot + bounded sync so first visit is immediately populated.
		snap := e.readGlobalOnlySnapshot(ctx, c)
		if snap.RoundSlot > 0 {
			liveSettled := snap.LiveRaceRound != nil && snap.LiveRaceRound.Stage >= 3
			e.syncRecentRoundsOnChain(ctx, c, "", bind.ProgramID, bind.LedgerID, snap.RoundSlot, 144, liveSettled)
		}
		settled, _ = e.listSettledRoundsSince(ctx, c, bind.ProgramID, bind.LedgerID, minSettledAt, 2000)
	}
	return buildLeaderboardFromSettledRounds(c, window, settled, nowSec, "onchain+ledger"), nil
}

func isPortfolioClaim(it ClaimableRoundItem) bool {
	return !it.HistoryOnly && !(it.SolClaimed && it.BtcClaimed && it.SatAtoms == 0 && it.VestedAtoms == 0 && it.NonceClosed && !it.CanReclaimLp)
}

// Portfolio aggregates wallet SOL/SAT/BTC balances, claimable breakdown, vesting progress, history & sessions.
func (e *Engine) Portfolio(ctx context.Context, cluster, walletID string) (PortfolioResponse, error) {
	c := normalizeCluster(cluster)
	nowSec := e.now().UTC().Unix()
	snap := e.readSnapshot(ctx, c, walletID)
	pub := e.resolveWalletPublicKey(ctx, walletID)

	pStats, _ := e.protocolStatsFromSnapshot(ctx, c, snap)
	sessions, _ := e.ListSessionsForCluster(ctx, c, walletID)
	history, _ := e.ListEntriesForCluster(ctx, c, walletID, 500)
	settledItems, _ := e.ListSettledItemsForCluster(ctx, c, walletID)
	archivedRounds, _ := e.ListArchivedWalletRounds(ctx, c, walletID, 200)
	journalNotes, _ := e.GetJournalNotes(ctx, c, walletID)

	claimItems := make([]ClaimableRoundItem, 0, len(settledItems))
	var claimSOL, claimSAT, vestedSAT, claimBTC float64
	var claimSOLLamports, claimSATAtoms, vestedSATAtoms, claimBTCAtoms uint64
	for i := range settledItems {
		it := &settledItems[i]
		if e.fixture {
			vestedAtoms := onchain.WENMiningVestedBootstrapSat(it.SatAtoms, pStats.Phase, pStats.GraduatedAt, nowSec, pStats.VestingDurationSec, pStats.TGEBps)
			if pStats.Phase == 0 && pStats.GraduatedAt == 0 {
				vestedAtoms = it.SatAtoms
			}
			it.VestedAtoms = vestedAtoms
		}
		if !isPortfolioClaim(*it) {
			continue
		}
		claimItems = append(claimItems, *it)
		if !it.SolClaimed {
			claimSOL += float64(it.SolLamports) / 1e9
			claimSOLLamports += it.SolLamports
		}
		claimSAT += float64(it.SatAtoms) / 1e9
		claimSATAtoms += it.SatAtoms
		vestedSAT += float64(it.VestedAtoms) / 1e9
		vestedSATAtoms += it.VestedAtoms
		if !it.BtcClaimed {
			claimBTC += float64(it.BtcAtoms) / 1e8
			claimBTCAtoms += it.BtcAtoms
			if it.SolEscape || it.PartialDualEscape {
				claimSOL += float64(it.EscapeSolLamports) / 1e9
				claimSOLLamports += it.EscapeSolLamports
			}
		}
	}

	vestPct := 0.0
	var vestEnd int64
	if pStats.Phase == 2 || pStats.Phase == 3 {
		vestPct = 100.0
	} else if pStats.Phase == 1 {
		if pStats.GraduatedAt > 0 && pStats.VestingDurationSec > 0 {
			vestEnd = pStats.GraduatedAt + int64(pStats.VestingDurationSec)
		}
		vestedBps := onchain.WENMiningVestedBootstrapSat(10_000, pStats.Phase, pStats.GraduatedAt, nowSec, pStats.VestingDurationSec, pStats.TGEBps)
		vestPct = float64(vestedBps) / 100.0
	}

	return PortfolioResponse{
		Cluster:              c,
		WalletID:             walletID,
		WalletPublicKey:      pub,
		SolBalanceSOL:        math.Round(snap.WalletSol*1e6) / 1e6,
		SatBalance:           math.Round(snap.WalletSat*1e6) / 1e6,
		BtcBalance:           math.Round(snap.WalletBtc*1e8) / 1e8,
		BalancesReady:        snap.BalancesReady,
		SolBalanceLamports:   snap.WalletSolLamports,
		SatBalanceAtoms:      snap.WalletSatAtoms,
		BtcBalanceAtoms:      snap.WalletBtcAtoms,
		ClaimableSOL:         math.Round(claimSOL*1e6) / 1e6,
		ClaimableSAT:         math.Round(claimSAT*1e4) / 1e4,
		VestedSAT:            math.Round(vestedSAT*1e4) / 1e4,
		ClaimableBTC:         math.Round(claimBTC*1e8) / 1e8,
		ClaimableSolLamports: claimSOLLamports,
		ClaimableSatAtoms:    claimSATAtoms,
		VestedSatAtoms:       vestedSATAtoms,
		ClaimableBtcAtoms:    claimBTCAtoms,
		VestingProgressPct:   math.Round(vestPct*10) / 10,
		VestingEndsAt:        vestEnd,
		ClaimItems:           claimItems,
		SettledItems:         settledItems,
		ArchivedRounds:       archivedRounds,
		Executions:           e.executionReceipts(ctx, e.resolveClusterBinding(ctx, c), historyWallet{id: walletID, pub: pub}),
		JournalNotes:         journalNotes,
		History:              history,
		Sessions:             sessions,
		Source:               snap.Source,
		ObservedAt:           nowSec,
	}, nil
}

// StakingOverview aggregates WEN mining StakingState (with live BTC stream projection) and the user's StakePosition.
func (e *Engine) StakingOverview(ctx context.Context, cluster, walletID string) (StakingOverviewResponse, error) {
	c := normalizeCluster(cluster)
	nowSec := e.chainNowUnix()
	snap := e.readSnapshot(ctx, c, walletID)
	prog := snap.ProgramID
	ledger := snap.LedgerID
	stAddr, _ := onchain.WENMiningStakingStatePDA(prog, ledger)
	pub := e.resolveWalletPublicKey(ctx, walletID)
	var posAddr string
	if pub != "" {
		posAddr, _ = onchain.WENMiningStakePositionPDA(prog, ledger, pub)
	}

	out := StakingOverviewResponse{
		WalletID:         walletID,
		Cluster:          c,
		StakingAddress:   stAddr,
		PositionAddress:  posAddr,
		MinStakeSat:      float64(onchain.WENMiningMinStakeAtoms) / 1e9,
		WalletSatBalance: snap.WalletSat,
		WalletSatAtoms:   strconv.FormatUint(snap.WalletSatAtoms, 10),
		WalletBtcBalance: snap.WalletBtc,
		WalletBtcAtoms:   strconv.FormatUint(snap.WalletBtcAtoms, 10),
		Source:           snap.Source,
		ObservedAt:       nowSec,
	}
	var rtPhase uint8
	if snap.Runtime == nil && (snap.Source == "stopped" || snap.Source == "gated") {
		out.Phase = 255
	}
	if snap.Runtime != nil {
		rtPhase = snap.Runtime.Phase
		out.Phase = snap.Runtime.Phase
		out.Paused = snap.Runtime.Paused
	}
	if snap.Staking != nil {
		projDist, projRem := projectStakingStreamWithActiveForPhase(
			snap.Staking.TotalBtcDistributed,
			snap.Staking.StreamRemainingBtc,
			snap.Staking.TotalActiveStake,
			snap.Staking.StreamLastTs,
			snap.Staking.StreamEndTs,
			nowSec,
			rtPhase,
		)
		out.TotalActiveSat = float64(snap.Staking.TotalActiveStake) / 1e9
		out.TotalActiveSatAtoms = strconv.FormatUint(snap.Staking.TotalActiveStake, 10)
		out.TotalPendingSat = float64(snap.Staking.TotalPendingStake) / 1e9
		out.TotalPendingSatAtoms = strconv.FormatUint(snap.Staking.TotalPendingStake, 10)
		out.PendingSolForBtc = float64(snap.Staking.PendingSolForBtc) / 1e9
		out.TotalBtcDistributed = float64(projDist) / 1e8
		out.TotalBtcDistributedAtoms = strconv.FormatUint(projDist, 10)
		out.StreamRemainingBtc = float64(projRem) / 1e8
		out.StreamRemainingBtcAtoms = strconv.FormatUint(projRem, 10)
		out.StreamLastTs = snap.Staking.StreamLastTs
		out.StreamEndTs = snap.Staking.StreamEndTs
	} else if e.fixture {
		out.TotalActiveSat = 38_400.0
		out.TotalPendingSat = 4_100.0
		out.PendingSolForBtc = 0.42
		out.TotalBtcDistributed = 0.0842
		out.StreamRemainingBtc = 0.0045
		out.StreamLastTs = nowSec - 3600
		out.StreamEndTs = nowSec + 14400
	}
	if snap.Treasury != nil {
		out.TreasuryLpBurned = float64(snap.Treasury.TotalLpBurned) / 1e9
		out.TreasuryBtcBought = snap.Treasury.TotalBtcBought
	}
	if snap.StakeAbsent {
		out.UserActiveSatAtoms = "0"
		out.UserPendingSatAtoms = "0"
		out.ClaimableBtcAtoms = "0"
	}
	if snap.StakePos != nil {
		claimAtoms := computeClaimableStakingBtcAtomsForPhase(snap.Staking, snap.StakePos, nowSec, rtPhase)
		out.UserActiveSat = float64(snap.StakePos.ActiveStake) / 1e9
		out.UserActiveSatAtoms = strconv.FormatUint(snap.StakePos.ActiveStake, 10)
		out.UserPendingSat = float64(snap.StakePos.PendingStake) / 1e9
		out.UserPendingSatAtoms = strconv.FormatUint(snap.StakePos.PendingStake, 10)
		out.PendingMatureAt = snap.StakePos.PendingMatureAt
		out.CanActivate = snap.StakePos.PendingStake > 0 && nowSec >= snap.StakePos.PendingMatureAt
		out.ClaimableBtc = float64(claimAtoms) / 1e8
		if snap.Staking != nil && snap.Runtime != nil {
			out.ClaimableBtcAtoms = strconv.FormatUint(claimAtoms, 10)
		}
	}
	if out.TotalActiveSat > 0 && out.UserActiveSat > 0 {
		out.SharePct = math.Round((out.UserActiveSat/out.TotalActiveSat)*10000) / 100.0
	}
	return out, nil
}

func shortB58(addr string) string {
	if len(addr) <= 10 {
		return addr
	}
	return addr[:4] + "…" + addr[len(addr)-4:]
}
