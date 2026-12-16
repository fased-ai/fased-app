import { expect, test, type Page } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { createServer, type AddressInfo } from "node:http";
import { join } from "node:path";
import { openOwnerSetup } from "../../scripts/fixture-owner-setup.mjs";
import { auditPageAccessibility } from "./helpers/a11y-audit.ts";
import {
  dir,
  fixturePassword,
  installCoreFixture,
  ownedFixtureOrigins,
  revealControl,
  start,
  stop,
  url,
} from "./helpers/core-fixture.ts";

installCoreFixture(false);

test("Native Lean V1 Mine Workspace (#mine/*): 1:1 WEN terminal parity (3-col scroll, sticky bar, BTC chart, 80 microbars, Allocation modal, Claims, Tasks modal, Assets/Stake/Portfolio/Strategies)", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(150000);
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

  // 1. Navigate to #mine and verify 3-column WEN terminal, sticky telemetry/action bar, & 0 overflow.
  await page.goto(`${url}/#mine`);
  const mobileViews = page.getByRole("group", {
    name: "Mobile terminal view",
    exact: true,
  });
  if (isMobile) {
    await expect(mobileViews).toBeVisible();
    await expect(
      page.getByRole("region", { name: "Round action bar", exact: true }),
    ).toBeVisible();
    await mobileViews
      .getByRole("button", { name: "Chart", exact: true })
      .click();
  } else {
    const telemetryBar = page.getByRole("region", {
      name: "Mining status bar",
      exact: true,
    });
    await expect(telemetryBar).toBeVisible();
    await expect(telemetryBar).toContainText(/Pool (?:—|[0-9.,]+ SOL)/);
    await expect(telemetryBar).not.toContainText(/Bounds ±|WENSAT\/r/);
  }
  const chart = page.getByTestId("mine-trade-chart");
  await expect(chart).toBeVisible();
  await expect(
    chart.getByRole("button", { name: "Interval", exact: true }),
  ).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
    "initial #mine fits viewport without horizontal scroll",
  ).toBe(true);

  // Ensure banned dev/clutter copy is absent from #mine terminal.
  await expect(page.getByText("24-Round Streak")).toHaveCount(0);
  await expect(page.getByText("Pinned LV1X Deployment")).toHaveCount(0);
  await expect(page.getByText("Personal Self-Keeper")).toHaveCount(0);
  await expect(page.getByText("DEVNET", { exact: true })).toHaveCount(0);
  await expect(page.getByText(/\b(LV1X|BPF|ELF)\b/)).toHaveCount(0);

  // Mine uses the Trade toolbar with its own round and pulse views.
  const interval = chart.getByRole("button", { name: "Interval", exact: true });
  await interval.click();
  await chart.getByRole("menuitemradio", { name: "1h", exact: true }).click();
  await expect(interval).toContainText("1h");
  const indicators = chart.getByRole("button", {
    name: "Indicators",
    exact: true,
  });
  await indicators.click();
  const rsi = chart
    .getByRole("menuitemcheckbox", { name: /RSI|Relative Strength/i })
    .first();
  await expect(rsi).toBeVisible();
  const oldState = await rsi.getAttribute("aria-checked");
  await rsi.click();
  await expect(rsi).toHaveAttribute(
    "aria-checked",
    oldState === "true" ? "false" : "true",
  );
  await rsi.click();
  await page.keyboard.press("Escape");
  const style = chart.getByRole("button", { name: "Style", exact: true });
  await style.click();
  await chart
    .getByRole("button", { name: "WEN rounds · 10m", exact: true })
    .click();
  await expect(interval).toContainText("10m");
  await style.click();
  await chart.getByRole("button", { name: "Pulse", exact: true }).click();
  const pulse = chart.getByLabel("Pulse history");
  await expect(pulse).toBeVisible();
  await pulse.getByRole("button", { name: "24h", exact: true }).click();
  await expect(
    pulse.getByRole("button", { name: "24h", exact: true }),
  ).toHaveAttribute("aria-pressed", "true");
  await pulse.getByRole("button", { name: "Candles", exact: true }).click();
  await expect(pulse).toBeHidden();

  if (isMobile) {
    await mobileViews
      .getByRole("button", { name: "Mine", exact: true })
      .click();
  }

  // Verify 80 microbars, 6 strategy presets, and Allocation fine-tune modal via Sliders icon.
  await expect(page.locator(".mine-bin-group i")).toHaveCount(80);
  const presetsGroup = page.getByRole("group", {
    name: "Strategy presets",
    exact: true,
  });
  await expect(presetsGroup.locator("button")).toHaveCount(6);
  await page
    .getByRole("button", { name: "Edit allocation", exact: true })
    .click();
  await expect(
    page.getByRole("heading", { name: "Allocation", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Done", exact: true }).click();

  // One extra lamport cannot disappear in a compact range label.
  const amountField = page.getByLabel("Deposit amount in SOL", { exact: true });
  const beforeAmount = await amountField.inputValue();
  await amountField.fill("0.060000001");
  const ranges = page
    .getByRole("group", { name: "Range buckets" })
    .getByRole("button");
  await expect(ranges).toHaveCount(5);
  await expect
    .poll(
      async () =>
        (await ranges.locator("small").allTextContents()).reduce(
          (n, s) => n + Math.round(Number(s) * 1e9),
          0,
        ),
      { timeout: 3000 },
    )
    .toBe(60000001);
  for (const button of await ranges.all()) {
    const exact = await button.locator("small").innerText();
    await expect(button).toHaveAccessibleName(
      new RegExp(exact.replace(".", "\\.") + " SOL$"),
    );
    expect(
      await button.evaluate((b) => b.scrollWidth <= b.clientWidth + 1),
    ).toBe(true);
  }
  await amountField.fill(beforeAmount);

  // Verify Target Start Round exact #slot pills, Schedule modal, & multi-round session creation.
  const startGroup = page.getByRole("group", {
    name: "Target start round",
    exact: true,
  });
  await expect(startGroup.locator("button")).toHaveCount(3);
  await startGroup.locator("button").nth(1).click();
  await startGroup.locator("button").nth(0).click();

  await presetsGroup
    .getByRole("button", { name: "Tails", exact: true })
    .click();
  const roundsGroup = page.getByRole("group", {
    name: "Round count",
    exact: true,
  });
  await roundsGroup.getByRole("button", { name: /^Edit/ }).click();
  await expect(
    page.getByRole("heading", { name: "Schedule", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Done", exact: true }).click();

  // Without a wallet, two rounds must not create a session or a false entry receipt.
  await roundsGroup.getByRole("button", { name: "2r", exact: true }).click();
  await page.getByLabel("Deposit amount in SOL", { exact: true }).fill("0.2");
  await expect(
    page
      .getByRole("button", {
        name: isMobile ? "+ Add Wallet" : "+ Add Mining Wallet",
        exact: true,
      })
      .first(),
  ).toBeEnabled();
  await expect(page.getByRole("button", { name: /^Mine ·/ })).toHaveCount(0);
  await expect(
    page.getByRole("button", { name: "Checking funding…" }),
  ).toHaveCount(0);

  // Verify unified Top-Bar Notification Bell replaces internal Mine Bell and surfaces the Mine alert
  await expect(
    page.getByRole("button", { name: "Mining alerts history" }),
  ).toHaveCount(0);
  if (isMobile) {
    await page.getByRole("button", { name: "Menu", exact: true }).click();
  }
  await page.getByRole("button", { name: /^Notifications,/ }).click();
  const inboxDialog = page.getByRole("dialog", { name: "Notification inbox" });
  await expect(inboxDialog).toBeVisible();
  await expect(inboxDialog).not.toContainText(/Entered Rounds|0\.2 SOL/i);
  await page.keyboard.press("Escape");
  await expect(inboxDialog).toHaveCount(0);

  await expect(
    page.getByRole("button", { name: "Terminal display settings" }),
  ).toHaveCount(0);
  await expect(
    page
      .locator(".mine-topbar")
      .getByRole("button", { name: "Keyboard shortcuts" }),
  ).toHaveCount(0);

  if (isMobile) {
    await page.getByRole("button", { name: "Menu", exact: true }).click();
    await page
      .locator("#shell-mobile-menu")
      .getByRole("button", { name: "Settings", exact: true })
      .click();
  } else {
    await page.getByRole("button", { name: "Settings", exact: true }).click();
  }
  const settingsDialog = page.getByRole("dialog", { name: /Settings/ });
  await expect(settingsDialog).toBeVisible();
  await settingsDialog
    .getByRole("button", { name: "Soft", exact: true })
    .click();
  await expect(page.locator("html")).toHaveAttribute("data-corners", "soft");
  await settingsDialog
    .getByRole("button", { name: "Flipped", exact: true })
    .click();
  await expect(page.locator("html")).toHaveAttribute("data-layout", "flipped");
  await settingsDialog
    .getByRole("button", { name: "Reset layout", exact: true })
    .click();
  await expect(page.locator("html")).toHaveAttribute("data-corners", "sharp");
  await expect(page.locator("html")).toHaveAttribute("data-layout", "default");
  await page.keyboard.press("Escape");

  await page.keyboard.press("?");
  const shortcutsDialog = page.getByRole("dialog", {
    name: "Keyboard shortcuts",
  });
  await expect(shortcutsDialog).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(shortcutsDialog).toHaveCount(0);

  if (isMobile) {
    await mobileViews.getByRole("button", { name: /^Activity/ }).click();
  }

  const sessionsTable = page.getByRole("table", {
    name: "Mining sessions",
    exact: true,
  });
  await expect(
    sessionsTable.getByRole("button", { name: "Stop", exact: true }),
  ).toHaveCount(0);

  // 3. Check WEN 5-tab middle dock: Active | Rounds | Journal | Activity | Market, plus Composer Claim tab.
  const recordsTabs = page.getByRole("tablist", {
    name: "Mining records and claims",
    exact: true,
  });
  await recordsTabs.getByRole("tab", { name: /^Journal/ }).click();
  await expect(
    page.getByText(/Journal|Hit %|Retention/i).first(),
  ).toBeVisible();
  await recordsTabs.getByRole("tab", { name: /^Market/ }).click();
  await expect(
    page.getByRole("table", {
      name: "Market tape settled rounds",
      exact: true,
    }),
  ).toBeVisible();
  await expect(page.getByText("Assets & Leaderboard ↗")).toBeVisible();
  if (isMobile) {
    await mobileViews.getByRole("button", { name: /^Claim/ }).click();
    await expect(
      page
        .getByRole("region", { name: "Claims" })
        .or(page.locator('section[aria-label="Claims"]')),
    ).toBeVisible();
    await mobileViews
      .getByRole("button", { name: "Mine", exact: true })
      .click();
  } else {
    const composerTabs = page.getByRole("tablist", {
      name: "Composer mode",
      exact: true,
    });
    await composerTabs.getByRole("tab", { name: /^Claim/ }).click();
    await expect(
      page
        .getByRole("region", { name: "Claims" })
        .or(page.locator('section[aria-label="Claims"]')),
    ).toBeVisible();
    await composerTabs.getByRole("tab", { name: /^Mine/ }).click();
  }

  // 3b. Verify modular #mine 24x24 TerminalGrid: Templates, Staker + Portfolio, + Add Pane, Custom Template & Reset.
  await expect(page.getByTestId("mine-terminal-grid")).toBeVisible();
  await page.getByTestId("mine-templates-btn").click();
  await expect(page.getByTestId("mine-templates-menu")).toBeVisible();
  await expect(page.getByTestId("mine-reset-layout-btn")).toBeVisible();
  await page.getByTestId("mine-template-pro_depth").click();
  await expect(page.locator('[data-mine-pane-kind="depth"]')).toBeVisible();
  await expect(
    page.locator('[data-mine-pane-kind="depth"] .mine-depth-rail'),
  ).toBeVisible();

  await page.getByTestId("mine-templates-btn").click();
  await page.getByTestId("mine-template-staker_portfolio").click();
  await expect(page.locator('[data-mine-pane-kind="stake"]')).toBeVisible();
  await expect(page.locator('[data-mine-pane-kind="portfolio"]')).toBeVisible();

  await page.getByTestId("mine-add-pane-btn").click();
  await expect(page.getByTestId("mine-add-pane-drawer")).toBeVisible();
  await page.getByTestId("mine-add-pane-journal").click();
  await expect(page.locator('[data-mine-pane-kind="journal"]')).toBeVisible();

  await page.getByTestId("mine-templates-btn").click();
  await page.getByTestId("mine-save-template-btn").click();
  await page.getByTestId("mine-save-template-input").fill("Miner Desk");
  await page.getByTestId("mine-save-template-submit").click();
  await expect(page.getByTestId("mine-custom-templates-list")).toContainText(
    "Miner Desk",
  );
  await page.getByTestId("mine-reset-layout-btn").click();
  await expect(page.locator('[data-mine-pane-kind="journal"]')).toHaveCount(0);

  await page.getByTestId("mine-templates-btn").click();
  await page.getByTestId("mine-template-classic").click();
  await expect(page.locator('[data-mine-pane-kind="composer"]')).toBeVisible();

  // 4. Navigate Assets, Stake, Portfolio, Strategies subpages.
  const subnav = page.getByRole("navigation", {
    name: "Mining workspace tabs",
    exact: true,
  });
  await subnav.getByRole("button", { name: "Assets", exact: true }).click();
  await expect(page.getByText("Actual hits vs. crowd stake")).toBeVisible();
  await expect(page.getByText("Volume & Hit Rate")).toBeVisible();
  await expect(page.getByText("Market Regime")).toBeVisible();
  if (!isMobile) {
    await expect(
      page.getByRole("region", { name: "Assets status bar", exact: true }),
    ).toBeVisible();
  }

  const assetViewTabs = page.getByRole("tablist", {
    name: "Asset views",
    exact: true,
  });

  // Verified Contracts (15) modal (lives in Token tab on <= 768px mobile)
  if (isMobile) {
    await assetViewTabs
      .getByRole("tab", { name: "Token", exact: true })
      .click();
  }
  await page.getByRole("button", { name: "All 15 →", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Verified Contracts (15)", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Close dialog" }).click();

  // Miners tab + Miner Details inspector modal
  await assetViewTabs.getByRole("tab", { name: "Miners", exact: true }).click();
  const minersTable = page.getByRole("table", {
    name: "Miners leaderboard",
    exact: true,
  });
  await expect(minersTable).toBeVisible();
  const firstMinerBtn = minersTable.locator("button.wrx-wallet-link").first();
  if ((await firstMinerBtn.count()) > 0) {
    await firstMinerBtn.click();
    await expect(
      page.getByRole("heading", { name: "Miner details", exact: true }),
    ).toBeVisible();
    await expect(page.getByText("Observed A–E curve")).toBeVisible();
    await page.getByRole("button", { name: "Close dialog" }).click();
  }

  // Rounds tab + Settled rounds table
  await assetViewTabs.getByRole("tab", { name: "Rounds", exact: true }).click();
  await expect(
    page.getByRole("table", { name: "Settled rounds", exact: true }),
  ).toBeVisible();

  // WCAG AA contrast check directly on #mine/assets
  const assetsA11y = await auditPageAccessibility(page, {
    checkContrast: true,
  });
  expect(assetsA11y.violations, "assets a11y violations").toEqual([]);

  await subnav.getByRole("button", { name: "Strategies", exact: true }).click();
  await expect(
    page.getByRole("region", { name: "Live BTC market advisor", exact: true }),
  ).toBeVisible();
  const stratBuilder = page.getByLabel("Interactive Strategy Builder", {
    exact: true,
  });
  const stratMobileTabs = page.getByRole("tablist", {
    name: "Strategies mobile view",
    exact: true,
  });
  if (!isMobile) {
    await expect(stratBuilder).toBeVisible();
    await expect(
      page.getByRole("region", { name: "Strategies status bar", exact: true }),
    ).toBeVisible();
    await expect(
      stratBuilder.getByRole("group", {
        name: "Replay timeframe",
        exact: true,
      }),
    ).not.toBeVisible();
  }
  await expect(
    page.getByRole("group", { name: "Replay timeframe", exact: true }),
  ).toBeVisible();
  if (isMobile) {
    await stratMobileTabs
      .getByRole("tab", { name: "Builder", exact: true })
      .click();
  }
  await expect(stratBuilder).toBeVisible();
  await expect(
    stratBuilder.getByRole("group", {
      name: "Simulated SOL per round",
      exact: true,
    }),
  ).toBeVisible();

  // Switch Builder mode tabs Curve -> Rules -> Curve & verify UTC sessions & morph bar
  const builderTabs = stratBuilder.getByRole("tablist", {
    name: "Builder mode",
    exact: true,
  });
  await builderTabs.getByRole("tab", { name: /Rules/ }).click();
  await expect(
    stratBuilder.getByRole("group", {
      name: "UTC trading sessions",
      exact: true,
    }),
  ).toBeVisible();
  await builderTabs.getByRole("tab", { name: "Curve", exact: true }).click();
  await expect(
    stratBuilder.getByRole("group", {
      name: "Quick curve shapes",
      exact: true,
    }),
  ).toBeVisible();

  if (isMobile) {
    await stratMobileTabs
      .getByRole("tab", { name: "Library", exact: true })
      .click();
  }

  // Compare 2 strategies -> click Compare (2) pill -> verify table -> Clear -> back to Templates
  const stratCards = page.getByRole("region", {
    name: "Strategy cards",
    exact: true,
  });
  const checkboxes = stratCards.locator('input[type="checkbox"]');
  await checkboxes.nth(0).check();
  await checkboxes.nth(1).check();
  await page.getByRole("button", { name: /Compare \(2\)/ }).click();
  await expect(
    page.getByRole("table", { name: "Strategy comparison", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Clear", exact: true }).click();
  const stratCollections = page.getByRole("group", {
    name: "Strategy collections",
    exact: true,
  });

  // Import strategy modal open & close
  await page
    .getByRole("button", { name: "Import strategy", exact: true })
    .click();
  await expect(
    page.getByRole("heading", { name: "Import strategy", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Cancel", exact: true }).click();

  // Stage 4 Visual Strategy Pipeline tab
  await stratCollections
    .getByRole("button", { name: "Pipeline", exact: true })
    .click();
  await expect(page.locator(".wrx-pipe-dag")).toBeVisible();
  await stratCollections
    .getByRole("button", { name: "Templates", exact: true })
    .click();

  // Launch automation through Strategies. An unbound draft cannot be activated.
  await page
    .getByRole("button", { name: /^Automate / })
    .first()
    .click();
  const taskDialog = page.getByRole("dialog", { name: "New Mining Task" });
  await expect(taskDialog).toBeVisible();
  await expect(
    taskDialog.getByRole("button", { name: "Create & Activate" }),
  ).toBeDisabled();
  await taskDialog.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(taskDialog).toHaveCount(0);

  // Direct WCAG AA contrast check on #mine/strategies
  const strategiesA11y = await auditPageAccessibility(page, {
    checkContrast: true,
  });
  expect(strategiesA11y.violations, "strategies a11y violations").toEqual([]);

  await subnav.getByRole("button", { name: "Portfolio", exact: true }).click();
  if (isMobile) {
    await page
      .getByRole("group", { name: "Portfolio sections", exact: true })
      .getByRole("button", { name: /^Claim/ })
      .click();
    await expect(
      page.getByRole("heading", { name: "Claim", exact: true }),
    ).toHaveCount(1);
    await expect(
      page.getByRole("heading", { name: "Claim", exact: true }),
    ).toBeVisible();
  } else {
    await expect(
      page.getByRole("heading", { name: "Claim", exact: true }),
    ).toHaveCount(1);
    await expect(
      page.getByRole("heading", { name: "Wallet", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("region", { name: "Portfolio status bar", exact: true }),
    ).toBeVisible();
  }

  // Portfolio Scope modal: All Assets -> Satcoin -> All Assets
  if (isMobile) {
    await page
      .getByRole("group", { name: "Portfolio sections", exact: true })
      .getByRole("button", { name: "Wallet", exact: true })
      .click();
    await expect(
      page.getByRole("heading", { name: "Wallet", exact: true }),
    ).toBeVisible();
  }
  await page
    .getByRole("button", { name: /Select portfolio asset scope/ })
    .click();
  await expect(
    page.getByRole("heading", { name: "Portfolio Scope", exact: true }),
  ).toBeVisible();
  await page
    .getByRole("dialog", { name: "Portfolio Scope" })
    .getByRole("button", { name: /Satcoin/ })
    .click();
  await expect(
    page.getByRole("heading", { name: "Staking position", exact: true }),
  ).toBeVisible();
  await page
    .getByRole("button", { name: /Select portfolio asset scope/ })
    .click();
  await page
    .getByRole("dialog", { name: "Portfolio Scope" })
    .getByRole("button", { name: /All Assets/ })
    .click();

  // Middle History | Insights | Sessions | Activity tabs
  const portfolioSections = page.getByRole("group", {
    name: "Portfolio sections",
    exact: true,
  });
  await expect(
    page.getByRole("heading", { name: "Wallet", exact: true }),
  ).toBeVisible();
  await portfolioSections.getByRole("button", { name: /Insights/ }).click();
  await expect(
    portfolioSections.getByRole("button", { name: /Insights/ }),
  ).toHaveAttribute("aria-pressed", "true");
  await expect(
    page
      .locator(".wrx-journal")
      .or(page.getByRole("heading", { name: "No mining wallet selected" })),
  ).toBeVisible();
  await portfolioSections.getByRole("button", { name: /Sessions/ }).click();
  await portfolioSections.getByRole("button", { name: /Activity/ }).click();
  await portfolioSections.getByRole("button", { name: /History/ }).click();

  // Direct WCAG AA contrast check on #mine/portfolio
  const portfolioA11y = await auditPageAccessibility(page, {
    checkContrast: true,
  });
  expect(portfolioA11y.violations, "portfolio a11y violations").toEqual([]);

  await subnav.getByRole("button", { name: "Stake", exact: true }).click();
  if (isMobile) {
    const stakeMobileTabs = page.getByRole("group", {
      name: "Staking views",
      exact: true,
    });
    await stakeMobileTabs
      .getByRole("button", { name: "Pool", exact: true })
      .click();
    await expect(
      page.getByRole("heading", { name: "Position", exact: true }),
    ).toBeVisible();
    await stakeMobileTabs
      .getByRole("button", { name: "Rewards", exact: true })
      .click();
    await expect(
      page.getByRole("heading", { name: "BTC Rewards", exact: true }),
    ).toBeVisible();
  } else {
    await expect(
      page.getByRole("heading", { name: "Position", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("heading", { name: "BTC Rewards", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("region", { name: "Staking status bar", exact: true }),
    ).toBeVisible();
  }

  // Permanent Satcoin | FCOD asset switcher + xFCOD Share Vault + WCAG AA
  const stakeVaultTabs = page.getByRole("tablist", {
    name: "Select staking vault",
    exact: true,
  });
  await stakeVaultTabs.getByRole("tab", { name: "FCOD" }).click();
  if (isMobile) {
    await page
      .getByRole("group", { name: "Staking views", exact: true })
      .getByRole("button", { name: "Rewards", exact: true })
      .click();
  }
  await expect(
    page.getByRole("heading", { name: "Liquid xFCOD Vault", exact: true }),
  ).toBeVisible();
  const fcodA11y = await auditPageAccessibility(page, {
    checkContrast: true,
  });
  expect(fcodA11y.violations, "fcod stake a11y violations").toEqual([]);
  await stakeVaultTabs.getByRole("tab", { name: "Satcoin" }).click();
  if (isMobile) {
    await page
      .getByRole("group", { name: "Staking views", exact: true })
      .getByRole("button", { name: "Rewards", exact: true })
      .click();
  }
  await expect(
    page.getByRole("heading", { name: "BTC Rewards", exact: true }),
  ).toBeVisible();

  const stakeDetails = page.getByRole("group", {
    name: "Staking details",
    exact: true,
  });
  await stakeDetails
    .getByRole("button", { name: "Contracts", exact: true })
    .click();
  await stakeDetails.getByRole("button", { name: /Inflows/ }).click();

  if (isMobile) {
    await page
      .getByRole("group", { name: "Staking views", exact: true })
      .getByRole("button", { name: "Stake", exact: true })
      .click();
  }
  const stakeModeTabs = page.getByRole("group", {
    name: "Staking mode",
    exact: true,
  });
  await stakeModeTabs
    .getByRole("button", { name: "Unstake", exact: true })
    .click();
  await stakeModeTabs
    .getByRole("button", { name: "Stake", exact: true })
    .click();

  // Direct WCAG AA contrast check on #mine/stake
  const stakeA11y = await auditPageAccessibility(page, {
    checkContrast: true,
  });
  expect(stakeA11y.violations, "stake a11y violations").toEqual([]);

  // 5. The walletless composer must not expose the retired automation shortcut.
  await subnav.getByRole("button", { name: "Mine", exact: true }).click();
  if (isMobile) {
    await mobileViews
      .getByRole("button", { name: "Mine", exact: true })
      .click();
  }
  await expect(page.locator(".mine-bin-group i")).toHaveCount(80);
  await expect(
    page.getByRole("button", { name: /Keeper Active/i }),
  ).toHaveCount(0);

  await expect(
    page.getByRole("button", { name: "Mining tasks", exact: true }),
  ).toHaveCount(0);
  await expect(
    page.getByRole("button", { name: "Add mining wallet", exact: true }),
  ).toBeVisible();

  // 6. Dark mode WCAG AA + zero errors / zero external requests / zero overflow.
  const report = await auditPageAccessibility(page, { checkContrast: true });
  expect(report.violations, "dark mode a11y violations").toEqual([]);
  expect(external, "zero external network requests").toEqual([]);
  expect(errors, "zero console/page errors").toEqual([]);
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
    `${isMobile ? "mobile" : "desktop"} #mine overflow check`,
  ).toBe(true);
});

test("Sovereign 3-Stage Mining Lifecycle (#mine): Stop & Reconcile -> Stage 0 Activate -> Resume live terminal", async ({
  page,
  isMobile,
}) => {
  test.skip(isMobile, "Desktop top bar lifecycle check");
  test.setTimeout(90000);
  page.setDefaultTimeout(12000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);

  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });

  await page.goto(`${url}/#mine`);
  const stopBtn = page.getByRole("button", {
    name: "Stop Mining",
    exact: true,
  });
  await expect(stopBtn).toBeVisible();
  await stopBtn.click();

  const stopDialog = page.getByRole("dialog", {
    name: "Stop Mining & Reconcile",
  });
  await expect(stopDialog).toBeVisible();
  await expect(
    stopDialog.getByText("Active Sessions", { exact: true }),
  ).toBeVisible();
  await stopDialog
    .getByRole("button", { name: "Stop Mining Completely", exact: true })
    .click();

  await expect(page.getByText(/Price Feed Off/i)).toBeVisible();
  const activateBtn = page.getByRole("button", {
    name: "Activate Mining",
    exact: true,
  });
  await expect(activateBtn).toHaveCount(1);
  await expect(activateBtn).toBeVisible();
  await activateBtn.click();

  await expect(
    page.getByRole("button", { name: "Stop Mining", exact: true }),
  ).toBeVisible();
  await expect(page.getByText(/Price feed off/i)).not.toBeVisible();
  const mineStatusBar = page.getByRole("region", {
    name: "Mining status bar",
    exact: true,
  });
  await expect(
    mineStatusBar.locator('[data-status-id="oracle"] svg').first(),
  ).toBeVisible();
  await expect(mineStatusBar.locator('[data-status-id="core"]')).toHaveCount(0);
  expect(errors, "zero console/page errors during lifecycle toggle").toEqual(
    [],
  );
});

async function startDevnetRpcStub(): Promise<{
  baseUrl: string;
  close: () => Promise<void>;
}> {
  const srv = createServer((req, res) => {
    let body = "";
    req.setEncoding("utf8");
    req.on("data", (chunk) => {
      body += chunk;
    });
    req.on("end", () => {
      let rpc: { id?: unknown; method?: string } = {};
      try {
        rpc = JSON.parse(body || "{}");
      } catch {
        rpc = {};
      }
      let result: unknown = null;
      switch (rpc.method) {
        case "getGenesisHash":
          result = "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG";
          break;
        case "getSlot":
          result = 380000000;
          break;
        case "getBalance":
          result = { context: { slot: 380000000 }, value: 0 };
          break;
        case "getTokenAccountsByOwner":
          result = { context: { slot: 380000000 }, value: [] };
          break;
        case "getLatestBlockhash":
          result = {
            context: { slot: 380000000 },
            value: {
              blockhash: "11111111111111111111111111111111",
              lastValidBlockHeight: 380000100,
            },
          };
          break;
        case "getRecentPrioritizationFees":
        case "getSignaturesForAddress":
          result = [];
          break;
      }
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ jsonrpc: "2.0", id: rpc.id ?? 1, result }));
    });
  });
  await new Promise<void>((resolve, reject) => {
    srv.once("error", reject);
    srv.listen(0, "127.0.0.1", () => resolve());
  });
  const addr = srv.address() as AddressInfo;
  const baseUrl = `http://127.0.0.1:${addr.port}`;
  ownedFixtureOrigins.add(baseUrl);
  return {
    baseUrl,
    close: () =>
      new Promise<void>((resolve) => {
        srv.close(() => resolve());
      }),
  };
}

async function completeMineStepUpIfOpen(page: Page) {
  const stepUpInput = page.getByLabel("Owner Password", { exact: true });
  try {
    await stepUpInput.waitFor({ state: "visible", timeout: 2500 });
  } catch {
    return;
  }
  await stepUpInput.fill(fixturePassword);
  await page.getByRole("button", { name: "Verify & Execute" }).click();
}

test.describe("Wallet receipts", () => {
  test.use({ hasTouch: true });
  test(
    "Wave B (#mine): Unified wallet popover (1 -> N wallets), slim Limits modal enforcing bounded_auto, and Stake auto-stake switch",
    checkWalletReceipts,
  );
});
async function checkWalletReceipts({
  page,
  isMobile,
}: {
  page: Page;
  isMobile: boolean;
}) {
  test.skip(isMobile, "Desktop wallet popover & stake flow");
  test.setTimeout(90000);
  page.setDefaultTimeout(12000);
  await stop();
  await start(true, "127.0.0.1:0", "local", true);
  const rpcStub = await startDevnetRpcStub();
  try {
    const errors: string[] = [];
    page.on("pageerror", (e) => errors.push(e.message));
    page.on("console", (m) => {
      if (m.type() === "error" && !m.text().includes("403 (Forbidden)")) {
        errors.push(m.text());
      }
    });

    await page.goto(url);
    const claim = JSON.parse(
      await readFile(join(dir, "claim-code.json"), "utf8"),
    );
    await openOwnerSetup(page, claim.code);
    await revealControl(page, page.getByLabel("Create owner password"), "");
    await page.getByLabel("Create owner password").fill(fixturePassword);
    await page.getByRole("button", { name: "Claim workspace" }).click();
    await expect(
      page.getByRole("button", { name: "Sign out", exact: true }),
    ).toBeVisible();

    await page.goto(`${url}/#mine`);
    const token = await page.evaluate(() =>
      sessionStorage.getItem("fased.core.session.v1"),
    );
    expect(token).toBeTruthy();
    const authHeaders = {
      Authorization: `Bearer ${token}`,
      Origin: url,
    };
    const authState = (await (
      await page.request.get(`${url}/api/v1/auth/state`, {
        headers: authHeaders,
      })
    ).json()) as { csrfToken: string };
    const mutHeaders = {
      ...authHeaders,
      "X-CSRF-Token": authState.csrfToken,
    };

    // Seed first mining wallet -> unified popover must work identically with 1 wallet.
    const createA = await page.request.post(`${url}/api/v1/wallets/create`, {
      headers: mutHeaders,
      data: {
        name: "Alpha Miner",
        role: "mining",
        rpcUrl: `${rpcStub.baseUrl}/devnet`,
      },
    });
    expect(
      createA.ok(),
      `createA ${createA.status()}: ${await createA.text()}`,
    ).toBe(true);
    const bodyA = (await createA.json()) as {
      wallet: { id: string };
      miningActivationPending?: boolean;
    };
    expect(bodyA.miningActivationPending).toBe(true);

    await expect(
      page.getByRole("button", { name: "Refresh round telemetry" }),
    ).toHaveCount(0);
    await page.reload();
    const walletPill = page.getByRole("button", {
      name: "Mining wallet",
      exact: true,
    });
    await expect(walletPill).toBeVisible();
    await expect(walletPill).toContainText("Alpha Miner");

    // Open unified popover with 1 wallet
    await walletPill.click();
    const menu1 = page.getByRole("menu", {
      name: "Mining wallets",
      exact: true,
    });
    await expect(menu1).toBeVisible();
    await expect(
      menu1.getByRole("menuitemradio", { name: /Alpha Miner/ }),
    ).toBeVisible();
    await expect(
      menu1.getByRole("menuitem", { name: "+ Add Mining Wallet", exact: true }),
    ).toBeVisible();
    await expect(
      menu1.getByRole("menuitem", { name: "Open in Wallets", exact: true }),
    ).toBeVisible();
    await menu1.getByRole("menuitem", { name: "Limits", exact: true }).click();

    const limitsDialog = page.getByRole("dialog", {
      name: "Mining Wallet Limits",
    });
    await expect(limitsDialog).toBeVisible();
    await expect(limitsDialog.getByText(/Alpha Miner/)).toBeVisible();
    await expect(limitsDialog.getByText(/Active Mining Wallet/)).toHaveCount(0);
    await expect(
      limitsDialog.getByText(/Auto-claim settled rewards/),
    ).toHaveCount(0);
    await expect(
      limitsDialog.getByText(/Auto-stake newly claimed WENSAT/),
    ).toHaveCount(0);
    await expect(limitsDialog.getByText(/Backup round settlement/)).toHaveCount(
      0,
    );
    await expect(limitsDialog.getByText(/Enable Mainnet mining/)).toHaveCount(
      0,
    );
    await expect(limitsDialog.getByText(/Devnet Program Profile/)).toHaveCount(
      0,
    );
    await expect(
      limitsDialog.getByRole("button", { name: "Test RPC" }),
    ).toHaveCount(0);
    await expect(
      limitsDialog.getByRole("button", { name: "Stop Mining" }),
    ).toHaveCount(0);

    await limitsDialog.getByLabel("Max SOL / Round").fill("0.25");
    await limitsDialog.getByLabel("Max SOL / Day").fill("2.5");
    await limitsDialog
      .getByRole("button", { name: "Save Limits", exact: true })
      .click();
    await completeMineStepUpIfOpen(page);
    await expect(limitsDialog).not.toBeVisible();

    // Verify Save Limits automatically activated bounded_auto + autoConfirmManual + autoClaim.
    const walletsAfterA = await (
      await page.request.get(`${url}/api/v1/wallets`, { headers: authHeaders })
    ).json();
    const alphaSaved = walletsAfterA.wallets.find(
      (w: { id: string }) => w.id === bodyA.wallet.id,
    );
    expect(alphaSaved.policy.approvalMode).toBe("bounded_auto");
    expect(alphaSaved.policy.autoConfirmManual).toBe(true);
    expect(alphaSaved.policy.mining.autoClaim).toBe(true);
    expect(alphaSaved.policy.mining.maxSolPerRoundLamports).toBe("250000000");

    // Seed second mining wallet and verify clean switching + Stake auto-stake toggle.
    const createB = await page.request.post(`${url}/api/v1/wallets/create`, {
      headers: mutHeaders,
      data: {
        name: "Beta Miner",
        role: "mining",
        rpcUrl: `${rpcStub.baseUrl}/devnet`,
      },
    });
    expect(
      createB.ok(),
      `createB ${createB.status()}: ${await createB.text()}`,
    ).toBe(true);
    const bodyB = (await createB.json()) as { wallet: { id: string } };

    await page.reload();
    await walletPill.click();
    const menu2 = page.getByRole("menu", {
      name: "Mining wallets",
      exact: true,
    });
    await expect(
      menu2.getByRole("menuitemradio", { name: /Beta Miner/ }),
    ).toBeVisible();
    await menu2.getByRole("menuitemradio", { name: /Beta Miner/ }).click();
    await expect(walletPill).toContainText("Beta Miner");

    // Opening Limits after switching shows Beta Miner's default 0.5 SOL limit (not Alpha's 0.25).
    await walletPill.click();
    await page
      .getByRole("menu", { name: "Mining wallets", exact: true })
      .getByRole("menuitem", { name: "Limits", exact: true })
      .click();
    await expect(limitsDialog.getByLabel("Max SOL / Round")).toHaveValue(
      "0.50",
    );
    await limitsDialog.getByRole("button", { name: "Close dialog" }).click();

    // Use both disposable wallets to verify the current strategy entry point
    // and principal cap without granting a pending wallet any authority.
    await page
      .getByRole("navigation", { name: "Mining workspace tabs" })
      .getByRole("button", { name: "Strategies", exact: true })
      .click();
    await page
      .getByRole("button", { name: "Automate Balanced Wide", exact: true })
      .first()
      .click();
    const draft = page.getByRole("dialog", { name: "New Mining Task" });
    await draft.getByLabel("Multiple wallets").check();
    await expect(draft.getByLabel("Include Beta Miner")).toBeChecked();
    await expect(draft.getByLabel("Include Beta Miner")).toBeDisabled();
    await draft.getByLabel("Include Alpha Miner").check();
    for (const name of ["Alpha Miner", "Beta Miner"]) {
      await draft.getByLabel(name + " SOL per round").fill("0.06");
    }
    await expect(draft.getByLabel("Scheduled rounds")).toHaveValue("2");
    await expect(draft.getByLabel("Group principal (SOL)")).toHaveValue("0.24");
    await expect(draft).toContainText("2 wallets · 0.12 SOL per round");
    await draft.getByLabel("Group principal (SOL)").fill("0.119999999");
    await expect(
      draft.getByRole("button", { name: "Create & Activate" }),
    ).toBeDisabled();
    await draft.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(draft).toBeHidden();

    // A receipt arrived during Strategies, with no replayed socket event.
    // Returning must refresh only the selected wallet, without a page reload.
    let reads = 0;
    let release!: () => void;
    let held = new Promise<void>((resolve) => {
      release = resolve;
    });
    await page.route("**/mining/portfolio?**", async (route) => {
      const id = new URL(route.request().url()).searchParams.get("walletId");
      if (id !== bodyB.wallet.id) return route.continue();
      const response = await route.fetch();
      const body = await response.json();
      reads++;
      await held;
      await route.fulfill({
        response,
        json: {
          ...body,
          claimItems: [
            {
              roundSlot: 2668,
              shardId: 0,
              page: 0,
              entryRow: 0,
              selection: 1,
              selectionCode: "B",
              solLamports: "0",
              satAtoms: "342195534",
              vestedSatAtoms: "342195534",
              btcAtoms: "0",
              solClaimed: true,
              btcClaimed: true,
              stakedSol: 0.010002,
            },
          ],
          archivedRounds: [
            {
              roundSlot: 2668,
              start: 1797395400,
              winningRange: 1,
              moveBps: -10,
              stakeSol: 0.06,
              returnedSol: 0.05521801,
              entries: 5,
              exactHits: 1,
              completePrincipal: true,
              stakeLamports: "60000000",
              returnedLamports: "55218010",
              fallbackPaidLamports: "3407026",
              rangeStakeLamports: [
                "10002000",
                "10002000",
                "10002000",
                "19284000",
                "10710000",
              ],
              satAtoms: "342195534",
              btcAtoms: "0",
              satAwarded: 0.342195534,
              btcAwarded: 0,
            },
          ],
        },
      });
    });
    await page
      .getByRole("navigation", { name: "Mining workspace tabs" })
      .getByRole("button", { name: "Mine", exact: true })
      .click();
    try {
      await expect.poll(() => reads, { timeout: 3500 }).toBeGreaterThan(0);
      await page.getByRole("tab", { name: /^Active/ }).click();
      await expect(
        page.getByText(/Beta Miner · Refreshing history/),
      ).toBeVisible({ timeout: 2500 });
      await expect(page.getByRole("tab", { name: /^Rounds/ })).toHaveText(
        "Rounds",
      );
    } finally {
      release();
    }
    await expect(page.getByText(/Beta Miner · History loaded/)).toBeVisible();
    await page.getByRole("tab", { name: /^Rounds/ }).click();
    await expect(
      page.getByRole("button", { name: "#2668", exact: true }),
    ).toBeVisible();
    await expect(
      page
        .getByTitle(/Returned 0\.058625036 SOL including 0\.003407026 SOL/)
        .first(),
    ).toBeVisible();

    // A populated count from an earlier visit must disappear before the new response.
    const roundsTab = page.getByRole("tab", { name: /^Rounds/ });
    const nav = page.getByRole("navigation", { name: "Mining workspace tabs" });
    await expect(roundsTab).toHaveText("Rounds1");
    await nav.getByRole("button", { name: "Strategies", exact: true }).click();
    held = new Promise<void>((resolve) => {
      release = resolve;
    });
    try {
      await nav.getByRole("button", { name: "Mine", exact: true }).click();
      await expect(roundsTab).toHaveText("Rounds");
    } finally {
      release();
    }
    await expect(roundsTab).toHaveText("Rounds1");
    await roundsTab.click();

    const requests: string[] = [];
    await page.route("**/mining/claim**", async (route) => {
      requests.push(route.request().method());
      await route.abort();
    });
    await page.getByRole("button", { name: "Unclaimed", exact: true }).click();
    await expect(
      page.getByRole("button", { name: /Claim #2668 · Beta Miner/ }),
    ).toBeVisible();
    const reward = page.getByRole("button", {
      name: /View reward details for #2668/,
    });
    for (const action of ["keyboard", "click", "touch"]) {
      if (action === "keyboard") await reward.press("Enter");
      else if (action === "click") await reward.click();
      else await reward.tap();
      const receipt = page.getByRole("region", { name: "Settled round #2668" });
      await expect(receipt).toContainText("Beta Miner");
      await expect(receipt).toContainText("0.019284 SOL");
      await expect(receipt).toContainText("0.010002 SOL");
      expect(requests).toEqual([]);
      await page.getByRole("button", { name: "Live round →" }).click();
      await expect(receipt).toHaveCount(0);
    }
    await page.unroute("**/mining/portfolio?**");
    // Put the same settled slot under each disposable wallet. Distinct
    // fallback receipts must survive comparison and must never trigger a claim.
    const matchSlot = Math.floor(Date.now() / 600000) - 4;
    await page.route("**/mining/portfolio?**", async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      const alpha = body.walletId === bodyA.wallet.id;
      await route.fulfill({
        response,
        json: {
          ...body,
          balancesReady: true,
          source: "fixture",
          solBalanceLamports: "1200000000",
          satBalanceAtoms: "342195534",
          btcBalanceAtoms: "1",
          claimItems: [],
          settledItems: [],
          history: [],
          archivedRounds: [
            {
              roundSlot: matchSlot,
              start: matchSlot * 600,
              entries: 5,
              completePrincipal: true,
              stakeLamports: "60000000",
              returnedLamports: "55435655",
              fallbackPaidLamports: alpha ? "3250321" : "3250322",
              rangeStakeLamports: [
                "10002000",
                "10002000",
                "10002000",
                "19284000",
                "10710000",
              ],
              satAtoms: "342195534",
              btcAtoms: "0",
              satAwarded: 0.342195534,
              btcAwarded: 0,
            },
          ],
          executions: [
            {
              roundSlot: matchSlot,
              walletId: body.walletId,
              cluster: "devnet",
              signature: "fixture-" + body.walletId,
              kind: "commit",
              status: "confirmed",
              slot: 100,
              committedLamports: "60000000",
              feeLamports: "26000",
              rentDepositedLamports: "6509600",
              rentRefundedLamports: "0",
              satDeltaAtoms: "0",
              btcDeltaAtoms: "0",
            },
          ],
        },
      });
    });
    const miningTabs = page.getByRole("navigation", {
      name: "Mining workspace tabs",
    });
    for (const [name, action] of [
      ["Assets", "Wallet balances & returns"],
      ["Portfolio", "All mining wallets"],
      ["Strategies", "Compare with wallet results"],
    ] as const) {
      await miningTabs.getByRole("button", { name, exact: true }).click();
      await page.getByRole("button", { name: action, exact: true }).click();
      const overview = page.getByRole("dialog", {
        name:
          name === "Strategies"
            ? "Backtest vs wallet results"
            : "Mining wallets",
      });
      await expect(overview).toContainText("2 of 2 wallets");
      await expect(
        overview.getByRole("row", { name: /Net after fees/ }),
      ).toContainText("−0.002680047");
      await expect(
        overview.getByRole("row", { name: /Verified return/ }),
      ).toContainText("0.117371953");
      await expect(
        overview.getByRole("row", { name: /Rent deposited/ }),
      ).toContainText("0.0130192");
      if (name === "Strategies") {
        await expect(
          overview.getByRole("row", { name: /Actual D/ }),
        ).toContainText("0.038568");
        await expect(
          overview.getByRole("row", { name: /Simulated return/ }),
        ).toContainText("≈");
      }
      await overview.getByRole("button", { name: "Close dialog" }).click();
    }
    expect(requests).toEqual([]);
    await page.unroute("**/mining/portfolio?**");
    // Verify Auto-stake claimed WENSAT lives in #mine -> Stake and persists on Beta Miner.
    await page
      .getByRole("navigation", { name: "Mining workspace tabs", exact: true })
      .getByRole("button", { name: "Stake", exact: true })
      .click();
    const autoStakeSwitch = page.getByRole("switch", {
      name: /Auto-stake claimed WENSAT/,
    });
    await expect(autoStakeSwitch).toBeVisible();
    await expect(autoStakeSwitch).toHaveAttribute("aria-checked", "false");
    await autoStakeSwitch.click();
    await completeMineStepUpIfOpen(page);
    await expect(autoStakeSwitch).toHaveAttribute("aria-checked", "true");

    const walletsAfterB = await (
      await page.request.get(`${url}/api/v1/wallets`, { headers: authHeaders })
    ).json();
    const betaSaved = walletsAfterB.wallets.find(
      (w: { id: string }) => w.id === bodyB.wallet.id,
    );
    expect(betaSaved.policy.mining.autoStakeWensat).toBe(true);
    expect(betaSaved.policy.approvalMode).toBe("bounded_auto");
    // A successful HTTP response without a confirmed pause is still a failure.
    // All mutations terminate at the fixture. Keep unrelated tasks untouched.
    const mockMembers = [bodyA.wallet, bodyB.wallet, bodyB.wallet].map(
      (wallet, index) => ({
        id: "isolated-" + index,
        name: ["Alpha task", "Beta task", "Unrelated task"][index],
        goalDomain: "mining",
        status: "active",
        swarmGroupId: index === 2 ? "mine_elsewhere" : "mine_pair",
        executionBinding: {
          cluster: "devnet",
          walletHandle: "@wallet:" + wallet.id,
        },
        constraints: { maxSpendLamports: 60000000 },
        runCount: 1,
      }),
    );
    const pauses: string[] = [];
    await page.route("**/tasks?goal=mining**", (route) =>
      route.fulfill({
        json: {
          tasks: mockMembers.filter(
            (t) =>
              !route.request().url().includes("status=active") ||
              t.status === "active",
          ),
        },
      }),
    );
    await page.route("**/tasks/*/pause", async (route) => {
      const id = new URL(route.request().url()).pathname.split("/").at(-2)!;
      pauses.push(id);
      const task = mockMembers.find((t) => t.id === id)!;
      if (id !== "isolated-1" || pauses.filter((x) => x === id).length > 1)
        task.status = "paused";
      await route.fulfill({ json: { task } });
    });
    await page.reload();
    await page
      .getByRole("navigation", { name: "Mining workspace tabs" })
      .getByRole("button", { name: "Mine", exact: true })
      .click();
    await page.getByRole("tab", { name: "Active", exact: true }).click();
    const group = page.getByText(/Alpha task ·/).locator("..");
    await group.getByRole("button", { name: "Pause group" }).click();
    await expect(
      page.getByText(/Could not confirm pause for Beta task/).first(),
    ).toBeVisible();
    expect([...pauses].sort()).toEqual(["isolated-0", "isolated-1"]);
    await expect(
      group.getByRole("button", { name: "Pause Alpha Miner" }),
    ).toHaveCount(0);
    await group.getByRole("button", { name: "Pause Beta Miner" }).click();
    await expect(
      group.getByRole("button", { name: "Pause group" }),
    ).toHaveCount(0);
    expect(pauses).toHaveLength(3);
    expect(pauses[2]).toBe("isolated-1");
    expect(errors, "zero console/page errors in Wave B test").toEqual([]);
  } finally {
    await rpcStub.close();
  }
}
