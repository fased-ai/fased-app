import { describe, expect, it } from "vitest";
import { encodeQrSvgPath } from "./mine-qr-svg";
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
});
