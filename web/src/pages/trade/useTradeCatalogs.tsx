import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import { useMarketMids } from "../../use-market-mids";
import { useCallback, useEffect, useRef } from "react";
import { fetchDataPlugins } from "../../data-plugins";
import { notifyPortfolioSummaryChanged } from "../../quantlab-desk";
import {
  fetchInstruments,
  isActiveTradeVenue,
  isReferenceOnlyVenue,
  SOL_NATIVE_MINT,
} from "../../market-data";
import {
  getTradeAccounts,
  getTradeState,
  listSolanaTriggers,
  listTradeBots,
} from "../../trade-engine";
import { listAgentApprovals } from "../../agents-v2";
import { listUniversalTasks } from "../../tasks";
export function useTradeCatalogs(
  session: TradeSession,
  tradeLayout: TradeLayout,
) {
  const refreshHlCatalog = useCallback(
    async (force = false) => {
      if (session.core.mode !== "ready") {
        session.setHlInstruments([]);
        return;
      }
      try {
        const items = await fetchInstruments(
          session.core,
          "hyperliquid",
          undefined,
          {
            ...(force ? { force: true } : {}),
            network: session.hlNetwork,
          },
        );
        if (session.mountedRef.current) session.setHlInstruments(items);
      } catch {
        /* keep cached catalog if temporarily unreachable */
      }
    },
    [session.core, session.hlNetwork],
  );

  const refreshLighterCatalog = useCallback(
    async (force = false) => {
      if (session.core.mode !== "ready") {
        session.setLighterInstruments([]);
        return;
      }
      try {
        const items = await fetchInstruments(
          session.core,
          "lighter",
          undefined,
          {
            ...(force ? { force: true } : {}),
            network: session.lighterNetwork,
          },
        );
        if (session.mountedRef.current) session.setLighterInstruments(items);
      } catch {
        /* keep cached catalog if temporarily unreachable */
      }
    },
    [session.core, session.lighterNetwork],
  );

  const refreshPlugins = useCallback(async () => {
    const epoch = ++session.pluginsReqRef.current;
    if (session.core.mode !== "ready") {
      session.setEnabledExchanges(null);
      session.setActiveByokProviders([]);
      session.setHlInstruments([]);
      return;
    }
    try {
      const res = await fetchDataPlugins(session.core);
      if (
        !session.mountedRef.current ||
        epoch !== session.pluginsReqRef.current
      )
        return;
      const plugins = res.plugins ?? [];
      const active = plugins
        .filter(
          (p) =>
            p.category === "exchanges" &&
            p.enabled &&
            p.dataFeedEnabled &&
            isActiveTradeVenue(p.id),
        )
        .map((p) => p.id);
      const byok = plugins
        .filter(
          (p) =>
            (p.id === "birdeye" ||
              p.id === "coingecko_pro" ||
              p.id === "mobula") &&
            p.enabled &&
            p.hasApiKey,
        )
        .map((p) => p.id as "birdeye" | "coingecko_pro" | "mobula");
      session.setEnabledExchanges(active);
      session.setActiveByokProviders(byok);
      if (active.includes("hyperliquid") || Boolean(session.core.aiFixture)) {
        void refreshHlCatalog();
      }
      if (active.length > 0) {
        const targetVenue = active[0];
        tradeLayout.setConfig((prev) => ({
          ...prev,
          tiles: prev.tiles.map((tile) => {
            if (
              active.includes(tile.venue) ||
              isReferenceOnlyVenue(tile.venue) ||
              tile.venue === "custom"
            ) {
              return tile;
            }
            const upper = tile.symbol.trim().toUpperCase();
            const isStaleCex =
              upper === "BTCUSDT" ||
              upper === "ETHUSDT" ||
              upper === "XBTUSD" ||
              upper === "ETHUSD";
            if (targetVenue === "solana") {
              return {
                ...tile,
                venue: "solana",
                symbol: SOL_NATIVE_MINT,
                label: "SOL",
                coinId: undefined,
                pool: undefined,
              };
            }
            return {
              ...tile,
              venue: targetVenue,
              symbol: isStaleCex ? "BTC" : tile.symbol,
              coinId: isStaleCex ? "BTC" : tile.coinId,
              priceMode: undefined,
              pool: undefined,
            };
          }),
        }));
      }
    } catch {
      if (
        !session.mountedRef.current ||
        epoch !== session.pluginsReqRef.current
      )
        return;
      session.setEnabledExchanges([]);
    }
  }, [session.core, refreshHlCatalog]);

  const refreshTradingTasks = useCallback(async () => {
    if (session.core.mode !== "ready") {
      session.setTradingTasks([]);
      session.setPendingApprovalCount(0);
      return;
    }
    try {
      const [items, approvals] = await Promise.all([
        listUniversalTasks(session.core, {
          goal: "trading",
          limit: 30,
        }),
        listAgentApprovals(session.core, "pending", 25).catch(() => []),
      ]);
      if (session.mountedRef.current) {
        session.setTradingTasks(items);
        session.setPendingApprovalCount(approvals.length);
        session.setTasksPulseNonce((n) => n + 1);
      }
    } catch {}
  }, [session.core]);

  const incompleteAccounts = useRef(false);
  const refreshTrade = useCallback(async () => {
    if (session.core.mode !== "ready") return;
    const epoch = ++session.tradeReqRef.current;
    try {
      const [snap, accs, bts, trigs] = await Promise.all([
        getTradeState(session.core),
        getTradeAccounts(session.core),
        listTradeBots(session.core),
        listSolanaTriggers(session.core),
      ]);
      if (!session.mountedRef.current || epoch !== session.tradeReqRef.current)
        return;
      if (accs.incomplete && !incompleteAccounts.current)
        session.setTradeError(
          session.t(
            "Some trading accounts could not be loaded. Refresh to retry.",
          ),
        );
      incompleteAccounts.current = accs.incomplete;
      session.setTrade({ ...snap, readEpoch: epoch });
      session.setAccounts(accs.accounts);
      session.setBots(bts);
      session.setSolanaTriggers(trigs);
      if (epoch > 1) {
        notifyPortfolioSummaryChanged();
      }
    } catch {}
  }, [session.core.mode, session.core.request]);

  const lighterAllMidsWanted =
    Boolean(session.enabledExchanges?.includes("lighter")) ||
    session.selectedVenueAccount?.accountType === "lighter_api" ||
    tradeLayout.config.tiles.some(
      (t) => t.venue.trim().toLowerCase() === "lighter",
    );
  useEffect(() => {
    if (session.core.mode === "ready" && lighterAllMidsWanted) {
      void refreshLighterCatalog();
    }
  }, [
    session.core.mode,
    lighterAllMidsWanted,
    session.lighterNetwork,
    refreshLighterCatalog,
  ]);
  const binanceAllMidsWanted =
    Boolean(session.enabledExchanges?.includes("binance")) ||
    tradeLayout.config.tiles.some(
      (t) => t.venue.trim().toLowerCase() === "binance",
    );
  useMarketMids(session.core, session.streamClient, {
    hyperliquid: session.hlNetwork,
    lighter: lighterAllMidsWanted && session.lighterNetwork,
    binance: binanceAllMidsWanted,
  });
  return {
    refreshHlCatalog,
    refreshLighterCatalog,
    refreshPlugins,
    refreshTradingTasks,
    refreshTrade,
  };
}
export type TradeCatalogs = ReturnType<typeof useTradeCatalogs>;
