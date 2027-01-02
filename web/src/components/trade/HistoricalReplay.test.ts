import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { it, expect, vi } from "vitest";
import {
  HistoricalReplay,
  ReplayResults,
  type ReplayReport,
} from "./HistoricalReplay";
vi.mock("../../ui-preferences", () => ({
  useUI: () => ({ t: (s: string) => s }),
}));
vi.mock("../../core", () => ({
  useCore: () => ({ mode: "ready", request: { sessionEpoch: () => 1 } }),
}));
const report: ReplayReport = {
  matched: 0,
  dates: ["2026-07-01"],
  days: 1,
  samples: 1,
  rows: [],
  net: 0,
  candle: 0,
  fees: 0,
  funding: 0,
};
const render = (r: ReplayReport) =>
  renderToStaticMarkup(createElement(ReplayResults, { report: r }));
it("discloses fixed exits and keeps the reference separate from editor entries", () => {
  const html = renderToStaticMarkup(
    createElement(HistoricalReplay, { source: "", params: {} }),
  );
  for (const text of [
    "First entry (UTC)",
    "Last entry (UTC)",
    "Editor entries and exits",
    "Reference entries · custom exits",
    "Fixed exits",
    "Editor entries only",
    "2026-07-01",
    "Reference",
    "0.1 BTC",
    "Run replay",
  ])
    expect(html).toContain(text);
  expect(html).not.toContain("historical-results");
});
it("does not present absent or excluded executions as zero returns", () => {
  expect(render(report)).toContain("No entry signals");
  const html = render({
    ...report,
    rows: [
      { ...report, time: 2700, side: "short", excluded: "entry book", rate: 0 },
    ],
  });
  expect(html).toContain("Entry depth unavailable");
  expect(html).not.toContain("0.0000");
});
it("renders UTC, distinct candle and tick results, depth and signed funding", () => {
  const values = {
    ...report,
    matched: 1,
    net: -1.23,
    candle: 2.34,
    funding: -0.45,
    fees: 0.12,
  };
  const html = render({
    ...values,
    rows: [
      {
        ...values,
        time: 2700,
        side: "long",
        exitMs: 3000000,
        exit: "stop",
        levels: 4,
        rate: 0.00012,
      },
    ],
  });
  for (const text of [
    "00:45",
    "00:50:00",
    "-1.2300",
    "2.3400",
    "-0.4500",
    "1.20000 bps",
    "Levels 4",
  ])
    expect(html).toContain(text);
});

it("distinguishes coverage gaps from absent entry signals", () => {
  expect(
    render({ ...report, days: 31, dates: ["2026-06-01", "2026-07-01"] }),
  ).toContain("Missing days 29");
  expect(render({ ...report, dates: [] })).toContain("No local recordings");
  expect(render({ ...report, samples: 0 })).toContain("No sample times");
});

it("distinguishes an unsampled portfolio window from a strategy with no entries", () => {
  const portfolio = { opening: 10000, cash: 10000, skipped: 0, events: [] };
  const empty = render({ ...report, samples: 0, portfolio });
  expect(empty).toContain("No sample times in this range.");
  expect(empty).not.toContain("No entry signals");
  expect(render({ ...report, samples: 1, portfolio })).toContain(
    "No entry signals",
  );
  expect(
    render({ ...report, samples: 1, portfolio: { ...portfolio, skipped: 1 } }),
  ).toContain("Entry depth unavailable");
});

it("shows residual size, depth wait and running cash without a fictitious candle result", () => {
  const h = render({
    ...report,
    matched: 1,
    portfolio: {
      opening: 10000,
      cash: 9998,
      skipped: 2,
      events: [
        {
          kind: "partial",
          at: 1782945976161012,
          side: "short",
          qty: 0.01,
          remaining: 0.01,
          levels: 2,
          price: 60426,
          fee: 0.3,
          rate: 0,
          waitUs: 616000,
          oracleAgeUs: 0,
          change: 1.32,
          cash: 9999,
        },
      ],
    },
  });
  for (const v of [
    "Partial exit",
    "Remaining 0.01 BTC",
    "Depth wait 616 ms",
    "9999.0000",
    "Skipped entries 2",
    "9998.0000",
  ])
    expect(h).toContain(v);
  expect(h).not.toContain("Candle net");
});

it("labels the age of the actual oracle sample on a midnight funding event", () => {
  const h = render({
    ...report,
    matched: 1,
    dates: ["2026-12-03", "2026-12-04"],
    days: 2,
    portfolio: {
      opening: 10000,
      cash: 9999,
      skipped: 0,
      events: [
        {
          kind: "funding",
          at: 1796342400000000,
          side: "long",
          qty: 0.01,
          remaining: 0.01,
          levels: 0,
          price: 52853,
          fee: 0,
          rate: 0.0000125,
          oracleAgeUs: 4159257,
          waitUs: 0,
          change: -0.006606625,
          cash: 9999,
        },
      ],
    },
  });
  for (const v of [
    "12-04 00:00:00",
    "Oldest sample",
    "Funding (1)",
    "Oracle age 4.159 s",
    "0.12500 bps",
    "Remaining 0.01 BTC",
  ])
    expect(h).toContain(v);
});
