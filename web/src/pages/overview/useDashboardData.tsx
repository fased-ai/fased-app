import { subscribeWorkspaceRefresh } from "../../stream-store";
import type { DashboardSession } from "./useDashboardSession";
import type { OverviewLayout } from "./useOverviewLayout";
import { portfolioHoldings } from "../../components/wallets/wallet-helpers";
import { useLiveMargin } from "../../components/trade/useLiveMargin";
import { useCallback, useEffect, useMemo, useRef } from "react";
import { mapWithConcurrency } from "../../lib/rpc-pace";
import { fetchInstruments } from "../../market-data";
import {
  fetchWalletBalance,
  listWallets,
  type SolanaWallet,
  type WalletBalanceResult,
} from "../../wallets";
import { fetchMiningPortfolio, fetchMiningStatus } from "../../wen-mining";
import { getTradeState, listTradeBots } from "../../trade-engine";
import { listUniversalTasks } from "../../tasks";
import {
  automationStateLabel,
  getAutomationState,
  listNotifications,
  setAutomationState,
} from "../../automation";
import { fetchIntelEvents } from "../../news";
export function useDashboardData(
  session: DashboardSession,
  overviewLayout: OverviewLayout,
) {
  const reload = useCallback(() => {
    session.setRefreshTick((v) => v + 1);
  }, []);

  useEffect(() => {
    if (!session.isReady) return;
    return subscribeWorkspaceRefresh(
      session.streamClient,
      ["mining", "tasks", "automation", "intel", "notifications"],
      300,
      (full) => {
        if (full) session.lastBalanceFetchRef.current = 0;
        reload();
      },
    );
  }, [session.isReady, session.streamClient, reload]);

  useEffect(() => {
    const clean = session.loadError.trim();
    if (!clean) return;
    session.pushNotification({
      source: "system",
      tone: "error",
      styleOverride: "toast",
      title: session.t(clean),
      actionLabel: session.t("Reload"),
      onAction: reload,
      record: false,
      dedupeKey: `overview-err:${clean}`,
      durationMs: 6000,
    });
  }, [session.loadError, session.pushNotification, reload, session.t]);

  const reqCore = useMemo(
    () => ({
      mode: session.core.mode,
      instanceId: session.core.instanceId,
      request: session.core.request,
      stream: session.core.stream,
      streamGet: session.core.streamGet,
    }),
    [
      session.core.mode,
      session.core.instanceId,
      session.core.request,
      session.core.stream,
      session.core.streamGet,
    ],
  );

  // Hydrate shared instruments ONLY when a bridged Trading or News pane is mounted on #overview.
  useEffect(() => {
    if (
      !session.isReady ||
      (!overviewLayout.hasTradeBridgePanes &&
        !overviewLayout.hasNewsBridgePanes)
    )
      return;
    if (overviewLayout.hlInstruments.length > 0) return;
    let alive = true;
    void fetchInstruments(reqCore, "hyperliquid")
      .then((list) => {
        if (alive && Array.isArray(list) && list.length > 0) {
          overviewLayout.setHlInstruments(list);
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [
    session.isReady,
    overviewLayout.hasTradeBridgePanes,
    overviewLayout.hasNewsBridgePanes,
    overviewLayout.hlInstruments.length,
    reqCore,
  ]);

  useEffect(() => {
    if (!session.isReady) {
      session.setWallets([]);
      session.setBalances({});
      session.setMining(null);
      session.setMiningPortfolio(null);
      session.setTradeSnap(null);
      session.setTradeBots([]);
      session.setTasks([]);
      session.setAutoState(null);
      session.setUnreadAlerts(0);
      session.setHeadlines([]);
      session.setLoadError("");
      return;
    }

    let cancelled = false;
    session.setLoadError("");

    async function loadDashboard() {
      // Wave 1 (max 4 concurrent — leaves HTTP/1.1 sockets free for user actions)
      const [walletsRes, tasksRes, autoRes, ntfRes] = await Promise.allSettled([
        listWallets(reqCore),
        listUniversalTasks(reqCore, { limit: 12 }),
        getAutomationState(reqCore),
        listNotifications(reqCore, { limit: 5 }),
      ]);
      if (cancelled) return;

      const walletList: SolanaWallet[] =
        walletsRes.status === "fulfilled"
          ? (walletsRes.value.wallets ?? [])
          : [];
      session.setWallets(walletList);
      if (!walletList.length) {
        session.setBalances({});
        session.lastBalanceFetchRef.current = 0;
      }
      session.setTasks(
        tasksRes.status === "fulfilled" ? (tasksRes.value ?? []) : [],
      );
      session.setAutoState(
        autoRes.status === "fulfilled" ? autoRes.value : null,
      );
      if (ntfRes.status === "fulfilled")
        session.setUnreadAlerts(ntfRes.value.unreadCount ?? 0);
      if (
        [walletsRes, tasksRes, autoRes].some(
          (result) => result.status === "rejected",
        )
      )
        session.setLoadError("Dashboard data unavailable");

      // Wave 2 (Trading & News)
      const [tradeRes, intelRes] = await Promise.allSettled([
        getTradeState(reqCore),
        fetchIntelEvents(reqCore, { limit: 8 }),
      ]);
      if (cancelled) return;

      session.setTradeSnap(
        tradeRes.status === "fulfilled" ? tradeRes.value : null,
      );
      if (tradeRes.status === "rejected")
        session.setLoadError("Dashboard data unavailable");
      if (intelRes.status === "fulfilled")
        session.setHeadlines(intelRes.value.events ?? []);

      // Wave 3 (Mining & Bots telemetry)
      const [miningRes, botsRes] = await Promise.allSettled([
        fetchMiningStatus(reqCore),
        listTradeBots(reqCore),
      ]);
      if (cancelled) return;

      if (miningRes.status === "fulfilled") session.setMining(miningRes.value);
      session.setTradeBots(
        botsRes.status === "fulfilled" ? (botsRes.value ?? []) : [],
      );

      if (
        walletList.length > 0 &&
        !cancelled &&
        (session.refreshTick === 0 ||
          Date.now() - session.lastBalanceFetchRef.current > 30_000)
      ) {
        session.lastBalanceFetchRef.current = Date.now();
        const balanceTargets = walletList.filter(
          (w) =>
            w.rpc?.cluster === "mainnet-beta" &&
            !w.policy?.archived &&
            w.role !== "watch",
        );
        const balResults = await mapWithConcurrency(
          balanceTargets,
          2,
          (w) => fetchWalletBalance(reqCore, w.id),
          { minWaveDelayMs: 550, isCancelled: () => cancelled },
        );
        if (!cancelled) {
          const nextBalances: Record<string, WalletBalanceResult> = {};
          balResults.forEach((res, idx) => {
            if (res && res.status === "fulfilled") {
              nextBalances[balanceTargets[idx].id] = res.value;
            }
          });
          session.setBalances(nextBalances);
        }

        const miningWallet =
          walletList.find((w) => w.role === "mining") ?? walletList[0];
        if (miningWallet && !cancelled) {
          try {
            const miningCluster =
              miningWallet.rpc.cluster === "mainnet-beta"
                ? "mainnet-beta"
                : "devnet";
            const port = await fetchMiningPortfolio(
              reqCore,
              miningCluster,
              miningWallet.id,
            );
            if (!cancelled) session.setMiningPortfolio(port);
          } catch {
            // Optional portfolio telemetry
          }
        }
      }
    }

    void loadDashboard();

    return () => {
      cancelled = true;
    };
  }, [session.isReady, session.core.instanceId, reqCore, session.refreshTick]);

  const { liveSol: totalSol, liveWalletCount } = useMemo(
    () => portfolioHoldings([], session.wallets, session.balances),
    [session.balances, session.wallets],
  );
  const activeTasksCount = useMemo(
    () => session.tasks.filter((item) => item.status === "active").length,
    [session.tasks],
  );

  const runningBotsCount = useMemo(
    () => session.tradeBots.filter((b) => b.status === "running").length,
    [session.tradeBots],
  );

  const activePlans = useMemo(
    () =>
      (session.tradeSnap?.plans ?? []).filter(
        (p) =>
          p.status !== "cancelled" &&
          p.status !== "canceled" &&
          p.status !== "rejected" &&
          p.status !== "completed" &&
          p.status !== "filled",
      ),
    [session.tradeSnap],
  );

  const totalUnrealizedPnl = useLiveMargin();
  const tradingStopped =
    session.isReady && typeof session.tradeSnap?.killSwitchActive === "boolean"
      ? session.tradeSnap.killSwitchActive
      : null;
  const automation =
    session.isReady &&
    typeof session.autoState?.killSwitchActive === "boolean" &&
    typeof session.autoState.paused === "boolean"
      ? session.autoState
      : null;
  const automationAction = !automation
    ? null
    : automation.killSwitchActive
      ? "unkill"
      : automation.paused
        ? "resume"
        : "pause";
  const automationActionLabel = !automationAction
    ? "Automation status unknown"
    : automationAction === "pause"
      ? "Pause automation"
      : "Resume automation";
  const pending = useRef(false);
  const controlDisabled = session.controlBusy || !automationAction;

  async function applyAutomationAction() {
    if (controlDisabled || pending.current || !automationAction) return;
    pending.current = true;
    session.setControlBusy(true);
    session.setLoadError("");
    try {
      session.setAutoState(
        await setAutomationState(session.core, automationAction),
      );
    } catch (err) {
      session.setAutoState(null);
      session.setLoadError(
        err instanceof Error ? err.message : "Failed to update control state",
      );
    } finally {
      pending.current = false;
      session.setControlBusy(false);
    }
  }

  const handleBridgeSelectSymbol = useCallback(
    (venue: string, symbol: string) => {
      if (overviewLayout.hasTradeBridgePanes) {
        overviewLayout.setBridgeSymbolReq({ venue, symbol, nonce: Date.now() });
      } else {
        session.navigate("trade");
      }
    },
    [overviewLayout.hasTradeBridgePanes, session.navigate],
  );

  const round = session.mining?.round;
  const automationLabel = automation
    ? automationStateLabel(automation)
    : "Automation status unknown";

  return {
    controlDisabled,
    applyAutomationAction,
    automationActionLabel,
    automationAction,
    reload,
    totalSol,
    liveWalletCount,
    activeTasksCount,
    runningBotsCount,
    activePlans,
    totalUnrealizedPnl,
    tradingStopped,
    handleBridgeSelectSymbol,
    round,
    automationLabel,
  };
}
export type DashboardData = ReturnType<typeof useDashboardData>;
