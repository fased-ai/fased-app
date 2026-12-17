import type { ChartMarketOverlay } from "../../components/trade/chart-drawings-primitive";
import type { RoundTelemetry } from "../../wen-mining";
import type { FocusedMarketRound, UserChartMarker } from "./MineMarketChart";
import { orderedPositions } from "./mine-position-layout";

export function miningBounds(open: number, inner: number, outer: number) {
  if (
    ![open, inner, outer].every(Number.isFinite) ||
    open <= 0 ||
    inner <= 0 ||
    inner >= outer ||
    outer >= 10000
  )
    return null;
  return [-outer, -inner, inner, outer].map(
    (bps) => (open * (10000 + bps)) / 10000,
  );
}
const labels = {
  active: "Active",
  live: "Live",
  settled: "Settled",
  settling: "Settling",
  queued: "Queued",
  planned: "Planned",
};
export function positionText(m: UserChartMarker) {
  const winner =
    m.kind === "settled" &&
    m.winningRange != null &&
    Number.isInteger(m.winningRange)
      ? "ABCDE"[m.winningRange]
      : null;
  const value =
    m.kind === "settled"
      ? (m.changeBeforeFees ?? m.solReturned)
      : m.committedSol;
  const prefix =
    m.kind === "settled" && !m.changeBeforeFees && m.solReturned
      ? "Return "
      : "";
  return [
    "#" + m.roundSlot,
    winner || labels[m.kind],
    value ? prefix + value + " SOL" : "",
  ]
    .filter(Boolean)
    .join(" · ");
}

type MiningChartInput = {
  round?: RoundTelemetry;
  markers: readonly UserChartMarker[];
  focus?: FocusedMarketRound | null;
  weights?: readonly number[];
  highlight?: number | null;
  clearFocus?: () => void;
  previewPrice?: number;
  selectRange?: (range: number | null) => void;
  inspect?: (roundSlot: number) => void;
};
type Hit = { left: number; top: number; width: number; slot: number };

export function miningOverlay({
  round,
  markers,
  focus,
  weights,
  highlight,
  clearFocus,
  previewPrice,
  inspect,
  selectRange,
}: MiningChartInput): ChartMarketOverlay {
  const hits: Hit[] = [];
  const ranges: { x: number; y: number; w: number; i: number }[] = [];
  const sorted = orderedPositions(
    markers.filter(
      (m) => m.roundSlot > 0 && m.time > 0 && m.kind !== "planned",
    ),
  );
  const live = round?.liveRaceSlot ?? 0;
  const start = round?.liveRaceStartSec ?? 0;
  const end = round?.liveRaceEndSec ?? (start > 0 ? start + 600 : 0);
  const focused = focus && sorted.find((m) => m.roundSlot === focus.roundSlot);
  const current = sorted.find((m) => m.roundSlot === live && m.kind === "live");
  const reference = focus ? focus.openPriceUsd : round?.liveOracleOpenUsd;
  const bounds = miningBounds(
    reference ?? 0,
    focused?.innerBps ?? round?.liveRaceInnerBps ?? round?.innerBps ?? 0,
    focused?.outerBps ?? round?.liveRaceOuterBps ?? round?.outerBps ?? 0,
  );
  const previewBounds =
    !focus && !current && weights?.length === 5
      ? miningBounds(
          previewPrice ?? 0,
          round?.innerBps ?? 0,
          round?.outerBps ?? 0,
        )
      : null;
  const windowStart = focus
    ? (focus.startSec ??
      focused?.time ??
      (start > 0 && live > 0 ? start + (focus.roundSlot - live) * 600 : 0))
    : start;
  const windowEnd = focus ? (focus.endSec ?? windowStart + 600) : end;
  return {
    click(px, py) {
      const hit = hits.find(
        (p) =>
          py >= p.top &&
          py <= p.top + 19 &&
          px >= p.left &&
          px <= p.left + p.width,
      );
      if (hit?.slot && hit.slot === focus?.roundSlot && clearFocus) {
        clearFocus();
        return true;
      }
      if (!hit?.slot && selectRange) {
        const label = ranges.find(
          (r) => px >= r.x && px <= r.x + r.w && Math.abs(py - r.y) <= 7,
        );
        if (label) {
          selectRange(highlight === label.i ? null : label.i);
          return true;
        }
      }
      if (!hit?.slot || !inspect) return false;
      inspect(hit.slot);
      return true;
    },
    draw({ ctx, w, h, x, y, colors, positions, orders, closed }) {
      hits.length = 0;
      ranges.length = 0;
      if (w < 90 || h < 62) return;
      ctx.font = "600 10.5px ui-monospace, SFMono-Regular, monospace";
      ctx.textBaseline = "middle";
      const line = (
        a: number,
        b: number,
        c: number,
        d: number,
        color: string,
        opacity: number,
        dash: number[] = [],
      ) => {
        ctx.strokeStyle = color;
        ctx.globalAlpha = opacity;
        ctx.setLineDash(dash);
        ctx.lineWidth = 1;
        ctx.beginPath();
        ctx.moveTo(a, b);
        ctx.lineTo(c, d);
        ctx.stroke();
        ctx.setLineDash([]);
        ctx.globalAlpha = 1;
      };
      // Draw the actual observing window. Never use a venue's candle open for thresholds.
      if (
        (focus ? closed : positions) &&
        windowStart > 0 &&
        windowEnd > windowStart
      ) {
        const left = x(windowStart),
          right = x(windowEnd);
        if (left != null && right != null && right >= 0 && left <= w) {
          const width = right - left;
          const color = focus ? colors.ok : colors.cyan;
          if (!focus && width >= 30) {
            for (let i = 1; i <= Math.min(60, live - 1); i++) {
              const boundary = x(windowStart - 600 * i);
              if (boundary == null || boundary < 0) break;
              if (boundary <= w)
                line(boundary, 0, boundary, h, colors.text, 0.12, [2, 5]);
            }
          }
          let labelLimit = w;
          // A draft is anchored to the latest recorder tick and explicitly
          // separated from observation levels set by WEN's signed open.
          if (previewBounds && weights && orders && w >= 185) {
            const center = y(previewPrice!);
            if (center !== null && center >= 0 && center <= h) {
              const stripWidth = w < 420 ? 48 : 58;
              const sx = w - stripWidth - 3;
              const dy = 16;
              const sy = Math.max(
                31,
                Math.min(h - 5 * dy - 23, center - 2.5 * dy),
              );
              const palette = [
                colors.danger,
                colors.warn,
                colors.text,
                colors.ok,
                colors.cyan,
              ];
              const levels = previewBounds.map(y);
              const inverted = (levels[0] ?? h) < (levels[3] ?? 0);
              if (
                h >= 145 &&
                levels.every(
                  (v): v is number => v !== null && Number.isFinite(v),
                )
              ) {
                labelLimit = sx - 11;
                const edges = [inverted ? 0 : h, ...levels, inverted ? h : 0];
                ctx.fillStyle = colors.surface;
                ctx.globalAlpha = 0.92;
                ctx.fillRect(sx, sy - 15, stripWidth, 5 * dy + 15);
                ctx.globalAlpha = 1;
                ctx.fillStyle = colors.text;
                ctx.fillText("Preview", sx + 3, sy - 7, stripWidth - 6);
                for (let i = 0; i < 5; i++) {
                  const top = sy + (inverted ? i : 4 - i) * dy;
                  const a = Math.min(h, Math.max(0, edges[i])),
                    b = Math.min(h, Math.max(0, edges[i + 1]));
                  ctx.fillStyle = palette[i];
                  ctx.globalAlpha = highlight === i ? 0.3 : 0.11;
                  ctx.fillRect(sx, top, stripWidth, dy - 1);
                  ctx.globalAlpha = 1;
                  ctx.fillText(
                    "ABCDE"[i] +
                      " " +
                      (weights[i] / 100).toFixed(1).replace(/\.0$/, "") +
                      "%",
                    sx + 4,
                    top + dy / 2,
                    stripWidth - 8,
                  );
                  if (Math.abs(b - a) > 0.5) {
                    line(sx - 3, a, sx - 3, b, palette[i], 0.78);
                    line(sx - 8, a, sx - 3, a, palette[i], 0.74);
                  }
                }
              }
            }
          }
          if (width >= 2) {
            line(left, 0, left, h, color, 0.55, [3, 4]);
            if (right < w) line(right, 0, right, h, color, 0.7, [3, 4]);
            line(left, 1, right, 1, color, 0.85);
          }
          if (width > 40) {
            ctx.fillStyle = color;
            ctx.fillText(
              "#" + (focus?.roundSlot ?? live),
              Math.max(4, Math.min(left + 4, w - 44)),
              h - 12,
            );
          }
          const close = focus?.closePriceUsd;
          if (close && close > 0 && reference && reference > 0) {
            const py = y(close),
              oy = y(reference);
            if (py != null && oy != null)
              line(
                left,
                oy,
                right,
                py,
                close >= reference ? colors.ok : colors.danger,
                0.9,
              );
          }
          if (bounds && width >= 3) {
            const levels = bounds.map(y);
            const leftEdge = Math.max(0, left),
              rightEdge = Math.min(w, right),
              labelRight = Math.min(rightEdge, labelLimit);
            const chosen = focus ? focused : current;
            const colorsByRange = [
              colors.danger,
              colors.warn,
              colors.text,
              colors.ok,
              colors.cyan,
            ];
            if (
              levels.every((p): p is number => p !== null && Number.isFinite(p))
            ) {
              const invert = levels[0] < levels[3];
              const edges = [invert ? 0 : h, ...levels, invert ? h : 0];
              for (let i = 0; i < 5; i++) {
                const top = Math.max(0, Math.min(edges[i], edges[i + 1]));
                const bottom = Math.min(h, Math.max(edges[i], edges[i + 1]));
                if (bottom <= top) continue;
                const emphasized = focus
                  ? focus.winningRange === i
                  : highlight === i;
                const pct = chosen?.rangeSol?.[i];
                ctx.fillStyle = colorsByRange[i];
                ctx.globalAlpha = emphasized ? 0.19 : pct ? 0.075 : 0.032;
                ctx.fillRect(leftEdge, top, rightEdge - leftEdge, bottom - top);
                ctx.globalAlpha = 1;
                if (bottom - top >= 14 && labelRight - leftEdge > 16) {
                  const amount = pct ? pct + " SOL" : "";
                  const text =
                    "ABCDE"[i] +
                    (amount &&
                    labelRight - leftEdge > ctx.measureText(amount).width + 24
                      ? " " + amount
                      : "");
                  const labelY =
                    i === 0 || i === 4
                      ? Math.min(
                          bottom - 7,
                          Math.max(top + 7, edges[i === 0 ? 1 : 4]),
                        )
                      : (top + bottom) / 2;
                  const labelWidth = ctx.measureText(text).width;
                  ranges.push({
                    x: labelRight - labelWidth - 4,
                    y: labelY,
                    w: labelWidth,
                    i,
                  });
                  ctx.fillText(
                    text,
                    labelRight - ctx.measureText(text).width - 4,
                    labelY,
                  );
                }
              }
              for (const p of levels)
                line(leftEdge, p, rightEdge, p, colors.text, 0.42, [2, 3]);
            }
          }
        }
      }
      // Preserve the visible label under pan, including a queued round beyond the last bar.
      const put = (
        slot: number,
        txt: string,
        anchor: number,
        color: string,
        clickable: boolean,
      ) => {
        const width = Math.min(
          w - 12,
          Math.ceil(ctx.measureText(txt).width) + 14,
        );
        const left = Math.max(6, Math.min(w - width - 6, anchor - 10));
        for (let top = 40; top <= Math.min(88, h - 23); top += 23) {
          if (
            hits.some(
              (a) =>
                a.top === top &&
                a.left < left + width + 4 &&
                left < a.left + a.width + 4,
            )
          )
            continue;
          hits.push({ left, top, width, slot: clickable ? slot : 0 });
          ctx.fillStyle = colors.surface;
          ctx.strokeStyle = color;
          ctx.lineWidth = 1;
          ctx.beginPath();
          ctx.roundRect(left + 0.5, top + 0.5, width, 19, 4);
          ctx.fill();
          ctx.stroke();
          ctx.fillStyle = color;
          ctx.fillText(txt, left + 7, top + 10, width - 12);
          return;
        }
      };
      if (focus && closed) {
        const m = focused;
        const code = Number.isInteger(focus.winningRange)
          ? "ABCDE"[focus.winningRange]
          : null;
        const caption = m
          ? positionText(m)
          : [
              "#" + focus.roundSlot,
              code,
              Number.isFinite(focus.moveBps)
                ? (focus.moveBps / 100).toFixed(2) + "%"
                : "",
            ]
              .filter(Boolean)
              .join(" · ");
        put(
          focus.roundSlot,
          caption + (clearFocus ? "  ×" : ""),
          16,
          colors.cyan,
          !!clearFocus || !!m,
        );
      }
      for (const m of sorted) {
        const queued = m.kind === "queued" || m.kind === "active";
        const settled = m.kind === "settled";
        if (m === focused || !(settled ? closed : queued ? orders : positions))
          continue;
        const at = x(m.time);
        if (at == null || at < 0 || !Number.isFinite(at)) continue;
        if (
          at > w &&
          (!queued ||
            !round ||
            m.roundSlot !== round.roundSlot ||
            (x(start) ?? Infinity) > w)
        )
          continue;
        const color = settled
          ? m.changeBeforeFees?.startsWith("−")
            ? colors.danger
            : m.changeBeforeFees
              ? colors.ok
              : colors.text
          : queued
            ? colors.warn
            : colors.cyan;
        put(m.roundSlot, positionText(m), Math.min(w, at), color, true);
        if (settled && at <= w) {
          const until = x(m.time + 600);
          if (until != null && until - at >= 2) {
            line(at, h - 3, until, h - 3, color, 0.9);
            line(at, 0, at, h, color, 0.23, [2, 4]);
            line(until, 0, until, h, color, 0.23, [2, 4]);
          }
        }
      }
    },
  };
}
