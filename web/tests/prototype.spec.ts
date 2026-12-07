import { expect, test, type Page } from "@playwright/test";

const DEFAULT_SETUP = {
  step: 0,
  complete: false,
  host: "local",
  walletMode: "skip",
  provider: "none",
};

async function mockReadyCore(page: Page) {
  await page.route("**/api/v1/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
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
          authenticated: true,
          localAccess: true,
          csrfToken: "fixture-csrf",
        },
      });
    } else if (path === "/api/v1/setup") {
      await route.fulfill({
        json: { revision: 1, settings: DEFAULT_SETUP },
      });
    } else if (path === "/api/v1/agents/v2/profiles") {
      await route.fulfill({
        json: {
          profiles: [
            {
              id: "wen",
              name: "WEN Operator",
              persona: "Mining research & allocation",
              provider: "none",
              defaultModel: "",
              revision: 1,
            },
          ],
        },
      });
    } else if (path === "/api/v1/notifications") {
      await route.fulfill({ json: { notifications: [], unreadCount: 0 } });
    } else if (path === "/api/v1/tasks") {
      await route.fulfill({ json: [] });
    } else if (path === "/api/v1/wallets") {
      await route.fulfill({ json: { wallets: [] } });
    } else if (path === "/api/v1/ai/connections") {
      await route.fulfill({ json: { accounts: [], activeRef: "" } });
    } else {
      await route.fulfill({
        status: 404,
        json: { error: "fixture unavailable" },
      });
    }
  });
}

test("an unavailable development core offers reconnect instead of prototype data", async ({
  page,
}) => {
  await page.goto("/#chat");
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
});

test.describe("authenticated core UI routing", () => {
  test.use({ colorScheme: "dark" });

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
          json: { revision: 1, settings: DEFAULT_SETUP },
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
          json: { revision: 1, settings: DEFAULT_SETUP },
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

  test("deferred trading pages contain no imitation controls and make no remote requests", async ({
    page,
    isMobile,
  }) => {
    await mockReadyCore(page);
    const external: string[] = [];
    const mutations: string[] = [];
    page.on("request", (request) => {
      const url = request.url();
      if (!new URL(url).hostname.match(/^(127\.0\.0\.1|localhost)$/))
        external.push(url);
      if (
        !["GET", "HEAD"].includes(request.method()) &&
        !/\/api\/v1\/stream\/ticket$/.test(url)
      )
        mutations.push(url);
    });
    await page.goto("/#terminals");
    await expect(page).toHaveURL(/#trade$/);
    await expect(
      page.locator(".terminal-card,.terminal-workspace"),
    ).toHaveCount(0);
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
    await page.evaluate(() => {
      window.location.hash = "terminals/asset";
    });
    await expect(page).toHaveURL(/#mine$/);
    await page.goto("/#terminals/hyperliquid");
    await expect(page).toHaveURL(/#trade$/);
    await expect(page.locator(".terminal-workspace,.demo-chart")).toHaveCount(
      0,
    );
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
    await mining
      .getByRole("button", { name: "Open Mine", exact: true })
      .click();
    await expect(page).toHaveURL(/#mine$/);
    await page.getByRole("region", { name: "Mine", exact: true }).waitFor();
    expect(external).toEqual([]);
    expect(mutations).toEqual([]);
  });

  test("mobile navigation, keyboard escape and unknown routes are usable", async ({
    page,
    isMobile,
  }) => {
    await mockReadyCore(page);
    await page.goto("/#not-a-real-route");
    await expect(
      page.getByRole("heading", {
        name: "Dashboard",
        exact: true,
      }),
    ).toBeVisible();
    if (isMobile) {
      await page.getByRole("button", { name: "Menu", exact: true }).click();
      await expect(page.locator("#shell-mobile-menu")).toBeVisible();
      await page
        .locator("#shell-mobile-menu")
        .getByRole("button", { name: "Settings", exact: true })
        .click();
    } else {
      await page.locator('footer [data-status-id="core"]').click();
    }
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBe(true);
  });
});
