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
  if (typeof raw === "number") {
    if (!Number.isFinite(raw) || raw <= 0) return null;
    if (raw >= 1e15) return Math.floor(raw / 1e6);
    if (raw >= 1e12) return Math.floor(raw / 1e3);
    return Math.floor(raw);
  }
  if (typeof raw !== "string") return null;
  const s = raw.trim().replace(/^["']|["']$/g, "");
  if (!s) return null;
  if (/^\d+(\.\d+)?$/.test(s)) {
    return parseUploadTimestampSec(Number(s));
  }
  const parsed = Date.parse(
    s.includes(" ") && !s.includes("T") ? s.replace(" ", "T") + "Z" : s,
  );
  if (!Number.isFinite(parsed) || parsed <= 0) return null;
  return Math.floor(parsed / 1000);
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
  const raw: Candle[] = [];
  let skipped = 0;

  for (const line of lines) {
    const delim = line.includes("\t") ? "\t" : ",";
    const cols = line
      .split(delim)
      .map((s) => s.trim().replace(/^["']|["']$/g, ""));
    if (cols.length < 5) {
      skipped++;
      continue;
    }
    if (!sawData) {
      const lower = cols.map((c) => c.toLowerCase().replace(/\s+/g, "_"));
      const tIdx = lower.findIndex((c) =>
        [
          "time",
          "timestamp",
          "ts",
          "ts_sec",
          "date",
          "datetime",
          "open_time",
          "t",
        ].includes(c),
      );
      const oIdx = lower.findIndex((c) => c === "open" || c === "o");
      const hIdx = lower.findIndex((c) => c === "high" || c === "h");
      const lIdx = lower.findIndex((c) => c === "low" || c === "l");
      const cIdx = lower.findIndex((c) => c === "close" || c === "c");
      if (tIdx >= 0 && oIdx >= 0 && hIdx >= 0 && lIdx >= 0 && cIdx >= 0) {
        timeCol = tIdx;
        openCol = oIdx;
        highCol = hIdx;
        lowCol = lIdx;
        closeCol = cIdx;
        volCol = lower.findIndex((c) => ["volume", "vol", "v"].includes(c));
        buyVolCol = lower.findIndex((c) =>
          ["buy_volume", "buyvolume"].includes(c),
        );
        sellVolCol = lower.findIndex((c) =>
          ["sell_volume", "sellvolume"].includes(c),
        );
        tradesCol = lower.findIndex((c) =>
          ["trades", "count", "number_of_trades"].includes(c),
        );
        continue;
      }
    }
    const t = parseUploadTimestampSec(cols[timeCol]);
    if (t === null) {
      if (!sawData && /time|date|ts/i.test(cols[timeCol])) continue;
      skipped++;
      continue;
    }
    sawData = true;
    const o = Number(cols[openCol]);
    const h = Number(cols[highCol]);
    const l = Number(cols[lowCol]);
    const c = Number(cols[closeCol]);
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
