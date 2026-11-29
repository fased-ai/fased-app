import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import {
  distributionMicrobarHeights,
  rangeMicrobarColor,
} from "./pages/MineAllocationCurve";

const mineCss = readFileSync(
  new URL("./pages/MineWorkspace.css", import.meta.url),
  "utf8",
);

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
});
