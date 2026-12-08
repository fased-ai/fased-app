import type { Candle } from "../../market-data";

export type VolumeProfileMode = "off" | "visible" | "session";

export type VolumeProfileRow = {
  price: number;
  buyVol: number;
  sellVol: number;
  totalVol: number;
  inValueArea: boolean;
  isPoc: boolean;
  isHvn: boolean;
  isLvn: boolean;
};

export type VolumeProfileResult = {
  mode: "visible" | "session";
  startTime: number;
  endTime: number;
  stepSize: number;
  poc: number;
  vah: number;
  val: number;
  totalVolume: number;
  maxRowVolume: number;
  hvnPrices: number[];
  lvnPrices: number[];
  rows: VolumeProfileRow[];
};

export function selectProfileCandles(
  candles: readonly Candle[],
  mode: "visible" | "session",
): Candle[] {
  if (candles.length === 0) return [];
  if (mode === "visible") return [...candles];
  const lastTime = candles[candles.length - 1].time;
  const sessionStart = Math.floor(lastTime / 86400) * 86400;
  const sessionBars = candles.filter((c) => c.time >= sessionStart);
  return sessionBars.length >= 3 ? sessionBars : candles.slice(-24);
}

export function computeVolumeProfile(
  candles: readonly Candle[],
  mode: "visible" | "session",
  bins = 40,
): VolumeProfileResult | null {
  const scoped = selectProfileCandles(candles, mode);
  if (scoped.length === 0) return null;

  let minP = Infinity;
  let maxP = -Infinity;
  for (const c of scoped) {
    if (Number.isFinite(c.low) && c.low > 0) minP = Math.min(minP, c.low);
    if (Number.isFinite(c.high) && c.high > 0) maxP = Math.max(maxP, c.high);
  }
  if (!Number.isFinite(minP) || !Number.isFinite(maxP) || minP <= 0) {
    return null;
  }
  if (maxP <= minP) {
    maxP = minP + Math.max(minP * 0.005, 1e-6);
  }

  const binCount = Math.max(8, Math.min(80, Math.round(bins)));
  const stepSize = Math.max((maxP - minP) / binCount, 1e-8);
  const buyBins = new Float64Array(binCount);
  const sellBins = new Float64Array(binCount);

  for (const c of scoped) {
    const vol = Number.isFinite(c.volume) && c.volume > 0 ? c.volume : 0;
    if (vol <= 0) continue;

    let buyVol: number;
    let sellVol: number;
    if (
      typeof c.buyVolume === "number" &&
      typeof c.sellVolume === "number" &&
      c.buyVolume + c.sellVolume > 0
    ) {
      const scale = vol / (c.buyVolume + c.sellVolume);
      buyVol = c.buyVolume * scale;
      sellVol = c.sellVolume * scale;
    } else {
      const span = Math.max(c.high - c.low, stepSize);
      const ratio =
        c.high > c.low
          ? Math.max(0.15, Math.min(0.85, (c.close - c.low) / span))
          : 0.5;
      buyVol = vol * ratio;
      sellVol = vol - buyVol;
    }

    const loIdx = Math.max(
      0,
      Math.min(binCount - 1, Math.floor((c.low - minP) / stepSize)),
    );
    const hiIdx = Math.max(
      loIdx,
      Math.min(binCount - 1, Math.floor((c.high - minP) / stepSize)),
    );
    const spanCount = hiIdx - loIdx + 1;
    const midIdx = (loIdx + hiIdx) * 0.5;
    let totalWeight = 0;
    const weights: number[] = [];
    for (let i = loIdx; i <= hiIdx; i++) {
      // Slight triangular weighting around candle body/midpoint
      const dist = Math.abs(i - midIdx);
      const w = Math.max(0.4, 1.25 - dist / Math.max(spanCount, 1));
      weights.push(w);
      totalWeight += w;
    }
    for (let k = 0; k < weights.length; k++) {
      const frac = totalWeight > 0 ? weights[k] / totalWeight : 1 / spanCount;
      buyBins[loIdx + k] += buyVol * frac;
      sellBins[loIdx + k] += sellVol * frac;
    }
  }

  let totalVolume = 0;
  let pocIdx = 0;
  let maxRowVolume = 0;
  const totals: number[] = [];
  for (let i = 0; i < binCount; i++) {
    const t = buyBins[i] + sellBins[i];
    totals.push(t);
    totalVolume += t;
    if (t > maxRowVolume) {
      maxRowVolume = t;
      pocIdx = i;
    }
  }
  if (totalVolume <= 0) return null;

  // 70% Value Area expansion starting at POC
  const targetVA = totalVolume * 0.7;
  let covered = totals[pocIdx];
  let lowIdx = pocIdx;
  let highIdx = pocIdx;
  while (covered < targetVA && (lowIdx > 0 || highIdx + 1 < binCount)) {
    const leftVol = lowIdx > 0 ? totals[lowIdx - 1] : -1;
    const rightVol = highIdx + 1 < binCount ? totals[highIdx + 1] : -1;
    if (rightVol >= leftVol && highIdx + 1 < binCount) {
      highIdx += 1;
      covered += totals[highIdx];
    } else if (lowIdx > 0) {
      lowIdx -= 1;
      covered += totals[lowIdx];
    } else {
      break;
    }
  }

  // HVN (>= mean + 1 stdDev & local peak) and LVN (<= mean * 0.45 & interior local valley)
  const nonZero = totals.filter((v) => v > 0);
  const mean =
    nonZero.length > 0
      ? nonZero.reduce((a, b) => a + b, 0) / nonZero.length
      : 0;
  const variance =
    nonZero.length > 0
      ? nonZero.reduce((acc, v) => acc + (v - mean) ** 2, 0) / nonZero.length
      : 0;
  const stdDev = Math.sqrt(variance);
  const hvnThreshold = mean + stdDev;
  const lvnThreshold = mean * 0.45;

  const hvnPrices: number[] = [];
  const lvnPrices: number[] = [];
  const rows: VolumeProfileRow[] = [];

  for (let i = 0; i < binCount; i++) {
    const t = totals[i];
    if (t <= 0) continue;
    const price = minP + (i + 0.5) * stepSize;
    const prev = i > 0 ? totals[i - 1] : 0;
    const next = i + 1 < binCount ? totals[i + 1] : 0;
    const isHvn = t >= hvnThreshold && t >= prev && t >= next;
    const isLvn =
      i > lowIdx && i < highIdx && t <= lvnThreshold && t <= prev && t <= next;
    if (isHvn) hvnPrices.push(price);
    if (isLvn) lvnPrices.push(price);
    rows.push({
      price,
      buyVol: buyBins[i],
      sellVol: sellBins[i],
      totalVol: t,
      inValueArea: i >= lowIdx && i <= highIdx,
      isPoc: i === pocIdx,
      isHvn,
      isLvn,
    });
  }

  return {
    mode,
    startTime: scoped[0].time,
    endTime: scoped[scoped.length - 1].time,
    stepSize,
    poc: minP + (pocIdx + 0.5) * stepSize,
    vah: minP + (highIdx + 0.5) * stepSize,
    val: minP + (lowIdx + 0.5) * stepSize,
    totalVolume,
    maxRowVolume,
    hvnPrices,
    lvnPrices,
    rows,
  };
}
