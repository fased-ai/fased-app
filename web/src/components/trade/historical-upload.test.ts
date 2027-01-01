import { describe, expect, it } from "vitest";
import {
  buildCanonicalCsvTemplate,
  uploadCandlesChunked,
  parseHistoricalUploadText,
  parseUploadTimestampSec,
} from "./historical-upload";

describe("historical-upload parser", () => {
  it("parses CSV with TradingView/Binance headers and ms/ISO timestamps", () => {
    const csv = [
      "open_time,open,high,low,close,volume,close_time,quote_volume",
      "1767225600000,94000,94500,93800,94250,12.5,1767229199000,1000",
      "2026-01-01T01:00:00Z,94250,94700,94100,94600,18.2,1767232799000,1200",
    ].join("\n");
    const out = parseHistoricalUploadText(csv);
    expect(out.error).toBeUndefined();
    expect(out.format).toBe("csv");
    expect(out.candles).toHaveLength(2);
    expect(out.candles[0].time).toBe(1767225600);
    expect(out.candles[1].close).toBe(94600);
  });

  it("parses JSON tuple arrays and NDJSON objects", () => {
    const jsonTuples = parseHistoricalUploadText(
      "[[1767225600,100,110,95,105,50],[1767229200,105,112,102,110,60]]",
    );
    expect(jsonTuples.format).toBe("json");
    expect(jsonTuples.candles).toHaveLength(2);

    const ndjson = parseHistoricalUploadText(
      '{"t":1767225600,"o":100,"h":110,"l":95,"c":105,"v":50,"buy_volume":30,"sell_volume":20}\n{"t":1767229200,"o":105,"h":112,"l":102,"c":110,"v":60}',
    );
    expect(ndjson.format).toBe("ndjson");
    expect(ndjson.candles).toHaveLength(2);
    expect(ndjson.candles[0].buyVolume).toBe(30);
  });

  it("builds a clean downloadable canonical CSV template", () => {
    const tpl = buildCanonicalCsvTemplate("ETH");
    expect(tpl).toContain("time,open,high,low,close,volume");
    const reparsed = parseHistoricalUploadText(tpl);
    expect(reparsed.candles).toHaveLength(2);
  });
});

it("retains publication time and verifies every receipt before advancing", async () => {
  const parsed = parseHistoricalUploadText(
    '[{"time":1800000000,"availableAt":1800000090,"open":10,"high":10,"low":10,"close":10,"volume":2}]',
  );
  expect(parsed.candles[0].availableAt).toBe(1800000090);
});
it("stops on incorrect chunk receipts and counts confirmed rows across chunks", async () => {
  const candles = Array.from({ length: 110 }, (_, i) => ({
    time: 1800000000 + i * 60,
    open: 10,
    high: 10,
    low: 10,
    close: 10,
    volume: 2,
  }));
  const params = {
    candles,
    venue: "custom",
    symbol: "TEST",
    interval: "1m",
    chunkSize: 100,
  };
  let invalid = true;
  let calls = 0;
  const client = {
    mode: "ready",
    request: async (_: string, _method: string, r: typeof params) => {
      calls++;
      return {
        venue: r.venue,
        symbol: r.symbol,
        requestedSymbol: r.symbol,
        verified: true,
        interval: r.interval,
        barCount: r.candles.length,
        insertedCount: r.candles.length,
        lastTime: invalid ? 1 : r.candles.at(-1)?.time,
        updatedAt: 1,
      };
    },
  } as unknown as Parameters<typeof uploadCandlesChunked>[0];
  await expect(uploadCandlesChunked(client, params)).rejects.toThrow();
  expect(calls).toBe(1);
  invalid = false;
  expect((await uploadCandlesChunked(client, params)).barCount).toBe(110);
});

it("refuses to checkpoint an unverified or misdirected receipt", async () => {
  const candles = [
    { time: 1800000000, open: 10, low: 10, high: 10, close: 10, volume: 4 },
  ];
  const params = { venue: "custom", symbol: "BTC", interval: "1m", candles };
  for (const [requestedSymbol, verified] of [
    ["ETH", true],
    ["BTC", false],
  ]) {
    const client = {
      mode: "ready",
      request: async () => ({
        ...params,
        requestedSymbol,
        verified,
        barCount: 1,
        lastTime: candles[0].time,
        insertedCount: 1,
      }),
    } as unknown as Parameters<typeof uploadCandlesChunked>[0];
    await expect(uploadCandlesChunked(client, params)).rejects.toThrow();
  }
});

it("stops conflicting duplicate times before the upload parser discards them", () => {
  const row = "1800000000,10,10,10,10,1";
  expect(parseHistoricalUploadText([row, row].join("\n")).candles).toHaveLength(
    1,
  );
  expect(
    parseHistoricalUploadText([row, "1800000000,10,10,10,10,2"].join("\n"))
      .error,
  ).toMatch(/conflicting/i);
});

it("keeps epoch units and repeated clock hours independent of device time", () => {
  for (const stamp of [
    "946684800",
    "946684800000",
    "946684800000000",
    "946684800000000000",
    946684800000,
  ])
    expect(parseUploadTimestampSec(stamp)).toBe(946684800);
  expect(parseUploadTimestampSec("1795262400999999999")).toBe(1795262400);
  expect(parseUploadTimestampSec("2026-11-01T01:30:00")).toBeNull();
  expect(parseUploadTimestampSec("2026-02-30")).toBeNull();
  expect(parseUploadTimestampSec("2026-11-01T01:30Z")).toBe(
    Date.UTC(2026, 10, 1, 1, 30) / 1000,
  );
  expect(parseUploadTimestampSec("2026-03-08T02:30:00")).toBeNull();
  expect(parseUploadTimestampSec("2026-11-01 01:30:00")).toBe(
    Date.UTC(2026, 10, 1, 1, 30) / 1000,
  );
  const rows = parseHistoricalUploadText(
    "2026-11-01T01:30:00-04:00,1,1,1,1\n2026-11-01T01:30:00-05:00,2,2,2,2",
  );
  expect(rows.candles[1].time - rows.candles[0].time).toBe(3600);
});

it("rejects ambiguous columns and accounts for malformed CSV rows", () => {
  for (const text of [
    "time,open,high,low,close,c\n1795262400,1,2,1,1,2",
    "time,open,high,low,close,trades\n1795262400,1,1,1,1,oops",
    "time,open,high,low,close,volume\n1795262400,1,1,1,1",
  ]) {
    const parsed = parseHistoricalUploadText(text);
    expect(parsed.error).toBeDefined();
    expect(parsed.candles).toHaveLength(0);
  }
});
