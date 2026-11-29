import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import {
  distributionMicrobarHeights,
  rangeMicrobarColor,
  rebalanceBucketsBps,
} from "./pages/MineAllocationCurve";
import {
  classifyVolatilityRegime,
  computeMiningBudget,
  computeQuickSolChips,
  fitAllocationWeightsToBudget,
  parseSharedCurveParam,
} from "./pages/mine/mine-budget";
import {
  formatBtcHuman,
  formatSatHuman,
  formatSolHuman,
  parseDecimalToLamports,
} from "./pages/mine/mine-format";
import { aggregatePastRounds } from "./pages/mine/MineRecordsPanel";

const mineCss = readFileSync(
  new URL("./pages/MineWorkspace.css", import.meta.url),
  "utf8",
);
const shellCss = readFileSync(new URL("./shell.css", import.meta.url), "utf8");

const mineFiles = [
  "./pages/MineWorkspace.tsx",
  "./pages/mine/MineLeftRail.tsx",
  "./pages/mine/MineMarketChart.tsx",
  "./pages/mine/MineRecordsPanel.tsx",
  "./pages/mine/MineComposer.tsx",
  "./pages/mine/MineAssetsPage.tsx",
  "./pages/mine/MinePortfolioPage.tsx",
  "./pages/mine/MineStakePage.tsx",
  "./pages/mine/MineStrategiesPage.tsx",
] as const;

describe("Mine terminal Design Freeze & end-user copy invariants", () => {
  it("preserves desktop 100dvh lock, 3-column independent scroll, and sticky composer chrome", () => {
    expect(mineCss).toMatch(
      /\.mine-shell\.is-mine-terminal\s*\{[^}]*overflow:\s*hidden/s,
    );
    expect(mineCss).toMatch(
      /\.mine-left-rail,\s*\n\.mine-center-col\s*\{[^}]*overflow-y:\s*auto/s,
    );
    expect(mineCss).toMatch(
      /\.mine-composer-body\s*\{[^}]*overflow-y:\s*auto/s,
    );
    expect(mineCss).toMatch(/\.mine-composer-tabs\s*\{[^}]*flex:\s*none/s);
    expect(mineCss).toMatch(/\.mine-composer-foot\s*\{[^}]*flex:\s*none/s);
    expect(mineCss).toMatch(/\.mine-telemetry-bar\s*\{[^}]*flex:\s*none/s);
  });

  it("keeps visible 7px Chromium scrollbars without unconditional scrollbar-width", () => {
    expect(mineCss).toMatch(/::-webkit-scrollbar\s*\{[^}]*width:\s*7px/s);
    expect(mineCss).toContain("@supports not selector(::-webkit-scrollbar)");

    const withoutComments = mineCss.replace(/\/\*[\s\S]*?\*\//g, "");
    const withoutSupports = withoutComments.replace(
      /@supports\s+not\s+selector\(::-webkit-scrollbar\)\s*\{(?:[^{}]|\{[^{}]*\})*\}/g,
      "",
    );
    expect(withoutSupports).not.toMatch(/\bscrollbar-width\s*:/);
    expect(withoutSupports).not.toMatch(/\bscrollbar-color\s*:/);
  });

  it("keeps the hit-rate bar trend label as plain borderless text", () => {
    expect(mineCss).toMatch(
      /\.rmc-hitbar-trend\s*\{[^}]*background:\s*transparent[^}]*padding:\s*0/s,
    );
  });

  it("keeps all end-user Mine UI surfaces free of internal developer jargon", () => {
    const forbidden = [
      /\bLV1X\b/,
      /\bPersonal Self-Keeper\b/i,
      /\bManifest Pin\b/i,
      /\bBPF\b/,
      /\bELF\b/,
      /\bOS Keychain\b/i,
    ];
    for (const rel of mineFiles) {
      const src = readFileSync(new URL(rel, import.meta.url), "utf8");
      const uiLiterals = src
        .split("\n")
        .filter((line) => !line.trimStart().startsWith("import "))
        .filter((line) => !line.trimStart().startsWith("//"))
        .join("\n");
      for (const re of forbidden) {
        expect(uiLiterals, `${rel} matched ${re}`).not.toMatch(re);
      }
    }
  });

  it("uses WENSAT ticker (never bare SAT) and arrow labels for Trend ↑ / Trend ↓", () => {
    const lv1x = readFileSync(
      new URL("./mining-lv1x.ts", import.meta.url),
      "utf8",
    );
    expect(lv1x).toContain('name: "Trend ↑"');
    expect(lv1x).toContain('name: "Trend ↓"');
    expect(lv1x).not.toMatch(/name:\s*"Trend (?:up|down)"/i);

    for (const rel of mineFiles) {
      const src = readFileSync(new URL(rel, import.meta.url), "utf8");
      expect(src, `${rel} contains bare SAT ticker`).not.toMatch(/\bSAT\b/);
    }
  });

  it("uses WEN smooth Hermite micro-histogram math across Mine chart and Strategies", () => {
    const chartSrc = readFileSync(
      new URL("./pages/mine/MineMarketChart.tsx", import.meta.url),
      "utf8",
    );
    const stratSrc = readFileSync(
      new URL("./pages/mine/MineStrategiesPage.tsx", import.meta.url),
      "utf8",
    );
    expect(chartSrc).toContain("distributionMicrobarHeights");
    expect(chartSrc).toContain("rangeMicrobarColor");
    expect(chartSrc).not.toMatch(/Math\.sin\(/);
    expect(stratSrc).toContain("distributionMicrobarHeights");
    expect(stratSrc).toContain("rangeMicrobarColor");

    const bell = distributionMicrobarHeights([8, 21, 42, 21, 8], 6);
    expect(bell).toHaveLength(5);
    expect(bell[2]).toHaveLength(6);
    // Peak should sit smoothly in the center bucket C and taper monotonically across neighbors
    expect(Math.max(...bell[2])).toBeCloseTo(100, 1);
    expect(bell[1][5]).toBeGreaterThan(bell[1][0]);
    expect(bell[3][0]).toBeGreaterThan(bell[3][5]);
    expect(rangeMicrobarColor(2, 0, 6)).toMatch(/^rgb\(\d+ \d+ \d+\)$/);
    expect(rangeMicrobarColor(2, 0, 6)).not.toBe(rangeMicrobarColor(2, 5, 6));
  });

  it("enforces zero undefined --wt-accent, safe shell.css scrollbars, and 1:1 WEN telemetry + formatting", () => {
    expect(mineCss).not.toContain("--wt-accent");

    const shellWithoutComments = shellCss.replace(/\/\*[\s\S]*?\*\//g, "");
    const shellWithoutSupports = shellWithoutComments.replace(
      /@supports\s+not\s+selector\(::-webkit-scrollbar\)\s*\{(?:[^{}]|\{[^{}]*\})*\}/g,
      "",
    );
    expect(shellWithoutSupports).not.toMatch(/\bscrollbar-width\s*:/);
    expect(shellWithoutSupports).not.toMatch(/\bscrollbar-color\s*:/);

    const railSrc = readFileSync(
      new URL("./pages/mine/MineLeftRail.tsx", import.meta.url),
      "utf8",
    );
    const wsSrc = readFileSync(
      new URL("./pages/MineWorkspace.tsx", import.meta.url),
      "utf8",
    );
    expect(railSrc).not.toContain("94265");
    expect(wsSrc).not.toContain("94265");
    expect(wsSrc).toContain("/ 5 SOL");
    expect(wsSrc).toContain("24h Win");
    expect(wsSrc).toContain("WENSAT/r");
    expect(wsSrc).toContain("Unclaimed ");

    // Formatting (mine-format.ts)
    expect(formatSolHuman("100000000")).toBe("0.1");
    expect(formatSatHuman("1250000000000")).toBe("1,250");
    expect(formatSatHuman("1250000000000", { compact: true })).toBe("1.3k");
    expect(formatBtcHuman("1700")).toBe("0.0₄17");
    expect(parseDecimalToLamports("0.125")).toBe(125_000_000n);

    // Budget & curve math (mine-budget.ts + MineAllocationCurve.tsx)
    const rebal = rebalanceBucketsBps([2000, 2000, 2000, 2000, 2000], 2, 3333);
    expect(rebal.reduce((a, b) => a + b, 0)).toBe(10000);
    expect(rebal[2]).toBe(3333);

    const parsedCurve = parseSharedCurveParam("50,0,0,0,50");
    expect(parsedCurve).toEqual([5000, 0, 0, 0, 5000]);
    expect(parseSharedCurveParam("33.33,33.33,0,0,33.33")).toEqual([
      3334, 3333, 0, 0, 3333,
    ]);

    const lowBudget = computeMiningBudget({
      depositInput: "0.02",
      weightsBps: [2000, 2000, 2000, 2000, 2000],
      roundsCount: 1,
    });
    expect(lowBudget.valid).toBe(false);
    expect(lowBudget.error).toContain("0.01 SOL");

    const multiBudget = computeMiningBudget({
      depositInput: "0.08",
      weightsBps: [2000, 2000, 2000, 2000, 2000],
      roundsCount: 6,
      consecutive: true,
    });
    expect(multiBudget.valid).toBe(true);
    expect(multiBudget.splitFloored).toBe(true);
    expect(multiBudget.consecutiveShortfall).toBe(true);

    expect(computeQuickSolChips([2000, 2000, 2000, 2000, 2000], 1)).toEqual([
      "0.1",
      "0.5",
    ]);
    const fitted = fitAllocationWeightsToBudget(
      [500, 1500, 6000, 1500, 500],
      30_000_000n,
    );
    expect(fitted.reduce((a, b) => a + b, 0)).toBe(10000);
    expect(classifyVolatilityRegime(5, 20).label).toBe("Standard");

    // Multi-entry round aggregation (fixes map.set overwrite bug)
    const agg = aggregatePastRounds(
      [
        {
          roundSlot: 200,
          shardId: 0,
          page: 0,
          entryRow: 0,
          entriesMask: 1,
          selection: 1,
          selectionCode: "B",
          solLamports: "25000000",
          satAtoms: "1000000000",
          vestedSatAtoms: "1000000000",
          btcAtoms: "0",
          solClaimed: false,
          btcClaimed: true,
          stakedSol: 0.025,
        },
        {
          roundSlot: 200,
          shardId: 0,
          page: 0,
          entryRow: 1,
          entriesMask: 1,
          selection: 2,
          selectionCode: "C",
          solLamports: "75000000",
          satAtoms: "3000000000",
          vestedSatAtoms: "3000000000",
          btcAtoms: "5000",
          solClaimed: false,
          btcClaimed: false,
          stakedSol: 0.075,
        },
      ],
      [],
      205,
    );
    expect(agg).toHaveLength(1);
    expect(agg[0].entryCount).toBe(2);
    expect(agg[0].committedLamports).toBe(100_000_000n);
    expect(agg[0].satAwardedAtoms).toBe(4_000_000_000n);
    expect(agg[0].curveWeights).toEqual([0, 2500, 7500, 0, 0]);
  });
});
