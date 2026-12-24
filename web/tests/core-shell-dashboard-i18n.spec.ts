import { openOwnerSetup } from "../../scripts/fixture-owner-setup.mjs";
import { expect, test, type Page } from "@playwright/test";
import { spawn } from "node:child_process";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { once } from "node:events";
import {
  installCoreFixture,
  captureScreenshot,
  exec,
  binary,
  fixturePassword,
  ownedFixtureOrigins,
  dir,
  url,
  start,
  stop,
} from "./helpers/core-fixture.ts";

installCoreFixture();

test("Dashboard loads live command overview, recovers from outage, and enforces WEN Muted Pro geometry", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(60000);
  page.setDefaultTimeout(10000);
  let unavailable = true;
  await page.route("**/api/v1/wallets", async (route) => {
    if (unavailable && route.request().method() === "GET")
      await route.fulfill({
        status: 503,
        contentType: "application/json",
        body: JSON.stringify({ error: "Controlled workspace outage" }),
      });
    else await route.continue();
  });
  await page.goto(url + "/#overview");
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  const board = page.getByTestId("overview-terminal-grid");
  await expect(board).toBeVisible();
  const dashboard = page.locator(".dash-screen");
  const errorToast = page.locator(".f-ntf-toast.is-error").first();
  await expect(errorToast).toContainText("Dashboard data unavailable");
  await expect(dashboard.locator(".ov-error-banner")).toHaveCount(0);
  unavailable = false;
  await errorToast.getByRole("button", { name: "Reload", exact: true }).click();
  await expect(errorToast).toHaveCount(0);
  await expect(
    page.locator('.shell-top-nav > a[href="#overview"]'),
  ).toHaveCount(0);
  const profileHeaders = async () => {
    const token = await page.evaluate(() =>
      sessionStorage.getItem("fased.core.session.v1"),
    );
    return { Authorization: `Bearer ${token}` };
  };
  const originalProfiles = await (
    await page.request.get(url + "/api/v1/agents/v2/profiles", {
      headers: await profileHeaders(),
    })
  ).json();
  await expect(board.locator('[data-section="wallets"]')).toBeVisible();
  await expect(board.locator('[data-section="mining"]')).toBeVisible();
  await expect(board.locator('[data-section="trading"]')).toBeVisible();
  await expect(board.locator('[data-section="tasks"]')).toBeVisible();
  await expect(board.locator('[data-section="news"]')).toBeVisible();
  expect(
    await (
      await page.request.get(url + "/api/v1/agents/v2/profiles", {
        headers: await profileHeaders(),
      })
    ).json(),
  ).toEqual(originalProfiles);
  await expect(page.locator("#shell-rail")).toHaveCount(0);
  if (isMobile) {
    await page.getByRole("button", { name: "Menu", exact: true }).click();
    await page
      .locator("#shell-mobile-menu")
      .getByRole("link", { name: "Chat", exact: true })
      .click();
  } else {
    await page
      .getByRole("navigation", { name: "Main navigation", exact: true })
      .getByRole("link", { name: "Chat", exact: true })
      .click();
  }
  await page.getByRole("link", { name: "Fased", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Dashboard", exact: true }),
  ).toBeVisible();
  const geometry = await page.evaluate(() => {
    const style = (selector: string) =>
      getComputedStyle(document.querySelector(selector)!);
    return {
      viewport: { width: innerWidth, height: innerHeight },
      headerHeight: document
        .querySelector(".shell-header")!
        .getBoundingClientRect().height,
      navFontSize: style(".shell-top-nav > a").fontSize,
      paneCount: document.querySelectorAll(".fased-tg-tile").length,
      surface: style(".fased-tg-tile").backgroundColor,
      borderWidth: style(".fased-tg-tile").borderTopWidth,
      overflowX: document.documentElement.scrollWidth - innerWidth,
      font: style(".shell-header").fontFamily,
    };
  });
  expect(geometry.paneCount).toBe(5);
  expect(geometry.surface).toBe("rgb(15, 18, 24)");
  expect(geometry.borderWidth).toBe("0px");
  expect(geometry.overflowX).toBeLessThanOrEqual(1);
  if (!isMobile) {
    expect(geometry.headerHeight).toBe(56);
    expect(geometry.navFontSize).toBe("14px");
  }

  // Verify composable Home (#overview) TerminalGrid: Templates popover, Trader + News panes, + Add Pane, Custom Template & Reset.
  await page.getByTestId("overview-templates-btn").click();
  await expect(page.getByTestId("overview-templates-menu")).toBeVisible();
  await expect(page.getByTestId("overview-reset-layout-btn")).toBeVisible();
  await page.getByTestId("overview-template-trader_news").click();
  await expect(page.getByTestId("news-trade-bridge-chart")).toBeVisible();
  await expect(page.getByTestId("news-trade-bridge-ticket")).toBeVisible();
  await expect(page.getByTestId("trade-bridge-pane-news_wire")).toBeVisible();
  await expect(page.getByTestId("trade-bridge-pane-calendar")).toBeVisible();

  await page.getByTestId("overview-add-pane-btn").click();
  await expect(page.getByTestId("overview-add-pane-drawer")).toBeVisible();
  await expect(page.getByTestId("overview-add-pane-live_tv")).toHaveCount(0);
  await page.getByTestId("overview-add-pane-news_heatmap").click();
  await expect(
    page.getByTestId("trade-bridge-pane-news_heatmap"),
  ).toBeVisible();
  await expect(page.locator("iframe")).toHaveCount(0);

  await page.getByTestId("overview-templates-btn").click();
  await page.getByTestId("overview-save-template-btn").click();
  await page.getByTestId("overview-save-template-input").fill("Home Desk");
  await page.getByTestId("overview-save-template-submit").click();
  await expect(
    page.getByTestId("overview-custom-templates-list"),
  ).toContainText("Home Desk");
  await page.getByTestId("overview-reset-layout-btn").click();
  await expect(page.getByTestId("trade-bridge-pane-news_heatmap")).toHaveCount(
    0,
  );

  // Verify Miner + Markets template mounts live modular #mine panes inside #overview.
  await page.getByTestId("overview-templates-btn").click();
  await page.getByTestId("overview-template-miner_markets").click();
  await expect(page.getByTestId("overview-mine-bridge-chart")).toBeVisible();
  await expect(page.getByTestId("overview-mine-bridge-composer")).toBeVisible();
  await expect(page.getByTestId("overview-mine-bridge-depth")).toBeVisible();
  await expect(
    page.locator('[data-testid="overview-mine-bridge-depth"] .mine-depth-rail'),
  ).toBeVisible();

  await page.getByTestId("overview-templates-btn").click();
  await page.getByTestId("overview-template-overview").click();
  await expect(board.locator('[data-section="wallets"]')).toBeVisible();
  await expect(board.locator('[data-section="news"]')).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth - innerWidth,
    ),
  ).toBeLessThanOrEqual(1);
  await mkdir(resolve(".evidence/b02-workspace"), { recursive: true });
  await writeFile(
    resolve(
      `.evidence/b02-workspace/geometry-${isMobile ? "mobile" : "desktop"}.json`,
    ),
    JSON.stringify(geometry, null, 2),
  );
  await captureScreenshot(page, {
    path: `.evidence/dashboard-home-${isMobile ? "mobile" : "desktop"}.png`,
    fullPage: true,
  });
});

test("ordinary customer pages exclude test tools and connect Dashboard accounts", async ({
  page,
}) => {
  test.setTimeout(60000);
  const external: string[] = [];
  await page.route("**/*", (route) => {
    if (!ownedFixtureOrigins.has(new URL(route.request().url()).origin)) {
      external.push(route.request().url());
      return route.abort();
    }
    return route.continue();
  });
  const link = (
    await exec(binary, ["setup-link", "--data-dir", dir])
  ).stdout.trim();
  await page.goto(link);
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();
  const initialHealth = await (
    await page.request.get(url + "/api/v1/health")
  ).json();
  expect(initialHealth.capabilities.aiFixture).toBeFalsy();
  await page.goto(url + "/#tasks");
  await expect(
    page.getByRole("button", { name: "New Task", exact: true }).first(),
  ).toBeVisible();
  await expect(
    page.locator(".schedule-behavior,.scheduled-ai-disclosure"),
  ).toHaveCount(0);
  await page.goto(url + "/#terminals/satcoin");
  await expect(page).toHaveURL(/#mine$/);
  await expect(
    page.getByRole("region", { name: "Mine", exact: true }),
  ).toBeVisible();
  await expect(
    page.locator(
      ".terminal-card,.terminal-workspace,.wen-paper-journey,.session-rehearsal,.session-automatic",
    ),
  ).toHaveCount(0);
  await page.goto(url + "/#terminals/hyperliquid");
  await expect(page).toHaveURL(/#trade$/);
  await expect(
    page.locator(
      ".terminal-card,.terminal-workspace,.wen-paper-journey,.session-rehearsal,.session-automatic",
    ),
  ).toHaveCount(0);
  await page.goto(url + "/#terminals");
  await expect(page).toHaveURL(/#trade$/);
  await page.goto(url + "/#wallets/overview");
  await expect(page.locator(".account-advanced")).toHaveCount(0);
  await expect(
    page.getByLabel("Disposable public key (64 lowercase hex)"),
  ).toHaveCount(0);
  await page.evaluate(async () => {
    const token = sessionStorage.getItem("fased.core.session.v1") || "";
    const auth = await (
      await fetch("/api/v1/auth/state", {
        headers: { Authorization: "Bearer " + token },
      })
    ).json();
    await fetch("/api/v1/wallets/attach", {
      method: "POST",
      headers: {
        Authorization: "Bearer " + token,
        "Content-Type": "application/json",
        "X-CSRF-Token": auth.csrfToken || "",
      },
      body: JSON.stringify({
        name: "Saved watch wallet",
        custody: "watch_only",
        role: "watch",
        publicKey: "So11111111111111111111111111111111111111112",
        rpcUrl: "https://api.devnet.solana.com",
      }),
    });
  });
  await page.goto(url + "/#overview");
  await expect(page.locator('[data-section="wallets"]')).toContainText(
    "Saved watch wallet",
  );
  await page.locator('[data-section="wallets"] .dash-row').first().click();
  await expect(page).toHaveURL(/#wallets\/overview$/);
  for (const [name, route] of [
    ["dashboard", "overview"],
    ["providers", "providers"],
    ["data", "data/exchanges"],
    ["notifications", "notifications/inbox"],
    ["agents", "chat/agents"],
    ["chat", "chat"],
    ["tasks", "tasks"],
    ["news", "news"],
    ["wallets", "wallets/overview"],
    ["onchain", "terminals/jupiter"],
    ["mining", "mine"],
    ["hyperliquid", "terminals/hyperliquid"],
    ["activity", "activity"],
    ["settings", "settings"],
  ]) {
    await page.goto(url + "/#" + route);
    await expect(page.locator("main")).toBeVisible();
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBe(true);
    await captureScreenshot(page, {
      path: `.evidence/customer-ui-closure/${test.info().project.name}-${name}.png`,
      fullPage: true,
    });
  }
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Sign out", exact: true }).click();
  await expect(page.getByText("Saved account", { exact: true })).toHaveCount(0);
  expect(external).toEqual([]);
});

test("unified bottom-left Settings modal switches tabs cleanly without overflow", async ({
  page,
  isMobile,
}) => {
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto(url + "/#overview");
  await openOwnerSetup(
    page,
    JSON.parse(await readFile(join(dir, "claim-code.json"), "utf8")).code,
  );
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();

  await expect(page.locator("html")).toHaveCSS(
    "background-color",
    "rgb(10, 12, 16)",
  );

  await page.getByRole("button", { name: "Settings", exact: true }).click();

  const dialog = page.getByRole("dialog", {
    name: /Settings \//,
  });
  await expect(dialog).toBeVisible();

  for (const tabName of [
    "Shortcuts",
    "Security",
    "Updates",
    "System",
    "General",
  ]) {
    await dialog
      .locator(".settings-modal-tabs")
      .getByRole("button", { name: tabName, exact: true })
      .click();
    await expect(dialog.locator(".dialog-heading h2")).toContainText(tabName);
    expect(
      await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth + 1),
    ).toBe(true);
  }

  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
});

test("Step 6 hidden News wire waits for visibility and recovers on return", async ({
  page,
}) => {
  let reads = 0;
  await page.route("**/api/v1/intel/events?*", async (route) => {
    const wire =
      new URL(route.request().url()).searchParams.get("limit") === "80";
    if (wire) reads++;
    await route.fulfill({
      json: {
        events: wire
          ? [
              {
                id: "source-local",
                lane: "fast",
                title: "Local visibility test",
                sourceName: "Fixture",
                publishedAt: 1700000000,
                tickers: [],
              },
            ]
          : [],
        count: wire ? 1 : 0,
      },
    });
  });
  await page.goto(url + "/#overview");
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await page.getByTestId("overview-templates-btn").click();
  const visibility = async (hidden: boolean) =>
    page.evaluate((h) => {
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        value: h ? "hidden" : "visible",
      });
      Object.defineProperty(document, "hidden", {
        configurable: true,
        value: h,
      });
      document.dispatchEvent(new Event("visibilitychange"));
    }, hidden);
  await visibility(true);
  await page.getByTestId("overview-template-trader_news").click();
  const wire = page.getByTestId("trade-bridge-pane-news_wire");
  await expect(wire).toBeVisible();
  await wire.getByRole("button", { name: "All", exact: true }).click();
  expect(reads).toBe(0);
  await visibility(false);
  await expect(wire.getByText("Local visibility test")).toBeVisible();
  const filter = wire.getByRole("button", { name: "Signal", exact: true });
  await filter.click();
  await expect(filter).toHaveAttribute("aria-pressed", "true");
  await expect(wire.getByText("Local visibility test")).toBeVisible();
  const first = reads;
  await visibility(true);
  await expect(wire.getByText("Local visibility test")).toHaveCount(0);
  expect(reads).toBe(first);
  await visibility(false);
  await expect(filter).toHaveAttribute("aria-pressed", "true");
  await wire.getByRole("button", { name: "All", exact: true }).click();
  await expect(wire.getByText("Local visibility test")).toBeVisible();
  expect(reads).toBe(first + 1);
});

test("Dashboard drops stale wallet and control state after a partial outage", async ({
  page,
}) => {
  let offline = false;
  const wallet = {
    id: "audit-wallet",
    name: "Coverage fixture",
    publicKey: "11111111111111111111111111111111",
    role: "trading",
    policy: {},
    rpc: { configured: true, cluster: "mainnet-beta" },
  };
  await page.route("**/api/v1/wallets", (route) =>
    offline
      ? route.fulfill({ status: 503, json: { error: "unavailable" } })
      : route.fulfill({ json: { wallets: [wallet] } }),
  );
  await page.route("**/api/v1/wallets/audit-wallet/balance", (route) =>
    route.fulfill({
      json: {
        walletId: wallet.id,
        cluster: wallet.rpc.cluster,
        publicKey: wallet.publicKey,
        sol: "7",
        lamports: "7000000000",
      },
    }),
  );
  await page.route("**/api/v1/automation/state", (route) =>
    offline
      ? route.fulfill({ status: 503, json: { error: "unavailable" } })
      : route.continue(),
  );
  await page.goto(url + "/#overview");
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  const total = page.locator('.dash-kpi[data-kpi="portfolio"] .dash-kpi-value');
  const refresh = page.locator('.dash-topbar button[aria-label="Refresh"]');
  const row = page
    .getByTestId("overview-terminal-grid")
    .locator('[data-section="wallets"] .dash-row');
  await expect(total).toHaveText("7 SOL");
  await expect(row).toContainText("Coverage fixture");
  offline = true;
  await refresh.click();
  await expect(page.locator(".f-ntf-toast.is-error").first()).toContainText(
    "Dashboard data unavailable",
  );
  await expect(total).toHaveText("—");
  await expect(row).toHaveCount(0);
  await expect(
    page.locator(".dash-auto-strip button.secondary"),
  ).toBeDisabled();
  offline = false;
  await refresh.click();
  await expect(total).toHaveText("7 SOL");
  await expect(page.locator(".dash-auto-strip button.secondary")).toBeEnabled();
});
