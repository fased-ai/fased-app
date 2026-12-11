import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";
import {
  formatCompactVolume,
  formatMarketPrice,
  type FootprintBar,
} from "../../market-data";
import {
  aggregateFootprintBars,
  type FootprintDisplayMode,
  type FootprintTickMult,
} from "./footprint-analytics";

export type CanvasPalette = {
  surface: string;
  raised: string;
  raised2: string;
  border: string;
  text: string;
  muted: string;
  cyan: string;
  coral: string;
  violet: string;
};

let cachedCanvasPaletteKey = "";
let cachedCanvasPalette: CanvasPalette | null = null;

export function getCanvasPalette(): CanvasPalette {
  const root = document.documentElement;
  const key = `${root.dataset.theme ?? ""}|${root.className}`;
  if (cachedCanvasPalette && cachedCanvasPaletteKey === key) {
    return cachedCanvasPalette;
  }
  const s = getComputedStyle(root);
  const g = (k: string, fb: string) => s.getPropertyValue(k).trim() || fb;
  cachedCanvasPalette = {
    surface: g("--wt-surface", "#0F1218"),
    raised: g("--wt-raised", "#161A22"),
    raised2: g("--wt-raised-2", "#1D222C"),
    border: g("--wt-border", "rgba(255, 255, 255, 0.06)"),
    text: g("--wt-text", "#E6E9F0"),
    muted: g("--wt-muted", "#868FA2"),
    cyan: g("--wt-ok-fill", g("--wt-cyan", "#2FB88C")),
    coral: g("--wt-danger-fill", g("--wt-coral", "#E0566F")),
    violet: g("--wt-warn-fill", g("--wt-coral", "#E5476A")),
  };
  cachedCanvasPaletteKey = key;
  return cachedCanvasPalette;
}

function fmtCell(v: number): string {
  if (!Number.isFinite(v) || v <= 0) return "0";
  if (v >= 1000) return `${(v / 1000).toFixed(1)}k`;
  if (v >= 10) return Math.round(v).toString();
  return v.toFixed(1);
}

export const FootprintCanvas = memo(function FootprintCanvas({
  bars,
  stepSize = 0,
  tickMult = 1,
  displayMode = "bid_ask",
  showStackedZones = true,
  focusedTime,
  onPickPrice,
}: {
  bars: FootprintBar[];
  stepSize?: number;
  tickMult?: FootprintTickMult;
  displayMode?: FootprintDisplayMode;
  showStackedZones?: boolean;
  focusedTime: number | null;
  onPickPrice?: (price: number) => void;
}) {
  const { t } = useUI();
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [visibleCols, setVisibleCols] = useState(12);
  const [panOffset, setPanOffset] = useState(0);
  const [hoverInfo, setHoverInfo] = useState<{
    x: number;
    y: number;
    price: number;
    delta: number;
    volume: number;
    vpoc: number;
    bidVol?: number;
    askVol?: number;
  } | null>(null);
  const hoverCoordsRef = useRef<{ x: number; y: number } | null>(null);
  const panDragRef = useRef<{
    startX: number;
    startOffset: number;
    moved: boolean;
  } | null>(null);
  const viewMetricsRef = useRef<{
    visible: FootprintBar[];
    colW: number;
    plotW: number;
    plotH: number;
    minP: number;
    maxP: number;
    effectiveStep: number;
  } | null>(null);

  const processedBars = useMemo(
    () => aggregateFootprintBars(bars, stepSize, tickMult, 3),
    [bars, stepSize, tickMult],
  );
  const maxPan = Math.max(0, processedBars.length - visibleCols);
  const clampedPan = Math.min(panOffset, maxPan);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;

    const draw = () => {
      const parent = canvas.parentElement;
      const w = Math.max(parent?.clientWidth ?? 300, 220);
      const h = Math.max(parent?.clientHeight ?? 240, 180);
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const targetW = Math.floor(w * dpr);
      const targetH = Math.floor(h * dpr);
      if (canvas.width !== targetW || canvas.height !== targetH) {
        canvas.width = targetW;
        canvas.height = targetH;
        canvas.style.width = `${w}px`;
        canvas.style.height = `${h}px`;
      }

      const ctx = canvas.getContext("2d");
      if (!ctx) return;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);

      const p = getCanvasPalette();
      ctx.fillStyle = p.surface;
      ctx.fillRect(0, 0, w, h);

      if (processedBars.length === 0) {
        ctx.fillStyle = p.muted;
        ctx.font = "12px sans-serif";
        ctx.fillText(t("No footprint data"), 12, 24);
        return;
      }

      const cols = Math.max(4, Math.min(24, visibleCols));
      const endIdx = Math.max(cols, processedBars.length - clampedPan);
      const startIdx = Math.max(0, endIdx - cols);
      const visible = processedBars.slice(startIdx, endIdx);
      let minP = Infinity;
      let maxP = -Infinity;
      let maxLvVol = 1;
      let maxDelta = 1;

      for (const b of visible) {
        minP = Math.min(minP, b.low);
        maxP = Math.max(maxP, b.high);
        maxDelta = Math.max(maxDelta, Math.abs(b.delta));
        for (const lv of b.levels) {
          minP = Math.min(minP, lv.price);
          maxP = Math.max(maxP, lv.price);
          maxLvVol = Math.max(
            maxLvVol,
            lv.bidVol,
            lv.askVol,
            Math.abs(lv.delta),
          );
        }
      }
      if (!Number.isFinite(minP) || !Number.isFinite(maxP) || maxP <= minP) {
        maxP = minP + Math.max(minP * 0.01, 1e-6);
      }

      const effectiveStep =
        stepSize > 0 ? stepSize * tickMult : Math.max((maxP - minP) / 40, 1e-8);
      const vpMap = new Map<number, number>();
      for (const b of visible) {
        for (const lv of b.levels) {
          const key = Math.round(lv.price / effectiveStep);
          vpMap.set(key, (vpMap.get(key) ?? 0) + lv.totalVol);
        }
      }

      const showStatsTable = h >= 240 && w >= 420;
      const statsHeight = showStatsTable ? 76 : 40;
      const vpWidth = 44;
      const plotW = w - vpWidth - 10;
      const plotH = h - statsHeight - 12;
      const priceToY = (px: number) =>
        10 + ((maxP - px) / (maxP - minP)) * Math.max(plotH - 18, 44);

      // Composite Value Area band across visible footprint bars
      const last = visible[visible.length - 1];
      const yVAH = priceToY(last.vah);
      const yVAL = priceToY(last.val);
      ctx.fillStyle = p.raised;
      ctx.fillRect(
        4,
        Math.min(yVAH, yVAL),
        plotW,
        Math.max(Math.abs(yVAL - yVAH), 2),
      );

      // Composite VPOC line
      ctx.strokeStyle = p.violet;
      ctx.lineWidth = 1;
      ctx.setLineDash([3, 3]);
      ctx.beginPath();
      const yPoc = priceToY(last.vpoc);
      ctx.moveTo(4, yPoc);
      ctx.lineTo(w - 4, yPoc);
      ctx.stroke();
      ctx.setLineDash([]);

      // Right-edge Volume Profile bars
      let maxVP = 1;
      for (const v of vpMap.values()) maxVP = Math.max(maxVP, v);
      for (const [key, vol] of vpMap.entries()) {
        const y = priceToY(key * effectiveStep);
        const bw = (vol / maxVP) * (vpWidth - 6);
        ctx.fillStyle = p.violet;
        ctx.globalAlpha = 0.55;
        ctx.fillRect(w - bw - 3, y - 2, bw, 4);
      }
      ctx.globalAlpha = 1;

      const colW = Math.max(plotW / visible.length, 14);
      const showNumericCells = colW >= 54;
      const deltaBaseY = h - (showStatsTable ? 56 : 18);
      viewMetricsRef.current = {
        visible,
        colW,
        plotW,
        plotH,
        minP,
        maxP,
        effectiveStep,
      };

      // Horizontal separator above Delta/Stats dock
      ctx.strokeStyle = p.border;
      ctx.beginPath();
      ctx.moveTo(4, plotH);
      ctx.lineTo(w - 4, plotH);
      ctx.stroke();

      visible.forEach((b, i) => {
        const x0 = 4 + i * colW;
        const cx = x0 + colW * 0.5;

        if (focusedTime !== null && b.time === focusedTime) {
          ctx.strokeStyle = p.violet;
          ctx.strokeRect(x0 + 1, 4, colW - 2, plotH - 6);
        }

        // Stacked imbalance support/resistance zones extended across the rest of plot
        if (showStackedZones && b.stackedImbalances?.length) {
          for (const zone of b.stackedImbalances) {
            const yTop = priceToY(Math.max(zone.startPrice, zone.endPrice));
            const yBot = priceToY(Math.min(zone.startPrice, zone.endPrice));
            const zoneH = Math.max(Math.abs(yBot - yTop) + 6, 8);
            ctx.fillStyle = zone.side === "buy" ? p.cyan : p.coral;
            ctx.globalAlpha = 0.14;
            ctx.fillRect(x0 + 2, Math.min(yTop, yBot) - 3, plotW - x0, zoneH);
          }
          ctx.globalAlpha = 1;
        }

        // Candle body spine (subtle center wick + body)
        const yO = priceToY(b.open);
        const yC = priceToY(b.close);
        ctx.fillStyle = b.close >= b.open ? p.cyan : p.coral;
        ctx.globalAlpha = 0.85;
        ctx.fillRect(
          cx - 1.5,
          Math.min(yO, yC),
          3,
          Math.max(Math.abs(yC - yO), 2),
        );
        ctx.globalAlpha = 1;

        const barLevels = b.levels.slice(-18);
        const cellH = Math.min(
          13,
          Math.max(5, Math.floor((plotH - 22) / Math.max(barLevels.length, 6))),
        );

        for (const lv of barLevels) {
          const y = priceToY(lv.price);
          const half = Math.max(colW * 0.43, 5);
          const isPocRow = Math.abs(lv.price - b.vpoc) <= effectiveStep * 0.35;

          if (displayMode === "delta") {
            const magW = (Math.abs(lv.delta) / maxLvVol) * (half * 1.7);
            ctx.fillStyle = lv.delta >= 0 ? p.cyan : p.coral;
            ctx.globalAlpha = lv.buyImbalance || lv.sellImbalance ? 0.92 : 0.65;
            ctx.fillRect(
              cx - magW * 0.5,
              y - cellH * 0.45,
              Math.max(magW, 3),
              cellH * 0.9,
            );
          } else {
            const askW = (lv.askVol / maxLvVol) * half;
            const bidW = (lv.bidVol / maxLvVol) * half;

            const showBuy =
              displayMode !== "imbalance" || lv.buyImbalance || isPocRow;
            const showSell =
              displayMode !== "imbalance" || lv.sellImbalance || isPocRow;

            if (showBuy && askW > 0) {
              ctx.fillStyle = p.cyan;
              ctx.globalAlpha = lv.buyImbalance ? 0.95 : 0.48;
              ctx.fillRect(
                cx + 2,
                y - cellH * 0.42,
                Math.max(askW, 2),
                cellH * 0.84,
              );
            }
            if (showSell && bidW > 0) {
              ctx.fillStyle = p.coral;
              ctx.globalAlpha = lv.sellImbalance ? 0.95 : 0.48;
              ctx.fillRect(
                cx - 2 - Math.max(bidW, 2),
                y - cellH * 0.42,
                Math.max(bidW, 2),
                cellH * 0.84,
              );
            }
          }

          // Per-bar VPOC highlight box
          if (isPocRow) {
            ctx.globalAlpha = 0.95;
            ctx.strokeStyle = p.text;
            ctx.lineWidth = 1;
            ctx.strokeRect(
              cx - half - 1,
              y - cellH * 0.48,
              half * 2 + 2,
              cellH * 0.96,
            );
          }

          // Bid x Ask cell text when column is wide enough
          if (showNumericCells && cellH >= 8) {
            ctx.globalAlpha = 0.94;
            ctx.font = "9px ui-monospace, SFMono-Regular, monospace";
            ctx.textBaseline = "middle";
            if (displayMode === "delta") {
              ctx.fillStyle = p.text;
              ctx.textAlign = "center";
              const sign = lv.delta > 0 ? "+" : "";
              ctx.fillText(`${sign}${fmtCell(lv.delta)}`, cx, y);
            } else {
              ctx.fillStyle = lv.sellImbalance ? p.text : p.muted;
              ctx.textAlign = "right";
              ctx.fillText(fmtCell(lv.bidVol), cx - 3, y);
              ctx.fillStyle = lv.buyImbalance ? p.text : p.muted;
              ctx.textAlign = "left";
              ctx.fillText(fmtCell(lv.askVol), cx + 3, y);
            }
          }
        }
        ctx.textAlign = "left";
        ctx.textBaseline = "alphabetic";
        ctx.globalAlpha = 1;

        // Unfinished auction markers at top/bottom bar extremes
        if (b.unfinishedHigh) {
          ctx.fillStyle = p.violet;
          ctx.fillRect(cx - 5, Math.max(4, priceToY(b.high) - 4), 10, 2.5);
        }
        if (b.unfinishedLow) {
          ctx.fillStyle = p.violet;
          ctx.fillRect(
            cx - 5,
            Math.min(plotH - 4, priceToY(b.low) + 2),
            10,
            2.5,
          );
        }

        // Delta bar bottom strip
        const dh = (Math.abs(b.delta) / maxDelta) * 14;
        ctx.fillStyle = b.delta >= 0 ? p.cyan : p.coral;
        if (b.delta >= 0) {
          ctx.fillRect(
            x0 + 2,
            deltaBaseY - dh,
            Math.max(colW - 4, 3),
            Math.max(dh, 2),
          );
        } else {
          ctx.fillRect(
            x0 + 2,
            deltaBaseY,
            Math.max(colW - 4, 3),
            Math.max(dh, 2),
          );
        }

        // Compact Delta / MaxΔ / MinΔ / Vol stats table
        if (showStatsTable) {
          ctx.font = "9px ui-monospace, SFMono-Regular, monospace";
          ctx.textAlign = "center";
          ctx.fillStyle = b.delta >= 0 ? p.cyan : p.coral;
          const dLabel = `${b.delta >= 0 ? "+" : ""}${formatCompactVolume(b.delta)}`;
          ctx.fillText(dLabel, cx, h - 28);
          ctx.fillStyle = p.muted;
          ctx.fillText(
            `${formatCompactVolume(b.maxDelta ?? Math.max(0, b.delta))}/${formatCompactVolume(b.minDelta ?? Math.min(0, b.delta))}`,
            cx,
            h - 16,
          );
          ctx.fillText(formatCompactVolume(b.volume), cx, h - 5);
        }
      });
      ctx.textAlign = "left";

      // CVD overlay line across delta strip
      let minCvd = Infinity;
      let maxCvd = -Infinity;
      for (const b of visible) {
        minCvd = Math.min(minCvd, b.cvd);
        maxCvd = Math.max(maxCvd, b.cvd);
      }
      if (maxCvd > minCvd) {
        ctx.strokeStyle = p.text;
        ctx.lineWidth = 1.25;
        ctx.beginPath();
        visible.forEach((b, i) => {
          const x = 4 + (i + 0.5) * colW;
          const y =
            deltaBaseY - ((b.cvd - minCvd) / (maxCvd - minCvd) - 0.5) * 22;
          if (i === 0) ctx.moveTo(x, y);
          else ctx.lineTo(x, y);
        });
        ctx.stroke();
      }

      // Hover crosshair overlay
      const hc = hoverCoordsRef.current;
      if (hc && hc.x >= 4 && hc.x <= plotW + 4 && hc.y >= 4 && hc.y <= plotH) {
        ctx.save();
        ctx.strokeStyle = p.muted;
        ctx.globalAlpha = 0.6;
        ctx.lineWidth = 1;
        ctx.setLineDash([3, 3]);
        ctx.beginPath();
        ctx.moveTo(hc.x, 4);
        ctx.lineTo(hc.x, plotH);
        ctx.moveTo(4, hc.y);
        ctx.lineTo(plotW + 4, hc.y);
        ctx.stroke();
        ctx.restore();
      }
    };

    draw();
    const ro = new ResizeObserver(draw);
    if (canvas.parentElement) ro.observe(canvas.parentElement);
    const mo = new MutationObserver(draw);
    mo.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme"],
    });
    return () => {
      ro.disconnect();
      mo.disconnect();
    };
  }, [
    processedBars,
    stepSize,
    tickMult,
    displayMode,
    showStackedZones,
    focusedTime,
    visibleCols,
    clampedPan,
    hoverInfo?.x,
    hoverInfo?.y,
    t,
  ]);

  const yToPrice = (
    y: number,
    m: NonNullable<typeof viewMetricsRef.current>,
  ) => {
    const usableH = Math.max(m.plotH - 18, 44);
    const frac = Math.max(0, Math.min(1, (y - 10) / usableH));
    return m.maxP - frac * (m.maxP - m.minP);
  };

  return (
    <div
      className="trade-canvas-box trd-fp-interactive"
      onWheel={(e) => {
        e.preventDefault();
        setVisibleCols((c) =>
          Math.max(4, Math.min(24, c + (e.deltaY < 0 ? -1 : 1))),
        );
      }}
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        panDragRef.current = {
          startX: e.clientX,
          startOffset: clampedPan,
          moved: false,
        };
      }}
      onPointerMove={(e) => {
        const canvas = canvasRef.current;
        const m = viewMetricsRef.current;
        if (!canvas || !m) return;
        const rect = canvas.getBoundingClientRect();
        const lx = e.clientX - rect.left;
        const ly = e.clientY - rect.top;

        if (panDragRef.current) {
          const dx = e.clientX - panDragRef.current.startX;
          if (Math.abs(dx) > 4) {
            panDragRef.current.moved = true;
            const barShift = Math.round(dx / Math.max(m.colW, 18));
            setPanOffset(
              Math.max(
                0,
                Math.min(maxPan, panDragRef.current.startOffset + barShift),
              ),
            );
          }
          return;
        }

        if (lx < 4 || lx > m.plotW + 4 || ly < 4 || ly > m.plotH) {
          hoverCoordsRef.current = null;
          setHoverInfo(null);
          return;
        }
        hoverCoordsRef.current = { x: lx, y: ly };
        const colIdx = Math.max(
          0,
          Math.min(m.visible.length - 1, Math.floor((lx - 4) / m.colW)),
        );
        const bar = m.visible[colIdx];
        if (!bar) return;
        const price = yToPrice(ly, m);
        let closestLv = bar.levels[0];
        let bestDist = Infinity;
        for (const lv of bar.levels) {
          const dist = Math.abs(lv.price - price);
          if (dist < bestDist) {
            bestDist = dist;
            closestLv = lv;
          }
        }
        setHoverInfo({
          x: lx,
          y: ly,
          price: closestLv ? closestLv.price : price,
          delta: bar.delta,
          volume: bar.volume,
          vpoc: bar.vpoc,
          bidVol: closestLv?.bidVol,
          askVol: closestLv?.askVol,
        });
      }}
      onPointerUp={(e) => {
        const drag = panDragRef.current;
        panDragRef.current = null;
        if (drag && !drag.moved && onPickPrice) {
          const canvas = canvasRef.current;
          const m = viewMetricsRef.current;
          if (canvas && m) {
            const rect = canvas.getBoundingClientRect();
            const ly = e.clientY - rect.top;
            if (ly >= 4 && ly <= m.plotH) {
              onPickPrice(yToPrice(ly, m));
            }
          }
        }
      }}
      onPointerLeave={() => {
        panDragRef.current = null;
        hoverCoordsRef.current = null;
        setHoverInfo(null);
      }}
      onDoubleClick={() => {
        setVisibleCols(12);
        setPanOffset(0);
      }}
    >
      <canvas
        ref={canvasRef}
        role="img"
        aria-label={t("Orderflow footprint canvas")}
      />
      {(visibleCols !== 12 || clampedPan !== 0) && (
        <button
          type="button"
          className="trade-mini-btn trd-fp-reset-btn"
          data-testid="footprint-reset-view"
          onClick={(e) => {
            e.stopPropagation();
            setVisibleCols(12);
            setPanOffset(0);
          }}
        >
          {t("Reset")}
        </button>
      )}
      {hoverInfo && (
        <div
          className="trd-fp-tooltip mono"
          data-testid="footprint-hover-tooltip"
          style={{
            left: `${Math.min(Math.max(8, hoverInfo.x + 10), Math.max(8, (viewMetricsRef.current?.plotW ?? 300) - 150))}px`,
            top: `${Math.max(8, hoverInfo.y - 46)}px`,
          }}
        >
          <span>{formatMarketPrice(hoverInfo.price)}</span>
          <span>
            {t("Delta")}{" "}
            {`${hoverInfo.delta >= 0 ? "+" : ""}${formatCompactVolume(hoverInfo.delta)}`}
          </span>
          {typeof hoverInfo.bidVol === "number" &&
            typeof hoverInfo.askVol === "number" && (
              <span>
                {`${fmtCell(hoverInfo.bidVol)} × ${fmtCell(hoverInfo.askVol)}`}
              </span>
            )}
          <span>
            {t("Vol")} {formatCompactVolume(hoverInfo.volume)}
          </span>
        </div>
      )}
    </div>
  );
});
