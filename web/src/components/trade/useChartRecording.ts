import { useEffect, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { useWorkspaceToast } from "../../workspace";
import {
  type ChartTileConfig,
  type RecorderStatus,
  type RecorderTarget,
  type MarketRequestClient,
} from "../../market-data";
import { observeVisiblePane } from "../../stream-store";

// Share only within one Core connection. A pending read must never replace a newer edit.
type RecorderView = {
  status?: RecorderStatus;
  pending?: Promise<RecorderStatus>;
  write?: Promise<RecorderStatus>;
  listeners: Set<(status: RecorderStatus) => void>;
};
const views = new WeakMap<MarketRequestClient["request"], RecorderView>();
function viewFor(client: MarketRequestClient) {
  let view = views.get(client.request);
  if (!view) {
    view = { listeners: new Set() };
    views.set(client.request, view);
  }
  return view;
}
export async function fetchRecorderStatus(
  client: MarketRequestClient,
): Promise<RecorderStatus> {
  if (client.mode !== "ready") {
    return {
      enabled: false,
      running: false,
      trackedSymbols: 0,
      partitionsCount: 0,
      diskUsageBytes: 0,
      totalTrades: 0,
      totalSnapshots: 0,
      totalDerivatives: 0,
      totalLiquidations: 0,
      config: {
        enabled: false,
        symbols: [],
        snapshotIntervalSec: 5,
        retentionDays: 14,
        maxDiskMb: 512,
        recordTrades: true,
        recordOrderbook: true,
        recordDerivatives: true,
        recordLiquidations: true,
      },
    };
  }

  const view = viewFor(client);
  if (view.write) return view.write;
  if (!view.pending) {
    const read = client
      .request<RecorderStatus>("market/recorder/status", "GET")
      .then((status) => {
        if (view.pending === read) view.status = status;
        return view.status ?? status;
      })
      .finally(() => {
        if (view.pending === read) view.pending = undefined;
      });
    view.pending = read;
  }
  return view.pending;
}
function matches(a: RecorderTarget, b: RecorderTarget) {
  const venue = b.venue.trim().toLowerCase();
  if (a.venue.trim().toLowerCase() !== venue) return false;
  const left = a.symbol.trim(),
    right = b.symbol.trim();
  return venue === "solana"
    ? left === right
    : left.toUpperCase() === right.toUpperCase();
}

// Tile controls submit a desired state. Re-read inside the lock, including after
// a lost reply, so a retry cannot toggle the target or drop another tile's edit.
export function setRecordingTarget(
  client: MarketRequestClient,
  target: RecorderTarget,
  enabled: boolean,
) {
  const view = viewFor(client);
  async function commit() {
    const current = await client.request<RecorderStatus>(
      "market/recorder/status",
      "GET",
    );
    const existing = current.config.symbols ?? [];
    const has = existing.some((item) => matches(item, target));
    if (enabled === Boolean(current.config.enabled && has)) return current;
    const symbols = enabled
      ? has
        ? existing
        : [...existing, target]
      : existing.filter((item) => !matches(item, target));
    return client.request<RecorderStatus>("market/recorder/config", "PUT", {
      ...current.config,
      enabled: symbols.length > 0,
      symbols,
    });
  }
  view.pending = undefined;
  const run = () =>
    typeof navigator !== "undefined" && navigator.locks
      ? navigator.locks.request("fased.recorder.config", commit)
      : commit();
  const result = (view.write ?? Promise.resolve())
    .then(run, run)
    .then((status) => {
      view.status = status;
      for (const publish of view.listeners) publish(status);
      return status;
    })
    .finally(() => {
      if (view.write === result) view.write = undefined;
    });
  view.write = result;
  return result;
}
export function useChartRecording(
  tile: Pick<ChartTileConfig, "venue" | "symbol">,
  baseAsset: string,
) {
  const core = useCore();
  const { t } = useUI();
  const { setToast } = useWorkspaceToast();
  const [recorder, setRecorder] = useState<RecorderStatus | null>(null);
  const [recorderBusy, setRecorderBusy] = useState(false);
  useEffect(() => {
    setRecorder(null);
    if (core.mode !== "ready") return;
    return observeVisiblePane(() => {
      const view = viewFor(core);
      const publish = (status: RecorderStatus) => setRecorder(status);
      view.listeners.add(publish);
      void fetchRecorderStatus(core)
        .then((status) => {
          if (view.listeners.has(publish) && view.status === status)
            publish(status);
        })
        .catch(() => {});
      return () => {
        view.listeners.delete(publish);
      };
    });
  }, [core.mode, core.request]);
  const target = {
    venue: tile.venue.trim().toLowerCase(),
    symbol: tile.symbol.trim(),
    base: baseAsset,
  };
  const isTileRecorded = Boolean(
    recorder?.config.enabled &&
    recorder.config.symbols?.some((s) => matches(s, target)),
  );
  async function toggleTileRecording() {
    if (core.mode !== "ready" || recorderBusy) return;
    setRecorderBusy(true);
    try {
      await setRecordingTarget(core, target, !isTileRecorded);
    } catch {
      setToast(t("Update failed"));
    } finally {
      setRecorderBusy(false);
    }
  }
  return { recorder, recorderBusy, isTileRecorded, toggleTileRecording };
}
