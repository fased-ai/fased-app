import {
  useFunding,
  fundingStatus,
  type FundingStatus,
} from "../../pages/mine/mine-funding";
import { sessionWalletBinding } from "../../pages/mine/MineWalletBatch";
import {
  walletClaimMode,
  type ClaimMode,
} from "../../pages/mine/mine-claim-state";
import { claimSummary } from "../../pages/mine/mine-round-history";
import {
  computeMiningBudget,
  parseDecimalToLamports,
} from "../../pages/mine/mine-budget";
import {
  createContext,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import { listWallets, type SolanaWallet } from "../../wallets";
import {
  DEFAULT_PRESETS,
  closeMiningSession,
  createMiningSession,
  depositMiningSession,
  fetchFcodStakingState,
  fetchMiningCandles,
  fetchMiningLeaderboard,
  fetchMiningPortfolio,
  fetchMiningProtocolStats,
  fetchMiningStaking,
  fetchMiningStatus,
  fetchSelfKeeperStatus,
  type SelfKeeperStatus,
  filterRoleMiningWallets,
  preferredMiningWallet,
  stopMiningSession,
  submitFcodStakeDeposit,
  submitFcodStakeRedeem,
  submitMiningActivateStake,
  submitMiningClaim,
  submitMiningClaimAll,
  submitMiningClaimStaking,
  submitMiningCommit,
  submitMiningReveal,
  submitMiningStake,
  submitMiningUnstake,
  upsertMiningJournalNote,
  type CandleBar,
  type ClaimableRoundItem,
  type FcodStakingState,
  type LeaderboardResponse,
  type MiningStatus,
  type PortfolioResponse,
  type ProtocolStats,
  type StakingOverviewResponse,
  type StrategyPreset,
} from "../../wen-mining";
import {
  rebalanceBucketsBps,
  weightsBpsToCurve80,
} from "../../pages/MineAllocationCurve";
import { MineComposer, type ComposerTab } from "../../pages/mine/MineComposer";
import { MineDepthRail } from "../../pages/mine/MineDepthRail";
import {
  MineMarketChart,
  type ChartInterval,
  type FocusedMarketRound,
} from "../../pages/mine/MineMarketChart";
import {
  resolveEffectiveEndsAtSec,
  useRoundPhaseStage,
  entryBaseSlot,
  type RoundPhaseStage,
} from "../../pages/mine/RoundCountdown";
import { MineJournalPane } from "../../pages/mine/MineJournalPane";
import { StepUpModal } from "../wallets/StepUpModal";
import { useWalletStepUp } from "../wallets/useWalletStepUp";
import "../../pages/MineWorkspace.css";
import "../../pages/mine/MineTerminalGrid.css";
import "./OverviewMineBridgePane.css";

const MineStakePage = lazyWithRetry(() =>
  import("../../pages/mine/MineStakePage").then((m) => ({
    default: m.MineStakePage,
  })),
);

const MinePortfolioPage = lazyWithRetry(() =>
  import("../../pages/mine/MinePortfolioPage").then((m) => ({
    default: m.MinePortfolioPage,
  })),
);

export type OverviewMineBridgeKind =
  | "mine_chart"
  | "mine_composer"
  | "mine_depth"
  | "mine_stake"
  | "mine_portfolio"
  | "mine_journal";

interface OverviewMineBridgeContextValue {
  funding: FundingStatus;
  claimMode: ClaimMode;
  startMode: "now" | "next" | "plus2";
  setStartMode: (mode: "now" | "next" | "plus2") => void;
  entrySlot: number;
  endsAtSec: number;
  roundPhaseStage: RoundPhaseStage;
  selectWallet: (id: string) => void;
  cluster: "devnet" | "mainnet-beta";
  wallets: SolanaWallet[];
  selectedWalletId: string;
  currentWallet: SolanaWallet | null;
  status: MiningStatus | null;
  protoStats: ProtocolStats | null;
  portfolio: PortfolioResponse | null;
  staking: StakingOverviewResponse | null;
  fcodState: FcodStakingState | null;
  leaderboard: LeaderboardResponse | null;
  candles: CandleBar[];
  tenMinCandles: CandleBar[];
  candleInterval: ChartInterval;
  setCandleInterval: (iv: ChartInterval) => void;
  presets: StrategyPreset[];
  presetId: string;
  weightsBps: number[];
  composerTab: ComposerTab;
  setComposerTab: (tab: ComposerTab) => void;
  roundsCount: number;
  setRoundsCount: (n: number) => void;
  amountStr: string;
  setAmountStr: (v: string) => void;
  highlightRange: number | null;
  setHighlightRange: (
    next: number | null | ((prev: number | null) => number | null),
  ) => void;
  inspectedRound: FocusedMarketRound | null;
  setInspectedRound: (r: FocusedMarketRound | null) => void;
  activeStakeAsset: "wensat" | "fcod";
  setActiveStakeAsset: (a: "wensat" | "fcod") => void;
  busy: boolean;
  notice: string;
  error: string;
  selectPreset: (preset: StrategyPreset) => void;
  rebalanceCurve: (idx: number, nextBps: number) => void;
  submitPrimary: () => void;
  claimAsset: (asset: "sol" | "sat" | "btc", item?: ClaimableRoundItem) => void;
  claimAll: (slot?: number, includeStaking?: boolean) => void;
  manualReveal: () => void;
  stakeAction: (
    action: "stake" | "unstake" | "activate" | "claim_btc",
    amount?: number,
    atoms?: string,
  ) => void;
  fcodAction: (
    kind: "deposit" | "redeem",
    amount: number,
    atoms?: string,
  ) => void;
  sessionAction: (
    action: "deposit" | "stop" | "close",
    sessionId: string,
    sol?: number,
  ) => void;
  persistNote: (slot: number, note: string, tags?: string[]) => void;
  refresh: () => void;
}

const OverviewMineBridgeContext =
  createContext<OverviewMineBridgeContextValue | null>(null);

export function OverviewMineBridgeProvider({
  children,
}: {
  children: ReactNode;
}) {
  const core = useCore();
  const { t } = useUI();
  const { streamClient } = useWorkspace();

  const [cluster] = useState<"devnet" | "mainnet-beta">("devnet");
  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [preferredWalletId, setSelectedWalletId] = useState("");
  const [startMode, setStartMode] = useState<"now" | "next" | "plus2">("now");
  const [keeper, setKeeper] = useState<SelfKeeperStatus | null>(null);
  const [signerReady, setSignerReady] = useState(false);
  const loadSeq = useRef(0);
  const [status, setStatus] = useState<MiningStatus | null>(null);
  const [protoStats, setProtoStats] = useState<ProtocolStats | null>(null);
  const [portfolio, setPortfolio] = useState<PortfolioResponse | null>(null);
  const [staking, setStaking] = useState<StakingOverviewResponse | null>(null);
  const [fcodState, setFcodState] = useState<FcodStakingState | null>(null);
  const [leaderboard, setLeaderboard] = useState<LeaderboardResponse | null>(
    null,
  );
  const [candles, setCandles] = useState<CandleBar[]>([]);
  const [tenMinCandles, setTenMinCandles] = useState<CandleBar[]>([]);
  const [candleInterval, setCandleInterval] = useState<ChartInterval>("10m");

  const [presetId, setPresetId] = useState("wide");
  const [weightsBps, setWeightsBps] = useState<number[]>(
    () => DEFAULT_PRESETS[0]?.bucketsBps ?? [1000, 2000, 4000, 2000, 1000],
  );
  const [composerTab, setComposerTab] = useState<ComposerTab>("mine");
  const [roundsCount, setRoundsCount] = useState(1);
  const [amountStr, setAmountStr] = useState("0.1");
  const [highlightRange, setHighlightRange] = useState<number | null>(null);
  const [inspectedRound, setInspectedRound] =
    useState<FocusedMarketRound | null>(null);
  const [activeStakeAsset, setActiveStakeAsset] = useState<"wensat" | "fcod">(
    "wensat",
  );
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  const currentWallet = useMemo(
    () => wallets.find((w) => w.id === preferredWalletId) ?? null,
    [wallets, preferredWalletId],
  );
  // Retain the draft's identity through a failed read, but disable all actions.
  const selectedWalletId = currentWallet?.id ?? "";

  const presets = useMemo<StrategyPreset[]>(
    () => status?.presets ?? DEFAULT_PRESETS,
    [status?.presets],
  );

  const selectWallet = useCallback((id: string) => {
    loadSeq.current++;
    setPortfolio(null);
    setStaking(null);
    setFcodState(null);
    setStatus(null);
    setError("");
    setNotice("");
    setSelectedWalletId(id);
  }, []);
  const loadAll = useCallback(async () => {
    if (core.mode !== "ready") return;
    const seq = ++loadSeq.current;
    const wRes = await listWallets(core).catch(() => null);
    if (seq !== loadSeq.current) return;
    setSignerReady(!!wRes?.socketReady && !!wRes.miningSignerCompatible);
    if (!wRes) {
      setWallets([]);
      setFcodState(null);
      setPortfolio(null);
      setStaking(null);
      setStatus(null);
      setKeeper(null);
      return;
    }
    const mineWallets = filterRoleMiningWallets(wRes.wallets ?? [], cluster);
    setWallets(mineWallets);
    // Only auto-select at initial load. Removal must not move an existing draft.
    const activeId = preferredMiningWallet(
      mineWallets,
      cluster,
      "",
      preferredWalletId,
    );
    if (!preferredWalletId && activeId) {
      selectWallet(activeId);
      return;
    }
    if (!activeId) {
      setPortfolio(null);
      setStaking(null);
      setKeeper(null);
      setFcodState(null);
    }
    const [st, ps, lb, pf, stk, sk] = await Promise.all([
      fetchMiningStatus(core, cluster, activeId).catch(() => null),
      fetchMiningProtocolStats(core, cluster).catch(() => null),
      fetchMiningLeaderboard(core, cluster, "all").catch(() => null),
      activeId
        ? fetchMiningPortfolio(core, cluster, activeId).catch(() => null)
        : null,
      activeId
        ? fetchMiningStaking(core, cluster, activeId).catch(() => null)
        : null,
      activeId ? fetchSelfKeeperStatus(core).catch(() => null) : null,
    ]);
    if (seq !== loadSeq.current) return;
    setStatus(st?.cluster === cluster ? st : null);
    if (ps) setProtoStats(ps);
    if (lb) setLeaderboard(lb);
    setPortfolio(
      activeId && pf?.walletId === activeId && pf.cluster === cluster
        ? pf
        : null,
    );
    setStaking(
      activeId && stk?.walletId === activeId && stk.cluster === cluster
        ? stk
        : null,
    );
    setKeeper(sk);
  }, [core, cluster, preferredWalletId, selectWallet]);

  useEffect(() => {
    void loadAll();
    const onVisible = () => {
      if (!document.hidden) void loadAll();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      document.removeEventListener("visibilitychange", onVisible);
      loadSeq.current++;
    };
  }, [loadAll]);

  useEffect(() => {
    if (core.mode !== "ready" || !selectedWalletId) return;
    if (activeStakeAsset !== "fcod") return;
    let alive = true;
    void fetchFcodStakingState(core, cluster, selectedWalletId)
      .then((res) => {
        if (alive) setFcodState(res?.cluster === cluster ? res : null);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [core, cluster, selectedWalletId, activeStakeAsset]);

  useEffect(() => {
    if (core.mode !== "ready") return;
    let alive = true;
    void Promise.all([
      fetchMiningCandles(core, candleInterval, 120).catch(() => null),
      candleInterval === "10m"
        ? Promise.resolve(null)
        : fetchMiningCandles(core, "10m", 120).catch(() => null),
    ]).then(([mainRes, tenRes]) => {
      if (!alive) return;
      if (mainRes?.candles) {
        setCandles(mainRes.candles);
        if (candleInterval === "10m") setTenMinCandles(mainRes.candles);
      }
      if (tenRes?.candles) setTenMinCandles(tenRes.candles);
    });
    return () => {
      alive = false;
    };
  }, [core, candleInterval]);

  useEffect(() => {
    if (!streamClient || core.mode !== "ready") return;
    let timer: number | undefined;
    const unsub = streamClient.subscribe("mining", () => {
      if (typeof document !== "undefined" && document.hidden) return;
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        void loadAll();
      }, 600);
    });
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      unsub();
    };
  }, [streamClient, core.mode, loadAll]);

  const stepUp = useWalletStepUp({
    core,
    setBusy,
    setError,
    setNotice,
    t,
  });

  const selectPreset = useCallback((preset: StrategyPreset) => {
    setPresetId(preset.id);
    if (preset.bucketsBps?.length === 5) {
      setWeightsBps([...preset.bucketsBps]);
    }
  }, []);

  const rebalanceCurve = useCallback((idx: number, nextBps: number) => {
    setPresetId("custom");
    setWeightsBps((prev) => rebalanceBucketsBps(prev, idx, nextBps));
  }, []);

  const endsAtSec = useMemo(
    () =>
      resolveEffectiveEndsAtSec(
        status?.round?.endsAt,
        status?.round?.remainingSec,
      ),
    [status?.round],
  );
  const roundPhaseStage = useRoundPhaseStage(status?.round?.phase, endsAtSec);
  const scheduled = roundsCount > 1 || startMode !== "now";
  const entrySlot = entryBaseSlot(
    status?.round?.roundSlot ?? 0,
    roundPhaseStage,
    scheduled,
  );
  const targetSlot = entrySlot
    ? entrySlot + (startMode === "now" ? 0 : startMode === "next" ? 1 : 2)
    : 0;
  const claimMode = walletClaimMode(
    currentWallet,
    portfolio,
    selectedWalletId,
    cluster,
    signerReady,
    keeper,
    Math.floor(Date.now() / 1000),
  );
  const estimates = useFunding(
    core,
    cluster,
    core.mode === "ready" &&
      composerTab === "mine" &&
      currentWallet?.policy.mining?.cluster === cluster &&
      signerReady
      ? [currentWallet.id]
      : [],
    targetSlot,
    weightsBps.filter((w) => w > 0).length,
    roundsCount,
  );
  const funding = useMemo(
    () =>
      fundingStatus(
        estimates[selectedWalletId],
        parseDecimalToLamports(amountStr) ?? 0n,
      ),
    [estimates, selectedWalletId, amountStr],
  );
  const reviewKey = JSON.stringify([
    cluster,
    selectedWalletId,
    currentWallet?.policy.policyHash,
    currentWallet?.handle,
    currentWallet?.policy.frozen,
    currentWallet?.policy.draining,
    signerReady,
    startMode,
    targetSlot,
    roundsCount,
    amountStr,
    weightsBps,
    presetId,
    funding.blocked,
  ]);
  const currentReview = useRef(reviewKey);
  currentReview.current = reviewKey;
  const submitPrimary = useCallback(() => {
    if (
      funding.blocked ||
      !targetSlot ||
      !currentWallet ||
      !signerReady ||
      currentWallet.policy.frozen ||
      currentWallet.policy.draining
    )
      return;
    if (core.mode !== "ready" || !selectedWalletId || busy) return;
    const budget = computeMiningBudget({
      depositInput: amountStr,
      weightsBps,
      roundsCount,
    });
    if (!budget.valid) {
      setError(budget.error || "Review allocation.");
      return;
    }
    const sol = Number(budget.depositLamports) / 1e9;
    if (!Number.isFinite(sol) || sol <= 0) {
      setError("Enter a valid SOL amount");
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    const curve80 = weightsBpsToCurve80(weightsBps);
    const run = async (token?: string) => {
      if (currentReview.current !== reviewKey)
        throw Error("Mining details changed. Review again.");
      if (scheduled) {
        await createMiningSession(
          core,
          {
            ...sessionWalletBinding(currentWallet, cluster),
            strategyId: presetId,
            selectedSlots: Array.from(
              { length: roundsCount },
              (_, i) => targetSlot + i,
            ),
            startMode,
            mode: "auto",
            scheduleMode: "every",
            perRoundSol: Number(budget.perRoundLamports) / 1e9,
            depositSol: sol,
            roundsCount,
            curve: curve80,
          },
          token,
        );
        setNotice(`Started ${roundsCount}-round mining session.`);
      } else {
        await submitMiningCommit(
          core,
          {
            walletId: selectedWalletId,
            cluster,
            expectedRound: targetSlot,
            amountSol: sol,
            strategyId: presetId,
            bucketWeightsBps: weightsBps,
            curve: curve80,
          },
          token,
        );
        setNotice("Mining round submitted.");
      }
      await loadAll();
    };
    void stepUp
      .runWithStepUp(
        scheduled ? "mining-session" : "execute",
        selectedWalletId,
        run,
      )
      .catch((err) =>
        setError(err instanceof Error ? err.message : "Mining action failed"),
      )
      .finally(() => setBusy(false));
  }, [
    core,
    selectedWalletId,
    busy,
    funding.blocked,
    reviewKey,
    currentWallet,
    signerReady,
    startMode,
    targetSlot,
    scheduled,
    amountStr,
    weightsBps,
    roundsCount,
    cluster,
    presetId,
    loadAll,
    stepUp,
  ]);

  const claimAsset = useCallback(
    (asset: "sol" | "sat" | "btc", item?: ClaimableRoundItem) => {
      if (core.mode !== "ready" || !selectedWalletId || busy || !item) return;
      setBusy(true);
      setError("");
      void stepUp
        .runWithStepUp("mining-claim", selectedWalletId, async (token) => {
          await submitMiningClaim(
            core,
            {
              walletId: selectedWalletId,
              cluster,
              asset,
              roundSlot: item.roundSlot,
              shardId: item.shardId,
              page: item.page,
              entryRow: item.entryRow,
              entriesMask: item.entriesMask,
            },
            token,
          );
          setNotice("Claim submitted.");
          await loadAll();
        })
        .catch((err) =>
          setError(err instanceof Error ? err.message : "Claim failed"),
        )
        .finally(() => setBusy(false));
    },
    [core, selectedWalletId, busy, cluster, stepUp, loadAll],
  );

  const claimAll = useCallback(
    (slot?: number, includeStaking?: boolean) => {
      if (core.mode !== "ready" || !selectedWalletId || busy) return;
      setBusy(true);
      setError("");
      void stepUp
        .runWithStepUp("mining-claim", selectedWalletId, async (token) => {
          const result = await submitMiningClaimAll(
            core,
            selectedWalletId,
            cluster,
            ["sol", "sat", "btc"],
            token,
            { roundSlot: slot, includeStaking },
          );
          setNotice(
            result.ledgers?.length &&
              result.ledgers.every(
                (r) => (r as { state?: string })?.state === "confirmed",
              )
              ? "Claimed rewards."
              : "Claim submitted.",
          );
          await loadAll();
        })
        .catch((err) =>
          setError(err instanceof Error ? err.message : "Claim failed"),
        )
        .finally(() => setBusy(false));
    },
    [core, selectedWalletId, busy, cluster, stepUp, loadAll],
  );

  const manualReveal = useCallback(() => {
    const slot = status?.round?.roundSlot ?? 0;
    if (core.mode !== "ready" || !selectedWalletId || busy || slot <= 0) return;
    setBusy(true);
    setError("");
    void stepUp
      .runWithStepUp("mining-reveal", selectedWalletId, async (token) => {
        await submitMiningReveal(
          core,
          { walletId: selectedWalletId, cluster, roundSlot: slot },
          token,
        );
        setNotice("Reveal submitted.");
        await loadAll();
      })
      .catch((err) =>
        setError(err instanceof Error ? err.message : "Reveal failed"),
      )
      .finally(() => setBusy(false));
  }, [
    core,
    selectedWalletId,
    busy,
    cluster,
    status?.round?.roundSlot,
    stepUp,
    loadAll,
  ]);

  const stakeAction = useCallback(
    (
      action: "stake" | "unstake" | "activate" | "claim_btc",
      amount?: number,
      atoms?: string,
    ) => {
      if (core.mode !== "ready" || !selectedWalletId || busy) return;
      setBusy(true);
      setError("");
      void stepUp
        .runWithStepUp("mining-stake", selectedWalletId, async (token) => {
          if (action === "stake") {
            await submitMiningStake(
              core,
              {
                walletId: selectedWalletId,
                cluster,
                amountSat: amount,
                amountAtoms: atoms,
              },
              token,
            );
          } else if (action === "unstake") {
            await submitMiningUnstake(
              core,
              {
                walletId: selectedWalletId,
                cluster,
                amountSat: amount,
                amountAtoms: atoms,
              },
              token,
            );
          } else if (action === "activate") {
            await submitMiningActivateStake(
              core,
              { walletId: selectedWalletId, cluster },
              token,
            );
          } else {
            await submitMiningClaimStaking(
              core,
              { walletId: selectedWalletId, cluster },
              token,
            );
          }
          setNotice("Staking updated.");
          await loadAll();
        })
        .catch((err) =>
          setError(err instanceof Error ? err.message : "Staking failed"),
        )
        .finally(() => setBusy(false));
    },
    [core, selectedWalletId, busy, cluster, stepUp, loadAll],
  );

  const fcodAction = useCallback(
    (kind: "deposit" | "redeem", amount: number, atoms?: string) => {
      if (core.mode !== "ready" || !selectedWalletId || busy) return;
      setBusy(true);
      setError("");
      void stepUp
        .runWithStepUp("mining-stake", selectedWalletId, async (token) => {
          if (kind === "deposit") {
            await submitFcodStakeDeposit(
              core,
              {
                walletId: selectedWalletId,
                cluster,
                amount,
                amountAtoms: atoms,
              },
              token,
            );
          } else {
            await submitFcodStakeRedeem(
              core,
              {
                walletId: selectedWalletId,
                cluster,
                amount,
                amountAtoms: atoms,
              },
              token,
            );
          }
          const st = await fetchFcodStakingState(
            core,
            cluster,
            selectedWalletId,
          ).catch(() => null);
          setFcodState(st?.cluster === cluster ? st : null);
          setNotice("FCOD staking updated.");
        })
        .catch((err) =>
          setError(err instanceof Error ? err.message : "FCOD action failed"),
        )
        .finally(() => setBusy(false));
    },
    [core, selectedWalletId, busy, cluster, stepUp],
  );

  const sessionAction = useCallback(
    (action: "deposit" | "stop" | "close", sessionId: string, sol?: number) => {
      if (core.mode !== "ready" || busy) return;
      setBusy(true);
      void (async () => {
        try {
          if (action === "deposit" && sol && sol > 0) {
            await depositMiningSession(core, sessionId, sol);
          } else if (action === "stop") {
            await stopMiningSession(core, sessionId);
          } else if (action === "close") {
            await closeMiningSession(core, sessionId);
          }
          await loadAll();
        } catch (err) {
          setError(
            err instanceof Error ? err.message : "Session update failed",
          );
        } finally {
          setBusy(false);
        }
      })();
    },
    [core, busy, loadAll],
  );

  const persistNote = useCallback(
    (slot: number, note: string, tags?: string[]) => {
      if (core.mode !== "ready" || !selectedWalletId) return;
      void upsertMiningJournalNote(core, {
        cluster,
        walletId: selectedWalletId,
        roundSlot: slot,
        note,
        tags: tags ?? [],
      }).catch(() => {});
    },
    [core, cluster, selectedWalletId],
  );

  const value = useMemo<OverviewMineBridgeContextValue>(
    () => ({
      setStartMode,
      cluster,
      claimMode,
      startMode,
      entrySlot,
      endsAtSec,
      roundPhaseStage,
      selectWallet,
      funding,
      wallets,
      selectedWalletId,
      currentWallet,
      status,
      protoStats,
      portfolio,
      staking,
      fcodState,
      leaderboard,
      candles,
      tenMinCandles,
      candleInterval,
      setCandleInterval,
      presets,
      presetId,
      weightsBps,
      composerTab,
      setComposerTab,
      roundsCount,
      setRoundsCount,
      amountStr,
      setAmountStr,
      highlightRange,
      setHighlightRange,
      inspectedRound,
      setInspectedRound,
      activeStakeAsset,
      setActiveStakeAsset,
      busy,
      notice,
      error,
      selectPreset,
      rebalanceCurve,
      submitPrimary,
      claimAsset,
      claimAll,
      manualReveal,
      stakeAction,
      fcodAction,
      sessionAction,
      persistNote,
      refresh: () => void loadAll(),
    }),
    [
      cluster,
      claimMode,
      startMode,
      entrySlot,
      endsAtSec,
      roundPhaseStage,
      selectWallet,
      funding,
      wallets,
      selectedWalletId,
      currentWallet,
      status,
      protoStats,
      portfolio,
      staking,
      fcodState,
      leaderboard,
      candles,
      tenMinCandles,
      candleInterval,
      presets,
      presetId,
      weightsBps,
      composerTab,
      roundsCount,
      amountStr,
      highlightRange,
      inspectedRound,
      activeStakeAsset,
      busy,
      notice,
      error,
      selectPreset,
      rebalanceCurve,
      submitPrimary,
      claimAsset,
      claimAll,
      manualReveal,
      stakeAction,
      fcodAction,
      sessionAction,
      persistNote,
      loadAll,
    ],
  );

  return (
    <OverviewMineBridgeContext.Provider value={value}>
      {children}
      <StepUpModal
        mode={stepUp.stepUpMode}
        summary={stepUp.stepUpSummary}
        technicalDetails={stepUp.stepUpTechDetails}
        technicalDetailsLabel={t("Technical details")}
        error={stepUp.stepUpError}
        password={stepUp.stepUpPassword}
        confirmPassword={stepUp.stepUpPasswordConfirm}
        securityPosture={null}
        passkeyEnabled={false}
        busy={busy}
        t={t}
        onPasswordChange={(val) => {
          stepUp.setStepUpPassword(val);
          if (stepUp.stepUpError) stepUp.setStepUpError("");
        }}
        onConfirmPasswordChange={(val) => {
          stepUp.setStepUpPasswordConfirm(val);
          if (stepUp.stepUpError) stepUp.setStepUpError("");
        }}
        onSubmit={(e) => void stepUp.handleSubmitStepUp(e)}
        onSubmitPasskey={() => void stepUp.handleSubmitPasskeyStepUp()}
        onClose={stepUp.closeStepUpModal}
      />
    </OverviewMineBridgeContext.Provider>
  );
}

export function OverviewMineBridgePane({
  kind,
}: {
  kind: OverviewMineBridgeKind;
}) {
  const ctx = useContext(OverviewMineBridgeContext);
  const { navigate } = useWorkspace();
  const round = ctx?.status?.round;
  if (!ctx) return null;
  const { endsAtSec, roundPhaseStage, claimMode } = ctx;

  const mainnetLocked =
    ctx.cluster === "mainnet-beta" && !ctx.status?.mainnetEnabled;

  const claimBadgeCount =
    claimMode === "manual"
      ? claimSummary(ctx.portfolio?.claimItems ?? [], ctx.staking?.claimableBtc)
          .count
      : 0;

  const activeSessionsCount = (ctx.status?.sessions ?? []).filter(
    (s) => s.status === "running" || s.status === "active",
  ).length;

  const crowdWeightsBps: number[] =
    round && !round.crowdHidden && Array.isArray(round.buckets)
      ? (() => {
          const totals = round.buckets.map((b) =>
            Math.max(0, Number(b?.poolSol ?? 0)),
          );
          const sum = totals.reduce((a, b) => a + b, 0);
          return sum > 0
            ? totals.map((v) => Math.round((v / sum) * 10000))
            : [2000, 2000, 2000, 2000, 2000];
        })()
      : [2000, 2000, 2000, 2000, 2000];

  if (kind === "mine_chart") {
    return (
      <div
        className="wrx fased-mine-root fased-mine-pane-scope is-chart"
        data-testid="overview-mine-bridge-chart"
      >
        <div className="mine-chart-pane-host">
          <MineMarketChart
            candles={ctx.candles}
            tenMinCandles={ctx.tenMinCandles}
            interval={ctx.candleInterval}
            onIntervalChange={ctx.setCandleInterval}
            round={round}
            endsAtSec={endsAtSec}
            source={ctx.candles.length > 0 ? "live" : "unavailable"}
            streak={ctx.status?.streak ?? []}
            crowdWeights={crowdWeightsBps}
            userWeightsBps={ctx.weightsBps}
            highlightRange={ctx.highlightRange}
            onSelectHighlightRange={ctx.setHighlightRange}
            externalFocusRound={ctx.inspectedRound}
            onClearExternalFocus={() => ctx.setInspectedRound(null)}
            walletOwner={ctx.currentWallet?.publicKey ?? null}
            chartHeightPx={null}
          />
        </div>
      </div>
    );
  }

  if (kind === "mine_composer") {
    return (
      <div
        className="wrx fased-mine-root fased-mine-pane-scope is-composer"
        data-testid="overview-mine-bridge-composer"
      >
        <MineComposer
          composerTab={ctx.composerTab}
          onComposerTabChange={ctx.setComposerTab}
          presets={ctx.presets}
          presetId={ctx.presetId}
          weightsBps={ctx.weightsBps}
          selectedBucket={null}
          highlightRange={ctx.highlightRange}
          round={round}
          stats={ctx.protoStats}
          roundsCount={ctx.roundsCount}
          startMode={ctx.startMode}
          onStartModeChange={ctx.setStartMode}
          effectiveEntrySlot={ctx.entrySlot}
          walletName={ctx.currentWallet?.name}
          walletSelector={
            ctx.wallets.length > 1 ||
            (!ctx.currentWallet && ctx.wallets.length > 0) ? (
              <select
                aria-label="Mining wallet"
                className="mine-modal-input"
                disabled={ctx.busy}
                value={ctx.currentWallet?.id ?? ""}
                onChange={(e) => ctx.selectWallet(e.target.value)}
              >
                {!ctx.currentWallet && (
                  <option value="" disabled>
                    Select wallet
                  </option>
                )}
                {ctx.wallets.map((w) => (
                  <option key={w.id} value={w.id}>
                    {w.name} · {w.publicKey.slice(-5)}
                  </option>
                ))}
              </select>
            ) : undefined
          }
          claimMode={claimMode}
          walletFrozen={!!ctx.currentWallet?.policy.frozen}
          onQuickRounds={ctx.setRoundsCount}
          onOpenScheduleGrid={() => navigate("mine")}
          amountStr={ctx.amountStr}
          onAmountChange={ctx.setAmountStr}
          funding={ctx.funding}
          selectedWalletId={ctx.selectedWalletId}
          onSelectPreset={ctx.selectPreset}
          onCurveRebalance={ctx.rebalanceCurve}
          onOpenAllocationModal={() => navigate("mine")}
          onShareCurve={() => {
            const pct = ctx.weightsBps
              .map((b) => Math.round(b / 100))
              .join(",");
            void navigator.clipboard?.writeText(pct);
          }}
          onCopyAddress={(_label, addr) => {
            void navigator.clipboard?.writeText(addr);
          }}
          onPrimarySubmit={ctx.submitPrimary}
          onAddWallet={() => navigate("wallets/accounts")}
          hasUnrevealedEntries={false}
          onRevealRound={ctx.manualReveal}
          onClaimAsset={ctx.claimAsset}
          onClaimAll={ctx.claimAll}
          onClaimAndStake={() => ctx.claimAll(undefined, true)}
          onClaimStakingBtc={() => ctx.stakeAction("claim_btc")}
          onOpenJupiter={() => navigate("terminals/jupiter")}
          portfolio={ctx.portfolio}
          staking={ctx.staking}
          claimBadgeCount={claimBadgeCount}
          roundEndsAtSec={endsAtSec}
          roundPhaseStage={roundPhaseStage}
          cluster={ctx.cluster}
          mainnetLocked={mainnetLocked}
          mainnetGateNote={ctx.status?.mainnetGateNote}
          mintAddress={ctx.protoStats?.mintAddress ?? ""}
          poolAddress={ctx.protoStats?.poolAddress ?? ""}
          lpPriceNative={ctx.protoStats?.lpMarket?.priceNative ?? null}
          lpPriceUsd={ctx.protoStats?.lpMarket?.priceUsd ?? null}
          lpTvlUsd={ctx.protoStats?.lpMarket?.tvlUsd ?? null}
          lpSol={ctx.protoStats?.lpSol ?? 0}
          lpSat={ctx.protoStats?.lpSat ?? 0}
          busy={ctx.busy}
          notice={ctx.notice}
          error={ctx.error}
          pinnedRoundSlot={ctx.inspectedRound?.roundSlot ?? null}
          onReturnLive={() => ctx.setInspectedRound(null)}
          activeSessionsCount={activeSessionsCount}
          walletDraining={Boolean(ctx.currentWallet?.policy?.draining)}
        />
      </div>
    );
  }

  if (kind === "mine_depth") {
    return (
      <div
        className="wrx fased-mine-root fased-mine-pane-scope is-depth"
        data-testid="overview-mine-bridge-depth"
      >
        <MineDepthRail
          round={round}
          leaderboard={ctx.leaderboard}
          highlightRange={ctx.highlightRange}
          onToggleHighlightRange={(idx) =>
            ctx.setHighlightRange((prev) => (prev === idx ? null : idx))
          }
          inspectedRoundSlot={ctx.inspectedRound?.roundSlot ?? null}
          onInspectMarketRound={ctx.setInspectedRound}
        />
      </div>
    );
  }

  if (kind === "mine_stake") {
    return (
      <div
        className="wrx fased-mine-root fased-mine-pane-scope mine-tg-embedded-subpage is-scroll-pane"
        data-testid="overview-mine-bridge-stake"
      >
        <Suspense fallback={<div className="ov-bridge-loading">Loading…</div>}>
          <MineStakePage
            claimMode={claimMode}
            staking={ctx.staking}
            fcodState={ctx.fcodState}
            activeAsset={ctx.activeStakeAsset}
            onAssetChange={ctx.setActiveStakeAsset}
            stats={ctx.protoStats}
            rounds={
              ctx.leaderboard?.roundsArchive?.length
                ? ctx.leaderboard.roundsArchive
                : (ctx.leaderboard?.rounds ?? [])
            }
            btcUsd={round?.markPriceUsd ?? null}
            cluster={ctx.cluster}
            selectedWalletId={ctx.selectedWalletId}
            online={Boolean(ctx.status)}
            mainnetLocked={mainnetLocked}
            busy={ctx.busy}
            error={ctx.error}
            unclaimedSatAtoms={(ctx.portfolio?.claimItems ?? []).reduce(
              (acc, c) =>
                acc +
                (typeof c.vestedSatAtoms === "string" &&
                /^[0-9]+$/.test(c.vestedSatAtoms)
                  ? BigInt(c.vestedSatAtoms)
                  : 0n),
              0n,
            )}
            onClaimAndStake={() => ctx.claimAll(undefined, true)}
            onStake={(amt, atoms) => ctx.stakeAction("stake", amt, atoms)}
            onUnstake={(amt, atoms) => ctx.stakeAction("unstake", amt, atoms)}
            onActivate={() => ctx.stakeAction("activate")}
            onClaimBtc={() => ctx.stakeAction("claim_btc")}
            onFcodDeposit={(amt, atoms) =>
              ctx.fcodAction("deposit", amt, atoms)
            }
            onFcodRedeem={(amt, atoms) => ctx.fcodAction("redeem", amt, atoms)}
            onRefreshStaking={ctx.refresh}
            onAddWallet={() => navigate("wallets/accounts")}
            onNavigateMine={() => navigate("mine")}
            autoStakeWensat={Boolean(
              ctx.currentWallet?.policy.mining?.autoStakeWensat,
            )}
          />
        </Suspense>
      </div>
    );
  }

  if (kind === "mine_portfolio") {
    return (
      <div
        className="wrx fased-mine-root fased-mine-pane-scope mine-tg-embedded-subpage is-scroll-pane"
        data-testid="overview-mine-bridge-portfolio"
      >
        <Suspense fallback={<div className="ov-bridge-loading">Loading…</div>}>
          <MinePortfolioPage
            claimMode={claimMode}
            portfolio={ctx.portfolio}
            staking={ctx.staking}
            stats={ctx.protoStats}
            leaderboard={ctx.leaderboard}
            sessions={ctx.status?.sessions ?? []}
            round={round}
            wallet={ctx.currentWallet ?? undefined}
            cluster={ctx.cluster}
            online={Boolean(ctx.status)}
            busy={ctx.busy}
            onClaimAsset={ctx.claimAsset}
            onClaimAll={ctx.claimAll}
            onClaimAndStake={() => ctx.claimAll(undefined, true)}
            onPersistJournalNote={ctx.persistNote}
            onClaimStakingBtc={() => ctx.stakeAction("claim_btc")}
            onDepositSession={(id, sol) =>
              ctx.sessionAction("deposit", id, sol)
            }
            onStopSession={(id) => ctx.sessionAction("stop", id)}
            onCloseSession={(id) => ctx.sessionAction("close", id)}
            onOpenPolicy={() => navigate("mine")}
            onAddWallet={() => navigate("wallets/accounts")}
            onRefresh={ctx.refresh}
            onNavigateMine={() => navigate("mine")}
            onNavigateStake={() => navigate("mine/stake")}
            onOpenRound={() => navigate("mine")}
            onReplayCurve={() => navigate("mine")}
          />
        </Suspense>
      </div>
    );
  }

  // mine_journal
  return (
    <div
      className="wrx fased-mine-root fased-mine-pane-scope is-journal-pane"
      data-testid="overview-mine-bridge-journal"
    >
      <MineJournalPane
        selectedWalletId={ctx.selectedWalletId}
        walletOwner={ctx.currentWallet?.publicKey ?? null}
        portfolio={ctx.portfolio}
        round={round}
        stats={ctx.protoStats}
        protocolRounds={ctx.leaderboard?.rounds ?? []}
        sessions={ctx.status?.sessions ?? []}
        onPersistJournalNote={ctx.persistNote}
        onOpenRound={() => navigate("mine")}
      />
    </div>
  );
}

export default OverviewMineBridgePane;
