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

test("Event triggers, Telegram controller, Alerts widget, zero secret leakage, and Dark/Light AA contrast", async ({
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

  // 1. Navigate to #tasks -> Triggers tab, create News & Price triggers via modal, evaluate, check Alerts, toggle pause/kill.
  await page.goto(`${url}/#tasks`);
  await page.getByRole("tab", { name: "Triggers", exact: true }).click();

  const panel = page.getByTestId("event-triggers-panel");
  await expect(panel).toBeVisible();
  await expect(panel.getByTestId("automation-state-badge")).toContainText(
    "Active",
  );

  // Create a News trigger (matches energy fixture event).
  await page.getByRole("button", { name: "New Trigger", exact: true }).click();
  let dlg = page.getByRole("dialog", { name: "New Trigger", exact: true });
  await expect(dlg).toBeVisible();
  await dlg
    .getByLabel("Trigger name", { exact: true })
    .fill("Energy Shock Monitor");
  await dlg.getByLabel("Trigger kind", { exact: true }).selectOption("news");
  await dlg.getByLabel("Category", { exact: true }).selectOption("energy");
  await dlg.getByLabel("Min priority (%)", { exact: true }).fill("50");
  await dlg.getByRole("button", { name: "Save trigger", exact: true }).click();
  await expect(dlg).toHaveCount(0);
  await expect(panel.getByTestId("triggers-list")).toContainText(
    "Energy Shock Monitor",
  );

  // Create a Price trigger (Hyperliquid BTC above 10).
  await page.getByRole("button", { name: "New Trigger", exact: true }).click();
  dlg = page.getByRole("dialog", { name: "New Trigger", exact: true });
  await expect(dlg).toBeVisible();
  await dlg.getByLabel("Trigger name", { exact: true }).fill("BTC Floor Guard");
  await dlg.getByLabel("Trigger kind", { exact: true }).selectOption("price");
  await dlg.getByLabel("Threshold", { exact: true }).fill("10");
  await dlg.getByRole("button", { name: "Save trigger", exact: true }).click();
  await expect(dlg).toHaveCount(0);
  await expect(panel.getByTestId("triggers-list")).toContainText(
    "BTC Floor Guard",
  );

  // Evaluate now and verify unread counter + Alerts tab.
  await panel
    .getByRole("button", { name: "Evaluate now", exact: true })
    .click();
  await expect(panel.getByTestId("automation-unread-badge")).not.toContainText(
    "0 unread",
  );

  // Verify top-bar Notification Bell displays live automation alerts (never P1 prototype text).
  if (!isMobile) {
    await page.getByRole("button", { name: /^Notifications,/ }).click();
    const inbox = page.getByRole("dialog", { name: "Notification inbox" });
    await expect(inbox).toBeVisible();
    await expect(inbox).toContainText("Energy Shock Monitor");
    await expect(inbox).not.toContainText("before the wiring");
    await page.keyboard.press("Escape");
    await expect(inbox).toHaveCount(0);
  }

  // The breaking ticker can arrive during the tap and cover the mobile tab.
  const ticker = page.getByLabel("Breaking alerts", { exact: true });
  if (isMobile) {
    await page.addLocatorHandler(ticker, async () => {
      await ticker
        .getByRole("button", { name: "Dismiss notification" })
        .click();
    });
  }
  await page.getByRole("tab", { name: /Alerts/ }).click();
  if (isMobile) await page.removeLocatorHandler(ticker);
  const alertsPanel = page.getByTestId("event-triggers-panel");
  await expect(alertsPanel.getByTestId("notifications-list")).toContainText(
    "Energy Shock Monitor",
  );
  await alertsPanel
    .getByRole("button", { name: "Mark all read", exact: true })
    .click();
  await expect(
    alertsPanel.getByTestId("automation-unread-badge"),
  ).toContainText("0 unread");

  // Return to Triggers tab and create a FasedScript trigger with safe dry-run Test.
  await page.getByRole("tab", { name: "Triggers", exact: true }).click();
  await page.getByRole("button", { name: "New Trigger", exact: true }).click();
  dlg = page.getByRole("dialog", { name: "New Trigger", exact: true });
  await dlg
    .getByLabel("Trigger name", { exact: true })
    .fill("EMA Script Desk Watch");
  await dlg
    .getByLabel("Trigger kind", { exact: true })
    .selectOption("fasedscript");
  await dlg.getByLabel("Action", { exact: true }).selectOption("paper_alert");
  await dlg.getByLabel("Interval", { exact: true }).selectOption("1h");
  await dlg.getByRole("button", { name: "Save trigger", exact: true }).click();
  await expect(dlg).toHaveCount(0);

  const scriptRow = panel.getByTestId("trigger-row-ema-script-desk-watch");
  await expect(scriptRow).toBeVisible();
  await scriptRow.getByRole("button", { name: "Test", exact: true }).click();
  await expect(scriptRow).toContainText("0x · fasedscript");

  // Test Pause / Resume and Kill switch / Clear kill switch controls.
  await panel.getByRole("button", { name: "Pause", exact: true }).click();
  await expect(panel.getByTestId("automation-state-badge")).toContainText(
    "Paused",
  );
  await panel.getByRole("button", { name: "Resume", exact: true }).click();
  await expect(panel.getByTestId("automation-state-badge")).toContainText(
    "Active",
  );

  await panel.getByRole("button", { name: "Kill switch", exact: true }).click();
  await expect(panel.getByTestId("automation-state-badge")).toContainText(
    "Kill switch",
  );
  await panel
    .getByRole("button", { name: "Clear kill switch", exact: true })
    .click();
  await expect(panel.getByTestId("automation-state-badge")).toContainText(
    "Active",
  );

  // 2. Full-screen Notifications page (#notifications): Rules, Telegram bot + command simulator, and Inbound/Outbound Webhooks.
  const openNotificationsPage = async (
    sub: "inbox" | "rules" | "telegram" | "webhooks" = "rules",
  ) => {
    await page.goto(`${url}/#notifications/${sub}`);
    const pageRoot = page.getByTestId("notifications-workspace");
    await expect(pageRoot).toBeVisible();
    return pageRoot;
  };

  let notifPage = await openNotificationsPage("rules");
  await expect(
    notifPage.getByTestId("notifications-price-alerts-card"),
  ).toBeVisible();
  const priceAlertsCard = notifPage.getByTestId(
    "notifications-price-alerts-card",
  );
  await priceAlertsCard
    .getByLabel("Target price", { exact: true })
    .fill("65432");
  await priceAlertsCard
    .getByTestId("notifications-price-alert-add-btn")
    .click();
  await expect(priceAlertsCard).toContainText("65432");
  await expect(
    notifPage.getByTestId("notifications-global-card"),
  ).toBeVisible();
  await expect(
    notifPage.getByTestId("notifications-engines-card"),
  ).toBeVisible();
  await notifPage
    .getByTestId("notifications-engines-card")
    .getByRole("button", { name: "Test", exact: true })
    .first()
    .click();
  await expect(
    notifPage.getByTestId("notifications-engines-card"),
  ).toContainText("Test notification");
  await notifPage.getByTestId("notifications-tab-telegram").click();
  const tgCard = notifPage.getByTestId("telegram-card");
  await expect(tgCard).toBeVisible();

  const tgSecret = "123456789:TelegramSecretTokenValue_9988776655";
  await tgCard.getByLabel("Enable Telegram bot", { exact: true }).check();
  await tgCard.getByLabel("Bot token", { exact: true }).fill(tgSecret);
  await tgCard.getByLabel("Allowed chat IDs", { exact: true }).fill("777001");
  await tgCard.getByRole("button", { name: "Save", exact: true }).click();

  await expect(tgCard).toContainText("Enabled");
  await expect(tgCard).toContainText("Saved");
  expect(await page.evaluate(() => document.body.innerText)).not.toContain(
    tgSecret,
  );

  await tgCard.getByRole("button", { name: "Send test", exact: true }).click();
  await expect(tgCard.getByTestId("telegram-deliveries")).toContainText(
    "fixture-sent",
  );

  // Unauthorized chat rejected; authorized chat /status, /kill, /unkill CONFIRM succeed.
  await tgCard.getByLabel("Simulator chat ID", { exact: true }).fill("999999");
  await tgCard.getByLabel("Telegram command", { exact: true }).fill("/status");
  await tgCard
    .getByRole("button", { name: "Run command", exact: true })
    .click();
  await expect(tgCard.getByTestId("telegram-sim-result")).toContainText(
    "Rejected",
  );

  await tgCard.getByLabel("Simulator chat ID", { exact: true }).fill("777001");
  await tgCard.getByLabel("Telegram command", { exact: true }).fill("/status");
  await tgCard
    .getByRole("button", { name: "Run command", exact: true })
    .click();
  await expect(tgCard.getByTestId("telegram-sim-result")).toContainText(
    "Authorized",
  );
  await expect(tgCard.getByTestId("telegram-sim-result")).toContainText(
    "Preview of /status. No workspace data was read.",
  );

  await tgCard
    .getByLabel("Telegram command", { exact: true })
    .fill("/kill emergency");
  await tgCard
    .getByRole("button", { name: "Run command", exact: true })
    .click();
  await expect(tgCard.getByTestId("telegram-sim-result")).toContainText(
    "Preview of /kill. No action was taken.",
  );

  await tgCard
    .getByLabel("Telegram command", { exact: true })
    .fill("/unkill CONFIRM");
  await tgCard
    .getByRole("button", { name: "Run command", exact: true })
    .click();
  await expect(tgCard.getByTestId("telegram-sim-result")).toContainText(
    "Preview of /unkill. No action was taken.",
  );

  await tgCard.getByLabel("Telegram command", { exact: true }).fill("/pnl");
  await tgCard
    .getByRole("button", { name: "Run command", exact: true })
    .click();
  await expect(tgCard.getByTestId("telegram-sim-result")).toContainText(
    "Preview of /pnl. No workspace data was read.",
  );

  await tgCard
    .getByRole("button", { name: "Clear token", exact: true })
    .click();
  await expect(tgCard).toContainText("Not set");

  await notifPage.getByTestId("notifications-tab-webhooks").click();
  const inWhCard = notifPage.getByTestId("inbound-webhook-card");
  await expect(inWhCard).toBeVisible();
  // Dismiss any persistent kill-switch toast overlay so it cannot cover buttons on narrow mobile viewports.
  const overlayCloseBtns = page.locator(".f-ntf-pill-host .f-ntf-close");
  while ((await overlayCloseBtns.count()) > 0) {
    await overlayCloseBtns.first().click();
  }
  await inWhCard.getByTestId("inbound-webhook-rotate-btn").click();
  await expect(
    inWhCard.getByTestId("inbound-webhook-secret-once"),
  ).toBeVisible();
  await inWhCard.getByTestId("inbound-webhook-enable-toggle").check();
  await inWhCard.getByTestId("inbound-webhook-save-btn").click();
  await expect(inWhCard).toContainText("Enabled");

  // 3. Overview live Automation & Alerts card.
  await page.goto(`${url}/#overview`);
  const alertsWidget = page.getByTestId("overview-alerts-widget");
  await expect(alertsWidget).toBeVisible();
  // A command preview must leave the workspace active.
  await expect(
    alertsWidget.getByRole("button", {
      name: "Clear kill switch",
      exact: true,
    }),
  ).toHaveCount(0);
  await expect(alertsWidget).toContainText("Active");

  // 4. Dark + Light WCAG AA audit & zero overflow across #tasks Triggers & Notifications tabs.
  for (const theme of ["dark", "light"] as const) {
    await page.evaluate((chosenTheme) => {
      localStorage.setItem(
        "fased.ui-preferences.v1",
        JSON.stringify({ theme: chosenTheme, language: "en", rail: true }),
      );
    }, theme);
    await page.reload();
    await expect(page.locator("html")).toHaveAttribute("data-theme", theme);

    await page.goto(`${url}/#tasks`);
    await page.getByRole("tab", { name: "Triggers", exact: true }).click();
    await expect(page.getByTestId("event-triggers-panel")).toBeVisible();

    const pageReport = await auditPageAccessibility(page, {
      checkContrast: true,
    });
    expect(
      pageReport.violations,
      `[${theme}] Triggers a11y violations:\n${JSON.stringify(pageReport.violations, null, 2)}`,
    ).toEqual([]);
    const pageOverflow = await page.evaluate(
      () =>
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    );
    expect(
      pageOverflow,
      `[${theme}] Triggers overflow on mobile=${isMobile}`,
    ).toBeLessThanOrEqual(1);

    notifPage = await openNotificationsPage("telegram");
    await expect(notifPage.getByTestId("telegram-card")).toBeVisible();
    await notifPage.getByTestId("notifications-tab-webhooks").click();
    await expect(notifPage.getByTestId("webhook-card")).toBeVisible();
    const ntfReport = await auditPageAccessibility(page, {
      checkContrast: true,
    });
    expect(
      ntfReport.violations,
      `[${theme}] Notifications page a11y violations:\n${JSON.stringify(ntfReport.violations, null, 2)}`,
    ).toEqual([]);
    const ntfOverflow = await page.evaluate(
      () =>
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
    );
    expect(
      ntfOverflow,
      `[${theme}] Notifications page overflow on mobile=${isMobile}`,
    ).toBeLessThanOrEqual(1);
  }

  expect(external).toEqual([]);
  expect(errors).toEqual([]);
});
