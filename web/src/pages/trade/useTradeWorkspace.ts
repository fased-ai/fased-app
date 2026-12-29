import { handoffTaskDraftToTasks, listTaskLibraries } from "../../tasks";
import { cleanDisplayTicker, watchlistKey } from "../../unified-markets";
import { listEVMWallets } from "../../evm-wallets";
import { listWalletClusters } from "../../wallets";
import {
  DEFAULT_WATCHLIST_SECTIONS,
  DEFAULT_WATCHLIST_ITEMS,
  inferWatchlistSection,
  saveWatchlist,
  type WatchlistItem,
} from "../../market-data";
import { useTradeLayout } from "./useTradeLayout";
import { useTradeSession } from "./useTradeSession";
import { useTradeHandoffs } from "./useTradeHandoffs";
import { useTradeCatalogs } from "./useTradeCatalogs";
import { useTradeAccountData } from "./useTradeAccountData";
import { usePrivateStreams } from "./usePrivateStreams";
import { useTradeRefresh } from "./useTradeRefresh";
import { useLinkedCharts } from "./useLinkedCharts";
import { useChartTiles } from "./useChartTiles";
import { useTradeInstruments } from "./useTradeInstruments";
import { useTradeDrawings } from "./useTradeDrawings";
import { useVenueActions } from "./useVenueActions";
import { useChartOrders } from "./useChartOrders";
import { useTerminalLayout } from "./useTerminalLayout";
import { useOrderActions } from "./useOrderActions";
import { useSwapActions } from "./useSwapActions";
import { useTradeControls } from "./useTradeControls";
import { useTradeSummary } from "./useTradeSummary";
import { useEffect } from "react";
import { setNewsFocusEvent, type IntelEvent } from "../../news";
export function useTradeWorkspace() {
  const tradeLayout = useTradeLayout();
  const session = useTradeSession(tradeLayout);
  useTradeHandoffs(session, tradeLayout);
  const catalogs = useTradeCatalogs(session, tradeLayout);
  const tradeAccountData = useTradeAccountData(session, tradeLayout, catalogs);
  const hlRiskSync = usePrivateStreams(
    session,
    tradeAccountData,
    catalogs.refreshTrade,
  );
  useTradeRefresh(session, tradeLayout, catalogs, tradeAccountData);
  useLinkedCharts(tradeLayout, session, catalogs, tradeAccountData);
  const chartTiles = useChartTiles(session, tradeLayout);
  const tradeInstruments = useTradeInstruments(
    chartTiles,
    session,
    catalogs,
    tradeAccountData,
  );
  const tradeDrawings = useTradeDrawings(
    session,
    tradeLayout,
    tradeInstruments,
  );
  const venueActions = useVenueActions(session, catalogs, tradeAccountData);
  const chartOrders = useChartOrders(
    session,
    tradeLayout,
    catalogs,
    tradeAccountData,
  );
  const terminalLayout = useTerminalLayout(session, tradeLayout, chartTiles);
  const orderActions = useOrderActions(
    venueActions,
    session,
    catalogs,
    tradeAccountData,
    chartTiles,
  );
  const swapActions = useSwapActions(session, catalogs, tradeInstruments);
  const controls = useTradeControls(
    orderActions,
    session,
    catalogs,
    tradeAccountData,
    chartTiles,
  );
  const tradeSummary = useTradeSummary(session, catalogs, chartTiles);
  useEffect(() => {
    if (session.optimisticOrders.length === 0) return;
    const timer = window.setInterval(() => {
      const cutoff = Date.now() - 10_000;
      session.setOptimisticOrders((prev) => {
        const next = prev.filter((o) => o.createdAt > cutoff);
        return next.length === prev.length ? prev : next;
      });
    }, 2500);
    return () => window.clearInterval(timer);
  }, [session.optimisticOrders.length]);

  function handleOpenNewsEvent(eventId: string) {
    setNewsFocusEvent(eventId);
    session.navigate(`news?event=${encodeURIComponent(eventId)}`);
  }

  function handleCreateTaskFromEvent(ev: IntelEvent) {
    if (
      !handoffTaskDraftToTasks(
        {
          name: `${ev.tickers?.[0] || ev.category.toUpperCase()} Catalyst Watch`,
          goalDomain: "news",
          goalObjective: `React to ${ev.sentiment} ${ev.category} catalyst: ${ev.title.slice(0, 140)}`,
          scheduleKind: "event",
          eventFilter: "world.urgent",
          venue: chartTiles.activeTile?.venue || "hyperliquid",
          symbol: ev.tickers?.[0] || chartTiles.activeTile?.symbol || "BTC",
        },
        () => session.navigate("tasks"),
      )
    )
      session.setTradeError(session.t("Unavailable"));
  }

  const activeWatchlist = session.watchlists[0] ?? {
    id: "core-desk",
    name: "Core Desk",
    sections: [...DEFAULT_WATCHLIST_SECTIONS],
    items: DEFAULT_WATCHLIST_ITEMS.map((x) => ({ ...x })),
  };
  const active = chartTiles.activeTile;
  const venueLow = active?.venue.toLowerCase();
  const matches = (x: WatchlistItem) =>
    !!active && watchlistKey(x) === watchlistKey(active);
  const isActiveWatchlisted = activeWatchlist.items.some(matches);
  async function handleToggleWatchlist() {
    if (
      !chartTiles.activeTile ||
      session.core.mode !== "ready" ||
      session.watchlistBusy
    )
      return;
    session.setWatchlistBusy(true);
    try {
      const sym = chartTiles.activeTile.symbol;
      const nextItems = isActiveWatchlisted
        ? activeWatchlist.items.filter((x) => !matches(x))
        : [
            ...activeWatchlist.items,
            {
              venue: chartTiles.activeTile.venue,
              symbol: sym,
              label:
                venueLow === "solana"
                  ? tradeInstruments.activeSolanaMeta?.symbol ||
                    chartTiles.activeTile.label
                  : chartTiles.activeTile.label,
              interval: chartTiles.activeTile.interval,
              style: chartTiles.activeTile.style,
              section: inferWatchlistSection(chartTiles.activeTile.venue, sym),
            },
          ];
      const saved = await saveWatchlist(session.core, {
        ...activeWatchlist,
        items: nextItems,
      });
      session.setWatchlists((prev) => [saved, ...prev.slice(1)]);
      window.dispatchEvent(new Event("fased:watchlists-updated"));
    } catch {
      /* ignore */
    } finally {
      session.setWatchlistBusy(false);
    }
  }
  function openTasksWorkspace() {
    const tileSym = chartTiles.activeTile?.symbol || "BTC";
    const tileVenue = chartTiles.activeTile?.venue || "hyperliquid";
    let walletHandle = "paper";
    if (session.selectedVenueAccount) {
      walletHandle = `@venue:${session.selectedVenueAccount.id}`;
    } else if (session.selectedAccountId.startsWith("@wallet:")) {
      const wid = session.selectedAccountId.slice("@wallet:".length);
      const matchedSol = session.solanaWallets.find((w) => w.id === wid);
      walletHandle = matchedSol?.handle
        ? `@wallet:${matchedSol.handle}`
        : session.selectedAccountId;
    }
    session.setTaskComposerDraft({
      goalDomain: "trading",
      name: `${cleanDisplayTicker(tileSym)} Strategy`,
      venue: tileVenue,
      symbol: tileSym,
      walletHandle,
    });
    if (session.core.mode === "ready") {
      if (!session.taskLibraries) {
        void listTaskLibraries(session.core)
          .then((libs) => {
            if (session.mountedRef.current) session.setTaskLibraries(libs);
          })
          .catch(() => {});
      }
      void listWalletClusters(session.core)
        .then((res) => {
          if (session.mountedRef.current)
            session.setTaskClusters(res.clusters ?? []);
        })
        .catch(() => {});
      void listEVMWallets(session.core)
        .then((res) => {
          if (session.mountedRef.current)
            session.setTaskEvmWallets(res.wallets ?? []);
        })
        .catch(() => {});
    }
  }
  return {
    openTasksWorkspace,
    hlRiskSync,
    tradeLayout,
    session,
    catalogs,
    tradeAccountData,
    chartTiles,
    tradeInstruments,
    tradeDrawings,
    venueActions,
    chartOrders,
    terminalLayout,
    orderActions,
    swapActions,
    controls,
    tradeSummary,
    handleOpenNewsEvent,
    handleCreateTaskFromEvent,
    handleToggleWatchlist,
    isActiveWatchlisted,
  };
}
export type TradeModel = ReturnType<typeof useTradeWorkspace>;
