import { describe, expect, it } from "vitest";
import {
  extractErrorLineNumber,
  tokenizeFasedScriptLine,
} from "./FasedScriptEditor";
import { applyParamsToScriptSource } from "../../quantlab-desk";

describe("PR 5D.1 FasedScriptEditor & param helpers", () => {
  it("tokenizes FasedScript v2 keywords, builtins, series, numbers, strings, and comments", () => {
    const segs = tokenizeFasedScriptLine(
      'var x = htf("4h", ema(close[1], 21)); // causal',
    );
    expect(segs.some((s) => s.kind === "keyword" && s.text === "var")).toBe(
      true,
    );
    expect(segs.some((s) => s.kind === "builtin" && s.text === "htf")).toBe(
      true,
    );
    expect(segs.some((s) => s.kind === "string" && s.text === '"4h"')).toBe(
      true,
    );
    expect(segs.some((s) => s.kind === "series" && s.text === "close")).toBe(
      true,
    );
    expect(segs.some((s) => s.kind === "number" && s.text === "21")).toBe(true);
    expect(
      segs.some((s) => s.kind === "comment" && s.text.includes("causal")),
    ).toBe(true);
  });

  it("extracts error line numbers from backend diagnostics", () => {
    expect(
      extractErrorLineNumber("line 14: negative series index rejected"),
    ).toBe(14);
    expect(extractErrorLineNumber("syntax error")).toBeNull();
  });

  it("updates input(...) defaults cleanly when applying Gate 1 best params", () => {
    const src = [
      'const fast = input("fast", 9, 5, 25, 2);',
      "const slow = input('slow', 21, 14, 55, 5);",
      'plot("fast", ema(close, fast));',
    ].join("\n");
    const updated = applyParamsToScriptSource(src, { fast: 13, slow: 34 });
    expect(updated).toContain('input("fast", 13, 5, 25, 2)');
    expect(updated).toContain("input('slow', 34, 14, 55, 5)");
  });
});
