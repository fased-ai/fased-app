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

test("Quant Lab IDE, 4-Gate validation, Multi-Seat Paper/Shadow Desk, Overview widget & Dark/Light WCAG AA", async ({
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

  // 1. Navigate #strategies alias -> resolves cleanly to #trade/strategies ("Trade") with Strategies tab active.
  await page.goto(`${url}/#strategies`);
  await expect(
    page.getByRole("heading", { name: "Trade", exact: true, level: 1 }),
  ).toBeVisible();
  await expect(page.getByTestId("lab-tab-scripts")).toHaveAttribute(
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
      'const f = input("fast", 6, 4, 10, 2);\nconst ef = ema(close, f);\nconst es = ema(close, 16);\nplot("EF", ef, "accent", "overlay");\nstrategy({ long: crossover(ef, es), exitLong: crossunder(ef, es), stopLossPct: 2.0 });',
    );
  await page.getByRole("button", { name: "Save script", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "UI EMA Cross", exact: true }),
  ).toBeVisible({ timeout: 10000 });

  await page.getByRole("button", { name: "Run backtest", exact: true }).click();
  await expect(page.getByTestId("lab-backtest-metrics")).toBeVisible();
  await expect(
    page.getByTestId("lab-backtest-metrics").locator(".lab-equity-line"),
  ).toBeVisible();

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

  await page
    .getByRole("button", { name: "Delete UI EMA Cross", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "UI EMA Cross", exact: true }),
  ).toHaveCount(0);

  // 3. Switch to Paper Desk tab: verify 8-seat roster, Shadow cycle, Paper approval + Close, Emergency stop CONFIRM gate.
  await page.getByTestId("lab-tab-desk").click();
  const roster = page.getByTestId("desk-seat-roster");
  await expect(roster).toContainText("Chief of Staff");
  await expect(roster).toContainText("Skeptic");
  await expect(roster).toContainText("Paper Executor");
  await expect(roster).toContainText("Paper only");

  await page
    .getByRole("button", { name: "Run 8-Seat Cycle", exact: true })
    .click();
  await expect(roster).toContainText("Simulated");

  // Switch limits & cycle mode to paper -> cycle -> Approve -> Close position.
  await page.getByLabel("Mode", { exact: true }).selectOption("paper");
  await page.getByRole("button", { name: "Save limits", exact: true }).click();
  await page
    .getByRole("button", { name: "Run 8-Seat Cycle", exact: true })
    .click();

  const ticketsList = page.getByTestId("desk-tickets-list");
  await expect(
    ticketsList.getByRole("button", { name: "Approve", exact: true }),
  ).toBeVisible();
  await ticketsList
    .getByRole("button", { name: "Approve", exact: true })
    .click();

  const positionsList = page.getByTestId("desk-positions-list");
  await expect(
    positionsList.getByRole("button", { name: "Close", exact: true }),
  ).toBeVisible();
  await positionsList
    .getByRole("button", { name: "Close", exact: true })
    .click();
  await expect(positionsList).toContainText("No open positions");

  // Emergency stop requires CONFIRM to clear.
  const killBar = page.getByTestId("desk-kill-bar");
  await killBar
    .getByRole("button", { name: "Emergency stop", exact: true })
    .click();
  await expect(killBar).toContainText("Emergency stop");
  allowNextBadRequest++;
  await killBar
    .getByRole("button", { name: "Resume trading", exact: true })
    .click();
  await expect(page.getByRole("alert").first()).toContainText("CONFIRM");
  await killBar.getByLabel("Confirm", { exact: true }).fill("CONFIRM");
  await killBar
    .getByRole("button", { name: "Resume trading", exact: true })
    .click();
  await expect(killBar).toContainText("Active");

  // 4. Switch to Journal tab: verify Tradervue analytics, CSV import, annotation edit, sync, chart replay & lessons.
  await page.getByTestId("lab-tab-journal").click();
  await expect(page.getByTestId("desk-journal-list")).toContainText("BTC");
  await expect(page.getByTestId("journal-kpi-strip")).toBeVisible();
  await expect(page.getByTestId("journal-equity-card")).toBeVisible();
  await expect(page.getByTestId("journal-calendar-card")).toBeVisible();
  await expect(page.getByTestId("journal-attribution-card")).toBeVisible();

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
  await expect(page.getByRole("status")).toContainText("Synced fills");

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

  await page
    .getByTestId("desk-journal-list")
    .getByRole("button", { name: "Chart SOL", exact: true })
    .first()
    .click();
  await expect(page).toHaveURL(/#trade$/);

  // 5. Verify #desk deep-link opens Paper Desk tab directly (#trade/desk).
  await page.goto(`${url}/#desk`);
  await expect(page.getByTestId("lab-tab-desk")).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(page.getByTestId("desk-seat-roster")).toBeVisible();

  // Plot on chart jumps straight to #trade with active script selected on tile-1.
  await page.getByTestId("lab-tab-scripts").click();
  await page
    .getByRole("button", { name: "Plot on chart", exact: true })
    .click();
  await expect(page).toHaveURL(/#trade$/);
  await expect(
    page
      .getByTestId("chart-tile-tile-1")
      .getByRole("button", { name: "Indicator script", exact: true }),
  ).toHaveAttribute("data-script-id", "ema-rsi-trend");

  // 4. PR 2C: Indicators Library (#trade/indicators) -> 20 built-in indicators -> AST evaluate -> Save -> Publish to Hub -> Install -> Plot on chart.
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
  await expect(page.getByRole("status")).toContainText("Published to Hub");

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
      .getByRole("button", { name: "Indicator script", exact: true }),
  ).toHaveAttribute("data-script-id", "hub-vwap-sigma-bands");

  // 5. PR 2C: Strategies Hub & Tasks workflow bridge (#trade/strategies -> Hub -> Automate in Tasks -> #tasks composer prefill).
  await page.getByTestId("lab-tab-scripts").click();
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
  await expect(page.getByRole("status")).toBeVisible();

  await page.getByTestId("strat-mode-library").click();
  await page
    .getByRole("button", { name: "EMA + RSI Momentum", exact: true })
    .click();
  // PR 4D: Deploy as Task from Script Lab launches visual FasedScript workflow bound to the script.
  await page.getByTestId("strat-deploy-workflow-btn").click();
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

  await page.getByTestId("strat-automate-task-btn").click();
  await expect(page).toHaveURL(/#tasks$/);
  await expect(
    page.getByRole("dialog").getByLabel("Script ID", { exact: true }),
  ).toHaveValue("ema-rsi-trend");
  await page.keyboard.press("Escape");

  await page.goto(`${url}/#overview`);
  await expect(page.getByTestId("overview-desk-widget")).toContainText("paper");

  // 6. Dark & Light WCAG AA contrast + zero horizontal overflow across #lab and #overview.
  for (const theme of ["dark", "light"] as const) {
    await page.evaluate((chosenTheme) => {
      localStorage.setItem(
        "fased.ui-preferences.v1",
        JSON.stringify({ theme: chosenTheme, language: "en", rail: true }),
      );
    }, theme);
    await page.reload();

    await page.goto(`${url}/#lab`);
    await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
    for (const tabTestId of [
      "trade-tab-indicators",
      "lab-tab-scripts",
      "lab-tab-desk",
      "lab-tab-journal",
    ]) {
      await page.getByTestId(tabTestId).click();
      const report = await auditPageAccessibility(page, {
        checkContrast: true,
      });
      expect(
        report.violations,
        `[${theme}] #lab (${tabTestId}) a11y violations:\n${JSON.stringify(report.violations, null, 2)}`,
      ).toEqual([]);
      const overflow = await page.evaluate(
        () =>
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
      );
      expect(
        overflow,
        `[${theme}] #lab (${tabTestId}) horizontal overflow on mobile=${isMobile}`,
      ).toBeLessThanOrEqual(1);
      if (tabTestId === "lab-tab-scripts") {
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
