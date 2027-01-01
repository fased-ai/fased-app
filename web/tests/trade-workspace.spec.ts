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

test("Trade workspace renders 1x1..2x2 Lightweight Charts, DOM & Tape dock, Unified Ticket, persistent Watchlist, Dark/Light AA contrast, and zero external calls", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(180000);
  page.setDefaultTimeout(12000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const external: string[] = [];
  const backfillCandles: string[] = [];
  page.on("request", (r) => {
    const parsed = new URL(r.url());
    if (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      !ownedFixtureOrigins.has(parsed.origin)
    ) {
      external.push(r.url());
    }
    if (
      parsed.pathname === "/api/v1/market/candles" &&
      parsed.searchParams.has("to")
    ) {
      backfillCandles.push(r.url());
    }
  });
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });

  await page.goto(`${url}/#trade`);

  await expect(
    page.getByRole("heading", { name: "Trade", exact: true, level: 1 }),
  ).toBeVisible();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await expect(page.getByText("Paper", { exact: true }).first()).toBeVisible();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }

  const grid = page.getByTestId("trade-chart-grid");
  await expect(grid.locator("article.trade-tile")).toHaveCount(1);
  await expect(page.getByTestId("trade-market-strip")).toBeVisible();
  await expect(page.locator("aside.trd-rail")).toHaveCount(0);
  await expect(page.getByTestId("trade-feeds-toggle-btn")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(page.getByTestId("trade-feeds-toggle-btn")).toHaveAttribute(
    "aria-label",
    "Pause quotes",
  );

  // Verify Lightweight Charts v5 canvas mounted inside tile-1.
  const tile1 = page.getByTestId("chart-tile-tile-1");
  await expect(tile1.locator("canvas").first()).toBeVisible();
  await expect(
    tile1.locator('a[href^="https://www.tradingview.com/"]').first(),
  ).toBeVisible();
  await expect(tile1.locator("button.trade-symbol-pill")).toHaveCount(0);

  // Multi-workspace bar toggle: toggle workspace bar from top bar, duplicate right on the bar, hide/show cleanly, switch symbol independently, switch back.
  await page.getByTestId("trade-ws-bar-toggle").click();
  await expect(page.getByTestId("trade-ws-compact-bar")).toBeVisible();
  await page.getByTestId("trade-ws-duplicate").click();
  await expect(page.getByTestId("trade-ws-trigger")).toHaveAttribute(
    "data-workspace-name",
    "Workspace 1 (Copy)",
  );
  await page.getByTestId("trade-ws-hide-bar").click();
  await expect(page.getByTestId("trade-ws-compact-bar")).toHaveCount(0);
  await page.getByTestId("trade-ws-bar-toggle").click();
  await expect(page.getByTestId("trade-ws-compact-bar")).toBeVisible();
  if (!isMobile) {
    await expect(page.getByTestId("trade-live-clock")).toBeVisible();
    await expect(page.getByTestId("trade-reset-layout-btn")).toHaveCount(0);
  }
  await expect(page.getByTestId("chart-overlay-toggle-tile-1")).toBeVisible();
  await page.getByTestId("trade-market-picker-btn").click();
  await page
    .getByTestId("market-picker-popover")
    .locator('[data-symbol="ETH"]')
    .click();
  await expect(page.getByTestId("trade-market-picker-btn")).toHaveAttribute(
    "data-symbol",
    "ETH",
  );
  await page.getByTestId("trade-ws-tab-ws-1").getByRole("tab").click();
  await expect(page.getByTestId("trade-ws-trigger")).toHaveAttribute(
    "data-workspace-name",
    "Workspace 1",
  );
  await expect(page.getByTestId("trade-market-picker-btn")).toHaveAttribute(
    "data-symbol",
    "BTC",
  );

  // Clean Terminal Settings dropdown: Grid, Sync, Link & Backup (no workspace list or News markers clutter).
  await page.getByTestId("trade-ws-trigger").click();
  const wsPopover = page.getByTestId("trade-ws-popover");
  await expect(wsPopover).toBeVisible();
  await expect(wsPopover.getByTestId("trade-ws-list")).toHaveCount(0);
  await expect(
    wsPopover.getByTestId("trade-settings-news-markers"),
  ).toHaveCount(0);
  await page.getByTestId("trade-link-group-blue").click();
  await expect(page.getByTestId("trade-ws-trigger")).toHaveAttribute(
    "data-link-group",
    "blue",
  );
  await page.getByTestId("trade-link-group-none").click();
  await wsPopover.getByRole("button", { name: "1×2", exact: true }).click();
  await expect(grid.locator("article.trade-tile")).toHaveCount(2);
  await expect(tile1.locator("button.trade-symbol-pill")).toBeVisible();
  await wsPopover.getByRole("button", { name: "2×1", exact: true }).click();
  await expect(grid).toHaveClass(/layout-2x1/);
  await expect(grid.locator("article.trade-tile")).toHaveCount(2);
  await wsPopover.getByRole("button", { name: "2×2", exact: true }).click();
  await expect(grid.locator("article.trade-tile")).toHaveCount(4);
  await wsPopover.getByRole("button", { name: "3×3", exact: true }).click();
  await expect(grid.locator("article.trade-tile")).toHaveCount(9);
  await wsPopover.getByRole("button", { name: "4×4", exact: true }).click();
  await expect(grid.locator("article.trade-tile")).toHaveCount(16);
  await page.keyboard.press("Escape");
  await tile1.getByTestId("chart-expand-btn-tile-1").click();
  await expect(grid).toHaveClass(/is-solo/);
  await expect(page.getByTestId("chart-tile-tile-2")).toBeHidden();
  await expect(page.getByTestId("trade-bottom-dock")).toBeHidden();
  await tile1.getByTestId("chart-expand-btn-tile-1").click();
  if (!isMobile) {
    await expect(page.getByTestId("trade-bottom-dock")).toBeVisible();
  }
  await page.getByTestId("trade-ws-trigger").click();
  await wsPopover.getByRole("button", { name: "1×1", exact: true }).click();
  await expect(grid.locator("article.trade-tile")).toHaveCount(1);
  await page.keyboard.press("Escape");

  // PR 5E.4: Clean market pill (no green dot / exchange clutter) + Watchlist star toggle + Technicals view.
  const pickerBtn = page.getByTestId("trade-market-picker-btn");
  await expect(pickerBtn.locator(".wt-dot-ok, .wt-dot-muted")).toHaveCount(0);
  await expect(pickerBtn).not.toContainText("Hyperliquid");
  const starBtn = page.getByTestId("trade-watchlist-star-btn");
  await expect(starBtn).toBeVisible();
  const wasStarred = (await starBtn.getAttribute("aria-pressed")) === "true";
  await starBtn.click();
  await expect(starBtn).toHaveAttribute(
    "aria-pressed",
    wasStarred ? "false" : "true",
  );
  await starBtn.click();
  await expect(starBtn).toHaveAttribute(
    "aria-pressed",
    wasStarred ? "true" : "false",
  );

  // Switch chart style to Technicals then Renko on tile-1 via Style popover (never shows raw "fixture" badge).
  await tile1.getByRole("button", { name: "Style", exact: true }).click();
  await tile1.getByTestId("chart-series-style-technicals-tile-1").click();
  await expect(tile1.getByTestId("chart-technicals-tile-1")).toBeVisible();
  await tile1.getByRole("button", { name: "Style", exact: true }).click();
  await tile1.getByRole("button", { name: "Renko", exact: true }).click();
  await expect(tile1.locator(".trade-ohlc-strip")).not.toContainText("fixture");
  await expect(tile1.locator(".trade-ohlc-strip")).not.toContainText(
    "Hyperliquid",
  );

  // Renko bricks are irregular. Restore time bars for the replay checks below.
  await tile1.getByRole("button", { name: "Style", exact: true }).click();
  await tile1.getByRole("button", { name: "Standard", exact: true }).click();

  // Searchable Hyperliquid catalog picker: verify BTC-USDC, HIP-3 XYZ100-USDC, tabs, Strict toggle, Spot HYPE/USDC & kPEPE exact case.
  await page.getByTestId("trade-market-picker-btn").click();
  const marketPicker = page.getByTestId("market-picker-popover");
  await expect(marketPicker).toBeVisible();
  await expect(marketPicker).toContainText("BTC-USDC");
  await expect(marketPicker).toContainText("XYZ100-USDC");
  await expect(marketPicker).toContainText("xyz");
  await expect(marketPicker).toContainText("HYPE/USDC");
  await expect(marketPicker).toContainText("kPEPE");

  await marketPicker.getByTestId("hl-tab-spot").click();
  await expect(marketPicker).toContainText("HYPE/USDC");
  await marketPicker.getByTestId("hl-tab-hip3").click();
  await expect(marketPicker).toContainText("XYZ100-USDC");
  await marketPicker.getByTestId("hl-tab-indices").click();
  await expect(marketPicker).toContainText("XYZ100-USDC");
  await expect(marketPicker.getByTestId("hl-tab-stocks")).toBeVisible();
  await expect(marketPicker.getByTestId("hl-tab-forex")).toBeVisible();
  await expect(marketPicker.getByTestId("hl-tab-commodities")).toBeVisible();
  await expect(marketPicker.getByTestId("hl-tab-outcome")).toHaveCount(0);
  await expect(marketPicker.getByTestId("hl-tab-hip4")).toHaveCount(0);
  // PR 6C: Clean 5-venue Market Picker (Hyperliquid | Lighter | Solana | Binance | Custom) + Solana RWA/Stocks/ETFs/Commodities.
  await marketPicker.getByTestId("market-picker-venue-solana").click();
  await expect(marketPicker.getByTestId("sol-cat-all")).toBeVisible();
  await marketPicker.getByTestId("sol-cat-stocks").click();
  await expect(marketPicker).toContainText("NVDAx");
  await expect(marketPicker.getByTestId("sol-cat-etfs")).toBeVisible();
  await expect(marketPicker.getByTestId("sol-cat-commodities")).toBeVisible();
  await expect(marketPicker.getByTestId("sol-cat-rwa")).toBeVisible();
  await expect(marketPicker.getByTestId("sol-cat-memes")).toHaveCount(0);
  await marketPicker.getByTestId("sol-cat-bridged").click();
  await expect(marketPicker).toContainText("cbBTC");
  await marketPicker.getByTestId("market-picker-venue-lighter").click();
  await expect(marketPicker).toContainText("GBPUSD");
  await marketPicker.getByTestId("market-picker-venue-binance").click();
  await expect(marketPicker).toContainText("BTC");
  await marketPicker.getByTestId("market-picker-more-venues-btn").click();
  await marketPicker.getByTestId("market-picker-venue-yahoo").click();
  await expect(marketPicker).toContainText("DJI");
  await marketPicker.getByTestId("market-picker-venue-hyperliquid").click();
  await marketPicker.getByTestId("hl-strict-toggle").click();
  await marketPicker.getByTestId("hl-strict-toggle").click();
  await marketPicker.getByTestId("hl-tab-perp").click();
  await expect(marketPicker).toContainText("kPEPE");

  await marketPicker.locator('[data-symbol="kPEPE"]').click();
  await expect(page.getByTestId("trade-market-picker-btn")).toHaveAttribute(
    "data-symbol",
    "kPEPE",
  );
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  // PR 5E.3: Legacy Semi-Auto/Bot tabs retired; Perp ticket auto-senses Long/Short, dual Base+USDC inputs, Limits popover & Automate.
  await expect(
    page.getByRole("tab", { name: "Semi-Auto", exact: true }),
  ).toHaveCount(0);
  await expect(page.getByRole("tab", { name: "Bot", exact: true })).toHaveCount(
    0,
  );
  await expect(page.getByTestId("trade-market-kind-chip")).toHaveAttribute(
    "data-market-kind",
    "perp",
  );
  await expect(page.getByTestId("trade-side-toggle")).toHaveAttribute(
    "data-market-kind",
    "perp",
  );
  await expect(
    page
      .getByTestId("trade-side-toggle")
      .getByRole("button", { name: "Long", exact: true }),
  ).toBeVisible();
  await expect(
    page
      .getByTestId("trade-side-toggle")
      .getByRole("button", { name: "Short", exact: true }),
  ).toBeVisible();
  await expect(page.getByTestId("trade-qty-base-input")).toBeVisible();
  await expect(page.getByTestId("trade-qty-usdc-input")).toBeVisible();
  await page.getByTestId("trade-qty-usdc-input").fill("500");
  await expect(page.getByTestId("trade-qty-base-input")).not.toHaveValue("0");
  await expect(page.getByTestId("trade-leverage-slider")).toBeVisible();
  await expect(page.getByTestId("trade-opt-post")).toBeVisible();
  await expect(page.getByTestId("trade-opt-reduce")).toBeVisible();
  await expect(page.getByTestId("trade-opt-tpsl")).toBeVisible();
  await page.getByTestId("trade-limits-btn").click();
  await expect(page.getByTestId("trade-limits-popover")).toContainText(
    "Max order",
  );
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("trade-ticket-automate-btn")).toBeVisible();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }
  await tile1.getByTestId("chart-interval-btn-tile-1").click();
  await tile1
    .getByTestId("chart-intervals-menu-tile-1")
    .getByRole("menuitemradio", { name: "30m", exact: true })
    .click();
  await expect(tile1.getByTestId("chart-interval-btn-tile-1")).toContainText(
    "30m",
  );

  // Solana chart mode: switch to Solana via picker, toggle Price <-> MCap, verify pool picker lists Raydium/Orca.
  await page.getByTestId("trade-market-picker-btn").click();
  const solPicker = page.getByTestId("market-picker-popover");
  await solPicker.getByTestId("market-picker-venue-solana").click();
  await solPicker
    .locator('[data-symbol="So11111111111111111111111111111111111111112"]')
    .click();
  await expect(
    tile1.getByRole("button", { name: "MCap", exact: true }),
  ).toBeVisible();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  // PR 5E.3: Solana in Paper mode auto-senses Spot (Buy/Sell, zero Perp controls).
  await expect(page.getByTestId("trade-market-kind-chip")).toHaveAttribute(
    "data-market-kind",
    "spot",
  );
  await expect(
    page
      .getByTestId("trade-side-toggle")
      .getByRole("button", { name: "Buy", exact: true }),
  ).toBeVisible();
  await expect(
    page
      .getByTestId("trade-side-toggle")
      .getByRole("button", { name: "Sell", exact: true }),
  ).toBeVisible();
  await expect(page.getByTestId("trade-perp-controls")).toHaveCount(0);
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }
  await tile1.getByRole("button", { name: "MCap", exact: true }).click();
  await expect(
    tile1.getByRole("button", { name: "MCap", exact: true }),
  ).toHaveAttribute("aria-pressed", "true");
  const poolBtn = tile1.getByTestId("chart-pool-btn-tile-1");
  await expect(poolBtn).toBeVisible();
  await poolBtn.click();
  await expect(tile1.getByTestId("chart-pool-menu-tile-1")).toContainText(
    "raydium",
  );
  await expect(tile1.getByTestId("chart-pool-menu-tile-1")).toContainText(
    "orca",
  );
  await poolBtn.click();
  await tile1.getByRole("button", { name: "Price", exact: true }).click();
  await page.getByTestId("trade-market-picker-btn").click();
  const backHl = page.getByTestId("market-picker-popover");
  await backHl.getByTestId("market-picker-venue-hyperliquid").click();
  await backHl.locator('[data-symbol="BTC"]').click();
  await tile1.getByTestId("chart-interval-btn-tile-1").click();
  await tile1
    .getByTestId("chart-intervals-menu-tile-1")
    .getByRole("menuitemradio", { name: "1h", exact: true })
    .click();
  await expect(tile1.getByTestId("chart-interval-btn-tile-1")).toContainText(
    "1h",
  );

  // Left Drawing Rail (PR 6L.2 grouped flyouts): Magnet Weak/Strong, H-Line, Anchored VWAP, Long R:R, Text note + per-drawing delete, Measure, Price Alert, Clear.
  await tile1.getByTestId("draw-magnet-tile-1").click();
  await expect(tile1.getByTestId("draw-magnet-tile-1")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await tile1.getByTestId("draw-bucket-menu-lines-tile-1").click();
  await page.getByTestId("draw-tool-hline-tile-1").click();
  await expect(tile1.getByTestId("chart-draw-hint-tile-1")).toBeVisible();
  const chartHost = tile1.locator(".trade-chart-host");
  await chartHost.scrollIntoViewIfNeeded();
  await chartHost.click({ position: { x: 90, y: 130 } });
  await expect(tile1.locator(".trade-ohlc-strip")).toContainText("1 overlay");

  await tile1.getByTestId("draw-bucket-menu-risk_volume-tile-1").click();
  await page.getByTestId("draw-tool-avwap-tile-1").click();
  await chartHost.click({ position: { x: 110, y: 140 } });
  await expect(tile1.locator(".trade-ohlc-strip")).toContainText("2 overlays");

  await tile1.getByTestId("draw-bucket-menu-annotations-tile-1").click();
  await page.getByTestId("draw-tool-text-tile-1").click();
  await chartHost.click({ position: { x: 120, y: 145 } });
  await expect(tile1.locator(".trade-ohlc-strip")).toContainText("3 overlays");
  await expect(
    tile1.getByTestId("chart-selected-drawing-bar-tile-1"),
  ).toBeVisible();
  await tile1.getByTestId("chart-drawing-delete-tile-1").click();
  await expect(tile1.locator(".trade-ohlc-strip")).toContainText("2 overlays");

  await tile1.getByTestId("draw-tool-measure-tile-1").click();
  await chartHost.click({ position: { x: 95, y: 125 } });
  await chartHost.click({ position: { x: 145, y: 165 } });
  await expect(tile1.getByTestId("chart-measure-pill-tile-1")).toBeVisible();

  await tile1.getByTestId("draw-bucket-menu-risk_volume-tile-1").click();
  await page.getByTestId("draw-tool-long_rr-tile-1").click();
  await chartHost.click({ position: { x: 130, y: 135 } });
  await chartHost.click({ position: { x: 160, y: 175 } });
  const rrBar = tile1.getByTestId("chart-rr-bar-tile-1");
  await expect(rrBar).toBeVisible();
  await rrBar.getByTestId("chart-rr-apply-tile-1").click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const ticketCheck = page.getByTestId("trade-ticket-pane");
  await expect(
    ticketCheck.getByLabel("Entry price", { exact: true }),
  ).not.toHaveValue("");
  await expect(
    ticketCheck.getByLabel("Stop price", { exact: true }),
  ).not.toHaveValue("");
  await expect(
    ticketCheck.getByLabel("Target price", { exact: true }),
  ).not.toHaveValue("");
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }

  await tile1.getByTestId("draw-bucket-menu-risk_volume-tile-1").click();
  await page.getByTestId("draw-tool-alert_line-tile-1").click();
  await chartHost.click({ position: { x: 140, y: 125 } });
  await expect(
    page.locator(".f-ntf-toast").filter({ hasText: "Alert armed" }).first(),
  ).toBeVisible();

  await tile1.getByTestId("draw-tool-none-tile-1").click();
  await tile1.getByTestId("chart-clear-drawings-tile-1").click();
  await expect(tile1.locator(".trade-ohlc-strip")).not.toContainText("overlay");

  // Maximize & Restore Chart pane via unified fluid-grid header on desktop (no duplicate 1x1 toolbar expand button).
  await expect(tile1.getByTestId("chart-expand-btn-tile-1")).toHaveCount(0);
  if (!isMobile) {
    const chartHead = page.getByTestId("trade-pane-head-tg-chart");
    await chartHead.hover();
    await chartHead
      .getByRole("button", { name: "Maximize", exact: true })
      .click();
    await expect(page.getByTestId("trade-bottom-dock")).toBeHidden();
    await chartHead
      .getByRole("button", { name: "Restore", exact: true })
      .click();
    await expect(page.getByTestId("trade-bottom-dock")).toBeVisible();
  }

  // Bar Replay & AI Chart Copilot (Right Dock) on tile-1.
  await tile1.getByTestId("chart-replay-btn-tile-1").click();
  const replayBar = tile1.getByTestId("chart-replay-bar-tile-1");
  await expect(replayBar).toBeVisible();
  await tile1.getByTestId("chart-replay-buy-tile-1").click();
  await tile1.getByTestId("chart-replay-step-tile-1").click();
  await tile1.getByTestId("chart-replay-flat-tile-1").click();
  await expect(tile1.getByTestId("chart-replay-stats-tile-1")).toContainText(
    "1T",
  );
  await tile1.getByTestId("chart-replay-exit-tile-1").click();
  await expect(replayBar).toBeHidden();

  // Chart Settings Apply contrast (no invisible text) & AI Copilot moved off Settings onto chart top-right bar.
  await tile1.getByTestId("chart-settings-btn-tile-1").click();
  const copilotSettingsModal = page.getByTestId("chart-settings-modal-tile-1");
  await expect(copilotSettingsModal).toBeVisible();
  const applyContrast = await copilotSettingsModal
    .getByTestId("csm-apply-btn")
    .evaluate((el) => {
      const s = getComputedStyle(el);
      return { color: s.color, bg: s.backgroundColor };
    });
  expect(applyContrast.color).not.toBe(applyContrast.bg);
  await copilotSettingsModal.getByTestId("chart-settings-tab-events").click();
  await expect(
    copilotSettingsModal.getByTestId("chart-copilot-btn-tile-1"),
  ).toHaveCount(0);
  await copilotSettingsModal.getByTestId("csm-cancel-btn").click();
  await expect(copilotSettingsModal).toBeHidden();

  // Chart Top-Bar AI Range Copilot -> floating Range Quick Menu -> pure AI Chat popup -> Dock beside Trade.
  const toolsOverflowBtn = tile1.getByTestId("chart-tools-overflow-btn-tile-1");
  if (await toolsOverflowBtn.isVisible()) {
    await toolsOverflowBtn.click();
  }
  await tile1.getByTestId("chart-ai-range-btn-tile-1").click();
  const rangeMenu = tile1.getByTestId("chart-ai-range-menu-tile-1");
  await expect(rangeMenu).toBeVisible();
  await expect(rangeMenu).toContainText("Explain this price move");
  await expect(rangeMenu).toContainText("Find events behind this move");
  await expect(rangeMenu).toContainText("Analyze technicals in this area");
  await rangeMenu.getByTestId("chart-ai-quick-explain-tile-1").click();

  const floatingCopilot = tile1.getByTestId("chart-copilot-panel-tile-1");
  await expect(floatingCopilot).toBeVisible();
  await expect(
    floatingCopilot.getByTestId("chart-copilot-context-tile-1"),
  ).toBeVisible();
  await expect(
    floatingCopilot.getByTestId("chart-copilot-vision-tile-1"),
  ).toBeVisible();
  await expect(
    floatingCopilot.getByTestId("chart-copilot-new-tile-1"),
  ).toBeVisible();
  // Pure AI chat: zero legacy static heuristic KPI / bracket / automation junk.
  await expect(floatingCopilot).not.toContainText("RSI 14");
  await expect(floatingCopilot).not.toContainText("80 tools");
  await expect(floatingCopilot).not.toContainText("Size to ticket");
  await expect(floatingCopilot).not.toContainText("Automate task");
  await expect(floatingCopilot).not.toContainText("Grid workflow");

  // Dock beside Trade hands off seamlessly to the docked Copilot tab.
  await floatingCopilot.getByTestId("chart-copilot-dock-tile-1").click();
  await expect(floatingCopilot).toBeHidden();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-more").click();
  }
  const dockedCopilot = page.getByTestId("chart-copilot-panel-tile-1");
  await expect(dockedCopilot).toBeVisible();
  await expect(
    dockedCopilot.getByTestId("chart-copilot-context-tile-1"),
  ).toBeVisible();
  await page.getByTestId("right-dock-tab-trade").click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }
  // Dismiss range selection cleanly.
  if (await rangeMenu.isVisible()) {
    await rangeMenu.getByTestId("chart-ai-range-close-tile-1").click();
  }

  // Select #mine-style multi-indicator Strategies checkbox popover on tile-1, toggle canvas legend Eye/X, right-click menu & CSV upload modal.
  await tile1.getByTestId("chart-strategies-btn-tile-1").click();
  const stratMenu = tile1.getByTestId("chart-strategies-menu-tile-1");
  await stratMenu
    .locator('[role="menuitemcheckbox"]')
    .filter({ hasText: /EMA/i })
    .first()
    .click();
  await page.keyboard.press("Escape");
  await expect(
    tile1.getByTestId("chart-strategies-btn-tile-1"),
  ).toHaveAttribute("data-script-id", "ema-rsi-trend");
  const hideAllBtn = tile1.getByTestId("chart-hide-indicators-tile-1");
  await expect(hideAllBtn).toBeVisible();
  await hideAllBtn.click();
  await expect(hideAllBtn).toHaveAttribute("aria-pressed", "true");
  await hideAllBtn.click();
  await expect(hideAllBtn).toHaveAttribute("aria-pressed", "false");
  const legend = tile1.getByTestId("chart-indicator-legend-tile-1");
  await expect(legend).toBeVisible();
  await legend.getByTestId("ind-toggle-ema-rsi-trend").click();
  await expect(legend.getByTestId("ind-toggle-ema-rsi-trend")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await legend.getByTestId("ind-toggle-ema-rsi-trend").click();

  await tile1.getByTestId("chart-strategies-btn-tile-1").click();
  await stratMenu
    .locator('[role="menuitemcheckbox"][aria-checked="false"]')
    .first()
    .click();
  await page.keyboard.press("Escape");
  await expect(legend.locator(".trd-ind-row")).toHaveCount(2);
  await legend.getByTestId("ind-remove-ema-rsi-trend").click();
  await expect(legend.locator(".trd-ind-row")).toHaveCount(1);

  await chartHost.click({ button: "right", position: { x: 160, y: 120 } });
  const ctxMenu = tile1.getByTestId("chart-context-menu-tile-1");
  await expect(ctxMenu).toBeVisible();
  await ctxMenu.getByTestId("ctx-reset-view-tile-1").click();
  await expect(ctxMenu).toBeHidden();

  await tile1.getByTestId("chart-settings-btn-tile-1").click();
  const uploadSettingsModal = page.getByTestId("chart-settings-modal-tile-1");
  await expect(uploadSettingsModal).toBeVisible();
  await uploadSettingsModal.getByTestId("chart-settings-tab-events").click();
  await uploadSettingsModal.getByTestId("chart-upload-data-tile-1").click();
  const uploadModal = page.getByTestId("historical-upload-modal");
  await expect(uploadModal).toBeVisible();
  await uploadModal
    .getByTestId("upload-payload-input")
    .fill(
      [
        "time,open,high,low,close,volume",
        "2026-01-01T00:00:00Z,94000,94500,93800,94250,120",
        "2026-01-01T01:00:00Z,94250,94800,94100,94600,145",
        "2026-01-01T02:00:00Z,94600,95000,94400,94900,160",
      ].join("\n"),
    );
  await expect(uploadModal.getByTestId("upload-preview-summary")).toContainText(
    "3 bars (CSV)",
  );
  await uploadModal.getByTestId("upload-submit-btn").click();
  await expect(uploadModal).toBeHidden();

  // PR 5E.5 + 6D: Right dock -> Flow (1-word tabs: Book | Tape | Flow | Options; no sidebar Footprint/Heatmap/LiqMap) + slim News.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-flow").click();
  } else {
    await page.getByTestId("right-dock-tab-orderflow").click();
  }
  const orderflowPanel = page.getByTestId("trade-right-panel-orderflow");
  await expect(orderflowPanel).toBeVisible();
  const orderflow = orderflowPanel.getByTestId("orderflow-pane");
  await expect(orderflow).toBeVisible();
  await expect(
    orderflow.getByRole("tab", { name: "Footprint", exact: true }),
  ).toHaveCount(0);
  await expect(
    orderflow.getByRole("tab", { name: "Macro", exact: true }),
  ).toHaveCount(0);
  await expect(orderflow.getByTestId("orderflow-tab-heatmap")).toHaveCount(0);
  await orderflow.getByTestId("orderflow-tab-dom").click();
  await expect(orderflow.getByTestId("dom-vertical-ladder")).toBeVisible();
  await expect(orderflow.locator(".trd-dom-pro-bar-cum").first()).toBeVisible();
  await expect(orderflow.locator(".trd-dom-pro-bar-lvl").first()).toBeVisible();
  await expect(orderflow.locator(".trd-dom-mid-px")).toBeVisible();
  await orderflow.getByTestId("dom-group-5x").click();
  await orderflow.getByTestId("orderflow-tab-tape").click();
  await expect(orderflow.getByTestId("tape-trades-liqs")).toBeVisible();
  await expect(orderflow.locator(".trd-tape-pro-row").first()).toBeVisible();
  await expect(orderflow.getByTestId("tape-volume-footer")).toBeVisible();
  await orderflow.getByTestId("orderflow-tab-composite").click();
  await expect(orderflow.getByTestId("orderflow-flow-pane")).toBeVisible();
  await expect(orderflow.getByTestId("market-stats-hero")).toBeVisible();
  await expect(orderflow.getByTestId("market-stats-ledger")).toBeVisible();
  await expect(orderflow.getByTestId("market-xvenue-section")).toBeVisible();
  await expect(orderflow).toContainText("Spot / Perp CVD");
  await orderflow.getByTestId("orderflow-tab-dom").click();
  await page.getByTestId("right-dock-tab-intel").click();
  const rightIntel = page.getByTestId("right-panel-intel");
  await expect(rightIntel.getByTestId("intel-view-calendar")).toBeVisible();
  await expect(
    rightIntel.getByTestId("right-panel-open-intel-btn"),
  ).toBeVisible();
  await expect(rightIntel.getByTestId("intel-view-perps")).toHaveCount(0);
  await page.getByTestId("right-dock-tab-alerts").click();
  await expect(page.getByTestId("right-panel-alerts")).toBeVisible();
  await expect(page.getByTestId("right-pending-approvals")).toBeVisible();
  await expect(page.getByTestId("right-task-pulses-list")).toBeVisible();
  await page.getByTestId("right-dock-tab-trade").click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }

  // ChartTile Orderflow Layers: Visible Volume Profile & OI & Funding sub-pane + 1-click Rec 24/7.
  await tile1.getByTestId("chart-layers-btn-tile-1").click();
  const layersMenu = tile1.getByTestId("chart-layers-menu-tile-1");
  await layersMenu
    .getByRole("menuitemcheckbox", {
      name: "Visible Volume Profile",
      exact: true,
    })
    .click();
  await layersMenu
    .getByRole("menuitemcheckbox", { name: "OI & Funding", exact: true })
    .click();
  await layersMenu.getByTestId("chart-layers-calendar-tile-1").click();
  await layersMenu.getByTestId("chart-layers-tasks-tile-1").click();
  await layersMenu.getByTestId("chart-layers-tasks-tile-1").click();
  await layersMenu.getByTestId("chart-layers-liqmap-tile-1").click();
  await layersMenu.getByTestId("chart-layers-footprint-tile-1").click();
  await layersMenu.getByTestId("chart-layers-fvg-tile-1").click();
  await layersMenu.getByTestId("chart-layers-sessions-tile-1").click();
  await expect(tile1.getByTestId("chart-layers-events-tile-1")).toHaveAttribute(
    "aria-checked",
    "true",
  );
  await tile1.getByTestId("chart-layers-btn-tile-1").click();
  await expect(tile1.locator(".trade-ohlc-strip")).toContainText(
    "OI & Funding",
  );
  if (!isMobile) {
    await tile1.getByTestId("draw-bucket-menu-risk_volume-tile-1").click();
    await expect(page.getByTestId("draw-tool-frvp-tile-1")).toBeVisible();
    await page.keyboard.press("Escape");
  }

  // Cross-market reference overlay + Read-only FRED macro feed check.
  await tile1.getByTestId("chart-layers-btn-tile-1").click();
  await tile1
    .getByTestId("chart-compare-section-tile-1")
    .getByRole("button", { name: "FRED US 10Y", exact: true })
    .click();
  const comparePill = tile1.getByTestId("chart-compare-pill-tile-1");
  await expect(comparePill).toBeVisible();
  await expect(comparePill).toContainText("FRED US 10Y");
  await comparePill.click();
  await expect(comparePill).toBeHidden();

  // Cross-venue Exec via HL toggle (Binance BTCUSDT -> HL BTC) + Fail-closed FRED macro feed check.
  await page.getByTestId("trade-market-picker-btn").click();
  const binancePicker = page.getByTestId("market-picker-popover");
  await binancePicker.getByTestId("market-picker-venue-binance").click();
  await binancePicker.locator('[data-symbol="BTCUSDT"]').click();
  await expect(tile1.getByTestId("chart-readonly-pill-tile-1")).toBeVisible();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await expect(page.getByTestId("trade-ref-collapsed-card")).toBeVisible();
  await expect(page.getByTestId("trade-exec-via-hl-btn")).toBeVisible();
  await page.getByTestId("trade-exec-via-hl-btn").click();
  await expect(page.getByTestId("trade-hl-route-pill")).toContainText(
    "BTC (HL)",
  );

  await page.getByTestId("trade-market-picker-btn").click();
  const refPicker = page.getByTestId("market-picker-popover");
  await refPicker.getByTestId("market-picker-more-venues-btn").click();
  await refPicker.getByTestId("market-picker-venue-fred").click();
  await refPicker.locator('[data-symbol="DGS10"]').click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }
  await expect(tile1.getByTestId("chart-readonly-pill-tile-1")).toBeVisible();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await expect(page.getByTestId("trade-ref-collapsed-card")).toBeVisible();
  await expect(page.getByTestId("trade-exec-via-hl-btn")).toHaveCount(0);
  await expect(page.getByTestId("trade-readonly-badge")).toBeVisible();
  await page.getByTestId("trade-market-picker-btn").click();
  const restoreHl = page.getByTestId("market-picker-popover");
  await restoreHl.getByTestId("market-picker-venue-hyperliquid").click();
  await restoreHl.locator('[data-symbol="BTC"]').click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }
  await expect(tile1.getByTestId("chart-readonly-pill-tile-1")).toBeHidden();
  await tile1.getByTestId("chart-settings-btn-tile-1").click();
  const recSettingsModal = page.getByTestId("chart-settings-modal-tile-1");
  await expect(recSettingsModal).toBeVisible();
  await recSettingsModal.getByTestId("chart-settings-tab-events").click();
  await recSettingsModal.getByTestId("chart-record-toggle-tile-1").click();
  await expect(
    recSettingsModal.getByTestId("chart-record-toggle-tile-1"),
  ).toHaveAttribute("aria-pressed", "true");
  await recSettingsModal.getByTestId("chart-record-toggle-tile-1").click();
  await expect(
    recSettingsModal.getByTestId("chart-record-toggle-tile-1"),
  ).toHaveAttribute("aria-pressed", "false");
  await recSettingsModal.getByTestId("csm-cancel-btn").click();
  await expect(recSettingsModal).toHaveCount(0);

  // Unified Execution Ticket (right panel): submit paper Bracket order and verify Open Orders tab.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const ticketPane = page.getByTestId("trade-ticket-pane");
  await expect(ticketPane).toBeVisible();
  await ticketPane.getByRole("button", { name: "Bracket" }).click();
  await ticketPane.getByLabel("Entry price", { exact: true }).fill("100");
  await ticketPane.getByLabel("Stop price", { exact: true }).fill("95");
  await ticketPane.getByLabel("Target price", { exact: true }).fill("115");
  await ticketPane.getByTestId("trade-submit-buy-btn").click();

  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-positions").click();
  }
  const bottomDock = page.getByTestId("trade-bottom-dock");
  await bottomDock.getByTestId("dock-tab-orders").click();
  await expect(bottomDock).toContainText("Bracket");

  // Solana Swap v2 & Sovereign Local Triggers E2E: create a Trading wallet via API, reload #trade,
  // select it, verify shared SolanaSwapComposer + arm a Local Sovereign Limit trigger -> Triggers dock.
  // The role alone grants no manual execution rights. Only the explicitly
  // configured fixture should appear in the ticket after a reload.
  for (const readyDefaults of [false, true]) {
    const createdWalletId = await page.evaluate(async (readyDefaults) => {
      const token = sessionStorage.getItem("fased.core.session.v1") || "";
      const csrfRes = await fetch("/api/v1/auth/state", {
        headers: { Authorization: `Bearer ${token}` },
      });
      const csrfJson = (await csrfRes.json()) as { csrfToken?: string };
      const resp = await fetch("/api/v1/wallets/create", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${token}`,
          "X-CSRF-Token": csrfJson.csrfToken || "",
        },
        body: JSON.stringify({
          name: readyDefaults ? "Solana Trade Desk" : "Unconnected Desk",
          readyDefaults,
          role: "trading",
          rpcUrl: "https://api.devnet.solana.com",
        }),
      });
      const data = (await resp.json()) as { wallet?: { id: string } };
      return data.wallet?.id || "";
    }, readyDefaults);
    expect(createdWalletId).toBeTruthy();
  }

  await page.reload();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const ticketAfter = page.getByTestId("trade-ticket-pane");
  await ticketAfter
    .getByRole("button", { name: "Account", exact: true })
    .click();
  await ticketAfter
    .getByRole("button", { name: /Solana Trade Desk/ })
    .waitFor({ state: "visible" });
  await expect(
    ticketAfter.getByRole("button", { name: /Unconnected Desk/ }),
  ).toHaveCount(0);
  await ticketAfter.getByRole("button", { name: /Solana Trade Desk/ }).click();
  await expect(page.getByTestId("solana-swap-composer")).toBeVisible();
  await ticketAfter.getByRole("tab", { name: "Limit", exact: true }).click();
  await expect(page.getByTestId("solana-triggers-composer")).toBeVisible();
  await ticketAfter
    .getByLabel("Target trigger value", { exact: true })
    .fill("135");
  await ticketAfter
    .getByRole("button", { name: "Arm limit order", exact: true })
    .click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-positions").click();
  }
  const dockAfter = page.getByTestId("trade-bottom-dock");
  await dockAfter.getByTestId("dock-tab-triggers").click();
  await expect(dockAfter).toContainText("LIMIT");
  // Switch back to Paper so subsequent watchlist & theme assertions remain unchanged.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await ticketAfter
    .getByRole("button", { name: "Account", exact: true })
    .click();
  await ticketAfter.getByRole("button", { name: /Paper/ }).click();

  // Exercise Emergency stop from toolbar.
  await page
    .getByRole("button", { name: "Emergency stop", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "Resume trading", exact: true }).first(),
  ).toBeVisible();
  await page
    .getByRole("button", { name: "Resume trading", exact: true })
    .first()
    .click();
  await expect(
    page.getByRole("button", { name: "Emergency stop", exact: true }),
  ).toBeVisible();

  // Persistent Watchlist modal add inside Right Dock (+ Indices & Macro collapsible) -> reload -> click picks symbol into active tile.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-more").click();
  }
  const watchlistPanel = page.getByTestId("trade-right-panel-watchlist");
  await expect(page.getByTestId("right-dock-tab-watchlist")).toBeVisible();
  if (!(await watchlistPanel.isVisible())) {
    await page.getByTestId("right-dock-tab-watchlist").click();
  }
  await expect(watchlistPanel).toBeVisible();
  await expect(
    watchlistPanel.getByTestId("watchlist-table-head"),
  ).toBeVisible();
  await expect(
    watchlistPanel.getByTestId("watchlist-section-indices"),
  ).toBeVisible();
  await expect(
    watchlistPanel.getByTestId("watchlist-section-stocks"),
  ).toBeVisible();
  await expect(
    watchlistPanel.getByTestId("watchlist-section-commodities"),
  ).toBeVisible();
  await expect(
    watchlistPanel.getByTestId("watchlist-section-forex"),
  ).toBeVisible();
  const watchlist = watchlistPanel.getByRole("complementary", {
    name: "Watchlist",
    exact: true,
  });
  await watchlist.getByTestId("watchlist-col-toggle").click();
  await expect(watchlist.getByTestId("watchlist-table-head")).toContainText(
    "Vol",
  );
  await watchlist.getByTestId("watchlist-col-toggle").click();
  await expect(watchlist.getByTestId("watchlist-table-head")).toContainText(
    "Chg",
  );
  // Add & remove a custom watchlist category.
  await watchlist.getByTestId("watchlist-add-section-btn").click();
  const catDialog = page.getByRole("dialog", {
    name: "Add category",
    exact: true,
  });
  await catDialog.getByLabel("Category name", { exact: true }).fill("DeFi");
  await catDialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(catDialog).toHaveCount(0);
  const defiSec = watchlist.getByTestId("watchlist-section-defi");
  await defiSec.scrollIntoViewIfNeeded();
  await expect(defiSec).toBeVisible();
  await defiSec.hover();
  await watchlist.getByTestId("watchlist-del-section-defi").click({
    force: true,
  });
  await expect(watchlist.getByTestId("watchlist-section-defi")).toHaveCount(0);
  const venueFilterSelect = watchlist.getByTestId("watchlist-venue-filter");
  await expect(venueFilterSelect).toBeVisible();
  await expect(venueFilterSelect).toContainText("All exchanges");
  await expect(venueFilterSelect).toContainText("Hyperliquid");
  await expect(venueFilterSelect).toContainText("Lighter");
  await expect(venueFilterSelect).toContainText("Solana");
  await expect(venueFilterSelect).toContainText("Binance");
  await watchlist
    .getByRole("button", { name: "Add to watchlist", exact: true })
    .click();
  const addDialog = page.getByRole("dialog", {
    name: "Add to watchlist",
    exact: true,
  });
  const venueSelect = addDialog.getByTestId("watchlist-add-venue");
  await expect(venueSelect).toBeVisible();
  for (const supportedVenue of [
    "All exchanges",
    "Hyperliquid",
    "Lighter",
    "Solana",
    "Binance",
    "Bybit",
    "OKX",
    "Coinbase",
    "Kraken",
    "Indices",
  ]) {
    await expect(venueSelect).toContainText(supportedVenue);
  }
  await addDialog.getByLabel("Add ticker", { exact: true }).fill("DOGE");
  await addDialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(addDialog).toHaveCount(0);
  await expect(watchlist).toContainText("DOGE");

  await page.reload();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-more").click();
  }
  await expect(page.getByTestId("right-dock-tab-watchlist")).toBeVisible();
  const reloadedWatchlistPanel = page.getByTestId(
    "trade-right-panel-watchlist",
  );
  if (!(await reloadedWatchlistPanel.isVisible())) {
    await page.getByTestId("right-dock-tab-watchlist").click();
  }
  await expect(
    reloadedWatchlistPanel.getByRole("complementary", {
      name: "Watchlist",
      exact: true,
    }),
  ).toContainText("DOGE");
  await page
    .getByTestId("trade-right-panel-watchlist")
    .getByRole("complementary", { name: "Watchlist", exact: true })
    .locator("button.trade-watchlist-pick", { hasText: "DOGE" })
    .click();
  await expect(page.getByTestId("trade-market-picker-btn")).toHaveAttribute(
    "data-symbol",
    "DOGE",
  );
  await page.getByTestId("right-dock-tab-trade").click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-chart").click();
  }

  // Stop Feeds -> 1-click Start Feeds CTA -> chart grid recovers (desktop check).
  if (!isMobile) {
    await page.getByTestId("trade-feeds-toggle-btn").click();
    await expect(page.getByTestId("trade-zero-feeds")).toBeVisible();
    await page.getByTestId("trade-zero-start-feeds").click();
    await expect(page.getByTestId("trade-chart-grid")).toBeVisible();

    // Pro layout enables 3rd Orderflow/Watchlist column on >= 1180px desktop.
    await page.evaluate(() => {
      localStorage.setItem(
        "fased.ui-preferences.v1",
        JSON.stringify({
          theme: "dark",
          language: "en",
          rail: true,
          layoutPreset: "pro",
        }),
      );
    });
    await page.reload();
    await expect(page.locator("html")).toHaveAttribute("data-layout", "pro");
    await expect(page.getByTestId("trade-pro-rail")).toBeVisible();
  }

  // Keep the Testnet amount and header controls on screen at narrow widths.
  if (isMobile) await page.setViewportSize({ width: 360, height: 800 });
  // Opt-in modular layout via Templates popover + reset + restore Compact.
  await page.getByTestId("trade-template-trigger").click();
  await page.getByTestId("trade-template-btn-scalper").click();
  await expect(page.getByTestId("trade-freeform-dock")).toBeVisible({
    timeout: 12000,
  });
  const freeformOverflow = await page.evaluate(
    () =>
      document.documentElement.scrollWidth -
      document.documentElement.clientWidth,
  );
  expect(freeformOverflow).toBeLessThanOrEqual(0);
  await page.getByTestId("trade-template-trigger").click();
  await page.getByTestId("trade-freeform-reset").click();
  await expect(page.getByTestId("trade-freeform-dock")).toBeVisible();

  await page.getByTestId("trade-template-trigger").click();
  await page.getByTestId("trade-template-btn-compact").click();
  await expect(page.getByTestId("trade-freeform-dock")).toBeHidden();
  await expect(page.getByTestId("trade-chart-grid")).toBeVisible();
  if (!isMobile) {
    await expect(page.getByTestId("trade-bottom-dock")).toBeVisible();
  }

  // Dark + Light + Flipped layout parity & WCAG AA contrast + zero horizontal overflow.
  for (const theme of ["dark", "light"] as const) {
    await page.evaluate((chosenTheme) => {
      localStorage.setItem(
        "fased.ui-preferences.v1",
        JSON.stringify({
          theme: chosenTheme,
          language: "en",
          rail: true,
          layoutPreset: chosenTheme === "dark" ? "flipped" : "default",
        }),
      );
    }, theme);
    await page.reload();
    await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
    await expect(page.locator("html")).toHaveAttribute(
      "data-layout",
      theme === "dark" ? "flipped" : "default",
    );
    const report = await auditPageAccessibility(page, { checkContrast: true });
    expect(
      report.violations,
      `[${theme}] #trade a11y violations:\n${JSON.stringify(report.violations, null, 2)}`,
    ).toEqual([]);
    const overflow = await page.evaluate(
      () =>
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    );
    expect(
      overflow,
      `[${theme}] horizontal overflow on mobile=${isMobile}`,
    ).toBeLessThanOrEqual(0);
  }

  expect(external).toEqual([]);
  expect(backfillCandles).toEqual([]);
  expect(errors).toEqual([]);
});

// The local Paper fixture has no venue risk worker. Supply a completed
// risk snapshot for these synthetic venue accounts without submitting orders.
async function mockReadyRisk(page: import("@playwright/test").Page) {
  await page.routeWebSocket(/\/api\/v1\/stream(?:\?|$)/, (socket) => {
    const server = socket.connectToServer();
    socket.onMessage((raw) => {
      if (typeof raw !== "string") return server.send(raw);
      const frame = JSON.parse(raw);
      if (!["sub", "unsub"].includes(frame.op)) return server.send(raw);
      const topics = frame.topics.filter((v: string) =>
        /^(hl|lighter)_user:/.test(v),
      );
      const other = frame.topics.filter((v: string) => !topics.includes(v));
      if (other.length)
        server.send(JSON.stringify({ ...frame, topics: other }));
      if (topics.length)
        socket.send(JSON.stringify({ type: "ack", event: frame.op, topics }));
      if (frame.op === "sub")
        for (const topic of topics)
          socket.send(
            JSON.stringify({
              type: "event",
              topic,
              event: "riskSync",
              payload: { data: "ready" },
            }),
          );
    });
  });
}

async function checkWalletOrderLimit(page: import("@playwright/test").Page) {
  const usd = page.getByTestId("trade-qty-usdc-input");
  const buy = page.getByTestId("trade-submit-buy-btn");
  const sell = page.getByTestId("trade-submit-sell-btn");
  await usd.fill("10000");
  await expect(
    page
      .getByRole("alert")
      .filter({ hasText: "Exceeds wallet max order limit" }),
  ).toBeVisible();
  await expect(buy).toBeDisabled();
  await expect(sell).toBeDisabled();
  await usd.fill("20");
  await expect(buy).toBeEnabled();
  await expect(sell).toBeEnabled();
}

test("Hyperliquid Testnet, Subaccount/Spot & L1 Controls parity (PR 5B.2)", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(90000);
  page.setDefaultTimeout(12000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  const marketRequests: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });
  page.on("request", (req) => {
    const parsed = new URL(req.url());
    if (parsed.pathname.startsWith("/api/v1/market/")) {
      marketRequests.push(parsed.pathname + parsed.search);
    }
  });

  // Intercept live remote Hyperliquid info proxy calls on venue accounts so offline E2E avoids remote network hits.
  await page.route("**/api/v1/wallets/venues/*/subaccounts*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        accountId: "hl-testnet-test",
        subaccounts: [
          {
            name: "Alpha Sub",
            subAccountUser: "0x2222222222222222222222222222222222222222",
            master: "0x1111111111111111111111111111111111111111",
            equity: "1250.50",
            withdrawable: "1000.00",
            positionsCount: 0,
          },
        ],
      }),
    });
  });
  await page.route(
    "**/api/v1/wallets/venues/*/spot-balances*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          accountId: "hl-testnet-test",
          balances: [
            {
              coin: "USDC",
              token: 0,
              total: "500.00",
              hold: "0",
              entryNtl: "500.00",
            },
          ],
        }),
      });
    },
  );
  await page.route("**/api/v1/wallets/venues/*/positions*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        positions: [],
        orders: [],
        equity: "1250.50",
        avail: "1000.00",
      }),
    });
  });
  await page.route("**/api/v1/wallets/venues/*/fills*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ fills: [], funding: [] }),
    });
  });
  await page.route("**/api/v1/wallets/venues/*/twap/fills*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ fills: [] }),
    });
  });

  // Connect a Hyperliquid Testnet API wallet in #wallets -> API Wallets.
  await page.goto(`${url}/#wallets`);
  await page.getByRole("tab", { name: /^API Wallets / }).click();
  await page.getByRole("button", { name: "Hyperliquid API" }).click();
  const connectDlg = page.getByRole("dialog", {
    name: "Connect Hyperliquid API Wallet",
  });
  await expect(connectDlg).toBeVisible();
  await connectDlg.getByLabel("Account name").fill("HL Testnet E2E");
  await connectDlg.getByTestId("hl-network-testnet").click();
  await expect(
    connectDlg.getByTestId("hl-agent-mode-generate"),
  ).toHaveAttribute("aria-pressed", "true");
  await connectDlg.getByTestId("hl-agent-mode-import").click();
  await connectDlg
    .getByLabel("Main 0x address")
    .fill("0x1111111111111111111111111111111111111111");
  await connectDlg
    .getByLabel("Trading key address")
    .fill("0x3333333333333333333333333333333333333333");
  const created = page.waitForResponse(
    (res) =>
      res.url().endsWith("/api/v1/wallets/venues") &&
      res.request().method() === "POST",
  );
  await connectDlg.getByRole("button", { name: "Connect API wallet" }).click();
  const { account } = await (await created).json();
  expect(account.network).toBe("testnet");
  expect(account.hasCredentials).toBeFalsy();
  await expect(connectDlg).toBeHidden();

  await expect(page.getByTestId("hl-perp-spot-btn")).toBeVisible();
  await expect(page.getByTestId("hl-arb-deposit-withdraw-btn")).toHaveCount(0);
  await expect(
    page.getByRole("link", { name: "Faucet", exact: true }),
  ).toHaveAttribute("href", "https://app.hyperliquid-testnet.xyz/drip");
  await expect(page.getByTestId("hl-generate-agent-btn")).toBeVisible();
  await expect(page.getByTestId("hl-approve-agent-btn")).toBeVisible();
  await expect(page.getByTestId("hl-subaccounts-btn")).toBeVisible();

  // The imported address has no signer key. Verify actual discovery excludes
  // it before supplying a separate authorized account response for the UI.
  const discovery = page.waitForResponse("**/api/v1/trade/accounts");
  await page.goto(`${url}/#trade`);
  await page.reload();
  const { accounts } = await (await discovery).json();
  expect(accounts.map((row: { id: string }) => row.id)).toEqual(["paper"]);
  await mockReadyRisk(page);
  const funded = {
    ...account,
    balanceFetchedAt: Date.now(),
    accountValueUsd: 1250.5,
    withdrawableUsd: 1000,
  };
  await page.route("**/api/v1/wallets/venues", (route) =>
    route.fulfill({ json: { accounts: [funded] } }),
  );
  await page.route("**/api/v1/wallets/venues/*/balance*", (route) =>
    route.fulfill({ json: { account: funded } }),
  );
  await page.route("**/api/v1/trade/accounts", (route) =>
    route.fulfill({
      json: {
        accounts: [
          ...accounts,
          {
            id: "venue:" + account.id,
            label: account.name,
            cluster: "testnet",
            kind: "exchange",
            venue: "hyperliquid",
            executionMode: "live",
          },
        ],
      },
    }),
  );
  await page.reload();
  // Switch to #trade and select the Testnet account.
  await page.goto(`${url}/#trade`);
  await expect(page.getByTestId("hl-tab-outcome")).toHaveCount(0);

  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const ticket = page.getByTestId("trade-ticket-pane");
  await ticket.getByRole("button", { name: "Account", exact: true }).click();
  await page.getByRole("button", { name: /HL Testnet E2E/ }).click();

  await expect(page.getByTestId("trade-hl-testnet-pill")).toBeVisible();
  await checkWalletOrderLimit(page);
  await expect
    .poll(() => marketRequests.some((u) => u.includes("network=testnet")))
    .toBe(true);

  // Subaccount / Vault selector is cleanly folded inside the 1-line Account dropdown popover.
  await ticket.getByRole("button", { name: "Account", exact: true }).click();
  await expect(page.getByTestId("trade-hl-subaccount-select")).toBeVisible();
  await ticket.getByRole("button", { name: "Account", exact: true }).click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-positions").click();
  }
  await expect(page.getByTestId("trade-hl-dms-btn")).toBeVisible();

  // Select TWAP from ticket More menu to verify native HL TWAP duration input.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await ticket.getByRole("button", { name: "More", exact: true }).click();
  await ticket
    .getByTestId("order-type-more-menu")
    .getByRole("menuitem", { name: /^TWAP$/ })
    .click();
  await expect(page.getByTestId("trade-hl-twap-minutes")).toBeVisible();

  // Verify Perp + Spot balances & funding shortcuts render cleanly in the Balances dock tab.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-positions").click();
  }
  await page.getByTestId("dock-tab-balances").click();
  await expect(page.getByTestId("hl-perp-usdc-balance")).toBeVisible();
  await expect(page.getByTestId("hl-spot-balance-USDC")).toBeVisible();
  await expect(page.getByTestId("dock-hl-transfer-btn")).toBeVisible();

  expect(errors).toEqual([]);
});

test("Solana DEX parity, Confirmed Cost Basis, Fan-out & Unified Data & APIs Hub (PR 5B.3)", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(90000);
  page.setDefaultTimeout(12000);
  if (isMobile) await page.setViewportSize({ width: 360, height: 800 });
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });

  const bonkMint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263";
  const poolPrimary = "58oQChx4yWmvKdwLLZzBi4ChoCc2fqCUWBkwMihLYQo2";
  const poolSecondary = "7qbRF6YsyGuLUVs6Y1q64bdVrfe4ZcUUz1JRdoVNUJnm";
  const auditCalls: string[] = [];
  const bogusSolanaPerpCalls: string[] = [];

  page.on("request", (req) => {
    const u = req.url();
    if (
      u.includes(bonkMint) &&
      (u.includes("/market/orderbook") ||
        u.includes("/market/liquidations") ||
        u.includes("/market/composite") ||
        u.includes("/market/options"))
    ) {
      bogusSolanaPerpCalls.push(u);
    }
  });

  await page.route("**/api/v1/market/solana/pools*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        pools: [
          {
            address: poolPrimary,
            dex: "raydium",
            labels: ["CLMM"],
            baseMint: bonkMint,
            baseSymbol: "BONK",
            quoteMint: "So11111111111111111111111111111111111111112",
            quoteSymbol: "SOL",
            priceUsd: 0.025,
            liquidityUsd: 4200000,
            volume24hUsd: 8900000,
            txns24hBuys: 4120,
            txns24hSells: 3680,
            pairCreatedAt: Math.floor(Date.now() / 1000) - 86400 * 45,
          },
          {
            address: poolSecondary,
            dex: "meteora",
            labels: ["DLMM"],
            baseMint: bonkMint,
            baseSymbol: "BONK",
            quoteMint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
            quoteSymbol: "USDC",
            priceUsd: 0.0251,
            liquidityUsd: 1850000,
            volume24hUsd: 3100000,
            txns24hBuys: 1920,
            txns24hSells: 1710,
            pairCreatedAt: Math.floor(Date.now() / 1000) - 86400 * 12,
          },
        ],
      }),
    });
  });

  await page.route("**/api/v1/market/trades*venue=solana*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        trades: [
          {
            id: "swap-tx-1",
            time: Math.floor(Date.now() / 1000) - 8,
            price: 0.0251,
            size: 100000,
            side: "buy",
            valueUsd: 2510,
            txHash: "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d",
            poolAddress: poolPrimary,
          },
          {
            id: "swap-tx-2",
            time: Math.floor(Date.now() / 1000) - 22,
            price: 0.0249,
            size: 40000,
            side: "sell",
            valueUsd: 996,
            txHash: "2xNweLHLqrxN9nA1X4fP9vV7L6zR5kP4c8bQ9wD7tY1e",
            poolAddress: poolPrimary,
          },
        ],
      }),
    });
  });

  await page.route("**/api/v1/wallets/*/balance*", async (route) => {
    const reqUrl = route.request().url();
    const match = reqUrl.match(/\/wallets\/([^/]+)\/balance/);
    const wid = match?.[1] || "w1";
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        walletId: wid,
        publicKey: "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp",
        cluster: "devnet",
        rpcHost: "fixture-rpc",
        lamports: "2500000000",
        sol: "2.50",
        solPriceUsd: 165.0,
        solValueUsd: 412.5,
        totalUsd: 662.5,
        latencyMs: 12,
        tokens: [
          {
            mint: bonkMint,
            symbol: "BONK",
            name: "Bonk",
            decimals: 5,
            amountRaw: "1000000000",
            amountHuman: "10000",
            priceUsd: 0.025,
            valueUsd: 250.0,
            verified: true,
            freezeAuthorityDisabled: true,
          },
        ],
      }),
    });
  });

  await page.route("**/api/v1/wallets/*/pnl*", async (route) => {
    const reqUrl = route.request().url();
    const match = reqUrl.match(/\/wallets\/([^/]+)\/pnl/);
    const wid = match?.[1] || "w1";
    const holding = {
      mint: bonkMint,
      symbol: "BONK",
      avgEntryUsd: 0.02,
      costBasisUsd: 200.0,
      totalBought: 10000,
      totalSold: 0,
      netPosition: 10000,
      currentPriceUsd: 0.025,
      priceState: "current",
      currentValueUsd: 250.0,
      unrealizedPnlUsd: 50.0,
      unrealizedPnlPct: 25.0,
      realizedPnlUsd: 0,
      confirmedTrades: 2,
      source: "confirmed_onchain",
    };
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        walletId: wid,
        holdings: [holding],
        byMint: { [bonkMint]: holding },
        totalCostUsd: 200.0,
        totalValueUsd: 250.0,
        unrealizedPnlUsd: 50.0,
        realizedPnlUsd: 0,
      }),
    });
  });

  await page.route("**/api/v1/solana/tokens/audit*", async (route) => {
    auditCalls.push(route.request().url());
    const parsed = new URL(route.request().url());
    const mint = parsed.searchParams.get("mint") || bonkMint;
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        mint,
        symbol:
          mint === "So11111111111111111111111111111111111111112"
            ? "SOL"
            : "BONK",
        checkedAt: Math.floor(Date.now() / 1000),
        cacheTtlSec: 45,
        riskLevel: "safe",
        riskScore: 100,
        verified: true,
        mintAuthorityDisabled: true,
        freezeAuthorityDisabled: true,
        isToken2022: false,
        lpLockedPct: 99.5,
        top10HoldersPct: 18.2,
        sources: ["onchain", "rugcheck", "jupiter_v2"],
        risks: [],
      }),
    });
  });

  await page.goto(`${url}/#trade`);
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const ticket = page.getByTestId("trade-ticket-pane");
  await expect(ticket).toBeVisible();

  // Create two Devnet wallets under the local custody policy so multi-wallet fan-out renders.
  const createdIds = await page.evaluate(async () => {
    const token = sessionStorage.getItem("fased.core.session.v1") || "";
    const csrfRes = await fetch("/api/v1/auth/state", {
      headers: { Authorization: `Bearer ${token}` },
    });
    const csrfJson = (await csrfRes.json()) as { csrfToken?: string };
    const mk = async (name: string) => {
      const resp = await fetch("/api/v1/wallets/create", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          Authorization: `Bearer ${token}`,
          "X-CSRF-Token": csrfJson.csrfToken || "",
        },
        body: JSON.stringify({
          name,
          role: "trading",
          readyDefaults: true,
          rpcUrl: "https://api.devnet.solana.com",
        }),
      });
      const data = (await resp.json()) as { wallet?: { id: string } };
      return data.wallet?.id || "";
    };
    return [await mk("Solana Alpha"), await mk("Solana Beta")];
  });
  expect(createdIds[0]).toBeTruthy();
  expect(createdIds[1]).toBeTruthy();

  const discovery = page.waitForResponse("**/api/v1/trade/accounts");
  await page.reload();
  const { accounts } = await (await discovery).json();
  expect(accounts.map((a: { label: string }) => a.label)).toContain(
    "Solana Alpha",
  );
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await expect(ticket).toBeVisible();
  await ticket.getByRole("button", { name: "Account", exact: true }).click();
  await ticket.getByRole("button", { name: /Solana Alpha/ }).click();

  const swapComposer = page.getByTestId("solana-swap-composer");
  await expect(swapComposer).toBeVisible();

  // Flip Pay -> SOL so quick-buy SOL presets render, then click 0.5 SOL preset.
  await swapComposer
    .getByRole("button", { name: "Flip tokens", exact: true })
    .click();
  await page.getByTestId("sol-quick-buy-0.5").click();
  await expect(
    swapComposer.getByLabel("Pay amount", { exact: true }),
  ).toHaveValue("0.5");

  // Custom slippage, Dynamic toggle, Jito tip, and Priority fee live inside the compact execution settings drawer.
  await page.getByTestId("sol-exec-settings-toggle").click();
  await page.getByTestId("sol-custom-slippage-input").fill("0.4");
  await expect(page.getByTestId("sol-custom-slippage-input")).toHaveValue(
    "0.4",
  );
  await page.getByTestId("sol-dynamic-slippage-toggle").click();
  await page.getByTestId("sol-mev-jito_turbo").click();
  await expect(page.getByTestId("sol-jito-tip-input")).toBeVisible();
  await page.getByTestId("sol-jito-tip-input").fill("0.002");
  await page.getByTestId("sol-priority-fee-input").fill("0.0002");

  // Broken Whale tab must be removed; Token Security Audit header popover shows full RugCheck/SPL fields.
  await expect(
    ticket.getByRole("tab", { name: "Whale", exact: true }),
  ).toHaveCount(0);
  // Compact #trade Swap ticket removes the duplicate inline audit card (header popover & Audit pane own it).
  await expect(page.getByTestId("sol-token-audit-card")).toHaveCount(0);
  await expect(page.getByTestId("trade-sol-audit-badge")).toContainText("SAFE");
  await page.getByTestId("trade-sol-audit-badge").click();
  const auditPop = page.getByTestId("trade-sol-audit-popover");
  await expect(auditPop).toBeVisible();
  await expect(auditPop).toContainText("99.5%");
  await expect(auditPop).toContainText("18.2%");
  await page.getByTestId("trade-sol-audit-refresh").click();
  await expect
    .poll(() => auditCalls.some((u) => u.includes("fresh=1")))
    .toBe(true);
  await page.keyboard.press("Escape");
  await expect(auditPop).toBeHidden();

  // Limits popover displays Solana Custody Policy limits (Max per tx / Max slippage / Min SOL reserve).
  await ticket.getByTestId("trade-limits-btn").click();
  const limitsPop = page.getByTestId("trade-limits-popover");
  await expect(limitsPop).toBeVisible();
  await expect(limitsPop).toContainText("Max slippage");
  await page.keyboard.press("Escape");
  await expect(limitsPop).toBeHidden();

  // Solana 4-slot mode row (Swap | Limit | DCA | More ▾) exposes advanced modes cleanly without clipped tabs.
  await ticket.getByTestId("sol-mode-more-btn").click();
  const solModeMenu = ticket.getByTestId("sol-mode-more-menu");
  await expect(solModeMenu).toBeVisible();
  await ticket.getByTestId("sol-mode-opt-trailing_stop").click();
  await expect(page.getByTestId("solana-triggers-composer")).toBeVisible();
  await ticket.getByRole("tab", { name: "Limit", exact: true }).click();
  await ticket
    .getByRole("button", { name: "On-Chain Escrow", exact: true })
    .click();
  await expect(page.getByTestId("sol-trigger-expiry-select")).toBeVisible();
  await ticket.getByRole("tab", { name: "Swap", exact: true }).click();
  await expect(swapComposer).toBeVisible();

  // Multi-wallet fan-out panel expands and supports % of balance mode.
  await page.getByTestId("sol-multi-wallet-toggle").click();
  await expect(page.getByTestId("sol-multi-wallet-panel")).toBeVisible();
  await page.getByTestId("sol-fanout-mode-percent").click();
  await expect(page.getByTestId("sol-fanout-pct-50")).toBeVisible();

  // Bottom dock Balances tab shows confirmed Avg/Cost basis & uPnL + 1-click Sell 25% populates ticket.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-positions").click();
  }
  const bottomDock = page.getByTestId("trade-bottom-dock");
  await bottomDock.getByTestId("dock-tab-balances").click();
  await expect(page.getByTestId(`sol-cost-basis-${bonkMint}`)).toBeVisible();
  await expect(page.getByTestId(`sol-pnl-${bonkMint}`)).toContainText(
    "+$50.00",
  );
  await page.getByTestId(`sol-holding-sell-25-${bonkMint}`).click();
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  await expect(
    swapComposer.getByLabel("Pay amount", { exact: true }),
  ).toHaveValue("2500");

  // On-Chain Jupiter DCA engine + Min/Max price bounds directly inside Solana ticket.
  await ticket.getByRole("tab", { name: "DCA", exact: true }).click();
  const escrow = page.getByTestId("sol-dca-engine-onchain");
  await escrow.focus();
  await page.keyboard.press("Enter");
  await expect(escrow).toHaveAttribute("aria-pressed", "true");
  const note = page
    .getByTestId("solana-triggers-composer")
    .getByRole("status")
    .filter({ hasText: "Jupiter V1" });
  await expect(note).toBeVisible();
  if (isMobile) {
    expect((await escrow.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    expect(
      await note.evaluate(
        (el) =>
          el.scrollWidth <= el.clientWidth &&
          el.getBoundingClientRect().right <= window.innerWidth,
      ),
    ).toBe(true);
  }
  await expect(page.getByTestId("sol-dca-min-price")).toBeVisible();
  await expect(page.getByTestId("sol-dca-max-price")).toBeVisible();
  await expect(page.getByTestId("sol-trigger-custom-slippage")).toHaveCount(0);

  // Switch active chart to BONK (non-SOL SPL token) from Balances so PR 6G.2 tests SPL venue-adaptive layout.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-positions").click();
  }
  await page
    .getByTestId(`sol-holding-row-${bonkMint}`)
    .getByRole("button", { name: "BONK", exact: true })
    .click();

  // PR 6G.2: Venue-adaptive Solana Token panes (Audit | Swaps | Pools) & zero bogus perp API calls.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-flow").click();
  } else {
    await expect(page.getByTestId("right-dock-tab-orderflow")).toHaveAttribute(
      "aria-label",
      "Token",
    );
    await page.getByTestId("right-dock-tab-orderflow").click();
  }
  await expect(page.getByTestId("orderflow-tab-dom")).toHaveText("Audit");
  await expect(page.getByTestId("orderflow-tab-tape")).toHaveText("Swaps");
  await expect(page.getByTestId("orderflow-tab-composite")).toHaveText("Pools");
  await expect(page.getByTestId("orderflow-tab-options")).toHaveCount(0);
  await expect(page.getByTestId("solana-audit-pane")).toBeVisible();
  await expect(page.getByTestId("solana-audit-pane")).toContainText("99.5%");

  await page.getByTestId("orderflow-tab-tape").click();
  await expect(page.getByTestId("solana-swaps-tape")).toBeVisible();
  await expect(page.getByTestId("solana-swap-filter-buy")).toBeVisible();
  await page.getByTestId("solana-swap-filter-buy").click();

  await page.getByTestId("orderflow-tab-composite").click();
  const poolsList = page.getByTestId("solana-pools-list");
  await expect(poolsList).toBeVisible();
  await expect(poolsList).toContainText("RAYDIUM");
  await expect(poolsList).toContainText("METEORA");
  await page.getByTestId(`solana-pool-row-${poolSecondary}`).click();
  await expect(
    page.getByTestId(`solana-pool-row-${poolSecondary}`),
  ).toHaveClass(/is-selected/);

  // PR 6G.2: Desktop Scalper tabs adapt non-destructively (Audit/Swaps/Pools on Solana -> Orderbook/Tape/Market on HL).
  if (!isMobile) {
    await page.getByTestId("trade-template-trigger").click();
    await page.getByTestId("trade-template-btn-scalper").click();
    await expect(page.getByTestId("trade-dock-tab-orderbook")).toContainText(
      "Audit",
    );
    await expect(page.getByTestId("trade-dock-tab-tape")).toContainText(
      "Swaps",
    );
    await expect(page.getByTestId("trade-dock-tab-orderflow")).toContainText(
      "Pools",
    );
    const layoutBefore = await page.evaluate(() => {
      const raw = window.localStorage.getItem("fased.trade.workspaces.v2");
      if (!raw) return null;
      const store = JSON.parse(raw) as {
        activeId?: string;
        workspaces?: Array<{
          id: string;
          config?: { freeformLayout?: unknown };
        }>;
      };
      const ws = store.workspaces?.find((w) => w.id === store.activeId);
      return JSON.stringify(ws?.config?.freeformLayout ?? null);
    });

    // Switch back to Hyperliquid BTC -> perp tabs restore immediately without wiping saved layout.
    await page.getByTestId("trade-market-picker-btn").click();
    const mp = page.getByTestId("market-picker-popover");
    await mp.getByTestId("market-picker-venue-hyperliquid").click();
    await mp.locator('[data-symbol="BTC"]').first().click();
    await expect(page.getByTestId("trade-dock-tab-orderbook")).toContainText(
      "Orderbook",
    );
    await expect(page.getByTestId("trade-dock-tab-tape")).toContainText("Tape");
    await expect(page.getByTestId("trade-dock-tab-orderflow")).toContainText(
      "Market",
    );
    const layoutAfter = await page.evaluate(() => {
      const raw = window.localStorage.getItem("fased.trade.workspaces.v2");
      if (!raw) return null;
      const store = JSON.parse(raw) as {
        activeId?: string;
        workspaces?: Array<{
          id: string;
          config?: { freeformLayout?: unknown };
        }>;
      };
      const ws = store.workspaces?.find((w) => w.id === store.activeId);
      return JSON.stringify(ws?.config?.freeformLayout ?? null);
    });
    expect(layoutBefore).toBeTruthy();
    expect(layoutAfter).toBe(layoutBefore);
  }

  expect(bogusSolanaPerpCalls).toEqual([]);

  // Full-screen #data hub with all 5 clean sector tabs (accessed via top-nav More ▾ or direct route; no redundant top-bar icon in #trade).
  await page.goto(`${url}/#data/exchanges`);
  await expect(page).toHaveURL(/#data\/exchanges$/);
  const dataHub = page.getByTestId("data-apis-hub");
  await expect(dataHub).toBeVisible();
  for (const tabId of ["ai", "exchanges", "solana", "macro", "storage"]) {
    const tabBtn = dataHub.getByTestId(`data-hub-tab-${tabId}`);
    await tabBtn.click();
    await expect(tabBtn).toHaveAttribute("aria-selected", "true");
  }
  await expect(dataHub.getByTestId("data-storage-panel")).toBeVisible();

  expect(errors).toEqual([]);
});

test("PR 5C.2: Above-the-fold 7-tab Bottom Dock, Right Dock Strip, #trade/intel, Checkbox Popovers, Favorites + Keyboard Nav & Mobile Switcher", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(90000);
  page.setDefaultTimeout(12000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });

  await page.goto(`${url}/#trade`);

  // 1. Clean execution terminal header: Templates (with inline Reset layout), Add Pane, Workspace Bar toggle, Settings (no duplicate top-bar Reset or Strategies/Journal/Data clutter).
  await expect(page.getByTestId("trade-open-strategies-btn")).toHaveCount(0);
  await expect(page.getByTestId("trade-open-journal-btn")).toHaveCount(0);
  await expect(page.getByTestId("trade-data-apis-btn")).toHaveCount(0);
  await expect(page.getByTestId("trade-ws-bar-toggle")).toBeVisible();
  await expect(page.getByTestId("trade-reset-layout-btn")).toHaveCount(0);
  await expect(page.getByTestId("trade-tab-terminal")).toHaveCount(0);
  await expect(page.getByTestId("lab-tab-scripts")).toHaveCount(0);
  await expect(page.getByTestId("lab-tab-journal")).toHaveCount(0);
  await expect(page.getByTestId("trade-tab-pools")).toHaveCount(0);

  // 2. #trade/pools redirects to #wallets/solana; #trade/intel redirects to #news/calendar.
  await page.goto(`${url}/#trade/pools`);
  await expect(
    page.getByRole("heading", { name: "Wallets", exact: true, level: 1 }),
  ).toBeVisible();
  await expect(page.getByTestId("trade-market-strip")).toHaveCount(0);
  await page.goto(`${url}/#trade/intel`);
  await expect(page.getByTestId("news-calendar-full")).toBeVisible();
  await expect(page.getByTestId("cal-grid-view")).toBeVisible();

  await page.goto(`${url}/#trade`);
  if (isMobile) {
    // Mobile view switcher (<=768px): >= 40px touch targets, switches cleanly with 0px overflow.
    const switcher = page.getByTestId("trade-mobile-switcher");
    await expect(switcher).toBeVisible();
    for (const tabId of [
      "chart",
      "ticket",
      "positions",
      "flow",
      "more",
    ] as const) {
      const btn = page.getByTestId(`trade-mobile-tab-${tabId}`);
      await btn.click();
      const box = await btn.boundingBox();
      expect(box?.height ?? 0).toBeGreaterThanOrEqual(40);
      const overflow = await page.evaluate(
        () =>
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth,
      );
      expect(overflow).toBeLessThanOrEqual(0);
    }
    await page.getByTestId("trade-mobile-tab-chart").click();
  } else {
    // 3. Above-the-fold Bottom Dock framing & all 7 tabs on desktop.
    const dock = page.getByTestId("trade-bottom-dock");
    await expect(dock).toBeVisible();
    const dockBox = await dock.boundingBox();
    const vpHeight = page.viewportSize()?.height ?? 900;
    expect(dockBox).toBeTruthy();
    expect(dockBox!.y).toBeLessThan(vpHeight);

    for (const tab of [
      "positions",
      "orders",
      "triggers",
      "twap",
      "balances",
      "fills",
      "funding",
    ] as const) {
      const btn = dock.getByTestId(`dock-tab-${tab}`);
      await btn.click();
      await expect(btn).toHaveAttribute("aria-selected", "true");
    }

    // 4. Far-right vertical icon strip switches all 9 panels + collapse/expand works.
    for (const panel of [
      "watchlist",
      "orderflow",
      "alerts",
      "copilot",
      "objects",
      "intel",
      "studio",
      "settings",
      "trade",
    ] as const) {
      await page.getByTestId(`right-dock-tab-${panel}`).click();
      await expect(
        page.getByTestId(`trade-right-panel-${panel}`),
      ).toBeVisible();
    }
    await page.getByTestId("right-dock-collapse-btn").click();
    await expect(page.getByTestId("trade-right-panel-trade")).toHaveCount(0);
    await page.getByTestId("right-dock-collapse-btn").click();
    await expect(page.getByTestId("trade-right-panel-trade")).toBeVisible();

    // 5. Left 36px drawing rail lock/hide/clear & #mine-style checkbox popovers stay open on toggle.
    const tile1 = page.getByTestId("chart-tile-tile-1");
    await tile1.getByTestId("draw-lock-tile-1").click();
    await expect(tile1.getByTestId("draw-lock-tile-1")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await tile1.getByTestId("draw-hide-tile-1").click();
    await expect(tile1.getByTestId("draw-hide-tile-1")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await tile1.getByTestId("draw-lock-tile-1").click();
    await tile1.getByTestId("draw-hide-tile-1").click();

    await tile1.getByTestId("chart-indicators-btn-tile-1").click();
    const indMenu = tile1.getByTestId("chart-indicators-menu-tile-1");
    await expect(indMenu).toBeVisible();
    const indBoxes = indMenu.locator('[role="menuitemcheckbox"]');
    await indBoxes.nth(0).click();
    await indBoxes.nth(1).click();
    await expect(indMenu).toBeVisible();
    await expect(
      tile1.getByTestId("chart-indicators-btn-tile-1"),
    ).toContainText("2");
    await tile1.getByTestId("draw-clear-menu-tile-1").click();
    await page.getByTestId("chart-clear-indicators-tile-1").click();

    // 6. Market Picker Favorites star + ArrowDown/Enter keyboard nav.
    await page.getByTestId("trade-market-picker-btn").click();
    const picker = page.getByTestId("market-picker-popover");
    await expect(picker).toBeVisible();
    const firstFavBtn = picker.locator("[data-testid^='market-fav-']").first();
    await firstFavBtn.click();
    await expect(firstFavBtn).toHaveAttribute("aria-pressed", "true");
    await picker.getByTestId("market-picker-favorites-tab").click();
    await expect(
      picker.locator(".trd-hl-row, .trd-market-row").first(),
    ).toBeVisible();
    const searchInput = picker.locator('input[type="search"]');
    await searchInput.focus();
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    await expect(picker).toHaveCount(0);
  }

  expect(errors).toEqual([]);
});

test("PR 5C.3: Smooth Drawing Engine, Live Indicators & Settings, Scales, DOM Vertical Ladder, Composite Flow, Replay v2 & Freeform v2 Popout", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(150000);
  page.setDefaultTimeout(12000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });

  await page.goto(`${url}/#trade`);
  const tile1 = page.getByTestId("chart-tile-tile-1");
  await expect(tile1).toBeVisible();

  const overflow = await page.evaluate(
    () =>
      document.documentElement.scrollWidth -
      document.documentElement.clientWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);

  // Left rail grouped Shapes bucket (Rectangle default) + Stay-in-drawing-mode pin toggle
  const shapesBucketBtn = tile1.getByTestId("draw-bucket-shapes-tile-1");
  await expect(shapesBucketBtn).toBeVisible();
  await shapesBucketBtn.click();
  await expect(shapesBucketBtn).toHaveAttribute("aria-pressed", "true");
  const stayBtn = tile1.getByTestId("draw-stay-tile-1");
  await expect(stayBtn).toBeVisible();
  await stayBtn.click();
  await expect(stayBtn).toHaveAttribute("aria-pressed", "true");
  await stayBtn.click();
  await tile1.getByTestId("draw-tool-none-tile-1").click();

  // PR 6L.2: Grouped flyouts, ★ Favorites floating mini-bar, Weak/Strong Magnet, XABCD multi-point, Stamp & Eraser
  if (!isMobile) {
    await tile1.getByTestId("draw-bucket-menu-patterns-tile-1").click();
    await expect(page.getByTestId("draw-tool-xabcd-tile-1")).toBeVisible();
    await page.getByTestId("draw-fav-star-xabcd-tile-1").click();
    await expect(tile1.getByTestId("draw-favorites-bar-tile-1")).toBeVisible();
    await page.getByTestId("draw-tool-xabcd-tile-1").click();
    const chartHost6l2 = tile1.locator(".trade-chart-host");
    await chartHost6l2.click({ position: { x: 80, y: 150 } });
    await chartHost6l2.click({ position: { x: 110, y: 100 } });
    await chartHost6l2.click({ position: { x: 140, y: 135 } });
    await chartHost6l2.click({ position: { x: 170, y: 110 } });
    await chartHost6l2.click({ position: { x: 200, y: 145 } });
    await expect(tile1.locator(".trade-ohlc-strip")).toContainText("1 overlay");
    await expect(
      tile1.getByTestId("chart-selected-drawing-bar-tile-1"),
    ).toContainText("XABCD");

    // Stamp placement + stamp swap
    await tile1.getByTestId("draw-bucket-menu-annotations-tile-1").click();
    await page.getByTestId("draw-stamp-bull-tile-1").click();
    await chartHost6l2.click({ position: { x: 230, y: 120 } });
    await expect(tile1.locator(".trade-ohlc-strip")).toContainText(
      "2 overlays",
    );

    // Magnet Weak -> Strong -> Off flyout + Hide menu + Clear
    await tile1.getByTestId("draw-magnet-menu-tile-1").click();
    await page.getByTestId("draw-magnet-strong-tile-1").click();
    await expect(tile1.getByTestId("draw-magnet-tile-1")).toContainText("S");
    await tile1.getByTestId("draw-magnet-menu-tile-1").click();
    await page.getByTestId("draw-magnet-off-tile-1").click();

    await tile1.getByTestId("draw-hide-menu-tile-1").click();
    await expect(page.getByTestId("draw-hide-indicators-tile-1")).toBeVisible();
    await page.keyboard.press("Escape");

    await tile1.getByTestId("draw-favorites-close-tile-1").click();
    await expect(tile1.getByTestId("draw-favorites-bar-tile-1")).toHaveCount(0);
    await tile1.getByTestId("chart-clear-drawings-tile-1").click();
  }

  if (!isMobile) {
    // 1. Dedicated Chart Bottom Footer Bar below chart stage (range presets + live clock + % | log | auto | inv) + subtle monochrome live watermark + bar countdown
    await expect(
      tile1.getByTestId("chart-watermark-brand-tile-1"),
    ).toBeVisible();
    await expect(tile1.getByTestId("chart-bar-countdown-tile-1")).toHaveText(
      /\d+:\d{2}|\d+d \d{2}h/,
    );
    const chartFooter = tile1.getByTestId("chart-footer-tile-1");
    await expect(chartFooter).toBeVisible();
    const stageBox = await tile1.locator(".trade-tile-stage").boundingBox();
    const footerBox = await chartFooter.boundingBox();
    expect(stageBox).not.toBeNull();
    expect(footerBox).not.toBeNull();
    expect(footerBox!.y).toBeGreaterThanOrEqual(
      stageBox!.y + stageBox!.height - 2,
    );
    await expect(tile1.getByTestId("chart-footer-clock-tile-1")).toHaveText(
      /\d{2}:\d{2}:\d{2} \(UTC/,
    );
    await tile1.getByTestId("chart-range-preset-1m-tile-1").click();
    await tile1.getByTestId("chart-range-preset-all-tile-1").click();
    for (const scaleKey of ["log", "pct", "inv"] as const) {
      const btn = tile1.getByTestId(`chart-scale-${scaleKey}-tile-1`);
      await expect(btn).toBeVisible();
      await btn.click();
      await expect(btn).toHaveAttribute("aria-pressed", "true");
    }
    await tile1.getByTestId("chart-scale-inv-tile-1").click();
    await tile1.getByTestId("chart-scale-pct-tile-1").click();

    // 1b. 6-Tab ChartSettingsModal: Symbol, Status, Scales, Canvas Watermark, Trading Buy/Sell & Style Presets
    await tile1.getByTestId("chart-settings-btn-tile-1").click();
    const csm = page.getByTestId("chart-settings-modal-tile-1");
    await expect(csm).toBeVisible();
    for (const tabId of [
      "symbol",
      "status",
      "scales",
      "canvas",
      "trading",
      "events",
    ] as const) {
      await csm.getByTestId(`chart-settings-tab-${tabId}`).click();
    }
    await csm.getByTestId("chart-settings-tab-canvas").click();
    await csm.getByTestId("csm-watermark-mode").selectOption("off");
    await expect(tile1.getByTestId("chart-watermark-brand-tile-1")).toHaveCount(
      0,
    );
    await csm.getByTestId("csm-watermark-mode").selectOption("both");
    await expect(
      tile1.getByTestId("chart-watermark-brand-tile-1"),
    ).toBeVisible();
    await expect(
      tile1.getByTestId("chart-watermark-symbol-tile-1"),
    ).toBeVisible();

    await csm.getByTestId("chart-settings-tab-trading").click();
    await csm.getByTestId("csm-buy-sell-btns").check();
    await expect(tile1.getByTestId("chart-quick-buy-tile-1")).toBeVisible();
    await expect(tile1.getByTestId("chart-quick-sell-tile-1")).toBeVisible();

    await csm.getByTestId("csm-preset-trigger").click();
    await csm.getByTestId("csm-preset-monochrome-pro").click();
    await csm.getByTestId("csm-preset-trigger").click();
    await csm.getByTestId("csm-preset-reset").click();
    await csm.getByTestId("csm-apply-btn").click();
    await expect(csm).toHaveCount(0);
    await expect(
      tile1.getByTestId("chart-watermark-brand-tile-1"),
    ).toBeVisible();

    // 1c. PR 6L.3 Branded 2x Retina Snapshot & Share Popover (Hide positions / PnL, Download PNG, Save to Journal Idea)
    await tile1.getByTestId("chart-screenshot-tile-1").click();
    const snapMenu = tile1.getByTestId("chart-snapshot-menu-tile-1");
    await expect(snapMenu).toBeVisible();
    await expect(
      snapMenu.getByTestId("chart-snapshot-copy-tile-1"),
    ).toBeVisible();
    await expect(
      snapMenu.getByTestId("chart-snapshot-brand-tile-1"),
    ).toBeChecked();
    await expect(
      snapMenu.getByTestId("chart-snapshot-header-tile-1"),
    ).toBeChecked();
    await snapMenu.getByTestId("chart-snapshot-hide-pnl-tile-1").check();
    await expect(
      snapMenu.getByTestId("chart-snapshot-hide-pnl-tile-1"),
    ).toBeChecked();

    const [pngDownload] = await Promise.all([
      page.waitForEvent("download"),
      snapMenu.getByTestId("chart-snapshot-download-tile-1").click(),
    ]);
    expect(pngDownload.suggestedFilename()).toMatch(/^fased-.*\.png$/i);

    await tile1.getByTestId("chart-screenshot-tile-1").click();
    await expect(snapMenu).toBeVisible();
    const [ideaResp] = await Promise.all([
      page.waitForResponse(
        (r) =>
          r.url().includes("/api/v1/desk/ideas") &&
          r.request().method() === "PUT",
      ),
      snapMenu.getByTestId("chart-snapshot-journal-tile-1").click(),
    ]);
    expect(ideaResp.status()).toBe(200);
    const savedIdea = (await ideaResp.json()) as {
      id?: string;
      screenshots?: string[];
    };
    expect(savedIdea.id).toBeTruthy();
    expect(savedIdea.screenshots?.[0]).toMatch(/^data:image\//);

    // 2. Series style swap (Line -> Candles)
    await tile1.getByRole("button", { name: "Style", exact: true }).click();
    await tile1.getByTestId("chart-series-style-line-tile-1").click();
    await tile1.getByRole("button", { name: "Style", exact: true }).click();
    await tile1.getByTestId("chart-series-style-candles-tile-1").click();

    // 3. Inline Indicator Settings popover on canvas legend
    await tile1.getByTestId("chart-indicators-btn-tile-1").click();
    const indMenu = tile1.getByTestId("chart-indicators-menu-tile-1");
    await expect(indMenu).toBeVisible();
    await indMenu.locator('[role="menuitemcheckbox"]').first().click();
    await page.keyboard.press("Escape");
    const legend = tile1.getByTestId("chart-indicator-legend-tile-1");
    await expect(legend).toBeVisible();
    await legend.locator("[data-testid^='ind-edit-']").first().click();
    await expect(tile1.getByTestId("chart-ind-settings-tile-1")).toBeVisible();
    await tile1.getByTestId("draw-clear-menu-tile-1").click();
    await page.getByTestId("chart-clear-indicators-tile-1").click();

    // 4. Vertical DOM Ladder + Tape + Composite in OrderflowPane (heatmap lives on chart)
    await page.getByTestId("right-dock-tab-orderflow").click();
    const orderflowPanel = page.getByTestId("trade-right-panel-orderflow");
    await expect(orderflowPanel).toBeVisible();
    await orderflowPanel.getByTestId("orderflow-tab-dom").click();
    await expect(
      orderflowPanel.getByTestId("dom-vertical-ladder"),
    ).toBeVisible();
    await expect(
      orderflowPanel.getByTestId("orderflow-tab-heatmap"),
    ).toHaveCount(0);
    await orderflowPanel.getByTestId("orderflow-tab-tape").click();
    await expect(orderflowPanel.getByTestId("tape-trades-liqs")).toBeVisible();
    await expect(
      orderflowPanel.getByTestId("orderflow-tab-options"),
    ).toHaveCount(0);
    await orderflowPanel.getByTestId("orderflow-tab-composite").click();
    await expect(
      orderflowPanel.getByTestId("orderflow-flow-pane"),
    ).toBeVisible();

    // 4b. PR 5G.4 — Dock account stats + CSV export + Object Tree layers + Watchlist sort + Clearable alert input
    await expect(page.getByTestId("dock-account-stats")).toBeVisible();
    await expect(page.getByTestId("dock-export-csv-btn")).toBeVisible();

    await page.getByTestId("right-dock-tab-watchlist").click();
    const wlSortBtn = page.getByTestId("watchlist-sort-symbol");
    await expect(wlSortBtn).toBeVisible();
    await wlSortBtn.click();
    await wlSortBtn.click();
    await wlSortBtn.click();

    await page.getByTestId("right-dock-tab-objects").click();
    await expect(page.getByTestId("objects-layers-list")).toBeVisible();
    const vpLayerBtn = page.getByTestId("objects-layer-volumeProfile");
    await expect(vpLayerBtn).toBeVisible();
    await vpLayerBtn.click();
    await vpLayerBtn.click();

    await page.getByTestId("right-dock-tab-alerts").click();
    const alertInput = page
      .getByTestId("right-panel-alerts")
      .locator('input[type="number"]')
      .first();
    await expect(alertInput).toBeVisible();
    await alertInput.fill("");
    await expect(alertInput).toHaveValue("");

    await page.getByTestId("right-dock-tab-trade").click();
    await expect(page.getByTestId("trade-ticket-summary")).toBeVisible();

    // 5. Bar Replay v2 (+5, 10x speed, Limit trigger input)
    const replayBtn = tile1.getByTestId("chart-replay-btn-tile-1");
    if (await replayBtn.isEnabled()) {
      await replayBtn.click();
      const replayBar = tile1.getByTestId("chart-replay-bar-tile-1");
      await expect(replayBar).toBeVisible();
      await replayBar.getByTestId("chart-replay-step5-tile-1").click();
      await replayBar.getByRole("button", { name: "10x", exact: true }).click();
      await replayBar.getByRole("button", { name: "Lmt", exact: true }).click();
      await expect(
        replayBar.getByTestId("chart-replay-price-tile-1"),
      ).toBeVisible();
      await replayBar.getByTestId("chart-replay-exit-tile-1").click();
    }

    // 6. Freeform v2 + Per-Pane Add Tab / Add Chart & Chromeless Popout Shell
    await page.getByTestId("trade-template-trigger").click();
    await page.getByTestId("trade-template-btn-scalper").click();
    const dock = page.getByTestId("trade-freeform-dock");
    await expect(dock).toBeVisible();
    const chartGroup = dock.locator("[data-pane-group]").first();
    await chartGroup.hover();
    const addTabBtn = chartGroup.getByTestId("trade-freeform-add-tab");
    await expect(addTabBtn).toBeVisible();
    await addTabBtn.click();
    const addChartBtn = page.getByTestId("trade-freeform-add-chart");
    await expect(addChartBtn).toBeVisible();
    await addChartBtn.click();

    // Chromeless popout URL omits top bar & bottom status bar
    await page.goto(`${url}/#trade?ws=default&popout=orderflow`);
    await expect(page.getByTestId("trade-popout-orderflow")).toBeVisible();
    await expect(page.locator(".shell-footer")).toHaveCount(0);
  }

  expect(errors).toEqual([]);
});

test("PR 5H.3 Lighter live trade parity: primary venue, Testnet (300) badge, live dock & journal source", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(90_000);
  page.setDefaultTimeout(12_000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });

  await mockReadyRisk(page);
  const lighterAcct = {
    id: "ltr-e2e-testnet",
    name: "Lighter Testnet Alpha",
    venue: "lighter",
    accountType: "lighter_api",
    network: "testnet",
    mainAddress: "0x1111111111111111111111111111111111111111",
    lighterAccountIndex: 141,
    lighterApiKeyIndex: 3,
    lighterPublicKeyHex: "0x" + "ab".repeat(40),
    lighterKeyRegistered: true,
    lighterNextNonce: 42,
    custodyV2Managed: true,
    balanceFetchedAt: Date.now(),
    accountValueUsd: 12500.5,
    withdrawableUsd: 9800.25,
    marginUsedUsd: 2700.25,
    totalNtlPosUsd: 13500,
    policy: {
      approvalMode: "manual_review",
      maxOrderUsd: 1000,
      maxDailyVolumeUsd: 10000,
      maxDailyLossUsd: 2000,
      maxLeverage: 20,
      allowTasks: true,
      allowAgents: false,
      frozen: false,
    },
    createdAt: "2026-12-11T00:00:00Z",
    updatedAt: "2026-12-11T00:00:00Z",
  };

  await page.route("**/api/v1/wallets/venues", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ accounts: [lighterAcct] }),
      });
      return;
    }
    await route.continue();
  });

  await page.route("**/api/v1/trade/accounts", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        accounts: [
          {
            id: "paper",
            label: "Paper",
            kind: "paper",
            executionMode: "paper",
          },
          {
            id: "venue:ltr-e2e-testnet",
            label: "Lighter Testnet Alpha",
            kind: "exchange",
            cluster: "testnet",
            executionMode: "live",
            address: lighterAcct.mainAddress,
            venue: "lighter",
          },
        ],
      }),
    });
  });

  await page.route(
    "**/api/v1/wallets/venues/ltr-e2e-testnet/balance*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ account: lighterAcct }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ltr-e2e-testnet/positions*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          positions: [
            {
              venue: "lighter",
              symbol: "BTC",
              side: "long",
              quantity: 0.25,
              entryPrice: 90000,
              markPrice: 91200,
              unrealizedPnl: 300,
              leverage: 10,
              marginMode: "cross",
              liquidationPrice: 78500,
              marginUsed: 2250,
            },
          ],
          accountValueUsd: 12500.5,
          withdrawableUsd: 9800.25,
          marginUsedUsd: 2700.25,
        }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ltr-e2e-testnet/orders*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          orders: [
            {
              orderId: "lt-ord-77",
              venue: "lighter",
              symbol: "BTC",
              side: "buy",
              orderType: "limit",
              price: 88000,
              quantity: 0.1,
              timeInForce: "Gtc",
              reduceOnly: false,
            },
          ],
        }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ltr-e2e-testnet/spot-balances*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          balances: [{ coin: "ETH", total: "1.5", hold: "0" }],
        }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ltr-e2e-testnet/fills*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          fills: [
            {
              coin: "BTC",
              side: "B",
              dir: "Open Long",
              px: "90000",
              sz: "0.25",
              fee: "0.00",
              closedPnl: "0",
              time: Date.now() - 60_000,
              crossed: true,
            },
          ],
        }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ltr-e2e-testnet/funding*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ funding: [] }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ltr-e2e-testnet/twap/states*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ states: [] }),
      });
    },
  );

  await page.route(
    "**/api/v1/market/instruments?venue=lighter*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          venue: "lighter_testnet",
          instruments: [
            {
              venue: "lighter",
              symbol: "BTC",
              base: "BTC",
              quote: "USDC",
              marketType: "perp",
              category: "crypto",
              markPrice: 91200,
              change24hPct: 2.45,
              volume24hUsd: 420_000_000,
              openInterestUsd: 180_000_000,
              fundingRate8h: 0.0001,
              maxLeverage: 50,
              szDecimals: 4,
              isSpot: false,
            },
            {
              venue: "lighter",
              symbol: "ETH/USDC",
              base: "ETH",
              quote: "USDC",
              marketType: "spot",
              category: "spot",
              markPrice: 3200,
              change24hPct: 1.15,
              volume24hUsd: 18_500_000,
              maxLeverage: 1,
              szDecimals: 4,
              isSpot: true,
            },
          ],
        }),
      });
    },
  );

  await page.goto(`${url}/#trade`);
  await expect(page.getByTestId("trade-market-picker-btn")).toBeVisible();

  // 1. Open Market Picker -> Lighter is a primary trading venue with zero Read-only badge.
  await page.getByTestId("trade-market-picker-btn").click();
  const picker = page.getByTestId("market-picker-popover");
  await expect(picker).toBeVisible();
  await expect(picker.getByTestId("market-picker-venue-lighter")).toBeVisible();
  await picker.getByTestId("market-picker-venue-lighter").click();
  await expect(picker).not.toContainText("Read-only");
  await expect(picker).toContainText("BTC");
  await picker.locator('[data-symbol="BTC"]').first().click();
  await expect(page.getByTestId("trade-market-picker-btn")).toHaveAttribute(
    "data-symbol",
    "BTC",
  );

  // 2. Select mocked Lighter Testnet API account -> Testnet (300) badge + live ticket & dock populate.
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const acctTrigger = page.getByLabel("Account", { exact: true }).first();
  await expect(acctTrigger).toBeVisible();
  await acctTrigger.click();
  await page
    .locator(".wt-account-popover button", { hasText: "Lighter Testnet Alpha" })
    .click();

  await expect(page.getByTestId("trade-lighter-testnet-pill")).toContainText(
    "Market · Testnet",
  );
  await expect(page.getByTestId("trade-lighter-register-bar")).toHaveCount(0);
  await checkWalletOrderLimit(page);
  await expect(
    page
      .getByTestId("trade-perp-controls")
      .getByRole("button", { name: "Isolated" }),
  ).toHaveAttribute("aria-pressed", "true");

  if (!isMobile) {
    const dock = page.getByTestId("trade-bottom-dock");
    await expect(dock).toContainText("BTC");
    await expect(dock).toContainText("0.25");
    await dock.getByTestId("dock-tab-orders").click();
    await expect(dock).toContainText("88000.00");
    await dock.getByTestId("dock-tab-balances").click();
    await expect(dock.getByTestId("hl-perp-usdc-balance")).toContainText(
      "Lighter Perp (Testnet)",
    );
    await expect(dock.getByTestId("hl-spot-balance-ETH")).toContainText(
      "Lighter Spot",
    );
    await dock.getByTestId("dock-tab-fills").click();
    await expect(dock).toContainText("Lighter");
  }

  // 3. Journal Source filter includes Lighter.
  await page.goto(`${url}/#journal`);
  const sourceFilter = page.getByTestId("journal-source-filter");
  await expect(sourceFilter).toBeVisible();
  await sourceFilter.selectOption("lighter");
  await expect(sourceFilter).toHaveValue("lighter");

  await page.goto(`${url}/#tasks`);
  await page.getByRole("button", { name: "New Task", exact: true }).click();
  const draft = page.getByRole("dialog", { name: "New Task" });
  await draft
    .getByRole("combobox", { name: "Category" })
    .selectOption({ label: "Trading" });
  await draft
    .getByRole("combobox", { name: "Mode" })
    .selectOption("standalone");
  const wallet = draft.getByRole("combobox", { name: "Wallet" });
  await wallet.selectOption("@venue:ltr-e2e-testnet");
  await expect(wallet.locator("option:checked")).toHaveText(
    "Lighter Testnet Alpha · testnet",
    { timeout: 3500 },
  );

  expect(errors).toEqual([]);
});

test("PR 6A: top-bar Portfolio pill, Order History dock tab, and per-wallet Mainnet live activation", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(90_000);
  page.setDefaultTimeout(12_000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });

  const hlMainAcct = {
    id: "ven_hl_main6a",
    name: "HL Mainnet Desk",
    accountType: "hyperliquid_api",
    venue: "hyperliquid",
    network: "mainnet",
    mainAddress: "0x1111111111111111111111111111111111111111",
    agentAddress: "0x2222222222222222222222222222222222222222",
    agentApproved: true,
    hasCredentials: true,
    custodyV2Managed: true,
    withdrawalsEnabled: false,
    accountValueUsd: 1250.5,
    balanceFetchedAt: Date.now(),
    withdrawableUsd: 1100.0,
    openPositions: 1,
    openOrders: 1,
    policy: {
      approvalMode: "bounded_auto",
      maxOrderUsd: 500,
      maxDailyVolumeUsd: 2500,
      maxDailyLossUsd: 500,
      maxLeverage: 10,
      marginMode: "isolated",
      allowTasks: true,
      allowAgents: false,
      frozen: false,
      liveTradingEnabled: false,
    },
    createdAt: 1700000000,
    updatedAt: 1700000000,
  };

  await page.route("**/api/v1/wallets/venues", async (route) => {
    if (route.request().method() !== "GET") {
      await route.continue();
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ accounts: [hlMainAcct] }),
    });
  });

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/balance*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ account: hlMainAcct }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/spot-balances*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ balances: [] }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/subaccounts*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ subAccounts: [] }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/fills*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ fills: [], count: 0 }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/funding*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ funding: [], count: 0 }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/portfolio*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ periods: [], count: 0 }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/twap/*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ fills: [], twaps: [], count: 0 }),
      });
    },
  );

  await page.route("**/api/v1/trade/accounts", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        accounts: [
          {
            id: "paper",
            label: "Paper",
            kind: "paper",
            venue: "paper",
            executionMode: "paper",
            equityUsd: 10000,
            cashUsd: 10000,
          },
          {
            id: "venue:ven_hl_main6a",
            label: "HL Mainnet Desk",
            kind: "exchange",
            venue: "hyperliquid",
            cluster: "mainnet",
            executionMode: "live",
            address: hlMainAcct.mainAddress,
          },
        ],
      }),
    });
  });

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/positions*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          positions: [
            {
              venue: "hyperliquid",
              symbol: "ETH",
              side: "buy",
              quantity: 0.5,
              entryPrice: 3100,
              markPrice: 3180,
              unrealizedPnl: 40,
              leverage: 5,
              marginMode: "cross",
            },
          ],
          count: 1,
        }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/orders*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          orders: [
            {
              venue: "hyperliquid",
              orderId: "77001",
              symbol: "BTC",
              side: "buy",
              orderType: "limit",
              price: 60000,
              quantity: 0.01,
              status: "open",
            },
          ],
          count: 1,
        }),
      });
    },
  );

  await page.route(
    "**/api/v1/wallets/venues/ven_hl_main6a/order-history*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          orders: [
            {
              oid: 77099,
              coin: "BTC",
              side: "B",
              limitPx: "61250",
              sz: "0",
              origSz: "0.02",
              timestamp: 1700000100000,
              statusTimestamp: 1700000200000,
              status: "filled",
              orderType: "Limit",
              tif: "Gtc",
            },
            {
              oid: 77098,
              coin: "ETH",
              side: "A",
              limitPx: "3400",
              sz: "0.5",
              origSz: "0.5",
              timestamp: 1700000050000,
              statusTimestamp: 1700000090000,
              status: "canceled",
              orderType: "Limit",
              tif: "Alo",
            },
          ],
          count: 2,
        }),
      });
    },
  );

  await page.goto(`${url}/#trade`);
  await expect(page.getByTestId("trade-market-picker-btn")).toBeVisible();

  // 1. Global Top-Bar Portfolio Pill aggregates live equity & positions across wallets.
  const pill = page.getByTestId("trade-portfolio-pill");
  await expect(pill).toBeVisible();
  await expect(pill).toContainText("$1,250.50");
  await expect(page.getByTestId("shell-wallet-pos-badge")).toContainText(
    "1 Pos",
  );
  await pill.click();
  const popover = page.getByTestId("trade-portfolio-popover");
  await expect(popover).toBeVisible();
  await expect(popover).toContainText("HL Mainnet Desk");
  await expect(popover).toContainText("Paper");
  await expect(popover.getByTestId("shell-wallet-open-wallets")).toBeVisible();
  // A position opens its chart without changing the selected execution account.
  await popover.getByTestId("portfolio-pos-row-0").click();
  await expect(popover).toHaveCount(0);
  await expect(page.getByTestId("trade-market-picker-btn")).toHaveAttribute(
    "data-symbol",
    "ETH",
  );

  // 2. Per-wallet Enable Live bar appears directly in #trade (not Settings -> Security).
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const ticket = page.getByTestId("trade-ticket-pane");
  const account = ticket.getByRole("button", { name: "Account", exact: true });
  await expect(account).toContainText("Paper");
  await account.click();
  await ticket.getByRole("button", { name: /HL Mainnet Desk/ }).click();
  await expect(page.getByTestId("trade-enable-wallet-live-bar")).toBeVisible();
  await expect(page.getByTestId("trade-enable-wallet-live-btn")).toBeVisible();

  // 3. Order History dock tab displays live filled & cancelled historical orders.
  if (!isMobile) {
    const dock = page.getByTestId("trade-bottom-dock");
    await dock.getByTestId("dock-tab-history").click();
    const histTable = dock.getByTestId("dock-order-history-table");
    await expect(histTable).toBeVisible();
    await expect(histTable).toContainText("BTC");
    await expect(histTable).toContainText("Filled");
    await expect(histTable).toContainText("ETH");
    await expect(histTable).toContainText("Cancelled");
  }

  // 4. Per-wallet Live Trading card lives in #wallets/api (not global Settings -> Security).
  await page.goto(`${url}/#wallets/api`);
  // Only the mocked Mainnet owner gets bridge controls. Never submit.
  await page.getByTestId("hl-arb-deposit-withdraw-btn").click();
  await expect(page.getByTestId("hl-funding-form")).toBeVisible();
  await page.getByTestId("hl-fund-tab-withdraw").click();
  const withdrawDest = page.getByTestId("hl-withdraw-dest-input");
  await expect(withdrawDest).toHaveAttribute("readonly", "");
  await expect(withdrawDest).toHaveValue(
    "0x1111111111111111111111111111111111111111",
  );
  await page.getByTestId("hl-withdraw-custom-dest-toggle").check();
  await expect(withdrawDest).not.toHaveAttribute("readonly", "");
  await page.getByRole("button", { name: "Close", exact: true }).click();
  await expect(page.getByTestId("hl-funding-form")).toBeHidden();

  if (isMobile) {
    await page.getByRole("tab", { name: "Limits & Safety" }).click();
  }
  await expect(page.getByTestId("venue-live-trading-card")).toBeVisible();
  await expect(page.getByTestId("venue-live-trading-toggle-btn")).toContainText(
    "Enable Live",
  );

  // 5. Settings -> Security no longer exposes the global Live Mainnet toggle card.
  await page.goto(`${url}/#settings/security`);
  await expect(page.getByTestId("mainnet-live-settings-card")).toHaveCount(0);

  expect(errors).toEqual([]);
});

test("Order Ticket v2 + Execution Edge: segmented sliders, Risk Position Sizer, Chase Limit, Iceberg & Multi-TP Auto-Breakeven (PR 6B)", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(90000);
  page.setDefaultTimeout(12000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });

  await page.goto(`${url}/#trade`);
  if (isMobile) {
    await page.getByTestId("trade-mobile-tab-ticket").click();
  }
  const ticket = page.getByTestId("trade-ticket-pane");
  await expect(ticket).toBeVisible();

  // 1. Segmented dot sliders + editable % and x boxes for Size and Leverage.
  await expect(ticket.getByTestId("trade-size-slider")).toBeVisible();
  const sizePctInput = ticket.getByTestId("trade-size-pct-input");
  await expect(sizePctInput).toBeVisible();
  await sizePctInput.fill("25");
  await sizePctInput.blur();
  await expect(ticket.getByTestId("trade-qty-base-input")).not.toHaveValue("0");

  await expect(ticket.getByTestId("trade-leverage-slider")).toBeVisible();
  const levInput = ticket.getByTestId("trade-leverage-input");
  await expect(levInput).toBeVisible();
  await levInput.fill("10");
  await levInput.blur();
  await expect(levInput).toHaveValue("10");

  // 2. Risk-% Position Sizer modal computes exact size & applies to ticket cleanly.
  await ticket.getByTestId("trade-risk-calc-btn").click();
  const sizerModal = page.getByTestId("risk-position-sizer-modal");
  await expect(sizerModal).toBeVisible();
  await sizerModal.getByTestId("sizer-equity-input").fill("10000");
  await sizerModal.getByTestId("sizer-risk-pct-input").fill("2");
  await sizerModal.getByTestId("sizer-entry-input").fill("100");
  await sizerModal.getByTestId("sizer-sl-input").fill("95");
  await sizerModal.getByTestId("sizer-tp-input").fill("115");
  await expect(sizerModal.getByTestId("sizer-result-qty")).toContainText("40");
  await sizerModal.getByTestId("sizer-apply-btn").click();
  await expect(sizerModal).toHaveCount(0);
  await expect(ticket.getByTestId("trade-qty-base-input")).toHaveValue("40");
  await expect(ticket.getByTestId("trade-sl-input")).toHaveValue("95");

  // 3. Multi-TP + Auto-Breakeven on TP1 + Trail % composer & Paper submission.
  await ticket.getByTestId("trade-add-multi-tp-btn").click();
  await expect(ticket.getByTestId("trade-multitp-list")).toBeVisible();
  await ticket.getByTestId("trade-tp-leg-price-1").fill("105000");
  await ticket.getByTestId("trade-tp-leg-pct-1").fill("50");
  await ticket.getByTestId("trade-tp-leg-price-2").fill("110000");
  await ticket.getByTestId("trade-tp-leg-pct-2").fill("50");
  await ticket.getByTestId("trade-breakeven-tp1-toggle").check();
  await ticket.getByTestId("trade-sl-input").fill("80000");
  await ticket.getByTestId("trade-qty-base-input").fill("0.05");
  const multiTpRes = page.waitForResponse(
    (r) =>
      r.url().includes("/api/v1/trade/orders") &&
      r.request().method() === "POST",
  );
  await ticket.getByTestId("trade-submit-buy-btn").click();
  expect((await multiTpRes).status()).toBe(200);

  // 4. Chase Limit & Iceberg pro order types in More menu submit cleanly on Paper.
  await ticket.getByTestId("order-type-more-btn").click();
  await ticket
    .getByTestId("order-type-more-menu")
    .getByRole("menuitem", { name: /^Chase Limit$/ })
    .click();
  await expect(ticket.getByTestId("trade-chase-fields")).toBeVisible();
  await ticket.getByTestId("trade-chase-offset-input").fill("2");
  await ticket.getByTestId("trade-qty-base-input").fill("0.02");
  const chaseRes = page.waitForResponse(
    (r) =>
      r.url().includes("/api/v1/trade/orders") &&
      r.request().method() === "POST",
  );
  await ticket.getByTestId("trade-submit-buy-btn").click();
  expect((await chaseRes).status()).toBe(200);

  await ticket.getByTestId("order-type-more-btn").click();
  await ticket
    .getByTestId("order-type-more-menu")
    .getByRole("menuitem", { name: /^Iceberg$/ })
    .click();
  await expect(ticket.getByTestId("trade-iceberg-fields")).toBeVisible();
  await ticket.getByTestId("trade-iceberg-slices-input").fill("4");
  await ticket.getByTestId("trade-qty-base-input").fill("0.04");
  const iceRes = page.waitForResponse(
    (r) =>
      r.url().includes("/api/v1/trade/orders") &&
      r.request().method() === "POST",
  );
  await ticket.getByTestId("trade-submit-buy-btn").click();
  expect((await iceRes).status()).toBe(200);

  // Verify zero horizontal overflow on desktop & mobile viewports.
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow).toBeLessThanOrEqual(1);
  expect(errors).toEqual([]);
});

test("PR 6D: modular 18-column terminal templates, split Orderbook/Tape/Predictions, News bridge panes & chart overlay controls", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(90000);
  page.setDefaultTimeout(12000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });

  await page.goto(`${url}/#trade`);
  const tile1 = page.getByTestId("chart-tile-tile-1");
  await expect(tile1).toBeVisible();

  // 1. Granular Chart Overlay Controls in Layers popover + reload persistence.
  await tile1.getByTestId("chart-layers-btn-tile-1").click();
  const layersMenu = tile1.getByTestId("chart-layers-menu-tile-1");
  await expect(layersMenu).toBeVisible();
  await layersMenu.getByTestId("chart-layers-positions-tile-1").click();
  await layersMenu.getByTestId("chart-layers-closed-tile-1").click();
  await layersMenu.getByTestId("chart-layers-smc-tile-1").click();
  await layersMenu.getByTestId("chart-layers-news-breaking-tile-1").click();
  await layersMenu.getByTestId("chart-layers-calendar-tile-1").click();
  await layersMenu.getByTestId("chart-layers-cal-high-tile-1").click();
  await page.keyboard.press("Escape");

  await page.reload();
  const tile1After = page.getByTestId("chart-tile-tile-1");
  await expect(tile1After).toBeVisible();
  await tile1After.getByTestId("chart-layers-btn-tile-1").click();
  const layersAfter = tile1After.getByTestId("chart-layers-menu-tile-1");
  await expect(
    layersAfter.getByTestId("chart-layers-positions-tile-1"),
  ).toHaveAttribute("aria-checked", "false");
  await expect(
    layersAfter.getByTestId("chart-layers-closed-tile-1"),
  ).toHaveAttribute("aria-checked", "true");
  await expect(
    layersAfter.getByTestId("chart-layers-smc-tile-1"),
  ).toHaveAttribute("aria-checked", "true");
  await expect(
    layersAfter.getByTestId("chart-layers-cal-high-tile-1"),
  ).toHaveClass(/is-selected/);
  await page.keyboard.press("Escape");

  if (!isMobile) {
    // 2. 6x3 (18-chart) grid mode renders 18 chart tiles cleanly & returns to 1x1.
    await page.getByTestId("trade-ws-trigger").click();
    await page.getByTestId("trade-grid-layout-6x3").click();
    await page.keyboard.press("Escape");
    await expect(page.locator('[data-testid^="chart-tile-"]')).toHaveCount(18);
    await page.getByTestId("trade-ws-trigger").click();
    await page.getByTestId("trade-grid-layout-1x1").click();
    await page.keyboard.press("Escape");
    await expect(page.locator('[data-testid^="chart-tile-"]')).toHaveCount(1);

    // 3. Switch across all 5 modular terminal templates (Scalper -> Macro -> Multi-Chart -> AI & Bots).
    await page.getByTestId("trade-template-trigger").click();
    await page.getByTestId("trade-template-btn-scalper").click();
    const dock = page.getByTestId("trade-freeform-dock");
    await expect(dock).toBeVisible({ timeout: 12000 });
    await expect(dock.getByTestId("orderflow-pane-dom")).toBeVisible();
    await expect(dock.getByTestId("orderflow-pane-tape")).toBeVisible();
    // Scalper puts Market + Watchlist tabbed in the Ticket/Utility column.
    await dock.getByTestId("trade-dock-tab-orderflow").click();
    await expect(dock.getByTestId("orderflow-pane-composite")).toBeVisible();
    await expect(dock.getByTestId("market-stats-hero")).toBeVisible();
    await dock.getByTestId("trade-dock-tab-ticket").click();

    // Add a tab inside a specific pane group via its hover-revealed `+` icon.
    const bookGroup = dock
      .locator("[data-pane-group]")
      .filter({ has: page.getByTestId("orderflow-pane-dom") })
      .first();
    await bookGroup.hover();
    await bookGroup.getByTestId("trade-freeform-add-tab").click();
    await page.getByTestId("trade-group-add-pane-alerts").click();
    await expect(dock.getByTestId("trade-dock-pane-alerts")).toBeVisible();

    // Check the open catalog before adding a supported prediction pane.
    await page.getByTestId("trade-add-pane-trigger").click();
    await expect(page.getByTestId("trade-add-pane-predictions")).toBeVisible();
    await expect(page.getByTestId("trade-add-pane-live_tv")).toHaveCount(0);
    await expect(page.getByTestId("trade-add-pane-options")).toHaveCount(0);
    await page.getByTestId("trade-add-pane-predictions").click();
    await expect(
      dock.getByTestId("trade-bridge-pane-predictions"),
    ).toBeVisible();

    // Switch to Macro template (Calendar + Heatmap + Ticket).
    await page.getByTestId("trade-template-trigger").click();
    await page.getByTestId("trade-template-btn-macro").click();
    await expect(dock.getByTestId("trade-bridge-pane-calendar")).toBeVisible();
    await expect(
      dock.getByTestId("trade-bridge-pane-news_heatmap"),
    ).toBeVisible();

    // Switch to Multi-Chart template (4 synced charts in modular cockpit).
    await page.getByTestId("trade-template-trigger").click();
    await page.getByTestId("trade-template-btn-multi_chart").click();
    await expect(
      dock.locator('[data-testid^="trade-dock-pane-chart"]'),
    ).toHaveCount(4);

    // Switch to AI & Bots template (Copilot + Alerts/Tasks/Journal).
    await page.getByTestId("trade-template-trigger").click();
    await page.getByTestId("trade-template-btn-ai_bots").click();
    await expect(dock.getByTestId("trade-dock-pane-copilot")).toBeVisible();
    await expect(dock.getByTestId("trade-dock-pane-alerts")).toBeVisible();

    // Save custom template from Templates popover, return to Compact, then re-apply custom template live.
    await page.getByTestId("trade-template-trigger").click();
    await page.getByTestId("trade-save-template-btn").click();
    await page.getByTestId("trade-save-template-input").fill("My Desk");
    await page.getByTestId("trade-save-template-submit").click();
    await expect(page.getByTestId("trade-custom-templates-list")).toContainText(
      "My Desk",
    );
    await page.getByTestId("trade-template-btn-compact").click();
    await expect(page.getByTestId("trade-freeform-dock")).toBeHidden();
    await expect(page.getByTestId("trade-chart-grid")).toBeVisible();

    await page.getByTestId("trade-template-trigger").click();
    await page
      .locator('[data-testid^="trade-custom-template-"]')
      .first()
      .click();
    await expect(page.getByTestId("trade-freeform-dock")).toBeVisible();

    // Clean up custom template and return cleanly to Compact template.
    await page.getByTestId("trade-template-trigger").click();
    await page
      .locator('[data-testid^="trade-delete-template-"]')
      .first()
      .click();
    await page.getByTestId("trade-template-btn-compact").click();
    await expect(page.getByTestId("trade-freeform-dock")).toBeHidden();
    await expect(page.getByTestId("trade-compact-grid")).toBeVisible();
    await expect(page.getByTestId("trade-chart-grid")).toBeVisible();

    // PR 6I.1: Verify Compact fluid grid panes, pinned Market/Limit tabs above Paper summary,
    // Long/Short buttons within viewport, and smooth drag-resize.
    const compactGrid = page.getByTestId("trade-compact-grid");
    await expect(
      compactGrid.getByTestId("trade-grid-tile-tg-chart"),
    ).toBeVisible();
    await expect(
      compactGrid.getByTestId("trade-grid-tile-tg-positions"),
    ).toBeVisible();
    await expect(
      compactGrid.getByTestId("trade-grid-tile-tg-ticket"),
    ).toBeVisible();
    const marketBtnBox = await page
      .getByTestId("trade-ticket-pane")
      .getByRole("button", { name: "Market", exact: true })
      .boundingBox();
    const paperSumBox = await page
      .getByTestId("trade-paper-summary")
      .boundingBox();
    const submitBuyBox = await page
      .getByTestId("trade-submit-buy-btn")
      .boundingBox();
    expect(marketBtnBox).not.toBeNull();
    expect(paperSumBox).not.toBeNull();
    expect(submitBuyBox).not.toBeNull();
    if (marketBtnBox && paperSumBox && submitBuyBox) {
      expect(marketBtnBox.y).toBeLessThan(paperSumBox.y);
      const vpHeight = await page.evaluate(() => window.innerHeight);
      expect(submitBuyBox.y + submitBuyBox.height).toBeLessThanOrEqual(
        vpHeight + 2,
      );
    }
  }

  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow).toBeLessThanOrEqual(1);
  expect(errors).toEqual([]);
});

test("Trader Edge polish: Orderbook own-order cancel, 1-click BE, volume profile styling, and Portfolio subaccounts", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(90_000);
  page.setDefaultTimeout(12_000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });

  const hlAcct = {
    id: "ven_edge",
    name: "HL Edge Desk",
    accountType: "hyperliquid_api",
    venue: "hyperliquid",
    network: "testnet",
    mainAddress: "0x1111111111111111111111111111111111111111",
    agentAddress: "0x2222222222222222222222222222222222222222",
    agentApproved: true,
    hasCredentials: true,
    custodyV2Managed: true,
    withdrawalsEnabled: false,
    accountValueUsd: 950.0,
    withdrawableUsd: 800.0,
    openPositions: 1,
    openOrders: 2,
    policy: {
      approvalMode: "bounded_auto",
      maxOrderUsd: 500,
      maxDailyVolumeUsd: 2500,
      maxDailyLossUsd: 500,
      maxLeverage: 10,
      marginMode: "isolated",
      allowTasks: true,
      allowAgents: false,
      frozen: false,
      liveTradingEnabled: true,
    },
    createdAt: 1700000000,
    updatedAt: 1700000000,
  };

  const cancelledPlanIds: string[] = [];
  const batchPayloads: Array<Record<string, unknown>> = [];
  await page.route("**/api/v1/trade/accounts", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        accounts: [
          {
            id: "paper",
            label: "Paper",
            kind: "paper",
            venue: "paper",
            executionMode: "paper",
            equityUsd: 100000,
            cashUsd: 100000,
          },
          {
            id: "venue:ven_edge",
            label: "HL Edge Desk",
            kind: "exchange",
            venue: "hyperliquid",
            cluster: "testnet",
            executionMode: "live",
            address: hlAcct.mainAddress,
          },
        ],
      }),
    });
  });

  await page.route("**/api/v1/wallets/venues", async (route) => {
    if (route.request().method() !== "GET") {
      await route.continue();
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ accounts: [hlAcct] }),
    });
  });
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/balance*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ account: hlAcct }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/positions*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          positions: [
            {
              venue: "hyperliquid",
              symbol: "BTC",
              side: "long",
              quantity: 0.1,
              entryPrice: 64500,
              markPrice: 65002.5,
              unrealizedPnl: 50.25,
              leverage: 5,
              marginMode: "cross",
            },
          ],
          count: 1,
        }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/orders*",
    async (route) => {
      if (route.request().method() === "GET") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            orders: [
              {
                orderId: "8802",
                venue: "hyperliquid",
                symbol: "BTC",
                side: "sell",
                price: 68000,
                triggerPrice: 68000,
                quantity: 0.1,
                orderType: "Take Profit Market",
                status: "open",
                isTrigger: true,
                isPositionTpsl: true,
                reduceOnly: true,
              },
            ],
            count: 1,
          }),
        });
        return;
      }
      await route.continue();
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/orders/batch",
    async (route) => {
      try {
        batchPayloads.push(route.request().postDataJSON());
      } catch {
        /* ignore */
      }
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ ok: true, results: [] }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/orders/batch-cancel*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ cancelled: 1 }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/spot-balances*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ balances: [], count: 0 }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/fills*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ fills: [], count: 0 }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/funding*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ funding: [], count: 0 }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/order-history*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ orders: [], count: 0 }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/twap/*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ fills: [], twaps: [], count: 0 }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/ven_edge/subaccounts*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          subaccounts: [
            {
              name: "Momentum Vault",
              subAccountUser: "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
              master: hlAcct.mainAddress,
              accountValue: "350.00",
              withdrawable: "310.00",
            },
          ],
          count: 1,
        }),
      });
    },
  );

  const patchedPlanPayloads: Array<{ id: string; body: unknown }> = [];
  await page.route("**/api/v1/trade/orders/*/cancel", async (route) => {
    const m = /\/api\/v1\/trade\/orders\/([^/]+)\/cancel/.exec(
      route.request().url(),
    );
    if (m) cancelledPlanIds.push(m[1]);
    await route.continue();
  });
  await page.route("**/api/v1/trade/orders/*", async (route) => {
    if (route.request().method() === "PATCH") {
      const m = /\/api\/v1\/trade\/orders\/([^/?]+)$/.exec(
        route.request().url(),
      );
      if (m) {
        try {
          patchedPlanPayloads.push({
            id: m[1],
            body: route.request().postDataJSON(),
          });
        } catch {
          /* ignore */
        }
      }
    }
    await route.continue();
  });

  const history = page.waitForResponse((response) => {
    const endpoint = new URL(response.url());
    return (
      endpoint.pathname === "/api/v1/market/candles" &&
      endpoint.searchParams.get("symbol") === "BTC" &&
      endpoint.searchParams.get("interval") === "1h" &&
      !endpoint.searchParams.has("to") &&
      response.ok()
    );
  });
  await page.goto(`${url}/#trade`);
  await expect(page.getByTestId("trade-market-picker-btn")).toBeVisible();

  // 1. Top-bar Portfolio popover shows indented per-subaccount breakdown beneath HL Edge Desk.
  const pill = page.getByTestId("trade-portfolio-pill");
  await expect(pill).toBeVisible();
  await pill.click();
  const popover = page.getByTestId("trade-portfolio-popover");
  await expect(popover).toBeVisible();
  const subRow = popover.getByTestId("portfolio-subaccount-row-ven_edge-0");
  await expect(subRow).toBeVisible();
  await expect(subRow).toContainText("Momentum Vault");
  await expect(subRow).toContainText("$350.00");
  await page.keyboard.press("Escape");

  if (!isMobile) {
    // 2. Click a real bid row in the Orderbook to prefill Limit Buy price, submit 0.05 BTC,
    //    then confirm sleek LMT L pill, direct pill vertical drag -> PATCH modify, and cancel.
    await page.getByTestId("right-dock-tab-orderflow").click();
    const orderflow = page
      .getByTestId("trade-right-panel-orderflow")
      .getByTestId("orderflow-pane");
    await orderflow.getByTestId("orderflow-tab-dom").click();
    const domLadder = orderflow.getByTestId("dom-vertical-ladder");
    await expect(domLadder).toBeVisible();
    const bidRow = domLadder.locator(".trd-dom-pro-row.is-bid").nth(8);
    await expect(bidRow).toBeVisible();
    await bidRow.click();

    const ticket = page.getByTestId("trade-ticket-pane");
    await expect(ticket).toBeVisible();
    const entryInput = ticket.getByRole("spinbutton", { name: "Entry price" });
    const prefilledEntry = Number(await entryInput.inputValue());
    // Ensure resting Limit Buy stays strictly below BOTH live orderbook mid and rendered chart mark price
    // (synthetic candles drift ±6% around seed mid) while staying inside the visible chart Y-axis.
    await ticket.getByTestId("trade-mid-btn").click();
    const liveMid = Number(await entryInput.inputValue());
    const displayedPriceRaw =
      (await page
        .locator("strong.trd-ms-price")
        .first()
        .textContent()
        .catch(() => "")) || "";
    const latestCandleClose = Number(displayedPriceRaw.replace(/[^0-9.]/g, ""));
    // The fixture book can advance before the last closed candle used by Paper.
    const { candles } = await (await history).json();
    const closed = Number(candles.at(-1)?.close);
    expect(closed).toBeGreaterThan(0);
    const refPx = Math.min(
      closed,
      latestCandleClose || closed,
      liveMid || closed,
    );
    let usedDomBidPrice = true;
    if (
      Number.isFinite(refPx) &&
      refPx > 0 &&
      !(prefilledEntry > 0 && prefilledEntry < refPx * 0.995)
    ) {
      usedDomBidPrice = false;
      await entryInput.fill((refPx * 0.985).toFixed(2));
    } else if (prefilledEntry > 0) {
      await entryInput.fill(String(prefilledEntry));
    }
    await ticket.getByTestId("trade-qty-base-input").fill("0.05");
    await ticket.getByTestId("trade-submit-buy-btn").click();

    // Sleek on-chart dark-surface Limit order pill shows LMT L + qty + hover cancel button.
    const chartOrderPill = page.getByTestId("chart-order-pill-tile-1").first();
    await expect(chartOrderPill).toBeVisible();
    await expect(chartOrderPill).toContainText("LMT L");
    await expect(chartOrderPill).toContainText("0.05");
    await expect(
      chartOrderPill.getByTestId("chart-order-cancel-tile-1"),
    ).toBeAttached();

    // Directly drag the on-chart LMT L pill vertically to modify its resting price via PATCH.
    const pillBox = await chartOrderPill.boundingBox();
    expect(pillBox).not.toBeNull();
    if (pillBox) {
      const startX = pillBox.x + 14;
      const startY = pillBox.y + pillBox.height / 2;
      await page.mouse.move(startX, startY);
      await page.mouse.down();
      await page.mouse.move(startX, startY + 26, { steps: 6 });
      await page.mouse.up();
    }
    const dragConfirm = page.getByTestId("chart-drag-confirm-tile-1");
    await expect(dragConfirm).toBeVisible();
    await expect(dragConfirm).toContainText("LMT L");
    await dragConfirm.getByRole("button", { name: "Apply" }).click();
    await expect.poll(() => patchedPlanPayloads.length).toBeGreaterThan(0);

    if (usedDomBidPrice) {
      await page.getByTestId("right-dock-tab-orderflow").click();
      await expect(domLadder).toBeVisible();
    }
    await chartOrderPill.hover();
    const pillCancelBtn = chartOrderPill.getByTestId(
      "chart-order-cancel-tile-1",
    );
    await expect(pillCancelBtn).toBeVisible();
    await pillCancelBtn.click();
    await expect.poll(() => cancelledPlanIds.length).toBeGreaterThan(0);
    await expect(page.getByTestId("chart-order-pill-tile-1")).toHaveCount(0);

    // 3. Switch to HL Edge Desk (in-profit Long BTC @ 64500, Mark 65002.5, existing TP 68000):
    //    1-click BE button is enabled and submits positionTpsl with SL=64500 while preserving TP=68000.
    await pill.click();
    await popover.getByTestId("portfolio-account-row-ven_edge").click();
    const dock = page.getByTestId("trade-bottom-dock");
    const beBtn = dock.getByTestId("pos-be-btn-BTC").first();
    await expect(beBtn).toBeVisible();
    await expect(beBtn).toBeEnabled();
    await expect(page.getByTestId("chart-pos-be-tile-1")).toBeAttached();
    await beBtn.click();
    await expect.poll(() => batchPayloads.length).toBeGreaterThan(0);
    const submitted = batchPayloads[0] as {
      grouping?: string;
      orders?: Array<{ tpsl?: string; triggerPrice?: number }>;
    };
    expect(submitted.grouping).toBe("positionTpsl");
    expect(
      submitted.orders?.some(
        (o) => o.tpsl === "sl" && o.triggerPrice === 64500,
      ),
    ).toBe(true);
    expect(
      submitted.orders?.some(
        (o) => o.tpsl === "tp" && o.triggerPrice === 68000,
      ),
    ).toBe(true);

    const tile1 = page.getByTestId("chart-tile-tile-1");
    await tile1.getByTestId("chart-layers-btn-tile-1").click();
    const layers = tile1.getByTestId("chart-layers-menu-tile-1");
    await expect(layers).toBeVisible();
    await expect(layers.getByTestId("chart-layers-gex-tile-1")).toHaveCount(0);
    await layers.getByTestId("layer-style-btn-volumeProfile").click();
    await expect(
      page.getByTestId("layer-style-editor-volumeProfile"),
    ).toBeVisible();
  }

  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow).toBeLessThanOrEqual(1);
  expect(errors).toEqual([]);
});

test("Step 4 synchronized replay holds the decision clock through market stream reconnect", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "Desktop grid");
  test.setTimeout(65000);
  await start(true, "127.0.0.1:0", "local", false);
  await page.setViewportSize({ width: 1810, height: 1000 });
  const replayReads = new Set<string>();
  const mutations: string[] = [];
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.pathname === "/api/v1/market/footprint" && u.searchParams.has("to"))
      replayReads.add(u.searchParams.get("to")!);
    if (r.method() === "POST" && /\/trade\/orders/.test(r.url()))
      mutations.push(r.url());
  });
  await page.addInitScript(() => {
    const w = window as Window & {
      marketSocket?: WebSocket;
      marketOpens?: number;
    };
    const Native = window.WebSocket;
    window.WebSocket = class extends Native {
      constructor(url: string | URL, protocols?: string | string[]) {
        super(url, protocols);
        if (new URL(url).pathname === "/api/v1/stream")
          this.addEventListener("open", () => {
            w.marketSocket = this;
            w.marketOpens = (w.marketOpens ?? 0) + 1;
          });
      }
    };
  });
  await page.goto(url + "/#trade");
  await page.getByTestId("trade-ws-trigger").click();
  await page
    .getByTestId("trade-ws-popover")
    .getByRole("button", { name: "2×1", exact: true })
    .click();
  await page.keyboard.press("Escape");
  const left = page.getByTestId("chart-coverage-tile-1");
  const right = page.getByTestId("chart-coverage-tile-2");
  for (const tile of [left, right]) {
    await expect(tile).toBeVisible();
    await expect(tile).toContainText("Bar ·");
  }
  await page.getByTestId("chart-layers-btn-tile-1").click();
  await page.getByTestId("chart-layers-footprint-tile-1").click();
  await page
    .getByTestId("chart-compare-section-tile-1")
    .getByRole("button", { name: /^Coinbase / })
    .click();
  const comparison = page.getByTestId("chart-compare-pill-tile-1");
  await expect(comparison).toContainText(" · ");
  const play = page.getByTestId("chart-replay-btn-tile-1");
  if (!(await play.isVisible()))
    await page.getByTestId("chart-tools-overflow-btn-tile-1").click();
  await play.click();
  await expect(left).toContainText("Replay ·");
  await expect(comparison).not.toContainText(" · ");
  const stamp = async () => (await left.innerText()).split(" UTC")[0];
  await expect.poll(() => replayReads.size).toBe(1);
  await expect(left).toContainText("Missing trades");
  const before = await stamp();
  await expect(right).toContainText(before);
  const count = await page.evaluate(() => {
    const w = window as Window & {
      marketSocket?: WebSocket;
      marketOpens?: number;
    };
    if (!w.marketSocket) throw new Error("missing fixture stream");
    w.marketSocket.close();
    return w.marketOpens ?? 0;
  });
  await page.waitForFunction(
    (n) => ((window as Window & { marketOpens?: number }).marketOpens ?? 0) > n,
    count,
    { timeout: 18000 },
  );
  await expect(right).toContainText(before);
  await page.getByTestId("chart-replay-step-tile-1").click();
  await expect.poll(stamp).not.toBe(before);
  await expect(right).toContainText(await stamp());
  await expect.poll(() => replayReads.size).toBe(2);
  // A hidden workspace must neither advance the simulation nor fetch later observations.
  const playPause = page.getByTestId("chart-replay-play-tile-1");
  const visibility = (hidden: boolean) =>
    page.evaluate((hide) => {
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        value: hide ? "hidden" : "visible",
      });
      Object.defineProperty(document, "hidden", {
        configurable: true,
        value: hide,
      });
      document.dispatchEvent(new Event("visibilitychange"));
    }, hidden);
  await playPause.click();
  await visibility(true);
  const held = await stamp();
  await page.waitForTimeout(1650); // More than two normal-speed ticks.
  expect(await stamp()).toBe(held);
  await expect(right).toContainText(held);
  await visibility(false);
  await expect.poll(stamp).not.toBe(held);
  await playPause.click();
  await expect(right).toContainText(await stamp());
  await page.getByTestId("chart-replay-exit-tile-1").click();
  for (const tile of [left, right])
    await expect(tile).not.toContainText("Replay ·");
  await expect(comparison).toContainText(" · ");
  expect(mutations).toEqual([]);
});

test("Step 4 depth Paper ticket records an isolated simulated receipt", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "Desktop ticket");
  test.setTimeout(90000);
  await start(true, "127.0.0.1:0", "local", false);
  await page.goto(url + "/#trade");
  const ticket = page.getByTestId("trade-ticket-pane");
  const selector = ticket.getByTestId("paper-model");
  await expect(selector).toHaveValue("standard");
  await selector.selectOption("depth");
  await ticket.getByTestId("trade-qty-base-input").fill("0.001");
  const response = page.waitForResponse(
    (r) =>
      r.url() === url + "/api/v1/trade/orders" &&
      r.request().method() === "POST",
    { timeout: 10000 },
  );
  await ticket.getByTestId("trade-submit-buy-btn").click();
  const result = await response;
  const plan = await result.json();
  expect(plan).toMatchObject({
    paperModel: "depth",
    simulated: true,
    executionMode: "paper",
    status: "filled",
    depth: { source: "fixture", levels: 1 },
  });
  expect(plan.filledQty).toBeGreaterThan(0);

  const reopen = async () => {
    await page.goto("about:blank");
    await stop();
    await start(true, "127.0.0.1:0", "local", false);
    const state = page.waitForResponse(
      (r) => new URL(r.url()).pathname === "/api/v1/trade/state" && r.ok(),
    );
    await page.goto(url + "/#trade");
    const snapshot = await (await state).json();
    return snapshot.paperFills as import("../src/trade-engine").TradePaperFill[];
  };
  const entry = await reopen();
  expect(entry).toHaveLength(1);
  expect(entry[0].planId).toBe(plan.id);
  expect(entry[0].quantity).toBe(plan.filledQty);
  const dock = page.getByTestId("trade-bottom-dock");
  const closed = page.waitForResponse(
    (r) =>
      r
        .url()
        .endsWith("/trade/paper/positions/" + entry[0].positionId + "/close") &&
      r.request().method() === "POST",
  );
  await dock.getByRole("button", { name: "Close", exact: true }).click();
  expect((await closed).ok()).toBe(true);
  const fills = await reopen();
  expect(fills).toHaveLength(2);
  expect(fills).toContainEqual(entry[0]);
  expect(fills.find((fill) => fill.id !== entry[0].id)).toMatchObject({
    positionId: entry[0].positionId,
    quantity: entry[0].quantity,
    reduceOnly: true,
  });
  await expect(
    dock.getByText("No open positions", { exact: true }),
  ).toBeVisible();
});

test("Step 4 refuses gaps visibly before opening chart replay", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "Desktop chart controls");
  await start(true, "127.0.0.1:0", "local", false);
  await page.setViewportSize({ width: 1810, height: 1000 });
  let removed = false;
  await page.route("**/api/v1/market/candles?*", async (route) => {
    const response = await route.fetch();
    const series = await response.json();
    if (series.candles?.length > 10) {
      series.candles.splice(5, 1);
      removed = true;
    }
    await route.fulfill({ response, json: series });
  });
  await page.goto(url + "/#trade");
  const coverage = page.getByTestId("chart-coverage-tile-1");
  await expect(coverage).toContainText("Bar ·");
  expect(removed).toBe(true);
  await page.getByTestId("chart-replay-btn-tile-1").click();
  await expect(page.getByTestId("chart-replay-bar-tile-1")).toHaveCount(0);
  await expect(coverage).toContainText("Replay needs continuous, closed bars");
});

test("Chart workspace shares identical panes and renders one close per replay step", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "Two simultaneous chart panes");
  test.setTimeout(60000);
  await start(true, "127.0.0.1:0", "local", false);
  await page.setViewportSize({ width: 1810, height: 1000 });
  await page.addInitScript(() => {
    const tiles = [1, 2].map((n) => ({
      id: "tile-" + n,
      venue: "hyperliquid",
      symbol: "BTC",
      interval: "1h",
      style: "standard",
      drawings: [],
      paperOrders: [],
    }));
    localStorage.setItem(
      "fased.trade.workspaces.v2",
      JSON.stringify({
        version: 2,
        activeWorkspaceId: "ws-1",
        workspaces: [
          {
            id: "ws-1",
            name: "Matched",
            updatedAt: new Date().toISOString(),
            config: {
              version: 1,
              layout: "2x1",
              activeTileId: "tile-1",
              tiles,
            },
          },
        ],
        templates: [],
      }),
    );
  });
  const topics: string[] = [];
  page.on("websocket", (ws) =>
    ws.on("framesent", ({ payload }) => {
      if (typeof payload !== "string" || !payload.startsWith("{")) return;
      const frame = JSON.parse(payload);
      if (frame.op === "sub") topics.push(...frame.topics);
    }),
  );
  await page.goto(url + "/#trade");
  const prices = page.locator("article.trade-tile .trd-ohlc-vals strong");
  await expect(prices).toHaveCount(2);
  await expect(prices.first()).not.toHaveText("");
  await expect(prices.last()).toHaveText((await prices.first().textContent())!);
  const subs = () =>
    topics.filter((topic) => topic === "candle:hyperliquid:BTC:1h:standard")
      .length;
  await expect.poll(subs).toBe(1);
  const replay = page.getByTestId("chart-replay-btn-tile-1");
  if (!(await replay.isVisible()))
    await page.getByTestId("chart-tools-overflow-btn-tile-1").click();
  await replay.click();
  const clock = page.getByTestId("chart-coverage-tile-2");
  await expect(clock).toContainText("Replay ·");
  const startStamp = await clock.innerText();
  await expect(prices.last()).toHaveText((await prices.first().textContent())!);
  await prices.evaluateAll((nodes) => {
    for (const node of nodes) {
      let writes = 0;
      new MutationObserver((changes) =>
        node.setAttribute("data-writes", String((writes += changes.length))),
      ).observe(node, { subtree: true, characterData: true, childList: true });
    }
  });
  await page.getByTestId("chart-replay-step-tile-1").click();
  await expect(clock).not.toHaveText(startStamp);
  await expect(prices.last()).toHaveText((await prices.first().textContent())!);
  expect(
    await prices.evaluateAll((nodes) =>
      nodes.map((n) => Number(n.getAttribute("data-writes"))),
    ),
  ).toEqual([1, 1]);
  await page.getByTestId("chart-replay-exit-tile-1").click();
  await expect.poll(subs).toBe(2);
  const backfill = page.waitForResponse(
    (r) => {
      const u = new URL(r.url());
      return (
        u.pathname === "/api/v1/market/candles" && u.searchParams.has("to")
      );
    },
    { timeout: 8000 },
  );
  const surface = page
    .getByTestId("chart-tile-tile-1")
    .locator(".trade-tile-canvas");
  await surface.hover();
  for (let i = 0; i < 5; i++) await page.mouse.wheel(0, 500);
  const response = await backfill;
  expect(response.ok()).toBeTruthy();
  const query = new URL(response.url()).searchParams;
  expect(query.get("symbol")).toBe("BTC");
  const bars = (await response.json()).candles as { time: number }[];
  expect(bars.length).toBeGreaterThan(0);
  expect(bars.every((b) => b.time <= Number(query.get("to")))).toBe(true);
});

test("Chart drawing keyboard edit commits once and supports undo and redo", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "Physical keyboard");
  await start(true, "127.0.0.1:0", "local", false);
  await page.goto(url + "/#trade");
  const tile = page.getByTestId("chart-tile-tile-1");
  await expect(tile.getByTestId("chart-coverage-tile-1")).toContainText(
    "Bar ·",
  );
  await page.keyboard.press("Alt+h");
  await expect(tile.getByTestId("chart-draw-hint-tile-1")).toBeVisible();
  await tile
    .locator(".trade-chart-host")
    .click({ position: { x: 90, y: 130 } });
  const editor = tile.getByTestId("chart-selected-drawing-bar-tile-1");
  await editor.getByRole("button", { name: "Edit", exact: true }).click();
  const price = editor.getByTestId("chart-drawing-p1-tile-1");
  const before = await price.inputValue();
  const after = String(Number(before) + 1);
  await price.fill(after);
  await price.press("Enter");
  await expect(price).toHaveValue(after);
  await page.keyboard.press("Control+z");
  await expect(price).toHaveValue(before);
  await page.keyboard.press("Control+Shift+z");
  await expect(price).toHaveValue(after);
  await page.keyboard.press("Delete");
  await expect(editor).toHaveCount(0);
});

test("Trade macro tabs mount the shared wire and release it for predictions", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "Freeform Trade dock is desktop only");
  page.setDefaultTimeout(8000);
  await start(true, "127.0.0.1:0", "local", false);
  const wire = page.getByTestId("trade-bridge-pane-news_wire");
  await page.goto(url + "/#trade");
  await page.getByTestId("trade-template-trigger").click();
  await page.getByTestId("trade-template-btn-macro").click();
  const dock = page.getByTestId("trade-freeform-dock");
  await expect(
    dock.getByTestId("trade-bridge-pane-news_heatmap"),
  ).toBeVisible();
  await dock.getByTestId("trade-dock-tab-news_wire").click();
  await expect(
    wire.getByRole("button", { name: "All", exact: true }),
  ).toHaveAttribute("aria-pressed", "true");
  await wire.getByRole("button", { name: "Signal", exact: true }).click();
  await expect(
    wire.getByRole("button", { name: "Signal", exact: true }),
  ).toHaveAttribute("aria-pressed", "true");
  await dock.getByTestId("trade-dock-tab-predictions").click();
  await expect(dock.getByTestId("trade-bridge-pane-predictions")).toBeVisible();
  await expect(wire).toBeHidden();
});

test("Exchanges places Lighter directly after Hyperliquid", async ({
  page,
}) => {
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  await page.goto(`${url}/#data/exchanges`);
  const names = page.locator(".settings-provider-select strong");
  await expect(names.filter({ hasText: /^Lighter$/ })).toBeAttached();
  const rows = await names.allTextContents();
  expect(rows).toContain("Hyperliquid");
  expect(rows[rows.indexOf("Hyperliquid") + 1]).toBe("Lighter");
});
