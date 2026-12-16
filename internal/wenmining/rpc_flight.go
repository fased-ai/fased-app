package wenmining

import (
	"sync"

	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	globalSnapshotTTLSec          int64 = 15
	globalSnapshotWSHealthyTTLSec int64 = 45
	walletSnapshotTTLSec          int64 = 15
	progAuthorityTTLSec           int64 = 900 // 15m (BPF upgrade authority rarely changes; read with 45B dataSlice)
	roundItemsCacheTTLSec         int64 = 30
	streakSyncThrottleSec         int64 = 30
	autoSweepFallbackIntervalSec  int64 = 900 // 15m fallback when no claim/unstake happened
	bpfProgramDataSliceLen        int   = 45  // DecodeBPFUpgradeAuthority only reads bytes [0:45]
	revealedDepthCacheTTLSec      int64 = 10
	fcodBuybackCacheTTLSec        int64 = 180
	fcodBuybackFallbackTTLSec     int64 = 1800
	fcodBuybackErrorTTLSec        int64 = 120
)

// callFlight is a zero-dependency generic singleflight coalescer.
type callFlight[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

type flightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

func (g *callFlight[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*flightCall[T])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-c.done
		return c.val, c.err
	}
	c := &flightCall[T]{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(c.done)
	}()

	c.val, c.err = fn()
	return c.val, c.err
}

type cachedGlobalSnapshot struct {
	fetchedAt     int64
	fullFetchedAt int64
	contextSlot   uint64
	runtimeSlot   uint64
	stakingSlot   uint64
	roundSlot     uint64
	shardSlot     uint64
	liveRaceSlot  uint64
	cluster       string
	data          rpcSnapshot
}

type cachedWalletOverlay struct {
	fetchedAt         int64
	cluster           string
	walletID          string
	stakePos          *onchain.WENMiningStakePositionAccount
	stakeAbsent       bool
	balancesReady     bool
	walletSol         float64
	walletSat         float64
	walletBtc         float64
	walletSolLamports uint64
	walletSatAtoms    uint64
	walletBtcAtoms    uint64
}

type cachedProgramAuthority struct {
	fetchedAt int64
	authority string
	known     bool
}

type cachedRoundItems struct {
	fetchedAt      int64
	cluster        string
	walletID       string
	allItems       []ClaimableRoundItem
	claimableItems []ClaimableRoundItem
}

type cachedRevealedDepth struct {
	fetchedAt     int64
	crowdPool     [5]float64
	totalRevealed float64
	hasData       bool
}

type cachedFcodBuybacks struct {
	fetchedAt        int64
	epochCount       uint64
	hasEpoch         bool
	isError          bool
	events           []FcodBuybackEvent
	totalBuybackSol  float64
	totalBuybackFcod float64
}
