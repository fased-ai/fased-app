import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ChevronDown, RefreshCw, Wallet } from "../../icons";
import { formatCurrencyUSD, formatPrice } from "../../quantlab-desk";
import { venueDisplayName } from "../../market-data";
import type {
  TradeOrderPlan,
  TradePaperAccount,
  TradePaperPosition,
} from "../../trade-engine";
import {
  fetchVenueAccountBalance,
  fetchVenueAccountOpenOrders,
  fetchVenueAccountPositions,
  fetchWalletBalancesSummary,
  type CoreRequestOnly,
  type SolanaWallet,
  type VenueAccountPublic,
  type VenueOpenOrder,
  type VenuePosition,
  type WalletBalanceResult,
} from "../../wallets";

type HydratedVenueDetail = {
  positions: VenuePosition[];
  orders: VenueOpenOrder[];
};

export interface TradePortfolioPillProps {
  core: CoreRequestOnly;
  coreReady: boolean;
  t: (key: string) => string;
  selectedAccountId: string;
  paperAccount: TradePaperAccount | null;
  paperPositions: TradePaperPosition[];
  paperActivePlans: TradeOrderPlan[];
  venueAccounts: VenueAccountPublic[];
  selectedVenuePositions: VenuePosition[];
  selectedVenueOrders: VenueOpenOrder[];
  solanaWallets: SolanaWallet[];
  solanaBalancesById?: Record<string, WalletBalanceResult>;
  onSelectAccount: (accountId: string) => void;
  onJumpToPosition: (target: {
    accountId: string;
    venue: string;
    symbol: string;
  }) => void;
  onVenueAccountsRefreshed?: (accounts: VenueAccountPublic[]) => void;
}

function compactUsd(val: number): string {
  if (!Number.isFinite(val)) return "$0";
  const abs = Math.abs(val);
  const sign = val < 0 ? "-" : "";
  if (abs >= 1_000_000) return `${sign}$${(abs / 1_000_000).toFixed(2)}M`;
  if (abs >= 100_000) return `${sign}$${(abs / 1_000).toFixed(1)}K`;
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

export function TradePortfolioPill({
  core,
  coreReady,
  t,
  selectedAccountId,
  paperAccount,
  paperPositions,
  paperActivePlans,
  venueAccounts,
  selectedVenuePositions,
  selectedVenueOrders,
  solanaWallets,
  solanaBalancesById,
  onSelectAccount,
  onJumpToPosition,
  onVenueAccountsRefreshed,
}: TradePortfolioPillProps) {
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [hydratedByVenue, setHydratedByVenue] = useState<
    Record<string, HydratedVenueDetail>
  >({});
  const [localSolBalances, setLocalSolBalances] = useState<
    Record<string, WalletBalanceResult>
  >({});
  const anchorRef = useRef<HTMLDivElement | null>(null);

  const solBalances = useMemo(
    () => ({ ...(solanaBalancesById ?? {}), ...localSolBalances }),
    [solanaBalancesById, localSolBalances],
  );

  const hydrateAllWallets = useCallback(
    async (force = false) => {
      if (!coreReady) return;
      setLoading(true);
      try {
        const venuePromises = venueAccounts.map(async (acct) => {
          const [balRes, posRes, ordRes] = await Promise.all([
            force
              ? fetchVenueAccountBalance(core, acct.id).catch(() => null)
              : Promise.resolve(null),
            fetchVenueAccountPositions(core, acct.id).catch(() => ({
              positions: [] as VenuePosition[],
              count: 0,
            })),
            fetchVenueAccountOpenOrders(core, acct.id).catch(() => ({
              orders: [] as VenueOpenOrder[],
              count: 0,
            })),
          ]);
          return {
            id: acct.id,
            updatedAccount: balRes?.account ?? null,
            positions: posRes.positions ?? [],
            orders: ordRes.orders ?? [],
          };
        });
        const solPromise =
          solanaWallets.length > 0
            ? fetchWalletBalancesSummary(core, force).catch(() => null)
            : Promise.resolve(null);

        const [venueResults, solSummary] = await Promise.all([
          Promise.all(venuePromises),
          solPromise,
        ]);

        const nextHydrated: Record<string, HydratedVenueDetail> = {};
        const updatedMap = new Map<string, VenueAccountPublic>();
        for (const r of venueResults) {
          nextHydrated[r.id] = { positions: r.positions, orders: r.orders };
          if (r.updatedAccount) {
            updatedMap.set(r.id, r.updatedAccount);
          }
        }
        setHydratedByVenue(nextHydrated);
        if (updatedMap.size > 0 && onVenueAccountsRefreshed) {
          onVenueAccountsRefreshed(
            venueAccounts.map((a) => updatedMap.get(a.id) ?? a),
          );
        }
        if (solSummary) {
          setLocalSolBalances(solSummary);
        }
      } finally {
        setLoading(false);
      }
    },
    [
      core,
      coreReady,
      venueAccounts,
      solanaWallets.length,
      onVenueAccountsRefreshed,
    ],
  );

  useEffect(() => {
    if (!open) return;
    void hydrateAllWallets(false);
  }, [open, hydrateAllWallets]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: Event) => {
      if (!anchorRef.current?.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const activeVenueId = selectedAccountId.startsWith("venue:")
    ? selectedAccountId.slice("venue:".length)
    : "";

  const effectiveVenueDetails = useMemo(() => {
    const out: Record<string, HydratedVenueDetail> = { ...hydratedByVenue };
    if (activeVenueId) {
      out[activeVenueId] = {
        positions: selectedVenuePositions,
        orders: selectedVenueOrders,
      };
    }
    return out;
  }, [
    hydratedByVenue,
    activeVenueId,
    selectedVenuePositions,
    selectedVenueOrders,
  ]);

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
      const det = effectiveVenueDetails[acct.id];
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
    effectiveVenueDetails,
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
      isPaper?: boolean;
      isTestnet?: boolean;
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
        isPaper: true,
      });
    }

    for (const acct of venueAccounts) {
      const det = effectiveVenueDetails[acct.id];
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
          isTestnet: acct.network?.toLowerCase() === "testnet",
        });
      }
    }

    return list;
  }, [openPaperPositions, venueAccounts, effectiveVenueDetails, t]);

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
      isPaper?: boolean;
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
        isPaper: true,
      });
    }

    for (const acct of venueAccounts) {
      const det = effectiveVenueDetails[acct.id];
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
  }, [paperActivePlans, venueAccounts, effectiveVenueDetails, t]);

  const primaryEquityText =
    summary.connectedTotalUsd > 0
      ? compactUsd(summary.connectedTotalUsd)
      : summary.paperEquityUsd > 0
        ? compactUsd(summary.paperEquityUsd)
        : "$0";

  return (
    <div className="trade-tile-menu-anchor" ref={anchorRef}>
      <button
        type="button"
        className={`wt-market-trigger trd-portfolio-pill ${open ? "is-open" : ""}`}
        data-testid="trade-portfolio-pill"
        aria-expanded={open}
        aria-label={t("Portfolio")}
        title={t("Multi-wallet portfolio, positions & open orders")}
        onClick={() => setOpen((o) => !o)}
      >
        <Wallet size={13} aria-hidden="true" />
        <strong className="mono">{primaryEquityText}</strong>
        {summary.totalPositions > 0 && (
          <span className="trd-portfolio-pill-meta mono">
            {`${summary.totalPositions} ${t("Pos")}`}
          </span>
        )}
        {summary.totalOrders > 0 && (
          <span className="trd-portfolio-pill-meta mono">
            {`${summary.totalOrders} ${t("Ord")}`}
          </span>
        )}
        <ChevronDown size={11} aria-hidden="true" />
      </button>

      {open && (
        <div
          className="trd-portfolio-popover"
          data-testid="trade-portfolio-popover"
          role="dialog"
          aria-label={t("Portfolio")}
        >
          <div className="trd-portfolio-pop-head">
            <strong>{t("Portfolio")}</strong>
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Refresh")}
              title={t("Refresh")}
              disabled={loading || !coreReady}
              onClick={() => void hydrateAllWallets(true)}
            >
              <RefreshCw
                size={13}
                className={loading ? "spin" : undefined}
                aria-hidden="true"
              />
            </button>
          </div>

          <div className="trd-portfolio-kpi-grid mono">
            {summary.connectedMainnetUsd > 0 && (
              <div className="trd-portfolio-kpi">
                <span className="subtle">{t("Mainnet")}</span>
                <strong>{compactUsd(summary.connectedMainnetUsd)}</strong>
              </div>
            )}
            {summary.connectedTestnetUsd > 0 && (
              <div className="trd-portfolio-kpi">
                <span className="subtle">{t("Testnet")}</span>
                <strong>{compactUsd(summary.connectedTestnetUsd)}</strong>
              </div>
            )}
            <div className="trd-portfolio-kpi">
              <span className="subtle">{t("Paper")}</span>
              <strong>{compactUsd(summary.paperEquityUsd)}</strong>
            </div>
            <div className="trd-portfolio-kpi">
              <span className="subtle">{t("Open")}</span>
              <strong>{`${summary.totalPositions} ${t("Pos")} · ${summary.totalOrders} ${t("Ord")}`}</strong>
            </div>
          </div>

          <div className="trd-portfolio-section">
            <div className="trd-portfolio-sec-title">{t("Accounts")}</div>
            <div className="trd-portfolio-list">
              <button
                type="button"
                className={`trd-portfolio-row ${selectedAccountId === "paper" ? "is-active" : ""}`}
                data-testid="portfolio-account-row-paper"
                onClick={() => {
                  onSelectAccount("paper");
                  setOpen(false);
                }}
              >
                <span className="trd-portfolio-row-main">
                  <strong>{t("Paper")}</strong>
                  <span className="trade-source-pill">{t("Paper")}</span>
                </span>
                <span className="trd-portfolio-row-vals mono">
                  <span>{compactUsd(summary.paperEquityUsd)}</span>
                  <span className="subtle">
                    {`${openPaperPositions.length}P · ${paperActivePlans.length}O`}
                  </span>
                </span>
              </button>

              {venueAccounts.map((acct) => {
                const det = effectiveVenueDetails[acct.id];
                const posC = det
                  ? det.positions.length
                  : (acct.openPositions ?? 0);
                const ordC = det ? det.orders.length : (acct.openOrders ?? 0);
                const acctKey = `venue:${acct.id}`;
                return (
                  <button
                    key={acct.id}
                    type="button"
                    className={`trd-portfolio-row ${selectedAccountId === acctKey ? "is-active" : ""}`}
                    data-testid={`portfolio-account-row-${acct.id}`}
                    onClick={() => {
                      onSelectAccount(acctKey);
                      setOpen(false);
                    }}
                  >
                    <span className="trd-portfolio-row-main">
                      <strong>{acct.name}</strong>
                      <span className="trade-source-pill">
                        {venueBadgeLabel(acct, t)}
                      </span>
                    </span>
                    <span className="trd-portfolio-row-vals mono">
                      <span>{compactUsd(acct.accountValueUsd ?? 0)}</span>
                      <span className="subtle">{`${posC}P · ${ordC}O`}</span>
                    </span>
                  </button>
                );
              })}

              {solanaWallets
                .filter((w) => !w.policy?.archived && w.role !== "watch")
                .map((w) => {
                  const b = solBalances[w.id];
                  const usd = b?.totalUsd ?? b?.solValueUsd ?? 0;
                  const acctKey = `@wallet:${w.id}`;
                  const isDev =
                    (w.rpc?.cluster || "").toLowerCase() === "devnet";
                  return (
                    <button
                      key={w.id}
                      type="button"
                      className={`trd-portfolio-row ${selectedAccountId === acctKey ? "is-active" : ""}`}
                      data-testid={`portfolio-account-row-${w.id}`}
                      onClick={() => {
                        onSelectAccount(acctKey);
                        setOpen(false);
                      }}
                    >
                      <span className="trd-portfolio-row-main">
                        <strong>{w.name}</strong>
                        <span className="trade-source-pill">
                          {isDev ? `SOL ${t("Devnet")}` : "SOL"}
                        </span>
                      </span>
                      <span className="trd-portfolio-row-vals mono">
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
            </div>
          </div>

          {allOpenPositions.length > 0 && (
            <div className="trd-portfolio-section">
              <div className="trd-portfolio-sec-title">
                {`${t("Positions")} (${allOpenPositions.length})`}
              </div>
              <div className="trd-portfolio-list">
                {allOpenPositions.map((pos, idx) => (
                  <button
                    key={pos.key}
                    type="button"
                    className="trd-portfolio-row"
                    data-testid={`portfolio-pos-row-${idx}`}
                    onClick={() => {
                      onJumpToPosition({
                        accountId: pos.accountId,
                        venue: pos.venue,
                        symbol: pos.symbol,
                      });
                      setOpen(false);
                    }}
                  >
                    <span className="trd-portfolio-row-main">
                      <span
                        className={`mono ${pos.side === "buy" ? "wt-pos" : "wt-neg"}`}
                      >
                        {pos.side === "buy" ? "L" : "S"}
                      </span>
                      <strong className="mono">{pos.symbol}</strong>
                      <span className="trade-source-pill">
                        {pos.accountLabel}
                      </span>
                    </span>
                    <span className="trd-portfolio-row-vals mono">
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
            <div className="trd-portfolio-section">
              <div className="trd-portfolio-sec-title">
                {`${t("Open Orders")} (${allOpenOrders.length})`}
              </div>
              <div className="trd-portfolio-list">
                {allOpenOrders.slice(0, 12).map((ord, idx) => (
                  <button
                    key={ord.key}
                    type="button"
                    className="trd-portfolio-row"
                    data-testid={`portfolio-ord-row-${idx}`}
                    onClick={() => {
                      onJumpToPosition({
                        accountId: ord.accountId,
                        venue: ord.venue,
                        symbol: ord.symbol,
                      });
                      setOpen(false);
                    }}
                  >
                    <span className="trd-portfolio-row-main">
                      <span
                        className={`mono ${ord.side === "buy" ? "wt-pos" : "wt-neg"}`}
                      >
                        {ord.side === "buy" ? "B" : "S"}
                      </span>
                      <strong className="mono">{ord.symbol}</strong>
                      <span className="trade-source-pill">
                        {ord.accountLabel}
                      </span>
                    </span>
                    <span className="trd-portfolio-row-vals mono">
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
      )}
    </div>
  );
}
