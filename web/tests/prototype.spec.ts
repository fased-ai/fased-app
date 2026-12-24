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
    // Missing dashboard reads should offer a local retry without writing history.
    const outage = page.locator(".f-ntf-toast.is-error").filter({
      hasText: "Dashboard data unavailable",
    });
    await expect(outage.getByRole("button", { name: "Reload" })).toBeVisible();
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

for (const modal of [true, false]) {
  test(
    "Helius settings " + (modal ? "Default RPC" : "RPC & Usage"),
    async ({ page }) => {
      await page.route("**/src/workspace.tsx*", (route) =>
        route.fulfill({
          contentType: "application/javascript",
          body: "export const useWorkspace=()=>({pushNotification(){}})",
        }),
      );
      await page.route("**/src/main.tsx", async (route) => {
        const source = await (await route.fetch()).text();
        const deps = source
          .split("\n")
          .filter((line) => line.startsWith("import ") && line.includes(".css"))
          .join("\n");
        const react = source.match(/"([^"]+\/react\.js\?[^"]+)"/)![1];
        const dom = source.match(/"([^"]+\/react-dom_client\.js\?[^"]+)"/)![1];
        await route.fulfill({
          contentType: "application/javascript",
          body:
            deps +
            `
      import React from "${react}";
      import ReactDOM from "${dom}";
      import {UIProvider} from "/src/ui-preferences.tsx";
      import {HeliusProvider} from "/src/components/wallets/HeliusSettings.tsx";
      import {GlobalRpcModal} from "/src/components/wallets/GlobalRpcModal.tsx";
      import {WalletUsageApisPanel} from "/src/components/wallets/WalletUsageApisPanel.tsx";
      const state=window.fixture={calls:[],reviews:[],mode:"cancel"};
      let projects=["Alpha","Beta"].map(id=>({id,label:id,projectIdMasked:id+"***",creditsRemaining:55,creditsUsed:45,creditsLimit:100}));
      const core={async request(path,method,body,_,headers){
        if(path==="settings/service-quotas")return {quotas:[]};
        if(path!=="wallets/rpc/helius-usage")throw Error(path);
        if(method==="PUT"){
          state.calls.push([body,headers]);
          if(state.mode==="fail")throw Error("Save failed");
          if(body.action==="clear")projects=[];
          if(body.action==="delete")projects=projects.filter(p=>p.id!==body.id);
          if(body.action==="upsert")projects=[...projects.filter(p=>p.id!==body.projectId),{id:body.projectId,label:body.label||body.projectId,creditsRemaining:30,creditsUsed:70}];
        }
        const report={projects,configured:!!projects.length};
        if(method==="GET"&&state.mode==="offline")throw Error("offline");
        if(method==="GET"&&state.mode==="delay")await new Promise(resolve=>state.resume=resolve);
        if(state.mode==="partial")report.error="Partial Helius usage totals";
        return report;
      }};
      const props={core,t:s=>s,onClose:()=>{},onSave:async()=>true,async runWithStepUp(action,id,fn,a,b,summary){
        state.reviews.push([action,id,summary]);
        if(state.mode==="cancel")return false;
        if(state.mode==="pending"){state.approve=()=>fn("fixture-token");return false;}
        await fn("fixture-token");return true;
      }};
      const root=ReactDOM.createRoot(document.getElementById("root"));
      state.close=()=>root.unmount();
      root.render(React.createElement(UIProvider,null,React.createElement(HeliusProvider,null,React.createElement(${modal ? "GlobalRpcModal" : "WalletUsageApisPanel"},props))));
    `,
        });
      });
      const errors: string[] = [];
      page.on("pageerror", (e) => errors.push(e.message));
      await page.goto("/");
      const btn = (name: string) =>
        page.getByRole("button", { name, exact: true });
      const mode = (value: string) =>
        page.evaluate((v) => ((window as any).fixture.mode = v), value);
      const state = () =>
        page.evaluate(() => {
          const { calls, reviews } = (window as any).fixture;
          return { calls, reviews };
        });
      if (modal) await page.getByText("Helius Billing Sync").click();
      const clear = btn(modal ? "Disconnect" : "Clear all");
      if (!modal) await btn("Manage").click();
      const key = page.locator("[id$=helius-api-key]");
      await key.fill("fixture-key");
      await clear.click();
      expect.soft((await state()).calls).toEqual([]);
      expect.soft(JSON.stringify((await state()).reviews)).toContain("Beta");
      const rows = (await state()).reviews[0][2];
      expect
        .soft(new Set(rows.map((row: { label: string }) => row.label)).size)
        .toBe(2);
      expect.soft(await key.inputValue()).toBe("fixture-key");
      if (!modal) await page.keyboard.press("Escape");
      await mode("delay");
      await btn("Refresh").first().click();
      await page.waitForFunction(() => !!(window as any).fixture.resume);
      if (!modal) await btn("Manage").click();
      await mode("pending");
      await clear.click();
      expect((await state()).calls).toHaveLength(0);
      await page.evaluate(() => (window as any).fixture.approve());
      await page.evaluate(() => (window as any).fixture.resume());
      await expect(clear).toHaveCount(0);
      if (!modal) {
        await expect(btn("Manage")).toHaveCount(0);
        await btn("Helius").click();
      }
      await expect(key).toHaveValue("");
      expect((await state()).calls).toEqual([
        [{ action: "clear" }, { "X-Fased-Step-Up": "fixture-token" }],
      ]);
      const id = page.locator("[id$=helius-project-id]");
      const save = btn(modal ? "Connect Helius Billing" : "Add Helius Project");
      await id.fill("alpha-project");
      await key.fill("fixture-key");
      await mode("cancel");
      await save.click();
      expect((await state()).calls).toHaveLength(1);
      await mode("fail");
      await save.click();
      await expect(page.getByText("Save failed")).toBeVisible();
      await expect(key).toHaveValue("fixture-key");
      await mode("partial");
      await save.click();
      await expect(page.getByText("Helius changes saved")).toBeVisible();
      await expect(page.getByText("Partial Helius usage totals")).toBeVisible();
      await expect(key).toHaveValue("");
      await expect(id).toHaveValue("");
      await mode("save");
      await id.fill("alpha-project");
      await key.fill("new-fixture-key");
      await page.locator("[id$=helius-proj-label]").fill("Updated");
      await save.click();
      await expect(btn("Remove alpha-project")).toHaveCount(0);
      await btn("Remove Updated").click();
      await expect(clear).toHaveCount(0);
      const { calls, reviews } = await state();
      expect(calls.at(-2)[0]).toMatchObject({
        action: "upsert",
        label: "Updated",
        projectId: "alpha-project",
      });
      expect(calls.at(-1)).toEqual([
        { action: "delete", id: "alpha-project" },
        { "X-Fased-Step-Up": "fixture-token" },
      ]);
      for (const [scope, target, summary] of reviews) {
        expect([scope, target]).toEqual(["rpc", "helius-usage"]);
        expect(summary.length).toBeGreaterThan(0);
        expect(JSON.stringify(summary)).not.toContain("fixture-key");
      }
      if (!modal) await page.keyboard.press("Escape");
      await mode("offline");
      await btn("Refresh").first().click();
      await expect(
        page.getByText("Could not refresh Helius usage"),
      ).toBeVisible();
      await mode("save");
      await btn("Refresh").first().click();
      await expect(
        page.getByText("Could not refresh Helius usage"),
      ).toHaveCount(0);
      await page.evaluate(() => {
        const f = (window as any).fixture;
        f.resume = null;
        f.mode = "delay";
      });
      await btn("Refresh").first().click();
      await page.waitForFunction(() => !!(window as any).fixture.resume);
      await page.evaluate(() => {
        const f = (window as any).fixture;
        f.close();
        f.resume();
      });
      expect(errors).toEqual([]);
    },
  );
}
