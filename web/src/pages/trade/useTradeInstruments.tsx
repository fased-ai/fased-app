import type { ChartTiles } from "./useChartTiles";
import type { TradeSession } from "./useTradeSession";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeAccountData } from "./useTradeAccountData";
import { useCallback, useEffect, useMemo } from "react";
import {
  BASE58_MINT_RE,
  fetchSolanaTokenAudit,
  lookupSolanaTokenMeta,
  SOLANA_COMMON_TOKENS,
  type SolanaTokenMeta,
} from "../../wallets";
import { livePriceStore } from "../../live-price-store";
import {
  candleSeriesCache,
  clearInstrumentsCache,
  effectiveHyperliquidTileCoinId,
  fetchWatchlists,
  matchInstrumentSymbol,
  PRIMARY_CHART_INTERVALS,
} from "../../market-data";
export function useTradeInstruments(
  chartTiles: ChartTiles,
  session: TradeSession,
  catalogs: TradeCatalogs,
  tradeAccountData: TradeAccountData,
) {
  const killActive = Boolean(session.trade?.killSwitchActive);
  const activeInstrument = useMemo(() => {
    if (!chartTiles.activeTile) return null;
    const vLow = chartTiles.activeTile.venue.trim().toLowerCase();
    if (vLow === "hyperliquid") {
      const safeActiveCoinId = effectiveHyperliquidTileCoinId(
        chartTiles.activeTile,
      );
      return (
        session.hlInstruments.find((it) =>
          matchInstrumentSymbol(
            "hyperliquid",
            chartTiles.activeTile.symbol,
            it.symbol,
            safeActiveCoinId,
            it.coinId,
          ),
        ) ?? null
      );
    }
    if (vLow === "lighter") {
      return (
        session.lighterInstruments.find((it) =>
          matchInstrumentSymbol(
            "lighter",
            chartTiles.activeTile.symbol,
            it.symbol,
          ),
        ) ?? null
      );
    }
    return null;
  }, [
    chartTiles.activeTile,
    session.hlInstruments,
    session.lighterInstruments,
  ]);

  const activeSolanaMint = useMemo(() => {
    if (
      !chartTiles.activeTile ||
      chartTiles.activeTile.venue.trim().toLowerCase() !== "solana"
    ) {
      return "";
    }
    const clean = chartTiles.activeTile.symbol.trim();
    if (BASE58_MINT_RE.test(clean)) return clean;
    const base = clean.toUpperCase().replace(/[-/]?USD[TC]?$|[-/]?PERP$/i, "");
    return SOLANA_COMMON_TOKENS.find((tk) => tk.symbol === base)?.mint || "";
  }, [chartTiles.activeTile]);

  useEffect(() => {
    if (
      session.core.mode !== "ready" ||
      !activeSolanaMint ||
      session.solanaMetaByMint[activeSolanaMint]
    ) {
      return;
    }
    let alive = true;
    void lookupSolanaTokenMeta(session.core, [activeSolanaMint])
      .then((res) => {
        if (!alive) return;
        const hit = res.tokens?.[activeSolanaMint];
        if (hit) {
          session.setSolanaMetaByMint((prev) => ({
            ...prev,
            [activeSolanaMint]: hit,
          }));
          if (hit.priceUsd && hit.priceUsd > 0) {
            livePriceStore.updatePrice(
              "solana",
              activeSolanaMint,
              hit.priceUsd,
              {
                change24hPct: hit.change24hPct ?? undefined,
                source: "rest",
              },
            );
          }
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [activeSolanaMint, session.core, session.solanaMetaByMint]);

  const activeSolanaMeta: SolanaTokenMeta | null = useMemo(() => {
    if (!activeSolanaMint) return null;
    const cached = session.solanaMetaByMint[activeSolanaMint];
    const held = session.solanaBalance?.tokens?.find(
      (tk) => tk.mint === activeSolanaMint,
    );
    if (cached && held) {
      return {
        ...cached,
        logoUri: cached.logoUri || held.logoUri || "",
        priceUsd: cached.priceUsd ?? held.priceUsd,
        verified: cached.verified ?? held.verified,
        change24hPct: cached.change24hPct ?? held.change24hPct,
        freezeAuthorityDisabled:
          cached.freezeAuthorityDisabled ?? held.freezeAuthorityDisabled,
      };
    }
    if (cached) return cached;
    if (held) {
      return {
        mint: held.mint,
        symbol: held.symbol || "",
        name: held.name || held.symbol || "",
        decimals: held.decimals ?? 9,
        tokenProgram: "spl",
        logoUri: held.logoUri || "",
        priceUsd: held.priceUsd,
        change24hPct: held.change24hPct,
        verified: held.verified,
        freezeAuthorityDisabled: held.freezeAuthorityDisabled,
      };
    }
    return null;
  }, [
    activeSolanaMint,
    session.solanaBalance?.tokens,
    session.solanaMetaByMint,
  ]);

  const activeSolanaWalletId = session.selectedAccountId.startsWith("@wallet:")
    ? session.selectedAccountId.slice("@wallet:".length)
    : "all";

  useEffect(() => {
    if (
      session.core.mode !== "ready" ||
      !chartTiles.activeTile ||
      chartTiles.activeTile.venue.trim().toLowerCase() !== "solana" ||
      !activeSolanaMint
    ) {
      session.setActiveSolanaAudit(null);
      return;
    }
    let cancelled = false;
    const wid =
      activeSolanaWalletId && activeSolanaWalletId !== "all"
        ? activeSolanaWalletId
        : undefined;
    void fetchSolanaTokenAudit(session.core, activeSolanaMint, wid)
      .then((audit) => {
        if (!cancelled) session.setActiveSolanaAudit(audit);
      })
      .catch(() => {
        if (!cancelled) session.setActiveSolanaAudit(null);
      });
    return () => {
      cancelled = true;
    };
  }, [
    session.core.mode,
    session.core.request,
    chartTiles.activeTile?.venue,
    activeSolanaMint,
    activeSolanaWalletId,
  ]);

  const handleRefreshSolanaAudit = useCallback(async () => {
    if (session.core.mode !== "ready" || !activeSolanaMint) return;
    session.setSolanaAuditBusy(true);
    try {
      const wid =
        activeSolanaWalletId && activeSolanaWalletId !== "all"
          ? activeSolanaWalletId
          : undefined;
      const audit = await fetchSolanaTokenAudit(
        session.core,
        activeSolanaMint,
        wid,
        true,
      );
      session.setActiveSolanaAudit(audit);
    } catch {
      // non-fatal
    } finally {
      session.setSolanaAuditBusy(false);
    }
  }, [
    session.core.mode,
    session.core.request,
    activeSolanaMint,
    activeSolanaWalletId,
  ]);

  useEffect(() => {
    const onWorkspaceRefresh = () => {
      clearInstrumentsCache();
      if (chartTiles.activeTile) {
        candleSeriesCache.invalidatePrefix(
          `${chartTiles.activeTile.venue.trim().toLowerCase()}|`,
        );
      }
      session.setRefreshNonce((n) => n + 1);
      void catalogs.refreshHlCatalog(true);
      void catalogs.refreshTrade();
      if (session.selectedVenueAccount?.id) {
        void tradeAccountData.refreshVenueAccountState(
          session.selectedVenueAccount.id,
        );
      }
    };
    window.addEventListener("fased:workspace-refresh", onWorkspaceRefresh);
    return () =>
      window.removeEventListener("fased:workspace-refresh", onWorkspaceRefresh);
  }, [
    chartTiles.activeTile,
    catalogs.refreshHlCatalog,
    catalogs.refreshTrade,
    tradeAccountData.refreshVenueAccountState,
    session.selectedVenueAccount?.id,
  ]);

  useEffect(() => {
    if (session.preferences.shortcuts.trade === false) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (document.querySelector('[role="dialog"]')) return;
      const lower = e.key.toLowerCase();
      if (lower === "b" || lower === "s") {
        e.preventDefault();
        tradeAccountData.openRightDockTab("trade");
        session.setPrefillSide({
          side: lower === "b" ? "buy" : "sell",
          nonce: Date.now(),
        });
        session.qtyInputRef.current?.focus();
        return;
      }
      if (
        lower === "m" &&
        chartTiles.activeTile &&
        chartTiles.activeTile.venue.trim().toLowerCase() === "solana"
      ) {
        e.preventDefault();
        chartTiles.updateTile({
          ...chartTiles.activeTile,
          priceMode:
            chartTiles.activeTile.priceMode === "mcap" ? "price" : "mcap",
        });
        return;
      }
      if (/^[1-6]$/.test(e.key) && chartTiles.activeTile) {
        const iv = PRIMARY_CHART_INTERVALS[Number(e.key) - 1];
        if (iv) {
          e.preventDefault();
          chartTiles.updateTile({ ...chartTiles.activeTile, interval: iv });
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [chartTiles.activeTile, session.preferences.shortcuts.trade]);

  useEffect(() => {
    if (session.core.mode !== "ready") return;
    let active = true;
    const load = () => {
      fetchWatchlists(session.core)
        .then((res) => {
          if (active) session.setWatchlists(res);
        })
        .catch(() => {});
    };
    load();
    window.addEventListener("fased:watchlists-updated", load);
    return () => {
      active = false;
      window.removeEventListener("fased:watchlists-updated", load);
    };
  }, [session.core.mode, session.core.request]);

  return {
    killActive,
    activeInstrument,
    activeSolanaMeta,
    activeSolanaWalletId,
    handleRefreshSolanaAudit,
  };
}
export type TradeInstruments = ReturnType<typeof useTradeInstruments>;
