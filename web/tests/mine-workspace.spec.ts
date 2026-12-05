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
    await expect(telemetryBar).toContainText(/Pool .* \/ 5 SOL/);
    await expect(telemetryBar).toContainText(/Bounds ±/);
  }
  await expect(page.getByLabel(/BTC\/USD .* interactive chart/)).toBeVisible();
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

  // 2. Verify 38px hit-rate bar (5 clickable A-E buttons), Indicators (RSI 14), Pulse 24-round streak, & Technicals.
  const hitbarGroup = page.getByRole("group", {
    name: "Range distribution",
    exact: true,
  });
  await expect(hitbarGroup.locator("button")).toHaveCount(5);

  await page.getByRole("button", { name: /Timeframe/ }).click();
  await page
    .getByRole("menu", { name: "Select timeframe", exact: true })
    .getByRole("menuitemradio", { name: "1h", exact: true })
    .click();

  await page.getByRole("button", { name: /Indicators/ }).click();
  const indMenu = page.getByRole("menu", {
    name: "Toggle chart indicators",
    exact: true,
  });
  await indMenu.getByRole("menuitemcheckbox", { name: /RSI \(14\)/ }).click();
  await indMenu.getByRole("menuitemcheckbox", { name: /10m Avg Move/ }).click();
  await page.keyboard.press("Escape");

  await page.getByRole("button", { name: "Chart type", exact: true }).click();
  await page
    .getByRole("menu", { name: "Select chart style", exact: true })
    .getByRole("menuitemradio", { name: "Pulse", exact: true })
    .click();
  const streakGroup = page.getByRole("group", {
    name: "Jump chart to recent 10m round",
    exact: true,
  });
  await expect(streakGroup.locator("button")).toHaveCount(24);
  await page.getByRole("button", { name: "Chart type", exact: true }).click();
  await page
    .getByRole("menu", { name: "Select chart style", exact: true })
    .getByRole("menuitemradio", { name: "Technicals", exact: true })
    .click();
  await expect(
    page.getByText(/Relative Strength Index \(14\)|Collecting 1h bars/),
  ).toBeVisible();
  await page.getByRole("button", { name: "Chart type", exact: true }).click();
  await page
    .getByRole("menu", { name: "Select chart style", exact: true })
    .getByRole("menuitemradio", { name: "Candles", exact: true })
    .click();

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

  // Clicking 2r + Deposit 0.2 -> Mine creates a session and surfaces the receipt toaster.
  await roundsGroup.getByRole("button", { name: "2r", exact: true }).click();
  await page.getByLabel("Deposit amount in SOL", { exact: true }).fill("0.2");
  await page
    .getByRole("button", { name: /^Mine · (?:2r · )?0\.2 SOL/ })
    .first()
    .click();

  await expect(
    page.locator(".wrx-toast-stack .wrx-stack-toast").first(),
  ).toBeVisible();

  // Verify Stage 1 Bell Alerts popover & Display popover open cleanly
  await page.getByRole("button", { name: "Mining alerts history" }).click();
  await expect(
    page.getByRole("dialog", { name: "Mining alerts history" }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Terminal display settings" }).click();
  await expect(
    page.getByRole("dialog", { name: "Terminal display settings" }),
  ).toBeVisible();
  await page.keyboard.press("Escape");

  if (isMobile) {
    await mobileViews.getByRole("button", { name: /^Activity/ }).click();
  }

  const sessionsTable = page.getByRole("table", {
    name: "Mining sessions",
    exact: true,
  });
  await expect(sessionsTable).toContainText("tails");
  await sessionsTable
    .getByRole("button", { name: "Stop", exact: true })
    .first()
    .click();
  await expect(sessionsTable).toContainText("Stopped");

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

  // 5. Back to #mine: verify Mining Tasks icon modal (no Keeper Active pill or Self-Keeper jargon) & Single Wallet Policy modal.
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

  await page.getByRole("button", { name: "Mining tasks", exact: true }).click();
  await expect(
    page.getByRole("heading", {
      name: "Mining Tasks",
      exact: true,
    }),
  ).toBeVisible();
  await page.getByRole("button", { name: "+ New Task", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "New Mining Task", exact: true }),
  ).toBeVisible();
  await page.getByLabel("Task Name").fill("Cert Auto Tails");
  await page.getByRole("button", { name: "Create & Activate" }).click();

  const tasksDialog = page.getByRole("dialog", {
    name: "Mining Tasks",
  });
  await expect(
    tasksDialog.getByText("Cert Auto Tails", { exact: true }),
  ).toBeVisible();
  await tasksDialog
    .getByRole("button", { name: "Run task Cert Auto Tails", exact: true })
    .click();
  await tasksDialog
    .getByRole("button", { name: "Pause task Cert Auto Tails", exact: true })
    .click();
  await expect(tasksDialog.getByText("paused", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Close dialog" }).click();

  const walletPill = page.getByRole("button", {
    name: "Mining wallet",
    exact: true,
  });
  if ((await walletPill.count()) > 0) {
    await walletPill.click();
    await expect(
      page.getByRole("heading", {
        name: "Mining Wallet & Policy",
        exact: true,
      }),
    ).toBeVisible();
    await expect(
      page.getByText(/Auto-stake newly claimed WENSAT/),
    ).toBeVisible();
    await page.getByRole("button", { name: "Close dialog" }).click();
  }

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
  await expect(page.getByText(/Price Feed Off/i)).not.toBeVisible();
  await expect(
    page
      .getByRole("region", { name: "Mining status bar", exact: true })
      .locator(".wrx-tel-item")
      .first(),
  ).toHaveAttribute("title", /Price feed: (On|Stale)/i);
  expect(errors, "zero console/page errors during lifecycle toggle").toEqual(
    [],
  );
});
