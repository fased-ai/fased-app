import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useUI } from "../ui-preferences";
import {
  ArrowRight,
  Bell,
  Clock3,
  Globe2,
  Pickaxe,
  Plus,
  RefreshCw,
  Shield,
  TrendingUp,
  Wallet,
} from "../icons";
import { useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { StatusDotRail } from "../components/StatusDotRail";
import { mapWithConcurrency } from "../lib/rpc-pace";
import {
  fetchWalletBalance,
  listWallets,
  type SolanaWallet,
  type WalletBalanceResult,
} from "../wallets";
import {
  fetchMiningPortfolio,
  fetchMiningStatus,
  type MiningStatus,
  type PortfolioResponse,
} from "../wen-mining";
import {
  getTradeState,
  listTradeBots,
  setGlobalKillSwitch,
  type TradeBot,
  type TradeSnapshot,
} from "../trade-engine";
import { formatCurrencyUSD } from "../quantlab-desk";
import { listUniversalTasks, type UniversalTask } from "../tasks";
import {
  automationStateLabel,
  getAutomationState,
  listNotifications,
  setAutomationState,
  type AutomationControlState,
} from "../automation";
import {
  fetchIntelEvents,
  fetchPredictions,
  formatProbPct,
  type IntelEvent,
  type PredictionList,
} from "../news";

const ROLE_LABELS: Record<string, string> = {
  mining: "Mining",
  trading: "Trading",
  vault: "Vault",
  agent: "Agent",
  watch: "Watch",
};

const DOMAIN_LABELS: Record<string, string> = {
  mining: "Mining",
  trading: "Trading",
  news: "News",
  notifications: "Alerts",
  portfolio: "Portfolio",
  research: "Research",
  monitoring: "Monitoring",
  custom: "Custom",
};

function shortAddress(pubkey: string): string {
  if (!pubkey || pubkey.length <= 12) return pubkey;
  return `${pubkey.slice(0, 6)}…${pubkey.slice(-4)}`;
}

function formatSol(value: number): string {
  if (!Number.isFinite(value) || value === 0) return "0 SOL";
  const rounded =
    value >= 100
      ? value.toFixed(2)
      : value >= 1
        ? value.toFixed(3)
        : value.toFixed(4);
  return `${Number.parseFloat(rounded)} SOL`;
}

function formatUsdPrice(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return "—";
  return `$${value.toLocaleString(undefined, { maximumFractionDigits: 0 })}`;
}

function formatCountdown(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return `${m}:${String(rem).padStart(2, "0")}`;
}

function formatCronExpr(expr: string): string {
  const parts = expr.trim().split(/\s+/);
  if (parts.length !== 5) return expr;
  const [min, hour, dom, mon, dow] = parts;
  if (
    min.startsWith("*/") &&
    hour === "*" &&
    dom === "*" &&
    mon === "*" &&
    dow === "*"
  ) {
    return `Every ${min.slice(2)}m`;
  }
  const mm = Number.parseInt(min, 10);
  const hh = Number.parseInt(hour, 10);
  if (
    Number.isFinite(mm) &&
    Number.isFinite(hh) &&
    dom === "*" &&
    mon === "*"
  ) {
    const time = `${String(hh).padStart(2, "0")}:${String(mm).padStart(2, "0")}`;
    if (dow === "*") return `Daily ${time}`;
    if (dow === "1-5") return `Weekdays ${time}`;
  }
  return expr;
}

function formatTaskCadence(task: UniversalTask): string {
  if (task.scheduleKind === "continuous") return "Continuous";
  if (task.scheduleKind === "event") return "On signal";
  if (task.scheduleKind === "once") return "Once";
  if (task.scheduleKind === "interval" && task.scheduleSpec.intervalSec) {
    const sec = task.scheduleSpec.intervalSec;
    if (sec >= 3600 && sec % 3600 === 0) return `Every ${sec / 3600}h`;
    if (sec >= 60 && sec % 60 === 0) return `Every ${sec / 60}m`;
    return `Every ${sec}s`;
  }
  if (task.scheduleKind === "cron" && task.scheduleSpec.cronExpr) {
    return formatCronExpr(task.scheduleSpec.cronExpr);
  }
  return "Scheduled";
}

function formatAge(tsSeconds: number): string {
  if (!tsSeconds) return "";
  const diff = Math.max(0, Math.floor(Date.now() / 1000 - tsSeconds));
  if (diff < 60) return `${diff}s`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h`;
  return `${Math.floor(diff / 86400)}d`;
}

export function Overview() {
  const { t } = useUI();
  const { core, streamClient, navigate, openSettingsModal, setNoticesOpen } =
    useWorkspace();
  const isReady = core.mode === "ready";

  const [loadError, setLoadError] = useState("");
  const [refreshTick, setRefreshTick] = useState(0);
  const lastBalanceFetchRef = useRef(0);

  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [balances, setBalances] = useState<Record<string, WalletBalanceResult>>(
    {},
  );
  const [mining, setMining] = useState<MiningStatus | null>(null);
  const [miningPortfolio, setMiningPortfolio] =
    useState<PortfolioResponse | null>(null);
  const [tradeSnap, setTradeSnap] = useState<TradeSnapshot | null>(null);
  const [tradeBots, setTradeBots] = useState<TradeBot[]>([]);
  const [tasks, setTasks] = useState<UniversalTask[]>([]);
  const [autoState, setAutoState] = useState<AutomationControlState | null>(
    null,
  );
  const [unreadAlerts, setUnreadAlerts] = useState(0);
  const [headlines, setHeadlines] = useState<IntelEvent[]>([]);
  const [predictions, setPredictions] = useState<PredictionList | null>(null);
  const [controlBusy, setControlBusy] = useState(false);

  const reload = useCallback(() => {
    setRefreshTick((v) => v + 1);
  }, []);

  useEffect(() => {
    if (!isReady) return;
    let timer: number | undefined;
    const schedule = () => {
      if (typeof document !== "undefined" && document.hidden) return;
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        reload();
      }, 300);
    };
    const onManualRefresh = () => {
      lastBalanceFetchRef.current = 0;
      reload();
    };
    window.addEventListener("fased:workspace-refresh", onManualRefresh);
    const unsubs = streamClient
      ? [
          streamClient.subscribe("mining", schedule),
          streamClient.subscribe("tasks", schedule),
          streamClient.subscribe("automation", schedule),
          streamClient.subscribe("intel", schedule),
          streamClient.subscribe("notifications", schedule),
        ]
      : [];
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      window.removeEventListener("fased:workspace-refresh", onManualRefresh);
      for (const unsub of unsubs) unsub();
    };
  }, [isReady, streamClient, reload]);

  const reqCore = useMemo(
    () => ({
      mode: core.mode,
      instanceId: core.instanceId,
      request: core.request,
      stream: core.stream,
    }),
    [core.mode, core.instanceId, core.request, core.stream],
  );

  useEffect(() => {
    if (!isReady) {
      setWallets([]);
      setBalances({});
      setMining(null);
      setMiningPortfolio(null);
      setTradeSnap(null);
      setTradeBots([]);
      setTasks([]);
      setAutoState(null);
      setUnreadAlerts(0);
      setHeadlines([]);
      setPredictions(null);
      setLoadError("");
      return;
    }

    let cancelled = false;
    setLoadError("");

    async function loadDashboard() {
      // Wave 1 (max 4 concurrent — leaves HTTP/1.1 sockets free for user actions)
      const [walletsRes, tasksRes, autoRes, ntfRes] = await Promise.allSettled([
        listWallets(reqCore),
        listUniversalTasks(reqCore, { limit: 12 }),
        getAutomationState(reqCore),
        listNotifications(reqCore, { limit: 5 }),
      ]);
      if (cancelled) return;

      let walletList: SolanaWallet[] = [];
      let hadCriticalFailure = false;

      if (walletsRes.status === "fulfilled") {
        walletList = walletsRes.value.wallets ?? [];
        setWallets(walletList);
      } else {
        hadCriticalFailure = true;
      }

      if (tasksRes.status === "fulfilled") {
        setTasks(tasksRes.value ?? []);
      } else {
        hadCriticalFailure = true;
      }

      if (autoRes.status === "fulfilled") setAutoState(autoRes.value);
      if (ntfRes.status === "fulfilled")
        setUnreadAlerts(ntfRes.value.unreadCount ?? 0);

      if (hadCriticalFailure && walletList.length === 0) {
        setLoadError("Dashboard data unavailable");
      }

      // Wave 2 (Trading & News — max 4 concurrent)
      const [tradeRes, intelRes, predRes] = await Promise.allSettled([
        getTradeState(reqCore),
        fetchIntelEvents(reqCore, { limit: 5 }),
        fetchPredictions(reqCore, { limit: 3 }),
      ]);
      if (cancelled) return;

      if (tradeRes.status === "fulfilled") setTradeSnap(tradeRes.value);
      if (intelRes.status === "fulfilled")
        setHeadlines(intelRes.value.events ?? []);
      if (predRes.status === "fulfilled") setPredictions(predRes.value);

      // Wave 3 (Mining & Bots telemetry — max 2 concurrent)
      const [miningRes, botsRes] = await Promise.allSettled([
        fetchMiningStatus(reqCore),
        listTradeBots(reqCore),
      ]);
      if (cancelled) return;

      if (miningRes.status === "fulfilled") setMining(miningRes.value);
      if (botsRes.status === "fulfilled") setTradeBots(botsRes.value ?? []);

      if (
        walletList.length > 0 &&
        !cancelled &&
        (refreshTick === 0 || Date.now() - lastBalanceFetchRef.current > 30_000)
      ) {
        lastBalanceFetchRef.current = Date.now();
        const primaryCluster = walletList[0]?.rpc.cluster ?? "";
        const balanceTargets = primaryCluster
          ? walletList.filter((w) => w.rpc.cluster === primaryCluster)
          : walletList;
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
          setBalances(nextBalances);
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
            if (!cancelled) setMiningPortfolio(port);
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
  }, [isReady, core.instanceId, reqCore, refreshTick]);

  const totalSol = useMemo(() => {
    const primaryCluster = wallets[0]?.rpc.cluster ?? "";
    const matching = primaryCluster
      ? wallets.filter((w) => w.rpc.cluster === primaryCluster)
      : wallets;
    return matching.reduce((acc, w) => {
      const b = balances[w.id];
      const val = b ? Number.parseFloat(b.sol) : 0;
      return acc + (Number.isFinite(val) ? val : 0);
    }, 0);
  }, [balances, wallets]);

  const activeTasksCount = useMemo(
    () => tasks.filter((item) => item.status === "active").length,
    [tasks],
  );

  const runningBotsCount = useMemo(
    () => tradeBots.filter((b) => b.status === "running").length,
    [tradeBots],
  );

  const activePlans = useMemo(
    () =>
      (tradeSnap?.plans ?? []).filter(
        (p) =>
          p.status !== "cancelled" &&
          p.status !== "canceled" &&
          p.status !== "rejected" &&
          p.status !== "completed" &&
          p.status !== "filled",
      ),
    [tradeSnap],
  );

  const totalUnrealizedPnl = useMemo(
    () =>
      (tradeSnap?.plans ?? []).reduce(
        (acc, p) => acc + (p.unrealizedPnlUsd || 0),
        0,
      ),
    [tradeSnap],
  );

  const emergencyTripped = Boolean(
    autoState?.killSwitchActive || tradeSnap?.killSwitchActive,
  );

  async function toggleAutomationState() {
    if (!isReady || controlBusy) return;
    setControlBusy(true);
    setLoadError("");
    try {
      if (emergencyTripped) {
        if (autoState?.killSwitchActive) {
          setAutoState(await setAutomationState(core, "unkill"));
        }
        if (tradeSnap?.killSwitchActive) {
          await setGlobalKillSwitch(core, false, "Cleared from Dashboard");
          setTradeSnap(await getTradeState(core));
        }
      } else {
        const action = autoState?.paused ? "resume" : "pause";
        const next = await setAutomationState(core, action);
        setAutoState(next);
      }
    } catch (err) {
      setLoadError(
        err instanceof Error ? err.message : "Failed to update control state",
      );
    } finally {
      setControlBusy(false);
    }
  }

  const topArbitrage = predictions?.arbitrage?.[0] ?? null;
  const round = mining?.round;
  const automationLabel = automationStateLabel(autoState);

  if (!isReady) {
    return (
      <div className="wt-pane-shell dash-screen">
        <div className="dash-body">
          <section className="dash-disconnected">
            <h1>{t("Dashboard")}</h1>
            <button
              type="button"
              className="wt-btn-rose-sm"
              onClick={() => openSettingsModal("instance")}
            >
              {t("Connection")}
            </button>
          </section>
        </div>
      </div>
    );
  }

  return (
    <div className="wt-pane-shell dash-screen">
      <h1 className="sr-only">{t("Dashboard")}</h1>

      <header className="wt-subbar dash-topbar">
        <div className="wt-subbar-left dash-subbar-left">
          {emergencyTripped && (
            <button
              type="button"
              className="dash-alert-pill"
              disabled={controlBusy}
              onClick={() => void toggleAutomationState()}
            >
              <Shield size={12} aria-hidden="true" />
              <span>{t("Emergency Stop")}</span>
              <strong>{t("Resume")}</strong>
            </button>
          )}

          <section className="dash-kpis" aria-label={t("Status")}>
            <button
              type="button"
              className="dash-kpi"
              data-kpi="portfolio"
              onClick={() => navigate("wallets/overview")}
            >
              <span className="dash-kpi-label">{t("Portfolio")}</span>
              <strong className="dash-kpi-value mono">
                {formatSol(totalSol)}
              </strong>
              <small className="dash-kpi-sub mono">{wallets.length}</small>
            </button>

            <button
              type="button"
              className="dash-kpi"
              data-kpi="mining"
              onClick={() => navigate("mine")}
            >
              <span className="dash-kpi-label">{t("WEN Mining")}</span>
              <strong className="dash-kpi-value mono">
                {round
                  ? round.markPriceUsd > 0
                    ? formatUsdPrice(round.markPriceUsd)
                    : `#${round.roundSlot}`
                  : "—"}
              </strong>
              {round && (
                <small className="dash-kpi-sub mono">
                  {round.markPriceUsd > 0
                    ? `#${round.roundSlot} · ${formatCountdown(round.remainingSec)}`
                    : `${formatCountdown(round.remainingSec)} · ${formatSol(round.totalPoolSol)}`}
                </small>
              )}
            </button>

            <button
              type="button"
              className="dash-kpi"
              data-kpi="trading"
              onClick={() => navigate("trade")}
            >
              <span className="dash-kpi-label">{t("Trading")}</span>
              <strong className="dash-kpi-value mono">
                {tradeSnap?.activeCount ?? 0}
              </strong>
              {(runningBotsCount > 0 || totalUnrealizedPnl !== 0) && (
                <small className="dash-kpi-sub mono">
                  {runningBotsCount > 0
                    ? `${runningBotsCount} ${t("Bots")}`
                    : formatCurrencyUSD(totalUnrealizedPnl)}
                </small>
              )}
            </button>

            <button
              type="button"
              className="dash-kpi"
              data-kpi="automation"
              onClick={() => navigate("tasks")}
            >
              <span className="dash-kpi-label">{t("Tasks")}</span>
              <strong className="dash-kpi-value mono">
                {`${activeTasksCount}/${tasks.length}`}
              </strong>
              {unreadAlerts > 0 && (
                <small className="dash-kpi-sub mono">
                  {t("{count} unread", { count: unreadAlerts })}
                </small>
              )}
            </button>
          </section>
        </div>

        <div className="wt-subbar-actions dash-head-actions">
          <button
            type="button"
            className="wt-icon-btn"
            aria-label={t("Refresh")}
            title={t("Refresh")}
            onClick={() => {
              lastBalanceFetchRef.current = 0;
              reload();
            }}
          >
            <RefreshCw size={13} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="wt-btn-soft dash-action-btn"
            onClick={() => navigate("tasks")}
          >
            <Plus size={13} aria-hidden="true" />
            <span>{t("New task")}</span>
          </button>
          <button
            type="button"
            className="wt-btn-soft dash-action-btn"
            onClick={() => navigate("wallets/overview")}
          >
            <Wallet size={13} aria-hidden="true" />
            <span>{t("Add wallet")}</span>
          </button>
        </div>
      </header>

      <div className="dash-body">
        {loadError && (
          <div className="dash-error" role="alert">
            <span>{t(loadError)}</span>
            <button type="button" className="text-button" onClick={reload}>
              {t("Reload")}
            </button>
          </div>
        )}

        <div className="dash-grid">
          <div className="dash-col">
            <section
              className="dash-card"
              data-section="wallets"
              aria-labelledby="dash-wallets-title"
            >
              <div className="dash-card-head">
                <div className="dash-card-title">
                  <Wallet size={15} aria-hidden="true" />
                  <h2 id="dash-wallets-title">{t("Wallets")}</h2>
                </div>
                <button
                  type="button"
                  className="text-button"
                  onClick={() => navigate("wallets/overview")}
                >
                  <span>{t("Manage")}</span>
                  <ArrowRight size={13} aria-hidden="true" />
                </button>
              </div>
              <div className="dash-card-body">
                {wallets.length > 0 ? (
                  wallets.slice(0, 5).map((wallet) => {
                    const bal = balances[wallet.id];
                    const solText = bal
                      ? formatSol(Number.parseFloat(bal.sol))
                      : wallet.rpc?.configured
                        ? "—"
                        : t("Set up RPC");
                    return (
                      <button
                        key={wallet.id}
                        type="button"
                        className="dash-row"
                        onClick={() => navigate("wallets/overview")}
                      >
                        <span className="dash-row-main">
                          <span className="dash-row-title-line">
                            <strong>{wallet.name}</strong>
                            <span className="f-pill">
                              {t(ROLE_LABELS[wallet.role] ?? wallet.role)}
                            </span>
                            {wallet.policy?.frozen && (
                              <span className="f-pill is-danger">
                                {t("Frozen")}
                              </span>
                            )}
                          </span>
                          <small className="mono">
                            {shortAddress(wallet.publicKey)}
                          </small>
                        </span>
                        <span className="dash-row-right mono">{solText}</span>
                      </button>
                    );
                  })
                ) : (
                  <div className="dash-empty">
                    <span>{t("No wallets")}</span>
                    <button
                      type="button"
                      className="text-button"
                      onClick={() => navigate("wallets/overview")}
                    >
                      <span>{t("Add wallet")}</span>
                      <ArrowRight size={13} aria-hidden="true" />
                    </button>
                  </div>
                )}
              </div>
            </section>

            <section
              className="dash-card"
              data-section="mining"
              aria-labelledby="dash-mining-title"
            >
              <div className="dash-card-head">
                <div className="dash-card-title">
                  <Pickaxe size={15} aria-hidden="true" />
                  <h2 id="dash-mining-title">{t("WEN Mining")}</h2>
                </div>
                <button
                  type="button"
                  className="text-button"
                  onClick={() => navigate("mine")}
                >
                  <span>{t("Open Mine")}</span>
                  <ArrowRight size={13} aria-hidden="true" />
                </button>
              </div>
              <div className="dash-card-body">
                {round ? (
                  <div className="dash-mining-grid">
                    <div className="dash-mini-stat">
                      <span>{t("Round")}</span>
                      <strong className="mono">{`#${round.roundSlot}`}</strong>
                      <small className="mono">
                        {formatCountdown(round.remainingSec)}
                      </small>
                    </div>
                    <div className="dash-mini-stat">
                      <span>{t("Pool")}</span>
                      <strong className="mono">
                        {formatSol(round.totalPoolSol)}
                      </strong>
                      <small className="mono">
                        {`${round.minerCount} ${t("Miners")}`}
                      </small>
                    </div>
                    <div className="dash-mini-stat">
                      <span>{t("Claimable")}</span>
                      <strong className="mono">
                        {miningPortfolio
                          ? formatSol(miningPortfolio.claimableSol)
                          : "0 SOL"}
                      </strong>
                      <small className="mono">
                        {miningPortfolio && miningPortfolio.claimableSat > 0
                          ? `${miningPortfolio.claimableSat.toFixed(2)} SAT`
                          : round.markPriceUsd > 0
                            ? formatUsdPrice(round.markPriceUsd)
                            : "0 SAT"}
                      </small>
                    </div>
                  </div>
                ) : (
                  <div className="dash-empty">
                    <span>{t("WEN Mining")}</span>
                  </div>
                )}
              </div>
            </section>

            <section
              className="dash-card"
              data-section="trading"
              data-testid="overview-trade-widget"
              aria-labelledby="dash-trading-title"
            >
              <div className="dash-card-head">
                <div className="dash-card-title">
                  <TrendingUp size={15} aria-hidden="true" />
                  <h2 id="dash-trading-title">{t("Trading")}</h2>
                </div>
                <button
                  type="button"
                  className="text-button"
                  onClick={() => navigate("trade")}
                >
                  <span>{t("Open Trade")}</span>
                  <ArrowRight size={13} aria-hidden="true" />
                </button>
              </div>
              <div className="dash-card-body">
                {tradeSnap?.paperAccount && (
                  <button
                    type="button"
                    className="dash-row"
                    onClick={() => navigate("trade")}
                  >
                    <span className="dash-row-main">
                      <span className="dash-row-title-line">
                        <strong>
                          {t(
                            tradeSnap.killSwitchActive
                              ? "Emergency stop"
                              : "Active",
                          )}
                        </strong>
                        <span className="f-pill">{t("Paper")}</span>
                      </span>
                      <small>{`${tradeSnap.paperAccount.openPositionsCount} ${t("Positions")}`}</small>
                    </span>
                    <span className="dash-row-right mono">
                      {formatCurrencyUSD(tradeSnap.paperAccount.equityUsd)}
                    </span>
                  </button>
                )}
                {activePlans.slice(0, 4).map((plan) => (
                  <button
                    key={plan.id}
                    type="button"
                    className="dash-row"
                    onClick={() => navigate("trade")}
                  >
                    <span className="dash-row-main">
                      <span className="dash-row-title-line">
                        <strong>{plan.symbol}</strong>
                        <span
                          className={`f-pill ${plan.side === "buy" ? "is-ok" : "is-danger"}`}
                        >
                          {plan.side.toUpperCase()}
                        </span>
                        <span className="f-pill">{plan.strategy}</span>
                      </span>
                      <small>{`${plan.venue} · ${plan.quantity}`}</small>
                    </span>
                    <span
                      className={`dash-row-right mono ${plan.unrealizedPnlUsd > 0 ? "is-pos" : plan.unrealizedPnlUsd < 0 ? "is-neg" : ""}`}
                    >
                      {formatCurrencyUSD(plan.unrealizedPnlUsd)}
                    </span>
                  </button>
                ))}
                {!tradeSnap?.paperAccount && activePlans.length === 0 && (
                  <div className="dash-empty">
                    <span>{t("No active orders")}</span>
                  </div>
                )}
              </div>
            </section>
          </div>

          <div className="dash-col">
            <section
              className="dash-card"
              data-section="tasks"
              data-testid="overview-alerts-widget"
              aria-labelledby="dash-tasks-title"
            >
              <div className="dash-card-head">
                <div className="dash-card-title">
                  <Clock3 size={15} aria-hidden="true" />
                  <h2 id="dash-tasks-title">{t("Tasks")}</h2>
                </div>
                <button
                  type="button"
                  className="text-button"
                  onClick={() => navigate("tasks")}
                >
                  <span>{t("Tasks")}</span>
                  <ArrowRight size={13} aria-hidden="true" />
                </button>
              </div>
              <div className="dash-card-body">
                {isReady && (
                  <div className="dash-auto-strip">
                    <span className="dash-auto-meta">
                      <Bell size={13} aria-hidden="true" />
                      <strong>{t(automationLabel)}</strong>
                      <button
                        type="button"
                        className="text-button"
                        onClick={() => setNoticesOpen(true)}
                      >
                        <small>
                          {t("{count} unread", { count: unreadAlerts })}
                        </small>
                      </button>
                    </span>
                    <button
                      type="button"
                      className="secondary"
                      disabled={controlBusy}
                      onClick={() => void toggleAutomationState()}
                    >
                      {t(
                        autoState?.killSwitchActive
                          ? "Clear kill switch"
                          : autoState?.paused
                            ? "Resume"
                            : "Pause",
                      )}
                    </button>
                  </div>
                )}
                {tasks.length > 0 ? (
                  tasks.slice(0, 5).map((task) => (
                    <button
                      key={task.id}
                      type="button"
                      className="dash-row"
                      onClick={() => navigate("tasks")}
                    >
                      <span
                        className={`dash-dot ${task.status === "active" ? "is-ok" : task.status === "error" || task.status === "killed" ? "is-danger" : ""}`}
                        aria-hidden="true"
                      />
                      <span className="dash-row-main">
                        <span className="dash-row-title-line">
                          <strong>{task.name}</strong>
                          <span className="f-pill">
                            {t(
                              DOMAIN_LABELS[task.goalDomain] ?? task.goalDomain,
                            )}
                          </span>
                        </span>
                        <small>{`${formatTaskCadence(task)} · ${task.runCount} ${t("Runs")}`}</small>
                      </span>
                      <ArrowRight size={13} aria-hidden="true" />
                    </button>
                  ))
                ) : (
                  <div className="dash-empty">
                    <span>{t("No tasks")}</span>
                  </div>
                )}
              </div>
            </section>

            <section
              className="dash-card"
              data-section="news"
              aria-labelledby="dash-news-title"
            >
              <div className="dash-card-head">
                <div className="dash-card-title">
                  <Globe2 size={15} aria-hidden="true" />
                  <h2 id="dash-news-title">{t("News")}</h2>
                </div>
                <button
                  type="button"
                  className="text-button"
                  onClick={() => navigate("news")}
                >
                  <span>{t("News")}</span>
                  <ArrowRight size={13} aria-hidden="true" />
                </button>
              </div>
              <div className="dash-card-body">
                {topArbitrage && (
                  <button
                    type="button"
                    className="dash-row"
                    onClick={() => navigate("news")}
                  >
                    <span className="dash-row-main">
                      <span className="dash-row-title-line">
                        <strong>{`${t("Arbitrage")}: ${topArbitrage.topic}`}</strong>
                      </span>
                      <small className="mono">{`Polymarket ${formatProbPct(topArbitrage.polymarketProb)} · Kalshi ${formatProbPct(topArbitrage.kalshiProb)}`}</small>
                    </span>
                    <span className="dash-row-right mono">{`${topArbitrage.spreadPct.toFixed(1)}%`}</span>
                  </button>
                )}
                {headlines.length > 0 ? (
                  headlines.slice(0, 5).map((ev) => (
                    <button
                      key={ev.id}
                      type="button"
                      className="dash-row is-headline"
                      onClick={() => navigate("news")}
                    >
                      <span
                        className={`dash-dot ${ev.urgency >= 0.75 ? "is-danger" : ev.urgency >= 0.5 ? "is-warn" : ""}`}
                        aria-hidden="true"
                      />
                      <span className="dash-row-main">
                        <strong>{ev.title}</strong>
                        <small>
                          {`${ev.sourceName} · ${ev.region.toUpperCase()}${ev.publishedAt ? ` · ${formatAge(ev.publishedAt)}` : ""}`}
                        </small>
                      </span>
                    </button>
                  ))
                ) : (
                  <div className="dash-empty">
                    <span>{t("No headlines")}</span>
                    <button
                      type="button"
                      className="text-button"
                      onClick={() => openSettingsModal("data", "macro")}
                    >
                      <span>{t("Data & APIs")}</span>
                      <ArrowRight size={13} aria-hidden="true" />
                    </button>
                  </div>
                )}
              </div>
            </section>
          </div>
        </div>
      </div>

      <WorkspaceTelemetry
        left={
          <>
            <StatusDotRail
              items={[
                {
                  id: "automation",
                  label: t("Automation"),
                  tone: emergencyTripped
                    ? "danger"
                    : autoState?.paused
                      ? "warn"
                      : "ok",
                  tooltip: `${t("Automation")} · ${t(automationLabel)}`,
                  alertText:
                    emergencyTripped || autoState?.paused
                      ? t(automationLabel)
                      : undefined,
                  onClick: () => navigate("tasks"),
                },
              ]}
            />
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => navigate("wallets/overview")}
            >
              {t("Wallets")} <b>{wallets.length}</b>
            </button>
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => navigate("tasks")}
            >
              {t("Tasks")} <b>{`${activeTasksCount}/${tasks.length}`}</b>
            </button>
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => navigate("news")}
            >
              {t("News")} <b>{headlines.length}</b>
            </button>
          </>
        }
        right={
          <>
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => navigate("wallets/overview")}
            >
              {t("Portfolio")} <b>{formatSol(totalSol)}</b>
            </button>
            {round && (
              <button
                type="button"
                className="wt-tbar-btn f-mono"
                onClick={() => navigate("mine")}
              >
                <b>#{round.roundSlot}</b>
              </button>
            )}
          </>
        }
      />
    </div>
  );
}
