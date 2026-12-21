import { createHash } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { expect, it } from "vitest";

function collectCssFiles(dir: string): string[] {
  const results: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name === "vendor") continue;
      results.push(...collectCssFiles(full));
    } else if (entry.name.endsWith(".css")) {
      results.push(full);
    }
  }
  return results;
}

it("preserves the pinned WEN Muted Pro artifact and rejects stale purple or Obsidian tokens", () => {
  const root = new URL("./vendor/wen-design/", import.meta.url);
  const manifest = JSON.parse(
    readFileSync(new URL("manifest.json", root), "utf8"),
  );
  const css = readFileSync(new URL("style.css", root));
  const digest = createHash("sha256").update(css).digest("hex");
  expect(manifest.schema).toBe("wen-design-artifact/2");
  expect(manifest.files["style.css"]).toBe(digest);
  expect(manifest.sourceSHA256).toBe(digest);
  expect(manifest.source).toBe("wen/src/features/mining/retail-theme.css");

  const tokens = {
    bg: "#0A0C10",
    surface: "#0F1218",
    raised: "#161A22",
    "raised-2": "#1D222C",
    text: "#E6E9F0",
    muted: "#868FA2",
    coral: "#E5476A",
    cyan: "#33A9B8",
  };
  const cssText = css.toString();
  for (const [key, value] of Object.entries(tokens)) {
    expect(cssText).toContain(`--wt-${key}: ${value}`);
  }
  expect(cssText).not.toMatch(/#15141C|#343144|#9A7AFF|#ff4f7c|#0d0d12/i);
  const scopedCss = readFileSync(
    new URL("./vendor/wen-mining/wen-retail-scoped.css", import.meta.url),
    "utf8",
  );
  expect(scopedCss).not.toMatch(
    /#15141C|#1e1d29|#292738|#373447|#343144|#9A7AFF|#ff4f7c|#0d0d12/i,
  );
  expect(cssText).toContain("--wt-cyan: #116676");
  expect(cssText).toContain("--b-text: #E59B7F");
  expect(cssText).toContain("--c-text: #9AA3B5");
  expect(cssText).toContain("prefers-reduced-motion");
  expect(
    readFileSync(new URL("./styles.css", import.meta.url), "utf8"),
  ).toContain("prefers-reduced-motion");

  for (const hostFile of ["./wen-app.css", "./shell.css"]) {
    const host = readFileSync(new URL(hostFile, import.meta.url), "utf8");
    expect(host).not.toMatch(
      /--wt-(?:bg|surface|raised|raised-2|border|text|muted|coral|cyan|violet):/,
    );
  }
});

it("keeps shared primitives single-sourced in primitives.css with zero hardcoded colors or undefined vars", () => {
  const srcRoot = fileURLToPath(new URL(".", import.meta.url));
  const cssFiles = collectCssFiles(srcRoot);
  expect(cssFiles.length).toBeGreaterThanOrEqual(10);

  const singleOwnedSelectors = [
    ".wt-wpanel",
    ".wt-kpi-box",
    ".wt-tabs-underline",
    ".wt-hairline-table",
    ".wt-hairline-row",
    ".wt-form-stack",
    ".wt-subbar",
    ".wt-btn-rose",
  ];
  const colorViolations: string[] = [];
  const collisionViolations: string[] = [];
  const undefVarViolations: string[] = [];

  for (const file of cssFiles) {
    const rel = file.replace(srcRoot, "");
    const raw = readFileSync(file, "utf8");
    const stripped = raw
      .replace(/\/\*[\s\S]*?\*\//g, "")
      .replace(/:root(?:\.wt)?(?:\[data-theme="[^"]+"\])?\s*\{[^}]*\}/g, "");
    const colorMatch = /(?:#[0-9a-fA-F]{3,8}\b|\brgba?\()/i.exec(stripped);
    if (colorMatch) {
      colorViolations.push(`${rel}: ${colorMatch[0]}`);
    }
    if (/var\(--danger\b/.test(stripped)) {
      undefVarViolations.push(`${rel}: var(--danger)`);
    }
    if (rel !== "primitives.css") {
      for (const sel of singleOwnedSelectors) {
        const escaped = sel.replace(".", "\\.");
        if (new RegExp(`(^|\\s)${escaped}\\s*\\{`, "m").test(stripped)) {
          collisionViolations.push(`${rel}: redefines ${sel}`);
        }
      }
    }
  }

  expect(colorViolations).toEqual([]);
  expect(undefVarViolations).toEqual([]);
  expect(collisionViolations).toEqual([]);
});

function walkAllFiles(dir: string, exts: string[]): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name === "vendor") continue;
      out.push(...walkAllFiles(full, exts));
    } else if (exts.some((ext) => entry.name.endsWith(ext))) {
      out.push(full);
    }
  }
  return out;
}

function stripScrollbarSupportsBlocks(css: string): string {
  const marker =
    /@supports\s+not\s+selector\(\s*::-webkit-scrollbar\s*\)\s*\{/g;
  let result = "";
  let cursor = 0;
  let match: RegExpExecArray | null;
  while ((match = marker.exec(css)) !== null) {
    result += css.slice(cursor, match.index);
    let depth = 1;
    let i = match.index + match[0].length;
    while (i < css.length && depth > 0) {
      if (css[i] === "{") depth++;
      else if (css[i] === "}") depth--;
      i++;
    }
    cursor = i;
    marker.lastIndex = i;
  }
  return result + css.slice(cursor);
}

it("M5.8b enforces zero undefined --wt-* vars, styled .wt-icon-btn, safe scrollbars, and zero DemoChart remnants", () => {
  const srcRoot = fileURLToPath(new URL("./", import.meta.url));
  const nonVendorCssFiles = collectCssFiles(srcRoot);
  const allCssWithVendor = [
    join(srcRoot, "vendor/wen-design/style.css"),
    ...nonVendorCssFiles,
  ];
  const definedWtVars = new Set<string>();
  for (const file of allCssWithVendor) {
    const raw = readFileSync(file, "utf8");
    for (const m of raw.matchAll(/(--wt-[a-z0-9-]+)\s*:/g)) {
      definedWtVars.add(m[1]);
    }
  }

  const undefinedWtVars: string[] = [];
  const scrollThinHits: string[] = [];
  const unsafeScrollbarHits: string[] = [];
  for (const file of nonVendorCssFiles) {
    const rel = file.replace(srcRoot, "");
    const raw = readFileSync(file, "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
    for (const m of raw.matchAll(/var\((--wt-[a-z0-9-]+)/g)) {
      if (!definedWtVars.has(m[1])) {
        undefinedWtVars.push(`${rel}: ${m[1]}`);
      }
    }
    if (raw.includes(".f-scroll-thin")) {
      scrollThinHits.push(rel);
    }
    const outsideSupports = stripScrollbarSupportsBlocks(raw);
    if (/\bscrollbar-(?:width|color)\s*:/.test(outsideSupports)) {
      unsafeScrollbarHits.push(rel);
    }
  }

  const primitivesCss = readFileSync(join(srcRoot, "primitives.css"), "utf8");
  expect(primitivesCss).toMatch(/\.wt-icon-btn\s*\{/);

  const nonTestSrcFiles = walkAllFiles(srcRoot, [".ts", ".tsx", ".css"]);
  const demoRemnants: string[] = [];
  for (const file of nonTestSrcFiles) {
    const rel = file.replace(srcRoot, "");
    if (rel.endsWith(".test.ts") || rel.endsWith(".test.tsx")) {
      continue;
    }
    const raw = readFileSync(file, "utf8");
    if (/#b9e765|\bDemoChart\b/i.test(raw)) {
      demoRemnants.push(rel);
    }
  }

  expect(undefinedWtVars).toEqual([]);
  expect(scrollThinHits).toEqual([]);
  expect(unsafeScrollbarHits).toEqual([]);
  expect(demoRemnants).toEqual([]);

  const mineCssRaw = readFileSync(
    join(srcRoot, "pages/MineWorkspace.css"),
    "utf8",
  );
  expect(mineCssRaw).not.toMatch(/#8b7cf6|#6b5ce6|#6d28d9|#c4b5fd/i);
});

it("enforces Wave 0-5 Mine-Pages Style Standard guardrails across all workspaces", () => {
  const srcRoot = fileURLToPath(new URL("./", import.meta.url));
  const shellCss = readFileSync(join(srcRoot, "shell.css"), "utf8");
  expect(shellCss).toMatch(/--shell-primary:\s*#f1f5f9\s*;/i);
  expect(shellCss).toMatch(/--shell-primary-text:\s*#0a0c10\s*;/i);
  expect(shellCss).toMatch(/--shell-primary:\s*#0f172a\s*;/i);
  expect(shellCss).toMatch(/--shell-accent:\s*#38bdf8\s*;/i);
  expect(shellCss).toMatch(/--shell-accent:\s*#0284c7\s*;/i);
  expect(shellCss).toMatch(/--shell-accent-text:\s*#0369a1\s*;/i);
  expect(shellCss).toMatch(/--mine-primary:\s*#d4365a\s*;/i);
  expect(shellCss).toMatch(/--mine-primary:\s*#c92a4b\s*;/i);
  const mineCssScope = readFileSync(
    join(srcRoot, "pages/MineWorkspace.css"),
    "utf8",
  );
  expect(mineCssScope).toMatch(
    /\.fased-mine-root[\s\S]*--shell-primary:\s*var\(--mine-primary\)\s*;/,
  );
  expect(mineCssScope).toMatch(
    /\.fased-mine-root[\s\S]*--shell-accent:\s*var\(--wt-coral\)\s*;/,
  );
  expect(shellCss).toMatch(/--wt-cta-bg:\s*none\s*;/);
  expect(shellCss).toMatch(/--wt-cta-shadow:\s*none\s*;/);
  expect(shellCss).toMatch(/\.appearance-segmented[\s\S]*aria-selected="true"/);

  const nonTestSrcFiles = walkAllFiles(srcRoot, [".ts", ".tsx", ".css"]);
  const blueHits: string[] = [];
  for (const file of nonTestSrcFiles) {
    const rel = file.replace(srcRoot, "");
    if (rel.endsWith(".test.ts") || rel.endsWith(".test.tsx")) continue;
    const raw = readFileSync(file, "utf8");
    if (/#3b82f6/i.test(raw)) {
      blueHits.push(rel);
    }
  }
  expect(blueHits).toEqual([]);

  const stylesCss = readFileSync(join(srcRoot, "styles.css"), "utf8");
  const coreGateBlock = /\.core-gate\s*\{[^}]*\}/.exec(stylesCss)?.[0] ?? "";
  expect(coreGateBlock).toBeTruthy();
  expect(coreGateBlock).not.toMatch(/radial-gradient/i);

  const tradeCss = readFileSync(
    join(srcRoot, "pages/TradeWorkspace.css"),
    "utf8",
  );
  expect(tradeCss).not.toMatch(/border-left:\s*3px\s+/i);

  for (const chatFile of [
    "components/chat/ChatWorkspace.tsx",
    "components/chat/ChatMessageList.tsx",
    "components/chat/ChatComposer.tsx",
  ]) {
    const raw = readFileSync(join(srcRoot, chatFile), "utf8");
    expect(raw).not.toMatch(
      /conversation-rail|local-messages|chat-message-form/,
    );
  }

  const primitivesCss = readFileSync(join(srcRoot, "primitives.css"), "utf8");
  for (const cls of [
    ".wt-wform",
    ".wt-wmodal-stack",
    ".wt-wtable-wrap",
    ".wt-wtable",
  ]) {
    expect(primitivesCss).toContain(cls);
  }

  const settingsCss = readFileSync(
    join(srcRoot, "components/settings-modal.css"),
    "utf8",
  );
  expect(settingsCss).toMatch(
    /\.settings-modal-pane\s*\{[^}]*background:\s*var\(--wt-bg\)/s,
  );
  expect(settingsCss).toMatch(
    /\.settings-modal-card\s*\{[^}]*background:\s*var\(--wt-surface\)/s,
  );
  for (const cls of [
    ".agent-settings-stack",
    ".settings-row",
    ".rules-memory-row",
    ".usage-summary-grid",
    ".update-schedule-disclosure",
  ]) {
    expect(settingsCss).toContain(cls);
  }

  expect(shellCss).toContain("@media (min-width: 769px)");
  expect(shellCss).not.toContain("min-width: 751px");
  expect(shellCss).toMatch(
    /@media\s*\(max-width:\s*768px\)\s*\{\s*\.wt\s+\.shell-footer\s*\{\s*display:\s*none/s,
  );

  expect(primitivesCss).toContain(":is(button, a).f-icon-btn");
  expect(primitivesCss).toContain(".wt .wt-subbar");
  expect(primitivesCss).toContain("button.wt-subbar-tab");

  expect(stylesCss).toMatch(
    /\.toast\s*\{[^}]*bottom:\s*42px;[^}]*background:\s*var\(--wt-raised-2\)/s,
  );

  // PR 2-3 cross-workspace 1:1 Mine terminal parity guardrails
  expect(tradeCss).not.toMatch(/font-size:\s*0\.[567]\d*rem/i);

  const chatCss = readFileSync(
    join(srcRoot, "components/chat/chat.css"),
    "utf8",
  );
  expect(chatCss).toMatch(
    /\.cht-voice-btn\.is-listening\s*\{[^}]*background:\s*var\(--shell-primary\)/s,
  );
  expect(chatCss).toMatch(
    /\.cht-composer\s+\.cht-send-btn\s*\{[^}]*background:\s*var\(--shell-primary\)/s,
  );

  for (const wsFile of [
    "pages/Overview.tsx",
    "pages/TradeWorkspace.tsx",
    "pages/StrategiesWorkspace.tsx",
    "pages/JournalWorkspace.tsx",
    "pages/TasksWorkspace.tsx",
    "pages/NewsWorkspace.tsx",
    "components/chat/ChatWorkspace.tsx",
    "pages/WalletsWorkspace.tsx",
    "pages/DataApisWorkspace.tsx",
    "pages/NotificationsWorkspace.tsx",
  ]) {
    const raw = readFileSync(join(srcRoot, wsFile), "utf8");
    if (wsFile === "pages/TradeWorkspace.tsx") {
      expect(raw).toContain(
        'import { TradeTelemetry } from "./trade/TradeTelemetry"',
      );
      expect(raw).toContain("<TradeTelemetry ");
      expect(
        readFileSync(join(srcRoot, "pages/trade/TradeTelemetry.tsx"), "utf8"),
      ).toContain("<WorkspaceTelemetry");
    } else {
      expect(raw).toContain("WorkspaceTelemetry");
    }
  }

  for (const subbarHost of [
    "pages/Overview.tsx",
    "components/trade/TradeHeaderBar.tsx",
    "pages/StrategiesWorkspace.tsx",
    "pages/JournalWorkspace.tsx",
    "pages/TasksWorkspace.tsx",
    "pages/NewsWorkspace.tsx",
    "components/chat/ChatWorkspace.tsx",
    "pages/WalletsWorkspace.tsx",
    "pages/DataApisWorkspace.tsx",
    "pages/NotificationsWorkspace.tsx",
  ]) {
    const raw = readFileSync(join(srcRoot, subbarHost), "utf8");
    const toolbar = raw.match(/from "(\.\/[^"]+Toolbar)"/)?.[1];
    const source = toolbar
      ? raw +
        readFileSync(join(srcRoot, subbarHost, "..", toolbar + ".tsx"), "utf8")
      : raw;
    expect(source).toContain("wt-subbar");
    expect(raw).toContain('<h1 className="sr-only">');
    expect(source).not.toContain("wt-tabs-underline");
  }

  expect(settingsCss).toMatch(
    /\.settings-modal-nav\s*\{[^}]*background:\s*var\(--wt-surface\)[^}]*border-right:\s*0[^}]*overflow-y:\s*auto/s,
  );
  expect(settingsCss).toMatch(
    /dialog\.dialog\.settings-modal\s*\{[^}]*height:\s*min\(640px,\s*86dvh\)[^}]*overflow:\s*hidden/s,
  );
  expect(settingsCss).toMatch(
    /dialog\.dialog\.settings-modal\[open\]\s*\{[^}]*display:\s*flex[^}]*flex-direction:\s*column/s,
  );
  expect(settingsCss).toMatch(
    /\.settings-modal-pane\s*\{[^}]*overscroll-behavior:\s*contain[^}]*scrollbar-gutter:\s*stable/s,
  );
  expect(settingsCss).toMatch(
    /\.wizard-footer\s*\{[^}]*background:\s*var\(--wt-surface\)/s,
  );
  expect(settingsCss).toContain(".settings-modal-pane p.empty");
});

it("enforces straight flat bottom underlines (border-radius: 0) on every underline tab across web/src", () => {
  const srcRoot = fileURLToPath(new URL("./", import.meta.url));
  const cssFiles = collectCssFiles(srcRoot);
  const violations: string[] = [];

  for (const file of cssFiles) {
    const rel = file.replace(srcRoot, "");
    const raw = readFileSync(file, "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
    const ruleRe = /([^{}]+)\{([^{}]+)\}/g;
    let m: RegExpExecArray | null;
    while ((m = ruleRe.exec(raw)) !== null) {
      const sel = m[1].trim().replace(/\s+/g, " ");
      const body = m[2];
      // Base underline tab rules declare border-bottom: <1.5-3px> solid transparent
      const isUnderlineTabDecl =
        /border-bottom\s*:\s*(?:1\.5|2|3)px\s+solid\s+transparent\b/i.test(
          body,
        );
      if (!isUnderlineTabDecl) continue;
      if (!/(?:tab|button)/i.test(sel)) continue;
      const radiusMatch = /border-radius\s*:\s*([^;]+)/i.exec(body);
      if (!radiusMatch || radiusMatch[1].trim() !== "0") {
        violations.push(
          `${rel} :: ${sel} (border-radius: ${radiusMatch ? radiusMatch[1].trim() : "missing"})`,
        );
      }
      // Single-class selectors like `.foo-tab` lose specificity to `.wt button { border-radius: 8px }`;
      // every underline tab rule must include `button` or `.wt`/parent scoping with >= (0,1,1) specificity.
      for (const part of sel.split(",")) {
        const s = part.trim();
        if (/^\.[a-z0-9_-]+$/i.test(s)) {
          violations.push(
            `${rel} :: ${s} (bare class selector loses border-radius: 0 to .wt button; prefix with .wt button${s})`,
          );
        }
      }
    }
  }

  expect(violations).toEqual([]);
});

it("enforces high-contrast primary & semantic button hover specificity across web/src", () => {
  const srcRoot = fileURLToPath(new URL("./", import.meta.url));
  const shellCss = readFileSync(join(srcRoot, "shell.css"), "utf8").replace(
    /\/\*[\s\S]*?\*\//g,
    "",
  );
  // Global fallback button:hover in shell.css MUST stay wrapped in :where() so it
  // never overrides component primary (--shell-primary) or Buy/Sell button hover rules.
  expect(shellCss).not.toMatch(
    /:root\.wt\s+button(?::where\([^)]*\))?:hover\b/,
  );
  expect(shellCss).toContain(
    ":where(:root.wt) button:where(:not(.fased-mine-root *):hover:not(:disabled))",
  );

  const cssFiles = collectCssFiles(srcRoot).filter(
    (f) => !f.endsWith("pages/MineWorkspace.css"),
  );
  const missingHover: string[] = [];
  for (const file of cssFiles) {
    const rel = file.replace(srcRoot, "");
    const raw = readFileSync(file, "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
    const ruleRe = /([^{}@]+)\{([^{}]+)\}/g;
    let m: RegExpExecArray | null;
    while ((m = ruleRe.exec(raw)) !== null) {
      const sel = m[1].trim().replace(/\s+/g, " ");
      const body = m[2];
      if (/:hover\b/.test(sel)) continue;
      if (
        !/(?:^|;)\s*background(?:-color)?\s*:\s*var\(--shell-primary\)/i.test(
          body,
        )
      ) {
        continue;
      }
      // Skip non-button indicators (badges, checkboxes, switches, skip links).
      if (/badge|check|switch-track|skip-link|wizard-step-badge/i.test(sel)) {
        continue;
      }
      // Extract primary button class name(s) and confirm a matching :hover rule exists in the same file.
      const classTokens = [...sel.matchAll(/\.([a-z0-9_-]+)/gi)]
        .map((hit) => hit[1])
        .filter((cls) => cls !== "wt");
      const targetCls = classTokens[classTokens.length - 1];
      if (!targetCls) continue;
      const hoverRe = new RegExp(
        `\\.${targetCls.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}[^\\{]*:hover[^\\{]*\\{[^\\}]*--shell-primary(?:-hover)?`,
        "i",
      );
      if (!hoverRe.test(raw)) {
        missingHover.push(`${rel} :: ${sel}`);
      }
    }
  }
  expect(missingHover).toEqual([]);
});

it("keeps Trade chart footer, ticket flags row, and compact modals above .wt button/dialog specificity", () => {
  const srcRoot = fileURLToPath(new URL("./", import.meta.url));
  const tradeCss = readFileSync(
    join(srcRoot, "pages/TradeWorkspace.css"),
    "utf8",
  );
  expect(tradeCss).toMatch(
    /:root\.wt \.trd-chart-footer button\.trd-chart-footer-btn\s*\{[^}]*min-height:\s*17px[^}]*font-size:\s*10px/s,
  );
  expect(tradeCss).toMatch(
    /:root\.wt \.trd-chart-footer button\.trd-chart-footer-clock\s*\{[^}]*min-height:\s*17px[^}]*font-size:\s*10px/s,
  );
  expect(tradeCss).toMatch(
    /:root\.wt \.trd-opt-chip\s*\{[^}]*height:\s*23px[^}]*min-height:\s*23px/s,
  );
  expect(tradeCss).toMatch(
    /:root\.wt dialog\.dialog\.trd-limits-dialog\s*\{[^}]*width:\s*min\(440px/s,
  );
  expect(tradeCss).toMatch(
    /:root\.wt dialog\.dialog\.trd-sizer-dialog\s*\{[^}]*width:\s*min\(440px/s,
  );
});

it("keeps mobile Mine tiles within the canvas during a desktop resize", () => {
  const css = readFileSync(
    new URL("./pages/mine/MineTerminalGrid.css", import.meta.url),
    "utf8",
  );
  const tile = css.match(
    /@media \(max-width: 768px\)[\s\S]*?\.mine-tg-viewport\.is-stack-768 \.fased-tg-tile\s*\{([^}]*)\}/,
  )?.[1];
  expect(tile).toMatch(/max-width:\s*100%;/);
  expect(tile).toMatch(/transition:\s*none;/);
});
