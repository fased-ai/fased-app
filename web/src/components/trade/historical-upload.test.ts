import { describe, expect, it } from "vitest";
import {
  buildCanonicalCsvTemplate,
  parseHistoricalUploadText,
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
