import { describe, it, expect } from "vitest";
import { initialRuleSource, readRule, ruleSource } from "./strategy-rules";
describe("Strategy Studio round trip", () => {
  it("retains the editor default and reversible parameter and side edits", () => {
    const initial = readRule(initialRuleSource)!;
    expect(initial).toEqual({
      version: 1,
      fast: 8,
      slow: 21,
      side: "long",
      stop: 2,
    });
    expect(ruleSource(initial)).toBe(initialRuleSource);
    const visual = { ...initial, fast: 6, side: "short" as const, stop: 1.5 };
    expect(readRule(ruleSource(visual))).toEqual(visual);
    expect(ruleSource(visual)).toContain(
      "short: crossunder(ef, es), exitShort: crossover(ef, es)",
    );
    expect(() => ruleSource({ ...initial, fast: 99 })).toThrow();
  });
  it("keeps arbitrary source in Script", () => {
    for (const extra of [
      "\n// custom",
      "\nstrategy({short: close > open});",
      " ",
    ])
      expect(readRule(initialRuleSource + extra)).toBeNull();
  });
});
