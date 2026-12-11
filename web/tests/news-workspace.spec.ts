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

  // 1. Navigate to #intel legacy alias and verify unified News Command Terminal renders by default.
  await page.goto(`${url}/#intel`);
  await expect(
    page.getByRole("heading", { name: "News", exact: true, level: 1 }),
  ).toBeVisible();
  await expect(page.getByTestId("news-command-terminal")).toBeVisible();
  await expect(page.getByTestId("terminal-panel-heatmap")).toBeVisible();
  await expect(page.getByTestId("news-situation-map")).toHaveCount(0);
  await expect(page.getByTestId("terminal-panel-matrix")).toBeVisible();
  await expect(page.getByTestId("terminal-panel-scatter")).toBeVisible();
  await expect(page.getByTestId("news-regime-gauge")).toBeVisible();
  await expect(page.getByTestId("terminal-wire-list")).toBeVisible();
  await expect(page.getByTestId("news-sentiment-pulse")).toBeVisible();
  await expect(page.getByTestId("terminal-panel-watchlist")).toBeVisible();
  await expect(page.getByTestId("terminal-panel-predictions")).toBeVisible();
  const liveTvPanel = page.getByTestId("terminal-panel-livetv");
  await expect(liveTvPanel).toBeVisible();
  await expect(liveTvPanel.locator("iframe")).toHaveCount(0);
  await expect(page.getByTestId("terminal-panel-calendar")).toBeVisible();
  await expect(page.getByTestId("terminal-panel-screener")).toBeVisible();
  await expect(page.getByTestId("terminal-panel-workflows")).toBeVisible();

  // Auto-selected inline Story Trade Card is populated immediately without requiring a click.
  await expect(page.getByTestId("intel-inspector")).not.toContainText(
    "Select a headline to inspect details.",
  );

  // Toggle Heatmap Price 24h <-> Sentiment mode.
  await page.getByTestId("heatmap-mode-sentiment").click();
  await expect(page.getByTestId("heatmap-mode-sentiment")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await page.getByTestId("heatmap-mode-price").click();

  // Desk Lens switching: Geo lens swaps hero to Global Situation Map; All returns to Heatmap.
  await page.getByTestId("terminal-lens-geo").click();
  await expect(page.getByTestId("news-situation-map")).toBeVisible();
  await page.getByTestId("terminal-lens-macro").click();
  await expect(page.getByTestId("terminal-lens-macro")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(page.getByTestId("terminal-panel-heatmap")).toBeVisible();
  await page.getByTestId("terminal-lens-all").click();

  // 1a. PR 6F.2: Switchable Desk Templates, + Add Pane multi-instance, Per-Card Pin Filter & Resize persistence.
  await expect(page.getByTestId("news-bento-grid")).toBeVisible();
  await page.getByTestId("terminal-templates-btn").click();
  await expect(page.getByTestId("terminal-templates-modal")).toBeVisible();
  await page.getByTestId("template-card-geo-war-room").click();
  await expect(page.getByTestId("news-situation-map")).toBeVisible();
  await page.getByTestId("terminal-templates-btn").click();
  await page.getByTestId("template-card-markets-command").click();
  await expect(page.getByTestId("terminal-panel-heatmap")).toBeVisible();

  // Add a second News Wire pane and pin its scope to Crypto.
  const initialCardCount = await page.locator(".nws-bento-card").count();
  await page.getByTestId("terminal-add-pane-btn").click();
  await expect(page.getByTestId("terminal-add-pane-drawer")).toBeVisible();
  await page.getByTestId("add-pane-kind-wire").click();
  await expect(page.locator(".nws-bento-card")).toHaveCount(
    initialCardCount + 1,
  );
  const addedCard = page.locator(".nws-bento-card").last();
  const addedId = ((await addedCard.getAttribute("data-testid")) || "").replace(
    "bento-card-",
    "",
  );
  await page.getByTestId(`bento-settings-btn-${addedId}`).click();
  await expect(page.getByTestId(`bento-settings-pop-${addedId}`)).toBeVisible();
  await page.getByTestId("bento-scope-pinned").click();
  await page.getByTestId("bento-pin-topic-crypto").click();
  await page.getByTestId("bento-width-8").click();
  await expect(addedCard).toHaveAttribute("data-col-span", "8");
  await expect(page.getByTestId(`bento-scope-chip-${addedId}`)).toContainText(
    "Crypto",
  );
  await page.keyboard.press("Escape");
  await page.getByTestId(`bento-remove-${addedId}`).click();
  await expect(page.locator(".nws-bento-card")).toHaveCount(initialCardCount);

  // 1b. PR 6E.3: Inline Quick-Trade Slide-Over Drawer (real Paper order execution inside #news) + Opt-In Dockview Freeform Layout.
  await page.getByTestId("wl-quick-trade-BTC").click();
  const qtDrawer = page.getByTestId("news-quick-trade-drawer");
  await expect(qtDrawer).toBeVisible();
  await qtDrawer.getByTestId("quick-trade-submit-btn").click();
  await expect(qtDrawer.getByTestId("quick-trade-success")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(qtDrawer).toHaveCount(0);

  await page.getByTestId("terminal-layout-freeform").click();
  await expect(page.getByTestId("news-freeform-dock")).toBeVisible();
  await expect(page.getByTestId("terminal-freeform-reset-btn")).toBeVisible();
  await page.getByTestId("terminal-layout-command").click();
  await expect(page.getByTestId("news-freeform-dock")).toHaveCount(0);

  // 2. Verify Live Predictions spread & venue filter inside Command Terminal.
  const predList = page.getByTestId("intel-predictions-list");
  await expect(predList).toContainText("Polymarket 62%");
  await expect(predList).toContainText("Kalshi 48%");
  const venueGroup = page.getByRole("group", {
    name: "Prediction venue",
    exact: true,
  });
  await venueGroup
    .getByRole("button", { name: "Polymarket", exact: true })
    .click();
  await venueGroup.getByRole("button", { name: "All", exact: true }).click();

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

  // 3. Switch News Wire -> Pulse (4D Sentiment + 5 Visual Boards) -> Macro & Filings -> Full-screen Market Intel (#news/intel) -> Predictions -> Data & APIs.
  await page.getByTestId("news-tab-pulse").click();
  await expect(page.getByTestId("news-pulse-board")).toBeVisible();
  await expect(page.getByTestId("news-4d-alignment")).toBeVisible();
  await expect(page.getByTestId("pulse-market-tape")).toBeVisible();
  await expect(page.getByTestId("pulse-catalyst-heatmap")).toBeVisible();
  await expect(page.getByTestId("pulse-velocity-matrix")).toBeVisible();
  await expect(page.getByTestId("pulse-prediction-deltas")).toBeVisible();
  await expect(page.getByTestId("pulse-narrative-breadth")).toBeVisible();

  await page.getByRole("tab", { name: /Macro & Filings/ }).click();
  await page.getByTestId("news-tab-intel").click();
  const fullIntel = page.getByTestId("news-intel-full");
  await expect(fullIntel).toBeVisible();
  await expect(fullIntel.getByTestId("intel-view-perps")).toBeVisible();
  await fullIntel.getByTestId("intel-subtab-calendar").click();
  await expect(fullIntel.getByTestId("intel-view-calendar")).toBeVisible();
  await fullIntel.getByTestId("intel-subtab-screener").click();
  await expect(fullIntel.getByTestId("intel-view-screener")).toBeVisible();
  await fullIntel.getByTestId("intel-subtab-seasonality").click();
  await expect(fullIntel.getByTestId("intel-view-seasonality")).toBeVisible();
  await fullIntel.getByTestId("intel-subtab-defi").click();
  await expect(fullIntel.getByTestId("intel-view-defi")).toBeVisible();
  await fullIntel.getByTestId("intel-subtab-hl").click();
  await expect(fullIntel.getByTestId("intel-view-hl")).toBeVisible();
  await fullIntel.getByTestId("intel-subtab-macro").click();
  await expect(fullIntel).toContainText("CPIAUCSL");

  await page.getByTestId("news-tab-predictions").click();
  await expect(page.getByTestId("news-predictions-full")).toBeVisible();

  await page.getByRole("tab", { name: /News Wire/ }).click();
  await expect(page.getByTestId("intel-events-list")).toBeVisible();
  await page.getByTestId("news-analyze-story-btn").click();
  await expect(page.getByTestId("intel-story-analysis")).toBeVisible();

  await page.getByTestId("news-data-apis-btn").click();
  await expect(page).toHaveURL(/#data\/macro$/);
  const dataHub = page.getByTestId("data-apis-hub");
  await expect(dataHub).toBeVisible();
  await expect(dataHub.getByTestId("data-hub-tab-macro")).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(dataHub.getByTestId("news-source-packs")).toBeVisible();
  await expect(dataHub.getByTestId("news-stage2-triage-form")).toBeVisible();
  await expect(dataHub.getByTestId("news-xlist-form")).toBeVisible();
  await expect(dataHub.getByTestId("news-source-scorecard")).toBeVisible();
  await expect(dataHub.getByTestId("news-feed-catalog")).toBeVisible();
  await expect(dataHub.getByTestId("dir-filter-lang")).toBeVisible();
  await dataHub.getByTestId("pack-toggle-core-macro").click();
  await page.goto(`${url}/#news`);
  await expect(page.getByTestId("news-command-terminal")).toBeVisible();

  // 3b. Verify Breaking Flash Ribbon + Audio Squawk toggle (muted by default), opt-in Live Streams modal (zero background iframes), and Story Impact Graph toggle.
  await expect(page.getByTestId("news-breaking-ribbon")).toBeVisible();
  const squawkBtn = page.getByTestId("news-squawk-toggle");
  await expect(squawkBtn).toHaveAttribute("aria-pressed", "false");
  await squawkBtn.click();
  await expect(squawkBtn).toHaveAttribute("aria-pressed", "true");
  await squawkBtn.click();
  await expect(squawkBtn).toHaveAttribute("aria-pressed", "false");

  await page.getByTestId("news-live-streams-btn").click();
  const streamsModal = page.getByTestId("news-live-streams-modal");
  await expect(streamsModal).toBeVisible();
  await expect(streamsModal.locator("iframe")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(streamsModal).toHaveCount(0);

  await page.getByTestId("reader-view-graph").click();
  await expect(page.getByTestId("story-impact-graph")).toBeVisible();
  await page.getByTestId("reader-view-summary").click();
  await expect(page.getByTestId("story-impact-graph")).toHaveCount(0);

  // 4. Verify live "Create Task" handoff from News reader into #tasks Universal Task composer with pre-wired visual DAG.
  await page
    .getByTestId("intel-inspector")
    .getByRole("button", { name: "Create Task", exact: true })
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
  await expect(newsCard).toContainText("Arbitrage:");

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
