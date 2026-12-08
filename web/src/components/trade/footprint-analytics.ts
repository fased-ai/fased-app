import type {
  FootprintBar,
  FootprintLevel,
  StackedImbalanceZone,
} from "../../market-data";

export type FootprintTickMult = 1 | 2 | 5 | 10;
export type FootprintDisplayMode = "bid_ask" | "delta" | "imbalance";

function computeBarValueArea(
  levels: readonly FootprintLevel[],
  fallbackPrice: number,
): { vpoc: number; vah: number; val: number } {
  if (levels.length === 0) {
    return { vpoc: fallbackPrice, vah: fallbackPrice, val: fallbackPrice };
  }
  let pocIdx = 0;
  let totalVol = 0;
  for (let i = 0; i < levels.length; i++) {
    totalVol += levels[i].totalVol;
    if (levels[i].totalVol > levels[pocIdx].totalVol) {
      pocIdx = i;
    }
  }
  const vpoc = levels[pocIdx].price;
  if (totalVol <= 0) {
    return { vpoc, vah: vpoc, val: vpoc };
  }
  const target = totalVol * 0.7;
  let covered = levels[pocIdx].totalVol;
  let lowIdx = pocIdx;
  let highIdx = pocIdx;
  while (covered < target && (lowIdx > 0 || highIdx + 1 < levels.length)) {
    const leftVol = lowIdx > 0 ? levels[lowIdx - 1].totalVol : -1;
    const rightVol =
      highIdx + 1 < levels.length ? levels[highIdx + 1].totalVol : -1;
    if (rightVol >= leftVol && highIdx + 1 < levels.length) {
      highIdx += 1;
      covered += levels[highIdx].totalVol;
    } else if (lowIdx > 0) {
      lowIdx -= 1;
      covered += levels[lowIdx].totalVol;
    } else {
      break;
    }
  }
  return {
    vpoc,
    vah: levels[highIdx].price,
    val: levels[lowIdx].price,
  };
}

export function detectStackedImbalances(
  levels: readonly FootprintLevel[],
  minConsecutive = 3,
): StackedImbalanceZone[] {
  if (levels.length < minConsecutive) return [];
  const zones: StackedImbalanceZone[] = [];

  const scan = (
    side: "buy" | "sell",
    pred: (lv: FootprintLevel) => boolean,
  ) => {
    let runStart = -1;
    for (let i = 0; i <= levels.length; i++) {
      if (i < levels.length && pred(levels[i])) {
        if (runStart < 0) runStart = i;
        continue;
      }
      if (runStart >= 0 && i - runStart >= minConsecutive) {
        zones.push({
          side,
          startPrice: levels[runStart].price,
          endPrice: levels[i - 1].price,
          count: i - runStart,
        });
      }
      runStart = -1;
    }
  };

  scan("buy", (lv) => Boolean(lv.buyImbalance));
  scan("sell", (lv) => Boolean(lv.sellImbalance));
  return zones;
}

export function enrichBarLevels(
  rawLevels: readonly FootprintLevel[],
  bar: Pick<FootprintBar, "close" | "volume" | "delta">,
  imbalanceRatio = 3,
): {
  levels: FootprintLevel[];
  vpoc: number;
  vah: number;
  val: number;
  unfinishedHigh: boolean;
  unfinishedLow: boolean;
  stackedImbalances: StackedImbalanceZone[];
} {
  const sorted = [...rawLevels]
    .map((lv) => ({
      ...lv,
      delta: lv.askVol - lv.bidVol,
      totalVol: lv.askVol + lv.bidVol,
      buyImbalance: false,
      sellImbalance: false,
    }))
    .sort((a, b) => a.price - b.price);

  const barVol = sorted.reduce((acc, lv) => acc + lv.totalVol, 0);
  const minImbVol = Math.max(barVol * 0.01, 1e-8);

  for (let i = 0; i < sorted.length; i++) {
    if (i >= 1) {
      const diagBid = sorted[i - 1].bidVol;
      if (
        sorted[i].askVol >= minImbVol &&
        ((diagBid === 0 && sorted[i].askVol >= minImbVol * imbalanceRatio) ||
          (diagBid > 0 && sorted[i].askVol >= imbalanceRatio * diagBid))
      ) {
        sorted[i].buyImbalance = true;
      }
    }
    if (i + 1 < sorted.length) {
      const diagAsk = sorted[i + 1].askVol;
      if (
        sorted[i].bidVol >= minImbVol &&
        ((diagAsk === 0 && sorted[i].bidVol >= minImbVol * imbalanceRatio) ||
          (diagAsk > 0 && sorted[i].bidVol >= imbalanceRatio * diagAsk))
      ) {
        sorted[i].sellImbalance = true;
      }
    }
  }

  const va = computeBarValueArea(sorted, bar.close);
  const unfinishedLow =
    sorted.length >= 2 && sorted[0].bidVol > 0 && sorted[0].askVol > 0;
  const unfinishedHigh =
    sorted.length >= 2 &&
    sorted[sorted.length - 1].bidVol > 0 &&
    sorted[sorted.length - 1].askVol > 0;

  return {
    levels: sorted,
    vpoc: va.vpoc,
    vah: va.vah,
    val: va.val,
    unfinishedHigh,
    unfinishedLow,
    stackedImbalances: detectStackedImbalances(sorted, 3),
  };
}

export function aggregateFootprintBars(
  bars: readonly FootprintBar[],
  baseStep: number,
  tickMult: FootprintTickMult = 1,
  imbalanceRatio = 3,
): FootprintBar[] {
  if (bars.length === 0) return [];
  const mult = Math.max(1, tickMult);
  const effStep = baseStep > 0 ? baseStep * mult : 0;

  return bars.map((bar) => {
    let targetLevels: FootprintLevel[] = bar.levels;
    if (mult > 1 && effStep > 0) {
      const buckets = new Map<number, FootprintLevel>();
      for (const lv of bar.levels) {
        const idx = Math.round(lv.price / effStep);
        const existing = buckets.get(idx);
        if (existing) {
          existing.bidVol += lv.bidVol;
          existing.askVol += lv.askVol;
          existing.totalVol += lv.bidVol + lv.askVol;
          existing.delta = existing.askVol - existing.bidVol;
        } else {
          buckets.set(idx, {
            price: idx * effStep,
            bidVol: lv.bidVol,
            askVol: lv.askVol,
            delta: lv.askVol - lv.bidVol,
            totalVol: lv.bidVol + lv.askVol,
          });
        }
      }
      targetLevels = Array.from(buckets.values());
    }

    const enriched = enrichBarLevels(targetLevels, bar, imbalanceRatio);
    return {
      ...bar,
      maxDelta:
        typeof bar.maxDelta === "number" && Number.isFinite(bar.maxDelta)
          ? bar.maxDelta
          : Math.max(0, bar.delta),
      minDelta:
        typeof bar.minDelta === "number" && Number.isFinite(bar.minDelta)
          ? bar.minDelta
          : Math.min(0, bar.delta),
      vpoc: mult > 1 ? enriched.vpoc : bar.vpoc || enriched.vpoc,
      vah: mult > 1 ? enriched.vah : bar.vah || enriched.vah,
      val: mult > 1 ? enriched.val : bar.val || enriched.val,
      unfinishedHigh:
        mult === 1 && typeof bar.unfinishedHigh === "boolean"
          ? bar.unfinishedHigh
          : enriched.unfinishedHigh,
      unfinishedLow:
        mult === 1 && typeof bar.unfinishedLow === "boolean"
          ? bar.unfinishedLow
          : enriched.unfinishedLow,
      stackedImbalances:
        mult === 1 && Array.isArray(bar.stackedImbalances)
          ? bar.stackedImbalances
          : enriched.stackedImbalances,
      levels: enriched.levels,
    };
  });
}
