package wenmining

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestWENMiningClassifyOpenCloseExactBoundaries(t *testing.T) {
	open := uint64(10_000_000) // $100,000.00
	cases := []struct {
		name      string
		closeP2   uint64
		wantRange uint8
		wantBps   int
	}{
		{"below -20bps -> A", open - 20_001, 0, -20},
		{"exact -20bps -> B", open - 20_000, 1, -20},
		{"below -5bps -> B", open - 5_001, 1, -5},
		{"exact -5bps -> C", open - 5_000, 2, -5},
		{"flat -> C", open, 2, 0},
		{"below +5bps -> C", open + 4_999, 2, 5},
		{"exact +5bps -> D (strict <)", open + 5_000, 3, 5},
		{"below +20bps -> D", open + 19_999, 3, 20},
		{"exact +20bps -> E (strict <)", open + 20_000, 4, 20},
	}
	for _, tc := range cases {
		gotRange, gotBps, ok := onchain.WENMiningClassifyOpenClose(open, tc.closeP2, 5, 20)
		if !ok {
			t.Fatalf("%s: expected ok=true", tc.name)
		}
		if gotRange != tc.wantRange {
			t.Errorf("%s: got range %d want %d (bps=%d)", tc.name, gotRange, tc.wantRange, gotBps)
		}
	}
}

func TestSPLMintAndBPFUpgradeAuthorityDecoders(t *testing.T) {
	mint := make([]byte, 82)
	binary.LittleEndian.PutUint64(mint[36:44], 1_400_500_000_000)
	sup, ok := onchain.DecodeSPLMintSupplyLE(mint)
	if !ok || sup != 1_400_500_000_000 {
		t.Fatalf("DecodeSPLMintSupplyLE = (%d, %v)", sup, ok)
	}

	// Revoked BPF ProgramData (tag=3, option=0)
	pdRevoked := make([]byte, 45)
	binary.LittleEndian.PutUint32(pdRevoked[0:4], 3)
	pdRevoked[12] = 0
	auth, known := onchain.DecodeBPFUpgradeAuthority(pdRevoked)
	if !known || auth != "" {
		t.Fatalf("revoked authority got (%q, %v)", auth, known)
	}

	// Active authority (tag=3, option=1)
	pdActive := make([]byte, 45)
	binary.LittleEndian.PutUint32(pdActive[0:4], 3)
	pdActive[12] = 1
	for i := 13; i < 45; i++ {
		pdActive[i] = byte(i)
	}
	auth, known = onchain.DecodeBPFUpgradeAuthority(pdActive)
	if !known || auth == "" {
		t.Fatalf("active authority got (%q, %v)", auth, known)
	}
}

func TestProjectStakingStream(t *testing.T) {
	dist, rem := projectStakingStream(1000, 4000, 100, 500, 300)
	if dist != 3000 || rem != 2000 {
		t.Fatalf("mid-stream projection got dist=%d rem=%d, want 3000/2000", dist, rem)
	}
	distEnd, remEnd := projectStakingStream(1000, 4000, 100, 500, 999)
	if distEnd != 5000 || remEnd != 0 {
		t.Fatalf("post-end projection got dist=%d rem=%d, want 5000/0", distEnd, remEnd)
	}
}

func TestPinnedProtocolStatsBindingAndFallback(t *testing.T) {
	progKey, err := onchain.Key(onchain.WENMiningDevnetProgramID)
	if err != nil {
		t.Fatalf("program key: %v", err)
	}
	ledgerKey, err := onchain.Key(onchain.WENMiningDevnetLedgerID)
	if err != nil {
		t.Fatalf("ledger key: %v", err)
	}
	// Trim leading zeros like WEN bigint hex serializer to verify left-padding!
	progHex := hex.EncodeToString(progKey)
	for len(progHex) > 60 && progHex[0] == '0' {
		progHex = progHex[1:]
	}
	ledgerHex := hex.EncodeToString(ledgerKey)

	goodPayload := map[string]any{
		"schema":       wenProtocolStatsSchema,
		"observedAtMs": time.Now().UnixMilli(),
		"roundCount":   150,
		"source":       "rpc-verified",
		"identity": map[string]any{
			"binding": map[string]string{
				"program": progHex,
				"ledger":  ledgerHex,
			},
		},
		"addresses": map[string]any{
			"program":          onchain.WENMiningDevnetProgramID,
			"ledger":           onchain.WENMiningDevnetLedgerID,
			"upgradeAuthority": nil,
		},
		"totals24h": map[string]any{
			"rounds":                    101,
			"entries":                   20,
			"uniqueWallets":             2,
			"totalStakeLamports":        "2500000000",
			"exactWinningStakeLamports": "625000000",
			"avgWinRateBps":             2500,
			"rewardRatioBps":            750,
			"avgPoolLamports":           "24752475",
			"forfeituresLamports":       "187500000",
			"minerSatAtoms":             "120500000000",
			"minerBtcTotalAtoms":        "4500",
			"crowdRangeStakeLamports":   []string{"200000000", "500000000", "1000000000", "500000000", "300000000"},
			"winningRangeCounts":        []int{3, 25, 46, 23, 4},
		},
		"totalsAllTime": map[string]any{
			"rounds":                    150,
			"entries":                   60,
			"uniqueWallets":             3,
			"totalStakeLamports":        "23565000000",
			"exactWinningStakeLamports": "3880000000",
			"avgWinRateBps":             1646,
			"rewardRatioBps":            781,
			"avgPoolLamports":           "157100000",
			"forfeituresLamports":       "1841916197",
			"minerSatAtoms":             "744057187385",
			"minerBtcTotalAtoms":        "45148",
			"crowdRangeStakeLamports":   []string{"4790000000", "3890000000", "4780000000", "2880000000", "3850000000"},
			"winningRangeCounts":        []int{4, 41, 62, 35, 8},
		},
		"seriesAllTime": []map[string]any{
			{
				"startSlot":           "0",
				"endSlot":             "209",
				"startSec":            time.Now().Unix() - 1200,
				"rounds":              5,
				"stakeLamports":       "12150000000",
				"forfeituresLamports": "934121720",
				"avgWinRateBps":       1646,
				"avgMiners":           0.8,
				"minerSatAtoms":       "691587205481",
				"minerBtcTotalAtoms":  "0",
			},
		},
		"leaderboardAllTime": []map[string]any{
			{
				"wallet":             "3fMademoMinerBravo22222222222222222222222zXLC",
				"rounds":             10,
				"entries":            53,
				"exactHits":          10,
				"winRounds":          8,
				"lossRounds":         2,
				"hitRateBps":         1830,
				"currentStreak":      4,
				"bestStreak":         4,
				"stakeLamports":      "21200000000",
				"returnedLamports":   "19600000000",
				"netSolLamports":     "-1600000000",
				"forfeitedLamports":  "1600000000",
				"roiBps":             -748,
				"satAtoms":           "744057187385",
				"btcAtoms":           "45148",
				"favoriteRange":      0,
				"rangeCounts":        []int{3, 1, 2, 0, 1},
				"rangeStakeLamports": []string{"1000000000", "200000000", "400000000", "0", "200000000"},
				"bestRoundSlot":      "209",
				"worstRoundSlot":     nil,
			},
		},
		"recentRoundsWithMiners": []map[string]any{
			{
				"roundSlot":           "209",
				"start":               time.Now().Unix() - 1200,
				"phase":               "normal",
				"rangeInnerBps":       5,
				"rangeOuterBps":       20,
				"openP2":              "5931958",
				"closeP2":             "5928750",
				"moveBps":             13,
				"winningRange":        3,
				"winningLetter":       "D",
				"entryCount":          5,
				"uniqueMiners":        2,
				"totalStakeLamports":  "1500000000",
				"exactWinRateBps":     3333,
				"forfeituresLamports": "100000000",
				"minerSatAtoms":       "28500000000",
				"minerBtcTotalAtoms":  "1200",
				"rangeStakeLamports":  []string{"100000000", "200000000", "500000000", "500000000", "200000000"},
			},
		},
	}

	var serveSpoofed bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if serveSpoofed {
			spoof := map[string]any{
				"schema": wenProtocolStatsSchema,
				"identity": map[string]any{
					"binding": map[string]string{
						"program": "1111111111111111111111111111111111111111111111111111111111111111",
						"ledger":  ledgerHex,
					},
				},
			}
			_ = json.NewEncoder(w).Encode(spoof)
			return
		}
		_ = json.NewEncoder(w).Encode(goodPayload)
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		ProtocolStatsURLs: map[string][]string{
			"devnet": {srv.URL},
		},
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	lb, err := eng.Leaderboard(context.Background(), "devnet", "all")
	if err != nil {
		t.Fatalf("Leaderboard: %v", err)
	}
	if lb.Source != "wen-indexer" {
		t.Fatalf("expected source=wen-indexer, got %q", lb.Source)
	}
	if lb.TotalRoundCount != 150 || lb.RoundsCnt != 150 || lb.MinersCnt != 3 {
		t.Fatalf("unexpected totals: total=%d rounds=%d miners=%d", lb.TotalRoundCount, lb.RoundsCnt, lb.MinersCnt)
	}
	if len(lb.Winners) != 1 || lb.Winners[0].BestStreak != 4 || lb.Winners[0].ROIBps != -748 {
		t.Fatalf("unexpected winner row: %+v", lb.Winners)
	}
	if lb.Winners[0].RangeCounts[0] != 3 || lb.Winners[0].RangeStakeSOL[0] != 1.0 || lb.Winners[0].RangeStakeSOL[2] != 0.4 {
		t.Fatalf("expected mapped rangeCounts & rangeStakeSol on winner row, got counts=%v stake=%v", lb.Winners[0].RangeCounts, lb.Winners[0].RangeStakeSOL)
	}
	if len(lb.Windows) != 4 || lb.Windows["24h"].AvgWinRateBps != 2500 {
		t.Fatalf("expected 4 windows with 24h winRate 2500, got %+v", lb.Windows["24h"])
	}
	if len(lb.Rounds) != 1 || lb.Rounds[0].RoundSlot != 209 || lb.Rounds[0].MinerCount != 2 {
		t.Fatalf("unexpected recent round: %+v", lb.Rounds)
	}

	// Spoofed binding must be rejected strictly.
	serveSpoofed = true
	eng.cacheMu.Lock()
	eng.indexerCache = make(map[string]cachedIndexerPayload)
	eng.cacheMu.Unlock()
	if got := eng.fetchPinnedProtocolStats(context.Background(), "devnet", eng.resolveClusterBinding(context.Background(), "devnet")); got != nil {
		t.Fatalf("expected spoofed binding payload to be rejected, got non-nil")
	}
}

func TestFixtureLeaderboardMultiWindowAndProtocolStats15Addresses(t *testing.T) {
	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	ps, err := eng.ProtocolStats(context.Background(), "devnet")
	if err != nil {
		t.Fatalf("ProtocolStats: %v", err)
	}
	for name, addr := range map[string]string{
		"programId":              ps.ProgramID,
		"ledgerId":               ps.LedgerID,
		"runtimeAddress":         ps.RuntimeAddress,
		"issuanceAddress":        ps.IssuanceAddress,
		"mintAddress":            ps.MintAddress,
		"btcMintAddress":         ps.BTCMintAddress,
		"lpSolVaultAddress":      ps.LPSolVaultAddress,
		"lpSatVaultAddress":      ps.LPSatVaultAddress,
		"treasuryAddress":        ps.TreasuryAddress,
		"minerBtcVaultAddress":   ps.MinerBTCVaultAddress,
		"stakingAddress":         ps.StakingAddress,
		"stakingVaultAddress":    ps.StakingVaultAddress,
		"stakingBtcVaultAddress": ps.StakingBTCVaultAddress,
	} {
		if addr == "" {
			t.Errorf("expected non-empty %s in ProtocolStats", name)
		}
	}
	if ps.FeeSplit != [4]int{90, 10, 0, 0} {
		t.Errorf("bootstrap fee split = %v, want [90 10 0 0]", ps.FeeSplit)
	}

	lb, err := eng.Leaderboard(context.Background(), "devnet", "24h")
	if err != nil {
		t.Fatalf("Leaderboard: %v", err)
	}
	if len(lb.Windows) != 4 || len(lb.Series) == 0 || len(lb.Winners) == 0 || len(lb.Rounds) == 0 {
		t.Fatalf("expected populated fixture leaderboard: windows=%d series=%d winners=%d rounds=%d",
			len(lb.Windows), len(lb.Series), len(lb.Winners), len(lb.Rounds))
	}
	if lb.Rounds[0].CrowdShares == [5]float64{0.2, 0.2, 0.2, 0.2, 0.2} {
		t.Errorf("fixture crowdShares must not be flat 20%%")
	}
	if len(lb.Rounds[0].Miners) == 0 {
		t.Errorf("expected per-round miners in fixture rounds")
	}
}
