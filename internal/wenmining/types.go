package wenmining

import (
	"context"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

// CandleProvider supplies external BTC OHLCV candles from Fased's marketdata engine.
type CandleProvider func(ctx context.Context, interval string, limit int) ([]CandleBar, string, error)

// FeedProvider supplies live free-USD BTC/USD candles and quote telemetry
// (Kraken WS v2 primary -> Coinbase WS failover -> Bitstamp REST backfill).
type FeedProvider interface {
	GetCandles(ctx context.Context, interval string, limit int) (CandleResponse, error)
	LiveQuote(ctx context.Context) (open10m float64, mark float64, moveBps int, stale bool, ok bool)
}

// Config initializes the Lean V1 (WEN mining) mining engine.
type Config struct {
	DataDir              string
	Custody              custody.Backend
	DevnetRPCURL         string
	CandleProvider       CandleProvider
	FeedProvider         FeedProvider
	KEKSource            providersecrets.Source // optional protected key source for commit salt sealing
	ManifestURLs         []string               // optional manifest endpoint override list (tests)
	ProtocolStatsURLs    map[string][]string    // optional per-cluster WEN protocol-stats indexer URLs
	KeeperInterval       time.Duration          // optional self-keeper poll cadence (defaults to 10s)
	ManifestSyncInterval time.Duration          // optional manifest sync interval (defaults to 6h)
	FixtureMode          bool
	FixtureFunding       func(walletID string) FundingQuote // Isolated fixture wallets only.
	RequireActivation    bool                               // live installs default mining_enabled=false & self_keeper_enabled=false until user activates
	DefaultDevnetProfile string                             // "qa" | "release" (defaults to "release" in isolated unit tests, "qa" in live Core Store)
	MiningRPCGate        custody.MiningRPCGate
	OnRPCUsage           func(host, method string, credits int64) // optional telemetry/quota callback for direct RPC calls
	CheckRPCQuota        func(host, method string) error          // optional fail-closed quota guard evaluated before upstream RPC calls
	ResolveSolanaRPC     func(cluster string) (rawURL string, host string, ok bool)
	HTTPClient           any // optional *http.Client
	Now                  any // optional func() time.Time
}

// StrategyPreset defines a named 80-range distribution shape matching WEN's allocation curve.
type StrategyPreset struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Mode        string    `json:"mode"` // neutral | directional | defensive
	Buckets     [5]uint16 `json:"bucketsBps"`
	Curve       []float64 `json:"curve"` // 80 normalized bars summing to 1.0
}

// StrategyUTCWindow restricts mining commits to an inclusive-start, exclusive-end UTC minute window [0..1440].
type StrategyUTCWindow struct {
	StartMinute int `json:"startMinute"`
	EndMinute   int `json:"endMinute"`
}

// StrategyCondition evaluates recent BTC candle/return regimes with zero lookahead.
type StrategyCondition struct {
	Metric          string  `json:"metric"`          // realizedVolBps | returnBps
	LookbackMinutes int     `json:"lookbackMinutes"` // e.g. 30, 60, 240, 720, 1440
	Operator        string  `json:"operator"`        // lte | gte
	ValueBps        float64 `json:"valueBps"`
}

// StrategyRule overrides bucket weights when all conditions match before round start.
type StrategyRule struct {
	When       []StrategyCondition `json:"when,omitempty"`
	WeightsBps [5]uint16           `json:"weightsBps"`
	Preset     string              `json:"preset,omitempty"`
}

// StrategySchedule stores multi-round cadence, cooldown, and daily session caps.
type StrategySchedule struct {
	Rounds             int     `json:"rounds,omitempty"`
	Cadence            int     `json:"cadence,omitempty"`
	CooldownRounds     int     `json:"cooldownRounds,omitempty"`
	MaxRoundsPerUtcDay int     `json:"maxRoundsPerUtcDay,omitempty"`
	EveryNthRound      int     `json:"everyNthRound,omitempty"`
	MaxRoundsTotal     int     `json:"maxRoundsTotal,omitempty"`
	Hours              int     `json:"hours,omitempty"`
	PerRoundSol        float64 `json:"perRoundSol,omitempty"`
}

// SavedStrategy represents a user-saved or imported allocation strategy.
type SavedStrategy struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Mode        string              `json:"mode"`
	Buckets     [5]uint16           `json:"bucketsBps"`
	Curve       []float64           `json:"curve"`
	UTCWindows  []StrategyUTCWindow `json:"utcWindows,omitempty"`
	Conditions  []StrategyCondition `json:"conditions,omitempty"`
	Rules       []StrategyRule      `json:"rules,omitempty"`
	Schedule    *StrategySchedule   `json:"schedule,omitempty"`
	Pipeline    *PipelineSpec       `json:"pipeline,omitempty"`
	Source      string              `json:"source"` // custom | import | preset
	CreatedAt   int64               `json:"createdAt"`
	UpdatedAt   int64               `json:"updatedAt"`
}

// RoundBucket summarizes pooled SOL and implied EV for one of the 5 WEN mining settlement ranges (A..E).
type RoundBucket struct {
	Index      uint8   `json:"index"` // 0..4
	Code       string  `json:"code"`  // A..E
	Label      string  `json:"label"` // <-20bps, -20..-5bps, -5..+5bps, +5..+20bps, >+20bps
	PoolSOL    float64 `json:"poolSol"`
	CrowdShare float64 `json:"crowdShare"`
	ModelProb  float64 `json:"modelProb"`
	EVMultiple float64 `json:"evMultiple"`
}

// LiveRoundPool describes the observed race, independent of the entry window.
// A missing snapshot is different from a confirmed empty pool.
type LiveRoundPool struct {
	RoundSlot uint64  `json:"roundSlot"`
	PoolSOL   float64 `json:"poolSol"`
	Entries   uint32  `json:"entries"`
}

// RoundTelemetry captures the current or historical WEN mining round window.
type RoundTelemetry struct {
	Cluster               string         `json:"cluster"`
	ProgramID             string         `json:"programId"`
	LedgerID              string         `json:"ledgerId"`
	Epoch                 int64          `json:"epoch,omitempty"`
	RoundSlot             uint64         `json:"roundSlot"`
	Phase                 string         `json:"phase"` // commit | reveal | locked | settle | settled
	EndsAt                int64          `json:"endsAt"`
	RemainingSec          int64          `json:"remainingSec"`
	LivePool              *LiveRoundPool `json:"livePool,omitempty"`
	LiveRaceSlot          uint64         `json:"liveRaceSlot,omitempty"`
	LiveRaceStartSec      int64          `json:"liveRaceStartSec,omitempty"`
	LiveRaceEndSec        int64          `json:"liveRaceEndSec,omitempty"`
	LiveOracleOpenUSD     float64        `json:"liveOracleOpenUsd,omitempty"`
	LiveRaceInnerBps      int            `json:"liveRaceInnerBps,omitempty"`
	LiveRaceOuterBps      int            `json:"liveRaceOuterBps,omitempty"`
	OpenPriceUSD          float64        `json:"openPriceUsd"`
	MarkPriceUSD          float64        `json:"markPriceUsd"`
	MoveBps               int            `json:"moveBps"`
	WinningRange          *uint8         `json:"winningRange,omitempty"`
	InnerBps              int            `json:"innerBps"`
	OuterBps              int            `json:"outerBps"`
	TotalPoolSOL          float64        `json:"totalPoolSol"`
	MinerCount            uint32         `json:"minerCount"`
	BTCVaultSat           uint64         `json:"btcVaultSat,omitempty"`
	CrowdHidden           bool           `json:"crowdHidden,omitempty"`
	Buckets               []RoundBucket  `json:"buckets"`
	Source                string         `json:"source"` // devnet-rpc | mainnet-rpc | cached | simulation
	BPFVerified           bool           `json:"bpfVerified"`
	DeployedSHA256        string         `json:"deployedSha256"`
	RoundAvailable        bool           `json:"roundAvailable"`
	CanOpenRound          bool           `json:"canOpenRound,omitempty"`
	PublicOpenInSec       int64          `json:"publicOpenInSec,omitempty"`
	OracleQuorumThreshold uint8          `json:"oracleQuorumThreshold,omitempty"`
	OracleOpenVotes       uint8          `json:"oracleOpenVotes,omitempty"`
	OracleCloseVotes      uint8          `json:"oracleCloseVotes,omitempty"`
	OracleHealthy         bool           `json:"oracleHealthy,omitempty"`
	UsingPublicFallback   bool           `json:"usingPublicFallback,omitempty"`
	DevnetProfile         string         `json:"devnetProfile,omitempty"`
}

// StreakEntry records one settled round chip for the 24-round streak strip.
type StreakEntry struct {
	RoundSlot    uint64  `json:"roundSlot"`
	WinningRange uint8   `json:"winningRange"` // 0..4
	Code         string  `json:"code"`         // A..E
	MoveBps      int     `json:"moveBps"`
	PoolSOL      float64 `json:"poolSol"`
	OpenPriceUSD float64 `json:"openPriceUsd,omitempty"`
	ClosePrice   float64 `json:"closePriceUsd,omitempty"`
	InnerBps     int     `json:"innerBps,omitempty"`
	OuterBps     int     `json:"outerBps,omitempty"`
	MinerSat     float64 `json:"minerSat,omitempty"`
	UserStaked   bool    `json:"userStaked,omitempty"`
	UserWon      bool    `json:"userWon,omitempty"`
	SatReward    float64 `json:"satReward,omitempty"`
	SettledAt    int64   `json:"settledAt"`
}

// CandleBar represents one BTC/USD chart candle synced to 10m mining round windows.
type CandleBar struct {
	Time         int64   `json:"time"` // unix seconds
	Open         float64 `json:"open"`
	High         float64 `json:"high"`
	Low          float64 `json:"low"`
	Close        float64 `json:"close"`
	Volume       float64 `json:"volume"`
	RoundSlot    uint64  `json:"roundSlot,omitempty"`
	MoveBps      int     `json:"moveBps,omitempty"`
	WinningRange *uint8  `json:"winningRange,omitempty"`
}

// CandleResponse bundles chart candles and live USD feed health/quote metadata.
type CandleResponse struct {
	Interval          string      `json:"interval"`
	Symbol            string      `json:"symbol"`
	Source            string      `json:"source"`
	ActiveFeed        string      `json:"activeFeed,omitempty"`
	Connection        string      `json:"connection,omitempty"`
	Stale             bool        `json:"stale,omitempty"`
	Fixture           bool        `json:"fixture,omitempty"`
	ObservedAtMs      int64       `json:"observedAtMs,omitempty"`
	LivePrice         float64     `json:"livePrice,omitempty"`
	Bid               float64     `json:"bid,omitempty"`
	Ask               float64     `json:"ask,omitempty"`
	Change24hPct      *float64    `json:"change24hPct,omitempty"`
	Volume24h         *float64    `json:"volume24h,omitempty"`
	High24h           *float64    `json:"high24h,omitempty"`
	Low24h            *float64    `json:"low24h,omitempty"`
	OracleRefPriceUSD float64     `json:"oracleRefPriceUsd,omitempty"`
	OracleAgreeing    int         `json:"oracleAgreeing,omitempty"`
	Candles           []CandleBar `json:"candles"`
}

// SessionFundingHold belongs to one scheduled entry. It never reserves
// funds, advances the schedule or prevents reveal and claim processing.
type SessionFundingHold struct {
	RoundSlot     uint64 `json:"roundSlot"`
	ShortLamports uint64 `json:"shortLamports,string"`
	RetryAt       int64  `json:"retryAt"`
}

// SessionRecord tracks an active or closed local/managed WEN mining session.
type SessionRecord struct {
	// Nonempty only for sessions started under an explicit wallet grant.
	SessionPolicyHash  string              `json:"sessionPolicyHash,omitempty"`
	ID                 string              `json:"id"`
	WalletID           string              `json:"walletId"`
	WalletHandle       string              `json:"walletHandle"`
	Cluster            string              `json:"cluster"`
	StrategyID         string              `json:"strategyId"`
	StrategyVersion    int64               `json:"strategyVersion,omitempty"`
	Mode               string              `json:"mode"`         // manual | semi_auto | auto
	Status             string              `json:"status"`       // active | paused | stopped | closed
	ScheduleMode       string              `json:"scheduleMode"` // every | choose | cycle | random
	HorizonLabel       string              `json:"horizonLabel"` // 4h | 12h | 24h | 7d | 30d
	ScheduleHours      int                 `json:"scheduleHours,omitempty"`
	ScheduleCadence    int                 `json:"scheduleCadence,omitempty"`
	ScheduleCycleOn    int                 `json:"scheduleCycleOn,omitempty"`
	ScheduleCycleOff   int                 `json:"scheduleCycleOff,omitempty"`
	SchedulePerDay     int                 `json:"schedulePerDay,omitempty"`
	ScheduleSeed       string              `json:"scheduleSeed,omitempty"`
	StartMode          string              `json:"startMode"` // now | next | plus2
	SelectedSlots      []uint64            `json:"selectedSlots,omitempty"`
	RoundsCount        int                 `json:"roundsCount"`
	PerRoundSOL        float64             `json:"perRoundSol"`
	DepositSOL         float64             `json:"depositSol"`
	RollingBudget      bool                `json:"rollingBudget"`
	SkipRiskWarning    string              `json:"skipRiskWarning,omitempty"`
	TotalCommitted     float64             `json:"totalCommittedSol"`
	TotalClaimedSOL    float64             `json:"totalClaimedSol"`
	TotalClaimedSAT    float64             `json:"totalClaimedSat"`
	RoundsPlayed       int                 `json:"roundsPlayed"`
	AutoClaim          bool                `json:"autoClaim"`
	StopOnReversal     bool                `json:"stopOnReversal"`
	Curve              []float64           `json:"curve"`
	Pipeline           *PipelineSpec       `json:"pipeline,omitempty"`
	StartSlot          uint64              `json:"startSlot,omitempty"`
	LastPipelineBranch string              `json:"lastPipelineBranch,omitempty"`
	SessionRef         uint64              `json:"sessionRef,omitempty"`
	LastRoundSlot      uint64              `json:"lastRoundSlot,omitempty"`
	LastTxSignature    string              `json:"lastTxSignature,omitempty"`
	LastDecision       string              `json:"lastDecision,omitempty"`
	FundingHold        *SessionFundingHold `json:"fundingHold,omitempty"`
	LastLowSOLRound    uint64              `json:"lastLowSolRound,omitempty"`
	CreatedAt          int64               `json:"createdAt"`
	UpdatedAt          int64               `json:"updatedAt"`
}

// LPMarketStats captures live Raydium WENSAT/SOL market pricing & liquidity from DexScreener/indexer.
type LPMarketStats struct {
	Source            string  `json:"source,omitempty"`
	PairAddress       string  `json:"pairAddress,omitempty"`
	PriceUSD          float64 `json:"priceUsd,omitempty"`
	PriceNative       float64 `json:"priceNative,omitempty"`
	TVLUSD            float64 `json:"tvlUsd,omitempty"`
	LiquidityBase     float64 `json:"liquidityBase,omitempty"`
	LiquidityQuote    float64 `json:"liquidityQuote,omitempty"`
	Volume24hUSD      float64 `json:"volume24hUsd,omitempty"`
	PriceChange24hPct float64 `json:"priceChange24hPct,omitempty"`
	Txns24h           int     `json:"txns24h,omitempty"`
	ObservedAtMs      int64   `json:"observedAtMs,omitempty"`
}

// ProtocolStats summarizes global Lean V1 protocol state and lifecycle phase.
type ProtocolStats struct {
	Cluster                string         `json:"cluster"`
	ProgramID              string         `json:"programId"`
	LedgerID               string         `json:"ledgerId"`
	RuntimeAddress         string         `json:"runtimeAddress"`
	IssuanceAddress        string         `json:"issuanceAddress,omitempty"`
	UpgradeAuthority       string         `json:"upgradeAuthority,omitempty"`
	UpgradeAuthorityKnown  bool           `json:"upgradeAuthorityKnown,omitempty"`
	MintAddress            string         `json:"mintAddress"`
	BTCMintAddress         string         `json:"btcMintAddress"`
	PoolAddress            string         `json:"poolAddress,omitempty"`
	LPSolVaultAddress      string         `json:"lpSolVaultAddress,omitempty"`
	LPSatVaultAddress      string         `json:"lpSatVaultAddress,omitempty"`
	StakingAddress         string         `json:"stakingAddress"`
	StakingVaultAddress    string         `json:"stakingVaultAddress,omitempty"`
	StakingBTCVaultAddress string         `json:"stakingBtcVaultAddress,omitempty"`
	TreasuryAddress        string         `json:"treasuryAddress"`
	MinerBTCVaultAddress   string         `json:"minerBtcVaultAddress,omitempty"`
	Phase                  uint8          `json:"phase"`     // 0=bootstrap,1=normal,2=draining,3=winddown
	PhaseName              string         `json:"phaseName"` // Bootstrap | Graduated | Draining | Wind-down
	Paused                 bool           `json:"paused"`
	BootstrapWinddown      bool           `json:"bootstrapWinddown"`
	MintedSat              float64        `json:"mintedSat"`
	CirculatingSupplySat   float64        `json:"circulatingSupplySat,omitempty"`
	MaxSupplySat           float64        `json:"maxSupplySat"`
	BTCTreasurySat         uint64         `json:"btcTreasurySat"`
	TotalStakedSat         float64        `json:"totalStakedSat"`
	StakedPct              float64        `json:"stakedPct"`
	Volume24hSOL           float64        `json:"volume24hSol"`
	LPSol                  float64        `json:"lpSol"`
	LPSolMin               float64        `json:"lpSolMin"`
	LPSat                  float64        `json:"lpSat"`
	LPSatMin               float64        `json:"lpSatMin"`
	LPMarket               *LPMarketStats `json:"lpMarket,omitempty"`
	BoostMultiplier        uint8          `json:"boostMultiplier"`
	BoostBudgetSat         uint32         `json:"boostBudgetSat"`
	BoostAwardedSat        float64        `json:"boostAwardedSat"`
	TGEBps                 uint16         `json:"tgeBps"`
	VestingDurationSec     uint32         `json:"vestingDurationSec"`
	GraduatedAt            int64          `json:"graduatedAt"`
	Epoch                  int64          `json:"epoch,omitempty"`
	RoundIntervalSec       int64          `json:"roundIntervalSec"`
	LPBurnedSOL            float64        `json:"lpBurnedSol"`
	LPBurnedLP             float64        `json:"lpBurnedLp"`
	TreasuryBtcSolPending  float64        `json:"treasuryBtcSolPending"`
	TreasuryLpSolPending   float64        `json:"treasuryLpSolPending"`
	FeeSplit               [4]int         `json:"feeSplit"`
	Source                 string         `json:"source"`
	ObservedAt             int64          `json:"observedAt"`
}

// LeaderboardMiner represents a single ranked miner entry matching WEN wen-protocol-stats/1.
type LeaderboardMiner struct {
	Address          string     `json:"address"`
	ShortAddress     string     `json:"shortAddress"`
	Status           string     `json:"status"` // winner | active | missed
	Rounds           int        `json:"rounds"`
	Entries          int        `json:"entries"`
	Wins             int        `json:"wins"`
	LossRounds       int        `json:"lossRounds"`
	ExactHits        int        `json:"exactHits"`
	HitRateBps       int        `json:"hitRateBps"`
	CurrentStreak    int        `json:"currentStreak"`
	BestStreak       int        `json:"bestStreak"`
	WorstLossStreak  int        `json:"worstLossStreak"`
	CommittedSOL     float64    `json:"committedSol"`
	ReturnedSOL      float64    `json:"returnedSol"`
	ExactStakeSOL    float64    `json:"exactStakeSol,omitempty"`
	NetSOL           float64    `json:"netSol"`
	ForfeitedSOL     float64    `json:"forfeitedSol"`
	WinnerFeesSOL    float64    `json:"winnerFeesSol,omitempty"`
	ROIBps           int        `json:"roiBps"`
	EarnedSAT        float64    `json:"earnedSat"`
	EarnedBTC        float64    `json:"earnedBtc"`
	FavoriteRange    *uint8     `json:"favoriteRange,omitempty"`
	RangeCounts      [5]int     `json:"rangeCounts,omitempty"`
	RangeStakeSOL    [5]float64 `json:"rangeStakeSol,omitempty"`
	BestRoundSlot    uint64     `json:"bestRoundSlot,omitempty"`
	BestRoundNetSOL  float64    `json:"bestRoundNetSol,omitempty"`
	BestRoundSat     float64    `json:"bestRoundSat,omitempty"`
	WorstRoundSlot   uint64     `json:"worstRoundSlot,omitempty"`
	WorstRoundNetSOL float64    `json:"worstRoundNetSol,omitempty"`
	LastRoundSlot    uint64     `json:"lastRoundSlot"`
}

// RoundMinerEntry captures one miner's settled performance inside a specific round.
type RoundMinerEntry struct {
	ReturnedLamports         string     `json:"returnedLamports,omitempty"`
	StakeLamports            string     `json:"stakeLamports,omitempty"`
	RangeStakeLamports       []string   `json:"rangeStakeLamports,omitempty"`
	SatAtoms                 string     `json:"satAtoms,omitempty"`
	BtcAtoms                 string     `json:"btcAtoms,omitempty"`
	ReturnedIncludesFallback bool       `json:"returnedIncludesFallback,omitempty"`
	FallbackPaidLamports     string     `json:"fallbackPaidLamports,omitempty"`
	Address                  string     `json:"address"`
	ShortAddress             string     `json:"shortAddress"`
	Entries                  int        `json:"entries"`
	ExactHits                int        `json:"exactHits"`
	CommittedSOL             float64    `json:"committedSol"`
	ReturnedSOL              float64    `json:"returnedSol"`
	ExactStakeSOL            float64    `json:"exactStakeSol,omitempty"`
	NetSOL                   float64    `json:"netSol"`
	ForfeitedSOL             float64    `json:"forfeitedSol,omitempty"`
	ROIBps                   int        `json:"roiBps"`
	EarnedSAT                float64    `json:"earnedSat"`
	EarnedBTC                float64    `json:"earnedBtc"`
	FavoriteRange            *uint8     `json:"favoriteRange,omitempty"`
	RangeCounts              [5]int     `json:"rangeCounts,omitempty"`
	RangeStakeSOL            [5]float64 `json:"rangeStakeSol,omitempty"`
}

// LeaderboardRound captures one historical protocol round row.
type LeaderboardRound struct {
	// Local observation of the validated public payout, never an upstream publication time.
	PayoutObservedAtMs int64             `json:"payoutObservedAtMs,omitempty"`
	RoundSlot          uint64            `json:"roundSlot"`
	Start              int64             `json:"start,omitempty"`
	Phase              string            `json:"phase"`
	WinningRange       *uint8            `json:"winningRange,omitempty"`
	Code               string            `json:"code"`
	MoveBps            int               `json:"moveBps"`
	InnerBps           int               `json:"innerBps,omitempty"`
	OuterBps           int               `json:"outerBps,omitempty"`
	OpenPriceUSD       float64           `json:"openPriceUsd,omitempty"`
	ClosePriceUSD      float64           `json:"closePriceUsd,omitempty"`
	PoolSOL            float64           `json:"poolSol"`
	ExactWinStakeSOL   float64           `json:"exactWinStakeSol,omitempty"`
	ExactWinRateBps    int               `json:"exactWinRateBps"`
	ForfeituresSOL     float64           `json:"forfeituresSol"`
	WinnerFeesSOL      float64           `json:"winnerFeesSol,omitempty"`
	EntryCount         uint32            `json:"entryCount"`
	MinerCount         uint32            `json:"minerCount"`
	MinerSat           float64           `json:"minerSat"`
	MinerBtcTotal      float64           `json:"minerBtcTotal"`
	MinerBtcSolSOL     float64           `json:"minerBtcSolSol,omitempty"`
	StakingSolSOL      float64           `json:"stakingSolSol,omitempty"`
	TotalCreditWeight  string            `json:"totalCreditWeight,omitempty"`
	RangeStakeSOL      [5]float64        `json:"rangeStakeSol"`
	CrowdShares        [5]float64        `json:"crowdShares"`
	Miners             []RoundMinerEntry `json:"miners,omitempty"`
	SettledAt          int64             `json:"settledAt"`
}

// LeaderboardSeriesPoint represents one time-bucketed point for the Volume & Hit Rate chart (up to 36 points).
type LeaderboardSeriesPoint struct {
	StartSlot      uint64  `json:"startSlot"`
	EndSlot        uint64  `json:"endSlot"`
	StartSec       int64   `json:"startSec"`
	Rounds         int     `json:"rounds"`
	StakeSOL       float64 `json:"stakeSol"`
	ForfeituresSOL float64 `json:"forfeituresSol"`
	AvgWinRateBps  int     `json:"avgWinRateBps"`
	AvgMiners      float64 `json:"avgMiners"`
	MinerSat       float64 `json:"minerSat"`
	MinerBtc       float64 `json:"minerBtc"`
}

// LeaderboardWindowData holds one timeframe's precomputed KPIs, series, and ranked miner lists
// so the frontend can switch 24h | 7d | 30d | all instantaneously client-side (0ms).
type LeaderboardWindowData struct {
	Window             string                   `json:"window"`
	VolumeSOL          float64                  `json:"volumeSol"`
	RoundsCnt          int                      `json:"roundsCount"`
	EntriesCnt         int                      `json:"entriesCount"`
	MinersCnt          int                      `json:"minersCount"`
	SatAwarded         float64                  `json:"satAwarded"`
	ForfeituresSOL     float64                  `json:"forfeituresSol"`
	WinnerFeesSOL      float64                  `json:"winnerFeesSol"`
	ExactWinStakeSOL   float64                  `json:"exactWinStakeSol"`
	AvgWinRateBps      int                      `json:"avgWinRateBps"`
	RewardRatioBps     int                      `json:"rewardRatioBps"`
	AvgPoolSOL         float64                  `json:"avgPoolSol"`
	AvgMinersPerRound  float64                  `json:"avgMinersPerRound"`
	MinerBtcTotal      float64                  `json:"minerBtcTotal"`
	WinningRangeCounts [5]int                   `json:"winningRangeCounts"`
	CrowdRangeStakeSOL [5]float64               `json:"crowdRangeStakeSol"`
	Series             []LeaderboardSeriesPoint `json:"series"`
	Winners            []LeaderboardMiner       `json:"winners"`
	Active             []LeaderboardMiner       `json:"active"`
	Missed             []LeaderboardMiner       `json:"missed"`
}

// LeaderboardResponse powers #mine/assets (Analytics | Miners | Rounds | Addresses).
type LeaderboardResponse struct {
	Cluster            string                           `json:"cluster"`
	Window             string                           `json:"window"` // 24h | 7d | 30d | all
	TotalRoundCount    int                              `json:"totalRoundCount"`
	VolumeSOL          float64                          `json:"volumeSol"`
	RoundsCnt          int                              `json:"roundsCount"`
	EntriesCnt         int                              `json:"entriesCount"`
	MinersCnt          int                              `json:"minersCount"`
	SatAwarded         float64                          `json:"satAwarded"`
	ForfeituresSOL     float64                          `json:"forfeituresSol"`
	AvgWinRateBps      int                              `json:"avgWinRateBps"`
	RewardRatioBps     int                              `json:"rewardRatioBps"`
	AvgPoolSOL         float64                          `json:"avgPoolSol"`
	MinerBtcTotal      float64                          `json:"minerBtcTotal"`
	WinningRangeCounts [5]int                           `json:"winningRangeCounts"`
	CrowdRangeStakeSOL [5]float64                       `json:"crowdRangeStakeSol"`
	Series             []LeaderboardSeriesPoint         `json:"series"`
	Miners             []LeaderboardMiner               `json:"miners"`
	Winners            []LeaderboardMiner               `json:"winners"`
	Active             []LeaderboardMiner               `json:"active"`
	Missed             []LeaderboardMiner               `json:"missed"`
	Rounds             []LeaderboardRound               `json:"rounds"`
	RoundsArchive      []LeaderboardRound               `json:"roundsArchive,omitempty"`
	Windows            map[string]LeaderboardWindowData `json:"windows,omitempty"`
	Source             string                           `json:"source"`
	ObservedAt         int64                            `json:"observedAt"`
}

// ClaimableRoundItem describes unclaimed SOL/SAT/BTC rewards on one round page entry.
type ClaimableRoundItem struct {
	HistoryOnly       bool    `json:"historyOnly,omitempty"` // Retired round, no live account evidence for wallet actions.
	RoundSlot         uint64  `json:"roundSlot"`
	ShardID           uint8   `json:"shardId"`
	Page              uint32  `json:"page"`
	EntryRow          uint8   `json:"entryRow"`
	EntriesMask       uint8   `json:"entriesMask"`
	Selection         uint8   `json:"selection"`
	SelectionCod      string  `json:"selectionCode"`
	SolLamports       uint64  `json:"solLamports,string"`
	SatAtoms          uint64  `json:"satAtoms,string"`
	VestedAtoms       uint64  `json:"vestedSatAtoms,string"`
	SatAwardedAtoms   uint64  `json:"satAwardedAtoms,string,omitempty"`
	SatClaimedAtoms   uint64  `json:"satClaimedAtoms,string,omitempty"`
	BtcAtoms          uint64  `json:"btcAtoms,string"`
	BtcAwardedAtoms   uint64  `json:"btcAwardedAtoms,string,omitempty"`
	SolClaimed        bool    `json:"solClaimed"`
	BtcClaimed        bool    `json:"btcClaimed"`
	StakedSOL         float64 `json:"stakedSol"`
	Nonce             uint64  `json:"nonce,omitempty"`
	SolEscape         bool    `json:"solEscape,omitempty"`
	PartialDualEscape bool    `json:"partialDualEscape,omitempty"`
	EscapeSolLamports uint64  `json:"escapeSolLamports,string,omitempty"`
	Revealed          bool    `json:"revealed,omitempty"`
	NonceClosed       bool    `json:"nonceClosed,omitempty"`
	Exact             bool    `json:"exact,omitempty"`
	WinningRange      *uint8  `json:"winningRange,omitempty"`
	IsBootstrap       bool    `json:"isBootstrap,omitempty"`
	SessionRef        uint64  `json:"sessionRef,omitempty"`
	ReturnToBudget    bool    `json:"returnToBudget,omitempty"`
	LpReclaimed       bool    `json:"lpReclaimed,omitempty"`
	CanReclaimLp      bool    `json:"canReclaimLp,omitempty"`
}

// EntryHistoryItem records one commit/claim/stake action in local mining history.
type EntryHistoryItem struct {
	AutoClaim    bool    `json:"autoClaim,omitempty"`
	MiningTaskID string  `json:"miningTaskId,omitempty"`
	ID           string  `json:"id"`
	WalletID     string  `json:"walletId"`
	Cluster      string  `json:"cluster"`
	RoundSlot    uint64  `json:"roundSlot"`
	Kind         string  `json:"kind"` // commit | reveal | claim_sol | claim_sat | claim_btc | stake | unstake | claim_staking
	Selection    *uint8  `json:"selection,omitempty"`
	StrategyID   string  `json:"strategyId,omitempty"`
	AmountSOL    float64 `json:"amountSol,omitempty"`
	AmountSAT    float64 `json:"amountSat,omitempty"`
	AmountBTC    float64 `json:"amountBtc,omitempty"`
	TxSignature  string  `json:"txSignature,omitempty"`
	Status       string  `json:"status"`
	CreatedAt    int64   `json:"createdAt"`
}

// ReceiptTiming uses local clock readings after checking the public response
// binding and immediately before writing the wallet row. Only successful
// transactions expose these diagnostics. Older receipts have no timing data.
type ReceiptTiming struct {
	ObservedAtMs int64 `json:"observedAtMs"`
	WriteAtMs    int64 `json:"writeAtMs"`
}

// ArchivedWalletRound mirrors one settled wallet round row returned by WEN's
// wen-wallet-ledger/1 endpoint and durably cached in SQLite mining_wallet_ledger.
type ArchivedWalletRound struct {
	ReturnComplete           bool           `json:"returnComplete,omitempty"`
	SatAtoms                 string         `json:"satAtoms,omitempty"`
	BtcAtoms                 string         `json:"btcAtoms,omitempty"`
	ReturnedIncludesFallback bool           `json:"returnedIncludesFallback,omitempty"`
	Timing                   *ReceiptTiming `json:"receiptTiming,omitempty"`
	CompletePrincipal        bool           `json:"completePrincipal"`
	StakeLamports            string         `json:"stakeLamports,omitempty"`
	ReturnedLamports         string         `json:"returnedLamports,omitempty"`
	FallbackPaidLamports     string         `json:"fallbackPaidLamports,omitempty"`
	RangeStakeLamports       []string       `json:"rangeStakeLamports,omitempty"`
	RoundSlot                uint64         `json:"roundSlot"`
	Start                    int64          `json:"start"`
	Phase                    string         `json:"phase,omitempty"`
	WinningRange             *uint8         `json:"winningRange,omitempty"`
	WinningLetter            string         `json:"winningLetter,omitempty"`
	MoveBps                  int            `json:"moveBps"`
	RangeInnerBps            int            `json:"rangeInnerBps"`
	RangeOuterBps            int            `json:"rangeOuterBps"`
	StakeSOL                 float64        `json:"stakeSol"`
	ReturnedSOL              float64        `json:"returnedSol"`
	ExactStakeSOL            float64        `json:"exactStakeSol,omitempty"`
	SatAwarded               float64        `json:"satAwarded"`
	BtcAwarded               float64        `json:"btcAwarded"`
	Entries                  int            `json:"entries"`
	ExactHits                int            `json:"exactHits"`
	FavoriteRange            *uint8         `json:"favoriteRange,omitempty"`
	RangeStakeSOL            [5]float64     `json:"rangeStakeSol,omitempty"`
}

// JournalNoteRecord stores a user's persistent round note and setup tags in SQLite.
type JournalNoteRecord struct {
	RoundSlot uint64   `json:"roundSlot"`
	Note      string   `json:"note"`
	Tags      []string `json:"tags"`
	UpdatedAt int64    `json:"updatedAt"`
}

// PortfolioResponse aggregates claimable assets, vesting, balances, history, sessions, and policy.
type PortfolioResponse struct {
	Executions           []ExecutionReceipt           `json:"executions,omitempty"`
	Cluster              string                       `json:"cluster"`
	WalletID             string                       `json:"walletId"`
	WalletPublicKey      string                       `json:"walletPublicKey"`
	SolBalanceSOL        float64                      `json:"solBalanceSol"`
	SatBalance           float64                      `json:"satBalance"`
	BtcBalance           float64                      `json:"btcBalance"`
	BalancesReady        bool                         `json:"balancesReady"`
	SolBalanceLamports   uint64                       `json:"solBalanceLamports,string"`
	SatBalanceAtoms      uint64                       `json:"satBalanceAtoms,string"`
	BtcBalanceAtoms      uint64                       `json:"btcBalanceAtoms,string"`
	ClaimableSOL         float64                      `json:"claimableSol"`
	ClaimableSAT         float64                      `json:"claimableSat"`
	VestedSAT            float64                      `json:"vestedSat"`
	ClaimableBTC         float64                      `json:"claimableBtc"`
	ClaimableSolLamports uint64                       `json:"claimableSolLamports,string,omitempty"`
	ClaimableSatAtoms    uint64                       `json:"claimableSatAtoms,string,omitempty"`
	VestedSatAtoms       uint64                       `json:"vestedSatAtoms,string,omitempty"`
	ClaimableBtcAtoms    uint64                       `json:"claimableBtcAtoms,string,omitempty"`
	VestingProgressPct   float64                      `json:"vestingProgressPct"`
	VestingEndsAt        int64                        `json:"vestingEndsAt"`
	ClaimItems           []ClaimableRoundItem         `json:"claimItems"`
	SettledItems         []ClaimableRoundItem         `json:"settledItems,omitempty"`
	ArchivedRounds       []ArchivedWalletRound        `json:"archivedRounds,omitempty"`
	JournalNotes         map[uint64]JournalNoteRecord `json:"journalNotes,omitempty"`
	History              []EntryHistoryItem           `json:"history"`
	Sessions             []SessionRecord              `json:"sessions"`
	Source               string                       `json:"source"`
	ObservedAt           int64                        `json:"observedAt"`
}

// StakingOverviewResponse aggregates protocol WEN mining staking + user StakePosition.
type StakingOverviewResponse struct {
	WalletID                 string  `json:"walletId,omitempty"`
	Cluster                  string  `json:"cluster"`
	StakingAddress           string  `json:"stakingAddress"`
	PositionAddress          string  `json:"positionAddress,omitempty"`
	Phase                    uint8   `json:"phase"`
	Paused                   bool    `json:"paused"`
	MinStakeSat              float64 `json:"minStakeSat"`
	TotalActiveSat           float64 `json:"totalActiveSat"`
	TotalActiveSatAtoms      string  `json:"totalActiveSatAtoms,omitempty"`
	TotalPendingSat          float64 `json:"totalPendingSat"`
	TotalPendingSatAtoms     string  `json:"totalPendingSatAtoms,omitempty"`
	PendingSolForBtc         float64 `json:"pendingSolForBtc"`
	TotalBtcDistributed      float64 `json:"totalBtcDistributed"`
	TotalBtcDistributedAtoms string  `json:"totalBtcDistributedAtoms,omitempty"`
	StreamRemainingBtc       float64 `json:"streamRemainingBtc"`
	StreamRemainingBtcAtoms  string  `json:"streamRemainingBtcAtoms,omitempty"`
	StreamLastTs             int64   `json:"streamLastTs,omitempty"`
	StreamEndTs              int64   `json:"streamEndTs"`
	TreasuryLpBurned         float64 `json:"treasuryLpBurned,omitempty"`
	TreasuryBtcBought        uint64  `json:"treasuryBtcBought,omitempty"`
	UserActiveSat            float64 `json:"userActiveSat"`
	UserActiveSatAtoms       string  `json:"userActiveSatAtoms,omitempty"`
	UserPendingSat           float64 `json:"userPendingSat"`
	UserPendingSatAtoms      string  `json:"userPendingSatAtoms,omitempty"`
	PendingMatureAt          int64   `json:"pendingMatureAt"`
	CanActivate              bool    `json:"canActivate"`
	ClaimableBtc             float64 `json:"claimableBtc"`
	ClaimableBtcAtoms        string  `json:"claimableBtcAtoms,omitempty"`
	WalletSatBalance         float64 `json:"walletSatBalance"`
	WalletSatAtoms           string  `json:"walletSatAtoms,omitempty"`
	WalletBtcBalance         float64 `json:"walletBtcBalance"`
	WalletBtcAtoms           string  `json:"walletBtcAtoms,omitempty"`
	SharePct                 float64 `json:"sharePct"`
	Source                   string  `json:"source"`
	ObservedAt               int64   `json:"observedAt"`
}

// SimulateRequest runs the WEN exact near-miss simulator over settled rounds.
type SimulateRequest struct {
	BucketsBps  [5]uint16           `json:"bucketsBps"`
	Curve       []float64           `json:"curve,omitempty"`
	PerRoundSOL float64             `json:"perRoundSol"`
	Limit       int                 `json:"limit,omitempty"`
	UTCWindows  []StrategyUTCWindow `json:"utcWindows,omitempty"`
	Conditions  []StrategyCondition `json:"conditions,omitempty"`
	Rules       []StrategyRule      `json:"rules,omitempty"`
	Schedule    *StrategySchedule   `json:"schedule,omitempty"`
}

// SimulateOutcome records one simulated round outcome.
type SimulateOutcome struct {
	RoundSlot    uint64  `json:"roundSlot"`
	WinningRange *uint8  `json:"winningRange,omitempty"`
	Kind         string  `json:"kind"` // exact | near | miss | void | skip
	ReturnPct    float64 `json:"returnPct"`
}

// SimulateResponse summarizes near-miss curve simulation performance.
type SimulateResponse struct {
	Rounds         int               `json:"rounds"`
	SkippedRounds  int               `json:"skippedRounds,omitempty"`
	ExactHitPct    float64           `json:"exactHitPct"`
	AvgCreditPct   float64           `json:"avgCreditPct"`
	RetainedPct    float64           `json:"retainedPct"`
	NetSOL         float64           `json:"netSol"`
	EstSat         float64           `json:"estSat"`
	EstBTC         float64           `json:"estBtc,omitempty"`
	SatPer001SOL   float64           `json:"satPer001Sol,omitempty"`
	MaxDrawdownSOL float64           `json:"maxDrawdownSol,omitempty"`
	TotalCommitted float64           `json:"totalCommitted"`
	CumSeries      []float64         `json:"cumSeries,omitempty"`
	Outcomes       []SimulateOutcome `json:"outcomes"`
}

// CommitRequest submits or simulates a commit into the active WEN mining round.
type CommitRequest struct {
	taskActive        func() error
	taskLimit         *TaskLimit
	sessionPolicyHash string
	sessionID         string
	ExpectedRound     uint64     `json:"expectedRound,omitempty"`
	WalletID          string     `json:"walletId"`
	Cluster           string     `json:"cluster,omitempty"`
	AmountSOL         float64    `json:"amountSol"`
	Selection         *uint8     `json:"selection,omitempty"` // explicit single bucket 0..4
	BucketWeights     *[5]uint16 `json:"bucketWeightsBps,omitempty"`
	StrategyID        string     `json:"strategyId,omitempty"`
	Curve             []float64  `json:"curve,omitempty"` // 80-bar curve if customized
	ShardID           uint8      `json:"shardId"`
	ExplicitShard     bool       `json:"explicitShard,omitempty"`
	Nonce             uint64     `json:"nonce,omitempty"`
	SaltHex           string     `json:"saltHex,omitempty"`
	SessionRef        uint64     `json:"sessionRef,omitempty"`
	UseSession        bool       `json:"useSession,omitempty"`
	Autonomous        bool       `json:"autonomous,omitempty"`
	TaskID            string     `json:"taskId,omitempty"`
	DryRunPreview     bool       `json:"dryRunPreview,omitempty"`
	ReviewID          string     `json:"reviewId,omitempty"`
}

// RevealItem describes one entry leg inside a batched RevealPageBatch (37) transaction.
type RevealItem struct {
	EntryRow  uint8  `json:"entryRow"`
	Selection uint8  `json:"selection"`
	SaltHex   string `json:"saltHex"`
}

// RevealRequest submits an WEN mining RevealBatch / RevealPageBatch tx.
type RevealRequest struct {
	WalletID      string       `json:"walletId"`
	Cluster       string       `json:"cluster,omitempty"`
	RoundSlot     uint64       `json:"roundSlot"`
	ShardID       uint8        `json:"shardId"`
	Page          uint32       `json:"page"`
	EntryRow      uint8        `json:"entryRow"`
	Selection     uint8        `json:"selection"`
	SaltHex       string       `json:"saltHex"`
	Items         []RevealItem `json:"items,omitempty"`
	Autonomous    bool         `json:"autonomous,omitempty"`
	TaskID        string       `json:"taskId,omitempty"`
	DryRunPreview bool         `json:"dryRunPreview,omitempty"`
	ReviewID      string       `json:"reviewId,omitempty"`
}

// SaltBackupEnvelope is a portable passphrase-encrypted backup of sealed commit salts
// for disaster recovery across machines (schema: "fased-wen-mining-salt-backup/1").
type SaltBackupEnvelope struct {
	Schema          string `json:"schema"`
	WalletID        string `json:"walletId"`
	WalletPublicKey string `json:"walletPublicKey"`
	Cluster         string `json:"cluster"`
	ProgramID       string `json:"programId"`
	LedgerID        string `json:"ledgerId"`
	ExportedAt      int64  `json:"exportedAt"`
	EntryCount      int    `json:"entryCount"`
	KDF             string `json:"kdf"`
	KDFTime         uint32 `json:"kdfTime"`
	KDFMemoryKiB    uint32 `json:"kdfMemoryKiB"`
	KDFSaltB64      string `json:"kdfSaltB64"`
	NonceB64        string `json:"nonceB64"`
	CiphertextB64   string `json:"ciphertextB64"`
}

// SaltBackupExportRequest requests a portable passphrase-encrypted salt backup.
type SaltBackupExportRequest struct {
	WalletID        string `json:"walletId"`
	Cluster         string `json:"cluster,omitempty"`
	Passphrase      string `json:"passphrase"`
	IncludeRevealed bool   `json:"includeRevealed,omitempty"`
}

// SaltBackupImportRequest restores commit salts from a portable passphrase-encrypted backup.
type SaltBackupImportRequest struct {
	WalletID   string             `json:"walletId"`
	Cluster    string             `json:"cluster,omitempty"`
	Passphrase string             `json:"passphrase"`
	Bundle     SaltBackupEnvelope `json:"bundle"`
}

// SaltBackupImportResult reports how many salts were restored vs already present.
type SaltBackupImportResult struct {
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
}

// ClaimRequest claims settled SOL, SAT, or cbBTC rewards for a wallet & round.
type ClaimRequest struct {
	WalletID          string                       `json:"walletId"`
	Cluster           string                       `json:"cluster,omitempty"`
	Asset             string                       `json:"asset,omitempty"` // sol | sat | btc (default sol)
	RoundSlot         uint64                       `json:"roundSlot"`
	ShardID           uint8                        `json:"shardId"`
	Page              uint32                       `json:"page"`
	EntryRow          uint8                        `json:"entryRow"`
	EntriesMask       uint8                        `json:"entriesMask,omitempty"`
	ClaimDests        []custody.WENMiningClaimDest `json:"claimDests,omitempty"`
	Batch             bool                         `json:"batch,omitempty"`
	SolEscape         bool                         `json:"solEscape,omitempty"`
	PartialDualEscape bool                         `json:"partialDualEscape,omitempty"`
	CreateATA         bool                         `json:"createAta,omitempty"`
	Autonomous        bool                         `json:"autonomous,omitempty"`
	TaskID            string                       `json:"taskId,omitempty"`
	DryRunPreview     bool                         `json:"dryRunPreview,omitempty"`
	ReviewID          string                       `json:"reviewId,omitempty"`

	skipCacheInvalidate bool
	preClaimItems       []ClaimableRoundItem
}

// CloseNonceRequest reclaims SOL rent from a settled round's nonce PDA via CloseNonce (Tag 18).
type CloseNonceRequest struct {
	WalletID      string `json:"walletId"`
	Cluster       string `json:"cluster,omitempty"`
	RoundSlot     uint64 `json:"roundSlot"`
	Nonce         uint64 `json:"nonce"`
	Autonomous    bool   `json:"autonomous,omitempty"`
	TaskID        string `json:"taskId,omitempty"`
	DryRunPreview bool   `json:"dryRunPreview,omitempty"`
	ReviewID      string `json:"reviewId,omitempty"`

	skipCacheInvalidate bool
}

// FallbackSettleRequest advances Tier 2 fallback settlement for a stalled round (>180s past end).
type FallbackSettleRequest struct {
	WalletID            string                       `json:"walletId"`
	Cluster             string                       `json:"cluster,omitempty"`
	RoundSlot           uint64                       `json:"roundSlot"`
	FallbackStep        string                       `json:"fallbackStep"` // merge_shards | begin | scan_pages | allocate_pages | finish
	ShardID             uint8                        `json:"shardId,omitempty"`
	ShardIDs            []uint8                      `json:"shardIds,omitempty"`
	StartPage           uint32                       `json:"startPage,omitempty"`
	PageCount           uint32                       `json:"pageCount,omitempty"`
	AddressLookupTables []onchain.AddressLookupTable `json:"addressLookupTables,omitempty"`
	Autonomous          bool                         `json:"autonomous,omitempty"`
	TaskID              string                       `json:"taskId,omitempty"`
}

// OracleSubmitRequest submits 1..3 verified oracle window reports via SubmitPriceWindow (Tag 8).
type OracleSubmitRequest struct {
	WalletID         string                                 `json:"walletId"`
	Cluster          string                                 `json:"cluster,omitempty"`
	RoundSlot        uint64                                 `json:"roundSlot"`
	OracleReports    []onchain.WENMiningOracleReportPayload `json:"oracleReports"`
	RuntimeRecorders []string                               `json:"runtimeRecorders,omitempty"`
	Autonomous       bool                                   `json:"autonomous,omitempty"`
	TaskID           string                                 `json:"taskId,omitempty"`
}

// OpenRoundRequest opens a WEN mining round (OpenShardedRound Tag 39 / OpenRound Tag 4 / OpenRoundWithRanges Tag 54).
type OpenRoundRequest struct {
	WalletID             string `json:"walletId"`
	Cluster              string `json:"cluster,omitempty"`
	RoundSlot            uint64 `json:"roundSlot"`
	ShardCount           uint8  `json:"shardCount,omitempty"`
	InnerBps             uint16 `json:"innerBps,omitempty"`
	OuterBps             uint16 `json:"outerBps,omitempty"`
	GovernanceConfigAddr string `json:"governanceConfigAddr,omitempty"`
	Autonomous           bool   `json:"autonomous,omitempty"`
	TaskID               string `json:"taskId,omitempty"`
}

// ReclaimRentRequest reclaims settled round/shard/page rent via Close* instructions (Tags 19, 20, 46, 47).
type ReclaimRentRequest struct {
	WalletID            string                       `json:"walletId"`
	Cluster             string                       `json:"cluster,omitempty"`
	RoundSlot           uint64                       `json:"roundSlot"`
	Action              string                       `json:"action"` // close_pages | close_shard_pages | close_shards | close_round
	ShardID             uint8                        `json:"shardId,omitempty"`
	ShardIDs            []uint8                      `json:"shardIds,omitempty"`
	Pages               []uint32                     `json:"pages,omitempty"`
	RentPayer           string                       `json:"rentPayer,omitempty"`
	AddressLookupTables []onchain.AddressLookupTable `json:"addressLookupTables,omitempty"`
	Autonomous          bool                         `json:"autonomous,omitempty"`
	TaskID              string                       `json:"taskId,omitempty"`
}

// ManifestStatus summarizes the pinned offline-signed WEN WEN mining manifest inside fased-signer.
type ManifestStatus struct {
	MainnetLedgerID    string `json:"mainnetLedgerId,omitempty"`
	MainnetELFSHA256   string `json:"mainnetElfSha256,omitempty"`
	Pinned             bool   `json:"pinned"`
	KeyID              string `json:"keyId,omitempty"`
	Sequence           uint64 `json:"sequence"`
	Status             string `json:"status,omitempty"`
	Source             string `json:"source,omitempty"`
	Compatible         bool   `json:"compatible"`
	CompatibilityError string `json:"compatibilityError,omitempty"`
	IssuedAt           int64  `json:"issuedAt,omitempty"`
	ExpiresAt          int64  `json:"expiresAt,omitempty"`
	VerifiedAt         int64  `json:"verifiedAt,omitempty"`
	LastSyncAt         int64  `json:"lastSyncAt,omitempty"`
	LastSyncError      string `json:"lastSyncError,omitempty"`
	MainnetStatus      string `json:"mainnetStatus,omitempty"`
	MainnetProgramID   string `json:"mainnetProgramId,omitempty"`
	DevnetProgramID    string `json:"devnetProgramId"`
}

// SelfKeeperStatus reports live state for Fased's autonomous personal WEN mining Self-Keeper.
type SelfKeeperStatus struct {
	Traffic MiningTraffic `json:"traffic"`

	Running                 bool   `json:"running"`
	Cluster                 string `json:"cluster"`
	WalletID                string `json:"walletId,omitempty"`
	WalletPublicKey         string `json:"walletPublicKey,omitempty"`
	AutoClaim               bool   `json:"autoClaim"`
	AutoStakeWensat         bool   `json:"autoStakeWensat"`
	AllowFallbackCrank      bool   `json:"allowFallbackCrank"`
	NextRevealAt            int64  `json:"nextRevealAt,omitempty"`
	ActiveRoundCommits      int    `json:"activeRoundCommits"`
	PendingClaimsCount      int    `json:"pendingClaimsCount"`
	LastSweepAt             int64  `json:"lastSweepAt,omitempty"`
	LastSweepSummary        string `json:"lastSweepSummary,omitempty"`
	SweptWallets            int    `json:"sweptWallets,omitempty"`
	FallbackGasUsedLamports uint64 `json:"fallbackGasUsedLamports,string"`
	ManifestSequence        uint64 `json:"manifestSequence"`
	ManifestStatus          string `json:"manifestStatus,omitempty"`
	ManifestVerifiedAt      int64  `json:"manifestVerifiedAt,omitempty"`
	ManifestCompatible      bool   `json:"manifestCompatible"`
	ManifestError           string `json:"manifestError,omitempty"`
	LastManifestSyncAt      int64  `json:"lastManifestSyncAt,omitempty"`
	LastError               string `json:"lastError,omitempty"`
}

// ClaimAllRequest claims across SOL/SAT/BTC for the wallet's claimable rounds.
type ClaimAllRequest struct {
	WalletID       string   `json:"walletId"`
	Cluster        string   `json:"cluster,omitempty"`
	RoundSlot      uint64   `json:"roundSlot,omitempty"`
	IncludeStaking bool     `json:"includeStaking,omitempty"`
	Assets         []string `json:"assets,omitempty"` // default ["sol","sat","btc"]
	Autonomous     bool     `json:"autonomous,omitempty"`
	TaskID         string   `json:"taskId,omitempty"`
}

// StakeActionRequest parameterizes Stake, ActivateStake, Unstake, or ClaimStakingReward.
type StakeActionRequest struct {
	WalletID      string  `json:"walletId"`
	Cluster       string  `json:"cluster,omitempty"`
	AmountSAT     float64 `json:"amountSat,omitempty"`
	AmountAtoms   string  `json:"amountAtoms,omitempty"`
	CreateATA     bool    `json:"createAta,omitempty"`
	DryRunPreview bool    `json:"dryRunPreview,omitempty"`
	ReviewID      string  `json:"reviewId,omitempty"`
}

// CommitPreview estimates bucket weights, expected EV, and policy compliance before signing.
type CommitPreview struct {
	Cluster        string    `json:"cluster"`
	RoundSlot      uint64    `json:"roundSlot"`
	AmountSOL      float64   `json:"amountSol"`
	AmountLamports uint64    `json:"amountLamports,string"`
	DominantBucket uint8     `json:"dominantBucket"`
	DominantCode   string    `json:"dominantCode"`
	BucketWeights  [5]uint16 `json:"bucketWeightsBps"`
	ExpectedEVMult float64   `json:"expectedEvMultiple"`
	MainnetBlocked bool      `json:"mainnetBlocked"`
	MainnetReason  string    `json:"mainnetReason,omitempty"`
}

// MiningRecorderStatus summarizes the isolated WEN mining BTC/USD price recorder.
type MiningRecorderStatus struct {
	Running           bool    `json:"running"`
	ActiveFeed        string  `json:"activeFeed"`
	Connection        string  `json:"connection"`
	Stale             bool    `json:"stale"`
	LivePrice         float64 `json:"livePrice,omitempty"`
	Open10m           float64 `json:"open10m,omitempty"`
	MoveBps10m        int     `json:"moveBps10m"`
	BarsStored        int64   `json:"barsStored"`
	ConsensusAgreeing int     `json:"consensusAgreeing,omitempty"`
	OracleRefPriceUSD float64 `json:"oracleRefPriceUsd,omitempty"`
}

// MiningLifecycleStatus reports the 3-stage Sovereign WEN Mining activation state.
type MiningLifecycleStatus struct {
	Stage               string               `json:"stage"` // inactive | pricing_only | ready | stopping
	MiningEnabled       bool                 `json:"miningEnabled"`
	MiningStopping      bool                 `json:"miningStopping"`
	SelfKeeperEnabled   bool                 `json:"selfKeeperEnabled"`
	DevnetProfile       string               `json:"devnetProfile"` // qa | release
	WalletBound         bool                 `json:"walletBound"`
	WalletID            string               `json:"walletId,omitempty"`
	WalletPublicKey     string               `json:"walletPublicKey,omitempty"`
	RPCVerified         bool                 `json:"rpcVerified"`
	UsingPublicFallback bool                 `json:"usingPublicFallback"`
	RPCHost             string               `json:"rpcHost,omitempty"`
	Recorder            MiningRecorderStatus `json:"recorder"`
	SelfKeeper          SelfKeeperStatus     `json:"selfKeeper"`
}

// StopPreflightStatus inventories every open commitment, reward, nonce, or stake
// before allowing complete mining & price-recorder shutdown.
type StopPreflightStatus struct {
	VerificationPending      bool     `json:"verificationPending,omitempty"`
	Cluster                  string   `json:"cluster"`
	WalletID                 string   `json:"walletId,omitempty"`
	ActiveSessions           int      `json:"activeSessions"`
	UnrevealedCommits        int      `json:"unrevealedCommits"`
	InFlightRounds           int      `json:"inFlightRounds"`
	ClaimableRounds          int      `json:"claimableRounds"`
	ClaimableSolLamports     uint64   `json:"claimableSolLamports,string"`
	ClaimableSatAtoms        uint64   `json:"claimableSatAtoms,string"`
	ClaimableBtcAtoms        uint64   `json:"claimableBtcAtoms,string"`
	OpenNonces               int      `json:"openNonces"`
	WensatWarmingAtoms       uint64   `json:"wensatWarmingAtoms,string"`
	WensatActiveAtoms        uint64   `json:"wensatActiveAtoms,string"`
	WensatPendingRewardAtoms uint64   `json:"wensatPendingRewardBtcAtoms,string"`
	FcodDepositedAtoms       uint64   `json:"fcodDepositedAtoms,string"`
	FcodXfcodAtoms           uint64   `json:"fcodXfcodAtoms,string"`
	HasStaking               bool     `json:"hasStaking"`
	CanStopCompletely        bool     `json:"canStopCompletely"`
	BlockingReasons          []string `json:"blockingReasons"`
}

// WalletRemovalPreflight summarizes every mining/staking/task/balance blocker
// preventing archiving or permanently deleting a wallet.
type WalletRemovalPreflight struct {
	RecoveryExported         bool     `json:"recoveryExported,omitempty"`
	RemovalDigest            string   `json:"removalDigest,omitempty"`
	WalletID                 string   `json:"walletId"`
	Draining                 bool     `json:"draining"`
	Archived                 bool     `json:"archived"`
	ActiveSessions           int      `json:"activeSessions"`
	UnrevealedCommits        int      `json:"unrevealedCommits"`
	InFlightRounds           int      `json:"inFlightRounds"`
	ClaimableRounds          int      `json:"claimableRounds"`
	OpenNonces               int      `json:"openNonces"`
	WensatWarmingAtoms       uint64   `json:"wensatWarmingAtoms,string"`
	WensatActiveAtoms        uint64   `json:"wensatActiveAtoms,string"`
	WensatPendingRewardAtoms uint64   `json:"wensatPendingRewardBtcAtoms,string"`
	FcodDepositedAtoms       uint64   `json:"fcodDepositedAtoms,string"`
	FcodXfcodAtoms           uint64   `json:"fcodXfcodAtoms,string"`
	HasStaking               bool     `json:"hasStaking"`
	ActiveTasks              int      `json:"activeTasks"`
	SolLamports              uint64   `json:"solLamports,string"`
	TokenCount               int      `json:"tokenCount"`
	CanArchive               bool     `json:"canArchive"`
	BalanceVerified          bool     `json:"balanceVerified"`
	CanDelete                bool     `json:"canDelete"`
	BlockingReasons          []string `json:"blockingReasons"`
	DeleteBlockingReasons    []string `json:"deleteBlockingReasons"`
}

// ReconcileStopRequest triggers graceful drain/claim/nonce/staking reconcile before stopping.
type ReconcileStopRequest struct {
	WalletID       string                       `json:"walletId"`
	Cluster        string                       `json:"cluster,omitempty"`
	IncludeStaking bool                         `json:"includeStaking,omitempty"`
	ClaimDests     []custody.WENMiningClaimDest `json:"claimDests,omitempty"`
}

// ReconcileStopAction summarizes one executed or skipped cleanup step.
type ReconcileStopAction struct {
	Step        string `json:"step"`
	Status      string `json:"status"` // done | skipped | error
	Detail      string `json:"detail"`
	TxSignature string `json:"txSignature,omitempty"`
}

// ReconcileStopResult returns all cleanup actions plus refreshed stop preflight checks.
type ReconcileStopResult struct {
	Actions   []ReconcileStopAction `json:"actions"`
	Preflight StopPreflightStatus   `json:"preflight"`
}

// DeactivateMiningRequest completes Stage 2 -> Stage 0 shutdown after preflight checks.
type DeactivateMiningRequest struct {
	WalletID           string `json:"walletId,omitempty"`
	Cluster            string `json:"cluster,omitempty"`
	Force              bool   `json:"force,omitempty"`
	AcknowledgeForfeit bool   `json:"acknowledgeForfeit,omitempty"`
}

// RPCTestRequest validates a candidate or configured Solana RPC URL without exposing credentials.
type RPCTestRequest struct {
	WalletID string `json:"walletId,omitempty"`
	Cluster  string `json:"cluster,omitempty"`
	RPCURL   string `json:"rpcUrl,omitempty"`
}

// RPCTestResult returns sanitized RPC verification diagnostics.
type RPCTestResult struct {
	OK            bool   `json:"ok"`
	SanitizedHost string `json:"sanitizedHost,omitempty"`
	GenesisHash   string `json:"genesisHash,omitempty"`
	Cluster       string `json:"cluster,omitempty"`
	Slot          uint64 `json:"slot,omitempty"`
	LatencyMs     int64  `json:"latencyMs,omitempty"`
	WitnessStatus string `json:"witnessStatus,omitempty"`
	Error         string `json:"error,omitempty"`
}

// MiningStatus bundles active cluster posture, round telemetry, streak, presets, and sessions.
type MiningStatus struct {
	VerifiedWalletID    string                `json:"verifiedWalletId,omitempty"`
	Cluster             string                `json:"cluster"`
	DevnetProfile       string                `json:"devnetProfile,omitempty"`
	UsingPublicFallback bool                  `json:"usingPublicFallback,omitempty"`
	MainnetEnabled      bool                  `json:"mainnetEnabled"`
	MainnetGateNote     string                `json:"mainnetGateNote"`
	Lifecycle           MiningLifecycleStatus `json:"lifecycle"`
	Round               RoundTelemetry        `json:"round"`
	Oracle              *OracleClusterStatus  `json:"oracle,omitempty"`
	NewsShock           *NewsShockState       `json:"newsShock,omitempty"`
	Streak              []StreakEntry         `json:"streak"`
	Presets             []StrategyPreset      `json:"presets"`
	SavedStrategies     []SavedStrategy       `json:"savedStrategies,omitempty"`
	Sessions            []SessionRecord       `json:"sessions"`
}

// FcodStakingPolicy captures public FCOD/xFCOD fee-share and stream economics.
type FcodStakingPolicy struct {
	LabSharePct              int    `json:"labSharePct"`
	FcodShareBaselinePct     int    `json:"fcodShareBaselinePct"`
	FcodShareTargetCeilingPc int    `json:"fcodShareTargetCeilingPct"`
	ExitFeeBps               uint16 `json:"exitFeeBps"`
	StreamDays               int    `json:"streamDays"`
	TotalSupplyRemaining     string `json:"totalSupplyRemaining"`
	BurnedSupply             string `json:"burnedSupply"`
}

// FcodRatePoint is a historical exchange rate observation (FCOD per 1 xFCOD).
type FcodRatePoint struct {
	Ts   int64   `json:"ts"`
	Rate float64 `json:"rate"`
}

// FcodBuybackEvent represents one verified FCOD buyback & stream funding transaction.
type FcodBuybackEvent struct {
	Signature  string  `json:"signature"`
	BlockTime  int64   `json:"blockTime"`
	SolSpent   float64 `json:"solSpent"`
	FcodBought float64 `json:"fcodBought"`
	Epoch      uint64  `json:"epoch,omitempty"`
	Period     string  `json:"period,omitempty"`
	NetLabSol  float64 `json:"netLabSol,omitempty"`
	Source     string  `json:"source,omitempty"`
}

// FcodStakingState aggregates live or preview FCOD/xFCOD share-vault state.
type FcodStakingState struct {
	Cluster               string             `json:"cluster"`
	Mode                  string             `json:"mode"` // live | preview
	Configured            bool               `json:"configured"`
	Paused                bool               `json:"paused"`
	ProgramID             string             `json:"programId,omitempty"`
	FcodMint              string             `json:"fcodMint,omitempty"`
	XfcodMint             string             `json:"xfcodMint,omitempty"`
	VaultAddress          string             `json:"vaultAddress,omitempty"`
	VaultFcodATA          string             `json:"vaultFcodAta,omitempty"`
	Decimals              uint8              `json:"decimals"`
	ExitFeeBps            uint16             `json:"exitFeeBps"`
	ExchangeRate          float64            `json:"exchangeRate"`
	EffectiveAssetsFcod   float64            `json:"effectiveAssetsFcod"`
	EffectiveAssetsAtoms  string             `json:"effectiveAssetsAtoms,omitempty"`
	StreamRemainingFcod   float64            `json:"streamRemainingFcod"`
	StreamRemainingAtoms  string             `json:"streamRemainingAtoms,omitempty"`
	StreamEndTs           int64              `json:"streamEndTs"`
	StreamDurationSecs    int64              `json:"streamDurationSecs"`
	XfcodSupply           float64            `json:"xfcodSupply"`
	TotalShares           float64            `json:"totalShares,omitempty"`
	TotalSharesAtoms      string             `json:"totalSharesAtoms,omitempty"`
	PendingActionHash     string             `json:"pendingActionHash,omitempty"`
	PendingActionEta      int64              `json:"pendingActionEta,omitempty"`
	TotalRewardsFunded    float64            `json:"totalRewardsFunded"`
	TotalExitFeesRetained float64            `json:"totalExitFeesRetained"`
	EpochCount            uint64             `json:"epochCount"`
	AnnualizedApyPct      float64            `json:"annualizedApyPct"`
	WalletFcodBalance     float64            `json:"walletFcodBalance"`
	WalletFcodAtoms       string             `json:"walletFcodAtoms,omitempty"`
	WalletXfcodBalance    float64            `json:"walletXfcodBalance"`
	WalletXfcodAtoms      string             `json:"walletXfcodAtoms,omitempty"`
	WalletPositionFcod    float64            `json:"walletPositionFcod"`
	WalletSharePct        float64            `json:"walletSharePct"`
	RateHistory           []FcodRatePoint    `json:"rateHistory"`
	Buybacks              []FcodBuybackEvent `json:"buybacks"`
	TotalBuybackSol       float64            `json:"totalBuybackSol"`
	TotalBuybackFcod      float64            `json:"totalBuybackFcod"`
	Policy                FcodStakingPolicy  `json:"policy"`
	Source                string             `json:"source"`
	ObservedAt            int64              `json:"observedAt"`
}

// FcodStakeActionRequest parameterizes an FCOD deposit or instant xFCOD redeem.
type FcodStakeActionRequest struct {
	WalletID      string  `json:"walletId"`
	Cluster       string  `json:"cluster,omitempty"`
	Amount        float64 `json:"amount"`
	AmountAtoms   string  `json:"amountAtoms,omitempty"`
	MinOut        float64 `json:"minOut,omitempty"`
	SlippageBps   uint16  `json:"slippageBps,omitempty"`
	DryRunPreview bool    `json:"dryRunPreview,omitempty"`
	ReviewID      string  `json:"reviewId,omitempty"`
}
