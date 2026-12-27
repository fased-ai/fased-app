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

test("News unified Command Terminal (#news), deep 3-pane Wire (#news/wire), prediction filters, Directory, DAG handoff, chart pins & Dark/Light AA contrast", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(120000);
  page.setDefaultTimeout(12000);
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
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });

  // 1. Navigate to #intel legacy alias and verify unified 24x24 Zero-Tab News Terminal Grid renders by default.
  await page.goto(`${url}/#intel`);
  await expect(
    page.getByRole("heading", { name: "News", exact: true, level: 1 }),
  ).toBeVisible();
  await expect(page.getByTestId("news-command-terminal")).toBeVisible();
  await expect(page.getByTestId("news-terminal-grid")).toBeVisible();
  await expect(page.getByTestId("news-market-tape")).toBeVisible();
  await expect(page.getByTestId("wire-sentiment-strip")).toHaveCount(0);
  await expect(page.locator(".nws-grid-dot")).toHaveCount(0);
  await expect(page.getByTestId("news-live-streams-btn")).toHaveCount(0);
  await expect(page.getByTestId("news-data-apis-btn")).toHaveCount(0);
  await expect(page.getByTestId("terminal-wire-list")).toBeVisible();

  // Auto-selected inline Story Trade Card is populated immediately inside Wire without requiring a click.
  await expect(page.getByTestId("intel-inspector")).not.toContainText(
    "Select a headline to inspect details.",
  );
  // Wire Signal toggle lives in the tile top bar.
  await page.getByTestId("wire-mode-signal").click();
  await expect(page.getByTestId("wire-mode-signal")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await page.getByTestId("wire-mode-all").click();

  if (!isMobile) {
    // The approved Markets template contains seven panes and no embedded TV.
    await expect(page.locator(".nws-grid-tile")).toHaveCount(7);
    await expect(page.getByTestId("terminal-panel-heatmap")).toBeVisible();
    await expect(page.getByTestId("heatmap-breadth-strip")).toHaveCount(0);
    await expect(page.getByTestId("terminal-panel-livetv")).toHaveCount(0);
    await expect(page.getByTestId("news-situation-map")).toHaveCount(0);
    await expect(page.getByTestId("terminal-panel-watchlist")).toBeVisible();
    await expect(page.getByTestId("terminal-panel-scatter")).toBeVisible();
    // Velocity defaults to zero-overlap Bars ladder and can switch cleanly to responsive Scatter plot.
    await expect(page.getByTestId("velocity-bars-list")).toBeVisible();
    await page.getByTestId("velocity-view-plot").click();
    await expect(page.getByTestId("scatter-status-bar")).toBeVisible();
    await page.getByTestId("velocity-view-bars").click();
    await expect(page.getByTestId("velocity-bars-list")).toBeVisible();
    await expect(page.getByTestId("terminal-panel-predictions")).toBeVisible();
    await expect(page.getByTestId("terminal-panel-calendar")).toBeVisible();
    await expect(page.getByTestId("cal-compact-list-view")).toBeVisible();
    await expect(page.getByTestId("news-regime-gauge")).toBeVisible();
    await expect(page.getByTestId("news-sentiment-pulse")).toBeVisible();

    // Tape has no single breaking headline pill, and displays expanded Sentiment + Live Warning bars.
    await expect(page.getByTestId("news-tape-flash")).toHaveCount(0);
    await expect(page.getByTestId("news-tape-mood")).toBeVisible();
    await expect(page.getByTestId("news-tape-warning")).toBeVisible();

    // Verify guaranteed independent inner scrolling inside Wire (never clipped/stuck at bottom!).
    const wireScrollCheck = await page
      .getByTestId("terminal-wire-list")
      .evaluate((el) => {
        el.scrollTop = 120;
        return {
          clientHeight: el.clientHeight,
          scrollHeight: el.scrollHeight,
          scrollTop: el.scrollTop,
          overflowY: getComputedStyle(el).overflowY,
        };
      });
    expect(wireScrollCheck.overflowY).toBe("auto");
    expect(wireScrollCheck.clientHeight).toBeGreaterThan(120);
    if (wireScrollCheck.scrollHeight > wireScrollCheck.clientHeight + 4) {
      expect(wireScrollCheck.scrollTop).toBeGreaterThan(0);
    }

    // Manual per-pane tabs: hover tile header and click + in right control cluster to stack a tab without changing tile count.
    const wireTileId = "markets-command-wire-3";
    await page.getByTestId(`grid-tile-${wireTileId}`).hover();
    await page.getByTestId(`grid-add-tab-btn-${wireTileId}`).click();
    await expect(
      page.getByTestId(`grid-add-tab-pop-${wireTileId}`),
    ).toBeVisible();
    await page.getByTestId("grid-add-tab-kind-story").click();
    await expect(page.locator(".nws-grid-tile")).toHaveCount(7);
    await expect(
      page.locator(`[data-testid^="grid-tab-${wireTileId}-"]`),
    ).toHaveCount(2);
    // Close the manually added tab to restore single-pane Wire cleanly.
    await page
      .locator(`[data-testid^="grid-tab-${wireTileId}-"]`)
      .last()
      .hover();
    await page
      .locator(`[data-testid^="grid-tab-close-${wireTileId}-"]`)
      .last()
      .click({ force: true });
    await expect(
      page.locator(`[data-testid^="grid-tab-${wireTileId}-"]`),
    ).toHaveCount(0);

    // Toggle Heatmap 24h <-> Mood mode (inside tile top bar).
    await page.getByTestId("heatmap-mode-sentiment").click();
    await expect(page.getByTestId("heatmap-mode-sentiment")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    // A duplicate heatmap owns its own controls and cannot reset its neighbor.
    await page.getByTestId("terminal-add-pane-btn").click();
    await page.getByTestId("add-pane-kind-heatmap").click();
    const secondHeatmap = page
      .locator('[data-testid^="grid-tile-pane-heatmap-"]')
      .last();
    const secondId = (await secondHeatmap.getAttribute("data-testid"))!.slice(
      "grid-tile-".length,
    );
    await expect(
      secondHeatmap.getByRole("button", { name: "24h", exact: true }),
    ).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByTestId("heatmap-mode-sentiment")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await secondHeatmap
      .getByRole("button", { name: "Mood", exact: true })
      .click();
    await page.getByTestId(`grid-close-${secondId}`).click({ force: true });
    await expect(secondHeatmap).toHaveCount(0);
    // A removed instance can surrender its ID. Its draft must not reappear.
    await page.getByTestId("terminal-add-pane-btn").click();
    await page.getByTestId("add-pane-kind-heatmap").click();
    await expect(
      secondHeatmap.getByRole("button", { name: "24h", exact: true }),
    ).toHaveAttribute("aria-pressed", "true");
    await page.getByTestId(`grid-close-${secondId}`).click({ force: true });
    await expect(secondHeatmap).toHaveCount(0);
    await page.getByTestId("heatmap-mode-price").click();

    // Desk Topic dropdown: Geo swaps Heatmap to Map; Macro/All returns to Heatmap.
    await page.getByTestId("terminal-topic-btn").click();
    await expect(page.getByTestId("terminal-topic-menu")).toBeVisible();
    await page.getByTestId("terminal-lens-geo").click();
    await expect(page.getByTestId("news-situation-map")).toBeVisible();
    await page.getByTestId("terminal-topic-btn").click();
    await page.getByTestId("terminal-lens-macro").click();
    await expect(page.getByTestId("terminal-topic-btn")).toContainText("Macro");
    await expect(page.getByTestId("terminal-panel-heatmap")).toBeVisible();
    await page.getByTestId("terminal-topic-btn").click();
    await page.getByTestId("terminal-lens-all").click();

    // 1a. Switchable zero-tab Desk Templates (Geo War Room shows Map without Live TV).
    await page.getByTestId("terminal-templates-btn").click();
    await expect(page.getByTestId("terminal-templates-modal")).toBeVisible();
    await page.getByTestId("template-card-geo-war-room").click();
    await expect(page.getByTestId("news-situation-map")).toBeVisible();
    await expect(page.getByTestId("terminal-panel-livetv")).toHaveCount(0);
    await page.getByTestId("terminal-templates-btn").click();
    await page.getByTestId("template-card-markets-command").click();
    await expect(page.getByTestId("terminal-panel-heatmap")).toBeVisible();

    // Add a second independent News Wire pane, pin its scope to Crypto, maximize/restore & close it.
    const initialTileCount = await page.locator(".nws-grid-tile").count();
    await page.getByTestId("terminal-add-pane-btn").click();
    await expect(page.getByTestId("terminal-add-pane-drawer")).toBeVisible();
    await page.getByTestId("add-pane-kind-wire").click();
    await expect(page.locator(".nws-grid-tile")).toHaveCount(
      initialTileCount + 1,
    );
    const addedTile = page
      .locator('[data-testid^="grid-tile-pane-wire-"]')
      .last();
    const addedSignal = addedTile.getByRole("button", {
      name: "Signal",
      exact: true,
    });
    await addedSignal.click();
    await expect(addedSignal).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByTestId("wire-mode-all")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    const addedId = (
      (await addedTile.getAttribute("data-testid")) || ""
    ).replace("grid-tile-", "");
    await page
      .getByTestId(`grid-settings-btn-${addedId}`)
      .click({ force: true });
    await expect(
      page.getByTestId(`grid-settings-pop-${addedId}`),
    ).toBeVisible();
    await page.getByTestId("grid-scope-pinned").click();
    await page.getByTestId("grid-pin-topic-crypto").click();
    await expect(page.getByTestId(`grid-scope-chip-${addedId}`)).toContainText(
      "Crypto",
    );
    await page.keyboard.press("Escape");
    await page
      .getByTestId(`grid-maximize-btn-${addedId}`)
      .click({ force: true });
    await expect(addedTile).toHaveClass(/is-maximized/);
    await page.keyboard.press("Escape");
    await expect(addedTile).not.toHaveClass(/is-maximized/);
    await page.getByTestId(`grid-close-${addedId}`).click({ force: true });
    await expect(page.locator(".nws-grid-tile")).toHaveCount(initialTileCount);

    // 1b. Inline Quick-Trade Slide-Over Drawer (real Paper order execution inside #news) + Reset Layout.
    await page.getByTestId("wl-quick-trade-BTC").click();
    const qtDrawer = page.getByTestId("news-quick-trade-drawer");
    await expect(qtDrawer).toBeVisible();
    await qtDrawer.getByTestId("quick-trade-submit-btn").click();
    await expect(qtDrawer.getByTestId("quick-trade-success")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(qtDrawer).toHaveCount(0);

    // 1c. Bidirectional Trading panes inside #news (Chart + Order Ticket) & unified Templates Reset Layout (no duplicate top-bar reset button).
    await expect(page.getByTestId("terminal-reset-layout-btn")).toHaveCount(0);
    await page.getByTestId("terminal-add-pane-btn").click();
    await page.getByTestId("add-pane-kind-trade_chart").click();
    await expect(page.getByTestId("news-trade-bridge-chart")).toBeVisible();
    await page.getByTestId("terminal-add-pane-btn").click();
    await page.getByTestId("add-pane-kind-trade_ticket").click();
    await expect(page.getByTestId("news-trade-bridge-ticket")).toBeVisible();

    await page.getByTestId("terminal-templates-btn").click();
    await page.getByTestId("terminal-reset-desk-btn").click();
    await expect(page.getByTestId("news-trade-bridge-chart")).toHaveCount(0);
    await expect(page.getByTestId("news-terminal-grid")).toBeVisible();

    // 2. Verify Live Polymarket Predictions inside Command Terminal (Kalshi retired cleanly).
    const predList = page.getByTestId("intel-predictions-list");
    await expect(predList).toContainText("Will Fed cut interest rates");
    await expect(predList).toContainText("YES 62¢");
    await expect(predList).not.toContainText("Kalshi");
    await expect(page.getByTestId("wl-venue-scope-select")).toBeVisible();
  }

  // 2b. Switch to News Wire tab (#news/wire) and verify 3-pane filter rail (Category, Regions, Sort).
  await page.getByTestId("news-tab-wire").click();
  const catGroup = page.getByRole("group", { name: "Category", exact: true });
  await expect(catGroup).not.toContainText("Sidecar");
  await expect(catGroup).toContainText("Policy");
  await expect(catGroup).toContainText("Conflict");

  const regionGroup = page.getByRole("group", { name: "Regions", exact: true });
  await expect(regionGroup).toContainText("Global");
  await regionGroup.getByRole("button", { name: /^MENA/ }).click();
  await page
    .getByTestId("intel-events-list")
    .getByRole("button", { name: /Hormuz/ })
    .first()
    .click();
  await expect(page.getByTestId("intel-inspector")).toContainText("Hormuz");

  // Toggle Window (24h/72h) & Sort (Priority/Latest).
  const sortGroup = page.getByRole("group", {
    name: "Sort order",
    exact: true,
  });
  await sortGroup
    .getByRole("button", { name: "Priority", exact: true })
    .click();
  await sortGroup.getByRole("button", { name: "Latest", exact: true }).click();
  await regionGroup.getByRole("button", { name: /^All/ }).click();

  // 3. Streamlined 4-tab #news bar (Terminal | Wire | Calendar | Predictions): verify Macro preset, Calendar Grid default + List toggle + FRED Macro strip, Predictions, and Data & APIs.
  await expect(page.locator(".nws-subbar [role='tab']")).toHaveCount(4);
  await page.getByTestId("news-preset-macro").click();
  await expect(page.getByTestId("intel-events-list")).toContainText(
    "Federal Reserve",
  );
  await page.getByTestId("news-preset-all").click();

  await page.getByTestId("news-tab-calendar").click();
  const fullCal = page.getByTestId("news-calendar-full");
  await expect(fullCal).toBeVisible();
  await expect(fullCal.getByTestId("cal-grid-view")).toBeVisible();
  await expect(fullCal.getByTestId("cal-fred-strip")).toBeVisible();
  await fullCal.getByTestId("cal-view-list").click();
  await expect(fullCal.getByTestId("cal-list-view")).toBeVisible();
  await fullCal.getByTestId("cal-view-grid").click();
  await expect(fullCal.getByTestId("cal-grid-view")).toBeVisible();

  await page.getByTestId("news-tab-predictions").click();
  await expect(page.getByTestId("news-predictions-full")).toBeVisible();

  await page.getByTestId("news-tab-wire").click();
  await expect(page.getByTestId("intel-events-list")).toBeVisible();
  await expect(page.getByTestId("news-lang-toggle")).toBeVisible();
  await page.getByTestId("news-lang-toggle").click();
  await expect(page.getByTestId("news-lang-menu")).toBeVisible();
  await page.getByTestId("news-lang-all").click();
  await page.getByTestId("news-lang-toggle").click();
  await page.getByTestId("news-lang-en").click();
  await page.getByTestId("news-analyze-story-btn").click();
  await expect(page.getByTestId("intel-story-analysis")).toBeVisible();

  await page.getByTestId("news-lang-toggle").click();
  await page.getByRole("button", { name: "Manage feeds & languages" }).click();
  await expect(page).toHaveURL(/#data\/macro$/);
  const dataHub = page.getByTestId("data-apis-hub");
  await expect(dataHub).toBeVisible();
  await expect(dataHub.getByTestId("data-hub-tab-macro")).toHaveAttribute(
    "aria-selected",
    "true",
  );
  // Clean 4-subtab #data/macro hub: Active & Packs | Directory | AI & APIs | Health & Scorecard.
  await expect(dataHub.getByTestId("macro-hub-tabs")).toBeVisible();
  await expect(dataHub.getByTestId("news-source-packs")).toBeVisible();
  await expect(dataHub.getByTestId("news-active-feeds-list")).toBeVisible();
  await dataHub.getByTestId("pack-toggle-core-macro").click();

  await dataHub.getByTestId("macro-subtab-directory").click();
  await expect(dataHub.getByTestId("news-feed-catalog")).toBeVisible();
  await expect(dataHub.getByTestId("dir-filter-lang")).toBeVisible();
  await expect(dataHub.getByTestId("dir-filter-tier")).toBeVisible();
  await dataHub.getByTestId("dir-filter-tier").selectOption("1");
  await expect(dataHub.getByTestId("dir-results-list")).toContainText("T1");

  await dataHub.getByTestId("macro-subtab-ai").click();
  await expect(dataHub.getByTestId("news-stage2-triage-form")).toBeVisible();
  await expect(dataHub.getByTestId("news-ai-provider-select")).toBeVisible();
  await expect(dataHub.getByTestId("manage-ai-providers-link")).toBeVisible();
  await expect(dataHub.getByTestId("news-auto-translate-toggle")).toBeVisible();
  await dataHub.getByTestId("news-translate-lang-select").selectOption("ru");
  await dataHub
    .getByTestId("news-stage2-triage-form")
    .getByRole("button", { name: "Save", exact: true })
    .click();
  await expect(dataHub.getByTestId("news-xlist-form")).toHaveCount(0);
  await expect(dataHub.getByTestId("news-api-row-marketaux")).toBeVisible();
  await expect(dataHub.getByTestId("news-api-row-fmp")).toBeVisible();
  await expect(dataHub.getByTestId("news-api-row-twelvedata")).toBeVisible();
  await expect(dataHub.getByTestId("news-api-row-massive")).toBeVisible();

  await dataHub.getByTestId("macro-subtab-health").click();
  await expect(dataHub.getByTestId("news-health-summary")).toBeVisible();
  await expect(dataHub.getByTestId("news-source-scorecard")).toBeVisible();

  await page.goto(`${url}/#news`);
  await expect(page.getByTestId("news-command-terminal")).toBeVisible();

  // 3a. Verify 1-click Translate + Original/Translated toggle on the active headline.
  await page
    .getByTestId("intel-inspector")
    .getByTestId("news-translate-btn")
    .click();
  await expect(
    page.getByTestId("intel-inspector").getByTestId("news-translation-bar"),
  ).toBeVisible();
  await expect(page.getByTestId("intel-inspector")).toContainText("[RU]");
  await page
    .getByTestId("intel-inspector")
    .getByTestId("news-translation-toggle")
    .click();
  await expect(
    page.getByTestId("intel-inspector").getByTestId("news-translation-bar"),
  ).toContainText("Original");
  await page
    .getByTestId("intel-inspector")
    .getByTestId("news-translation-toggle")
    .click();

  // 3b. Verify Theme-Aware Live Market Tape + Audio Squawk toggle (muted by default), no background iframes, and Story Impact Graph toggle.
  await expect(page.getByTestId("news-market-tape")).toBeVisible();
  const squawkBtn = page.getByTestId("news-squawk-toggle");
  await expect(squawkBtn).toHaveAttribute("aria-pressed", "false");
  await squawkBtn.click();
  await expect(squawkBtn).toHaveAttribute("aria-pressed", "true");
  await squawkBtn.click();
  await expect(squawkBtn).toHaveAttribute("aria-pressed", "false");

  await expect(page.getByTestId("terminal-ai-brief-btn")).toHaveCount(0);
  expect(external).toEqual([]);
  await expect(page.getByTestId("livetv-channels-btn")).toHaveCount(0);
  await expect(page.locator("iframe")).toHaveCount(0);

  await page.getByTestId("reader-view-graph").click();
  await expect(page.getByTestId("story-impact-graph")).toBeVisible();
  await page.getByTestId("reader-view-summary").click();
  await expect(page.getByTestId("story-impact-graph")).toHaveCount(0);

  // 4. Verify live "Task" handoff from News reader into #tasks Universal Task composer with pre-wired visual DAG.
  await page
    .getByTestId("intel-inspector")
    .getByTestId("story-create-task-btn")
    .click();
  const taskDlg = page.getByRole("dialog", {
    name: "New Task",
    exact: true,
  });
  await expect(taskDlg).toBeVisible();
  await expect(taskDlg.getByTestId("composer-attached-dag")).toContainText(
    "6 nodes",
  );
  await expect(
    taskDlg.getByLabel("Task name", { exact: true }),
  ).not.toHaveValue("");
  await page.keyboard.press("Escape");
  await expect(taskDlg).toHaveCount(0);

  // 5. Verify Chart Event Pins in #trade, clickable Catalyst Popover, Open in News deep-link, and Events toggle inside Chart Layers.
  await page.goto(`${url}/#trade`);
  const layersBtn = page.getByTestId("chart-layers-btn-tile-1");
  await layersBtn.click();
  const eventsBtn = page.getByTestId("chart-layers-events-tile-1");
  await expect(eventsBtn).toHaveAttribute("aria-pressed", "true");
  await layersBtn.click();
  await expect(page.getByTestId("chart-pins-tile-1")).toContainText("pins");
  await page.getByTestId("chart-pins-tile-1").click();
  const catalystPop = page.getByTestId("chart-catalyst-popover-tile-1");
  await expect(catalystPop).toBeVisible();
  await catalystPop.getByRole("button", { name: "Open in News" }).click();
  await expect(page).toHaveURL(/#news\?event=/);
  await expect(page.getByTestId("intel-inspector")).toBeVisible();
  await page.goto(`${url}/#trade`);
  await expect(page.getByTestId("chart-pins-tile-1")).toContainText("pins");
  await layersBtn.click();
  await eventsBtn.click();
  await expect(page.getByTestId("chart-pins-tile-1")).toHaveCount(0);
  await eventsBtn.click();
  await layersBtn.click();
  await expect(page.getByTestId("chart-pins-tile-1")).toContainText("pins");

  // 6. Verify live News & Arbitrage highlights directly on #overview.
  await page.goto(`${url}/#overview`);
  const newsCard = page.locator('[data-section="news"]');
  await expect(newsCard).toContainText("Federal Reserve");
  await expect(newsCard).not.toContainText("Kalshi");

  // 7. Dark & Light WCAG AA contrast + zero overflow across #news and #overview.
  for (const theme of ["dark", "light"] as const) {
    await page.evaluate((chosenTheme) => {
      localStorage.setItem(
        "fased.ui-preferences.v1",
        JSON.stringify({ theme: chosenTheme, language: "en", rail: true }),
      );
    }, theme);
    await page.reload();
    for (const hash of [
      "#news",
      "#news/wire",
      "#news/map",
      "#news/pulse",
      "#overview",
    ]) {
      await page.goto(`${url}/${hash}`);
      await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
      const report = await auditPageAccessibility(page, {
        checkContrast: true,
      });
      expect(
        report.violations,
        `[${theme}] ${hash} a11y violations:\n${JSON.stringify(report.violations, null, 2)}`,
      ).toEqual([]);
      const overflow = await page.evaluate(
        () =>
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
      );
      expect(
        overflow,
        `[${theme}] ${hash} horizontal overflow on mobile=${isMobile}`,
      ).toBeLessThanOrEqual(0);
      if (hash === "#news" || hash === "#news/wire") {
        await expect(page.locator(".nws-card-title").first()).toBeVisible();
        const wrapCheck = await page.evaluate(() => {
          const list =
            document.querySelector(".nws-wire-scroll") ||
            document.querySelector(".nws-cmd-wire-list");
          const titles = Array.from(
            document.querySelectorAll(".nws-card-title"),
          ).map((el) => ({
            text: (el.textContent || "").slice(0, 60),
            whiteSpace: getComputedStyle(el).whiteSpace,
            scrollWidth: el.scrollWidth,
            clientWidth: el.clientWidth,
          }));
          return {
            listOverflow: list ? list.scrollWidth - list.clientWidth : 0,
            titles,
          };
        });
        expect(wrapCheck.listOverflow).toBeLessThanOrEqual(1);
        for (const t of wrapCheck.titles) {
          expect(t.whiteSpace, `title wrap failed: ${t.text}`).toBe("normal");
          expect(
            t.scrollWidth,
            `title overflow (${t.text}): ${t.scrollWidth} > ${t.clientWidth}`,
          ).toBeLessThanOrEqual(t.clientWidth + 1);
        }
      }
    }
  }

  expect(external).toEqual([]);
  expect(errors).toEqual([]);
});

test("News desk adopts clean edits, protects pending edits and suspends hidden market reads", async ({
  page,
  context,
}) => {
  test.setTimeout(60000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  const key = "fased.news.terminal.grid.v5";
  const other = await context.newPage();
  await other.goto(url + "/#news");
  await page.goto(url + "/#news");
  const choose = async (topic: string) => {
    await page.getByTestId("terminal-topic-btn").click();
    await page.getByTestId("terminal-lens-" + topic).click();
  };
  const button = other.getByTestId("terminal-topic-btn");
  await expect(button).toBeVisible();
  await choose("macro");
  await expect(button).toContainText("Macro");
  await page.evaluate(
    (k) =>
      new Promise<void>((ready) => {
        void navigator.locks.request(
          k,
          () =>
            new Promise<void>((release) => {
              window.addEventListener("unlock-news", () => release(), {
                once: true,
              });
              ready();
            }),
        );
      }),
    key,
  );
  await choose("crypto");
  await expect
    .poll(() =>
      page.evaluate(
        async (k) =>
          (await navigator.locks.query()).pending?.some(
            (item) => item.name === k,
          ),
        key,
      ),
    )
    .toBe(true);
  const saved = await other.evaluate((k) => {
    const store = JSON.parse(localStorage.getItem(k)!);
    store.desks[store.activeDeskId].topic = "geo";
    const raw = JSON.stringify(store);
    localStorage.setItem(k, raw);
    return raw;
  }, key);
  await page.evaluate(() => window.dispatchEvent(new Event("unlock-news")));
  await expect(
    page.getByRole("status").filter({ hasText: "Local edits are unsaved" }),
  ).toBeVisible();
  await expect(page.getByTestId("terminal-topic-btn")).toContainText("Crypto");
  expect(await page.evaluate((k) => localStorage.getItem(k), key)).toBe(saved);
  await other.close();
  const visibility = async (hidden: boolean) =>
    page.evaluate((h) => {
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        value: h ? "hidden" : "visible",
      });
      document.dispatchEvent(new Event("visibilitychange"));
    }, hidden);
  await visibility(true);
  let reads = 0;
  page.on("request", (req) => {
    if (new URL(req.url()).pathname.endsWith("/market/watchlists")) reads++;
  });
  await page.evaluate(async () => {
    window.dispatchEvent(new Event("fased:watchlists-updated"));
    await new Promise<void>((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
    );
  });
  expect(reads).toBe(0);
  await visibility(false);
  await expect.poll(() => reads).toBe(1);
});

test("News quick trade opens only the newly saved task suggestion", async ({
  page,
  isMobile,
}) => {
  test.skip(
    isMobile,
    "The watchlist quick trade button belongs to the desktop grid",
  );
  await start(true, "127.0.0.1:0", "local", false);
  await page.goto(url + "/#news");
  const create = async () => {
    await page.getByTestId("wl-quick-trade-BTC").click();
    await page
      .getByTestId("news-quick-trade-drawer")
      .getByRole("button", { name: "Create Task", exact: true })
      .click();
  };
  const key = "fased.task.draft.v1";
  await page.evaluate((k) => {
    sessionStorage.setItem(k, JSON.stringify({ name: "Previous suggestion" }));
    const save = Storage.prototype.setItem;
    Storage.prototype.setItem = function (name, value) {
      if (this === sessionStorage && name === k) {
        Storage.prototype.setItem = save;
        throw new DOMException("Storage full", "QuotaExceededError");
      }
      save.call(this, name, value);
    };
  }, key);
  await create();
  await expect(page.getByTestId("news-quick-trade-drawer")).toHaveCount(0);
  await expect(page).toHaveURL(/#news$/);
  expect(await page.evaluate((k) => sessionStorage.getItem(k), key)).toContain(
    "Previous suggestion",
  );
  await create();
  const dlg = page.getByRole("dialog", { name: "New Task", exact: true });
  await expect(dlg.getByLabel("Task name", { exact: true })).toHaveValue(
    /BTC.*News Catalyst/,
  );
  await expect(dlg.getByTestId("composer-attached-dag")).toHaveCount(0);
  expect(await page.evaluate((k) => sessionStorage.getItem(k), key)).toBeNull();
});

test("Polymarket Paper rejects invalid inputs and stale quotes after a failed refresh", async ({
  page,
}) => {
  await start(true, "127.0.0.1:0", "local", false);
  const market = {
    id: "123",
    slug: "quote-check",
    question: "Quote check?",
    yesProb: 0.5,
    noProb: 0.5,
    volumeUsd: 100,
    liquidityUsd: 100,
  };
  await page.route("**/predictions/polymarket/search?*", (route) =>
    route.fulfill({ json: { markets: [market], count: 1 } }),
  );
  let failed = false;
  await page.route("**/predictions/polymarket/book?*", (route) =>
    failed
      ? route.fulfill({ status: 502, json: { error: "Book unavailable" } })
      : route.fulfill({
          json: {
            book: {
              marketId: market.id,
              version: "v2",
              yesBestBid: 0.49,
              yesBestAsk: 0.5,
              spreadPct: 2,
              fees: { r: 0.01, e: 1, to: true },
              tickSize: 0.01,
              minOrderSize: 5,
              acceptingOrders: true,
              yesTokenId: "111",
            },
            builder: { enabled: false },
            ruleAudit: { passed: true },
          },
        }),
  );
  await page.goto(url + "/#news");
  await page.getByTestId("news-tab-predictions").click();
  await page.getByPlaceholder("Search Polymarket…").fill("quote");
  await page.getByRole("button", { name: "Search", exact: true }).click();
  const open = page
    .getByTestId("polymarket-search-results")
    .getByRole("button", { name: "Trade" });
  await open.click();
  const submit = page.getByRole("button", { name: "Buy YES (Paper)" });
  const amount = page.getByLabel("Notional USD");
  const fee = page.getByText(/Fee.*0\.25.*pUSD/);
  await expect(fee).toBeVisible();
  await expect(submit).toBeEnabled();
  await amount.fill("50.0000001");
  await expect(fee).toHaveCount(0);
  await expect.soft(submit).toBeDisabled({ timeout: 1000 });
  await amount.fill("50.123456");
  await expect(submit).toBeEnabled();
  await page.getByLabel("Limit Price").fill("0.501");
  await expect.soft(submit).toBeDisabled({ timeout: 1000 });
  await page.getByLabel("Limit Price").fill("0.50");
  await expect(submit).toBeEnabled();
  await page
    .locator(".nws-poly-head")
    .getByRole("button", { name: "Close" })
    .click();
  failed = true;
  await open.click();
  await expect(page.locator(".nws-poly-error")).toBeVisible();
  await expect(page.locator(".nws-poly-modal")).not.toContainText("pUSD");
  await expect(submit).toBeDisabled();
});
