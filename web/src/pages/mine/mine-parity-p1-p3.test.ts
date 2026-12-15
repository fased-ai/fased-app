import { miningPulse } from "./mine-chart-bars";
import { describe, expect, it } from "vitest";
import { encodeQrSvgPath } from "./mine-qr-svg";
import {
  openScheduleStartMs,
  scheduleEntryClosed,
  SESSION_ENTRY_LEAD_MS,
} from "./MineScheduleGrid";
import {
  DEFAULT_PIPELINES,
  decodePipelineShareParam,
  encodePipelineShareParam,
  extractPipelineFromHash,
} from "./mine-strategy-pipeline";
import {
  resolveAlertVisualMeta,
  resolveOperationMeta,
  resolveSessionStateMeta,
  resolveTxStatusMeta,
} from "./mine-trading-ux";

describe("PR #414 WEN Mine parity utilities", () => {
  it("round-trips wen-strategy-pipeline/1 share tokens including custom branch weights", () => {
    const src = DEFAULT_PIPELINES[0];
    const token = encodePipelineShareParam(src);
    expect(token.length).toBeGreaterThan(20);
    expect(/^[A-Za-z0-9_-]+$/.test(token)).toBe(true);

    const decoded = decodePipelineShareParam(token);
    expect(decoded).not.toBeNull();
    expect(decoded!.name).toBe(src.name);
    expect(decoded!.schedule).toEqual(src.schedule);
    expect(decoded!.thresholds).toEqual(src.thresholds);
    expect(decoded!.rules).toEqual(src.rules);
    expect(decoded!.customWeights?.bullish).toEqual(src.customWeights?.bullish);
    expect(decoded!.sizing).toEqual(src.sizing);

    const fromHash = extractPipelineFromHash(
      `#mine/strategies?pipeline=${token}&foo=1`,
    );
    expect(fromHash?.name).toBe(src.name);
    expect(decodePipelineShareParam("bad!token")).toBeNull();
  });

  it("generates a deterministic offline ISO/IEC 18004 QR SVG path", () => {
    const qr = encodeQrSvgPath(
      "https://fased.ai/#mine/strategies?pipeline=abc123",
    );
    expect(qr).not.toBeNull();
    expect(qr!.version).toBeGreaterThanOrEqual(2);
    expect(qr!.size).toBe(qr!.version * 4 + 17);
    expect(qr!.viewSize).toBe(qr!.size + 6);
    expect(qr!.path.startsWith("M")).toBe(true);
  });

  it("resolves unified ActionGlyph metadata for operations, txs, sessions, and alerts", () => {
    expect(resolveOperationMeta("commit")).toEqual({
      icon: "commit",
      tone: "ok",
    });
    expect(resolveOperationMeta("reveal_batch")).toEqual({
      icon: "reveal",
      tone: "info",
    });
    expect(resolveOperationMeta("claim_sol")).toEqual({
      icon: "claim",
      tone: "ok",
    });
    expect(resolveTxStatusMeta("CONFIRMED")).toEqual({
      icon: "ok",
      tone: "ok",
    });
    expect(resolveTxStatusMeta("FAILED")).toEqual({
      icon: "fail",
      tone: "fail",
    });
    expect(resolveSessionStateMeta("active")).toEqual({
      icon: "session-start",
      tone: "ok",
    });
    expect(resolveSessionStateMeta("stopped")).toEqual({
      icon: "session-stop",
      tone: "stop",
    });
    expect(
      resolveAlertVisualMeta({
        tone: "success",
        category: "claim",
        title: "Claimed SOL payout",
      }),
    ).toEqual({ icon: "claim", tone: "ok" });
  });

  it("rolls scheduled entries 30s before the 60s commit cutoff (SESSION_ENTRY_LEAD_MS)", () => {
    expect(SESSION_ENTRY_LEAD_MS).toBe(30_000);
    const slotStart = 1_800_000_000_000;
    // Cutoff is slotStart + 540_000; with 30s lead it closes at slotStart + 510_000.
    expect(scheduleEntryClosed(slotStart, slotStart + 509_999)).toBe(false);
    expect(scheduleEntryClosed(slotStart, slotStart + 510_000)).toBe(true);
    expect(openScheduleStartMs(slotStart + 509_999)).toBe(slotStart);
    expect(openScheduleStartMs(slotStart + 510_000)).toBe(slotStart + 600_000);
  });
});

it("counts exact 10m moves at WEN boundaries and skips missing samples", () => {
  const bars = [
    { time: 600, close: 10000 },
    { time: 1200, close: 10005 },
    { time: 2100, close: 10030 },
  ];
  expect(miningPulse(bars, [], 15, 5, 20)).toEqual({
    pcts: [0, 0, 0, 100, 0],
    sampleCount: 1,
  });
  expect(miningPulse([], [], 15, 5, 20)).toEqual({
    pcts: [0, 0, 0, 0, 0],
    sampleCount: 0,
  });
  expect(
    miningPulse([], [{ range: 0 }, { range: 1 }, { range: 4 }], 15, 5, 20),
  ).toEqual({ pcts: [0, 50, 0, 0, 50], sampleCount: 2 });
});
