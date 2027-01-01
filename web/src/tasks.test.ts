import { describe, expect, it, vi } from "vitest";
import {
  activateUniversalTask,
  handoffTaskDraftToTasks,
  consumeTaskDraft,
  autoLayoutWorkflowGraph,
  computeBezierPath,
  defaultDefaultsForDomain,
  formatCronHuman,
  formatEventTopicLabel,
  formatTaskSchedule,
  taskExpiryLabel,
  hasCycleInWorkflowGraph,
  needsStepUpToActivate,
  NODE_PALETTE_TEMPLATES,
  nodeKindLabel,
  parseNodeTraces,
  workflowOrderDeadline,
  parseRunRejection,
  taskApprovalLabel,
  taskDomainLabel,
  taskEdgeConditionLabel,
  taskExecModeLabel,
  taskStatusLabel,
  type WorkflowGraph,
} from "./tasks";

describe("tasks formatters and defaults", () => {
  it("formats cron expressions and schedules in human language", () => {
    expect(formatCronHuman("0 1 * * *")).toBe("Daily at 01:00");
    expect(formatCronHuman("0 8 * * 1-5")).toBe("Weekdays at 08:00");
    expect(formatCronHuman("0 */4 * * *")).toBe("Every 4h");
    expect(formatCronHuman("*/15 * * * *")).toBe("Every 15m");
    expect(formatCronHuman("0 9 * * 1")).toBe("Weekly Mon 09:00");

    expect(
      formatTaskSchedule({
        scheduleKind: "interval",
        scheduleSpec: { intervalSec: 600 },
      }),
    ).toBe("Every 10m");
    expect(
      formatTaskSchedule({
        scheduleKind: "event",
        scheduleSpec: { eventFilter: "world.urgent" },
      }),
    ).toBe("Breaking news");
    expect(formatEventTopicLabel("market.tick")).toBe("Market update");
    expect(formatEventTopicLabel("mining.round.opened")).toBe("Mining round");
    expect(formatEventTopicLabel("mining.round.settled")).toBe(
      "Mining round settled",
    );
  });

  it("maps internal codes to plain human labels", () => {
    expect(taskStatusLabel("killed")).toBe("Stopped");
    expect(taskDomainLabel("notifications")).toBe("Alerts");
    expect(taskExecModeLabel("standalone")).toBe("Rules");
    expect(taskExecModeLabel("hybrid")).toBe("Rules + AI");
    expect(taskApprovalLabel("semi_auto")).toBe("Review first");
    expect(taskEdgeConditionLabel("on_signal")).toBe("When signal fires");
    expect(defaultDefaultsForDomain("trading")).toEqual({
      personaId: "trader",
      strategyId: "trend",
    });
  });

  it("requires owner confirmation for scheduled research", () => {
    expect(
      needsStepUpToActivate({
        approvalPolicy: "manual",
        executionBinding: {},
        workflowGraph: {
          version: 1,
          viewport: { x: 0, y: 0, zoom: 1 },
          nodes: [
            {
              id: "a",
              label: "Analysis",
              kind: "ai_governor",
              subtype: "analysis",
              x: 0,
              y: 0,
            },
          ],
          edges: [],
        },
      }),
    ).toBe(true);
  });
  it("requires step-up for tainted or automatic wallet tasks", () => {
    expect(
      needsStepUpToActivate({
        approvalPolicy: "auto",
        executionBinding: { walletHandle: "@wallet:w1" },
      }),
    ).toBe(true);
    expect(
      needsStepUpToActivate({
        approvalPolicy: "manual",
        executionBinding: {},
        tainted: true,
      }),
    ).toBe(true);
    expect(
      needsStepUpToActivate({
        approvalPolicy: "semi_auto",
        executionBinding: { walletHandle: "@wallet:w1" },
      }),
    ).toBe(false);
  });

  it("computes cubic Bezier wires, detects cycles, lays out DAGs, and parses node traces", () => {
    const path = computeBezierPath(240, 100, 480, 100);
    expect(path.startsWith("M 240 100 C ")).toBe(true);
    expect(path.endsWith("480 100")).toBe(true);

    const acyclic: WorkflowGraph = {
      version: 1,
      nodes: [
        { id: "n1", kind: "trigger", label: "Trigger", x: 0, y: 0 },
        { id: "n2", kind: "data", label: "Feed", x: 0, y: 0 },
        { id: "n3", kind: "action", label: "Act", x: 0, y: 0 },
      ],
      edges: [
        { id: "e1", source: "n1", target: "n2", condition: "always" },
        { id: "e2", source: "n2", target: "n3", condition: "on_signal" },
      ],
      viewport: { x: 0, y: 0, zoom: 1 },
    };
    expect(hasCycleInWorkflowGraph(acyclic.nodes, acyclic.edges)).toBe(false);
    expect(
      hasCycleInWorkflowGraph(acyclic.nodes, [
        ...acyclic.edges,
        { id: "e3", source: "n3", target: "n1", condition: "always" },
      ]),
    ).toBe(true);

    const laidOut = autoLayoutWorkflowGraph(acyclic);
    expect(laidOut.nodes[0].x).toBeLessThan(laidOut.nodes[1].x);
    expect(laidOut.nodes[1].x).toBeLessThan(laidOut.nodes[2].x);
    expect(nodeKindLabel("ai_governor")).toBe("AI Governor");

    const traces = parseNodeTraces(
      JSON.stringify({
        nodeTraces: [
          {
            nodeId: "n1",
            kind: "trigger",
            label: "Trigger",
            status: "completed",
            durationMs: 4,
          },
        ],
      }),
    );
    expect(traces).toHaveLength(1);
    expect(traces[0].durationMs).toBe(4);
    expect(parseNodeTraces("not-json")).toEqual([]);

    const rej = parseRunRejection(
      JSON.stringify({
        rejection: {
          code: "story_risk_cap",
          nodeId: "ac_1",
          nodeLabel: "Paper Buy BTC",
          reason: "Blocked [story_risk_cap]: story exceeds $400 cap",
        },
      }),
    );
    expect(rej?.code).toBe("story_risk_cap");
    expect(rej?.nodeId).toBe("ac_1");
    expect(parseRunRejection('{"nodeTraces":[]}')).toBeNull();

    const subtypes = new Set(NODE_PALETTE_TEMPLATES.map((n) => n.subtype));
    for (const required of [
      "news_event",
      "prediction_shift",
      "story_cluster",
      "prediction_book",
      "portfolio_exposure",
      "news_gate",
      "priced_in_guard",
      "orderflow_confirm",
      "news_thesis",
      "risk_action",
      "polymarket_order",
      "news_outcome_eval",
    ]) {
      expect(subtypes.has(required)).toBe(true);
    }
  });
});

it("hands a composer draft across workspaces once and discards malformed input", () => {
  const store = new Map<string, string>();
  vi.stubGlobal("sessionStorage", {
    setItem: (k: string, v: string) => store.set(k, v),
    getItem: (k: string) => store.get(k),
    removeItem: (k: string) => store.delete(k),
  });
  vi.stubGlobal("window", { location: { hash: "" } });
  try {
    const draft = {
      name: "Catalyst",
      approvalPolicy: "manual" as const,
      macroBlackoutMin: 30,
    };
    handoffTaskDraftToTasks(draft);
    expect(window.location.hash).toBe("#tasks");
    expect(consumeTaskDraft()).toEqual(draft);
    expect(consumeTaskDraft()).toBeNull();
    for (const raw of ["[1]", "{", "null"]) {
      sessionStorage.setItem("fased.task.draft.v1", raw);
      expect(consumeTaskDraft()).toBeNull();
      expect(store.size).toBe(0);
    }
  } finally {
    vi.unstubAllGlobals();
  }
});

it("does not navigate to an older draft when storage refuses a handoff", () => {
  vi.stubGlobal("window", { location: { hash: "#news" } });
  try {
    for (const setItem of [
      () => {},
      () => {
        throw Error("full");
      },
    ]) {
      vi.stubGlobal("sessionStorage", {
        setItem,
        getItem: () => JSON.stringify({ name: "old" }),
      });
      handoffTaskDraftToTasks({ name: "new" });
      expect(window.location.hash).toBe("#news");
    }
  } finally {
    vi.unstubAllGlobals();
  }
});

it("offers reusable AI research nodes without a provider-specific signal", () => {
  const kinds = NODE_PALETTE_TEMPLATES.filter(
    (n) => n.kind === "ai_governor",
  ).map((n) => n.subtype);
  expect(kinds).toEqual(
    expect.arrayContaining(["analysis", "classification", "generation"]),
  );
  expect(kinds).not.toContain("grok_sentiment");
});

it("schedules only the reviewed prompt as an inactive local draft", async () => {
  const { promptDraft } = await import("./tasks");
  const d = promptDraft(
    " Explain headlines ",
    { connectionRef: "local-ref", model: "small" },
    300,
  );
  expect(d.status).toBe("draft");
  expect(d.attachments).toEqual({ aiProvider: "local-ref", aiModel: "small" });
  expect(d.goalObjective).toBe("Explain headlines");
  expect(d.workflowGraph.nodes[1].config).toEqual({ useTaskObjective: true });
  expect(d.executionBinding).toEqual({});
  expect(() => promptDraft(" ", { connectionRef: "", model: "" }, 1)).toThrow();
});

it("keeps explicit Task review without granting a retired runtime", async () => {
  const request = vi.fn().mockResolvedValue({ task: {} });
  const core = { request } as unknown as Parameters<
    typeof activateUniversalTask
  >[0];
  await activateUniversalTask(core, "draft", "step", "policy");
  expect(request.mock.calls[0][2]).toEqual({});
  expect(request.mock.calls[0][4]).toEqual({
    "If-Match": '"policy"',
    "X-Fased-Step-Up": "step",
  });
  const { promptDraft } = await import("./tasks");
  const draft = Reflect.apply(promptDraft, undefined, [
    "Review news",
    { connectionRef: "account", model: "model" },
    300,
    "codex",
  ]);
  expect(draft.workflowGraph.nodes[1].config).toEqual({
    useTaskObjective: true,
  });
  expect(draft.status).toBe("draft");
  expect(draft.executionBinding).toEqual({});
});

it("chains independently pinned research nodes from closed bars without inheriting Chat", async () => {
  const { promptDraft } = await import("./tasks");
  const first = { connectionRef: "one", model: "small" };
  const second = { connectionRef: "two", model: "other" };
  const draft = promptDraft("Review", first, 300, {
    scriptId: "trend",
    symbol: "BTC",
    interval: "5m",
    steps: [
      { kind: "analysis" },
      { kind: "classification", pin: second },
      { kind: "generation" },
    ],
  });
  const { nodes, edges } = draft.workflowGraph;
  expect(nodes.map((n) => n.subtype)).toEqual([
    "fasedscript",
    "analysis",
    "classification",
    "generation",
  ]);
  expect(nodes[0].config).toMatchObject({
    evalMode: "bar_close",
    scriptId: "trend",
    symbol: "BTC",
  });
  expect(nodes[2].config).toMatchObject({ provider: "two", model: "other" });
  expect(nodes[3].config).toEqual({ useTaskObjective: true });
  expect(edges.map((e) => e.source)).toEqual(
    nodes.slice(0, -1).map((n) => n.id),
  );
  expect(edges.map((e) => e.target)).toEqual(nodes.slice(1).map((n) => n.id));
  expect(() =>
    promptDraft("Review", first, 300, {
      steps: [{ kind: "analysis", pin: { ...second, model: "" } }],
    }),
  ).toThrow();
  expect(draft.status).toBe("draft");
});

it("keeps a manual example separate from news and scheduled feeds", async () => {
  const { promptDraft, manualExample } = await import("./tasks");
  const plan = { steps: [{ kind: "generation" as const }], sample: "Example" };
  const draft = promptDraft(
    "Summarize",
    { connectionRef: "one", model: "a" },
    300,
    plan,
  );
  expect(manualExample(draft.workflowGraph)).toBe(true);
  expect(
    manualExample(
      promptDraft("Summarize", { connectionRef: "one", model: "a" }, 300)
        .workflowGraph,
    ),
  ).toBe(false);
  expect(draft.workflowGraph.nodes[0]).toMatchObject({
    subtype: "sample",
    config: { headline: "Example" },
  });
  expect(() =>
    promptDraft("Summarize", { connectionRef: "one", model: "a" }, 300, {
      ...plan,
      sample: " ",
    }),
  ).toThrow();
});

it("requires owner confirmation for automatic venue accounts", () => {
  expect(
    needsStepUpToActivate({
      approvalPolicy: "auto",
      executionBinding: { accountId: "venue:desk" },
    }),
  ).toBe(true);
});

it("asks Core before starting a reviewed Task and preserves the explicit review response", async () => {
  const { quickStartTask } = await import("./tasks");
  let request = vi.fn().mockResolvedValue({ review: true });
  const core = {
    request,
    mode: "ready" as const,
    instanceId: "local",
    stream: vi.fn(),
  };
  expect(await quickStartTask(core, "a/b", "pin")).toBe(false);
  expect(request).toHaveBeenCalledWith(
    "tasks/a%2Fb/activate?quick=1",
    "POST",
    {},
    undefined,
    { "If-Match": '"pin"' },
  );
  request.mockResolvedValue({ task: { id: "a/b", status: "active" } });
  expect(await quickStartTask(core, "a/b", "pin")).toBe(true);
});

it("shows a deferred first interval in the schedule review", () => {
  expect(
    formatTaskSchedule({
      scheduleKind: "interval",
      scheduleSpec: { intervalSec: 60, waitFirstInterval: true },
    }),
  ).toBe("Every 1m · First run after 1m");
});

vi.mock("./ui-preferences", () => ({ useUI: () => ({ t: (s: string) => s }) }));
it("keeps version and model instructions out of the Task heading", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { TaskRunInspector } = await import("./pages/TaskRunInspector");
  const html = renderToStaticMarkup(
    createElement(TaskRunInspector, {
      task: {
        id: "test",
        name: "Weather",
        status: "completed",
        goalDomain: "research",
        activeRevision: 3,
        goalObjective: "Return only JSON",
        scheduleKind: "interval",
        execMode: "ai_agent",
        approvalPolicy: "manual",
      },
      allTasks: [],
      wallets: [],
      personas: [],
      runningIds: [],
      detail: {
        runs: [
          {
            status: "completed",
            decisionSummary: "Graph (3 nodes): debug",
            durationMs: 21447,
          },
        ],
      },
    } as unknown as Parameters<typeof TaskRunInspector>[0]),
  );
  expect(html.split("</header>")[0]).not.toContain("Return only JSON");
  expect(html).not.toContain(">v3<");
  expect(html).not.toContain("Graph (3 nodes)");
  expect(html).toContain("Return only JSON");
  expect(html).not.toContain("No connected workflow steps.");
});

vi.mock("./ai-connection", () => ({
  useAIConnection: () => ({
    view: {
      connections: [
        {
          ref: "local1",
          provider: "local",
          name: "Ollama",
          authMethod: "local",
          capabilities: {
            researchCandidate: true,
            destination: "http://127.0.0.1:11434/v1",
            pricing: "local resources",
          },
          researchModels: [
            {
              connectionRef: "local1",
              method: "local",
              provider: "local",
              id: "qwen",
              selectable: true,
              availability: "available",
            },
          ],
        },
      ],
    },
  }),
}));
it("keeps the activation decision visible and technical instructions in Details", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { ReviewRoutes } = await import("./pages/AIRoles");
  const html = renderToStaticMarkup(
    createElement(ReviewRoutes, {
      task: {
        name: "Weather",
        goalDomain: "research",
        goalObjective: "Return only JSON",
        policyHash: "pin",
        approvalPolicy: "manual",
        execMode: "ai_agent",
        scheduleKind: "interval",
        scheduleSpec: { intervalSec: 60, waitFirstInterval: true },
        attachments: { aiProvider: "local1", aiModel: "qwen" },
        constraints: {
          maxRuns: 4,
          expiresAt: Math.floor(Date.now() / 1000) + 3600,
        },
        runCount: 3,
        workflowGraph: {
          nodes: [
            { id: "read", kind: "data", subtype: "world_intel" },
            {
              id: "write",
              kind: "ai_governor",
              subtype: "generation",
              label: "AI generation",
            },
          ],
          edges: [{ source: "read", target: "write" }],
        },
      },
      close: vi.fn(),
      approve: vi.fn(),
    } as unknown as Parameters<typeof ReviewRoutes>[0]),
  );
  const visible = html.replace(/<details[\s\S]*?<\/details>/g, "");
  expect(visible).not.toMatch(
    /Return only JSON|127\.0\.0\.1|1 runs left|AI generation|plan terms|local resources/,
  );
  for (const s of [
    "qwen",
    "Ollama",
    "No trades or paid fallback",
    "First run after 1m",
    "Expires",
    "Activate",
  ])
    expect(visible).toContain(s);
  expect(html).toContain("Return only JSON");
  expect(html).toContain("127.0.0.1");
});

vi.mock("./core", () => ({ useCore: () => ({ request: vi.fn() }) }));
it("separates the scheduled classification review from the Chat draft", async () => {
  const { promptDraft } = await import("./tasks");
  const { PaperExit } = await import("./components/tasks/PaperExit");
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const draft = promptDraft(
    "Classify",
    { connectionRef: "account", model: "Qwen" },
    60,
    {
      scriptId: "vwap",
      symbol: "BTC",
      interval: "5m",
      steps: [{ kind: "classification" }],
    },
  );
  expect(draft.status).toBe("draft");
  expect(draft.workflowGraph.nodes.map((n) => n.kind)).toEqual([
    "condition",
    "ai_governor",
  ]);
  const run = {
    taskId: "task",
    id: "run",
    triggerSource: "scheduler",
    status: "completed",
    startedAt: 100,
    finishedAt: 101,
    execMode: "ai" as const,
    durationMs: 1000,
  };
  const render = (
    direction: string,
    change: Partial<typeof run> & { tainted?: boolean } = {},
  ) =>
    renderToStaticMarkup(
      createElement(PaperExit, { run: { ...run, ...change }, direction }),
    );
  expect(render("negative")).toContain("Paper exit");
  expect(render("positive")).not.toContain("Confirm exit");
  expect(render("neutral")).toBe("");
  expect(render("positive", { triggerSource: "manual" })).toBe("");
  expect(render("positive", { tainted: true })).toBe("");
  expect(render("negative", { status: "cancelled" })).toBe("");
});

it("binds inline Testnet order review to the active run and earlier evidence expiry", () => {
  const task = {
    id: "t",
    policyHash: "policy",
    status: "active" as const,
    executionBinding: {
      venue: "lighter",
      accountId: "venue:a",
      symbol: "BTC",
      cluster: "testnet",
    },
  };
  const run = {
    id: "r",
    taskId: "t",
    status: "pending_approval",
    resultJson: JSON.stringify({
      context: { pendingOrder: { approvalId: "a" } },
    }),
  };
  const data = {
    taskId: "t",
    runId: "r",
    taskPolicy: "policy",
    accountId: "venue:a",
    venue: "lighter",
    symbol: "BTC",
    evidence: { signal: { expiresAt: 190 } },
  };
  const ap = {
    id: "a",
    toolName: "workflow_trade_order",
    status: "pending",
    createdAt: 100,
    payloadJson: JSON.stringify(data),
  };
  expect(workflowOrderDeadline(task, run, ap)).toBe(190);
  expect(
    workflowOrderDeadline(task, run, {
      ...ap,
      payloadJson: JSON.stringify({
        ...data,
        evidence: { signal: { expiresAt: 900 } },
      }),
    }),
  ).toBe(400);
  for (const patch of [
    { id: "b" },
    { status: "approved" },
    { toolName: "other" },
    { payloadJson: "{" },
    { payloadJson: JSON.stringify({ ...data, runId: "old" }) },
    { payloadJson: JSON.stringify({ ...data, taskPolicy: "old" }) },
    { payloadJson: JSON.stringify({ ...data, accountId: "venue:b" }) },
  ]) {
    expect(workflowOrderDeadline(task, run, { ...ap, ...patch })).toBe(0);
  }
  expect(
    workflowOrderDeadline(
      {
        ...task,
        executionBinding: { ...task.executionBinding, cluster: "mainnet" },
      },
      run,
      ap,
    ),
  ).toBe(0);
});

it("keeps the UTC date and seconds visible across a local midnight boundary", () => {
  expect(taskExpiryLabel(1798518600)).toContain("2026-12-29 04:30:00 UTC");
  expect(taskExpiryLabel(1798515393)).toContain("2026-12-29 03:36:33 UTC");
});

it("distinguishes unsettled task costs from confirmed charges", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { TaskRunInspector } = await import("./pages/TaskRunInspector");
  const render = (status: string, costMicroUsd?: number) =>
    renderToStaticMarkup(
      createElement(TaskRunInspector, {
        task: {
          id: "t",
          name: "Review",
          status: "paused",
          goalDomain: "research",
          scheduleKind: "interval",
          execMode: "ai_agent",
        },
        allTasks: [],
        wallets: [],
        personas: [],
        runningIds: [],
        detail: { runs: [{ id: "run", status, costMicroUsd, durationMs: 2 }] },
      } as unknown as Parameters<typeof TaskRunInspector>[0]),
    );
  for (const cost of [0, undefined]) {
    const html = render("uncertain", cost);
    expect(html).toContain("Cost unconfirmed");
    expect(html).not.toContain("$0.00");
  }
  const held = render("uncertain", 23);
  expect(held).toContain("Cost unconfirmed");
  expect(held).toContain("Recorded amount");
  expect(held).toContain("$0.000023");
  expect(render("completed", 23)).not.toContain("Cost unconfirmed");
});

it("keeps the strongest missed event warning through ordinary reloads", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { lookupWarning, TaskGapAlert } =
    await import("./pages/tasks/TaskToolbar");
  expect(lookupWarning(null, { taskLookupGap: "private" })).toBeNull();
  const first = lookupWarning(null, { taskLookupGap: "withheld" });
  expect(first).toBe("withheld");
  const strong = lookupWarning(first, { taskLookupGap: "limited" });
  expect(lookupWarning(strong, undefined)).toBe("limited");
  expect(lookupWarning(strong, { taskLookupGap: "withheld" })).toBe("limited");
  const render = (gap: typeof first) =>
    renderToStaticMarkup(
      createElement(TaskGapAlert, { gap, dismiss: () => {} }),
    );
  expect(render(null)).toBe("");
  expect(render(first)).toContain("Refresh the source");
  expect(render(strong)).toContain("Replay protection is limited");
  expect(render(strong)).toContain('role="alert"');
  expect(render(strong)).toContain("Dismiss");
});

it("keeps an imported ALO signal preview separate from Paper approval", async () => {
  const { previewHubSignal, signalPreviewScript } = await import("./tasks");
  const task = {
    id: "a/b",
    createdVia: "hub",
    status: "draft",
    execMode: "standalone",
    executionBinding: { venue: "lighter", symbol: "BTC" },
    policyHash: "policy",
    workflowGraph: {
      nodes: [
        { subtype: "interval" },
        { subtype: "market_candle", config: { interval: "5m" } },
        { subtype: "fasedscript", config: { scriptId: "rule" } },
        { subtype: "trade_order", config: { orderType: "alo" } },
        { subtype: "reflect_4gate" },
      ],
    },
  } as unknown as import("./tasks").UniversalTask;
  const ok = {
    mode: "signal_preview",
    scriptId: "rule",
    symbol: "BTC",
    interval: "5m",
    signal: "long",
    bars: 200,
  };
  const request = vi.fn().mockResolvedValue(ok);
  const core = { request } as unknown as Parameters<typeof previewHubSignal>[0];
  expect(await previewHubSignal(core, task)).toEqual(ok);
  expect(request).toHaveBeenCalledWith("tasks/a%2Fb/signal-preview", "POST", {
    policyHash: "policy",
  });
  for (const mismatch of [
    { reviewId: "fake" },
    { mode: "replay" },
    { scriptId: "other" },
    { symbol: "ETH" },
    { interval: "1m" },
    { bars: 0 },
    { signal: "private" },
  ]) {
    request.mockResolvedValueOnce({ ...ok, ...mismatch });
    await expect(previewHubSignal(core, task)).rejects.toThrow(
      "Signal preview unavailable",
    );
  }
  expect(signalPreviewScript({ ...task, execMode: "hybrid" })).toBe("");
  expect(signalPreviewScript({ ...task, createdVia: "hub_fork" })).toBe("");
  expect(
    request.mock.calls.every(([path]) => path.endsWith("/signal-preview")),
  ).toBe(true);
});
