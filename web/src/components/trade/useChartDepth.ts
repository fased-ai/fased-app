import { useEffect, useMemo, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { type FasedStreamClient } from "../../stream-store";
import {
  fetchFootprint,
  fetchOrderbookHeatmap,
  fetchTPOProfile,
  venueDisplayName,
  type ChartTileConfig,
  type FootprintBar,
  type FootprintSeries,
  type OrderBookSnapshot,
  type TPOSessionProfile,
} from "../../market-data";
import { mergeBookSnapshotIntoHeatmap } from "./orderflow-primitives";

import {
  depthResult,
  recordingReadError,
  type DepthRead,
} from "./ChartDepthStatus";
import type { useChartSeries } from "./useChartSeries";
export function useChartDepth({
  tile,
  series,
  streamClient,
  effectiveActive,
  refreshNonce,
  isFootprint,
  showOnCandleFootprint,
  showHeatmap,
  showTPO,
}: {
  tile: ChartTileConfig;
  series: ReturnType<typeof useChartSeries>;
  streamClient?: FasedStreamClient;
  effectiveActive: boolean;
  refreshNonce: number;
  isFootprint: boolean;
  showOnCandleFootprint: boolean;
  showHeatmap: boolean;
  showTPO: boolean;
}) {
  const core = useCore();
  const { t } = useUI();
  const {
    streamVenue,
    streamSymbol,
    network,
    barSeconds,
    visibilityNonce,
    seriesKey,
    replay: { decisionTime },
  } = series;
  const { venue, symbol, interval } = tile;
  const enabled = effectiveActive && core.mode === "ready";
  const live = decisionTime == null;
  const depthKey = seriesKey + "|" + (decisionTime ?? "live");
  const [book, setBook] = useState<(DepthRead & { key: string }) | null>(null);
  const [flow, setFlow] = useState<{
    key: string;
    data: FootprintSeries;
  } | null>(null);
  const [failedFlow, setFailure] = useState<{
    key: string;
    label: string;
  } | null>(null);
  const footprint = flow?.key === depthKey ? flow.data : null;
  const failure =
    !footprint &&
    failedFlow?.key === depthKey &&
    (isFootprint || showOnCandleFootprint)
      ? t(failedFlow.label)
      : "";
  const depthRead =
    enabled && showHeatmap && !isFootprint && book?.key === depthKey
      ? book
      : null;
  const [tpoProfile, setTpoProfile] = useState<TPOSessionProfile | null>(null);
  const visibleFootprint = useMemo(() => {
    if (decisionTime == null)
      return footprint?.to == null ? (footprint?.bars ?? []) : [];
    if (
      footprint?.to !== decisionTime ||
      footprint.source !== "recorder-sqlite"
    )
      return [];
    return footprint.bars.filter(
      (b) =>
        b.time + barSeconds <= decisionTime &&
        (b.sourceKind === "ticks" || b.sourceKind === "partial_ticks"),
    );
  }, [footprint, decisionTime, barSeconds]);
  const visibleHeatmap = depthRead?.data?.slices.length ? depthRead.data : null;

  useEffect(() => {
    if (!enabled || !showHeatmap || isFootprint) {
      setBook(null);
      return;
    }
    const ac = new AbortController();
    let lastUpdate = 0;
    let received = false;
    setBook(null);
    void fetchOrderbookHeatmap(core, venue, streamSymbol, 48, ac.signal, {
      network,
      to: decisionTime ?? undefined,
    })
      .then((data) => {
        if (!ac.signal.aborted && !received)
          setBook({ key: depthKey, ...depthResult(data, decisionTime) });
      })
      .catch((err) => {
        if (!ac.signal.aborted && !received)
          setBook({
            key: depthKey,
            data: null,
            failure: recordingReadError(err, "depth"),
          });
      });
    const stop = live
      ? streamClient?.subscribe(
          `heatmap:${streamVenue}:${streamSymbol}`,
          (msg) => {
            const snap = msg.payload as OrderBookSnapshot | undefined;
            if (!snap || ac.signal.aborted) return;
            const gap = snap.source === "sequence-gap";
            const now = Date.now();
            if (
              !gap &&
              (!Array.isArray(snap.bids) ||
                !Array.isArray(snap.asks) ||
                now - lastUpdate < 1000)
            )
              return;
            lastUpdate = gap ? 0 : now;
            received = true;
            setBook((prev) => ({
              key: depthKey,
              data: mergeBookSnapshotIntoHeatmap(
                !gap && prev?.key === depthKey ? prev.data : null,
                snap,
                venue,
                symbol,
              ),
            }));
          },
        )
      : undefined;
    return () => {
      ac.abort();
      stop?.();
    };
  }, [
    enabled,
    showHeatmap,
    isFootprint,
    core.request,
    venue,
    symbol,
    streamSymbol,
    network,
    decisionTime,
    depthKey,
    live,
    streamClient,
    streamVenue,
  ]);

  useEffect(() => {
    setFlow(null);
    setFailure(null);
    if (!enabled || (!isFootprint && !showOnCandleFootprint)) return;
    const ac = new AbortController();
    void fetchFootprint(
      core,
      venue,
      streamSymbol,
      interval,
      isFootprint ? 24 : 36,
      ac.signal,
      { network, to: decisionTime ?? undefined },
    )
      .then((data) => {
        if (ac.signal.aborted) return;
        setFlow((prev) => {
          const bars =
            live && prev?.key === depthKey
              ? mergeFootprintBars(data.bars, prev.data.bars)
              : data.bars;
          return { key: depthKey, data: { ...data, bars } };
        });
      })
      .catch((err) => {
        if (!ac.signal.aborted)
          setFailure({
            key: depthKey,
            label: recordingReadError(err, "trades"),
          });
      });
    const stop = live
      ? streamClient?.subscribe(
          `footprint:${streamVenue}:${streamSymbol}:${interval}`,
          (msg) => {
            const bar = msg.payload as FootprintBar | undefined;
            if (!bar || !Number.isFinite(bar.time) || ac.signal.aborted) return;
            setFlow((prev) => {
              const data =
                prev?.key === depthKey
                  ? prev.data
                  : {
                      venue,
                      symbol,
                      interval,
                      stepSize: 0,
                      source: "stream",
                      updatedAt: Math.floor(Date.now() / 1000),
                      bars: [],
                    };
              return {
                key: depthKey,
                data: { ...data, bars: mergeFootprintBars(data.bars, [bar]) },
              };
            });
          },
        )
      : undefined;
    return () => {
      ac.abort();
      stop?.();
    };
  }, [
    enabled,
    isFootprint,
    showOnCandleFootprint,
    core.request,
    streamClient,
    network,
    decisionTime,
    refreshNonce,
    visibilityNonce,
    venue,
    symbol,
    interval,
    streamVenue,
    streamSymbol,
    depthKey,
    live,
  ]);

  useEffect(() => {
    setTpoProfile(null);
    if (!enabled || !showTPO || isFootprint || !live) return;
    const ac = new AbortController();
    void fetchTPOProfile(core, venue, streamSymbol, "30m", 48, ac.signal, {
      network,
    })
      .then((data) => {
        if (!ac.signal.aborted) setTpoProfile(data);
      })
      .catch(() => {});
    return () => ac.abort();
  }, [
    enabled,
    core.request,
    showTPO,
    isFootprint,
    live,
    venue,
    streamSymbol,
    network,
  ]);
  const loading = isFootprint && enabled && !footprint && !failure;
  return {
    footprint,
    visibleFootprint,
    visibleHeatmap,
    depthRead,
    tradeFailure: failure,
    tpoProfile: live ? tpoProfile : null,
    loading: isFootprint ? loading : series.loading,
    error: isFootprint ? failure : series.error,
    sourceLabel: isFootprint
      ? loading
        ? "loading"
        : footprint?.fixture
          ? t("Preview")
          : venueDisplayName(venue)
      : series.sourceLabel,
  };
}
function mergeFootprintBars(first: FootprintBar[], second: FootprintBar[]) {
  const byTime = new Map(first.map((b) => [b.time, b]));
  for (const b of second) byTime.set(b.time, b);
  return Array.from(byTime.values())
    .sort((a, b) => a.time - b.time)
    .slice(-48);
}
