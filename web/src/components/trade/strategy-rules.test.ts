import { describe, it, expect, vi } from "vitest";
import { parseScriptBundle, serializeScriptBundle } from "../../hub-library";
import {
  applyParamsToScriptSource,
  saveLabScript,
  runLabValidation,
  getLabRun,
} from "../../quantlab-desk";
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

const draft = { id: "cross", name: "Cross", category: "trend" };
it("round-trips Guided and Visual terms through the save request and script bundle", async () => {
  for (const side of ["long", "short"] as const) {
    const rule = { version: 1 as const, fast: 1, slow: 500, stop: 0.1, side };
    const source = ruleSource(rule);
    const request = vi.fn(
      async (_path: string, _method?: string, input?: unknown) =>
        JSON.parse(JSON.stringify(input)),
    );
    const saved = await saveLabScript({ request }, { ...draft, source });
    expect(request.mock.calls).toEqual([
      ["lab/scripts", "PUT", { ...draft, source }],
    ]);
    expect(
      readRule(parseScriptBundle(serializeScriptBundle(saved)).source),
    ).toEqual(rule);
    for (const changed of [
      source.replace(
        side === "long" ? "exitLong" : "exitShort",
        side === "long" ? "exitShort" : "exitLong",
      ),
      source.replace(", stopLossPct: 0.1", ""),
      source.replace("ef, es", "es, ef"),
    ])
      expect(readRule(changed)).toBeNull();
  }
});
it("preserves Script-only bytes across export/import without widening visual eligibility", () => {
  const source = "  " + initialRuleSource + "\r\n";
  const imported = parseScriptBundle(
    serializeScriptBundle({ ...draft, source }),
  );
  expect(imported.source).toBe(source);
  expect(readRule(imported.source)).toBeNull();
});
it("does not treat an invalid version as an unversioned script", () => {
  expect(() =>
    parseScriptBundle(
      JSON.stringify({ ...draft, source: initialRuleSource, schema: 2 }),
    ),
  ).toThrow();
});
it("only changes complete input literals and keeps annotations intact", () => {
  const notes = `// input("fast", 7)\n/* input("fast", 3) */\nplot('input("fast", 1)', close);\n`;
  expect(
    applyParamsToScriptSource(
      notes + 'const a = input("fast", 1_000, 1, 2000);',
      { fast: 5 },
    ),
  ).toBe(notes + 'const a = input("fast", 5, 1, 2000);');
});
it("preserves failed trials and the reserved holdout through the validation client", async () => {
  const config = { params: { fast: 9 }, holdoutPct: 0.3, seed: 47 };
  const source =
    'const fast = input("fast", 9, 5, 17, 4);\n' +
    initialRuleSource.replace("close, 8", "close, fast");
  const payload = { scriptId: draft.id, source, config };
  const trial = {
    id: "failed-1",
    config,
    report: {
      promotionReady: false,
      gate1: { cells: [{ params: { fast: 9 }, passed: false }] },
      gate3: { holdoutBars: 30, holdoutTrades: 0, passed: false },
    },
  };
  const request = vi.fn(
    async (_path: string, _method?: string, _body?: unknown) =>
      JSON.parse(JSON.stringify(trial)),
  );
  const record = await runLabValidation({ request }, payload);
  expect(request.mock.calls).toEqual([["lab/validate", "POST", payload]]);
  expect(record).toEqual(trial);
  expect(await getLabRun({ request }, record.id)).toEqual(trial);
  expect(request.mock.calls[1]).toEqual(["lab/runs/failed-1"]);
});
it("refuses partial or ambiguous trial parameters without changing script terms", () => {
  const source = 'const p = input("p", 7, 1, 10);';
  const invalid: Record<string, number>[] = [
    { p: 3, missing: 2 },
    { p: NaN },
    { p: Infinity },
  ];
  for (const params of invalid)
    expect(() => applyParamsToScriptSource(source, params)).toThrow(
      /Parameters/,
    );
  for (const text of [
    source + source,
    source.replace("7", "7 + 1"),
    "// " + source,
  ])
    expect(() => applyParamsToScriptSource(text, { p: 3 })).toThrow(
      /Parameters/,
    );
});
