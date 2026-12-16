import type { AgentV2CoreClient } from "./agents-v2";
import type { StrategyPipelineSpec } from "./pages/mine/mine-strategy-pipeline";
import { listWallets, requestStepUpToken, type SolanaWallet } from "./wallets";

type CoreReq = Pick<AgentV2CoreClient, "request">;

export interface StrategyPreset {
  id: string;
  name: string;
  description: string;
  mode: string;
  bucketsBps: number[];
  curve: number[];
}

export interface StrategyUTCWindow {
  startMinute: number;
  endMinute: number;
}

export interface StrategyCondition {
  metric: "realizedVolBps" | "returnBps" | string;
  lookbackMinutes: number;
  operator: "lte" | "gte" | string;
  valueBps: number;
}

export interface StrategyRule {
  when?: StrategyCondition[];
  weightsBps: number[];
  preset?: string;
}

export interface StrategySchedule {
  rounds?: number;
  cadence?: number;
  cooldownRounds?: number;
  maxRoundsPerUtcDay?: number;
  everyNthRound?: number;
  maxRoundsTotal?: number;
  hours?: number;
  perRoundSol?: number;
}

export interface SavedStrategy {
  id: string;
  name: string;
  description: string;
  mode: string;
  bucketsBps: number[];
  curve: number[];
  utcWindows?: StrategyUTCWindow[];
  conditions?: StrategyCondition[];
  rules?: StrategyRule[];
  schedule?: StrategySchedule;
  pipeline?: StrategyPipelineSpec;
  source: string;
  createdAt: number;
  updatedAt: number;
}

export interface RoundBucket {
  index: number;
  code: string;
  label: string;
  poolSol: number;
  crowdShare: number;
  modelProb: number;
  evMultiple: number;
}

export interface RoundTelemetry {
  cluster: string;
  programId: string;
  ledgerId: string;
  epoch?: number;
  roundSlot: number;
  phase: string;
  endsAt: number;
  remainingSec: number;
  liveRaceSlot?: number;
  livePool?: { roundSlot: number; poolSol: number; entries: number };
  liveRaceStartSec?: number;
  liveRaceEndSec?: number;
  liveOracleOpenUsd?: number;
  liveRaceInnerBps?: number;
  liveRaceOuterBps?: number;
  openPriceUsd: number;
  markPriceUsd: number;
  moveBps: number;
  winningRange?: number;
  innerBps: number;
  outerBps: number;
  totalPoolSol: number;
  minerCount: number;
  btcVaultSat?: number;
  crowdHidden?: boolean;
  buckets: RoundBucket[];
  source: string;
  bpfVerified: boolean;
  deployedSha256: string;
  roundAvailable?: boolean;
  canOpenRound?: boolean;
  publicOpenInSec?: number;
  oracleQuorumThreshold?: number;
  oracleOpenVotes?: number;
  oracleCloseVotes?: number;
  oracleHealthy?: boolean;
  usingPublicFallback?: boolean;
  devnetProfile?: string;
}

export interface StreakEntry {
  roundSlot: number;
  winningRange: number;
  code: string;
  moveBps: number;
  poolSol: number;
  openPriceUsd?: number;
  closePriceUsd?: number;
  innerBps?: number;
  outerBps?: number;
  minerSat?: number;
  userStaked?: boolean;
  userWon?: boolean;
  satReward?: number;
  settledAt: number;
}

export interface CandleBar {
  time: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
  roundSlot?: number;
  moveBps?: number;
  winningRange?: number;
}

export interface CandleResponse {
  interval: string;
  symbol: string;
  source: string;
  activeFeed?: string;
  connection?: "connected" | "degraded" | "disconnected" | string;
  stale?: boolean;
  fixture?: boolean;
  observedAtMs?: number;
  livePrice?: number;
  bid?: number;
  ask?: number;
  change24hPct?: number;
  volume24h?: number;
  high24h?: number;
  low24h?: number;
  oracleRefPriceUsd?: number;
  oracleAgreeing?: number;
  candles: CandleBar[];
}

export interface MiningPriceTick {
  quote: number;
  bid?: number;
  ask?: number;
  quoteAtMs: number;
  activeFeed: string;
  connection: "connected" | "degraded" | "disconnected" | string;
  stale: boolean;
  change24hPct?: number;
  volume24h?: number;
  high24h?: number;
  low24h?: number;
  bar10s?: CandleBar;
  open10m?: number;
  moveBps10m?: number;
  oracleRefPriceUsd?: number;
  oracleAgreeing?: number;
}

export type MiningMode = "manual" | "semi_auto" | "auto";
export type ScheduleMode = "every" | "choose" | "cycle" | "random";

export interface SessionRecord {
  sessionPolicyHash?: string;
  strategyVersion?: number;
  id: string;
  walletId: string;
  walletHandle: string;
  cluster: string;
  strategyId: string;
  mode: MiningMode;
  status: string;
  scheduleMode?: ScheduleMode;
  horizonLabel?: string;
  startMode?: "now" | "next" | "plus2";
  selectedSlots?: number[];
  roundsCount?: number;
  perRoundSol: number;
  depositSol?: number;
  rollingBudget?: boolean;
  skipRiskWarning?: string;
  totalCommittedSol: number;
  totalClaimedSol: number;
  totalClaimedSat: number;
  roundsPlayed: number;
  autoClaim: boolean;
  stopOnReversal: boolean;
  curve: number[];
  pipeline?: Record<string, unknown>;
  startSlot?: number;
  lastPipelineBranch?: string;
  sessionRef?: number;
  lastRoundSlot?: number;
  lastTxSignature?: string;
  lastDecision?: string;
  fundingHold?: { roundSlot: number; shortLamports: string; retryAt: number };
  lastLowSolRound?: number;
  createdAt: number;
  updatedAt: number;
}

export interface LPMarketStats {
  source?: string;
  pairAddress?: string;
  priceUsd?: number;
  priceNative?: number;
  tvlUsd?: number;
  liquidityBase?: number;
  liquidityQuote?: number;
  volume24hUsd?: number;
  priceChange24hPct?: number;
  txns24h?: number;
  observedAtMs?: number;
}

export interface ProtocolStats {
  cluster: string;
  programId: string;
  ledgerId: string;
  runtimeAddress: string;
  issuanceAddress?: string;
  upgradeAuthority?: string;
  upgradeAuthorityKnown?: boolean;
  mintAddress: string;
  btcMintAddress: string;
  poolAddress?: string;
  lpSolVaultAddress?: string;
  lpSatVaultAddress?: string;
  stakingAddress: string;
  stakingVaultAddress?: string;
  stakingBtcVaultAddress?: string;
  treasuryAddress: string;
  minerBtcVaultAddress?: string;
  phase: number;
  phaseName: string;
  paused: boolean;
  bootstrapWinddown: boolean;
  mintedSat: number;
  circulatingSupplySat?: number;
  maxSupplySat: number;
  btcTreasurySat: number;
  totalStakedSat: number;
  stakedPct: number;
  volume24hSol: number;
  lpSol: number;
  lpSolMin: number;
  lpSat: number;
  lpSatMin: number;
  lpMarket?: LPMarketStats;
  boostMultiplier: number;
  boostBudgetSat: number;
  boostAwardedSat: number;
  tgeBps: number;
  vestingDurationSec: number;
  graduatedAt: number;
  epoch?: number;
  roundIntervalSec: number;
  lpBurnedSol?: number;
  lpBurnedLp?: number;
  treasuryBtcSolPending?: number;
  treasuryLpSolPending?: number;
  feeSplit?: number[];
  source: string;
  observedAt: number;
}

export interface LeaderboardMiner {
  address: string;
  shortAddress: string;
  status: "winner" | "active" | "missed";
  rounds: number;
  entries?: number;
  wins: number;
  lossRounds?: number;
  exactHits?: number;
  hitRateBps?: number;
  currentStreak?: number;
  bestStreak?: number;
  worstLossStreak?: number;
  committedSol: number;
  returnedSol: number;
  exactStakeSol?: number;
  netSol: number;
  forfeitedSol?: number;
  winnerFeesSol?: number;
  roiBps?: number;
  earnedSat: number;
  earnedBtc: number;
  favoriteRange?: number;
  rangeCounts?: number[];
  rangeStakeSol?: number[];
  bestRoundSlot?: number;
  bestRoundNetSol?: number;
  bestRoundSat?: number;
  worstRoundSlot?: number;
  worstRoundNetSol?: number;
  lastRoundSlot: number;
}

export interface RoundMinerEntry {
  address: string;
  shortAddress: string;
  entries: number;
  exactHits: number;
  committedSol: number;
  returnedSol: number;
  exactStakeSol?: number;
  netSol: number;
  forfeitedSol?: number;
  roiBps: number;
  earnedSat: number;
  earnedBtc: number;
  favoriteRange?: number;
  rangeCounts?: number[];
  rangeStakeSol?: number[];
}

export interface LeaderboardRound {
  roundSlot: number;
  start?: number;
  phase: string;
  winningRange?: number;
  code: string;
  moveBps: number;
  innerBps?: number;
  outerBps?: number;
  openPriceUsd?: number;
  closePriceUsd?: number;
  poolSol: number;
  exactWinStakeSol?: number;
  exactWinRateBps?: number;
  forfeituresSol?: number;
  winnerFeesSol?: number;
  entryCount?: number;
  minerCount: number;
  minerSat: number;
  minerBtcTotal?: number;
  minerBtcSolSol?: number;
  stakingSolSol?: number;
  totalCreditWeight?: string;
  rangeStakeSol?: number[];
  crowdShares: number[];
  miners?: RoundMinerEntry[];
  settledAt: number;
}

export interface LeaderboardSeriesPoint {
  startSlot: number;
  endSlot: number;
  startSec: number;
  rounds: number;
  stakeSol: number;
  forfeituresSol: number;
  avgWinRateBps: number;
  avgMiners: number;
  minerSat: number;
  minerBtc: number;
}

export interface LeaderboardWindowData {
  window: string;
  volumeSol: number;
  roundsCount: number;
  entriesCount: number;
  minersCount: number;
  satAwarded: number;
  forfeituresSol: number;
  winnerFeesSol: number;
  exactWinStakeSol: number;
  avgWinRateBps: number;
  rewardRatioBps: number;
  avgPoolSol: number;
  avgMinersPerRound: number;
  minerBtcTotal: number;
  winningRangeCounts: number[];
  crowdRangeStakeSol: number[];
  series: LeaderboardSeriesPoint[];
  winners: LeaderboardMiner[];
  active: LeaderboardMiner[];
  missed: LeaderboardMiner[];
}

export interface LeaderboardResponse {
  cluster: string;
  window: string;
  totalRoundCount?: number;
  volumeSol: number;
  roundsCount: number;
  entriesCount?: number;
  minersCount: number;
  satAwarded: number;
  forfeituresSol?: number;
  avgWinRateBps?: number;
  rewardRatioBps?: number;
  avgPoolSol?: number;
  minerBtcTotal?: number;
  winningRangeCounts?: number[];
  crowdRangeStakeSol?: number[];
  series?: LeaderboardSeriesPoint[];
  miners: LeaderboardMiner[];
  winners?: LeaderboardMiner[];
  active?: LeaderboardMiner[];
  missed?: LeaderboardMiner[];
  rounds: LeaderboardRound[];
  roundsArchive?: LeaderboardRound[];
  windows?: Record<string, LeaderboardWindowData>;
  source: string;
  observedAt: number;
}

export interface ClaimableRoundItem {
  roundSlot: number;
  shardId: number;
  page: number;
  entryRow: number;
  nonce?: number;
  entriesMask: number;
  selection: number;
  selectionCode: string;
  solLamports: string;
  satAtoms: string;
  vestedSatAtoms: string;
  satAwardedAtoms?: string;
  satClaimedAtoms?: string;
  btcAtoms: string;
  btcAwardedAtoms?: string;
  solClaimed: boolean;
  solEscape?: boolean;
  revealed?: boolean;
  nonceClosed?: boolean;
  btcClaimed: boolean;
  stakedSol: number;
  exact?: boolean;
  winningRange?: number;
  isBootstrap?: boolean;
  partialDualEscape?: boolean;
  escapeSolLamports?: string;
  sessionRef?: number;
  returnToBudget?: boolean;
  lpReclaimed?: boolean;
  canReclaimLp?: boolean;
}

export interface EntryHistoryItem {
  autoClaim?: boolean;
  miningTaskId?: string;
  id: string;
  walletId: string;
  cluster: string;
  roundSlot: number;
  kind: string;
  selection?: number;
  strategyId?: string;
  amountSol?: number;
  amountSat?: number;
  amountBtc?: number;
  txSignature?: string;
  status: string;
  createdAt: number;
}

export interface ExecutionReceipt {
  walletId: string;
  cluster: string;
  signature: string;
  roundSlot: number;
  kind: string;
  status: string;
  slot?: number;
  feeLamports: string;
  rentDepositedLamports: string;
  rentRefundedLamports: string;
  committedLamports: string;
  satDeltaAtoms?: string;
  btcDeltaAtoms?: string;
}
export interface ArchivedWalletRound {
  satAtoms?: string;
  btcAtoms?: string;
  returnedIncludesFallback?: boolean;
  returnComplete?: boolean;
  receiptTiming?: { observedAtMs: number; writeAtMs: number } | null;
  completePrincipal?: boolean;
  stakeLamports?: string;
  returnedLamports?: string;
  fallbackPaidLamports?: string;
  rangeStakeLamports?: string[];
  roundSlot: number;
  start: number;
  phase?: string;
  winningRange?: number;
  winningLetter?: string;
  moveBps: number;
  rangeInnerBps: number;
  rangeOuterBps: number;
  stakeSol: number;
  returnedSol: number;
  exactStakeSol?: number;
  satAwarded: number;
  btcAwarded: number;
  entries: number;
  exactHits: number;
  favoriteRange?: number;
  rangeStakeSol?: number[];
}

export interface JournalNoteRecord {
  roundSlot: number;
  note: string;
  tags: string[];
  updatedAt: number;
}

export interface FcodStakingPolicy {
  labSharePct: number;
  fcodShareBaselinePct: number;
  fcodShareTargetCeilingPct: number;
  exitFeeBps: number;
  streamDays: number;
  totalSupplyRemaining: string;
  burnedSupply: string;
}

export interface FcodRatePoint {
  ts: number;
  rate: number;
}

export interface FcodBuybackEvent {
  signature: string;
  blockTime: number;
  solSpent: number;
  fcodBought: number;
  epoch?: number;
  period?: string;
  netLabSol?: number;
  source?: string;
}

export interface FcodStakingState {
  cluster: string;
  mode: "live" | "preview";
  configured: boolean;
  paused: boolean;
  programId?: string;
  fcodMint?: string;
  xfcodMint?: string;
  vaultAddress?: string;
  vaultFcodAta?: string;
  decimals: number;
  exitFeeBps: number;
  exchangeRate: number;
  effectiveAssetsFcod: number;
  streamRemainingFcod: number;
  streamRemainingAtoms?: string;
  streamEndTs: number;
  streamDurationSecs: number;
  xfcodSupply: number;
  totalShares?: number;
  pendingActionHash?: string;
  pendingActionEta?: number;
  totalRewardsFunded: number;
  totalExitFeesRetained: number;
  epochCount: number;
  annualizedApyPct: number;
  walletFcodBalance: number;
  walletFcodAtoms?: string;
  walletXfcodBalance: number;
  walletXfcodAtoms?: string;
  walletPositionFcod: number;
  walletSharePct: number;
  rateHistory: FcodRatePoint[];
  buybacks: FcodBuybackEvent[];
  totalBuybackSol: number;
  totalBuybackFcod: number;
  policy: FcodStakingPolicy;
  source: string;
  observedAt: number;
}

export interface PipelineBacktestPoint {
  roundSlot: number;
  time: number;
  branch: string;
  presetKey: string;
  winningRange: number;
  moveBps: number;
  returnedSol: number;
  netSol: number;
  cumulativeNetSol: number;
  wideNetSol: number;
  hit: boolean;
}

export interface PipelineBacktestResult {
  roundsEvaluated: number;
  roundsPlayed: number;
  stoppedByDrawdown: boolean;
  totalCommittedSol: number;
  totalReturnedSol: number;
  netSol: number;
  wideNetSol: number;
  edgeVsWideSol: number;
  maxDrawdownSol: number;
  hitRatePct: number;
  branchCounts: Record<string, number>;
  points: PipelineBacktestPoint[];
}

export interface PortfolioResponse {
  balancesReady?: boolean;
  executions?: ExecutionReceipt[];
  cluster: string;
  walletId: string;
  walletPublicKey: string;
  solBalanceSol: number;
  satBalance: number;
  btcBalance: number;
  solBalanceLamports?: string;
  satBalanceAtoms?: string;
  btcBalanceAtoms?: string;
  claimableSol: number;
  claimableSat: number;
  vestedSat: number;
  claimableBtc: number;
  claimableSolLamports?: string;
  claimableSatAtoms?: string;
  vestedSatAtoms?: string;
  claimableBtcAtoms?: string;
  vestingProgressPct: number;
  vestingEndsAt: number;
  claimItems: ClaimableRoundItem[];
  settledItems?: ClaimableRoundItem[];
  archivedRounds?: ArchivedWalletRound[];
  journalNotes?: Record<string, JournalNoteRecord>;
  history: EntryHistoryItem[];
  sessions: SessionRecord[];
  source: string;
  observedAt: number;
}

export interface StakingOverviewResponse {
  walletId?: string;
  cluster: string;
  stakingAddress: string;
  positionAddress?: string;
  phase: number;
  paused: boolean;
  minStakeSat: number;
  totalActiveSat: number;
  totalActiveSatAtoms?: string;
  totalPendingSat: number;
  totalPendingSatAtoms?: string;
  pendingSolForBtc?: number;
  totalBtcDistributed: number;
  totalBtcDistributedAtoms?: string;
  streamRemainingBtc: number;
  streamRemainingBtcAtoms?: string;
  streamLastTs?: number;
  streamEndTs: number;
  treasuryLpBurned?: number;
  treasuryBtcBought?: number;
  userActiveSat: number;
  userActiveSatAtoms?: string;
  userPendingSat: number;
  userPendingSatAtoms?: string;
  pendingMatureAt: number;
  canActivate: boolean;
  claimableBtc: number;
  claimableBtcAtoms?: string;
  walletSatBalance: number;
  walletSatAtoms?: string;
  walletBtcBalance: number;
  walletBtcAtoms?: string;
  sharePct: number;
  source: string;
  observedAt: number;
}

export interface SimulateRequest {
  bucketsBps: number[];
  curve?: number[];
  perRoundSol: number;
  limit?: number;
  utcWindows?: StrategyUTCWindow[];
  conditions?: StrategyCondition[];
  rules?: StrategyRule[];
  schedule?: StrategySchedule;
}

export interface SimulateOutcome {
  roundSlot: number;
  winningRange?: number;
  kind: "exact" | "near" | "miss" | "void" | "skip";
  returnPct: number;
}

export interface SimulateResponse {
  rounds: number;
  skippedRounds?: number;
  exactHitPct: number;
  avgCreditPct: number;
  retainedPct: number;
  netSol: number;
  estSat: number;
  estBtc?: number;
  satPer001Sol?: number;
  totalCommitted: number;
  cumSeries?: number[];
  outcomes: SimulateOutcome[];
}

export interface CommitPreview {
  cluster: string;
  roundSlot: number;
  amountSol: number;
  amountLamports: string;
  dominantBucket: number;
  dominantCode: string;
  bucketWeightsBps: number[];
  expectedEvMultiple: number;
  mainnetBlocked: boolean;
  mainnetReason?: string;
}

export interface NewsShockState {
  active: boolean;
  headline: string;
  source?: string;
  severity: "high" | "critical" | string;
  action: "pause" | "wide" | "none" | string;
  detectedAt: number;
  expiresAt: number;
}

export interface MiningStatus {
  cluster: string;
  devnetProfile?: string;
  usingPublicFallback?: boolean;
  mainnetEnabled: boolean;
  verifiedWalletId?: string;
  mainnetGateNote: string;
  lifecycle?: MiningLifecycleStatus;
  oracle?: OracleClusterStatus | null;
  newsShock?: NewsShockState | null;
  round: RoundTelemetry;
  streak: StreakEntry[];
  presets: StrategyPreset[];
  savedStrategies?: SavedStrategy[];
  sessions: SessionRecord[];
}

export interface CommitRequest {
  expectedRound?: number;
  walletId: string;
  cluster?: string;
  amountSol: number;
  selection?: number;
  strategyId?: string;
  bucketWeightsBps?: number[];
  curve?: number[];
  shardId?: number;
  autonomous?: boolean;
  taskId?: string;
  dryRunPreview?: boolean;
}

export interface RevealRequest {
  walletId: string;
  cluster?: string;
  roundSlot: number;
  shardId?: number;
  page?: number;
  entryRow?: number;
  selection?: number;
  saltHex?: string;
}

export interface ClaimRequest {
  walletId: string;
  cluster?: string;
  asset?: "sol" | "sat" | "btc";
  roundSlot: number;
  shardId?: number;
  page?: number;
  entryRow?: number;
  entriesMask?: number;
  batch?: boolean;
  solEscape?: boolean;
  partialDualEscape?: boolean;
  createAta?: boolean;
}

export interface CloseNonceRequest {
  walletId: string;
  cluster?: string;
  roundSlot: number;
  nonce?: number;
}

export interface ManifestStatus {
  pinned: boolean;
  keyId?: string;
  sequence: number;
  status?: string;
  compatible: boolean;
  compatibilityError?: string;
  issuedAt?: number;
  expiresAt?: number;
  verifiedAt?: number;
  lastSyncAt?: number;
  lastSyncError?: string;
  mainnetStatus?: string;
  mainnetProgramId?: string;
  mainnetLedgerId?: string;
  mainnetElfSha256?: string;
  devnetProgramId: string;
}

export interface SelfKeeperStatus {
  traffic?: {
    since: number;
    attempts: number;
    heliusAttempts: number;
    unattributed: number;
    retries: number;
    credits: number;
    heliusCredits: number;
    wsIn: number;
    wsOut: number;
    wsBytesIn: number;
    wsBytesOut: number;
  };
  running: boolean;
  cluster: string;
  walletId?: string;
  walletPublicKey?: string;
  sweptWallets?: number;
  autoClaim: boolean;
  autoStakeWensat: boolean;
  allowFallbackCrank: boolean;
  nextRevealAt?: number;
  activeRoundCommits: number;
  pendingClaimsCount: number;
  lastSweepAt?: number;
  lastSweepSummary?: string;
  fallbackGasUsedLamports: string;
  manifestSequence: number;
  manifestStatus?: string;
  manifestVerifiedAt?: number;
  manifestCompatible: boolean;
  manifestError?: string;
  lastManifestSyncAt?: number;
  lastError?: string;
}

export interface StakeActionRequest {
  walletId: string;
  cluster?: string;
  amountSat?: number;
  amountAtoms?: string;
  createAta?: boolean;
}

/** Converts a decimal string or number into exact integer base-10 atoms without float drift. */
export function decimalToAtoms(value: string | number, decimals = 9): string {
  const raw = (typeof value === "number" ? String(value) : value)
    .trim()
    .replace(/,/g, "");
  if (!raw || raw === ".") return "0";
  const m = raw.match(/^([0-9]*)(?:\.([0-9]*))?$/);
  if (!m) return "0";
  const intPart = m[1] || "0";
  const fracPart = (m[2] || "").slice(0, decimals).padEnd(decimals, "0");
  const combined = `${intPart}${fracPart}`.replace(/^0+/, "");
  return combined || "0";
}

export interface MiningPolicyInput {
  cluster: string;
  programId?: string;
  ledgerId?: string;
  expectedElfSha256?: string;
  maxSolPerRoundLamports: string;
  maxDailySolLamports: string;
  allowedStrategies: string[];
  autoClaim: boolean;
  autoStakeWensat?: boolean;
  allowPasswordlessSessions?: boolean;
  allowFallbackCrank?: boolean;
  allowMainnet?: boolean;
}

export type MiningLifecycleStage =
  "inactive" | "pricing_only" | "ready" | "stopping";

export interface MiningRecorderStatus {
  running: boolean;
  activeFeed: string;
  connection: string;
  stale: boolean;
  livePrice?: number;
  open10m?: number;
  moveBps10m: number;
  barsStored: number;
  consensusAgreeing?: number;
  oracleRefPriceUsd?: number;
}

export interface MiningLifecycleStatus {
  stage: MiningLifecycleStage;
  miningEnabled: boolean;
  miningStopping: boolean;
  selfKeeperEnabled: boolean;
  devnetProfile: string;
  walletBound: boolean;
  walletId?: string;
  walletPublicKey?: string;
  rpcVerified: boolean;
  usingPublicFallback: boolean;
  rpcHost?: string;
  recorder: MiningRecorderStatus;
  selfKeeper: SelfKeeperStatus;
}

export interface StopPreflightStatus {
  cluster: string;
  walletId?: string;
  activeSessions: number;
  unrevealedCommits: number;
  inFlightRounds: number;
  claimableRounds: number;
  claimableSolLamports: string;
  claimableSatAtoms: string;
  claimableBtcAtoms: string;
  openNonces: number;
  wensatWarmingAtoms: string;
  wensatActiveAtoms: string;
  wensatPendingRewardBtcAtoms: string;
  fcodDepositedAtoms: string;
  fcodXfcodAtoms: string;
  hasStaking?: boolean;
  canStopCompletely: boolean;
  blockingReasons: string[];
}

export interface ReconcileActionItem {
  step: string;
  status: string;
  detail: string;
  txSignature?: string;
}

export interface ReconcileStopResult {
  actions: ReconcileActionItem[];
  preflight: StopPreflightStatus;
}

export interface RPCTestResult {
  ok: boolean;
  sanitizedHost?: string;
  genesisHash?: string;
  cluster?: string;
  slot?: number;
  latencyMs?: number;
  witnessStatus?: string;
  error?: string;
}

function stepUpHeaders(token?: string): Record<string, string> | undefined {
  return token ? { "X-Fased-Step-Up": token } : undefined;
}

export async function fetchMiningStatus(
  core: CoreReq,
  cluster = "devnet",
  walletId = "",
): Promise<MiningStatus> {
  const qs = walletId
    ? `cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`
    : `cluster=${encodeURIComponent(cluster)}`;
  return core.request<MiningStatus>(`mining/status?${qs}`);
}

export async function fetchMiningLifecycle(
  core: CoreReq,
  cluster = "devnet",
  walletId = "",
): Promise<MiningLifecycleStatus> {
  const qs = walletId
    ? `cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`
    : `cluster=${encodeURIComponent(cluster)}`;
  return core.request<MiningLifecycleStatus>(`mining/lifecycle?${qs}`);
}

export async function activateMining(
  core: CoreReq,
  cluster = "devnet",
  walletId = "",
): Promise<MiningLifecycleStatus> {
  const qs = walletId
    ? `cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`
    : `cluster=${encodeURIComponent(cluster)}`;
  return core.request<MiningLifecycleStatus>(
    `mining/lifecycle/activate?${qs}`,
    "POST",
    {},
  );
}

export async function resumeMining(
  core: CoreReq,
  cluster = "devnet",
  walletId = "",
): Promise<MiningLifecycleStatus> {
  const qs = walletId
    ? `cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`
    : `cluster=${encodeURIComponent(cluster)}`;
  return core.request<MiningLifecycleStatus>(
    `mining/lifecycle/resume?${qs}`,
    "POST",
    {},
  );
}

export async function fetchMiningStopPreflight(
  core: CoreReq,
  cluster = "devnet",
  walletId = "",
): Promise<StopPreflightStatus> {
  const qs = walletId
    ? `cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`
    : `cluster=${encodeURIComponent(cluster)}`;
  return core.request<StopPreflightStatus>(
    `mining/lifecycle/preflight-stop?${qs}`,
  );
}

export async function reconcileMiningForStop(
  core: CoreReq,
  req: { walletId?: string; cluster?: string; includeStaking?: boolean },
  stepUpToken?: string,
): Promise<ReconcileStopResult> {
  return core.request<ReconcileStopResult>(
    "mining/lifecycle/reconcile",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function deactivateMining(
  core: CoreReq,
  req: {
    walletId?: string;
    cluster?: string;
    force?: boolean;
    acknowledgeForfeit?: boolean;
  },
): Promise<{
  lifecycle: MiningLifecycleStatus;
  preflight: StopPreflightStatus;
}> {
  return core.request<{
    lifecycle: MiningLifecycleStatus;
    preflight: StopPreflightStatus;
  }>("mining/lifecycle/deactivate", "POST", req);
}

export async function toggleMiningSelfKeeper(
  core: CoreReq,
  enabled: boolean,
  cluster = "devnet",
  walletId = "",
): Promise<MiningLifecycleStatus> {
  const qs = walletId
    ? `cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`
    : `cluster=${encodeURIComponent(cluster)}`;
  return core.request<MiningLifecycleStatus>(
    `mining/self-keeper/toggle?${qs}`,
    "POST",
    { enabled },
  );
}

export async function updateMiningSettings(
  core: CoreReq,
  req: { devnetProfile: "qa" | "release" },
  cluster = "devnet",
  walletId = "",
): Promise<MiningLifecycleStatus> {
  const qs = walletId
    ? `cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`
    : `cluster=${encodeURIComponent(cluster)}`;
  return core.request<MiningLifecycleStatus>(
    `mining/settings?${qs}`,
    "PUT",
    req,
  );
}

export async function testMiningRpc(
  core: CoreReq,
  req: { walletId?: string; cluster?: string; rpcUrl?: string },
): Promise<RPCTestResult> {
  return core.request<RPCTestResult>("mining/rpc/test", "POST", req);
}

export async function fetchMiningRound(
  core: CoreReq,
  cluster = "devnet",
): Promise<RoundTelemetry> {
  return core.request<RoundTelemetry>(
    `mining/round?cluster=${encodeURIComponent(cluster)}`,
  );
}

export async function fetchMiningCandles(
  core: CoreReq,
  interval = "10m",
  limit = 120,
): Promise<CandleResponse> {
  return core.request<CandleResponse>(
    `mining/candles?interval=${encodeURIComponent(interval)}&limit=${limit}`,
  );
}

export async function fetchMiningProtocolStats(
  core: CoreReq,
  cluster = "devnet",
): Promise<ProtocolStats> {
  return core.request<ProtocolStats>(
    `mining/protocol-stats?cluster=${encodeURIComponent(cluster)}`,
  );
}

export async function fetchMiningLeaderboard(
  core: CoreReq,
  cluster = "devnet",
  window = "24h",
): Promise<LeaderboardResponse> {
  return core.request<LeaderboardResponse>(
    `mining/leaderboard?cluster=${encodeURIComponent(cluster)}&window=${encodeURIComponent(window)}`,
  );
}

export async function fetchMiningPortfolio(
  core: CoreReq,
  cluster = "devnet",
  walletId = "",
): Promise<PortfolioResponse> {
  return core.request<PortfolioResponse>(
    `mining/portfolio?cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`,
  );
}

export async function fetchMiningStaking(
  core: CoreReq,
  cluster = "devnet",
  walletId = "",
): Promise<StakingOverviewResponse> {
  return core.request<StakingOverviewResponse>(
    `mining/staking?cluster=${encodeURIComponent(cluster)}&walletId=${encodeURIComponent(walletId)}`,
  );
}

export async function fetchMiningHistory(
  core: CoreReq,
  limit = 24,
): Promise<StreakEntry[]> {
  const res = await core.request<{ streak: StreakEntry[] }>(
    `mining/history?limit=${limit}`,
  );
  return res.streak ?? [];
}

export async function listSavedMiningStrategies(
  core: CoreReq,
): Promise<{ strategies: SavedStrategy[]; presets: StrategyPreset[] }> {
  return core.request("mining/strategies");
}

export async function saveMiningStrategy(
  core: CoreReq,
  input: Partial<SavedStrategy>,
): Promise<SavedStrategy> {
  const res = await core.request<{ strategy: SavedStrategy }>(
    "mining/strategies",
    "POST",
    input,
  );
  return res.strategy;
}

export async function deleteMiningStrategy(
  core: CoreReq,
  id: string,
): Promise<void> {
  await core.request(`mining/strategies/${encodeURIComponent(id)}`, "DELETE");
}

export async function simulateMiningStrategy(
  core: CoreReq,
  req: SimulateRequest,
): Promise<SimulateResponse> {
  return core.request<SimulateResponse>(
    "mining/strategies/simulate",
    "POST",
    req,
  );
}

export async function previewMiningCommit(
  core: CoreReq,
  req: CommitRequest,
): Promise<CommitPreview> {
  return core.request<CommitPreview>("mining/preview", "POST", req);
}

export async function submitMiningCommit(
  core: CoreReq,
  req: CommitRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/commit",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitMiningReveal(
  core: CoreReq,
  req: RevealRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/reveal",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitMiningClaim(
  core: CoreReq,
  req: ClaimRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/claim",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitMiningClaimAll(
  core: CoreReq,
  walletId: string,
  cluster = "devnet",
  assets: string[] = ["sol", "sat", "btc"],
  stepUpToken?: string,
  options?: { roundSlot?: number; includeStaking?: boolean },
): Promise<{ ledgers: unknown[]; count: number }> {
  return core.request(
    "mining/claim-all",
    "POST",
    {
      walletId,
      cluster,
      assets,
      ...(options?.roundSlot && options.roundSlot > 0
        ? { roundSlot: options.roundSlot }
        : {}),
      ...(options?.includeStaking ? { includeStaking: true } : {}),
    },
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitMiningStake(
  core: CoreReq,
  req: StakeActionRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/stake",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitMiningActivateStake(
  core: CoreReq,
  req: StakeActionRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/activate-stake",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitMiningUnstake(
  core: CoreReq,
  req: StakeActionRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/unstake",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitMiningClaimStaking(
  core: CoreReq,
  req: StakeActionRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/claim-staking",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export interface WalletRoundProgress {
  walletId: string;
  roundSlot: number;
  committed: number;
  pending: number;
  revealed: number;
}

export async function listMiningActivity(
  core: CoreReq,
  cluster: string,
  entrySlot: number,
) {
  const res = await core.request<{
    sessions: SessionRecord[];
    activity: WalletRoundProgress[];
  }>(
    `mining/sessions?cluster=${encodeURIComponent(cluster)}&entrySlot=${entrySlot}`,
  );
  if (!Array.isArray(res.activity))
    throw Error("Wallet execution status unavailable");
  return { sessions: res.sessions ?? [], activity: res.activity };
}

export async function createMiningSession(
  core: CoreReq,
  session: Partial<SessionRecord>,
  stepUpToken?: string,
): Promise<SessionRecord> {
  const res = await core.request<{ session: SessionRecord }>(
    "mining/sessions",
    "POST",
    session,
    undefined,
    stepUpHeaders(stepUpToken),
  );
  return res.session;
}

export async function depositMiningSession(
  core: CoreReq,
  id: string,
  depositSol: number,
): Promise<SessionRecord> {
  const res = await core.request<{ session: SessionRecord }>(
    `mining/sessions/${encodeURIComponent(id)}/deposit`,
    "POST",
    { depositSol },
  );
  return res.session;
}

export async function stopMiningSession(
  core: CoreReq,
  id: string,
): Promise<SessionRecord> {
  const res = await core.request<{ session: SessionRecord }>(
    `mining/sessions/${encodeURIComponent(id)}/stop`,
    "POST",
    {},
  );
  return res.session;
}

export async function closeMiningSession(
  core: CoreReq,
  id: string,
): Promise<SessionRecord> {
  const res = await core.request<{ session: SessionRecord }>(
    `mining/sessions/${encodeURIComponent(id)}/close`,
    "POST",
    {},
  );
  return res.session;
}

export async function fetchMiningPolicy(
  core: CoreReq,
  walletId: string,
): Promise<SolanaWallet> {
  const res = await core.request<{ wallet: SolanaWallet }>(
    `mining/policy?walletId=${encodeURIComponent(walletId)}`,
  );
  return res.wallet;
}

export async function updateMiningPolicy(
  core: CoreReq,
  input: {
    walletId: string;
    approvalMode?: string;
    autoApproveMaxUsd?: number;
    autoConfirmManual?: boolean;
    maxPerTxLamports?: string;
    maxDailyLamports?: string;
    mining: MiningPolicyInput;
    confirmLoosen?: boolean;
    expectedPolicyHash?: string;
  },
  stepUpToken?: string,
): Promise<SolanaWallet> {
  const res = await core.request<{ wallet: SolanaWallet }>(
    "mining/policy",
    "PUT",
    input,
    undefined,
    stepUpHeaders(stepUpToken),
  );
  return res.wallet;
}

// Draining wallets stay selectable for existing positions, but are never
// preferred over an available wallet on first use.
export function walletSessions<
  T extends Pick<SessionRecord, "walletId" | "cluster">,
>(sessions: T[], cluster: string, walletId: string) {
  return sessions.filter(
    (s) => !!walletId && s.walletId === walletId && s.cluster === cluster,
  );
}

export function miningReplacements(
  wallets: SolanaWallet[],
  cluster: string,
  sourceId: string,
) {
  return filterRoleMiningWallets(wallets, cluster).filter(
    (w) => w.id !== sourceId && !w.policy.draining && !w.policy.frozen,
  );
}

export function preferredMiningWallet(
  wallets: SolanaWallet[],
  cluster: string,
  preferred: string,
  activeId = "",
) {
  const eligible = filterRoleMiningWallets(wallets, cluster);
  // Only initial selection may fall back. Losing a draft's wallet blocks it.
  if (activeId) return eligible.find((w) => w.id === activeId)?.id ?? "";
  return (
    (
      eligible.find((w) => w.id === preferred) ??
      eligible.find((w) => !w.policy?.frozen && !w.policy?.draining) ??
      eligible[0]
    )?.id ?? ""
  );
}

export function filterRoleMiningWallets(
  wallets: SolanaWallet[],
  cluster?: string,
): SolanaWallet[] {
  const rawWant = (cluster ?? "").toLowerCase().trim();
  const normalize = (value?: string) => {
    const id = value?.toLowerCase().trim();
    return id === "mainnet" ? "mainnet-beta" : id;
  };
  const want = normalize(rawWant);
  if (want && want !== "mainnet-beta" && want !== "devnet") return [];
  return wallets.filter((w) => {
    if (
      w.role !== "mining" ||
      w.custody !== "native_signer" ||
      w.policy?.archived
    )
      return false;
    if (!want) return true;
    if (!w.rpc?.configured || normalize(w.rpc.cluster) !== want) return false;
    return !w.policy?.mining || normalize(w.policy.mining.cluster) === want;
  });
}

export async function listRoleMiningWallets(
  core: CoreReq,
  cluster?: string,
): Promise<SolanaWallet[]> {
  const res = await listWallets(core);
  return filterRoleMiningWallets(res.wallets ?? [], cluster);
}

export async function requestMiningStepUpToken(
  core: CoreReq,
  password: string,
  action:
    "policy" | "execute" | "mining-session" | "mining-claim-all" | "wallet",
  walletId: string,
  bindingDigest = "",
): Promise<string> {
  const res = await requestStepUpToken(
    core,
    password,
    action,
    walletId || "*",
    bindingDigest,
  );
  return res.stepUpToken;
}

export interface OracleNodeInfo {
  endpoint: string;
  schema?: string;
  recorderIndex: number;
  recorderPubkey?: string;
  expectedPubkey?: string;
  pubkeyVerified?: boolean;
  clockSynced?: boolean;
  clockBoundUs?: number;
  latestWindowSlot?: string;
  latestPhase?: number;
  healthy: boolean;
  latencyMs?: number;
  error?: string;
}

export interface OracleClusterStatus {
  cluster: string;
  quorumMet: boolean;
  online: number;
  total: number;
  endpoints: string[];
  nodes: OracleNodeInfo[];
  observedAt: number;
}

export async function fetchMiningOracleStatus(
  core: CoreReq,
  cluster = "devnet",
): Promise<OracleClusterStatus> {
  return core.request<OracleClusterStatus>(
    `mining/oracle?cluster=${encodeURIComponent(cluster)}`,
  );
}

export async function fetchMiningManifest(
  core: CoreReq,
): Promise<ManifestStatus> {
  return core.request<ManifestStatus>("mining/manifest");
}

export async function syncMiningManifest(
  core: CoreReq,
): Promise<{ manifest: ManifestStatus; synced: boolean; error: string }> {
  return core.request("mining/manifest/sync", "POST", {});
}

export async function fetchSelfKeeperStatus(
  core: CoreReq,
): Promise<SelfKeeperStatus> {
  return core.request<SelfKeeperStatus>("mining/self-keeper");
}

export async function triggerSelfKeeperSweep(
  core: CoreReq,
): Promise<SelfKeeperStatus> {
  return core.request<SelfKeeperStatus>("mining/self-keeper/sweep", "POST", {});
}

export interface SaltBackupEnvelope {
  schema: string;
  walletId: string;
  walletPublicKey: string;
  cluster: string;
  programId: string;
  ledgerId: string;
  exportedAt: number;
  entryCount: number;
  kdf: string;
  kdfTime: number;
  kdfMemoryKiB: number;
  kdfSaltB64: string;
  nonceB64: string;
  ciphertextB64: string;
}

export async function exportMiningSaltBackup(
  core: CoreReq,
  req: {
    walletId: string;
    cluster?: string;
    passphrase: string;
    includeRevealed?: boolean;
  },
  stepUpToken?: string,
): Promise<{ bundle: SaltBackupEnvelope }> {
  return core.request(
    "mining/salts/export",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function importMiningSaltBackup(
  core: CoreReq,
  req: {
    walletId: string;
    cluster?: string;
    passphrase: string;
    bundle: SaltBackupEnvelope;
  },
): Promise<{ imported: number; skipped: number }> {
  return core.request("mining/salts/import", "POST", req);
}

export async function submitMiningCloseNonce(
  core: CoreReq,
  req: CloseNonceRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/close-nonce",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitMiningReclaimLp(
  core: CoreReq,
  req: ClaimRequest,
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/reclaim-lp",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function fetchMiningWalletLedger(
  core: CoreReq,
  walletId: string,
  cluster = "devnet",
  sync = false,
  limit = 200,
): Promise<{ rounds: ArchivedWalletRound[] }> {
  const qs = new URLSearchParams({
    cluster,
    walletId,
    limit: String(limit),
  });
  if (sync) qs.set("sync", "1");
  return core.request(`mining/wallet-ledger?${qs.toString()}`);
}

export async function fetchMiningJournalNotes(
  core: CoreReq,
  walletId: string,
  cluster = "devnet",
): Promise<{ notes: Record<string, JournalNoteRecord> }> {
  const qs = new URLSearchParams({ cluster, walletId });
  return core.request(`mining/journal-notes?${qs.toString()}`);
}

export async function upsertMiningJournalNote(
  core: CoreReq,
  req: {
    cluster?: string;
    walletId: string;
    roundSlot: number;
    note: string;
    tags: string[];
  },
): Promise<{ note: JournalNoteRecord }> {
  return core.request("mining/journal-notes", "PUT", req);
}

export async function runMiningPipelineBacktest(
  core: CoreReq,
  req: {
    cluster?: string;
    pipeline: unknown;
    limit?: number;
    innerBps?: number;
    outerBps?: number;
  },
): Promise<PipelineBacktestResult> {
  return core.request("mining/pipeline/backtest", "POST", req);
}

export async function fetchFcodStakingState(
  core: CoreReq,
  cluster = "devnet",
  walletId = "",
): Promise<FcodStakingState> {
  const qs = new URLSearchParams({ cluster });
  if (walletId) qs.set("walletId", walletId);
  return core.request(`mining/fcod-staking/state?${qs.toString()}`);
}

export async function submitFcodStakeDeposit(
  core: CoreReq,
  req: {
    walletId: string;
    cluster?: string;
    amount: number;
    amountAtoms?: string;
    minOut?: number;
    slippageBps?: number;
  },
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/fcod-staking/deposit",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export async function submitFcodStakeRedeem(
  core: CoreReq,
  req: {
    walletId: string;
    cluster?: string;
    amount: number;
    amountAtoms?: string;
    minOut?: number;
    slippageBps?: number;
  },
  stepUpToken?: string,
): Promise<{ review: unknown; ledger: unknown }> {
  return core.request(
    "mining/fcod-staking/redeem",
    "POST",
    req,
    undefined,
    stepUpHeaders(stepUpToken),
  );
}

export const DEFAULT_PRESETS: StrategyPreset[] = [
  {
    id: "wide",
    name: "Wide",
    description: "Uniform 20% across A..E",
    mode: "neutral",
    bucketsBps: [2000, 2000, 2000, 2000, 2000],
    curve: [],
  },
  {
    id: "center",
    name: "Center",
    description: "Range-bound mean reversion",
    mode: "neutral",
    bucketsBps: [500, 1500, 6000, 1500, 500],
    curve: [],
  },
  {
    id: "trend-up",
    name: "Trend ↑",
    description: "Bullish breakout bias",
    mode: "directional",
    bucketsBps: [500, 1000, 1500, 4500, 2500],
    curve: [],
  },
  {
    id: "trend-down",
    name: "Trend ↓",
    description: "Bearish breakdown bias",
    mode: "directional",
    bucketsBps: [2500, 4500, 1500, 1000, 500],
    curve: [],
  },
  {
    id: "tails",
    name: "Tails",
    description: "Volatility breakout wings",
    mode: "defensive",
    bucketsBps: [4000, 1000, 0, 1000, 4000],
    curve: [],
  },
  {
    id: "custom",
    name: "Custom",
    description: "Direct pointer curve edit",
    mode: "neutral",
    bucketsBps: [2000, 2000, 2000, 2000, 2000],
    curve: [],
  },
];

// A task with no complete execution binding belongs in the Tasks workspace.
export function miningTaskScope(
  binding: { walletHandle?: string; cluster?: string } | undefined,
  cluster: string,
  walletId: string,
  handle?: string,
): "selected" | "unbound" | "other" {
  const network = binding?.cluster?.trim();
  const wallet = binding?.walletHandle?.trim();
  if (network && network !== cluster) return "other";
  if (
    !walletId ||
    (wallet &&
      wallet !== walletId &&
      wallet !== `@wallet:${walletId}` &&
      wallet !== handle?.trim())
  )
    return "other";
  return wallet && network ? "selected" : "unbound";
}
