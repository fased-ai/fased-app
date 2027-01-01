import { createHash, generateKeyPairSync, sign } from "node:crypto";
import { expect, test } from "@playwright/test";
import { auditPageAccessibility } from "./helpers/a11y-audit.ts";
import {
  installCoreFixture,
  ownedFixtureOrigins,
  start,
  stop,
  url,
} from "./helpers/core-fixture.ts";

installCoreFixture(false);

test("Strategy handoffs reject stale IDs before any draft and preserve saved News references", async ({
  page,
}) => {
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  const writes: string[] = [];
  page.on("request", (r) => {
    const path = new URL(r.url()).pathname;
    if (r.method() === "POST" && /^\/api\/v1\/tasks(?:\/|$)/.test(path))
      writes.push(path);
  });
  await page.goto(url + "/#overview");
  const openSeed = async (templateId: string) => {
    await page.evaluate(
      (id) =>
        sessionStorage.setItem(
          "fased.trade.workflow.seed.v1",
          JSON.stringify({
            templateId: id,
            symbol: "BTC",
            venue: "hyperliquid",
          }),
        ),
      templateId,
    );
    await page.goto(url + "/#strategies");
    await expect(page.getByTestId("deploy-wf-wf-grid-mm")).toBeVisible();
  };
  await openSeed("wf-unknown");
  await expect(page.locator(".trd-banner-error").first()).toContainText(
    "Unavailable",
  );
  await expect(page.getByTestId("strat-wf-seed-confirm")).toHaveCount(0);
  await page.goto(url + "/#overview");
  await expect(page.getByTestId("overview-trade-widget")).toBeVisible();
  await openSeed("wf-news-poly-kalshi-spread-guard");
  await expect(page.getByTestId("strat-wf-seed-confirm")).toContainText(
    "wf-news-poly-spread-guard",
  );
  await page.getByTestId("strat-wf-seed-cancel-btn").click();
  await expect(page.getByTestId("strat-wf-seed-confirm")).toHaveCount(0);
  expect(writes).toEqual([]);
});

test("Quant Lab IDE, 4-Gate validation, Unified Paper Engine, Journal Analytics, Overview widget & Dark/Light WCAG AA", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(150000);
  page.setDefaultTimeout(15000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const external: string[] = [];
  page.on("request", (r) => {
    const parsed = new URL(r.url());
    if (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      !ownedFixtureOrigins.has(parsed.origin)
    ) {
      external.push(r.url());
    }
  });
  const errors: string[] = [];
  let allowNextBadRequest = 0;
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") {
      const text = m.text();
      if (
        allowNextBadRequest > 0 &&
        text.includes("status of 400 (Bad Request)")
      ) {
        allowNextBadRequest--;
        return;
      }
      errors.push(text);
    }
  });

  // 1. Navigate #trade/strategies legacy alias -> resolves cleanly to standalone Strategies workspace with Strategies tab active.
  await page.goto(`${url}/#trade/strategies`);
  await expect(
    page.getByRole("heading", { name: "Strategies", exact: true, level: 1 }),
  ).toBeVisible();
  await expect(page.getByTestId("trade-studio-strategies")).toHaveAttribute(
    "aria-selected",
    "true",
  );

  // 2. Reject look-ahead shift(close, -1) on backtest, save custom FasedScript, run backtest + Validate strategy, then delete custom script.
  await page.getByLabel("Script ID", { exact: true }).fill("ui-ema-cross");
  await page.getByLabel("Name", { exact: true }).fill("UI EMA Cross");
  await page
    .getByLabel("Source code", { exact: true })
    .fill('plot("bad", shift(close, -1));');
  allowNextBadRequest++;
  await page.getByRole("button", { name: "Run backtest", exact: true }).click();
  await expect(page.getByRole("alert")).toBeVisible();

  await page
    .getByLabel("Source code", { exact: true })
    .fill(
      [
        'const f = input("fast", 6, 4, 14, 2);',
        'const s = input("slow", 16, 12, 24, 4);',
        "var streak = 0;",
        "streak = close > close[1] ? streak[1] + 1 : 0;",
        "const ef = ema(close, f);",
        "const es = ema(close, s);",
        'plot("EF", ef, "accent", "overlay");',
        "strategy({ long: crossover(ef, es), exitLong: crossunder(ef, es), stopLossPct: 2.0, leverage: 2, pyramiding: 2, partialTPs: [{ pct: 2, qtyPct: 50 }] });",
      ].join("\n"),
    );
  await page.getByTestId("strat-bars-select").selectOption("200");
  await page.locator("details.study-costs > summary").click();
  await page.getByTestId("strat-leverage-input").fill("2");
  await page.getByRole("button", { name: "Save script", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "UI EMA Cross", exact: true }),
  ).toBeVisible({ timeout: 10000 });

  // PR 5D.1: Save a second snapshot, inspect Version History, and restore v1.
  await page
    .getByLabel("Source code", { exact: true })
    .fill(
      [
        "// v2 tweaked note",
        'const f = input("fast", 8, 4, 14, 2);',
        'const s = input("slow", 16, 12, 24, 4);',
        "var streak = 0;",
        "streak = close > close[1] ? streak[1] + 1 : 0;",
        "const ef = ema(close, f);",
        "const es = ema(close, s);",
        'plot("EF", ef, "accent", "overlay");',
        "strategy({ long: crossover(ef, es), exitLong: crossunder(ef, es), stopLossPct: 2.0, leverage: 2, pyramiding: 2, partialTPs: [{ pct: 2, qtyPct: 50 }] });",
      ].join("\n"),
    );
  await page.getByRole("button", { name: "Save script", exact: true }).click();
  await page.getByTestId("lab-versions-btn").click();
  await expect(page.getByTestId("lab-version-history")).toBeVisible();
  await expect(page.getByTestId("lab-restore-ver-1")).toBeVisible();
  await page.getByTestId("lab-restore-ver-1").click();
  await expect(page.locator(".trd-banner-notice").first()).toContainText(
    "Restored v1",
  );
  await page.getByTestId("lab-versions-btn").click();

  await page.getByRole("button", { name: "Run backtest", exact: true }).click();
  await expect(page.getByTestId("lab-backtest-metrics")).toBeVisible();
  await expect(
    page.getByTestId("lab-backtest-metrics").locator(".lab-equity-line"),
  ).toBeVisible();
  await expect(page.getByTestId("lab-trades-table")).toBeVisible();

  await page.getByTestId("lab-plot-trades-btn").click();
  await expect(page).toHaveURL(/#trade$/);
  await expect(
    page
      .getByTestId("chart-tile-tile-1")
      .getByTestId("chart-backtest-badge-tile-1"),
  ).toBeVisible();
  await page.goto(`${url}/#strategies`);
  await expect(
    page.getByRole("heading", { name: "Strategies", exact: true, level: 1 }),
  ).toBeVisible();
  await page.getByRole("button", { name: "UI EMA Cross", exact: true }).click();

  await page
    .getByRole("button", { name: "Validate strategy", exact: true })
    .click();
  await expect(page.getByTestId("lab-four-gate")).toBeVisible();
  await expect(page.getByTestId("lab-four-gate")).toContainText(
    "Gate 1: Plateau",
  );
  await expect(
    page.getByTestId("lab-four-gate").locator(".lab-histogram").first(),
  ).toBeVisible();
  await expect(page.getByTestId("lab-gate1-heatmap")).toBeVisible();
  await page.getByTestId("lab-apply-best-params").click();
  await expect(page.locator(".trd-banner-notice").first()).toContainText(
    "Applied:",
  );

  // PR 6F.2: Run Walk-Forward & Monte Carlo stress tests directly inside #strategies.
  await page.getByTestId("strat-val-tab-walk_forward").click();
  await page.getByTestId("wf-folds-input").fill("3");
  await page.getByTestId("wf-run-btn").click();
  await expect(page.getByTestId("lab-walk-forward-results")).toBeVisible({
    timeout: 20000,
  });
  await expect(page.getByTestId("lab-wf-folds-table")).toBeVisible();

  await page.getByTestId("strat-val-tab-monte_carlo").click();
  await page.getByTestId("mc-iters-select").selectOption("250");
  await page.getByTestId("mc-run-btn").click();
  await expect(page.getByTestId("lab-monte-carlo-results")).toBeVisible({
    timeout: 20000,
  });
  await expect(page.getByTestId("lab-mc-fan-svg")).toBeVisible();
  await expect(page.getByTestId("lab-mc-dd-breaches")).toBeVisible();

  await page
    .getByRole("button", { name: "Delete UI EMA Cross", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "UI EMA Cross", exact: true }),
  ).toHaveCount(0);

  // 3. Switch to Terminal (#trade): verify unified Paper strip, settings drawer, advanced Paper strategies, submit & close leveraged Paper order.
  await page.getByTestId("strategies-open-trade-btn").click();
  await expect(page).toHaveURL(/#trade$/);
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const paperSummary = page.getByTestId("trade-paper-summary");
  await expect(paperSummary).toBeVisible();
  await expect(
    page
      .getByTestId("trade-ticket-pane")
      .getByRole("button", { name: "Account", exact: true }),
  ).toContainText("Paper");
  await expect(paperSummary).toContainText("Equity");
  await expect(paperSummary).toContainText("Free margin");
  await page.getByTestId("paper-settings-btn").click();
  const paperDrawer = page.getByTestId("paper-settings-drawer");
  await expect(paperDrawer).toBeVisible();
  await expect(
    paperDrawer.getByLabel("Starting capital", { exact: true }),
  ).toBeVisible();
  await page.getByTestId("paper-settings-btn").click();

  await page.getByTestId("order-type-more-btn").click();
  const moreMenu = page.getByTestId("order-type-more-menu");
  await expect(moreMenu).toContainText("Stop Market");
  await expect(moreMenu).toContainText("OCO");
  await expect(moreMenu).toContainText("Trailing %");
  await page.getByRole("button", { name: "Market", exact: true }).click();

  await page.getByLabel("Quantity", { exact: true }).fill("0.1");
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await page.getByTestId("trade-submit-buy-btn").click();

  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-positions").click();
  }
  const dock = page.getByTestId("trade-bottom-dock");
  await expect(dock).toContainText("Paper");
  await expect(dock).toContainText("BTC");
  await dock
    .getByRole("button", { name: "Close", exact: true })
    .first()
    .click();
  await expect(dock).not.toContainText("BTC");

  // 4. Switch to standalone Journal hub (#journal): verify analytics, CSV import, No-SL R display, Log Trade auto-PnL, annotation edit, sync, chart replay & lessons.
  await page.goto(`${url}/#journal`);
  await expect(
    page.getByRole("heading", { name: "Journal", exact: true, level: 1 }),
  ).toBeVisible();
  const closedTrades = page.getByTestId("desk-journal-list");
  await expect(page.getByTestId("journal-scope-paper")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(closedTrades).toContainText("BTC");
  await page.getByTestId("journal-scope-live").click();
  await expect(closedTrades).not.toContainText("BTC");
  await expect(page.getByTestId("journal-kpi-strip")).toHaveCount(0);
  await page.getByTestId("journal-scope-paper").click();
  await expect(closedTrades).toContainText("BTC");
  await expect(page.getByTestId("journal-kpi-strip")).toBeVisible();
  await expect(page.getByTestId("journal-equity-card")).toBeVisible();
  await expect(page.getByTestId("journal-calendar-card")).toBeVisible();
  await expect(page.getByTestId("journal-attribution-card")).toBeVisible();

  // Verify calendar anchors strictly to current UTC month.
  const expectedMonth = new Date().toLocaleDateString("en-US", {
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  });
  await expect(page.getByTestId("journal-cal-label")).toHaveText(expectedMonth);

  // Verify Log Trade modal auto-calculates Net PnL from Entry/Exit/Qty/Fee when PnL is left empty,
  // and displays "No SL" (never fabricated 2% R) when Stop Loss is blank.
  await page.getByTestId("journal-scope-observed").click();
  await expect(closedTrades).not.toContainText("BTC");
  await page.getByTestId("journal-log-btn").click();
  const logModal = page.getByTestId("journal-log-modal");
  await expect(logModal).toBeVisible();
  await logModal.getByLabel("Symbol", { exact: true }).fill("ETH");
  await logModal.getByLabel("Quantity", { exact: true }).fill("2");
  await logModal.getByLabel("Entry price", { exact: true }).fill("3000");
  await logModal.getByLabel("Exit price", { exact: true }).fill("3150");
  await logModal.getByLabel("Fee (USD)", { exact: true }).fill("5");
  await page.getByTestId("journal-log-submit").click();
  await expect(page.getByTestId("desk-journal-list")).toContainText("+$295.00");
  await expect(page.getByTestId("desk-journal-list")).toContainText("No SL");

  await page.getByTestId("journal-import-btn").click();
  await expect(page.getByTestId("journal-csv-modal")).toBeVisible();
  await page
    .getByTestId("journal-csv-payload")
    .fill(
      [
        "time,coin,dir,px,sz,closedPnl,fee,setup,tags,notes",
        "2026-12-06 10:00:00,BTC-USDC,Close Long,48200.5,0.5,420.25,4.10,vwap-breakout,trend,Open drive",
        "2026-12-07 14:30:00,SOL-USDC,Close Short,192.0,10,-115.50,1.20,mean-rev,fade,Stopped above VWAP",
      ].join("\n"),
    );
  await page.getByTestId("journal-csv-submit").click();
  await expect(page.getByTestId("desk-journal-list")).toContainText("mean-rev");
  await expect(
    page
      .getByTestId("journal-equity-card")
      .getByRole("img", { name: "Equity & drawdown" }),
  ).toBeVisible();

  await page
    .getByTestId("journal-attribution-card")
    .getByRole("tab", { name: "Tags", exact: true })
    .click();
  await expect(page.getByTestId("journal-attribution-card")).toContainText(
    "trend",
  );
  await page
    .getByTestId("journal-attribution-card")
    .getByRole("tab", { name: "Sources", exact: true })
    .click();
  await expect(page.getByTestId("journal-attribution-card")).toContainText(
    "csv",
  );

  await page
    .getByTestId("desk-journal-list")
    .getByRole("button", { name: /Edit SOL/ })
    .first()
    .click();
  await page.getByTestId("journal-edit-setup").fill("orb-reclaim");
  await page.getByTestId("journal-edit-tags").fill("a-plus, solana-perp");
  await page.getByTestId("journal-edit-notes").fill("Verified PR 4E note");
  await page.getByTestId("journal-edit-save").click();
  await expect(page.getByTestId("desk-journal-list")).toContainText(
    "Verified PR 4E note",
  );

  await page.getByTestId("journal-sync-btn").click();
  await expect(page.locator(".trd-journal-notice")).toContainText(
    "Synced fills",
  );

  await page
    .getByLabel("Rule", { exact: true })
    .fill("Stay flat during FOMC window");
  await page.getByRole("button", { name: "Add lesson", exact: true }).click();
  const lessonsList = page.getByTestId("desk-lessons-list");
  await expect(lessonsList).toContainText("Stay flat during FOMC window");
  await lessonsList
    .getByRole("button", {
      name: "Delete Stay flat during FOMC window",
      exact: true,
    })
    .click();
  await expect(lessonsList).not.toContainText("Stay flat during FOMC window");

  // Keep simulated and imported records out of Live when switching scopes.
  await expect(page.getByTestId("journal-open-positions")).toBeVisible();
  await page.getByTestId("journal-scope-paper").click();
  await page.getByTestId("journal-scope-live").click();
  await expect(closedTrades).not.toContainText("BTC");
  await expect(closedTrades).not.toContainText("mean-rev");
  await page.getByTestId("journal-scope-observed").click();
  await page.getByTestId("journal-tab-ideas").click();
  await expect(page.getByTestId("journal-ideas-section")).toBeVisible();
  await page.getByTestId("journal-new-idea-btn").click();
  const ideaModal = page.getByTestId("journal-idea-modal");
  await expect(ideaModal).toBeVisible();
  await ideaModal.getByLabel("Symbol", { exact: true }).fill("ETH");
  await ideaModal
    .getByLabel("Idea title", { exact: true })
    .fill("ETH VWAP reclaim");
  await ideaModal.getByLabel("Entry price", { exact: true }).fill("3000");
  await ideaModal.getByLabel("Target", { exact: true }).fill("3300");
  await ideaModal.getByLabel("Invalidation", { exact: true }).fill("2900");
  await page.getByTestId("journal-idea-save").click();
  await expect(page.getByTestId("journal-ideas-section")).toContainText(
    "ETH VWAP reclaim",
  );
  await expect(page.getByTestId("journal-ideas-section")).toContainText("3.0R");
  await page.getByTestId("journal-tab-overview").click();

  await page
    .getByTestId("desk-journal-list")
    .getByRole("button", { name: "Chart SOL", exact: true })
    .first()
    .click();
  await expect(page).toHaveURL(/#trade$/);

  // 5. Verify #desk deep-link resolves cleanly to #trade Terminal (retired 8-seat Desk UI does not render).
  await page.goto(`${url}/#desk`);
  await expect(
    page.getByRole("heading", { name: "Trade", exact: true, level: 1 }),
  ).toBeVisible();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await expect(page.getByTestId("trade-paper-summary")).toBeVisible();
  await expect(page.getByTestId("lab-tab-desk")).toHaveCount(0);
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }

  // Plot on chart jumps straight from #strategies to #trade with active script selected on tile-1.
  await page.goto(`${url}/#strategies`);
  await expect(
    page.getByRole("heading", { name: "Strategies", exact: true, level: 1 }),
  ).toBeVisible();
  await page
    .getByRole("button", { name: "Plot on chart", exact: true })
    .click();
  await expect(page).toHaveURL(/#trade$/);
  await expect(
    page
      .getByTestId("chart-tile-tile-1")
      .getByTestId("chart-strategies-btn-tile-1"),
  ).toHaveAttribute("data-script-id", "ema-rsi-trend");

  // 4. PR 2C: Indicators Library (#strategies/indicators) -> 20 built-in indicators -> AST evaluate -> Save -> Publish to Hub -> Install -> Plot on chart.
  await page.goto(`${url}/#strategies`);
  await page.getByTestId("trade-tab-indicators").click();
  await expect(
    page.getByRole("button", { name: "Moving Average Ribbon", exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Supertrend (10, 3)", exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Orderflow Delta & CVD", exact: true }),
  ).toBeVisible();
  const indRowsCount = await page.locator(".trd-list-row").count();
  expect(indRowsCount).toBeGreaterThanOrEqual(20);
  await page.getByTestId("ind-evaluate-btn").click();
  await expect(page.getByTestId("ind-preview-svg").first()).toBeVisible();

  await page.getByLabel("Script ID", { exact: true }).fill("ui-custom-vwap");
  await page.getByLabel("Name", { exact: true }).fill("UI Custom VWAP");
  await page
    .getByRole("button", { name: "Save indicator", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "UI Custom VWAP", exact: true }),
  ).toBeVisible();

  await page.getByTestId("ind-publish-hub-btn").click();
  await expect(page.locator(".trd-banner-notice").first()).toContainText(
    "Published to Hub",
  );

  await page.getByTestId("ind-mode-hub").click();
  await expect(
    page.getByRole("button", {
      name: "VWAP Sigma Volatility Bands",
      exact: true,
    }),
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: "UI Custom VWAP", exact: true }),
  ).toBeVisible();
  await page
    .locator(".trd-list-row", { hasText: "VWAP Sigma Volatility Bands" })
    .getByRole("button", { name: "Install", exact: true })
    .click();
  await expect(
    page.getByRole("button", {
      name: "VWAP Sigma Volatility Bands",
      exact: true,
    }),
  ).toBeVisible();
  await page.getByTestId("ind-plot-chart-btn").click();
  await expect(page).toHaveURL(/#trade$/);
  await expect(
    page
      .getByTestId("chart-tile-tile-1")
      .getByTestId("chart-indicators-btn-tile-1"),
  ).toHaveAttribute("data-script-id", "hub-vwap-sigma-bands");

  // 5. PR 2C: Strategies Hub & Tasks workflow bridge (#strategies -> Hub -> Automate in Tasks -> #tasks composer prefill).
  await page.goto(`${url}/#strategies`);
  await page.getByTestId("strat-mode-hub").click();
  await expect(
    page.getByRole("button", { name: "Momentum RSI Filter", exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole("button", {
      name: "Hyperliquid Breakout Workflow",
      exact: true,
    }),
  ).toBeVisible();
  // PR 4D: GitHub registry panel lists fased-ai/fased-hub and Sync Hub works cleanly.
  await page.getByTestId("hub-sources-toggle").click();
  await expect(page.getByTestId("hub-sources-panel")).toContainText(
    "fased-ai/fased-hub",
  );
  await page.getByTestId("hub-sync-btn").click();
  await expect(page.locator(".trd-banner-notice").first()).toBeVisible({
    timeout: 15000,
  });

  await page.getByTestId("strat-mode-library").click();
  await page
    .getByRole("button", { name: "EMA + RSI Momentum", exact: true })
    .click();
  // PR 5D.2: Unified "Deploy to Tasks" dialog deploys FasedScript workflow bound to the script.
  await page.getByTestId("strat-deploy-task-btn").click();
  await expect(page.getByTestId("deploy-task-modal")).toBeVisible();
  await page.getByTestId("deploy-task-confirm-btn").click();
  await expect(page.locator(".tsk-canvas-viewport")).toBeVisible();
  await expect(page.getByTestId("strat-wf-head-bar")).toContainText(
    "EMA + RSI Momentum",
  );
  await page.getByTestId("deploy-wf-wf-grid-mm").click();
  await expect(page.locator(".tsk-canvas-viewport")).toBeVisible();
  await page.getByRole("button", { name: "Run Flow", exact: true }).click();
  await expect(page.getByTestId("strat-wf-run-status")).toContainText(
    "paper · active",
    { timeout: 10000 },
  );
  await page.getByTestId("strat-mode-script").click();

  await page.getByTestId("strat-deploy-task-btn").click();
  await expect(page.getByTestId("deploy-task-modal")).toBeVisible();
  await page.getByTestId("deploy-task-open-composer-btn").click();
  await expect(page).toHaveURL(/#tasks$/);
  await expect(
    page.getByRole("dialog").getByLabel("Script ID", { exact: true }),
  ).toHaveValue("ema-rsi-trend");
  await page.keyboard.press("Escape");

  await page.goto(`${url}/#overview`);
  await expect(page.getByTestId("overview-trade-widget")).toContainText(
    "Paper",
  );

  // 6. Dark & Light WCAG AA contrast + zero horizontal overflow across decoupled #strategies, #strategies/indicators, and #journal (via legacy #lab & #trade/journal aliases).
  for (const theme of ["dark", "light"] as const) {
    await page.evaluate((chosenTheme) => {
      localStorage.setItem(
        "fased.ui-preferences.v1",
        JSON.stringify({ theme: chosenTheme, language: "en", rail: true }),
      );
    }, theme);
    await page.reload();

    for (const check of [
      {
        hash: "#strategies/indicators",
        heading: "Strategies",
        checkTitles: false,
      },
      { hash: "#lab", heading: "Strategies", checkTitles: true },
      { hash: "#trade/journal", heading: "Journal", checkTitles: false },
    ]) {
      await page.goto(`${url}/${check.hash}`);
      await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
      await expect(
        page.getByRole("heading", {
          name: check.heading,
          exact: true,
          level: 1,
        }),
      ).toBeVisible();
      const report = await auditPageAccessibility(page, {
        checkContrast: true,
      });
      expect(
        report.violations,
        `[${theme}] ${check.hash} a11y violations:\n${JSON.stringify(report.violations, null, 2)}`,
      ).toEqual([]);
      const overflow = await page.evaluate(
        () =>
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
      );
      expect(
        overflow,
        `[${theme}] ${check.hash} horizontal overflow on mobile=${isMobile}`,
      ).toBeLessThanOrEqual(1);
      if (check.checkTitles) {
        await expect(page.locator(".lab-row-title").first()).toBeVisible();
        const titles = await page.evaluate(() =>
          Array.from(document.querySelectorAll(".lab-row-title")).map((el) => ({
            text: (el.textContent || "").slice(0, 60),
            whiteSpace: getComputedStyle(el).whiteSpace,
            scrollWidth: el.scrollWidth,
            clientWidth: el.clientWidth,
          })),
        );
        for (const t of titles) {
          expect(t.whiteSpace, `lab title wrap failed: ${t.text}`).toBe(
            "normal",
          );
          expect(
            t.scrollWidth,
            `lab title overflow (${t.text}): ${t.scrollWidth} > ${t.clientWidth}`,
          ).toBeLessThanOrEqual(t.clientWidth + 1);
        }
      }
    }
  }

  expect(external).toEqual([]);
  expect(errors).toEqual([]);
  expect(allowNextBadRequest).toBe(0);
});

test("Hub desk blueprints install separately and survive Trade reload", async ({
  page,
}) => {
  test.setTimeout(90000);
  await start(false, "127.0.0.1:0", "local", false);
  await page.goto(url + "/#strategies");
  await page.getByRole("button", { name: "Skip for now", exact: true }).click();
  await expect(page.getByTestId("strat-mode-hub")).toBeVisible();
  // Publish to this test's loopback registry through the real v3 verifier.
  const { privateKey, publicKey } = generateKeyPairSync("ed25519");
  const authorPubKeyHex = publicKey
    .export({ type: "spki", format: "der" })
    .subarray(-32)
    .toString("hex");
  const packages = ["BTC", "ETH"].map((symbol) => {
    const id = "hub-" + "a".repeat(57) + symbol.toLowerCase();
    const payload = JSON.stringify({
      symbol,
      preset: "minimal_laptop",
      rule: "Review " + symbol,
    });
    const pkg = {
      id,
      kind: "desk_blueprint",
      version: "1.0.0",
      name: symbol + " review desk",
      authorName: "Fixture",
      authorPubKeyHex,
      description: "",
      category: "",
    };
    const manifest = {
      schema: "fased-hub-manifest/3",
      ...pkg,
      priceMonthlyUsd: "0.000000",
      priceMonthlyFcod: "0.000000",
      platformFeePct: 0,
      verified4Gate: false,
      satBondAmount: 0,
      satBondStatus: "deferred_wen_hold",
      payloadSha256: createHash("sha256").update(payload).digest("hex"),
    };
    return {
      ...pkg,
      payload,
      signatureHex: sign(
        null,
        Buffer.from(JSON.stringify(manifest)),
        privateKey,
      ).toString("hex"),
    };
  });
  await page.evaluate(async (entries) => {
    const auth = {
      Authorization:
        "Bearer " + sessionStorage.getItem("fased.core.session.v1"),
    };
    const { csrfToken } = await (
      await fetch("/api/v1/auth/state", { headers: auth })
    ).json();
    for (const pkg of entries) {
      const r = await fetch("/api/v1/hub/publish", {
        method: "POST",
        headers: {
          ...auth,
          "X-CSRF-Token": csrfToken,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(pkg),
      });
      if (!r.ok) throw Error(await r.text());
    }
  }, packages);
  await page.reload();
  await page.getByTestId("strat-mode-hub").click();
  for (const pkg of packages) {
    const row = page.locator(".trd-list-row").filter({ hasText: pkg.name });
    await expect(row).toBeVisible({ timeout: 10000 });
    await row.getByRole("button", { name: "Install", exact: true }).click();
    await expect(page.locator(".trd-banner-notice").first()).toContainText(
      pkg.name,
    );
  }
  await page.goto(url + "/#trade");
  await page.reload();
  const saved = page.locator(".fased-tpl-saved-pick");
  // Apply ETH first so the default BTC chart cannot satisfy either check.
  for (const pkg of packages.reverse()) {
    await page.getByTestId("trade-template-trigger").click();
    await expect(saved).toHaveCount(2);
    await saved.filter({ hasText: pkg.name }).click();
    await expect
      .poll(() =>
        page.evaluate(() => {
          const store = JSON.parse(
            localStorage.getItem("fased.trade.workspaces.v2") || "{}",
          );
          return store.workspaces?.find(
            (ws: { id: string }) => ws.id === store.activeWorkspaceId,
          )?.config.tiles[0].symbol;
        }),
      )
      .toBe(JSON.parse(pkg.payload).symbol);
  }

  // Copy from the pinned inspector. The catalog ID must still address the
  // original, including when the full-length package ID starts with "hub-".
  await page.goto(url + "/#strategies");
  await page.reload();
  await page.getByTestId("strat-mode-hub").click();
  const original = packages[0];
  await page.getByTestId("hub-inspect-btn-" + original.id).click();
  await page.getByTestId("hub-inspect-install-btn").click();
  await expect(page.getByTestId("hub-collision-prompt")).toBeVisible();
  const response = page.waitForResponse(
    (r) =>
      r.request().method() === "POST" &&
      r.url().endsWith("/api/v1/hub/install"),
  );
  await page.getByTestId("hub-install-copy-btn").click();
  const copied = await (await response).json();
  expect(copied.id).toBe(original.id);
  expect(copied.deployedId).toMatch(/^hub-[a-z0-9-]{60}$/);
  expect(copied.deployedId).not.toBe(original.id);
  await expect(page.getByTestId("hub-inspect-modal")).toHaveCount(0);
  await page.goto(url + "/#trade");
  await page.reload();
  await page.getByTestId("trade-template-trigger").click();
  await expect(saved).toHaveCount(3);
  await expect(saved.filter({ hasText: original.name })).toHaveCount(2);
});

test("Wallet settings links and compact system rows stay usable", async ({
  page,
}) => {
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  for (const tab of ["security", "permissions"]) {
    await page.goto(url + "/#wallets/" + tab);
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog.locator('button[aria-current="page"]')).toHaveText(
      new RegExp(tab, "i"),
    );
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
  }
  await page.setViewportSize({ width: 360, height: 740 });
  await page.goto(url + "/#settings/system");
  const rows = page.locator(".sys-db-row");
  await expect(rows.first()).toBeVisible();
  expect(
    await rows.evaluateAll((items) =>
      items.every((row) => {
        const [name, size] = Array.from(row.children, (c) =>
          c.getBoundingClientRect(),
        );
        return name.bottom <= size.top && row.scrollWidth <= row.clientWidth;
      }),
    ),
  ).toBe(true);
});
