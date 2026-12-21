import { observeVisiblePane } from "../../stream-store";
import type { NewsSession } from "./useNewsSession";
import { useCallback, useEffect, useRef } from "react";
import {
  DATA_PLUGINS_CHANGED_EVENT,
  fetchDataPlugins,
} from "../../data-plugins";
import {
  fetchIntelMap,
  fetchIntelPulse,
  fetchIntelStories,
  fetchPredictions,
  fetchTriageConfig,
  type IntelEvent,
  type PredictionMarket,
} from "../../news";
import { playSquawkChime } from "../../components/news/NewsMarketTape";
export function useNewsFeed(session: NewsSession) {
  const loadMapAndPlugins = useCallback(async () => {
    if (session.reqCore.mode !== "ready") return;
    const epoch = ++session.mapReqRef.current;
    session.setError("");
    session.setBusy(true);
    try {
      const [mapRes, plugRes, pulseRes, storiesRes] = await Promise.all([
        fetchIntelMap(session.reqCore, {
          category: session.singleCategoryParam,
          hours: session.hours,
          lang: session.langFilter,
          translateLang: session.effectiveTranslateLang,
        }),
        fetchDataPlugins(session.reqCore),
        fetchIntelPulse(session.reqCore, {
          hours: Math.min(168, Math.max(1, session.hours)),
          category: session.singleCategoryParam,
        }).catch(() => null),
        fetchIntelStories(session.reqCore, {
          category: session.singleCategoryParam,
          hours: session.hours,
          lang: session.langFilter,
          translateLang: session.effectiveTranslateLang,
          limit: 200,
        }).catch(() => null),
      ]);
      if (!session.mountedRef.current || epoch !== session.mapReqRef.current)
        return;
      session.setMapSummary(mapRes);
      if (pulseRes) session.setPulseSnapshot(pulseRes);
      if (storiesRes?.analyses) {
        session.setAnalysesByStory((prev) => ({
          ...prev,
          ...storiesRes.analyses,
        }));
      }
      const count =
        (plugRes.summary?.activeNews ?? 0) +
        (plugRes.summary?.activePredictions ?? 0);
      session.setActiveFeedCount(count);
    } catch (err) {
      if (!session.mountedRef.current || epoch !== session.mapReqRef.current)
        return;
      session.setError(
        err instanceof Error ? err.message : session.t("Failed to load news"),
      );
    } finally {
      if (session.mountedRef.current && epoch === session.mapReqRef.current) {
        session.setBusy(false);
      }
    }
  }, [
    session.reqCore,
    session.singleCategoryParam,
    session.hours,
    session.langFilter,
    session.effectiveTranslateLang,
    session.t,
  ]);

  useEffect(() => {
    if (session.reqCore.mode !== "ready") return;
    let cancelled = false;
    const loadCfg = () => {
      void fetchTriageConfig(session.reqCore)
        .then((cfg) => {
          if (!cancelled) session.setTriageCfg(cfg);
        })
        .catch(() => {});
    };
    loadCfg();
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, loadCfg);
    return () => {
      cancelled = true;
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, loadCfg);
    };
  }, [session.reqCore]);

  const loadPredictions = useCallback(async () => {
    if (session.reqCore.mode !== "ready") return;
    const epoch = ++session.predReqRef.current;
    session.setError("");
    try {
      const predRes = await fetchPredictions(session.reqCore, {
        category: session.singleCategoryParam,
        q: session.debouncedQuery,
        limit: 60,
      });
      if (!session.mountedRef.current || epoch !== session.predReqRef.current)
        return;
      session.setPredictions(predRes);
    } catch (err) {
      if (!session.mountedRef.current || epoch !== session.predReqRef.current)
        return;
      session.setError(
        err instanceof Error ? err.message : session.t("Failed to load news"),
      );
    }
  }, [
    session.reqCore,
    session.singleCategoryParam,
    session.debouncedQuery,
    session.t,
  ]);

  const loadAll = useCallback(async () => {
    await Promise.all([loadMapAndPlugins(), loadPredictions()]);
  }, [loadMapAndPlugins, loadPredictions]);

  const loadAllRef = useRef(loadAll);
  loadAllRef.current = loadAll;

  useEffect(() => {
    void loadMapAndPlugins();
  }, [loadMapAndPlugins]);

  useEffect(() => {
    void loadPredictions();
  }, [loadPredictions]);

  useEffect(() => {
    const onPluginsChanged = () => void loadAllRef.current();
    const onManualRefresh = () => void loadAllRef.current();
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    window.addEventListener("fased:workspace-refresh", onManualRefresh);
    return () => {
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
      window.removeEventListener("fased:workspace-refresh", onManualRefresh);
    };
  }, []);

  useEffect(() => {
    if (!session.streamClient || session.reqCore.mode !== "ready") return;
    const client = session.streamClient;
    return observeVisiblePane((resumed) => {
      let active = true;
      if (resumed) void loadAllRef.current();
      let reloadTimer: number | undefined;
      const scheduleReload = (immediate = false) => {
        if (immediate) {
          if (reloadTimer !== undefined) {
            window.clearTimeout(reloadTimer);
            reloadTimer = undefined;
          }
          void loadAllRef.current();
          return;
        }
        if (reloadTimer !== undefined) return;
        reloadTimer = window.setTimeout(() => {
          reloadTimer = undefined;
          void loadAllRef.current();
        }, 3000);
      };
      const unsub = client.subscribe("intel", (frame) => {
        if (!active) return;
        if (frame.event === "sync_complete") {
          scheduleReload(true);
        } else if (frame.event === "prediction") {
          const incoming = (
            frame.payload as
              | {
                  prediction?: {
                    id?: string;
                    yesProb?: number;
                    noProb?: number;
                    change24h?: number;
                    updatedAt?: number;
                  };
                }
              | undefined
          )?.prediction;
          if (incoming?.id && typeof incoming.yesProb === "number") {
            session.setPredictions((prev) => {
              if (!prev) return prev;
              const idx = prev.markets.findIndex((m) => m.id === incoming.id);
              if (idx < 0) return prev;
              const nextMarkets = prev.markets.slice();
              nextMarkets[idx] = {
                ...nextMarkets[idx],
                yesProb: incoming.yesProb!,
                noProb:
                  typeof incoming.noProb === "number"
                    ? incoming.noProb
                    : Math.max(0, Math.min(1, 1 - incoming.yesProb!)),
                change24h:
                  typeof incoming.change24h === "number"
                    ? incoming.change24h
                    : nextMarkets[idx].change24h,
                updatedAt:
                  typeof incoming.updatedAt === "number"
                    ? incoming.updatedAt
                    : nextMarkets[idx].updatedAt,
              };
              return { ...prev, markets: nextMarkets };
            });
          }
        } else if (frame.event === "event" || frame.event === "odds_shift") {
          // Incrementally merge pushed SSE event & prediction payloads into React state
          // without triggering a full 5-endpoint REST refetch on every headline.
          const payload = frame.payload as
            | {
                event?: IntelEvent;
                prediction?: PredictionMarket;
              }
            | undefined;
          let merged = false;
          if (payload?.event?.id) {
            const incomingEv = payload.event;
            let isBrandNew = false;
            session.setMapSummary((prev) => {
              if (!prev) return prev;
              const prevEvents = prev.events ?? [];
              const idx = prevEvents.findIndex((e) => e.id === incomingEv.id);
              let nextEvents: IntelEvent[];
              if (idx >= 0) {
                nextEvents = prevEvents.slice();
                nextEvents[idx] = { ...nextEvents[idx], ...incomingEv };
              } else {
                isBrandNew = true;
                nextEvents = [incomingEv, ...prevEvents].slice(0, 400);
              }
              return { ...prev, events: nextEvents };
            });
            if (
              isBrandNew &&
              session.squawkEnabledRef.current &&
              (incomingEv.lane === "fast" ||
                incomingEv.urgency >= 0.7 ||
                (incomingEv.importance ?? 0) >= 70)
            ) {
              playSquawkChime();
            }
            merged = true;
          }
          if (payload?.prediction?.id) {
            const incomingPred = payload.prediction;
            session.setPredictions((prev) => {
              if (!prev) return prev;
              const idx = prev.markets.findIndex(
                (m) => m.id === incomingPred.id,
              );
              if (idx < 0) return prev;
              const nextMarkets = prev.markets.slice();
              nextMarkets[idx] = { ...nextMarkets[idx], ...incomingPred };
              return { ...prev, markets: nextMarkets };
            });
            merged = true;
          }
          if (!merged) {
            scheduleReload(false);
          }
        } else if (frame.event === "analysis") {
          scheduleReload(false);
        }
      });
      return () => {
        if (reloadTimer !== undefined) window.clearTimeout(reloadTimer);
        active = false;
        unsub();
      };
    });
  }, [session.streamClient, session.reqCore.mode]);

  const rawEvents = session.mapSummary?.events ?? [];

  return { loadAll, rawEvents };
}
export type NewsFeed = ReturnType<typeof useNewsFeed>;
