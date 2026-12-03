import { expect, test as base } from "@playwright/test";
import { initialState, reducer, STORAGE_KEY } from "../src/state";

// The old prototype remains available only when a developer fixture opts in.
const test = base.extend({
  page: async ({ page }, use) => {
    await page.addInitScript(() => {
      sessionStorage.setItem("fased.test.prototype", "1");
    });
    await use(page);
  },
});

base(
  "an unavailable development core offers reconnect instead of prototype data",
  async ({ page }) => {
    await page.goto("/#agents/chat");
    await expect(
      page.getByRole("heading", {
        name: "Connection unavailable",
        exact: true,
      }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "Retry connection", exact: true }),
    ).toBeVisible();
    await expect(page.getByText("Demo", { exact: true })).toHaveCount(0);
  },
);

test.use({ colorScheme: "dark" });
base("Local update check uses the latest CLI revision", async ({ page }) => {
  const instanceId = "fixture-instance-12345678";
  let revision = 1;
  let updateInstance = instanceId;
  let phase = "current";
  let releaseHash = "a".repeat(64);
  const checks: number[] = [];
  const applies: { revision: number; manifestSha256: string }[] = [];
  await page.route("**/api/v1/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/api/v1/health") {
      await route.fulfill({
        json: {
          status: "ok",
          apiVersion: "1",
          version: "0.1.12",
          instanceId,
          connection: { location: "local", transport: "loopback" },
        },
      });
    } else if (path === "/api/v1/auth/state") {
      await route.fulfill({
        json: { claimed: true, authenticated: true, csrfToken: "fixture-csrf" },
      });
    } else if (path === "/api/v1/setup") {
      await route.fulfill({
        json: {
          revision: 1,
          settings: { ...initialState().setup, complete: true },
        },
      });
    } else if (path === "/api/v1/updates/application") {
      if (route.request().method() === "POST") {
        const command = route.request().postDataJSON();
        if (command.action === "check") checks.push(command.revision);
        if (command.action === "apply") applies.push(command);
        if (command.action !== "check" || command.revision !== revision) {
          await route.fulfill({
            status: 409,
            json: {
              error:
                "settings changed in another client; reload and review before retrying",
            },
          });
          return;
        }
        revision++;
      }
      await route.fulfill({
        json: {
          version: 1,
          instanceId: updateInstance,
          revision,
          policyRevision: 1,
          installedVersion: "0.1.12",
          controllerAvailable: true,
          activationEnabled: false,
          policy: { mode: "manual", notify: true },
          operation: {
            id: "1".repeat(32),
            phase,
            ...(phase === "applying" || phase === "available"
              ? {
                  release: {
                    version: "0.1.13",
                    sequence: "13",
                    manifestSha256: releaseHash,
                    engineSha256: "b".repeat(64),
                    target: { os: "linux", arch: "amd64" },
                  },
                }
              : {}),
          },
        },
      });
    } else {
      await route.fulfill({
        status: 404,
        json: { error: "fixture unavailable" },
      });
    }
  });
  await page.goto("/#settings/updates");
  const panel = page.getByRole("region", { name: "Updates", exact: true });
  await expect(panel.getByText("Up to date")).toBeVisible();
  revision++; // The CLI checked the same installation while Settings was open.
  await panel.getByRole("button", { name: "Check", exact: true }).click();
  await expect.poll(() => checks).toEqual([2]);
  await expect(panel.getByRole("alert")).toHaveCount(0);
  await expect(panel.getByText("Up to date")).toBeVisible();

  updateInstance = "different-instance-123456";
  await panel.getByRole("button", { name: "Check", exact: true }).click();
  await expect(panel.getByRole("alert")).toContainText("another instance");
  expect(checks).toEqual([2]);

  updateInstance = instanceId;
  await panel.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(panel.getByText("Up to date")).toBeVisible();
  phase = "applying";
  revision++;
  await panel.getByRole("button", { name: "Check", exact: true }).click();
  await expect(panel.getByText("Updating…")).toBeVisible();
  expect(checks).toEqual([2]);

  phase = "available";
  revision++;
  await panel.getByRole("button", { name: "Refresh", exact: true }).click();
  await panel.getByRole("button", { name: "Update", exact: true }).click();
  const review = panel.getByRole("region", { name: "Review update" });
  await expect(review).toBeVisible();
  revision++;
  releaseHash = "c".repeat(64);
  await review.getByRole("button", { name: "Update now" }).click();
  await expect(panel.getByRole("alert")).toContainText("another client");
  expect(applies).toHaveLength(1);
  expect(applies[0].manifestSha256).toBe("a".repeat(64));
});
test("native local owner reuses verified connection without an extra health read", async ({
  page,
}) => {
  let signedIn = false;
  const reads: string[] = [];
  await page.route("**/api/v1/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    reads.push(path);
    if (path === "/api/v1/health") {
      await route.fulfill({
        json: {
          status: "ok",
          apiVersion: "1",
          version: "fixture",
          instanceId: "fixture-instance-12345678",
          connection: {
            location: "local",
            transport: "loopback",
            ownerUid: 1800,
            ownerKind: "custody",
          },
        },
      });
    } else if (path === "/api/v1/auth/state") {
      await route.fulfill({
        json: {
          claimed: true,
          authenticated: signedIn,
          localAccess: true,
          csrfToken: "fixture-csrf",
        },
      });
    } else if (path === "/api/v1/installation/local-owner") {
      expect(route.request().postDataJSON()).toEqual({});
      signedIn = true;
      await route.fulfill({
        json: {
          authenticated: true,
          sessionToken: "fixture-token",
          csrfToken: "fixture-csrf",
          sessionMode: "bearer",
        },
      });
    } else if (path === "/api/v1/setup") {
      await route.fulfill({
        json: { revision: 1, settings: initialState.setup },
      });
    } else {
      await route.fulfill({
        status: 404,
        json: { error: "fixture unavailable" },
      });
    }
  });
  await page.goto("http://wails.localhost:5173/");
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();
  // StrictMode runs the initial inspection twice; sign-in does not add one.
  expect(reads.filter((path) => path === "/api/v1/health")).toHaveLength(3);
  expect(
    reads.filter((path) => path === "/api/v1/installation/local-owner"),
  ).toHaveLength(1);
});
test("native local owner refuses an instance change during sign-in", async ({
  page,
}) => {
  let signedIn = false;
  let setupReads = 0;
  await page.route("**/api/v1/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/api/v1/health") {
      await route.fulfill({
        json: {
          status: "ok",
          apiVersion: "1",
          version: "fixture",
          instanceId: signedIn
            ? "different-instance-123456"
            : "fixture-instance-12345678",
          connection: {
            location: "local",
            transport: "loopback",
            ownerUid: 1800,
            ownerKind: "custody",
          },
        },
      });
    } else if (path === "/api/v1/auth/state") {
      await route.fulfill({
        json: { claimed: true, authenticated: false, localAccess: true },
      });
    } else if (path === "/api/v1/installation/local-owner") {
      signedIn = true;
      await route.fulfill({
        json: {
          authenticated: true,
          sessionToken: "fixture-token",
          csrfToken: "fixture-csrf",
          sessionMode: "bearer",
        },
      });
    } else if (path === "/api/v1/setup") {
      setupReads++;
      await route.fulfill({
        json: { revision: 1, settings: initialState.setup },
      });
    } else {
      await route.fulfill({
        status: 404,
        json: { error: "fixture unavailable" },
      });
    }
  });
  await page.goto("http://wails.localhost:5173/");
  await expect(
    page.getByText("Reopen Fased to connect.").first(),
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toHaveCount(0);
  expect(setupReads).toBe(0);
});
test("setup resumes after reload and never creates signing authority", async ({
  page,
  isMobile,
}) => {
  await page.goto("/");
  await page.screenshot({
    path: `.evidence/overview-${test.info().project.name}.png`,
    fullPage: true,
  });
  await expect(page.getByLabel("Instance location")).toHaveAttribute(
    "data-location",
    "preview",
  );
  await expect(page.getByLabel("Instance location")).toHaveText("");
  await page.getByRole("button", { name: "Setup" }).click();
  await page.getByRole("button", { name: /Remote Always-on/ }).click();
  await page.getByRole("button", { name: "Continue", exact: true }).click();
  await page
    .getByRole("button", { name: /Automation wallet Dedicated/ })
    .click();
  await page.getByRole("button", { name: "Close dialog" }).click();
  await page.reload();
  await page.getByRole("button", { name: "Setup" }).click();
  await expect(
    page.getByRole("heading", { name: "Choose your wallet capability" }),
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: /Automation wallet Dedicated/ }),
  ).toHaveAttribute("aria-pressed", "true");
  await page.getByRole("button", { name: "Continue", exact: true }).click();
  await page.getByRole("button", { name: "Continue", exact: true }).click();
  await expect(
    page.getByText("No financial authority is created.", { exact: true }),
  ).toBeVisible();
  await page
    .getByRole("button", { name: "Save prototype preferences" })
    .click();
  await expect(
    page.getByRole("button", { name: "Setup", exact: true }),
  ).toBeVisible();
  await page.goto("/#wallets/security");
  await expect(
    page.getByText("Connect Fased Core to manage wallets", {
      exact: true,
    }),
  ).toBeVisible();
  if (isMobile)
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBe(true);
});
test("profiles keep separate model preferences and memories", async ({
  page,
}) => {
  await page.goto("/#agents/settings");
  const settingsDialog = page.getByRole("dialog", { name: /Settings/ });
  await settingsDialog
    .getByLabel("Provider", { exact: true })
    .selectOption("openai");
  await settingsDialog.getByRole("button", { name: /Trading Analyst/ }).click();
  await expect(
    settingsDialog.getByLabel("Provider", { exact: true }),
  ).toHaveValue("none");
  await page.evaluate(() => {
    window.location.hash = "agents/memory";
  });
  await expect(
    page.getByText("Compare strategy versions after fees", { exact: false }),
  ).toBeVisible();
  await expect(
    page.getByText("Keep mining allocation reviews separate", { exact: false }),
  ).toHaveCount(0);
  await page
    .getByLabel("Add a draft note")
    .fill("Use a conservative research baseline.");
  await page.getByRole("button", { name: "Save note" }).click();
  await page.reload();
  await expect(
    page.getByText("Use a conservative research baseline.", { exact: true }),
  ).toBeVisible();
  await page
    .getByRole("button", {
      name: "Delete memory: Use a conservative research baseline.",
    })
    .click();
  await expect(
    page.getByText("Use a conservative research baseline.", { exact: true }),
  ).toHaveCount(0);
});
test("deferred trading pages contain no imitation controls and make no remote requests", async ({
  page,
  isMobile,
}) => {
  const external: string[] = [];
  const mutations: string[] = [];
  page.on("request", (request) => {
    if (!new URL(request.url()).hostname.match(/^(127\.0\.0\.1|localhost)$/))
      external.push(request.url());
    if (!["GET", "HEAD"].includes(request.method()))
      mutations.push(request.url());
  });
  await page.goto("/#terminals");
  await expect(page).toHaveURL(/#trade$/);
  await expect(page.locator(".terminal-card,.terminal-workspace")).toHaveCount(
    0,
  );
  for (const route of ["satcoin", "asset", "loss"]) {
    await page.goto(`/#terminals/${route}`);
    await expect(page).toHaveURL(/#mine$/);
    await expect(
      page.getByRole("region", { name: "Mine", exact: true }),
    ).toBeVisible();
    await expect(
      page.locator(
        ".terminal-workspace,.demo-chart,.session-rehearsal,.session-automatic",
      ),
    ).toHaveCount(0);
    await expect(
      page.getByRole("button", { name: "Execution unavailable" }),
    ).toHaveCount(0);
    await expect(page.locator("main")).not.toContainText(
      /Asset Mining|Loss Mining|district|arena|eligible loss|paid winnings/i,
    );
    if (isMobile)
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      ).toBe(true);
  }
  await page.reload();
  await expect(page).toHaveURL(/#mine$/);
  // In-page hash changes use the same aliases as initial entry, without adding a redirect entry.
  await page.evaluate(() => {
    window.location.hash = "terminals/asset";
  });
  await expect(page).toHaveURL(/#mine$/);
  await page.goto("/#terminals/hyperliquid");
  await expect(page).toHaveURL(/#trade$/);
  await expect(page.locator(".terminal-workspace,.demo-chart")).toHaveCount(0);
  await page.goBack();
  await expect(
    page.getByRole("region", { name: "Mine", exact: true }),
  ).toBeVisible();
  await page.goto("/#terminals/jupiter");
  await expect(page).toHaveURL(/#trade$/);
  await page.goto("/#overview");
  const mining = page.locator('[data-section="mining"]');
  await expect(mining).toBeVisible();
  await expect(mining).not.toContainText(/Lean V1|Devnet/i);
  await mining.getByRole("button", { name: "Open Mine", exact: true }).click();
  await expect(page).toHaveURL(/#mine$/);
  await page.getByRole("region", { name: "Mine", exact: true }).waitFor();
  await page.screenshot({
    path: `.evidence/wen-satcoin-prototype/${test.info().project.name}.png`,
    fullPage: true,
  });
  expect(external).toEqual([]);
  expect(mutations).toEqual([]);
});
test("chat creates an explicit local review preview without financial authority", async ({
  page,
  isMobile,
}) => {
  await page.goto("/#agents/chat");
  await page
    .getByLabel("Message your agent")
    .fill("Draft a bounded allocation review.");
  await page.getByRole("button", { name: "Send prototype message" }).click();
  await expect(
    page.getByText(/This prototype has not contacted an AI provider/),
  ).toBeVisible();
  await page.getByRole("button", { name: "Preview a review card" }).click();
  await expect(page.getByText("Not granted", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Record preview" }).click();
  await expect(page.getByRole("status")).toHaveText(/Action preview recorded/);
  if (isMobile)
    await page.getByRole("button", { name: "Menu", exact: true }).click();
  await page.getByRole("button", { name: /Notifications, \d+ unread/ }).click();
  await expect(
    page.getByText("An illustrative read-only review was recorded.", {
      exact: false,
    }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Mark all read" }).click();
  await page.getByRole("button", { name: "Close dialog" }).click();
  if (isMobile)
    await page.getByRole("button", { name: "Menu", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "Notifications, 0 unread" }),
  ).toBeVisible();
});
test("mobile navigation, keyboard escape and unknown routes are usable", async ({
  page,
  isMobile,
}) => {
  await page.goto("/#not-a-real-route");
  await expect(
    page.getByRole("heading", {
      name: "Dashboard",
      exact: true,
    }),
  ).toBeVisible();
  if (isMobile) {
    await page.getByRole("button", { name: "Menu", exact: true }).click();
    await page
      .locator("#shell-mobile-menu")
      .getByRole("link", { name: "Wallets", exact: true })
      .click();
  } else {
    await page
      .getByRole("banner")
      .getByRole("button", { name: "Wallets", exact: true })
      .click();
  }
  await expect(
    page.getByRole("heading", { name: "Wallets", exact: true }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Connection", exact: true }).click();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
});

test("Notification inbox distinguishes browser demo notices", async ({
  page,
  isMobile,
}) => {
  const notice = {
    id: "controlled-browser-notice",
    title: "Browser preview notice",
    detail: "Stored in this browser. No core action was requested.",
    read: false,
    tone: "info" as const,
  };
  const fixture = reducer(
    { ...initialState(), notices: [] },
    { type: "notice", notice },
  );
  await page.goto("/#overview");
  await page.evaluate(
    ({ key, state }) => localStorage.setItem(key, JSON.stringify(state)),
    { key: STORAGE_KEY, state: fixture },
  );
  await page.reload();
  const mutations: string[] = [],
    external: string[] = [];
  page.on("request", (request) => {
    if (!["127.0.0.1", "localhost"].includes(new URL(request.url()).hostname))
      external.push(request.url());
    if (!["GET", "HEAD"].includes(request.method()))
      mutations.push(request.url());
  });
  if (isMobile) {
    await page.getByRole("button", { name: "Menu", exact: true }).click();
  }
  await page.getByRole("button", { name: /^Notifications,/ }).click();
  const inbox = page.getByRole("dialog", { name: "Notification inbox" });
  await expect(inbox).toBeVisible();
  await expect(inbox).toContainText(notice.title);
  await expect(inbox).toContainText(notice.detail);
  await page.keyboard.press("Escape");
  await expect(page.getByLabel("Instance location")).toHaveAttribute(
    "data-location",
    "preview",
  );
  await expect(page.getByLabel("Instance location")).toHaveText("");
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toHaveCount(0);
  expect(
    await page.evaluate(
      (key) => JSON.parse(localStorage.getItem(key)!).notices,
      STORAGE_KEY,
    ),
  ).toEqual(fixture.notices);
  expect(mutations).toEqual([]);
  expect(external).toEqual([]);
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({
    path: `.evidence/wen-v3-activity-prototype-${isMobile ? "mobile" : "desktop"}.png`,
    fullPage: true,
  });
});
