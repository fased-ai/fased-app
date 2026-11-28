import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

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

    // Strip @supports not selector(::-webkit-scrollbar) { ... } blocks and comments.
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
      // Ignore import lines / comments / type names when checking UI literals.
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
});
