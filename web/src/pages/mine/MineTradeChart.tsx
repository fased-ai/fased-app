import { Dialog } from "../../components/shared";
import { useEffect, useMemo, useRef, useState } from "react";
import { HistoricalUploadModal } from "../../components/trade/HistoricalUploadModal";
import { miningOverlay } from "./mine-chart-overlay";
import { chartBarsForInterval, miningSourceInterval } from "./mine-chart-bars";
import { ChartTile } from "../../components/trade/ChartTile";
import {
  candleSeriesCache,
  createTile,
  parseTradeWorkspaceConfig,
  symbolOverlayKey,
  type ChartDrawing,
  type ChartTileConfig,
} from "../../market-data";
import {
  getActiveWorkspace,
  loadTradeWorkspaceStore,
} from "../../trade-workspaces";
import { listLabScripts, type LabScript } from "../../quantlab-desk";
import {
  fetchIntelEvents,
  setNewsFocusEvent,
  type IntelEvent,
} from "../../news";
import { useWorkspace } from "../../workspace";
import type { RoundTelemetry } from "../../wen-mining";
import type { MineMarketChartProps } from "./MineMarketChart";
import "../TradeWorkspace.css";
import "../../components/trade/TradeFreeformDock.css";
import "./MineTradeChart.css";

// Seed from Trade's BTC chart, then keep changes and previews local to this Mine pane.
function initialTile(key: string, id: string): ChartTileConfig {
  const seed = createTile(0);
  try {
    const saved = localStorage.getItem(key);
    if (saved) {
      const cfg = parseTradeWorkspaceConfig(saved);
      const current = cfg.tiles[0];
      const key = symbolOverlayKey(current.venue, current.symbol);
      return {
        ...current,
        id,
        drawings: cfg.drawingsBySymbol?.[key] ?? [],
        paperOrders: cfg.paperOrdersBySymbol?.[key] ?? [],
      };
    }
    const { config } = getActiveWorkspace(
      loadTradeWorkspaceStore(localStorage, ""),
    );
    const btc =
      config.tiles.find(
        (t) => t.symbol.toUpperCase() === "BTC" && t.venue !== "solana",
      ) ?? seed;
    const old = JSON.parse(
      localStorage.getItem(key.replace(/:trade-chart$/, ":drawings")) ?? "[]",
    );
    const drawings = Array.isArray(old)
      ? old.filter(
          (d) =>
            d?.id &&
            Number.isFinite(d.p1?.price) &&
            Number.isFinite(d.p1?.time),
        )
      : [];
    return { ...btc, id, drawings, paperOrders: [] };
  } catch {
    return { ...seed, id };
  }
}

export default function MineTradeChart({
  tileId,
  market: feed,
  miningModes,
  walletOwner,
  round,
  onNotice,
  onAlert,
}: {
  tileId: string;
  miningModes: NonNullable<
    import("react").ComponentProps<typeof ChartTile>["marketSeries"]
  >["miningModes"];
  market: Pick<
    MineMarketChartProps,
    | "candles"
    | "interval"
    | "onIntervalChange"
    | "isStale"
    | "activeFeed"
    | "userMarkers"
    | "externalFocusRound"
    | "userWeightsBps"
    | "highlightRange"
    | "onClearExternalFocus"
    | "onInspectUserRound"
    | "onSelectHighlightRange"
    | "onClaimUserRound"
    | "onCloneUserRound"
    | "claimBusy"
    | "roundHeader"
  >;
  walletOwner?: string | null;
  round?: RoundTelemetry;
  onNotice?: (message: string) => void;
  onAlert?: MineMarketChartProps["onPriceAlertTriggered"];
}) {
  const { core, streamClient, navigate, agents, launchChatPrompt } =
    useWorkspace();
  const base =
    "fased:mine:studio:v1:" +
    [round?.cluster, round?.programId, walletOwner ?? "watch", tileId].join(
      ":",
    );
  // A Trade layout supplies presentation only. The Satcoin selection above the
  // grid owns the asset, candles and wallet. Never restore a different symbol.
  const [savedTile, setTile] = useState<ChartTileConfig>(() => {
    const saved = initialTile(base + ":trade-chart", "mine-" + tileId);
    const btc =
      saved.symbol.toUpperCase() === "BTC" && saved.venue !== "solana";
    return {
      ...(btc ? saved : createTile(0)),
      id: "mine-" + tileId,
      symbol: "BTC",
      coinId: undefined,
      pool: undefined,
      venue: "hyperliquid" as const,
      interval:
        btc && miningSourceInterval(saved.interval) === feed.interval
          ? saved.interval
          : feed.interval,
      paperOrders: [],
    };
  });
  const tile: ChartTileConfig = useMemo(
    () =>
      miningSourceInterval(savedTile.interval) === feed.interval
        ? savedTile
        : { ...savedTile, interval: feed.interval },
    [savedTile, feed.interval],
  );
  const bars = useMemo(
    () => chartBarsForInterval(feed.candles, tile.interval),
    [feed.candles, tile.interval],
  );
  const [detailSlot, setDetailSlot] = useState<number | null>(null);
  const detail = feed.userMarkers?.find((m) => m.roundSlot === detailSlot);
  const overlay = useMemo(
    () =>
      miningOverlay({
        round,
        previewPrice: feed.isStale ? undefined : bars.at(-1)?.close,
        markers: feed.userMarkers ?? [],
        focus: feed.externalFocusRound,
        weights: feed.userWeightsBps,
        highlight: feed.highlightRange,
        clearFocus: feed.onClearExternalFocus,
        inspect: setDetailSlot,
        selectRange: feed.onSelectHighlightRange,
      }),
    [
      round,
      feed.isStale,
      feed.userMarkers,
      feed.externalFocusRound,
      feed.userWeightsBps,
      feed.highlightRange,
      bars,
      feed.onClearExternalFocus,
      feed.onSelectHighlightRange,
    ],
  );
  const [uploadTarget, setUploadTarget] = useState<{
    venue: string;
    symbol: string;
    interval: string;
  } | null>(null);
  const [refreshNonce, setRefreshNonce] = useState(0);
  const [scripts, setScripts] = useState<LabScript[]>([]);

  const [events, setEvents] = useState<IntelEvent[]>([]);
  const [showEvents, setShowEvents] = useState(true);
  const market = symbolOverlayKey(tile.venue, tile.symbol);
  const series = market + ":" + tile.interval + ":" + tile.style;
  const previous = useRef<{ series: string; price: number } | null>(null);
  const [history, setHistory] = useState({
    past: [] as ChartDrawing[][],
    future: [] as ChartDrawing[][],
  });
  useEffect(() => {
    if (core.mode !== "ready") return;
    let disposed = false;
    void listLabScripts(core)
      .then((r) => {
        if (!disposed) setScripts(r.scripts ?? []);
      })
      .catch(() => {});
    return () => {
      disposed = true;
    };
  }, [core.mode, core.request]);
  useEffect(() => {
    if (!showEvents || core.mode !== "ready") return;
    let cancelled = false;
    let timer: number | undefined;
    function refresh() {
      void fetchIntelEvents(core, { limit: 40 })
        .then((r) => {
          if (!cancelled)
            setEvents(
              (r.events ?? [])
                .filter(
                  (ev) =>
                    ev.tickers?.some((t) => t.toUpperCase() === "BTC") ||
                    (!ev.tickers?.length && ev.category === "macro"),
                )
                .map((ev) =>
                  ev.tickers?.length
                    ? {
                        ...ev,
                        tickers: [
                          "BTC",
                          ...ev.tickers.filter(
                            (t) => t.toUpperCase() !== "BTC",
                          ),
                        ],
                      }
                    : ev,
                ),
            );
        })
        .catch(() => {});
    }
    refresh();
    const cancel = streamClient?.subscribe("intel", () => {
      if (timer != null) return;
      timer = window.setTimeout(() => {
        timer = undefined;
        refresh();
      }, 1500);
    });
    return () => {
      cancelled = true;
      cancel?.();
      window.clearTimeout(timer);
    };
  }, [core.mode, core.request, showEvents, streamClient]);
  useEffect(() => {
    try {
      localStorage.setItem(
        base + ":overlays:" + market,
        JSON.stringify({
          drawings: tile.drawings,
          paperOrders: tile.paperOrders,
        }),
      );
      localStorage.setItem(
        base + ":trade-chart",
        JSON.stringify({ version: 1, layout: "1x1", tiles: [tile] }),
      );
    } catch {
      onNotice?.("Chart changes could not be saved.");
    }
  }, [tile, base, onNotice, market]);
  function change(next: ChartTileConfig) {
    if (next.symbol !== tile.symbol || next.venue !== tile.venue) return;
    if (next.interval !== tile.interval)
      feed.onIntervalChange(miningSourceInterval(next.interval));
    setTile(next);
  }
  function draw(next: ChartDrawing[]) {
    setHistory((h) => ({
      past: [...h.past.slice(-39), tile.drawings],
      future: [],
    }));
    setTile((old) => ({ ...old, drawings: next }));
  }
  return (
    <div className="trade-grid layout-1x1" data-testid="mine-trade-chart">
      <ChartTile
        tile={tile}
        active
        refreshNonce={refreshNonce}
        onOpenUploadData={setUploadTarget}
        showSymbolPicker={false}
        marketSeries={{
          miningModes,
          roundHeader: feed.roundHeader,
          candles: bars,
          overlay,
          stale: !!feed.isStale,
          source: feed.activeFeed ?? "BTC/USD",
        }}
        streamClient={streamClient}
        onSelect={() => {}}
        onChangeTile={change}
        labScripts={scripts}
        intelEvents={events}
        showEvents={showEvents}
        onToggleEvents={() => setShowEvents((v) => !v)}
        onOpenNewsEvent={(id) => {
          setNewsFocusEvent(id);
          navigate("news?event=" + encodeURIComponent(id));
        }}
        onOpenCopilotChat={(title, prompt) =>
          launchChatPrompt({
            profileId: agents.profileId || "trading-analyst",
            title,
            prompt,
          })
        }
        onOpenIndicators={() => navigate("strategies/indicators")}
        onOpenWorkflowGrid={() => navigate("strategies")}
        onNotifyBanner={onNotice}
        onAddDrawing={(d) => draw([...tile.drawings, d])}
        onDeleteDrawing={(id) => draw(tile.drawings.filter((d) => d.id !== id))}
        onUpdateDrawingFull={(next) =>
          draw(tile.drawings.map((d) => (d.id === next.id ? next : d)))
        }
        onUpdateDrawing={(id, price) =>
          draw(
            tile.drawings.map((d) =>
              d.id === id ? { ...d, p1: { ...d.p1, price } } : d,
            ),
          )
        }
        canUndoDrawing={history.past.length > 0}
        canRedoDrawing={history.future.length > 0}
        onUndoDrawing={() => {
          const drawings = history.past.at(-1);
          if (!drawings) return;
          setHistory({
            past: history.past.slice(0, -1),
            future: [tile.drawings, ...history.future],
          });
          setTile({ ...tile, drawings });
        }}
        onRedoDrawing={() => {
          const drawings = history.future[0];
          if (!drawings) return;
          setHistory({
            past: [...history.past, tile.drawings],
            future: history.future.slice(1),
          });
          setTile({ ...tile, drawings });
        }}
        onClearOverlays={() => {
          draw([]);
          setTile((old) => ({ ...old, paperOrders: [] }));
        }}
        onActiveDataChange={({ candles, replayActive }) => {
          const price = candles.at(-1)?.close;
          const prev = previous.current;
          previous.current =
            price && !feed.isStale && !replayActive ? { series, price } : null;
          if (
            !price ||
            feed.isStale ||
            replayActive ||
            prev?.series !== series ||
            tile.symbol.toUpperCase() !== "BTC"
          )
            return;
          for (const d of tile.drawings) {
            const threshold = d.p1.price;
            if (
              d.kind === "alert_line" &&
              ((prev.price < threshold && price >= threshold) ||
                (prev.price > threshold && price <= threshold))
            )
              onAlert?.({
                price: threshold,
                direction: price > prev.price ? "above" : "below",
              });
          }
        }}
      />
      {detail && (
        <Dialog
          className="mine-dialog"
          title={"Round #" + detail.roundSlot}
          onClose={() => setDetailSlot(null)}
        >
          <div className="mine-modal-form">
            <strong>
              {walletOwner
                ? walletOwner.slice(0, 5) + "…" + walletOwner.slice(-4) + " · "
                : ""}
              {detail.kind}{" "}
              {detail.winningRange != null &&
                " · Winner " + "ABCDE"[detail.winningRange]}
            </strong>
            {detail.openPrice != null && detail.openPrice > 0 && (
              <span>
                BTC open ${detail.openPrice.toFixed(2)}
                {detail.kind === "settled" &&
                detail.closePrice != null &&
                detail.closePrice > 0
                  ? " → $" + detail.closePrice.toFixed(2)
                  : ""}
              </span>
            )}
            {detail.committedSol && (
              <span>Committed · {detail.committedSol} SOL</span>
            )}
            {detail.rangeSol && (
              <div className="mine-position-ranges">
                {detail.rangeSol.map((v, i) => (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    aria-pressed={feed.highlightRange === i}
                    data-winner={
                      detail.kind === "settled" && detail.winningRange === i
                    }
                    key={i}
                    onClick={() => {
                      feed.onSelectHighlightRange?.(i);
                      setDetailSlot(null);
                    }}
                  >
                    {"ABCDE"[i]}
                    <br />
                    {v ?? "—"}
                  </button>
                ))}
              </div>
            )}
            {detail.solReturned && (
              <span>Principal · {detail.solReturned} SOL</span>
            )}
            {detail.fallbackSol && (
              <span>Fallback paid · {detail.fallbackSol} SOL</span>
            )}
            {detail.changeBeforeFees && (
              <strong>Before fees · {detail.changeBeforeFees} SOL</strong>
            )}
            {detail.satAwarded && <span>{detail.satAwarded} WENSAT</span>}
            {detail.btcAwarded && <span>{detail.btcAwarded} BTC</span>}
            <div className="mine-position-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => {
                  feed.onInspectUserRound?.(detail.roundSlot);
                  setDetailSlot(null);
                }}
              >
                Open round
              </button>
              {detail.rangeSol?.some((v) => Number(v) > 0) &&
                feed.onCloneUserRound && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => {
                      feed.onCloneUserRound?.(detail);
                      setDetailSlot(null);
                    }}
                  >
                    Load allocation
                  </button>
                )}
              {detail.hasUnclaimed && feed.onClaimUserRound && (
                <button
                  disabled={feed.claimBusy}
                  type="button"
                  className="wrx-primary"
                  onClick={() => {
                    feed.onClaimUserRound?.(detail.roundSlot);
                    setDetailSlot(null);
                  }}
                >
                  Claim #{detail.roundSlot}
                </button>
              )}
            </div>
          </div>
        </Dialog>
      )}
      {uploadTarget && (
        <HistoricalUploadModal
          initialVenue={uploadTarget.venue}
          initialSymbol={uploadTarget.symbol}
          initialInterval={uploadTarget.interval}
          onClose={() => setUploadTarget(null)}
          onUploaded={(res) => {
            candleSeriesCache.invalidatePrefix(res.venue + "|");
            setRefreshNonce((n) => n + 1);
            setUploadTarget(null);
          }}
        />
      )}
    </div>
  );
}
