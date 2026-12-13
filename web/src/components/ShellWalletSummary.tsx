import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ArrowUpRight, ChevronDown, RefreshCw, Wallet } from "../icons";
import { useWorkspace } from "../workspace";
import { useUI } from "../ui-preferences";
import {
  formatCurrencyUSD,
  formatPrice,
  PORTFOLIO_SUMMARY_CHANGED_EVENT,
  stageTradeChartHandoff,
} from "../quantlab-desk";
import { venueDisplayName } from "../market-data";
import {
  getTradeState,
  type TradeOrderPlan,
  type TradePaperAccount,
  type TradePaperPosition,
} from "../trade-engine";
import {
  fetchVenueAccountBalance,
  fetchVenueAccountOpenOrders,
  fetchVenueAccountPositions,
  fetchVenueAccountSubAccounts,
  fetchWalletBalancesSummary,
  listVenueAccounts,
  listWallets,
  type HyperliquidSubAccountSummary,
  type SolanaWallet,
  type VenueAccountPublic,
  type VenueOpenOrder,
  type VenuePosition,
  type WalletBalanceResult,
} from "../wallets";
import { listEVMWallets, type EVMWallet } from "../evm-wallets";

type HydratedVenueDetail = {
  positions: VenuePosition[];
  orders: VenueOpenOrder[];
  subaccounts: HyperliquidSubAccountSummary[];
};

const SELECTED_ACCOUNT_STORAGE_KEY = "fased.trade.selectedAccount.v1";

function readSelectedAccountId(): string {
  try {
    const saved =
      typeof window !== "undefined"
        ? window.localStorage.getItem(SELECTED_ACCOUNT_STORAGE_KEY)
        : null;
    return saved && saved.trim() ? saved.trim() : "paper";
  } catch {
    return "paper";
  }
}

function compactUsd(val: number): string {
  if (!Number.isFinite(val)) return "$0";
  const abs = Math.abs(val);
  const sign = val < 0 ? "-" : "";
  if (abs >= 1_000_000) return `${sign}$${(abs / 1_000_000).toFixed(2)}M`;
  if (abs >= 10_000) return `${sign}$${(abs / 1_000).toFixed(1)}K`;
  return formatCurrencyUSD(val);
}

function venueBadgeLabel(
  acct: VenueAccountPublic,
  t: (k: string) => string,
): string {
  const base = acct.venue.toLowerCase() === "lighter" ? "Lighter" : "HL";
  return acct.network?.toLowerCase() === "testnet"
    ? `${base} ${t("Testnet")}`
    : base;
}

function shortAddr(addr: string): string {
  const a = addr.trim();
  if (a.length <= 12) return a;
  return `${a.slice(0, 6)}…${a.slice(-4)}`;
}

export const ShellWalletSummary = memo(function ShellWalletSummary() {
  const { core, route, navigate, setNoticesOpen } = useWorkspace();
  const { t } = useUI();
  const coreReady = core.mode === "ready";

  const [hoverOpen, setHoverOpen] = useState(false);
  const [pinned, setPinned] = useState(false);
  const open = hoverOpen || pinned;

  const [loading, setLoading] = useState(false);
  const [selectedAccountId, setSelectedAccountId] = useState<string>(() =>
    readSelectedAccountId(),
  );
  const [selectedVaultAddress, setSelectedVaultAddress] = useState<string>("");
  const [paperAccount, setPaperAccount] = useState<TradePaperAccount | null>(
    null,
  );
  const [paperPositions, setPaperPositions] = useState<TradePaperPosition[]>(
    [],
  );
  const [paperActivePlans, setPaperActivePlans] = useState<TradeOrderPlan[]>(
    [],
  );
  const [venueAccounts, setVenueAccounts] = useState<VenueAccountPublic[]>([]);
  const [solanaWallets, setSolanaWallets] = useState<SolanaWallet[]>([]);
  const [evmWallets, setEvmWallets] = useState<EVMWallet[]>([]);
  const [solBalances, setSolBalances] = useState<
    Record<string, WalletBalanceResult>
  >({});
  const [hydratedByVenue, setHydratedByVenue] = useState<
    Record<string, HydratedVenueDetail>
  >({});

  const coreRef = useRef(core);
  coreRef.current = core;
  const wasReadyRef = useRef(false);
  const anchorRef = useRef<HTMLDivElement | null>(null);
  const toggleBtnRef = useRef<HTMLButtonElement | null>(null);
  const openTimerRef = useRef<number | null>(null);
  const closeTimerRef = useRef<number | null>(null);
  const lastSummaryMsRef = useRef(0);
  const lastHydrateMsRef = useRef(0);
  const hydrateInFlightRef = useRef(false);
  const venueAccountsRef = useRef<VenueAccountPublic[]>([]);
  venueAccountsRef.current = venueAccounts;
  const solanaCountRef = useRef(0);
  solanaCountRef.current = solanaWallets.length;

  const clearHoverTimers = useCallback(() => {
    if (openTimerRef.current !== null) {
      window.clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  const closePopover = useCallback(() => {
    clearHoverTimers();
    setHoverOpen(false);
    setPinned(false);
  }, [clearHoverTimers]);

  useEffect(() => clearHoverTimers, [clearHoverTimers]);

  useEffect(() => {
    closePopover();
  }, [route, closePopover]);

  const refreshSummary = useCallback(async () => {
    if (!coreReady) return;
    const reqCore = coreRef.current;
    lastSummaryMsRef.current = Date.now();
    setSelectedAccountId(readSelectedAccountId());
    const [tradeRes, venueRes, solRes, solBalRes, evmRes] = await Promise.all([
      getTradeState(reqCore).catch(() => null),
      listVenueAccounts(reqCore).catch(() => null),
      listWallets(reqCore).catch(() => null),
      fetchWalletBalancesSummary(reqCore, false).catch(() => null),
      listEVMWallets(reqCore).catch(() => null),
    ]);
    if (tradeRes) {
      setPaperAccount(tradeRes.paperAccount ?? null);
      setPaperPositions(tradeRes.paperPositions ?? []);
      setPaperActivePlans(
        (tradeRes.plans ?? []).filter(
          (p) =>
            p.simulated &&
            (p.status === "active" ||
              p.status === "pending" ||
              p.status === "queued"),
        ),
      );
    }
    if (venueRes) {
      setVenueAccounts(
        Array.isArray(venueRes.accounts) ? venueRes.accounts : [],
      );
    }
    if (solRes) {
      setSolanaWallets(Array.isArray(solRes.wallets) ? solRes.wallets : []);
    }
    if (solBalRes) {
      setSolBalances(solBalRes);
    }
    if (evmRes) {
      setEvmWallets(Array.isArray(evmRes.wallets) ? evmRes.wallets : []);
    }
  }, [core.request, coreReady]);

  const hydrateDetails = useCallback(
    async (force = false) => {
      if (!coreReady) return;
      if (!force && hydrateInFlightRef.current) return;
      const now = Date.now();
      if (!force && now - lastHydrateMsRef.current < 10_000) return;
      hydrateInFlightRef.current = true;
      setLoading(true);
      try {
        const reqCore = coreRef.current;
        if (force) {
          await refreshSummary();
        }
        const accounts = venueAccountsRef.current;
        const venuePromises = accounts.map(async (acct) => {
          const [balRes, posRes, ordRes, subRes] = await Promise.all([
            force
              ? fetchVenueAccountBalance(reqCore, acct.id).catch(() => null)
              : Promise.resolve(null),
            fetchVenueAccountPositions(reqCore, acct.id).catch(() => ({
              positions: [] as VenuePosition[],
              count: 0,
            })),
            fetchVenueAccountOpenOrders(reqCore, acct.id).catch(() => ({
              orders: [] as VenueOpenOrder[],
              count: 0,
            })),
            acct.accountType === "hyperliquid_api" ||
            acct.accountType === "lighter_api"
              ? fetchVenueAccountSubAccounts(reqCore, acct.id).catch(() => ({
                  subaccounts: [] as HyperliquidSubAccountSummary[],
                  count: 0,
                }))
              : Promise.resolve({
                  subaccounts: [] as HyperliquidSubAccountSummary[],
                  count: 0,
                }),
          ]);
          return {
            id: acct.id,
            updatedAccount: balRes?.account ?? null,
            positions: posRes.positions ?? [],
            orders: ordRes.orders ?? [],
            subaccounts: subRes.subaccounts ?? [],
          };
        });
        const solPromise =
          force && solanaCountRef.current > 0
            ? fetchWalletBalancesSummary(reqCore, true).catch(() => null)
            : Promise.resolve(null);

        const [venueResults, solSummary] = await Promise.all([
          Promise.all(venuePromises),
          solPromise,
        ]);

        const nextHydrated: Record<string, HydratedVenueDetail> = {};
        const updatedMap = new Map<string, VenueAccountPublic>();
        for (const r of venueResults) {
          nextHydrated[r.id] = {
            positions: r.positions,
            orders: r.orders,
            subaccounts: r.subaccounts,
          };
          if (r.updatedAccount) {
            updatedMap.set(r.id, r.updatedAccount);
          }
        }
        setHydratedByVenue(nextHydrated);
        if (updatedMap.size > 0) {
          setVenueAccounts((prev) =>
            prev.map((a) => updatedMap.get(a.id) ?? a),
          );
        }
        if (solSummary) {
          setSolBalances(solSummary);
        }
        lastHydrateMsRef.current = Date.now();
      } finally {
        hydrateInFlightRef.current = false;
        setLoading(false);
      }
    },
    [core.request, coreReady, refreshSummary],
  );

  // Initial load + gentle 30s background sync when visible + immediate refresh on portfolio mutations.
  useEffect(() => {
    if (!coreReady) {
      if (wasReadyRef.current) {
        wasReadyRef.current = false;
        setPaperAccount(null);
        setPaperPositions([]);
        setPaperActivePlans([]);
        setVenueAccounts([]);
        setSolanaWallets([]);
        setEvmWallets([]);
        setSolBalances({});
        setHydratedByVenue({});
      }
      return;
    }
    wasReadyRef.current = true;
    void refreshSummary();
    let debounceTimer: number | null = null;
    const onChanged = () => {
      if (debounceTimer !== null) window.clearTimeout(debounceTimer);
      debounceTimer = window.setTimeout(() => {
        debounceTimer = null;
        lastHydrateMsRef.current = 0;
        void refreshSummary();
      }, 220);
    };
    window.addEventListener(PORTFOLIO_SUMMARY_CHANGED_EVENT, onChanged);
    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible") {
        void refreshSummary();
      }
    }, 30_000);
    return () => {
      if (debounceTimer !== null) window.clearTimeout(debounceTimer);
      window.removeEventListener(PORTFOLIO_SUMMARY_CHANGED_EVENT, onChanged);
      window.clearInterval(interval);
    };
  }, [coreReady, refreshSummary]);

  // Refresh summary on route switch if stale (> 15s).
  useEffect(() => {
    if (!coreReady) return;
    if (Date.now() - lastSummaryMsRef.current > 15_000) {
      void refreshSummary();
    }
  }, [route, coreReady, refreshSummary]);

  // Hydrate full live venue positions & open orders whenever popover opens.
  useEffect(() => {
    if (!open || !coreReady) return;
    setSelectedAccountId(readSelectedAccountId());
    void hydrateDetails(false);
  }, [open, coreReady, hydrateDetails]);

  // Outside click + Escape dismissal.
  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      if (!anchorRef.current?.contains(e.target as Node)) {
        closePopover();
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        closePopover();
        toggleBtnRef.current?.focus();
      }
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, closePopover]);

  const openPaperPositions = useMemo(
    () => paperPositions.filter((p) => p.status === "open" && p.quantity > 0),
    [paperPositions],
  );

  const summary = useMemo(() => {
    let connectedMainnetUsd = 0;
    let connectedTestnetUsd = 0;
    let totalPositions = openPaperPositions.length;
    let totalOrders = paperActivePlans.length;
    let totalUpnl = paperAccount?.unrealizedPnlUsd ?? 0;

    for (const acct of venueAccounts) {
      const eq = acct.accountValueUsd ?? 0;
      if (acct.network?.toLowerCase() === "testnet") {
        connectedTestnetUsd += eq;
      } else {
        connectedMainnetUsd += eq;
      }
      const det = hydratedByVenue[acct.id];
      const posCount = det ? det.positions.length : (acct.openPositions ?? 0);
      const ordCount = det ? det.orders.length : (acct.openOrders ?? 0);
      totalPositions += posCount;
      totalOrders += ordCount;
      if (det) {
        for (const p of det.positions) {
          totalUpnl += p.unrealizedPnl ?? 0;
        }
      }
    }

    for (const w of solanaWallets) {
      if (w.policy?.archived) continue;
      const b = solBalances[w.id];
      const usd = b?.totalUsd ?? b?.solValueUsd ?? 0;
      const cl = (w.rpc?.cluster || "").toLowerCase();
      if (cl === "devnet" || cl === "testnet") {
        connectedTestnetUsd += usd;
      } else {
        connectedMainnetUsd += usd;
      }
    }

    const paperEquityUsd = paperAccount?.equityUsd ?? 0;
    const connectedTotalUsd = connectedMainnetUsd + connectedTestnetUsd;
    return {
      connectedMainnetUsd,
      connectedTestnetUsd,
      connectedTotalUsd,
      paperEquityUsd,
      totalPositions,
      totalOrders,
      totalUpnl,
    };
  }, [
    venueAccounts,
    hydratedByVenue,
    solanaWallets,
    solBalances,
    paperAccount,
    openPaperPositions.length,
    paperActivePlans.length,
  ]);

  const allOpenPositions = useMemo(() => {
    const list: Array<{
      key: string;
      accountId: string;
      accountLabel: string;
      venue: string;
      symbol: string;
      side: "buy" | "sell";
      size: number;
      entry: number;
      uPnl: number;
    }> = [];

    for (const p of openPaperPositions) {
      list.push({
        key: `paper-${p.id}`,
        accountId: "paper",
        accountLabel: t("Paper"),
        venue: p.venue,
        symbol: p.symbol,
        side: p.side === "sell" ? "sell" : "buy",
        size: p.quantity,
        entry: p.entryPrice,
        uPnl: p.unrealizedPnlUsd,
      });
    }

    for (const acct of venueAccounts) {
      const det = hydratedByVenue[acct.id];
      if (!det?.positions?.length) continue;
      for (let i = 0; i < det.positions.length; i++) {
        const vp = det.positions[i];
        list.push({
          key: `ven-${acct.id}-${vp.symbol}-${i}`,
          accountId: `venue:${acct.id}`,
          accountLabel: acct.name,
          venue: acct.venue,
          symbol: vp.symbol,
          side: vp.side === "sell" || vp.side === "short" ? "sell" : "buy",
          size: vp.quantity,
          entry: vp.entryPrice,
          uPnl: vp.unrealizedPnl ?? 0,
        });
      }
    }

    return list;
  }, [openPaperPositions, venueAccounts, hydratedByVenue, t]);

  const allOpenOrders = useMemo(() => {
    const list: Array<{
      key: string;
      accountId: string;
      accountLabel: string;
      venue: string;
      symbol: string;
      side: "buy" | "sell";
      price: number;
      size: number;
    }> = [];

    for (const pl of paperActivePlans) {
      list.push({
        key: `paper-ord-${pl.id}`,
        accountId: "paper",
        accountLabel: t("Paper"),
        venue: pl.venue,
        symbol: pl.symbol,
        side: pl.side === "sell" ? "sell" : "buy",
        price: pl.entryPrice || pl.triggerPrice || 0,
        size: pl.quantity,
      });
    }

    for (const acct of venueAccounts) {
      const det = hydratedByVenue[acct.id];
      if (!det?.orders?.length) continue;
      for (const ord of det.orders) {
        list.push({
          key: `ven-ord-${acct.id}-${ord.orderId}`,
          accountId: `venue:${acct.id}`,
          accountLabel: acct.name,
          venue: acct.venue,
          symbol: ord.symbol,
          side: ord.side === "sell" ? "sell" : "buy",
          price:
            ord.triggerPrice && ord.triggerPrice > 0
              ? ord.triggerPrice
              : ord.price,
          size: ord.quantity,
        });
      }
    }

    return list;
  }, [paperActivePlans, venueAccounts, hydratedByVenue, t]);

  const activeSolanaWallets = useMemo(
    () =>
      solanaWallets.filter((w) => !w.policy?.archived && w.role !== "watch"),
    [solanaWallets],
  );

  const activeEvmWallets = useMemo(
    () => evmWallets.filter((w) => !w.policy?.archived),
    [evmWallets],
  );

  const handleSelectTradeAccount = (
    accountId: string,
    vaultAddress?: string,
  ) => {
    const cleanVault = (vaultAddress ?? "").trim();
    setSelectedAccountId(accountId);
    setSelectedVaultAddress(cleanVault);
    try {
      window.localStorage.setItem(SELECTED_ACCOUNT_STORAGE_KEY, accountId);
    } catch {}
    stageTradeChartHandoff({
      kind: "select_account",
      accountId,
      ...(cleanVault ? { vaultAddress: cleanVault } : {}),
    });
    closePopover();
    if (!route.startsWith("trade")) {
      navigate("trade");
    }
  };

  const handleJumpToPosition = (target: {
    accountId: string;
    venue: string;
    symbol: string;
  }) => {
    setSelectedAccountId(target.accountId);
    try {
      window.localStorage.setItem(
        SELECTED_ACCOUNT_STORAGE_KEY,
        target.accountId,
      );
    } catch {}
    stageTradeChartHandoff({
      kind: "open_position",
      accountId: target.accountId,
      venue: target.venue,
      symbol: target.symbol,
    });
    closePopover();
    if (!route.startsWith("trade")) {
      navigate("trade");
    }
  };

  const handleMouseEnter = () => {
    if (!coreReady) return;
    if (
      typeof window !== "undefined" &&
      window.matchMedia &&
      window.matchMedia("(pointer: coarse)").matches
    ) {
      return;
    }
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
    if (!open && openTimerRef.current === null) {
      openTimerRef.current = window.setTimeout(() => {
        openTimerRef.current = null;
        setNoticesOpen(false);
        setHoverOpen(true);
      }, 110);
    }
  };

  const handleMouseLeave = () => {
    if (openTimerRef.current !== null) {
      window.clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    if (pinned) return;
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
    }
    closeTimerRef.current = window.setTimeout(() => {
      closeTimerRef.current = null;
      setHoverOpen(false);
    }, 220);
  };

  if (!coreReady) {
    return null;
  }

  const primaryEquityText =
    summary.connectedTotalUsd > 0
      ? compactUsd(summary.connectedTotalUsd)
      : summary.paperEquityUsd > 0
        ? compactUsd(summary.paperEquityUsd)
        : "$0";

  return (
    <div
      className="shell-wallet-anchor"
      ref={anchorRef}
      onMouseEnter={handleMouseEnter}
      onMouseLeave={handleMouseLeave}
    >
      <button
        type="button"
        ref={toggleBtnRef}
        className="shell-wallets-pill"
        data-testid="trade-portfolio-pill"
        data-open={open}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-label={t("Portfolio")}
        title={t("Portfolio")}
        onClick={() => {
          setNoticesOpen(false);
          clearHoverTimers();
          if (pinned) {
            setPinned(false);
            setHoverOpen(false);
          } else {
            setPinned(true);
            setHoverOpen(true);
          }
        }}
      >
        <Wallet size={15} aria-hidden="true" />
        <strong className="shell-wallet-eq mono">{primaryEquityText}</strong>
        {summary.totalPositions > 0 && (
          <span
            className="shell-wallet-pos-badge mono"
            data-testid="shell-wallet-pos-badge"
          >
            {`${summary.totalPositions} ${t("Pos")}`}
          </span>
        )}
        {summary.totalOrders > 0 && (
          <span className="shell-wallet-ord-badge mono">
            {`${summary.totalOrders} ${t("Ord")}`}
          </span>
        )}
        <ChevronDown
          size={12}
          className="shell-wallet-caret-ico"
          aria-hidden="true"
        />
      </button>

      {open && (
        <div className="shell-wallet-popover-wrap">
          <div
            className="shell-wallet-popover"
            data-testid="trade-portfolio-popover"
            role="dialog"
            aria-label={t("Portfolio")}
          >
            <div className="shell-wallet-pop-head">
              <div className="shell-wallet-pop-title">
                <strong>{t("Portfolio")}</strong>
                {Math.abs(summary.totalUpnl) >= 0.005 && (
                  <span
                    className={`shell-wallet-upnl mono ${summary.totalUpnl >= 0 ? "wt-pos" : "wt-neg"}`}
                  >
                    {summary.totalUpnl >= 0 ? "+" : ""}
                    {formatCurrencyUSD(summary.totalUpnl)}
                  </span>
                )}
              </div>
              <div className="shell-wallet-pop-actions">
                <button
                  type="button"
                  className="shell-wallet-manage-link"
                  data-testid="shell-wallet-open-wallets"
                  onClick={() => {
                    closePopover();
                    navigate("wallets/overview");
                  }}
                >
                  <span>{t("All Wallets")}</span>
                  <ArrowUpRight size={12} aria-hidden="true" />
                </button>
                <button
                  type="button"
                  className="f-icon-btn"
                  aria-label={t("Refresh")}
                  title={t("Refresh")}
                  disabled={loading}
                  onClick={() => void hydrateDetails(true)}
                >
                  <RefreshCw
                    size={13}
                    className={loading ? "spin" : undefined}
                    aria-hidden="true"
                  />
                </button>
              </div>
            </div>

            <div className="shell-wallet-kpi-grid mono">
              {summary.connectedMainnetUsd > 0 && (
                <div className="shell-wallet-kpi">
                  <span className="subtle">{t("Mainnet")}</span>
                  <strong>{compactUsd(summary.connectedMainnetUsd)}</strong>
                </div>
              )}
              {summary.connectedTestnetUsd > 0 && (
                <div className="shell-wallet-kpi">
                  <span className="subtle">{t("Testnet")}</span>
                  <strong>{compactUsd(summary.connectedTestnetUsd)}</strong>
                </div>
              )}
              <div className="shell-wallet-kpi">
                <span className="subtle">{t("Paper")}</span>
                <strong>{compactUsd(summary.paperEquityUsd)}</strong>
              </div>
              <div className="shell-wallet-kpi">
                <span className="subtle">{t("Open")}</span>
                <strong>{`${summary.totalPositions} ${t("Pos")} · ${summary.totalOrders} ${t("Ord")}`}</strong>
              </div>
            </div>

            <div className="shell-wallet-section">
              <div className="shell-wallet-sec-title">{t("Accounts")}</div>
              <div className="shell-wallet-list">
                <button
                  type="button"
                  className={`shell-wallet-row ${selectedAccountId === "paper" ? "is-active" : ""}`}
                  data-testid="portfolio-account-row-paper"
                  onClick={() => handleSelectTradeAccount("paper")}
                >
                  <span className="shell-wallet-row-main">
                    <strong>{t("Paper")}</strong>
                    <span className="shell-wallet-tag">{t("Paper")}</span>
                  </span>
                  <span className="shell-wallet-row-vals mono">
                    <span>{compactUsd(summary.paperEquityUsd)}</span>
                    <span className="subtle">
                      {`${openPaperPositions.length}P · ${paperActivePlans.length}O`}
                    </span>
                  </span>
                </button>

                {venueAccounts.map((acct) => {
                  const det = hydratedByVenue[acct.id];
                  const posC = det
                    ? det.positions.length
                    : (acct.openPositions ?? 0);
                  const ordC = det ? det.orders.length : (acct.openOrders ?? 0);
                  const subaccounts = det?.subaccounts ?? [];
                  const acctKey = `venue:${acct.id}`;
                  return (
                    <div key={acct.id} className="shell-wallet-acct-group">
                      <button
                        type="button"
                        className={`shell-wallet-row ${selectedAccountId === acctKey && !selectedVaultAddress ? "is-active" : ""}`}
                        data-testid={`portfolio-account-row-${acct.id}`}
                        onClick={() => handleSelectTradeAccount(acctKey, "")}
                      >
                        <span className="shell-wallet-row-main">
                          <strong>{acct.name}</strong>
                          <span className="shell-wallet-tag">
                            {venueBadgeLabel(acct, t)}
                          </span>
                        </span>
                        <span className="shell-wallet-row-vals mono">
                          <span>{compactUsd(acct.accountValueUsd ?? 0)}</span>
                          <span className="subtle">{`${posC}P · ${ordC}O`}</span>
                        </span>
                      </button>
                      {subaccounts.map((sub, subIdx) => {
                        const subVal = Number(sub.accountValue ?? 0);
                        const subAddr = (sub.subAccountUser || "").trim();
                        const isSubActive =
                          selectedAccountId === acctKey &&
                          Boolean(subAddr) &&
                          selectedVaultAddress.toLowerCase() ===
                            subAddr.toLowerCase();
                        return (
                          <button
                            key={`${acct.id}-sub-${subAddr || subIdx}`}
                            type="button"
                            className={`shell-wallet-row shell-wallet-sub-row ${isSubActive ? "is-active" : ""}`}
                            data-testid={`portfolio-subaccount-row-${acct.id}-${subIdx}`}
                            title={subAddr || sub.name}
                            onClick={() =>
                              handleSelectTradeAccount(acctKey, subAddr)
                            }
                          >
                            <span className="shell-wallet-row-main">
                              <span
                                className="shell-wallet-sub-branch subtle"
                                aria-hidden="true"
                              >
                                ↳
                              </span>
                              <span>
                                {sub.name?.trim() || shortAddr(subAddr)}
                              </span>
                              <span className="shell-wallet-tag">
                                {t("Subaccount")}
                              </span>
                            </span>
                            <span className="shell-wallet-row-vals mono">
                              <span>
                                {Number.isFinite(subVal)
                                  ? compactUsd(subVal)
                                  : "—"}
                              </span>
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  );
                })}

                {activeSolanaWallets.map((w) => {
                  const b = solBalances[w.id];
                  const usd = b?.totalUsd ?? b?.solValueUsd ?? 0;
                  const acctKey = `@wallet:${w.id}`;
                  const isDev =
                    (w.rpc?.cluster || "").toLowerCase() === "devnet";
                  return (
                    <button
                      key={w.id}
                      type="button"
                      className={`shell-wallet-row ${selectedAccountId === acctKey ? "is-active" : ""}`}
                      data-testid={`portfolio-account-row-${w.id}`}
                      onClick={() => handleSelectTradeAccount(acctKey)}
                    >
                      <span className="shell-wallet-row-main">
                        <strong>{w.name}</strong>
                        <span className="shell-wallet-tag">
                          {isDev ? `SOL ${t("Devnet")}` : "SOL"}
                        </span>
                      </span>
                      <span className="shell-wallet-row-vals mono">
                        <span>
                          {usd > 0
                            ? compactUsd(usd)
                            : b?.sol
                              ? `${Number(b.sol).toFixed(3)} SOL`
                              : "—"}
                        </span>
                      </span>
                    </button>
                  );
                })}

                {activeEvmWallets.map((w) => (
                  <button
                    key={w.id}
                    type="button"
                    className="shell-wallet-row"
                    data-testid={`portfolio-evm-row-${w.id}`}
                    onClick={() => {
                      closePopover();
                      navigate("wallets/evm");
                    }}
                  >
                    <span className="shell-wallet-row-main">
                      <strong>{w.name}</strong>
                      <span className="shell-wallet-tag">
                        {w.rpc?.networkName || t("EVM")}
                      </span>
                    </span>
                    <span className="shell-wallet-row-vals mono">
                      <span className="subtle">{shortAddr(w.address)}</span>
                    </span>
                  </button>
                ))}
              </div>
            </div>

            {allOpenPositions.length > 0 && (
              <div className="shell-wallet-section">
                <div className="shell-wallet-sec-title">
                  {`${t("Positions")} (${allOpenPositions.length})`}
                </div>
                <div className="shell-wallet-list">
                  {allOpenPositions.map((pos, idx) => (
                    <button
                      key={pos.key}
                      type="button"
                      className="shell-wallet-row"
                      data-testid={`portfolio-pos-row-${idx}`}
                      onClick={() =>
                        handleJumpToPosition({
                          accountId: pos.accountId,
                          venue: pos.venue,
                          symbol: pos.symbol,
                        })
                      }
                    >
                      <span className="shell-wallet-row-main">
                        <span
                          className={`mono ${pos.side === "buy" ? "wt-pos" : "wt-neg"}`}
                        >
                          {pos.side === "buy" ? "L" : "S"}
                        </span>
                        <strong className="mono">{pos.symbol}</strong>
                        <span className="shell-wallet-tag">
                          {pos.accountLabel}
                        </span>
                      </span>
                      <span className="shell-wallet-row-vals mono">
                        <span className={pos.uPnl >= 0 ? "wt-pos" : "wt-neg"}>
                          {formatCurrencyUSD(pos.uPnl)}
                        </span>
                        <span className="subtle">
                          {`${pos.size} @ ${pos.entry > 0 ? formatPrice(pos.entry) : "—"}`}
                        </span>
                      </span>
                    </button>
                  ))}
                </div>
              </div>
            )}

            {allOpenOrders.length > 0 && (
              <div className="shell-wallet-section">
                <div className="shell-wallet-sec-title">
                  {`${t("Open Orders")} (${allOpenOrders.length})`}
                </div>
                <div className="shell-wallet-list">
                  {allOpenOrders.slice(0, 12).map((ord, idx) => (
                    <button
                      key={ord.key}
                      type="button"
                      className="shell-wallet-row"
                      data-testid={`portfolio-ord-row-${idx}`}
                      onClick={() =>
                        handleJumpToPosition({
                          accountId: ord.accountId,
                          venue: ord.venue,
                          symbol: ord.symbol,
                        })
                      }
                    >
                      <span className="shell-wallet-row-main">
                        <span
                          className={`mono ${ord.side === "buy" ? "wt-pos" : "wt-neg"}`}
                        >
                          {ord.side === "buy" ? "B" : "S"}
                        </span>
                        <strong className="mono">{ord.symbol}</strong>
                        <span className="shell-wallet-tag">
                          {ord.accountLabel}
                        </span>
                      </span>
                      <span className="shell-wallet-row-vals mono">
                        <span>
                          {ord.price > 0 ? formatPrice(ord.price) : t("Market")}
                        </span>
                        <span className="subtle">
                          {`${ord.size} · ${venueDisplayName(ord.venue)}`}
                        </span>
                      </span>
                    </button>
                  ))}
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
});
