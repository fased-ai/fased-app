import { expect, test, type Page } from "@playwright/test";
import { auditPageAccessibility } from "./helpers/a11y-audit.ts";
import {
  installCoreFixture,
  ownedFixtureOrigins,
  start,
  stop,
  url,
} from "./helpers/core-fixture.ts";

installCoreFixture(false);

test("Tasks Command Center (#tasks): templates, create/edit/run/link/delete, workflows, trigger handoff & Dark/Light a11y", async ({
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

  // 1. Navigate to #tasks and verify viewport shell without horizontal overflow.
  await page.goto(`${url}/#tasks`);
  await expect(
    page.getByRole("heading", { name: "Tasks", exact: true, level: 1 }),
  ).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
    "initial #tasks fits viewport without horizontal scroll",
  ).toBe(true);

  // 2. Open Templates dialog, inspect Roles & Skills, use a template.
  await page
    .getByRole("button", { name: "Templates", exact: true })
    .first()
    .click();
  const templatesDlg = page.getByRole("dialog", {
    name: "Task Templates",
    exact: true,
  });
  await expect(templatesDlg).toBeVisible();
  await templatesDlg.getByRole("tab", { name: /Roles/ }).click();
  await expect(templatesDlg).toContainText("Quant Miner");
  await templatesDlg.getByRole("tab", { name: /Skills/ }).click();
  await expect(templatesDlg).toContainText("BTC 10m Regime Classifier");
  await templatesDlg.getByRole("tab", { name: /Hub Marketplace/ }).click();
  await expect(templatesDlg).toContainText("BTC Catalyst Self-Learning Flow");
  await expect(templatesDlg).toContainText("WEN Adaptive 5-Range Curve");
  await templatesDlg.getByRole("tab", { name: /Templates/ }).click();
  await templatesDlg
    .getByRole("button", {
      name: "Use template: Breaking News & Sentiment Sentinel",
      exact: true,
    })
    .click();
  await expect(templatesDlg).toHaveCount(0);

  const tasksList = page.getByRole("list", { name: "Tasks", exact: true });
  await expect(tasksList).toContainText("Breaking News & Sentiment Sentinel");

  // 3. Create a custom Mining task via modal, run immediately, inspect runs & edit via PATCH.
  await page.getByRole("button", { name: "New Task", exact: true }).click();
  const modal = page.getByRole("dialog", { name: "New Task", exact: true });
  await expect(modal).toBeVisible();
  await modal.getByLabel("Task name", { exact: true }).fill("Miner Alpha Loop");
  await modal
    .getByLabel("Objective", { exact: true })
    .fill("Track BTC 10m trend and pause on whipsaw");
  await modal.getByRole("button", { name: "Save Draft", exact: true }).click();
  await expect(modal).toHaveCount(0);

  await expect(tasksList).toContainText("Miner Alpha Loop");
  const detail = page.getByRole("region", {
    name: "Task details",
    exact: true,
  });
  await expect(detail).toContainText("Miner Alpha Loop");
  await detail.getByRole("button", { name: "Run now", exact: true }).click();
  await detail.getByRole("tab", { name: /Runs/ }).click();
  await expect(detail.getByRole("tab", { name: /Runs/ })).toContainText("1");

  // Edit task name via PATCH.
  await detail.getByRole("button", { name: "Edit task", exact: true }).click();
  const editModal = page.getByRole("dialog", {
    name: "Edit Task",
    exact: true,
  });
  await expect(editModal).toBeVisible();
  await editModal
    .getByLabel("Task name", { exact: true })
    .fill("Miner Alpha Loop v2");
  await editModal
    .getByRole("button", { name: "Save changes", exact: true })
    .click();
  await expect(editModal).toHaveCount(0);
  await expect(detail).toContainText("Miner Alpha Loop v2");

  // 4. Switch to Workflows tab and create a 2-step workflow.
  await page.getByRole("tab", { name: "Workflows", exact: true }).click();
  await page
    .getByRole("button", { name: "New Workflow", exact: true })
    .first()
    .click();
  const wfModal = page.getByRole("dialog", {
    name: "New Workflow",
    exact: true,
  });
  await expect(wfModal).toBeVisible();
  await wfModal
    .getByLabel("Task name", { exact: true })
    .fill("Macro Catalyst Root");
  await wfModal
    .getByRole("button", { name: "Create Workflow", exact: true })
    .click();
  await expect(wfModal).toHaveCount(0);

  const graph = page.getByLabel("Workflow graph", { exact: true });
  await expect(graph).toBeVisible();
  await expect(graph).toContainText("Macro Catalyst Root");
  await expect(graph).toContainText("Risk Breaker");
  await expect(graph).toContainText("When signal fires");

  // 4b. Wave 12B Visual n8n Flow Canvas: add a node, save graph, run flow, and verify Learning reflection tab.
  const canvas = page.getByTestId("visual-flow-canvas");
  await expect(canvas).toBeVisible();
  await canvas.getByRole("button", { name: "Add Node", exact: true }).click();
  await canvas.getByRole("menuitem", { name: "AI Governor" }).click();
  const inspector = canvas.getByLabel("Node settings", { exact: true });
  await expect(inspector.locator(".ai-model-trigger")).toContainText(
    "Use Task model",
  );
  await expect(inspector.getByLabel("Prompt")).toBeVisible();
  await inspector.getByRole("button", { name: "Remove node" }).click();
  await canvas.getByRole("button", { name: "Add Node", exact: true }).click();
  await canvas
    .getByRole("menuitem", { name: "Trade Order", exact: true })
    .click();
  await expect(inspector.getByLabel("Notional USD")).toHaveValue("");
  await inspector.getByLabel("Notional USD").fill("11");
  await inspector.getByLabel("Order type").selectOption("limit");
  await inspector.getByLabel("Limit price").fill("44000");
  await expect(inspector.getByLabel("Limit price")).toHaveValue("44000");
  await inspector.getByLabel("Order type").selectOption("market");
  await expect(inspector.getByLabel("Limit price")).toHaveCount(0);
  await inspector.getByLabel("Order type").selectOption("limit");
  await expect(inspector.getByLabel("Limit price")).toHaveValue("");
  await inspector.getByRole("button", { name: "Remove node" }).click();
  await canvas.getByRole("button", { name: "Save Graph", exact: true }).click();
  await expect(canvas).toContainText("Saved");
  for (const name of ["AI analysis", "AI classification", "AI generation"]) {
    await canvas.getByRole("button", { name: "Add Node", exact: true }).click();
    await canvas.getByRole("menuitem", { name, exact: true }).click();
    await expect(inspector.locator(".ai-model-trigger")).toBeVisible();
    await expect(inspector.getByLabel("Fail closed")).toHaveCount(0);
    if (name === "AI analysis") {
      await canvas
        .getByRole("button", { name: "Add Node", exact: true })
        .click();
      await canvas
        .getByRole("menuitem", { name: "WorldIntel Feed", exact: true })
        .click();
      const box = inspector.getByRole("checkbox", {
        name: /Scheduled World Intel read via MCP/,
      });
      await expect(box).not.toBeChecked();
      await box.check();
      await expect(box).toBeChecked();
      await inspector.getByRole("button", { name: "Remove node" }).click();
      await canvas
        .getByRole("button", { name: /AI analysis/i })
        .first()
        .press("Enter");
    }
    await inspector.getByRole("button", { name: "Remove node" }).click();
  }
  await canvas.getByRole("button", { name: "Add Node", exact: true }).click();
  await canvas.getByRole("menuitem", { name: "Dispatch Alert" }).click();
  await expect(canvas).toContainText("Dispatch Alert");
  await canvas.getByRole("button", { name: "Save Graph", exact: true }).click();
  await expect(canvas).toContainText("Saved");
  await canvas.getByRole("button", { name: "Run Flow", exact: true }).click();
  await detail.getByRole("tab", { name: /Runs/ }).click();
  await expect(detail.getByRole("tab", { name: /Runs/ })).toContainText("1");

  await detail.getByRole("tab", { name: /Learning/ }).click();
  const reflectionPanel = detail.getByTestId("task-reflection-panel");
  await expect(reflectionPanel).toBeVisible();
  await reflectionPanel
    .getByRole("button", { name: "Reflect now", exact: true })
    .click();
  await expect(reflectionPanel).toContainText("Runs evaluated");
  await expect(reflectionPanel).toContainText("Diagnosis");

  // A link is editable from either end. Remove it from the downstream task.
  await detail.getByRole("tab", { name: "Overview", exact: true }).click();
  await detail.getByRole("button", { name: /→ Risk Breaker/ }).click();
  const unlink = detail.getByRole("button", {
    name: "Remove link: Macro Catalyst Root",
    exact: true,
  });
  await unlink.click();
  await expect(unlink).toHaveCount(0);
  await expect(
    detail.getByRole("button", { name: /^Remove link:/ }),
  ).toHaveCount(0);
  await expect(detail.getByRole("button", { name: "Link step" })).toBeVisible();

  // 5. Switch back to Tasks tab, filter by Mining, and inline-confirm Delete.
  await page.getByRole("tab", { name: /Tasks/ }).first().click();
  const filters = page.getByRole("group", {
    name: "Category filters",
    exact: true,
  });
  await filters.getByRole("button", { name: "Mining", exact: true }).click();
  await expect(tasksList).toContainText("Miner Alpha Loop v2");
  await tasksList
    .getByRole("listitem")
    .filter({ hasText: "Miner Alpha Loop v2" })
    .click();
  await detail
    .getByRole("button", { name: "Delete task", exact: true })
    .click();
  await detail
    .getByRole("button", { name: "Confirm delete", exact: true })
    .click();
  await expect(tasksList).not.toContainText("Miner Alpha Loop v2");
  await filters.getByRole("button", { name: "All", exact: true }).click();

  // 6. Verify TRIGGER_DRAFT_KEY handoff from News opens #tasks Triggers modal pre-filled.
  await page.evaluate(() => {
    sessionStorage.setItem(
      "fased.trigger.draft.v1",
      JSON.stringify({
        kind: "news",
        name: "Hormuz Oil Alert",
        category: "energy",
        region: "mena",
        ticker: "BTC",
        minUrgency: 0.75,
      }),
    );
  });
  await page.goto(`${url}/#overview`);
  await page.goto(`${url}/#tasks`);
  const triggerDlg = page.getByRole("dialog", {
    name: "New Trigger",
    exact: true,
  });
  await expect(triggerDlg).toBeVisible();
  await expect(
    triggerDlg.getByLabel("Trigger name", { exact: true }),
  ).toHaveValue("Hormuz Oil Alert");
  await expect(
    triggerDlg.getByLabel("Min priority (%)", { exact: true }),
  ).toHaveValue("75");
  await page.keyboard.press("Escape");
  await expect(triggerDlg).toHaveCount(0);

  // 6b. Open #chat/agents and create/revoke local MCP API key.
  await page.goto(`${url}/#chat/agents`);
  const mcpPanel = page.getByTestId("local-mcp-access-panel");
  await expect(mcpPanel).toBeVisible();
  await mcpPanel.getByLabel("API key label", { exact: true }).fill("CI Key");
  await mcpPanel
    .getByRole("button", { name: "Create API key", exact: true })
    .click();
  await expect(mcpPanel).toContainText("fased_mcp_");
  await expect(mcpPanel).toContainText("CI Key");
  await mcpPanel
    .getByRole("button", { name: "Revoke: CI Key", exact: true })
    .click();
  await expect(mcpPanel).not.toContainText("CI Key");

  // 7. Dark + Light WCAG AA contrast & overflow check.
  for (const theme of ["dark", "light"] as const) {
    await page.evaluate((chosenTheme) => {
      localStorage.setItem(
        "fased.ui-preferences.v1",
        JSON.stringify({ theme: chosenTheme, language: "en", rail: true }),
      );
    }, theme);
    await page.reload();
    await page.goto(`${url}/#tasks`);
    await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
    const report = await auditPageAccessibility(page, { checkContrast: true });
    expect(
      report.violations,
      `[${theme}] #tasks a11y violations:\n${JSON.stringify(report.violations, null, 2)}`,
    ).toEqual([]);
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
      `[${theme}] ${isMobile ? "mobile" : "desktop"} #tasks overflow check`,
    ).toBe(true);
  }

  expect(external, "zero external network requests").toEqual([]);
  expect(errors, "zero console/page errors").toEqual([]);
});

async function replayImportedDraft(page: Page, withFixtureData: boolean) {
  await start(withFixtureData, "127.0.0.1:0", "local", false);
  await page.goto(url + "/#tasks");
  if (!withFixtureData)
    await page
      .getByRole("button", { name: "Skip for now", exact: true })
      .click();
  await expect(
    page.getByRole("heading", { name: "Tasks", level: 1, exact: true }),
  ).toBeVisible();
  await page.evaluate(async () => {
    const token = sessionStorage.getItem("fased.core.session.v1") || "";
    const auth = { Authorization: "Bearer " + token };
    const { csrfToken } = await (
      await fetch("/api/v1/auth/state", { headers: auth })
    ).json();
    async function post(path: string, payload: unknown) {
      const r = await fetch("/api/v1/" + path, {
        method: "POST",
        headers: {
          ...auth,
          "X-CSRF-Token": csrfToken,
          "Content-Type": "application/json",
        },
        body: JSON.stringify(payload),
      });
      if (!r.ok) throw Error(path + " " + r.status);
      return r.json();
    }
    const { task } = await post("tasks", {
      name: "BTC manual",
      goalDomain: "trading",
      goalObjective: "Review a simulated BTC order",
      scheduleKind: "interval",
      scheduleSpec: { intervalSec: 300 },
      execMode: "standalone",
      executionBinding: { venue: "hyperliquid", symbol: "BTC" },
      workflowGraph: {
        version: 1,
        nodes: [
          { id: "t", kind: "trigger", subtype: "interval", label: "Clock" },
          {
            id: "a",
            kind: "action",
            subtype: "trade_order",
            label: "Buy BTC",
            config: { side: "buy", notionalUsd: 100 },
          },
        ],
        edges: [{ id: "e", source: "t", target: "a", condition: "always" }],
      },
    });
    const pkg = await post("hub/export-task", {
      taskId: task.id,
      authorName: "Local Tester",
      version: "1.0.0",
    });
    await post("hub/install", {
      id: pkg.id,
      version: pkg.version,
      payloadSha256: pkg.payloadSha256,
    });
  });
  await page.reload();
  const imported = page
    .getByRole("listitem")
    .filter({ hasText: "Imported draft" });
  await expect(imported).toHaveCount(1);
  await imported.click();
  await page
    .getByRole("button", { name: "Review and replay" })
    .click({ timeout: 5000 });
  const review = page.getByRole("dialog", { name: "Review imported workflow" });
  await expect(review).toContainText("Buy BTC");
  await review.getByRole("button", { name: "Replay draft" }).click();
  return review;
}

test("Public distribution keeps Paper unavailable when Hub replay lacks market data", async ({
  page,
}) => {
  const review = await replayImportedDraft(page, false);
  await expect(review).toContainText("data source disabled");
  await expect(
    review.getByRole("button", { name: "Run once in Paper" }),
  ).toHaveCount(0);
  await expect(
    review.getByRole("button", { name: "Replay draft" }),
  ).toBeEnabled();
});

test("Step 6 owner reviews a local Hub replay before one Paper run across navigation", async ({
  page,
}) => {
  const review = await replayImportedDraft(page, true);
  await expect(review).toContainText("Replay · v");
  const response = page.waitForResponse(
    (r) => r.url().endsWith("/paper") && r.request().method() === "POST",
  );
  await review.getByRole("button", { name: "Run once in Paper" }).click();
  const { run } = await (await response).json();
  expect(run.status).toBe("completed");
  await page.goto(url + "/#journal");
  await expect(review).toHaveCount(0);
  await page.goto(url + "/#tasks");
  await page.reload();
  const runs = await page.evaluate(async (id) => {
    const token = sessionStorage.getItem("fased.core.session.v1");
    return (
      await (
        await fetch("/api/v1/tasks/" + id + "/runs", {
          headers: { Authorization: "Bearer " + token },
        })
      ).json()
    ).runs;
  }, run.taskId);
  expect(runs.map((r: { id: string }) => r.id)).toEqual([run.id]);
});

test("Task detail read failure hides stale history and allows retry", async ({
  page,
}) => {
  await start(true, "127.0.0.1:0", "local", false);
  await page.goto(url + "/#tasks");
  await page
    .getByRole("button", { name: "Templates", exact: true })
    .first()
    .click();
  const name = "Breaking News & Sentiment Sentinel";
  await page.getByRole("button", { name: "Use template: " + name }).click();
  const detail = page.getByRole("region", {
    name: "Task details",
    exact: true,
  });
  await expect(detail).toContainText(name);
  const runs = detail.getByRole("tab", { name: /Runs/ });
  await expect(runs).toBeVisible();
  const route = /\/api\/v1\/tasks\/tsk_[a-z0-9]+$/;
  // A stream refresh can race Playwright's actionability checks. Tie the
  // fault to the actual clicks so neither background reads nor pointer
  // positioning can start or end the simulated outage.
  const outage = await page.evaluateHandle(() => ({ active: false }));
  const armClick = async (name: "Refresh" | "Retry") => {
    const button = detail.getByRole("button", { name, exact: true });
    await button.evaluate(
      (el, { state, active }) => {
        el.addEventListener(
          "click",
          () => {
            state.active = active;
          },
          { capture: true, once: true },
        );
      },
      { state: outage, active: name === "Refresh" },
    );
    return button;
  };
  await page.route(route, async (r) => {
    if (!(await outage.evaluate((state) => state.active))) return r.continue();
    await r.fulfill({
      status: 500,
      json: { error: "failed to load task details" },
    });
  });
  // Force the workspace refresh that previously raced the manual click in CI.
  const queued = page.waitForResponse((r) => route.test(r.url()));
  await page.evaluate(() =>
    window.dispatchEvent(new Event("fased:workspace-refresh")),
  );
  expect((await queued).ok()).toBe(true);
  const refresh = await armClick("Refresh");
  const failed = page.waitForResponse(
    (r) => route.test(r.url()) && r.status() === 500,
  );
  await refresh.click();
  await failed;
  await expect(detail.getByRole("alert")).toContainText(
    "Task details unavailable",
  );
  await expect(runs).toHaveCount(0);
  const retry = await armClick("Retry");
  const recovered = page.waitForResponse((r) => route.test(r.url()) && r.ok());
  await retry.click();
  await recovered;
  // Leave the route registered so the shared teardown can drain in-flight reads.
  await expect(detail.getByRole("alert")).toHaveCount(0);
  await expect(detail).toContainText(name);
  await expect(runs).toBeVisible();
});

async function mockResearchAccount(page: Page) {
  const ref = "a".repeat(43);
  const account = {
    ref,
    provider: "local",
    authMethod: "local",
    name: "Local research",
    capabilities: {
      taskCandidate: true,
      chat: true,
      destination: "loopback",
      pricing: "local resources",
    },
    catalog: {
      version: 1,
      providers: [],
      state: "ready",
      models: ["first", "second"].map((id) => ({
        id,
        name: id,
        connectionRef: ref,
        provider: "local",
        method: "local",
        availability: "available",
        recommended: false,
        selectable: true,
      })),
    },
  };
  await page.route("**/api/v1/ai/connection", (route) =>
    route.fulfill({
      json: {
        ...account,
        connections: [account],
        roles: {
          chat: { connectionRef: ref, model: "second" },
          fast: { connectionRef: ref, model: "first" },
          deep: { connectionRef: ref, model: "second" },
        },
      },
    }),
  );
  return ref;
}
test("Schedule this prompt creates an editable inactive draft", async ({
  page,
}) => {
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  const ref = await mockResearchAccount(page);
  await page.goto(url + "/#chat");
  await page
    .locator(".cht-composer textarea")
    .first()
    .fill("Summarize recent catalysts");
  await page.getByRole("button", { name: "Schedule this prompt" }).click();
  const modal = page.getByRole("dialog", { name: "Schedule this prompt" });
  await modal.locator(".ai-model-trigger").click();
  await modal.getByRole("button", { name: "second", exact: true }).click();
  await modal.getByRole("button", { name: "AI analysis" }).click();
  await modal.getByRole("button", { name: "Add node" }).click();
  await modal
    .getByLabel("Research prompt")
    .fill("Highlight conflicting headlines");
  await modal.getByRole("button", { name: "Save inactive draft" }).click();
  await expect(modal.getByRole("status")).toContainText("Inactive draft saved");
  await modal.getByText("Open Tasks").click();
  await expect(
    page.getByText(/News research · Highlight/).first(),
  ).toBeVisible();
  const detail = page.getByRole("region", {
    name: "Task details",
    exact: true,
  });
  await detail.getByRole("button", { name: "Edit task", exact: true }).click();
  const edit = page.getByRole("dialog", { name: "Edit Task", exact: true });
  await expect(edit.getByLabel("Objective", { exact: true })).toHaveValue(
    "Highlight conflicting headlines",
  );
  await edit
    .getByLabel("Objective", { exact: true })
    .fill("Compare local headlines");
  const patch = page.waitForResponse(
    (r) => r.request().method() === "PATCH" && r.url().includes("/tasks/"),
  );
  await edit.getByRole("button", { name: "Save changes", exact: true }).click();
  const { task } = await (await patch).json();
  expect(task.status).toBe("draft");
  expect(task.goalObjective).toBe("Compare local headlines");
  expect(
    task.workflowGraph.nodes.map((n: { subtype: string }) => n.subtype),
  ).toEqual(["world_intel", "analysis", "generation"]);
  expect(task.workflowGraph.nodes[1].config.useTaskObjective).toBe(true);
  expect(task.attachments.grantId).toBeFalsy();
});
test("Task AI preserves the reviewed role pin through draft editing", async ({
  page,
}) => {
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  await mockResearchAccount(page);
  await page.goto(url + "/#tasks");
  await page.getByRole("button", { name: "New Task", exact: true }).click();
  const modal = page.getByRole("dialog", { name: "New Task", exact: true });
  await modal.getByLabel("Task name", { exact: true }).fill("Route review");
  await modal
    .getByRole("combobox", { name: "Category", exact: true })
    .selectOption("research");
  await modal
    .getByRole("combobox", { name: "Mode", exact: true })
    .selectOption("hybrid");
  await modal
    .getByLabel("Objective", { exact: true })
    .fill("Analyze a test observation");
  await expect(modal.locator(".ai-model-trigger")).toContainText("first");
  await modal.locator(".ai-model-trigger").click();
  await modal.getByRole("button", { name: /^Review/ }).click();
  await expect(modal.locator(".ai-model-trigger")).toContainText("second");
  const expiry = "2030-01-10T10:30";
  await modal
    .locator("summary")
    .filter({ hasText: "Execution & Limits" })
    .click();
  await modal.locator('input[type="datetime-local"]').last().fill(expiry);
  await modal.getByLabel("Max runs", { exact: true }).fill("4");
  await modal.getByRole("button", { name: "Save Draft", exact: true }).click();
  await expect(modal).toHaveCount(0);
  const detail = page.getByRole("region", {
    name: "Task details",
    exact: true,
  });
  await detail.getByRole("button", { name: "Edit task", exact: true }).click();
  const edit = page.getByRole("dialog", { name: "Edit Task", exact: true });
  await expect(edit.locator(".ai-model-trigger")).toContainText("second");
  await expect(edit.locator('input[type="datetime-local"]').last()).toHaveValue(
    expiry,
  );
  await expect(edit.getByLabel("Max runs", { exact: true })).toHaveValue("4");
});

async function previewChart(page: Page, isMobile: boolean) {
  await page.goto(url + "/#trade");
  if (isMobile) await page.getByTestId("trade-mobile-tab-chart").click();
  const tile = page.getByTestId("chart-tile-tile-1");
  const overflow = tile.getByTestId("chart-tools-overflow-btn-tile-1");
  await expect(tile).toBeVisible();
  if (await overflow.isVisible()) await overflow.click();
  await tile.getByTestId("chart-ai-range-btn-tile-1").click();
  await tile.getByTestId("chart-ai-quick-explain-tile-1").click();
  const panel = tile.getByTestId("chart-copilot-panel-tile-1");
  await panel.getByText("Challenge my trade", { exact: true }).click();
  await panel.getByText("Preview selected chart data").click();
  const preview = page.getByRole("dialog", {
    name: "Preview selected chart data",
  });
  await expect(preview.locator("pre")).toContainText("Sampled Bars");
  const evidence = await preview.locator("pre").textContent();
  await preview.getByRole("button", { name: "Close dialog" }).click();
  await expect(preview).toBeHidden();
  await panel.getByRole("button", { name: "Permissions" }).click();
  const context = page.getByRole("dialog", { name: /Permissions/ });
  await expect(context).toContainText("loopback");
  await expect(context).toContainText("Local only");
  await expect(
    context.getByRole("checkbox", { name: "Tool results" }),
  ).toHaveCount(0);
  await context.locator("summary").click();
  await expect(context.locator("pre")).toHaveText(evidence!);
  await context.getByRole("button", { name: "Close dialog" }).click();
  return { panel, evidence };
}
test("Copilot changes model without keeping evidence or a stale picker", async ({
  page,
  isMobile,
}) => {
  page.setDefaultTimeout(7000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  await mockResearchAccount(page);
  const { panel } = await previewChart(page, isMobile);
  await panel.locator(".ai-model-trigger").click();
  const picker = page.getByRole("dialog", { name: "Choose model" });
  await picker.getByRole("button", { name: "first", exact: true }).click();
  await expect(picker).toHaveCount(0);
  await expect(panel.locator(".ai-model-trigger")).toContainText("first");
  await expect(panel.getByText("Preview selected chart data")).toHaveCount(0);
});
test("Copilot previews chart evidence before handing a challenge to Chat", async ({
  page,
  isMobile,
}) => {
  page.setDefaultTimeout(9000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  await mockResearchAccount(page);
  let sent = 0;
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().includes("/messages")) sent++;
  });
  const { panel } = await previewChart(page, isMobile);
  await panel.getByTestId("chart-copilot-open-chat-tile-1").click();
  const composer = page.locator(".cht-composer textarea").first();
  await expect(composer).toHaveValue(
    /opposing evidence.*invalidates[\s\S]*Sampled Bars/,
  );
  expect(sent).toBe(0);
});

test("Copilot sends only selected evidence and guards a revised strategy", async ({
  page,
  isMobile,
}) => {
  page.setDefaultTimeout(10000);
  await stop();
  await start(true, "127.0.0.1:0", "local", false);
  const ref = await mockResearchAccount(page);
  const thread = {
    id: "challenge",
    profileId: "trading-analyst",
    connectionRef: ref,
    model: "second",
  };
  await page.route("**/api/v1/agents/v2/threads", (route) =>
    route.request().method() === "POST"
      ? route.fulfill({ json: { thread } })
      : route.continue(),
  );
  const answer =
    "Opposing evidence: lower highs. A close above the range high invalidates the short.";
  await page.route("**/api/v1/agents/v2/threads/challenge/messages", (route) =>
    route.fulfill({
      contentType: "text/event-stream",
      body: 'event: done\ndata: {"type":"done"}\n\n',
    }),
  );
  await page.route("**/api/v1/agents/v2/threads/challenge", (route) =>
    route.fulfill({
      json: {
        thread,
        messages: [{ id: "reply", role: "assistant", content: answer }],
        pendingApprovals: [
          {
            id: "pending",
            title: "EMA",
            status: "pending",
            toolName: "draft_lab_script",
            payloadJson: JSON.stringify({
              id: "ema",
              before: "ema(close, 8)",
              source: "ema(close, 9)",
            }),
          },
        ],
      },
    }),
  );
  const { panel, evidence } = await previewChart(page, isMobile);
  const request = page.waitForRequest((r) =>
    r.url().endsWith("/challenge/messages"),
  );
  await panel.getByTestId("chart-copilot-ask-tile-1").click();
  expect((await request).postDataJSON()).toMatchObject({
    connectionRef: ref,
    model: "second",
    hiddenContext: evidence,
    toolsEnabled: false,
  });
  await expect(panel.getByText(answer)).toBeVisible();
  const diff = panel.locator("pre").first();
  await expect(diff).toContainText("- ema(close, 8)");
  await expect(diff).toContainText("+ ema(close, 9)");
  await panel.getByLabel("Proposed FasedScript").fill("ema(close, 10)");
  await expect(
    panel.getByRole("button", { name: "Approve", exact: true }),
  ).toBeDisabled();
});

test("Task permissions stay inline and block an unavailable provider", async ({
  page,
}) => {
  const { openOwnerSetup } =
    await import("../../scripts/fixture-owner-setup.mjs");
  const { dir, fixturePassword } = await import("./helpers/core-fixture.ts");
  const { readFile } = await import("node:fs/promises");
  await start(false, "127.0.0.1:0", "local", true);
  await page.goto(url);
  const claim = JSON.parse(await readFile(dir + "/claim-code.json", "utf8"));
  await openOwnerSetup(page, claim.code);
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page
    .getByRole("button", { name: "Claim workspace", exact: true })
    .click();
  await expect(
    page.getByRole("heading", { name: "Dashboard", exact: true }),
  ).toBeVisible();
  const skip = page.getByRole("button", { name: "Skip for now", exact: true });
  if (await skip.isVisible()) await skip.click();
  await page.evaluate(async () => {
    const auth = {
      Authorization:
        "Bearer " + sessionStorage.getItem("fased.core.session.v1"),
    };
    const { csrfToken } = await (
      await fetch("/api/v1/auth/state", { headers: auth })
    ).json();
    const headers = {
      ...auth,
      "X-CSRF-Token": csrfToken,
      "Content-Type": "application/json",
    };
    const res = await fetch("/api/v1/tasks", {
      method: "POST",
      headers,
      body: JSON.stringify({
        name: "Isolated report",
        goalDomain: "research",
        goalObjective: "Review public headlines",
        execMode: "ai",
        scheduleKind: "interval",
        scheduleSpec: { intervalSec: 300 },
        constraints: {
          maxRuns: 2,
          expiresAt: Math.floor(Date.now() / 1000) + 3600,
        },
        attachments: { aiProvider: "missing-worker", aiModel: "test-model" },
        workflowGraph: {
          version: 1,
          nodes: [
            { id: "read", kind: "data", subtype: "world_intel" },
            {
              id: "draft",
              label: "Generate",
              kind: "ai_governor",
              subtype: "generation",
            },
            {
              id: "second",
              label: "Generate",
              kind: "ai_governor",
              subtype: "generation",
            },
          ],
          edges: [
            {
              id: "next",
              source: "draft",
              target: "second",
              condition: "on_success",
            },
            {
              id: "edge",
              source: "read",
              target: "draft",
              condition: "on_success",
            },
          ],
        },
      }),
    });
    if (!res.ok) throw Error(await res.text());
  });
  await page.goto(url + "/#tasks");
  await page.getByText("Isolated report", { exact: true }).first().click();
  await page
    .getByRole("button", { name: "Activate", exact: true })
    .first()
    .click();
  const review = page.getByRole("region", { name: "Review Task AI" });
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(
    review.getByRole("alert").filter({ hasText: /world intel → Generate 1/ }),
  ).toBeVisible();
  await expect(
    review.getByRole("alert").filter({ hasText: /Generate 1 → Generate 2/ }),
  ).toBeVisible();
  await expect(review.getByText(/Check route before activation/)).toHaveCount(
    2,
  );
  await expect(
    review.getByRole("button", { name: "Confirm activation" }),
  ).toBeDisabled();
  await review.getByRole("button", { name: "Cancel" }).click();
  await expect(
    page.getByRole("button", { name: "Activate", exact: true }).first(),
  ).toBeVisible();
  let release!: () => void;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route("**/tasks/*/run", async (route) => {
    await pending;
    await route.fulfill({ status: 409, json: { error: "research cancelled" } });
  });
  const run = page.getByRole("button", { name: "Run now", exact: true });
  const stop = page.getByRole("button", { name: "Stop", exact: true });
  await run.click();
  try {
    await expect(run).toBeDisabled();
    await expect(stop).toBeEnabled({ timeout: 2000 });
    await stop.click();
    await expect(stop).toBeDisabled();
  } finally {
    release();
  }
});
