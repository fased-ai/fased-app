import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import {
  ChartDepthStatus,
  depthResult,
  recordingReadError,
} from "./ChartDepthStatus";

const sample = {
  venue: "hl",
  symbol: "BTC",
  from: 1,
  to: 12,
  stepSize: 1,
  maxNotionalUsd: 1,
  updatedAt: 12,
  source: "recorder-sqlite",
  slices: [],
};
function render(book: Parameters<typeof ChartDepthStatus>[0]["book"]) {
  return renderToStaticMarkup(
    createElement(ChartDepthStatus, { book, t: (key) => key }),
  );
}
it("distinguishes loading, missing history, sequence loss and a successful empty read", () => {
  expect(render(null)).toContain("Loading depth");
  for (const source of ["missing-depth", "sequence-gap", "recorder-idle"])
    expect(render({ data: { ...sample, source } })).toContain("Missing depth");
  expect(render({ data: sample })).toContain("No depth samples");
});
it("reports a failed read instead of claiming missing coverage", () => {
  expect(render({ data: null, failure: "Could not read depth." })).toContain(
    "Could not read depth.",
  );
});
it.each([
  "truncated WAL: index requires 80 bytes, found 2",
  "invalid indexed WAL frame",
  "recorder partition date mismatch: 2026_01_02",
  "empty recorder partition: 2026_01_02",
  "SQL logic error: no such table: rec_book_snapshots",
])("flags copy damage without rendering raw diagnostics (%s)", (message) => {
  for (const layer of ["depth", "trades"] as const) {
    const failure = recordingReadError(
      new Error(message + " /private/account"),
      layer,
    );
    expect(failure).toBe("Recording incomplete or damaged.");
    expect(render({ data: null, failure })).not.toContain("/private");
  }
});
it("keeps unreadable depth and transport failures distinct from copy evidence", () => {
  for (const reason of [
    "invalid recorded depth levels",
    "legacy depth observation has no recorded levels",
    "offline /private/account",
  ])
    expect(recordingReadError(new Error(reason), "depth")).toBe(
      "Could not read depth.",
    );
  expect(recordingReadError(new Error("offline"), "trades")).toBe(
    "Could not read trades.",
  );
});
it("rejects stale and live replay responses while accepting the right cutoff", () => {
  const data = { ...sample, slices: [{ time: 11, mid: 1, levels: [] }] };
  expect(render(depthResult(data, 12))).toContain("Sampled depth");
  expect(depthResult(data, 11).data).toBeNull();
  expect(depthResult({ ...data, source: "missing-depth" }, 12).data).toBeNull();
  const live = { ...data, source: "live-l2-snapshot" };
  expect(depthResult(live, 12).data).toBeNull();
  expect(render(depthResult(live, null))).toContain("Snapshot");
  expect(
    render(depthResult({ ...sample, source: "missing-depth" }, 12)),
  ).toContain("Missing depth");
});
