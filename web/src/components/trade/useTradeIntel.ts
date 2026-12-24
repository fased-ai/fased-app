import { useState, useEffect } from "react";
import { fetchPerpsMatrix, type PerpsMatrixSnapshot } from "../../market-data";
import {
  fetchIntelMap,
  fetchIntelPulse,
  fetchPredictions,
  type IntelEvent,
  type IntelMapSummary,
  type PulseSnapshot,
  type PredictionMarket,
} from "../../news";
import { usePaneWire } from "../terminal/usePaneWire";
import type { TradeBridgePaneKind } from "./TradeNewsBridgePane";
export function useTradeIntel(
  kind: TradeBridgePaneKind,
  intelEvents: IntelEvent[],
) {
  const { core, paneRef, visible, wireEvents } = usePaneWire(
    intelEvents,
    ["news_heatmap", "news_velocity", "news_matrix", "news_map"].includes(kind),
  );
  const [snapshot, setSnapshot] = useState<{
    client: typeof core;
    perpsMatrix?: PerpsMatrixSnapshot;
    pulse?: PulseSnapshot;
    mapSummary?: IntelMapSummary | null;
    predictions?: PredictionMarket[];
  }>();
  useEffect(() => {
    setSnapshot(undefined);
    if (!visible) return;
    const ctrl = new AbortController();
    const { signal } = ctrl;
    async function load() {
      if (kind === "news_matrix") {
        const matrix = await fetchPerpsMatrix(core, 24, signal);
        if (!signal.aborted) setSnapshot({ client: core, perpsMatrix: matrix });
      } else if (kind === "news_pulse") {
        const result = await fetchIntelPulse(core, { hours: 24 }, signal);
        if (!signal.aborted) setSnapshot({ client: core, pulse: result });
      } else if (kind === "news_map" || kind === "predictions") {
        const [ms, pr] = await Promise.all([
          kind === "news_map"
            ? fetchIntelMap(core, { hours: 48 }, signal)
            : null,
          fetchPredictions(
            core,
            {
              venue: "polymarket",
              limit: kind === "news_map" ? 24 : 30,
            },
            signal,
          ),
        ]);
        if (!signal.aborted) {
          setSnapshot({
            client: core,
            mapSummary: ms,
            predictions: pr.markets,
          });
        }
      }
    }
    void load().catch(() => {});
    return () => ctrl.abort();
  }, [core, visible, kind]);
  const current = visible && snapshot?.client === core ? snapshot : undefined;
  return {
    paneRef,
    wireEvents,
    perpsMatrix: current?.perpsMatrix ?? null,
    pulse: current?.pulse,
    mapSummary: current?.mapSummary ?? null,
    predictions: current?.predictions ?? [],
  };
}
