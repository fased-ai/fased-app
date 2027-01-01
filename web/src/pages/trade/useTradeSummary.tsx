import { countVenueOrders } from "../../components/trade/trader-edge-helpers";
import { useVenueBalance } from "../../components/wallets/wallet-helpers";
import {
  ACTIVE_TRADE_VENUES,
  ALL_CHART_VENUES,
  ALL_FEED_TOGGLE_VENUES,
  backfillMarketCandles,
  fetchWatchlists,
  isActiveTradeVenue,
  pluginIdForMarketVenue,
  startCoreMarketFeeds,
} from "../../market-data";
import type { TradeSession } from "./useTradeSession";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { ChartTiles } from "./useChartTiles";
import { useMemo } from "react";
import {
  DATA_PLUGINS_CHANGED_EVENT,
  updateDataPlugin,
} from "../../data-plugins";
import { formatCurrencyUSD } from "../../quantlab-desk";
export function useTradeSummary(
  session: TradeSession,
  catalogs: TradeCatalogs,
  chartTiles: ChartTiles,
) {
  const paperAccount = session.trade?.paperAccount ?? null;
  const openPaperPositions = useMemo(
    () =>
      (session.trade?.paperPositions ?? []).filter(
        (p) => p.status === "open" && p.quantity > 0,
      ),
    [session.trade],
  );
  const activeOrdersCount = useMemo(
    () =>
      (session.trade?.plans ?? []).filter(
        (p) =>
          p.status === "active" ||
          p.status === "pending" ||
          p.status === "queued",
      ).length,
    [session.trade],
  );

  const isFixtureDemo = Boolean(session.core.aiFixture);
  const showFixtureDefault = isFixtureDemo && !session.userToggledFeeds;
  const feedsChecking =
    session.core.mode === "ready" &&
    !showFixtureDefault &&
    session.enabledExchanges === null;
  const isZeroState =
    session.core.mode === "ready" &&
    !showFixtureDefault &&
    session.enabledExchanges?.length === 0;
  const feedsActive =
    showFixtureDefault || (session.enabledExchanges?.length ?? 0) > 0;

  async function handleToggleFeeds(enable: boolean) {
    if (session.core.mode !== "ready") return;
    session.setFeedsBusy(true);
    session.setTradeError("");
    try {
      if (enable) {
        await startCoreMarketFeeds(session.core, { scope: "trading" });
      } else {
        await Promise.all(
          ALL_FEED_TOGGLE_VENUES.map((venueId) =>
            updateDataPlugin(session.core, pluginIdForMarketVenue(venueId), {
              enabled: false,
              dataFeedEnabled: false,
            }),
          ),
        );
        window.dispatchEvent(new Event(DATA_PLUGINS_CHANGED_EVENT));
      }
      session.setUserToggledFeeds(true);
      await catalogs.refreshPlugins();
      session.setTradeNotice(
        enable ? session.t("Feeds started") : session.t("Feeds stopped"),
      );
      if (enable) {
        void (async () => {
          const seen = new Set<string>();
          const targets: { venue: string; symbol: string }[] = [];
          const pushTarget = (venue?: string, symbol?: string) => {
            const v = (venue ?? "").trim().toLowerCase();
            const s = (symbol ?? "").trim();
            if (!v || !s) return;
            const k = `${v}|${s}`;
            if (seen.has(k) || targets.length >= 10) return;
            seen.add(k);
            targets.push({ venue: v, symbol: s });
          };
          if (chartTiles.activeTile)
            pushTarget(
              chartTiles.activeTile.venue,
              chartTiles.activeTile.symbol,
            );
          for (const tile of chartTiles.visibleTiles) {
            pushTarget(tile.venue, tile.symbol);
          }
          try {
            const lists = await fetchWatchlists(session.core);
            for (const wl of lists) {
              for (const item of wl.items) {
                pushTarget(item.venue, item.symbol);
              }
            }
          } catch {
            // Best-effort watchlist lookup for historical warmup.
          }
          if (targets.length > 0) {
            await backfillMarketCandles(session.core, {
              targets,
              intervals: ["15m", "1h", "4h", "1d"],
              barsPerInterval: 300,
            }).catch(() => {});
          }
        })();
      }
    } catch (err) {
      session.setTradeError(
        err instanceof Error
          ? err.message
          : session.t("Failed to update feeds"),
      );
    } finally {
      session.setFeedsBusy(false);
    }
  }
  const activeExchangeChoices = (session.enabledExchanges ?? []).filter((v) =>
    isActiveTradeVenue(v),
  );
  const venueChoices =
    activeExchangeChoices.length > 0
      ? activeExchangeChoices
      : [...ACTIVE_TRADE_VENUES];
  void venueChoices;
  const chartVenueChoices = useMemo(() => {
    const enabled = (session.enabledExchanges ?? []).filter((v) =>
      (ALL_CHART_VENUES as readonly string[]).includes(v.trim().toLowerCase()),
    );
    return enabled.length > 0
      ? Array.from(new Set([...enabled, ...ALL_CHART_VENUES]))
      : [...ALL_CHART_VENUES];
  }, [session.enabledExchanges]);
  const openPositionsTotal = session.selectedVenueAccount
    ? session.venuePositions.length
    : openPaperPositions.length;
  const openOrdersTotal = useMemo(() => {
    if (!session.selectedVenueAccount) return activeOrdersCount;
    return countVenueOrders(
      session.selectedAccountId,
      session.venueOrders,
      session.trade?.plans ?? [],
    );
  }, [
    session.selectedAccountId,
    session.selectedVenueAccount,
    session.venueOrders,
    session.trade?.plans,
    activeOrdersCount,
  ]);
  const activeBotsCount = session.bots.filter(
    (b) => b.status === "running",
  ).length;
  const isPaper = session.selectedAccountId === "paper";
  const selected = session.selectedVenueAccount;
  const balance = useVenueBalance(
    selected && session.selectedAccountId === `venue:${selected.id}`
      ? selected
      : null,
  );
  const equity = isPaper ? paperAccount?.equityUsd : balance?.equity;
  const funds = balance?.funds;
  const equityLabel = funds?.shared
    ? "Shared"
    : funds?.transfer
      ? "Perps equity"
      : "Equity";
  const equityDisplay =
    isPaper && equity !== undefined && Number.isFinite(equity)
      ? formatCurrencyUSD(equity)
      : (balance?.label ?? "—");
  return {
    handleToggleFeeds,
    paperAccount,
    openPaperPositions,
    feedsChecking,
    isZeroState,
    feedsActive,
    chartVenueChoices,

    openPositionsTotal,
    openOrdersTotal,
    activeBotsCount,
    chartEquityUsd:
      equity !== undefined && Number.isFinite(equity) && equity > 0
        ? equity
        : 0,
    equityLabel,
    equityDisplay,
  };
}
export type TradeSummary = ReturnType<typeof useTradeSummary>;
