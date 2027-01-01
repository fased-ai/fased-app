import {
  ingestMarketCandles,
  type Candle,
  type CustomFeedSummary,
  type MarketRequestClient,
} from "../../market-data";

export interface ParsedHistoricalUpload {
  format: "csv" | "json" | "ndjson";
  candles: Candle[];
  skippedRows: number;
  firstTime: number | null;
  lastTime: number | null;
  error?: string;
}

export function parseUploadTimestampSec(raw: unknown): number | null {
  if (typeof raw === "number" && (!Number.isFinite(raw) || raw < 1))
    return null;
  if (typeof raw !== "string" && typeof raw !== "number") return null;
  const s = String(raw)
    .trim()
    .replace(/^["']|["']$/g, "");
  if (/^\d+(\.\d+)?$/.test(s)) {
    // Slice integer text before conversion so a nanosecond fraction cannot
    // round up into the next second.
    const digits = s.split(".")[0].replace(/^0+/, "");
    if (!digits || digits.length > 19) return null;
    const trim =
      digits.length >= 18
        ? 9
        : digits.length >= 15
          ? 6
          : digits.length >= 12
            ? 3
            : 0;
    return Number(digits.slice(0, digits.length - trim));
  }
  // Match the backend's UTC date and space-separated legacy formats.
  // ISO clock times need an offset to distinguish repeated local hours.
  let iso = s;
  if (/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}(:\d{2})?$/.test(s))
    iso = s.replace(" ", "T") + "Z";
  else if (
    !/^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:?\d{2}))?$/.test(
      s,
    )
  )
    return null;
  // Date.parse silently carries a nonexistent day into the next month.
  const date = iso.slice(0, 10);
  const day = new Date(date);
  if (
    !Number.isFinite(day.getTime()) ||
    day.toISOString().slice(0, 10) !== date
  )
    return null;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) && parsed >= 1000
    ? Math.floor(parsed / 1000)
    : null;
}

function normalizeParsedCandles(raw: Candle[]): Candle[] | null {
  const byTs = new Map<number, Candle>();
  for (const c of raw) {
    if (
      !Number.isFinite(c.time) ||
      c.time <= 0 ||
      !Number.isFinite(c.open) ||
      c.open <= 0 ||
      !Number.isFinite(c.high) ||
      c.high <= 0 ||
      !Number.isFinite(c.low) ||
      c.low <= 0 ||
      !Number.isFinite(c.close) ||
      c.close <= 0 ||
      c.low > c.high ||
      c.low > c.open ||
      c.low > c.close ||
      c.high < c.open ||
      c.high < c.close
    ) {
      continue;
    }
    const old = byTs.get(c.time);
    if (
      old &&
      (old.open !== c.open ||
        old.close !== c.close ||
        old.low !== c.low ||
        old.high !== c.high ||
        old.volume !== c.volume ||
        old.buyVolume !== c.buyVolume ||
        old.sellVolume !== c.sellVolume ||
        old.trades !== c.trades ||
        old.availableAt !== c.availableAt)
    )
      return null;
    byTs.set(c.time, {
      ...c,
      volume: Number.isFinite(c.volume) && c.volume >= 0 ? c.volume : 0,
    });
  }
  return Array.from(byTs.values()).sort((a, b) => a.time - b.time);
}

function parseCandleObjectOrTuple(item: unknown): Candle | null {
  if (Array.isArray(item)) {
    if (item.length < 5) return null;
    const t = parseUploadTimestampSec(item[0]);
    const o = Number(item[1]);
    const h = Number(item[2]);
    const l = Number(item[3]);
    const c = Number(item[4]);
    const v = item.length >= 6 ? Number(item[5]) : 0;
    if (t === null) return null;
    return {
      time: t,
      open: o,
      high: h,
      low: l,
      close: c,
      volume: Number.isFinite(v) ? v : 0,
    };
  }
  if (item && typeof item === "object") {
    const rec = item as Record<string, unknown>;
    const t = parseUploadTimestampSec(
      rec.time ?? rec.t ?? rec.timestamp ?? rec.ts ?? rec.date ?? rec.open_time,
    );
    const o = Number(rec.open ?? rec.o);
    const h = Number(rec.high ?? rec.h);
    const l = Number(rec.low ?? rec.l);
    const c = Number(rec.close ?? rec.c);
    const v = Number(rec.volume ?? rec.vol ?? rec.v ?? 0);
    if (t === null) return null;
    const buyVol = Number(rec.buyVolume ?? rec.buy_volume);
    const sellVol = Number(rec.sellVolume ?? rec.sell_volume);
    const trades = Number(rec.trades ?? rec.count);
    const published = rec.availableAt ?? rec.available_at;
    const availableAt = parseUploadTimestampSec(published);
    if (published != null && (availableAt == null || availableAt < t))
      return null;
    return {
      time: t,
      open: o,
      high: h,
      low: l,
      close: c,
      volume: Number.isFinite(v) && v >= 0 ? v : 0,
      ...(availableAt != null ? { availableAt } : {}),
      ...(Number.isFinite(buyVol) && buyVol >= 0 ? { buyVolume: buyVol } : {}),
      ...(Number.isFinite(sellVol) && sellVol >= 0
        ? { sellVolume: sellVol }
        : {}),
      ...(Number.isFinite(trades) && trades >= 0
        ? { trades: Math.floor(trades) }
        : {}),
    };
  }
  return null;
}

export function parseHistoricalUploadText(
  text: string,
): ParsedHistoricalUpload {
  const trim = text.trim();
  if (!trim) {
    return {
      format: "csv",
      candles: [],
      skippedRows: 0,
      firstTime: null,
      lastTime: null,
      error: "Paste or select a CSV, JSON, or NDJSON file.",
    };
  }

  // JSON array or { candles: [...] }
  if (trim.startsWith("[") || (trim.startsWith("{") && !trim.includes("\n"))) {
    try {
      const parsed = JSON.parse(trim) as unknown;
      const list = Array.isArray(parsed)
        ? parsed
        : parsed &&
            typeof parsed === "object" &&
            Array.isArray((parsed as { candles?: unknown[] }).candles)
          ? (parsed as { candles: unknown[] }).candles
          : [parsed];
      const raw: Candle[] = [];
      let skipped = 0;
      for (const item of list) {
        const c = parseCandleObjectOrTuple(item);
        if (c) raw.push(c);
        else skipped++;
      }
      const candles = normalizeParsedCandles(raw);
      if (!candles)
        return {
          format: "json",
          candles: [],
          skippedRows: skipped,
          firstTime: null,
          lastTime: null,
          error:
            "Conflicting candles have the same time. Resolve duplicates before import.",
        };
      return {
        format: "json",
        candles,
        skippedRows: skipped + (raw.length - candles.length),
        firstTime: candles[0]?.time ?? null,
        lastTime: candles[candles.length - 1]?.time ?? null,
        ...(candles.length === 0
          ? { error: "No valid OHLCV rows found in JSON." }
          : {}),
      };
    } catch {
      return {
        format: "json",
        candles: [],
        skippedRows: 0,
        firstTime: null,
        lastTime: null,
        error: "Invalid JSON OHLCV syntax.",
      };
    }
  }

  // NDJSON / JSONL lines
  const lines = trim
    .replace(/\r\n/g, "\n")
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l && !l.startsWith("#"));
  if (
    lines.length > 0 &&
    (lines[0].startsWith("{") || lines[0].startsWith("["))
  ) {
    const raw: Candle[] = [];
    let skipped = 0;
    for (const line of lines) {
      try {
        const c = parseCandleObjectOrTuple(JSON.parse(line));
        if (c) raw.push(c);
        else skipped++;
      } catch {
        skipped++;
      }
    }
    const candles = normalizeParsedCandles(raw);
    if (!candles)
      return {
        format: "ndjson",
        candles: [],
        skippedRows: skipped,
        firstTime: null,
        lastTime: null,
        error:
          "Conflicting candles have the same time. Resolve duplicates before import.",
      };
    return {
      format: "ndjson",
      candles,
      skippedRows: skipped + (raw.length - candles.length),
      firstTime: candles[0]?.time ?? null,
      lastTime: candles[candles.length - 1]?.time ?? null,
      ...(candles.length === 0
        ? { error: "No valid NDJSON candle rows found." }
        : {}),
    };
  }

  // CSV / TSV / TradingView / Binance kline / Yahoo Finance
  let timeCol = 0;
  let openCol = 1;
  let highCol = 2;
  let lowCol = 3;
  let closeCol = 4;
  let volCol = 5;
  let buyVolCol = -1;
  let sellVolCol = -1;
  let tradesCol = -1;
  let sawData = false;
  let headerWidth = 0;
  const raw: Candle[] = [];
  let skipped = 0;

  for (const line of lines) {
    const delim = line.includes("\t") ? "\t" : ",";
    const cols = line
      .split(delim)
      .map((s) => s.trim().replace(/^["']|["']$/g, ""));
    if (cols.length < 5 || (headerWidth && cols.length !== headerWidth)) {
      skipped++;
      continue;
    }
    if (!sawData) {
      const lower = cols.map((c) => c.toLowerCase().replace(/\s+/g, "_"));
      const index = (...names: string[]) => {
        const first = lower.findIndex((name) => names.includes(name));
        if (
          first >= 0 &&
          lower.slice(first + 1).some((name) => names.includes(name))
        )
          return -2;
        return first;
      };
      const tIdx = index(
        "time",
        "timestamp",
        "ts",
        "ts_sec",
        "date",
        "datetime",
        "open_time",
        "t",
      );
      const oIdx = index("open", "o"),
        hIdx = index("high", "h"),
        lIdx = index("low", "l"),
        cIdx = index("close", "c");
      if (tIdx !== -1) {
        volCol = index("volume", "vol", "v");
        buyVolCol = index("buy_volume", "buyvolume");
        sellVolCol = index("sell_volume", "sellvolume");
        tradesCol = index("trades", "count", "number_of_trades");
        if (
          headerWidth ||
          Math.min(tIdx, oIdx, hIdx, lIdx, cIdx) < 0 ||
          Math.min(volCol, buyVolCol, sellVolCol, tradesCol) < -1
        )
          return {
            format: "csv",
            candles: [],
            skippedRows: skipped,
            firstTime: null,
            lastTime: null,
            error: "Missing or duplicate CSV columns.",
          };
        headerWidth = cols.length;
        timeCol = tIdx;
        openCol = oIdx;
        highCol = hIdx;
        lowCol = lIdx;
        closeCol = cIdx;
        continue;
      }
    }
    const t = parseUploadTimestampSec(cols[timeCol]);
    if (t === null) {
      skipped++;
      continue;
    }
    sawData = true;
    const o = Number(cols[openCol]);
    const h = Number(cols[highCol]);
    const l = Number(cols[lowCol]);
    const c = Number(cols[closeCol]);
    if (
      [volCol, buyVolCol, sellVolCol, tradesCol].some(
        (i) =>
          i >= 0 &&
          cols[i] &&
          (!Number.isFinite(Number(cols[i])) ||
            Number(cols[i]) < 0 ||
            (i === tradesCol && !Number.isSafeInteger(Number(cols[i])))),
      )
    ) {
      skipped++;
      continue;
    }
    const v = volCol >= 0 && cols[volCol] !== "" ? Number(cols[volCol]) : 0;
    const bv =
      buyVolCol >= 0 && cols[buyVolCol] !== "" ? Number(cols[buyVolCol]) : NaN;
    const sv =
      sellVolCol >= 0 && cols[sellVolCol] !== ""
        ? Number(cols[sellVolCol])
        : NaN;
    const tr =
      tradesCol >= 0 && cols[tradesCol] !== "" ? Number(cols[tradesCol]) : NaN;
    raw.push({
      time: t,
      open: o,
      high: h,
      low: l,
      close: c,
      volume: Number.isFinite(v) && v >= 0 ? v : 0,
      ...(Number.isFinite(bv) && bv >= 0 ? { buyVolume: bv } : {}),
      ...(Number.isFinite(sv) && sv >= 0 ? { sellVolume: sv } : {}),
      ...(Number.isFinite(tr) && tr >= 0 ? { trades: Math.floor(tr) } : {}),
    });
  }
  const candles = normalizeParsedCandles(raw);
  if (!candles)
    return {
      format: "csv",
      candles: [],
      skippedRows: skipped,
      firstTime: null,
      lastTime: null,
      error:
        "Conflicting candles have the same time. Resolve duplicates before import.",
    };
  return {
    format: "csv",
    candles,
    skippedRows: skipped + (raw.length - candles.length),
    firstTime: candles[0]?.time ?? null,
    lastTime: candles[candles.length - 1]?.time ?? null,
    ...(candles.length === 0
      ? { error: "No valid OHLCV rows found in CSV." }
      : {}),
  };
}

export function buildCanonicalCsvTemplate(symbol = "BTC"): string {
  const clean = symbol.trim() || "BTC";
  return [
    `# Historical OHLCV template for ${clean}`,
    "time,open,high,low,close,volume",
    "2026-01-01T00:00:00Z,94000,94500,93800,94250,128.4",
    "2026-01-01T01:00:00Z,94250,94720,94100,94610,96.2",
  ].join("\n");
}

export const historyChunkSize = 1000;
export async function uploadCandlesChunked(
  client: MarketRequestClient,
  params: {
    venue: string;
    symbol: string;
    interval: string;
    candles: Candle[];
    mergeMode?: "fill_missing" | "overwrite";
    chunkSize?: number;
    onProgress?: (uploadedBars: number, totalBars: number) => void;
  },
): Promise<CustomFeedSummary> {
  const size = Number.isFinite(params.chunkSize)
    ? Math.max(100, Math.min(Math.floor(params.chunkSize!), historyChunkSize))
    : historyChunkSize;
  let insertedCount = 0,
    skippedCount = 0;
  let uploaded = 0;
  let lastSummary: CustomFeedSummary | null = null;
  for (let i = 0; i < params.candles.length; i += size) {
    const slice = params.candles.slice(i, i + size);
    lastSummary = await ingestMarketCandles(client, {
      venue: params.venue,
      symbol: params.symbol,
      interval: params.interval,
      format: "json",
      mergeMode: params.mergeMode ?? "fill_missing",
      candles: slice,
      verify: true,
    });
    const inserted = lastSummary.insertedCount ?? 0;
    const skipped = lastSummary.skippedCount ?? 0;
    if (
      lastSummary.verified !== true ||
      lastSummary.requestedSymbol !== params.symbol.trim() ||
      lastSummary.venue !== params.venue ||
      lastSummary.interval !== params.interval ||
      lastSummary.barCount !== slice.length ||
      lastSummary.lastTime !== slice.at(-1)?.time ||
      !Number.isSafeInteger(inserted) ||
      !Number.isSafeInteger(skipped) ||
      inserted < 0 ||
      skipped < 0 ||
      inserted + skipped !== slice.length
    ) {
      throw new Error(
        `Import stopped after ${uploaded} verified bars. Chunk receipt did not match.`,
      );
    }
    insertedCount += inserted;
    skippedCount += skipped;
    uploaded += slice.length;
    params.onProgress?.(uploaded, params.candles.length);
  }
  if (!lastSummary) {
    throw new Error("No candles to upload.");
  }
  return { ...lastSummary, barCount: uploaded, insertedCount, skippedCount };
}
