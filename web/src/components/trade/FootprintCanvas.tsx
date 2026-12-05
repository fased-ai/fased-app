import { useEffect, useRef } from "react";
import { useUI } from "../../ui-preferences";
import type { FootprintBar } from "../../market-data";

export type CanvasPalette = {
  surface: string;
  raised: string;
  border: string;
  text: string;
  muted: string;
  cyan: string;
  coral: string;
  violet: string;
};

export function getCanvasPalette(): CanvasPalette {
  const s = getComputedStyle(document.documentElement);
  const g = (k: string, fb: string) => s.getPropertyValue(k).trim() || fb;
  return {
    surface: g("--wt-surface", "#0F1218"),
    raised: g("--wt-raised", "#161A22"),
    border: g("--wt-border", "rgba(255, 255, 255, 0.06)"),
    text: g("--wt-text", "#E6E9F0"),
    muted: g("--wt-muted", "#868FA2"),
    cyan: g("--wt-ok-fill", g("--wt-cyan", "#2FB88C")),
    coral: g("--wt-danger-fill", g("--wt-coral", "#E0566F")),
    violet: g("--wt-warn-fill", g("--wt-coral", "#E5476A")),
  };
}

export function FootprintCanvas({
  bars,
  stepSize = 0,
  focusedTime,
}: {
  bars: FootprintBar[];
  stepSize?: number;
  focusedTime: number | null;
}) {
  const { t } = useUI();
  const canvasRef = useRef<HTMLCanvasElement>(null);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;

    const draw = () => {
      const parent = canvas.parentElement;
      const w = Math.max(parent?.clientWidth ?? 300, 220);
      const h = Math.max(parent?.clientHeight ?? 240, 180);
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.floor(w * dpr);
      canvas.height = Math.floor(h * dpr);
      canvas.style.width = `${w}px`;
      canvas.style.height = `${h}px`;

      const ctx = canvas.getContext("2d");
      if (!ctx) return;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);

      const p = getCanvasPalette();
      ctx.fillStyle = p.surface;
      ctx.fillRect(0, 0, w, h);

      if (bars.length === 0) {
        ctx.fillStyle = p.muted;
        ctx.font = "12px sans-serif";
        ctx.fillText(t("No footprint data"), 12, 24);
        return;
      }

      const visible = bars.slice(-14);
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
          maxLvVol = Math.max(maxLvVol, lv.bidVol, lv.askVol);
        }
      }
      if (!Number.isFinite(minP) || !Number.isFinite(maxP) || maxP <= minP) {
        maxP = minP + Math.max(minP * 0.01, 1e-6);
      }

      const bucketStep =
        stepSize > 0 ? stepSize : Math.max((maxP - minP) / 40, 1e-8);
      const vpMap = new Map<number, number>();
      for (const b of visible) {
        for (const lv of b.levels) {
          const key = Math.round(lv.price / bucketStep);
          vpMap.set(key, (vpMap.get(key) ?? 0) + lv.totalVol);
        }
      }

      const vpWidth = 42;
      const deltaHeight = 36;
      const plotW = w - vpWidth - 10;
      const plotH = h - deltaHeight - 16;
      const priceToY = (px: number) =>
        8 + ((maxP - px) / (maxP - minP)) * Math.max(plotH - 16, 40);

      // Value area band for latest bar.
      const last = visible[visible.length - 1];
      const yVAH = priceToY(last.vah);
      const yVAL = priceToY(last.val);
      ctx.fillStyle = p.raised;
      ctx.fillRect(4, yVAH, plotW, Math.max(yVAL - yVAH, 2));

      // VPOC line across footprint.
      ctx.strokeStyle = p.violet;
      ctx.lineWidth = 1;
      ctx.beginPath();
      const yPoc = priceToY(last.vpoc);
      ctx.moveTo(4, yPoc);
      ctx.lineTo(w - 4, yPoc);
      ctx.stroke();

      // Right-edge Volume Profile bars using sub-cent aware bucket step.
      let maxVP = 1;
      for (const v of vpMap.values()) maxVP = Math.max(maxVP, v);
      for (const [key, vol] of vpMap.entries()) {
        const y = priceToY(key * bucketStep);
        const bw = (vol / maxVP) * (vpWidth - 6);
        ctx.fillStyle = p.violet;
        ctx.globalAlpha = 0.55;
        ctx.fillRect(w - bw - 3, y - 2, bw, 4);
      }
      ctx.globalAlpha = 1;

      // Per-bar clusters + Delta bottom strip.
      const colW = Math.max(plotW / visible.length, 10);
      const deltaBaseY = h - 18;
      ctx.strokeStyle = p.border;
      ctx.beginPath();
      ctx.moveTo(4, h - deltaHeight);
      ctx.lineTo(w - 4, h - deltaHeight);
      ctx.stroke();

      visible.forEach((b, i) => {
        const x0 = 4 + i * colW;
        const cx = x0 + colW * 0.5;

        if (focusedTime !== null && b.time === focusedTime) {
          ctx.strokeStyle = p.violet;
          ctx.strokeRect(x0 + 1, 4, colW - 2, plotH - 2);
        }

        // Candle body spine.
        const yO = priceToY(b.open);
        const yC = priceToY(b.close);
        ctx.fillStyle = b.close >= b.open ? p.cyan : p.coral;
        ctx.fillRect(
          cx - 1.5,
          Math.min(yO, yC),
          3,
          Math.max(Math.abs(yC - yO), 2),
        );

        // Footprint bid (left) / ask (right) clusters.
        for (const lv of b.levels.slice(-16)) {
          const y = priceToY(lv.price);
          const half = Math.max(colW * 0.42, 4);
          const askW = (lv.askVol / maxLvVol) * half;
          const bidW = (lv.bidVol / maxLvVol) * half;
          ctx.fillStyle = p.cyan;
          ctx.globalAlpha = 0.72;
          ctx.fillRect(cx + 2, y - 2, askW, 4);
          ctx.fillStyle = p.coral;
          ctx.fillRect(cx - 2 - bidW, y - 2, bidW, 4);
        }
        ctx.globalAlpha = 1;

        // Delta bar bottom strip.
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
      });

      // CVD overlay line across delta strip.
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
            deltaBaseY - ((b.cvd - minCvd) / (maxCvd - minCvd) - 0.5) * 24;
          if (i === 0) ctx.moveTo(x, y);
          else ctx.lineTo(x, y);
        });
        ctx.stroke();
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
  }, [bars, stepSize, focusedTime, t]);

  return (
    <div className="trade-canvas-box">
      <canvas
        ref={canvasRef}
        role="img"
        aria-label={t("Orderflow footprint canvas")}
      />
    </div>
  );
}
