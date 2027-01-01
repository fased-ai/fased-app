import { expect, test, type Page } from "@playwright/test";
import {
  installCoreFixture,
  start,
  stop,
  url,
  ownedFixtureOrigins,
} from "./helpers/core-fixture.ts";

installCoreFixture(false);
test.beforeEach(async ({ page, context }) => {
  await page.addInitScript(() => {
    const w = window as Window & {
      paperCommits: number;
      __REACT_DEVTOOLS_GLOBAL_HOOK__?: unknown;
    };
    w.paperCommits = 0;
    w.__REACT_DEVTOOLS_GLOBAL_HOOK__ = {
      supportsFiber: true,
      inject: () => 1,
      onCommitFiberRoot: () => w.paperCommits++,
      onCommitFiberUnmount: () => {},
      onPostCommitFiberRoot: () => {},
    };
  });
  await context.route("**/*", (route) =>
    ownedFixtureOrigins.has(new URL(route.request().url()).origin)
      ? route.continue()
      : route.abort(),
  );
  await start(true, "127.0.0.1:0", "local", false);
});

test("signed Hub example consumes one Paper review across a cold restart", async ({
  page,
}) => {
  await page.goto(url + "/#tasks");
  const heading = page.getByRole("heading", {
    level: 1,
    name: "Tasks",
    exact: true,
  });
  await expect(heading).toBeVisible();
  await page.evaluate(async () => {
    const headers = {
      Authorization:
        "Bearer " + (sessionStorage.getItem("fased.core.session.v1") || ""),
    };
    const { packages } = await (
      await fetch("/api/v1/hub/packages", { headers })
    ).json();
    const pkg = packages.find(
      (p: { id: string }) => p.id === "hub-paper-btc-buy",
    );
    if (!pkg?.verified || !pkg.signatureHex || pkg.installed)
      throw Error("Missing verified training example");
  });
  await page.goto(url + "/#strategies");
  await page.getByTestId("strat-mode-hub").click();
  await page.getByTestId("hub-inspect-btn-hub-paper-btc-buy").click();
  const result = page.waitForResponse(
    (r) =>
      r.url().endsWith("/api/v1/hub/install") &&
      r.request().method() === "POST",
  );
  await page.getByTestId("hub-inspect-install-btn").click();
  expect((await result).ok()).toBe(true);
  await page.goto(url + "/#tasks");
  await page.reload();
  const imported = page
    .getByRole("listitem")
    .filter({ hasText: "Imported draft" });
  await expect(imported).toHaveCount(1);
  await imported.click();
  await page.getByRole("button", { name: "Review and replay" }).click();
  const review = page.getByRole("dialog", { name: "Review imported workflow" });
  const replay = page.waitForResponse(
    (r) => r.url().endsWith("/replay") && r.request().method() === "POST",
  );
  await review.getByRole("button", { name: "Replay draft" }).click();
  const { reviewId } = await (await replay).json();
  expect(reviewId).toBeTruthy();
  const response = page.waitForResponse(
    (r) => r.url().endsWith("/paper") && r.request().method() === "POST",
  );
  await review.getByRole("button", { name: "Run once in Paper" }).click();
  const { run } = await (await response).json();
  expect(run.status).toBe("completed");
  await page.goto("about:blank");
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  await page.goto(url + "/#tasks");
  await expect(heading).toBeVisible();
  const cold = await page.evaluate(
    async ({ id, reviewId }) => {
      const headers = {
        Authorization:
          "Bearer " + (sessionStorage.getItem("fased.core.session.v1") || ""),
      };
      const { csrfToken } = await (
        await fetch("/api/v1/auth/state", { headers })
      ).json();
      const base = "/api/v1/tasks/" + encodeURIComponent(id);
      const duplicate = await fetch(base + "/paper", {
        method: "POST",
        headers: {
          ...headers,
          "X-CSRF-Token": csrfToken,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ reviewId }),
      });
      const { runs } = await (await fetch(base + "/runs", { headers })).json();
      return {
        status: duplicate.status,
        ids: runs.map((r: { id: string }) => r.id),
      };
    },
    { id: run.taskId, reviewId },
  );
  expect(cold).toEqual({ status: 409, ids: [run.id] });
});

async function measure(
  page: Page,
  path: string,
  method: string,
  click: () => Promise<void>,
  pending: () => Promise<void>,
  confirmed: () => Promise<void>,
) {
  const work: string[] = [];
  const record = (r: import("@playwright/test").Request) => {
    const p = new URL(r.url()).pathname;
    if (p.startsWith("/api/v1/")) work.push(r.method() + " " + p);
  };
  let release!: () => void;
  const gate = new Promise<void>((resolve) => (release = resolve));
  const pattern = "**/api/v1/" + path;
  await page.route(pattern, async (route) => {
    if (route.request().method() !== method) return route.fallback();
    await gate;
    await route.continue();
  });
  await page.evaluate(() => {
    (window as Window & { paperCommits: number }).paperCommits = 0;
  });
  page.on("request", record);
  try {
    await click();
    await pending();
  } finally {
    release();
  }
  await confirmed();
  page.off("request", record);
  await page.unroute(pattern);
  const batches = await page.evaluate(
    () => (window as Window & { paperCommits?: number }).paperCommits,
  );
  console.log(path, "React commits", batches, "requests", work);
  expect(batches).toBeGreaterThan(0);
  const write = method + " /api/v1/" + path;
  expect(work.filter((p) => p === write)).toHaveLength(1);
  // Keep click-to-confirmation totals. Trade also reads scripts when loading
  // chart indicators. Only recognize that group before the order request.
  const before = work.slice(0, work.indexOf(write));
  const scripts = "GET /api/v1/lab/scripts";
  if (path === "trade/orders" && before.includes(scripts)) {
    expect(before.filter((p) => p === scripts)).toHaveLength(1);
    expect(before).toContain("GET /api/v1/market/custom-feeds");
    expect(before).toContain("GET /api/v1/wallets");
    expect(work.slice(work.indexOf(write))).not.toContain(scripts);
  } else {
    expect(work).not.toContain(
      path === "trade/orders" ? scripts : "GET /api/v1/trade/state",
    );
  }
}

test("Paper ticket and Studio acknowledge one write with pending controls", async ({
  page,
  isMobile,
}) => {
  // Trade reads scripts during startup to validate saved chart indicators.
  // Count only the action window after that read and the initial snapshot.
  const ready = Promise.all(
    ["lab/scripts", "trade/state"].map((path) =>
      page.waitForResponse(
        (r) =>
          new URL(r.url()).pathname === "/api/v1/" + path &&
          r.request().method() === "GET" &&
          r.ok(),
      ),
    ),
  );
  await page.goto(url + "/#trade");
  await ready;
  if (isMobile) await page.getByTestId("trade-mobile-tab-ticket").click();
  const pane = page.getByTestId("trade-ticket-pane");
  await expect(pane).toBeVisible();
  await pane.getByRole("button", { name: "Bracket" }).click();
  for (const [name, value] of [
    ["Entry price", "100"],
    ["Stop price", "95"],
    ["Target price", "115"],
  ])
    await pane.getByLabel(name, { exact: true }).fill(value);
  const buy = pane.getByTestId("trade-submit-buy-btn");
  await measure(
    page,
    "trade/orders",
    "POST",
    () => buy.click(),
    async () => {
      await expect(buy).toBeDisabled();
      await expect(buy).toContainText("Submitting");
    },
    async () => {
      await expect(buy).toBeEnabled();
      if (isMobile)
        await page.getByTestId("trade-mobile-tab-positions").click();
      const dock = page.getByTestId("trade-bottom-dock");
      await dock.getByTestId("dock-tab-orders").click();
      await expect(dock).toContainText("Bracket");
    },
  );
  await page.goto(url + "/#trade/strategies");
  await page.getByLabel("Script ID", { exact: true }).fill("paper-review");
  await page.getByLabel("Name", { exact: true }).fill("Paper review");
  await page
    .getByLabel("Source code", { exact: true })
    .fill('plot("price", close);');
  const save = page.getByRole("button", { name: "Save script", exact: true });
  await measure(
    page,
    "lab/scripts",
    "PUT",
    () => save.click(),
    () => expect(save).toBeDisabled(),
    async () => {
      await expect(save).toBeEnabled();
      await expect(
        page.getByRole("button", { name: "Paper review", exact: true }),
      ).toBeVisible();
    },
  );
});

test("two tabs reject null and stale lock settings and preserve the effective policy after restart", async ({
  page,
  context,
}) => {
  const other = await context.newPage();
  const open = async (p: Page) => {
    await p.goto(url + "/#tasks");
    await expect(
      p.getByRole("heading", { name: "Tasks", level: 1, exact: true }),
    ).toBeVisible();
  };
  const policy = (p: Page, body?: unknown) =>
    p.evaluate(async (input) => {
      const headers = {
        Authorization:
          "Bearer " + (sessionStorage.getItem("fased.core.session.v1") || ""),
      };
      const { csrfToken } = await (
        await fetch("/api/v1/auth/state", { headers })
      ).json();
      const r = await fetch("/api/v1/auth/session-lock", {
        headers: {
          ...headers,
          "Content-Type": "application/json",
          "X-CSRF-Token": csrfToken,
        },
        method: input ? "PUT" : "GET",
        body: JSON.stringify(input),
      });
      const { idleMinutes } = await r.json();
      return { status: r.status, idleMinutes };
    }, body);
  await open(page);
  await open(other);
  const initial = await policy(other);
  expect(initial).toEqual({ status: 200, idleMinutes: 120 });
  expect((await policy(page, { idleMinutes: null })).status).toBe(400);
  expect(
    await policy(page, { idleMinutes: 15, expectedIdleMinutes: 120 }),
  ).toEqual({ status: 200, idleMinutes: 15 });
  expect(
    (
      await policy(other, {
        idleMinutes: 0,
        expectedIdleMinutes: initial.idleMinutes,
        confirmNever: true,
      })
    ).status,
  ).toBe(409);
  expect(
    (await policy(other, { idleMinutes: 0, expectedIdleMinutes: 15 })).status,
  ).toBe(400);
  await other.close();
  await page.goto("about:blank");
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  await open(page);
  expect(await policy(page)).toEqual({ status: 200, idleMinutes: 15 });
  await page.goto(url + "/#settings/security");
  const dialog = page.getByRole("dialog", { name: /Settings/ });
  await dialog
    .locator(".settings-modal-tabs")
    .getByRole("button", { name: "Security", exact: true })
    .click();
  const durations = dialog.getByRole("group", { name: "Session Auto-Lock" });
  await expect(durations.getByRole("button", { name: "15m" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  const never = durations.getByRole("button", { name: "Never" });
  await never.click();
  await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
  expect(await policy(page)).toEqual({ status: 200, idleMinutes: 15 });
  await never.click();
  await dialog.getByRole("button", { name: "Confirm", exact: true }).click();
  await expect(never).toHaveAttribute("aria-pressed", "true");
  expect(await policy(page)).toEqual({ status: 200, idleMinutes: 0 });
});

test("Paper Trade retains price age across an offline interval", async ({
  page,
  context,
}) => {
  await page.goto(url + "/#trade");
  const age = page.getByTestId("trade-price-age");
  await expect(age).toBeVisible();
  await expect(age).toHaveAttribute("data-clock", /source|receipt/);
  await context.setOffline(true);
  try {
    await expect(age).toContainText("Offline");
    const before = await age.innerText();
    await expect.poll(() => age.innerText()).not.toBe(before);
  } finally {
    await context.setOffline(false);
  }
  await expect(age).toHaveAttribute("data-offline", "false");
  await expect(age).not.toContainText("Offline");
  await page.reload();
  await expect(age).toHaveAttribute("data-clock", /source|receipt/);
});
