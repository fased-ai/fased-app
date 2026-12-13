import { formatMarketPrice, venueDisplayName } from "../../market-data";
import type { ChartTimezoneId } from "./chart-appearance";

export const CHART_SNAPSHOT_PREFS_KEY = "fased.chart.snapshot.prefs.v1";

export interface ChartSnapshotPrefs {
  hidePositions: boolean;
  includeHeader: boolean;
  includeBrand: boolean;
}

export const DEFAULT_CHART_SNAPSHOT_PREFS: ChartSnapshotPrefs = {
  hidePositions: false,
  includeHeader: true,
  includeBrand: true,
};

export function loadChartSnapshotPrefs(): ChartSnapshotPrefs {
  try {
    const raw = localStorage.getItem(CHART_SNAPSHOT_PREFS_KEY);
    if (!raw) return { ...DEFAULT_CHART_SNAPSHOT_PREFS };
    const parsed = JSON.parse(raw) as Partial<ChartSnapshotPrefs>;
    return {
      hidePositions: Boolean(parsed.hidePositions),
      includeHeader: parsed.includeHeader !== false,
      includeBrand: parsed.includeBrand !== false,
    };
  } catch {
    return { ...DEFAULT_CHART_SNAPSHOT_PREFS };
  }
}

export function saveChartSnapshotPrefs(prefs: ChartSnapshotPrefs): void {
  try {
    localStorage.setItem(CHART_SNAPSHOT_PREFS_KEY, JSON.stringify(prefs));
  } catch {
    /* ignore storage quota errors */
  }
}

// Exact vector silhouette of web/src/assets/fased-logo.svg (1024x1024 viewBox, evenodd).
const FASED_VISOR_SVG_PATH =
  "M 501 64.680 C 398.727 68.121, 303.198 118.670, 240.500 202.523 C 207.575 246.557, 186.023 296.254, 176.005 351.242 L 174.777 357.983 170.638 359.026 C 138.268 367.182, 115.655 387.731, 104.891 418.771 C 100.462 431.543, 100.012 439.686, 100.006 507.178 C 100 575.646, 100.289 580.675, 105.082 595.500 C 115.504 627.734, 141.700 650.078, 177.190 657.006 C 182.754 658.092, 182.917 658.220, 184.599 662.808 C 207.655 725.711, 251.222 783.456, 306.811 824.795 C 337.999 847.988, 377.288 867.543, 413.616 877.955 C 452.104 888.986, 480.488 892.640, 520.496 891.711 C 546.781 891.101, 566.229 888.687, 590 883.084 C 653.663 868.078, 709.969 836.347, 757.094 788.917 C 790.575 755.220, 815.945 716.546, 836.832 667.365 L 840.597 658.500 846.048 657.259 C 868.914 652.054, 882.882 644.379, 897.079 629.218 C 908.082 617.468, 915.308 604.239, 919.662 587.871 C 921.156 582.254, 921.396 573.625, 921.695 515 C 922.071 441.441, 921.638 432.773, 916.881 418.500 C 906.997 388.847, 884.733 368.044, 853 358.810 C 847.988 357.351, 848.809 359.225, 844.536 339.500 C 830.140 273.040, 798.803 215.008, 750.820 165.949 C 726.216 140.792, 693.387 116.710, 661 100.058 C 635.640 87.020, 599.912 75.063, 570 69.604 C 551.178 66.169, 520.920 64.009, 501 64.680 M 233.147 472.031 C 224.180 473.885, 214.881 481.579, 210.826 490.500 C 207.662 497.462, 207.701 507.536, 210.919 514.770 C 213.964 521.615, 222.202 529.213, 229.238 531.666 C 234.302 533.431, 244.935 533.487, 512 533.146 L 789.500 532.792 795.247 530.261 C 808.075 524.610, 815.373 510.817, 812.828 497.032 C 811.468 489.668, 809.038 485.211, 803.699 480.290 C 795.165 472.424, 795.805 472.559, 764.500 472 C 712.854 471.078, 237.625 471.106, 233.147 472.031";

export interface SnapshotPalette {
  isLight: boolean;
  bg: string;
  surface: string;
  raised: string;
  border: string;
  text: string;
  text2: string;
  muted: string;
  ok: string;
  danger: string;
  brandStart: string;
  brandEnd: string;
}

export function resolveSnapshotPalette(
  forceTheme?: "dark" | "light",
): SnapshotPalette {
  const isDocAvailable = typeof document !== "undefined";
  const root = isDocAvailable ? document.documentElement : null;
  const isLight =
    forceTheme === "light"
      ? true
      : forceTheme === "dark"
        ? false
        : root?.dataset.theme === "light";
  const style =
    isDocAvailable && root && typeof getComputedStyle === "function"
      ? getComputedStyle(root)
      : null;
  const readVar = (name: string, fallback: string) =>
    style?.getPropertyValue(name).trim() || fallback;

  if (isLight) {
    return {
      isLight: true,
      bg: readVar("--wt-bg", "#F3F4F7"),
      surface: readVar("--wt-surface", "#FFFFFF"),
      raised: readVar("--wt-raised", "#F1F3F6"),
      border: readVar("--wt-border", "rgba(15, 23, 42, 0.10)"),
      text: readVar("--wt-text", "#0F172A"),
      text2: readVar("--wt-text-2", "#334155"),
      muted: readVar("--wt-muted", "#64748B"),
      ok: readVar("--wt-ok", "#0D9488"),
      danger: readVar("--wt-danger", "#DC2626"),
      brandStart: "#0D9488",
      brandEnd: "#0284C7",
    };
  }
  return {
    isLight: false,
    bg: readVar("--wt-bg", "#0A0C10"),
    surface: readVar("--wt-surface", "#0F1218"),
    raised: readVar("--wt-raised", "#161A22"),
    border: readVar("--wt-border", "rgba(255, 255, 255, 0.08)"),
    text: readVar("--wt-text", "#F1F5F9"),
    text2: readVar("--wt-text-2", "#CBD5E1"),
    muted: readVar("--wt-muted", "#8B95A7"),
    ok: readVar("--wt-ok", "#2FB88C"),
    danger: readVar("--wt-danger", "#E0566F"),
    brandStart: "#12E7C5",
    brandEnd: "#12CFFF",
  };
}

export function formatSnapshotTimestamp(
  now: Date,
  timezone: ChartTimezoneId = "UTC",
): string {
  const tz = timezone === "local" ? undefined : timezone;
  try {
    const parts = new Intl.DateTimeFormat("en-GB", {
      year: "numeric",
      month: "short",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
      ...(tz ? { timeZone: tz } : {}),
    }).formatToParts(now);
    const get = (t: string) => parts.find((p) => p.type === t)?.value ?? "";
    const tzLabel =
      timezone === "UTC"
        ? "UTC"
        : timezone === "local"
          ? (() => {
              const offMin = -now.getTimezoneOffset();
              if (offMin === 0) return "UTC";
              const sign = offMin > 0 ? "+" : "-";
              const h = Math.floor(Math.abs(offMin) / 60);
              const m = Math.abs(offMin) % 60;
              return m > 0
                ? `UTC${sign}${h}:${String(m).padStart(2, "0")}`
                : `UTC${sign}${h}`;
            })()
          : timezone.split("/").pop()?.replace(/_/g, " ") || timezone;
    return `${get("day")} ${get("month")} ${get("year")} · ${get("hour")}:${get("minute")} ${tzLabel}`;
  } catch {
    return now.toISOString().slice(0, 16).replace("T", " ") + " UTC";
  }
}

export function buildSnapshotFilename(
  symbol: string,
  interval: string,
  now: Date = new Date(),
): string {
  const safeSym =
    (symbol || "chart")
      .replace(/[^a-zA-Z0-9_-]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 24) || "chart";
  const safeIv =
    (interval || "1h").replace(/[^a-zA-Z0-9_-]+/g, "").slice(0, 8) || "1h";
  const pad = (n: number) => String(n).padStart(2, "0");
  const stamp = `${now.getUTCFullYear()}${pad(now.getUTCMonth() + 1)}${pad(now.getUTCDate())}-${pad(now.getUTCHours())}${pad(now.getUTCMinutes())}`;
  return `fased-${safeSym}-${safeIv}-${stamp}.png`;
}

export interface ChartSnapshotComposeInput {
  sourceCanvas: HTMLCanvasElement;
  symbol: string;
  venue: string;
  interval: string;
  price?: number;
  changePct?: number | null;
  priceLabel?: string;
  activeIndicators?: readonly string[];
  timezone?: ChartTimezoneId;
  hidePositions?: boolean;
  includeHeader?: boolean;
  includeBrand?: boolean;
  dpr?: number;
  now?: Date;
  palette?: SnapshotPalette;
}

export interface ChartSnapshotGeometry {
  logicalW: number;
  logicalH: number;
  physicalW: number;
  physicalH: number;
  dpr: number;
  pad: number;
  headerH: number;
  footerH: number;
  chartX: number;
  chartY: number;
  chartW: number;
  chartH: number;
}

export function computeSnapshotGeometry(input: {
  sourceWidth: number;
  sourceHeight: number;
  includeHeader: boolean;
  includeBrand: boolean;
  dpr?: number;
}): ChartSnapshotGeometry {
  const dpr = Math.max(1, Math.min(2, input.dpr ?? 2));
  const rawW = Math.max(320, input.sourceWidth || 960);
  const rawH = Math.max(200, input.sourceHeight || 540);
  // Treat high-DPI source canvases as logical CSS width clamped cleanly to [680, 1280]
  const deviceRatio =
    typeof window !== "undefined" && window.devicePixelRatio > 0
      ? window.devicePixelRatio
      : 1;
  const estLogicalW = rawW / Math.max(1, deviceRatio);
  const chartW = Math.round(Math.max(680, Math.min(1280, estLogicalW)));
  const chartH = Math.round(
    Math.max(320, Math.min(820, (rawH / rawW) * chartW)),
  );
  const pad = 16;
  const headerH = input.includeHeader ? 46 : 0;
  const footerH = input.includeBrand ? 38 : 0;
  const logicalW = chartW + pad * 2;
  const logicalH = chartH + pad * 2 + headerH + footerH;
  return {
    logicalW,
    logicalH,
    physicalW: Math.round(logicalW * dpr),
    physicalH: Math.round(logicalH * dpr),
    dpr,
    pad,
    headerH,
    footerH,
    chartX: pad,
    chartY: pad + headerH,
    chartW,
    chartH,
  };
}

function drawRoundedRectPath(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
) {
  const rad = Math.min(r, w / 2, h / 2);
  ctx.beginPath();
  ctx.moveTo(x + rad, y);
  ctx.arcTo(x + w, y, x + w, y + h, rad);
  ctx.arcTo(x + w, y + h, x, y + h, rad);
  ctx.arcTo(x, y + h, x, y, rad);
  ctx.arcTo(x, y, x + w, y, rad);
  ctx.closePath();
}

function drawFasedVisorMark(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  size: number,
  palette: SnapshotPalette,
) {
  if (typeof Path2D === "undefined") return;
  ctx.save();
  ctx.translate(x, y);
  const scale = size / 1024;
  ctx.scale(scale, scale);
  const grad = ctx.createLinearGradient(176, 120, 848, 892);
  grad.addColorStop(0, palette.brandStart);
  grad.addColorStop(1, palette.brandEnd);
  ctx.fillStyle = grad;
  const p = new Path2D(FASED_VISOR_SVG_PATH);
  ctx.fill(p, "evenodd");
  ctx.restore();
}

export function composeChartSnapshotCanvas(
  input: ChartSnapshotComposeInput,
): HTMLCanvasElement {
  const includeHeader = input.includeHeader !== false;
  const includeBrand = input.includeBrand !== false;
  const pal = input.palette ?? resolveSnapshotPalette();
  const geom = computeSnapshotGeometry({
    sourceWidth: input.sourceCanvas.width,
    sourceHeight: input.sourceCanvas.height,
    includeHeader,
    includeBrand,
    dpr: input.dpr ?? 2,
  });

  const out = document.createElement("canvas");
  out.width = geom.physicalW;
  out.height = geom.physicalH;
  const ctx = out.getContext("2d");
  if (!ctx) return out;

  ctx.save();
  ctx.scale(geom.dpr, geom.dpr);

  // 1. Outer frame canvas background
  ctx.fillStyle = pal.bg;
  ctx.fillRect(0, 0, geom.logicalW, geom.logicalH);

  // Inner surface card (clean luminance step + subtle 1px hairline)
  const cardX = geom.pad;
  const cardY = geom.pad;
  const cardW = geom.chartW;
  const cardH = geom.headerH + geom.chartH + geom.footerH;
  drawRoundedRectPath(ctx, cardX, cardY, cardW, cardH, 8);
  ctx.fillStyle = pal.surface;
  ctx.fill();
  ctx.strokeStyle = pal.border;
  ctx.lineWidth = 1;
  ctx.stroke();

  // Clip inner sections to card rounded rect
  ctx.save();
  drawRoundedRectPath(ctx, cardX, cardY, cardW, cardH, 8);
  ctx.clip();

  const sansFont =
    'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif';
  const monoFont =
    '"JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, monospace';

  // 2. Top Header Strip (Ticker · TF · Venue · Price · 24h % · Active Indicators · Timestamp)
  if (includeHeader) {
    const midY = cardY + geom.headerH / 2;
    let curX = cardX + 14;
    ctx.textBaseline = "middle";

    // Symbol
    ctx.font = `700 15px ${sansFont}`;
    ctx.fillStyle = pal.text;
    const symText = input.symbol || "CHART";
    ctx.fillText(symText, curX, midY);
    curX += ctx.measureText(symText).width + 8;

    // Interval pill
    ctx.font = `600 11px ${monoFont}`;
    const ivText = input.interval || "1h";
    const ivW = ctx.measureText(ivText).width + 12;
    drawRoundedRectPath(ctx, curX, midY - 10, ivW, 20, 4);
    ctx.fillStyle = pal.raised;
    ctx.fill();
    ctx.fillStyle = pal.text2;
    ctx.fillText(ivText, curX + 6, midY);
    curX += ivW + 8;

    // Venue label
    const venueLabel = venueDisplayName(input.venue || "");
    if (venueLabel) {
      ctx.font = `500 11.5px ${sansFont}`;
      ctx.fillStyle = pal.muted;
      ctx.fillText(venueLabel, curX, midY);
      curX += ctx.measureText(venueLabel).width + 12;
    }

    // Price & 24h %
    const priceStr =
      input.priceLabel?.trim() ||
      (input.price && input.price > 0 ? formatMarketPrice(input.price) : "");
    if (priceStr) {
      ctx.font = `600 13.5px ${monoFont}`;
      ctx.fillStyle = pal.text;
      ctx.fillText(priceStr, curX, midY);
      curX += ctx.measureText(priceStr).width + 8;
    }
    if (
      typeof input.changePct === "number" &&
      Number.isFinite(input.changePct)
    ) {
      const pctText = `${input.changePct >= 0 ? "+" : ""}${input.changePct.toFixed(2)}%`;
      ctx.font = `600 11.5px ${monoFont}`;
      ctx.fillStyle = input.changePct >= 0 ? pal.ok : pal.danger;
      ctx.fillText(pctText, curX, midY);
      curX += ctx.measureText(pctText).width + 10;
    }

    // Timestamp right-aligned
    const stampText = formatSnapshotTimestamp(
      input.now ?? new Date(),
      input.timezone ?? "UTC",
    );
    ctx.font = `500 11px ${monoFont}`;
    const stampW = ctx.measureText(stampText).width;
    const stampX = cardX + cardW - 14 - stampW;
    ctx.fillStyle = pal.muted;
    ctx.fillText(stampText, stampX, midY);

    // Optional active indicator chips (only if room remains left of timestamp)
    const inds = (input.activeIndicators ?? []).filter(Boolean).slice(0, 3);
    for (const ind of inds) {
      const label = ind.length > 18 ? `${ind.slice(0, 17)}…` : ind;
      ctx.font = `500 10.5px ${sansFont}`;
      const chipW = ctx.measureText(label).width + 12;
      if (curX + chipW + 14 > stampX) break;
      drawRoundedRectPath(ctx, curX, midY - 9, chipW, 18, 4);
      ctx.fillStyle = pal.raised;
      ctx.fill();
      ctx.fillStyle = pal.muted;
      ctx.fillText(label, curX + 6, midY);
      curX += chipW + 6;
    }

    // Bottom hairline separating header from chart
    ctx.strokeStyle = pal.border;
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(cardX, cardY + geom.headerH - 0.5);
    ctx.lineTo(cardX + cardW, cardY + geom.headerH - 0.5);
    ctx.stroke();
  }

  // 3. Chart Canvas Body
  ctx.imageSmoothingEnabled = true;
  ctx.imageSmoothingQuality = "high";
  ctx.drawImage(
    input.sourceCanvas,
    0,
    0,
    input.sourceCanvas.width,
    input.sourceCanvas.height,
    geom.chartX,
    geom.chartY,
    geom.chartW,
    geom.chartH,
  );

  // 4. Bottom Brand Signature Bar (Mint→Cyan Fased visor + Fased · fased.ai)
  if (includeBrand) {
    const footY = geom.chartY + geom.chartH;
    const midY = footY + geom.footerH / 2;
    ctx.fillStyle = pal.surface;
    ctx.fillRect(cardX, footY, cardW, geom.footerH);
    ctx.strokeStyle = pal.border;
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(cardX, footY + 0.5);
    ctx.lineTo(cardX + cardW, footY + 0.5);
    ctx.stroke();

    ctx.textBaseline = "middle";
    if (input.hidePositions) {
      ctx.font = `500 11px ${sansFont}`;
      ctx.fillStyle = pal.muted;
      ctx.fillText("Positions & PnL hidden", cardX + 14, midY);
    }

    // Right-aligned Fased brand signature
    ctx.font = `500 11.5px ${monoFont}`;
    const domainText = "fased.ai";
    const domainW = ctx.measureText(domainText).width;
    ctx.font = `500 11.5px ${sansFont}`;
    const sepText = " · ";
    const sepW = ctx.measureText(sepText).width;
    ctx.font = `700 12.5px ${sansFont}`;
    const brandText = "Fased";
    const brandW = ctx.measureText(brandText).width;
    const markSize = 18;
    const rightEdge = cardX + cardW - 14;
    const domainX = rightEdge - domainW;
    const sepX = domainX - sepW;
    const brandX = sepX - brandW;
    const markX = brandX - markSize - 6;

    drawFasedVisorMark(ctx, markX, midY - markSize / 2, markSize, pal);
    ctx.font = `700 12.5px ${sansFont}`;
    ctx.fillStyle = pal.text;
    ctx.fillText(brandText, brandX, midY);
    ctx.font = `500 11.5px ${sansFont}`;
    ctx.fillStyle = pal.muted;
    ctx.fillText(sepText, sepX, midY);
    ctx.font = `500 11.5px ${monoFont}`;
    ctx.fillStyle = pal.text2;
    ctx.fillText(domainText, domainX, midY);
  }

  ctx.restore();
  ctx.restore();
  return out;
}

export function canvasToPngBlob(canvas: HTMLCanvasElement): Promise<Blob> {
  return new Promise((resolve, reject) => {
    if (typeof canvas.toBlob === "function") {
      canvas.toBlob((blob) => {
        if (blob) resolve(blob);
        else reject(new Error("Canvas export returned empty PNG blob"));
      }, "image/png");
      return;
    }
    try {
      const url = canvas.toDataURL("image/png");
      const base64 = url.split(",")[1] || "";
      const bin = atob(base64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      resolve(new Blob([bytes], { type: "image/png" }));
    } catch (err) {
      reject(err);
    }
  });
}

export function downloadChartSnapshotPng(
  canvas: HTMLCanvasElement,
  filename: string,
): void {
  const url = canvas.toDataURL("image/png");
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
}

export async function copyChartSnapshotToClipboard(
  canvas: HTMLCanvasElement,
  fallbackFilename: string,
): Promise<"copied" | "downloaded"> {
  if (
    typeof navigator !== "undefined" &&
    navigator.clipboard &&
    typeof navigator.clipboard.write === "function" &&
    typeof ClipboardItem !== "undefined"
  ) {
    try {
      const blob = await canvasToPngBlob(canvas);
      await navigator.clipboard.write([
        new ClipboardItem({ "image/png": blob }),
      ]);
      return "copied";
    } catch {
      /* fall back cleanly to PNG download if clipboard write is blocked */
    }
  }
  downloadChartSnapshotPng(canvas, fallbackFilename);
  return "downloaded";
}

// Compresses a composed chart snapshot into a bounded data URL <= maxBytes (default 240 KiB, inside Go's 256 KiB cap).
export function canvasToBoundedJournalDataUrl(
  canvas: HTMLCanvasElement,
  maxBytes = 240_000,
): string {
  const scaleSteps = [1280, 960, 760];
  const qualitySteps = [0.86, 0.72, 0.58, 0.44];
  for (const maxW of scaleSteps) {
    const scale = canvas.width > maxW ? maxW / canvas.width : 1;
    const targetW = Math.max(1, Math.round(canvas.width * scale));
    const targetH = Math.max(1, Math.round(canvas.height * scale));
    let work = canvas;
    if (scale < 1) {
      const tmp = document.createElement("canvas");
      tmp.width = targetW;
      tmp.height = targetH;
      const tctx = tmp.getContext("2d");
      if (tctx) {
        tctx.imageSmoothingEnabled = true;
        tctx.imageSmoothingQuality = "high";
        tctx.drawImage(canvas, 0, 0, targetW, targetH);
        work = tmp;
      }
    }
    for (const q of qualitySteps) {
      const dataUrl = work.toDataURL("image/jpeg", q);
      if (dataUrl.length <= maxBytes && dataUrl.startsWith("data:image/")) {
        return dataUrl;
      }
    }
  }
  return canvas.toDataURL("image/jpeg", 0.35).slice(0, maxBytes);
}
