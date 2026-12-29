import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import type { TradeCatalogs } from "./useTradeCatalogs";
import { useCallback, useEffect, useRef } from "react";
import {
  BASE58_MINT_RE,
  fetchVenueAccountBalance,
  fetchVenueAccountFills,
  fetchVenueAccountFunding,
  fetchVenueAccountOpenOrders,
  fetchVenueAccountOrderHistory,
  fetchVenueAccountPositions,
  fetchVenueAccountSpotBalances,
  fetchVenueAccountSubAccounts,
  fetchVenueAccountTwapSliceFills,
  fetchVenueAccountTwapStates,
  fetchWalletBalance,
  fetchWalletSolanaPnL,
  listWalletActivity,
  type HyperliquidTwapState,
} from "../../wallets";
import { SOL_NATIVE_MINT } from "../../market-data";
import type { BottomDockTab } from "../../components/trade/PositionsWidget";
import {
  saveRightDockState,
  type RightDockTab,
} from "../../components/trade/pr5c2-helpers";
export function useTradeAccountData(
  session: TradeSession,
  tradeLayout: TradeLayout,
  catalogs: TradeCatalogs,
) {
  // Load live balance, confirmed cost basis PnL, and swap activity ledger when a Solana wallet is selected in #trade.
  useEffect(() => {
    if (
      session.core.mode !== "ready" ||
      !session.selectedAccountId.startsWith("@wallet:")
    ) {
      session.setSolanaBalance(null);
      session.setSolanaPnL(null);
      session.setSolanaFills([]);
      return;
    }
    const wid = session.selectedAccountId.slice("@wallet:".length);
    if (!wid || wid === "all") {
      session.setSolanaBalance(null);
      session.setSolanaPnL(null);
      session.setSolanaFills([]);
      return;
    }
    let cancelled = false;
    void Promise.allSettled([
      fetchWalletBalance(session.core, wid),
      fetchWalletSolanaPnL(session.core, wid),
      listWalletActivity(session.core, wid),
    ]).then(([balRes, pnlRes, actRes]) => {
      if (cancelled) return;
      const bal = balRes.status === "fulfilled" ? balRes.value : null;
      session.setSolanaBalance(bal);
      session.setSolanaPnL(pnlRes.status === "fulfilled" ? pnlRes.value : null);
      if (actRes.status === "fulfilled") {
        const reviewById = new Map(
          (actRes.value.reviews ?? []).map((r) => [r.id, r]),
        );
        const fills = (actRes.value.ledger ?? [])
          .filter(
            (e) =>
              e.operation.toLowerCase().includes("swap") &&
              (e.state === "confirmed" || e.state === "broadcast"),
          )
          .slice(0, 50)
          .map((e) => {
            const rev = reviewById.get(e.reviewId);
            const feeLamports = Number(rev?.estimatedFeeLamports || 0);
            const solPrice = Number(bal?.solPriceUsd || 0);
            const feeUsd =
              feeLamports > 0 && solPrice > 0
                ? (feeLamports / 1e9) * solPrice
                : 0;
            return {
              id: e.id,
              time: e.createdAt,
              symbol: rev?.symbol || e.asset || "SOL",
              mint:
                rev?.mint ||
                (BASE58_MINT_RE.test(e.asset) ? e.asset : undefined),
              side: "SWAP",
              amountHuman: rev?.amountHuman || e.amountRaw,
              feeUsd,
              status: e.state,
              txSignature: e.txSignature,
            };
          });
        session.setSolanaFills(fills);
      } else {
        session.setSolanaFills([]);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [
    session.core.mode,
    session.core.request,
    session.selectedAccountId,
    session.swapMarkerRefreshNonce,
  ]);

  const refreshVenueAccountState = useCallback(
    async (acctId: string, vaultOverride?: string) => {
      if (session.core.mode !== "ready" || !acctId) return;
      const epoch = ++session.venueAcctReqRef.current;
      const vault =
        vaultOverride !== undefined ? vaultOverride : session.activeHlVault;
      try {
        const [posRes, ordRes, spotRes, balRes] = await Promise.all([
          fetchVenueAccountPositions(session.core, acctId, vault || undefined),
          fetchVenueAccountOpenOrders(session.core, acctId, vault || undefined),
          fetchVenueAccountSpotBalances(
            session.core,
            acctId,
            vault || undefined,
          ).catch(() => ({ balances: [], count: 0 })),
          fetchVenueAccountBalance(
            session.core,
            acctId,
            vault || undefined,
          ).catch(() => null),
        ]);
        if (
          !session.mountedRef.current ||
          epoch !== session.venueAcctReqRef.current
        )
          return;
        session.setVenuePositions(posRes.positions ?? []);
        session.setVenueOrders(ordRes.orders ?? []);
        session.setHlSpotBalances(spotRes.balances ?? []);
        if (balRes?.account) {
          session.setVenueAccounts((prev) =>
            prev.map((a) => (a.id === acctId ? balRes.account : a)),
          );
        }
      } catch {
        if (
          !session.mountedRef.current ||
          epoch !== session.venueAcctReqRef.current
        )
          return;
        session.setVenuePositions([]);
        session.setVenueOrders([]);
        session.setHlSpotBalances([]);
      }
    },
    [session.core.mode, session.core.request, session.activeHlVault],
  );

  useEffect(() => {
    session.setHlSubAccounts([]);
    if (
      session.core.mode !== "ready" ||
      !session.selectedVenueAccount ||
      session.selectedVenueAccount.accountType !== "hyperliquid_api"
    ) {
      return;
    }
    let cancelled = false;
    void fetchVenueAccountSubAccounts(
      session.core,
      session.selectedVenueAccount.id,
    )
      .then((res) => {
        if (!cancelled) session.setHlSubAccounts(res.subaccounts ?? []);
      })
      .catch(() => {
        if (!cancelled) session.setHlSubAccounts([]);
      });
    return () => {
      cancelled = true;
    };
  }, [
    session.core.mode,
    session.core.request,
    session.selectedVenueAccount?.id,
  ]);

  // Sync active chart venue and fetch live positions/orders when selecting a connected venue or Solana wallet.
  useEffect(() => {
    if (session.selectedAccountId.startsWith("@wallet:")) {
      session.setVenuePositions([]);
      session.setVenueOrders([]);
      session.setHlSpotBalances([]);
      session.setVenueFills([]);
      session.setVenueFunding([]);
      session.setVenueTwapFills([]);
      tradeLayout.setConfig((prev) => ({
        ...prev,
        tiles: prev.tiles.map((tile) => {
          if (tile.id !== prev.activeTileId || tile.venue === "solana") {
            return tile;
          }
          const isValidSol =
            tile.symbol.trim().toUpperCase() === "SOL" ||
            BASE58_MINT_RE.test(tile.symbol.trim());
          return {
            ...tile,
            venue: "solana",
            symbol: isValidSol ? tile.symbol : SOL_NATIVE_MINT,
            label: isValidSol ? tile.label || tile.symbol : "SOL",
            coinId: undefined,
            pool: undefined,
          };
        }),
      }));
      return;
    }
    if (!session.selectedVenueAccount) {
      session.setVenuePositions([]);
      session.setVenueOrders([]);
      session.setVenueOrderHistory([]);
      session.setHlSpotBalances([]);
      session.setVenueFills([]);
      session.setVenueFunding([]);
      session.setVenueTwapFills([]);
      return;
    }
    const v = session.selectedVenueAccount.venue.toLowerCase();
    tradeLayout.setConfig((prev) => ({
      ...prev,
      tiles: prev.tiles.map((tile) => {
        if (tile.id !== prev.activeTileId || tile.venue === v) return tile;
        const isBase58 = BASE58_MINT_RE.test(tile.symbol.trim());
        return {
          ...tile,
          venue: v,
          symbol: isBase58 ? "BTC" : tile.symbol,
          label: isBase58 ? "BTC" : tile.label,
          priceMode: undefined,
          pool: undefined,
        };
      }),
    }));
    void refreshVenueAccountState(
      session.selectedVenueAccount.id,
      session.activeHlVault,
    );
  }, [
    session.selectedAccountId,
    session.selectedVenueAccount?.id,
    session.selectedVenueAccount?.venue,
    session.activeHlVault,
    refreshVenueAccountState,
  ]);

  // When switching into a Hyperliquid Testnet or Lighter Testnet API wallet,
  // automatically align the active chart tile's venue so Testnet tickers & feeds match.
  const prevAccountIdForVenueRef = useRef<string>(session.selectedAccountId);
  useEffect(() => {
    const prevAcct = prevAccountIdForVenueRef.current;
    prevAccountIdForVenueRef.current = session.selectedAccountId;
    if (!prevAcct || prevAcct === session.selectedAccountId) return;
    if (
      !session.selectedVenueAccount ||
      session.selectedVenueAccount.network?.trim().toLowerCase() !== "testnet"
    ) {
      return;
    }
    const targetVenue = session.selectedVenueAccount.venue
      ?.trim()
      .toLowerCase();
    if (targetVenue !== "hyperliquid" && targetVenue !== "lighter") return;
    tradeLayout.setConfig((prev) => {
      const tile =
        prev.tiles.find((tItem) => tItem.id === prev.activeTileId) ??
        prev.tiles[0];
      if (!tile || tile.venue.trim().toLowerCase() === targetVenue) return prev;
      const cleanSym =
        tile.venue.trim().toLowerCase() === "solana" ||
        tile.symbol.includes(":") ||
        tile.symbol.length > 16
          ? "BTC"
          : tile.symbol.replace(/-USD(C|T)?$/i, "").toUpperCase() || "BTC";
      return {
        ...prev,
        tiles: prev.tiles.map((tItem) =>
          tItem.id === tile.id
            ? {
                ...tItem,
                venue: targetVenue,
                symbol: cleanSym,
                coinId: undefined,
                label: cleanSym,
                pool: undefined,
                priceMode: undefined,
              }
            : tItem,
        ),
      };
    });
  }, [session.selectedAccountId, session.selectedVenueAccount]);

  useEffect(() => {
    saveRightDockState(session.rightDock);
  }, [session.rightDock]);

  useEffect(() => {
    if (session.route === "trade/intel") {
      session.setRightDock({ tab: "intel", open: true });
    }
  }, [session.route]);

  const openRightDockTab = useCallback((tab: RightDockTab) => {
    session.setRightDock({ tab, open: true });
  }, []);

  const toggleRightDockTab = useCallback((tab: RightDockTab) => {
    session.setRightDock((prev) =>
      prev.open && prev.tab === tab
        ? { ...prev, open: false }
        : { tab, open: true },
    );
  }, []);

  const refreshVenueHistoryTabs = useCallback(
    async (acctId: string, dockTab: BottomDockTab, vault?: string) => {
      if (session.core.mode !== "ready" || !acctId) return;
      try {
        if (dockTab === "history") {
          const res = await fetchVenueAccountOrderHistory(
            session.core,
            acctId,
            vault || undefined,
          );
          if (session.mountedRef.current) {
            session.setVenueOrderHistory(res.orders ?? []);
            if (res.orders?.length) void catalogs.refreshTrade();
          }
        } else if (dockTab === "fills") {
          const res = await fetchVenueAccountFills(
            session.core,
            acctId,
            vault || undefined,
          );
          if (session.mountedRef.current)
            session.setVenueFills(res.fills ?? []);
        } else if (dockTab === "funding") {
          const res = await fetchVenueAccountFunding(
            session.core,
            acctId,
            vault || undefined,
          );
          if (session.mountedRef.current)
            session.setVenueFunding(res.funding ?? []);
        } else if (dockTab === "twap") {
          const [fillsRes, statesRes] = await Promise.all([
            fetchVenueAccountTwapSliceFills(
              session.core,
              acctId,
              vault || undefined,
            ),
            fetchVenueAccountTwapStates(
              session.core,
              acctId,
              vault || undefined,
            ).catch(() => ({ twaps: [] as HyperliquidTwapState[], count: 0 })),
          ]);
          if (session.mountedRef.current) {
            session.setVenueTwapFills(fillsRes.fills ?? []);
            if (statesRes.twaps.length > 0) {
              session.setVenueTwapStates(statesRes.twaps);
            }
          }
        }
      } catch {
        if (session.mountedRef.current && dockTab === "history")
          session.setTradeError("Order history unavailable. Retry shortly.");
      }
    },
    [session.core, catalogs.refreshTrade],
  );

  useEffect(() => {
    if (
      session.core.mode !== "ready" ||
      !session.selectedVenueAccount ||
      (session.activeBottomDockTab !== "history" &&
        session.activeBottomDockTab !== "fills" &&
        session.activeBottomDockTab !== "funding" &&
        session.activeBottomDockTab !== "twap")
    ) {
      return;
    }
    void refreshVenueHistoryTabs(
      session.selectedVenueAccount.id,
      session.activeBottomDockTab,
      session.activeHlVault,
    );
  }, [
    session.core.mode,
    session.selectedVenueAccount?.id,
    session.activeHlVault,
    session.activeBottomDockTab,
    refreshVenueHistoryTabs,
  ]);

  useEffect(() => {
    if (session.core.mode === "ready") {
      void catalogs.refreshHlCatalog();
    }
  }, [session.core.mode, session.hlNetwork, catalogs.refreshHlCatalog]);

  return {
    refreshVenueAccountState,
    openRightDockTab,
    toggleRightDockTab,
    refreshVenueHistoryTabs,
  };
}
export type TradeAccountData = ReturnType<typeof useTradeAccountData>;
