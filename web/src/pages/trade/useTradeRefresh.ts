import type { TradeSession } from "./useTradeSession";
import type { TradeLayout } from "./useTradeLayout";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeAccountData } from "./useTradeAccountData";
import { useEffect } from "react";
import {
  listVenueAccounts,
  listWallets,
  fetchMainnetLiveStatus,
} from "../../wallets";
import { fetchIntelEvents } from "../../news";
import { DATA_PLUGINS_CHANGED_EVENT } from "../../data-plugins";
import { listLabScripts } from "../../quantlab-desk";
import { type EventTrigger } from "../../automation";
import {
  fetchCustomFeeds,
  fetchDrawings,
  formatMarketPrice,
  symbolOverlayKey,
  type ChartDrawing,
} from "../../market-data";
export function useTradeRefresh(
  session: TradeSession,
  tradeLayout: TradeLayout,
  catalogs: TradeCatalogs,
  tradeAccountData: TradeAccountData,
) {
  useEffect(() => {
    void catalogs.refreshPlugins();
    const onPluginsChanged = () => {
      void catalogs.refreshPlugins();
      void catalogs.refreshTrade();
    };
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    return () =>
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
  }, [catalogs.refreshPlugins, catalogs.refreshTrade]);

  useEffect(() => {
    if (session.core.mode !== "ready") {
      session.setLabScripts([]);
      session.setTrade(null);
      session.setCustomFeeds([]);
      return;
    }
    let cancelled = false;
    void listLabScripts(session.core)
      .then((res) => {
        if (cancelled) return;
        const nextScripts = res.scripts ?? [];
        session.setLabScripts(nextScripts);
        if (nextScripts.length === 0) return;
        const valid = new Set(nextScripts.map((s) => s.id));
        tradeLayout.setConfig((prev) => {
          let changed = false;
          const nextTiles = prev.tiles.map((tile) => {
            const nextScriptId =
              tile.scriptId && !valid.has(tile.scriptId)
                ? undefined
                : tile.scriptId;
            const nextIndicators = tile.indicators?.filter((ind) =>
              valid.has(ind.scriptId),
            );
            const scriptRemoved = nextScriptId !== tile.scriptId;
            const indicatorsRemoved =
              nextIndicators && tile.indicators
                ? nextIndicators.length !== tile.indicators.length
                : false;
            if (!scriptRemoved && !indicatorsRemoved) return tile;
            changed = true;
            return {
              ...tile,
              scriptId: nextScriptId,
              indicators: nextIndicators,
            };
          });
          return changed ? { ...prev, tiles: nextTiles } : prev;
        });
        session.setBacktestOverlay((prev) =>
          prev?.scriptId && !valid.has(prev.scriptId) ? null : prev,
        );
      })
      .catch(() => {});
    void listWallets(session.core)
      .then((res) => {
        if (!cancelled) {
          session.setPasskeyEnabled(Boolean(res.security?.passkeyEnabled));
          session.setSolanaWallets(res.wallets ?? []);
        }
      })
      .catch(() => {});
    void listVenueAccounts(session.core)
      .then((res) => {
        if (!cancelled) {
          session.setVenueAccounts(
            (res.accounts ?? []).filter((a) => {
              const v = a.venue.toLowerCase();
              return v === "hyperliquid" || v === "lighter";
            }),
          );
        }
      })
      .catch(() => {});
    const loadMainnetStatus = () => {
      void fetchMainnetLiveStatus(session.core)
        .then((res) => {
          if (!cancelled) {
            session.setMainnetLiveEnabled(Boolean(res.mainnetLiveEnabled));
            session.setMainnetLiveForbidden(Boolean(res.mainnetLiveForbidden));
          }
        })
        .catch(() => {});
    };
    loadMainnetStatus();
    window.addEventListener("fased:mainnet-live-changed", loadMainnetStatus);
    void catalogs.refreshTrade();
    void catalogs.refreshTradingTasks();
    void fetchCustomFeeds(session.core)
      .then((feeds) => {
        if (!cancelled) session.setCustomFeeds(feeds ?? []);
      })
      .catch(() => {});
    void fetchDrawings(session.core)
      .then((serverDrawings) => {
        if (cancelled) return;
        tradeLayout.setConfig((prev) => {
          const grouped: Record<string, ChartDrawing[]> = {};
          const serverIds = new Set<string>();
          for (const d of serverDrawings) {
            serverIds.add(d.id);
            const ovKey = symbolOverlayKey(
              d.venue || "hyperliquid",
              d.symbol || "BTC",
            );
            grouped[ovKey] = [...(grouped[ovKey] ?? []), d].slice(-32);
          }
          const merged: Record<string, ChartDrawing[]> = { ...grouped };
          for (const [k, list] of Object.entries(prev.drawingsBySymbol ?? {})) {
            const localOnly = list.filter(
              (d) => !serverIds.has(d.id) && d.venue === undefined,
            );
            if (localOnly.length > 0) {
              merged[k] = [...localOnly, ...(merged[k] ?? [])].slice(-32);
            }
          }
          if (
            JSON.stringify(prev.drawingsBySymbol ?? {}) ===
            JSON.stringify(merged)
          )
            return prev;
          return { ...prev, drawingsBySymbol: merged };
        });
      })
      .catch(() => {});
    return () => {
      cancelled = true;
      window.removeEventListener(
        "fased:mainnet-live-changed",
        loadMainnetStatus,
      );
    };
  }, [
    session.core.mode,
    session.core.request,
    catalogs.refreshTrade,
    session.refreshNonce,
  ]);

  useEffect(() => {
    if (!session.streamClient || session.core.mode !== "ready") return;
    let timer: number | undefined;
    const triggerTradeRefresh = () => {
      if (timer !== undefined) window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        timer = undefined;
        void catalogs.refreshTrade();
        void catalogs.refreshTradingTasks();
        if (session.selectedVenueAccount?.id) {
          void tradeAccountData.refreshVenueAccountState(
            session.selectedVenueAccount.id,
          );
        }
      }, 150);
    };
    const unsubTasks = session.streamClient.subscribe("tasks", () => {
      void catalogs.refreshTradingTasks();
    });
    const unsubAuto = session.streamClient.subscribe("automation", (msg) => {
      void catalogs.refreshTradingTasks();
      const payload = msg.payload as
        { type?: string; trigger?: EventTrigger } | undefined;
      if (!payload?.trigger) return;
      const tr = payload.trigger;
      const linkedDrawId =
        tr.condition?.drawingId ||
        (tr.id.startsWith("alert-") ? tr.id.slice(6) : "");
      if (payload.type === "trigger_deleted") {
        if (!linkedDrawId) return;
        tradeLayout.setConfig((prev) => {
          const curMap = prev.drawingsBySymbol ?? {};
          let changed = false;
          const nextMap: Record<string, ChartDrawing[]> = {};
          for (const [k, list] of Object.entries(curMap)) {
            const filtered = list.filter((d) => d.id !== linkedDrawId);
            if (filtered.length !== list.length) changed = true;
            if (filtered.length > 0) nextMap[k] = filtered;
          }
          if (!changed) return prev;
          return {
            ...prev,
            drawingsBySymbol: nextMap,
            tiles: prev.tiles.map((item) => ({
              ...item,
              drawings: item.drawings.filter((d) => d.id !== linkedDrawId),
            })),
          };
        });
        return;
      }
      if (
        (payload.type === "trigger_updated" ||
          payload.type === "trigger_fired") &&
        tr.kind === "price" &&
        linkedDrawId &&
        tr.condition?.venue &&
        tr.condition?.symbol &&
        typeof tr.condition.threshold === "number" &&
        tr.condition.threshold > 0
      ) {
        const ovKey = symbolOverlayKey(tr.condition.venue, tr.condition.symbol);
        const price = tr.condition.threshold;
        const label = tr.enabled
          ? `ALERT ${formatMarketPrice(price)}`
          : `FIRED ${formatMarketPrice(price)}`;
        tradeLayout.setConfig((prev) => {
          const curMap = prev.drawingsBySymbol ?? {};
          const list = curMap[ovKey] ?? [];
          const exists = list.some((d) => d.id === linkedDrawId);
          const nextList = exists
            ? list.map((d) =>
                d.id === linkedDrawId
                  ? { ...d, p1: { ...d.p1, price }, label }
                  : d,
              )
            : [
                ...list,
                {
                  id: linkedDrawId,
                  venue: tr.condition.venue,
                  symbol: tr.condition.symbol,
                  interval: tr.condition.interval || "1h",
                  kind: "alert_line" as const,
                  p1: { time: Math.floor(Date.now() / 1000), price },
                  label,
                },
              ].slice(-32);
          return {
            ...prev,
            drawingsBySymbol: { ...curMap, [ovKey]: nextList },
          };
        });
      }
    });
    const onVis = () => {
      if (document.hidden) {
        session.hiddenAtRef.current = Date.now();
        return;
      }
      const wasHiddenLong =
        session.hiddenAtRef.current !== null &&
        Date.now() - session.hiddenAtRef.current > 30_000;
      session.hiddenAtRef.current = null;
      if (wasHiddenLong) {
        triggerTradeRefresh();
      }
    };
    document.addEventListener("visibilitychange", onVis);
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVis);
      unsubTasks();
      unsubAuto();
    };
  }, [
    session.streamClient,
    session.core.mode,
    catalogs.refreshTrade,
    catalogs.refreshTradingTasks,
    tradeAccountData.refreshVenueAccountState,
    session.selectedVenueAccount?.id,
  ]);

  useEffect(() => {
    if (session.core.mode !== "ready" || !session.showEvents) return;
    let cancelled = false;
    let intelEpoch = 0;
    const loadIntel = () => {
      const epoch = ++intelEpoch;
      void fetchIntelEvents(session.core, { limit: 40 })
        .then((res) => {
          if (!cancelled && epoch === intelEpoch) {
            session.setIntelEvents(res.events ?? []);
          }
        })
        .catch(() => {});
    };
    loadIntel();
    let timer: number | undefined;
    const unsub = session.streamClient?.subscribe("intel", (frame) => {
      if (typeof document !== "undefined" && document.hidden) {
        session.intelDirtyRef.current = true;
        return;
      }
      if (
        frame.event === "event" ||
        frame.event === "sync_complete" ||
        frame.event === "prediction"
      ) {
        if (timer !== undefined) window.clearTimeout(timer);
        timer = window.setTimeout(() => {
          timer = undefined;
          loadIntel();
        }, 400);
      }
    });
    const onVis = () => {
      if (!document.hidden && session.intelDirtyRef.current) {
        session.intelDirtyRef.current = false;
        loadIntel();
      }
    };
    document.addEventListener("visibilitychange", onVis);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVis);
      unsub?.();
    };
  }, [
    session.core.mode,
    session.core.request,
    session.showEvents,
    session.streamClient,
  ]);
}
