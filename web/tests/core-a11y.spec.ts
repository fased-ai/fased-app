import { expect, test } from "@playwright/test";
import { auditPageAccessibility } from "./helpers/a11y-audit.ts";
import {
  installCoreFixture,
  start,
  stop,
  url,
} from "./helpers/core-fixture.ts";

installCoreFixture(false);

test("WCAG 2.1 AA, ARIA landmarks, contrast, and keyboard Escape focus return hold across views and themes", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(150000);
  await stop();
  await start(false, "127.0.0.1:0", "local", false);

  const routes = [
    { hash: "#overview", name: "Dashboard" },
    { hash: "#mine", name: "Mine" },
    { hash: "#trade", name: "Trade" },
    { hash: "#strategies", name: "Strategies" },
    { hash: "#strategies/indicators", name: "Strategies" },
    { hash: "#journal", name: "Journal" },
    { hash: "#news", name: "News" },
    { hash: "#chat", name: "Chat" },
    { hash: "#tasks", name: "Tasks" },
    { hash: "#wallets/overview", name: "Wallets" },
  ];

  await page.goto(`${url}/#overview`);
  await page.getByRole("button", { name: "Skip for now", exact: true }).click();
  await expect(page.locator("#main-content")).toBeVisible();
  for (const theme of ["dark", "light"] as const) {
    await page.evaluate((chosenTheme) => {
      localStorage.setItem(
        "fased.ui-preferences.v1",
        JSON.stringify({ theme: chosenTheme, language: "en", rail: true }),
      );
    }, theme);
    await page.reload();

    for (const r of routes) {
      await page.goto(`${url}/${r.hash}`);
      await expect(
        page.getByRole("heading", { name: r.name, exact: true, level: 1 }),
      ).toBeVisible();
      await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
      const report = await auditPageAccessibility(page, {
        checkContrast: true,
      });
      expect(
        report.violations,
        `[${theme}] ${r.hash} a11y violations:\n${JSON.stringify(report.violations, null, 2)}`,
      ).toEqual([]);
      expect(report.checkedElements).toBeGreaterThan(3);
      expect(report.contrastChecked).toBeGreaterThan(3);
    }

    // Open Settings modal -> AI Providers -> Add provider wizard in current theme
    await page.goto(`${url}/#overview`);
    const settingsBtn = page
      .getByRole("button", { name: "Settings", exact: true })
      .first();
    await expect(settingsBtn).toBeVisible();
    await settingsBtn.click();
    const settingsDialog = page.getByRole("dialog", {
      name: /Settings/i,
    });
    await expect(settingsDialog).toBeVisible();
    let modalReport = await auditPageAccessibility(page, {
      checkContrast: true,
    });
    expect(
      modalReport.violations,
      `[${theme}] Settings General modal violations:\n${JSON.stringify(modalReport.violations, null, 2)}`,
    ).toEqual([]);

    const initialBox = await settingsDialog.boundingBox();
    expect(initialBox).not.toBeNull();

    for (const tabName of ["Shortcuts", "Security", "Updates", "System"]) {
      const tabBtn = settingsDialog.getByRole("button", {
        name: tabName,
        exact: true,
      });
      await tabBtn.click();
      await expect(tabBtn).toHaveAttribute("aria-current", "page");
      const pane = settingsDialog.locator(".settings-modal-pane");
      await expect(pane).toBeVisible();
      await expect(pane.getByText(/^Loading…?$/)).toHaveCount(0);
      await expect(
        pane
          .locator("h2, h3, button, input, select, dl, form, details")
          .first(),
      ).toBeVisible();
      const box = await settingsDialog.boundingBox();
      expect(box).not.toBeNull();
      expect(Math.abs(box!.y - initialBox!.y)).toBeLessThanOrEqual(1);
      expect(Math.abs(box!.height - initialBox!.height)).toBeLessThanOrEqual(1);
      expect(Math.abs(box!.width - initialBox!.width)).toBeLessThanOrEqual(1);
      expect(await settingsDialog.evaluate((el) => el.scrollTop)).toBe(0);
      expect(await pane.evaluate((el) => el.scrollTop)).toBe(0);
      // Scroll the pane down, then verify switching to the next tab resets cleanly.
      await pane.evaluate((el) => {
        el.scrollTop = 120;
      });
      const tabReport = await auditPageAccessibility(page, {
        checkContrast: true,
      });
      expect(
        tabReport.violations,
        `[${theme}] Settings ${tabName} modal violations:\n${JSON.stringify(tabReport.violations, null, 2)}`,
      ).toEqual([]);
    }

    await page.keyboard.press("Escape");
    await expect(settingsDialog).toHaveCount(0);

    // Audit full-screen Data & APIs (AI Providers), Notifications, and Chat Agents pages + Add provider wizard.
    for (const hubRoute of [
      "data/ai",
      "data/exchanges",
      "notifications/inbox",
      "chat/agents",
    ]) {
      await page.goto(`${url}/#${hubRoute}`);
      await expect(page.locator("#main-content")).toBeVisible();
      const hubReport = await auditPageAccessibility(page, {
        checkContrast: true,
      });
      expect(
        hubReport.violations,
        `[${theme}] #${hubRoute} a11y violations:\n${JSON.stringify(hubReport.violations, null, 2)}`,
      ).toEqual([]);
    }

    await page.goto(`${url}/#data/ai`);
    await expect(
      page.getByRole("button", { name: "Add provider", exact: true }),
    ).toBeVisible();
    await page
      .getByRole("button", { name: "Add provider", exact: true })
      .click();
    const wizardDialog = page.getByRole("dialog", {
      name: "Add provider",
      exact: true,
    });
    await expect(wizardDialog).toBeVisible();
    const wizardReport = await auditPageAccessibility(page, {
      checkContrast: true,
    });
    expect(
      wizardReport.violations,
      `[${theme}] Add provider wizard violations:\n${JSON.stringify(wizardReport.violations, null, 2)}`,
    ).toEqual([]);

    await page.keyboard.press("Escape");
    await expect(wizardDialog).toHaveCount(0);

    // Audit top-bar More dropdown (desktop) or mobile menu in current theme and verify Escape focus return.
    const menuToggle = page.locator(
      isMobile ? ".shell-mobile-menu-toggle" : ".shell-more-toggle",
    );
    await expect(menuToggle).toBeVisible();
    await menuToggle.click();
    const menuPanel = page.locator(
      isMobile ? "#shell-mobile-menu" : "#shell-more-menu",
    );
    await expect(menuPanel).toBeVisible();
    const menuReport = await auditPageAccessibility(page, {
      checkContrast: true,
    });
    expect(
      menuReport.violations,
      `[${theme}] ${isMobile ? "Mobile" : "More"} menu violations:\n${JSON.stringify(menuReport.violations, null, 2)}`,
    ).toEqual([]);
    await page.keyboard.press("Escape");
    await expect(menuPanel).toHaveCount(0);
    await expect(menuToggle).toBeFocused();
  }

  // Verify keyboard activation + Escape focus restoration on Settings trigger.
  await page.goto(`${url}/#overview`);
  const trigger = page
    .getByRole("button", { name: "Settings", exact: true })
    .first();
  await trigger.focus();
  await page.keyboard.press("Enter");
  const settingsDialog = page.getByRole("dialog", { name: /Settings/i });
  await expect(settingsDialog).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(settingsDialog).toHaveCount(0);
  await expect(trigger).toBeFocused();
});

test("Step 3.10 aliases preserve layouts and account choice across workspace switches", async ({
  page,
}) => {
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await page.goto(url + "/#dashboard");
  const templates = page.getByTestId("overview-templates-btn");
  await templates.focus();
  await page.keyboard.press("Enter");
  await page.getByTestId("overview-template-trader_news").click();
  const key = "fased.overview.terminal.v1";
  const selection = "fased.trade.selectedAccount.v1";
  await expect
    .poll(() =>
      page.evaluate(
        (k) => JSON.parse(localStorage.getItem(k) || "{}").activeTemplateId,
        key,
      ),
    )
    .toBe("trader_news");
  const saved = await page.evaluate((k) => localStorage.getItem(k), key);
  await page.evaluate((k) => localStorage.setItem(k, "paper"), selection);
  for (const [hash, name] of [
    ["charts", "Trade"],
    ["agents/news", "News"],
    ["agents/tasks", "Tasks"],
    ["wallets", "Wallets"],
    ["agents/chat", "Chat"],
    ["dashboard", "Dashboard"],
  ]) {
    await page.goto(url + "/#" + hash);
    await expect(
      page.getByRole("heading", { name, level: 1, exact: true }),
    ).toBeVisible();
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth + 1,
      ),
      hash,
    ).toBe(true);
  }
  await expect(page.getByTestId("trade-bridge-pane-news_wire")).toBeVisible();
  expect(await page.evaluate((k) => localStorage.getItem(k), key)).toBe(saved);
  expect(await page.evaluate((k) => localStorage.getItem(k), selection)).toBe(
    "paper",
  );
  expect(errors).toEqual([]);
});

test("Step 3.10 competing windows keep the newest saved layout and flag a pending draft", async ({
  page,
  context,
}) => {
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  const key = "fased.overview.terminal.v1";
  const other = await context.newPage();
  await other.goto(url + "/#overview");
  await page.goto(url + "/#overview");
  await page.getByTestId("overview-templates-btn").click();
  const hold = () =>
    page.evaluate(
      (k) =>
        new Promise<void>((ready) => {
          void navigator.locks.request(
            k,
            () =>
              new Promise<void>((release) => {
                window.addEventListener("release-layout", () => release(), {
                  once: true,
                });
                ready();
              }),
          );
        }),
      key,
    );
  await hold();
  await page.getByTestId("overview-template-trader_news").click();
  await expect(page.getByTestId("trade-bridge-pane-news_wire")).toBeVisible();
  await page.getByTestId("overview-templates-btn").click();
  await page.getByTestId("overview-template-overview").click();
  await expect(page.getByTestId("trade-bridge-pane-news_wire")).toHaveCount(0);
  const writes = await page.evaluate(async (k) => {
    const original = Storage.prototype.setItem;
    const ids: string[] = [];
    Storage.prototype.setItem = function (key, value) {
      if (key === k) ids.push(JSON.parse(value).activeTemplateId);
      return original.call(this, key, value);
    };
    window.dispatchEvent(new Event("release-layout"));
    await navigator.locks.request(k, () => {});
    Storage.prototype.setItem = original;
    return ids;
  }, key);
  expect(writes).toEqual(["overview"]);
  await page.getByTestId("overview-templates-btn").click();
  await hold();
  await page.getByTestId("overview-template-trader_news").click();
  await expect
    .poll(() =>
      other.evaluate(
        async (k) =>
          (await navigator.locks.query()).pending?.some(
            (lock) => lock.name === k,
          ),
        key,
      ),
    )
    .toBe(true);
  const newest = await other.evaluate((k) => {
    const saved = JSON.stringify({
      activeTemplateId: "overview",
      revisionMarker: 2,
      panesByTemplate: {},
      customTemplates: [],
    });
    localStorage.setItem(k, saved);
    return saved;
  }, key);
  await page.evaluate(() => window.dispatchEvent(new Event("release-layout")));
  await expect(
    page.getByRole("status").filter({ hasText: "Local edits are unsaved" }),
  ).toBeVisible();
  await expect(page.getByTestId("trade-bridge-pane-news_wire")).toBeVisible();
  expect(await page.evaluate((k) => localStorage.getItem(k), key)).toBe(newest);
  await other.close();
});
