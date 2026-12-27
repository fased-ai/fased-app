import { expect, it } from "vitest";
import { settingsTabFromHash } from "./workspace-route";
it("opens Permissions in Settings", () =>
  expect(settingsTabFromHash("#settings/permissions")).toBe("permissions"));
import { permissionRows } from "./components/PermissionsPanel";
import { vi } from "vitest";
it("pins the selected account review and expiry when revoking, without widening controls", async () => {
  const until = "2099-01-01T00:00:00Z";
  const request = vi.fn().mockResolvedValueOnce([
    {
      accountName: "Personal",
      purpose: "chat",
      model: "Model",
      approved: true,
      classes: { identity: "masked" },
      until,
      review: "v1",
    },
  ]);
  const rows = await permissionRows(
    { mode: "ready", instanceId: "local", stream: vi.fn(), request },
    "Data",
  );
  expect(rows[1].source).toContain("Personal");
  expect(rows[1].actions?.map((a) => a.label)).toEqual(["Revoke"]);
  expect(request).toHaveBeenCalledTimes(1);
  await rows[1].actions![0].run();
  expect(request).toHaveBeenLastCalledWith(
    "agents/v2/ai-privacy/sharing",
    "PUT",
    { review: "v1", action: "revoke", until },
  );
});
it("includes read-only EVM wallets without a freeze action", async () => {
  const request = vi.fn(async (path: string) =>
    path === "evm/wallets"
      ? {
          wallets: [
            {
              name: "Cold",
              role: "watch",
              policy: { approvalMode: "bounded_auto" },
              rpc: { networkName: "Ethereum" },
            },
          ],
        }
      : { wallets: [], accounts: [] },
  );
  const rows = await permissionRows(
    {
      mode: "ready",
      instanceId: "local",
      stream: vi.fn(),
      request: request as import("./agents-v2").AgentV2CoreClient["request"],
    },
    "Wallets",
  );
  expect(rows).toMatchObject([
    { name: "Cold", status: "Read only", actions: [] },
  ]);
});

import { roleNames, pickRoute } from "./ai-routes";
it("keeps optional defaults separate from an explicit model binding", () => {
  const bound = { connectionRef: "one", model: "chosen" };
  expect(Object.values(roleNames)).toEqual(["Chat", "Tasks", "Review"]);
  expect(
    pickRoute({ fast: { connectionRef: "two", model: "new" } }, "fast", bound),
  ).toEqual(bound);
});
it("opens account access without exposing another account's grants", async () => {
  const request = vi.fn().mockResolvedValue([
    { connectionRef: "other", model: "other model", classes: {} },
    {
      connectionRef: "current",
      accountName: "Selected",
      model: "right model",
      classes: {},
    },
  ]);
  const rows = await permissionRows(
    { mode: "ready", instanceId: "local", stream: vi.fn(), request },
    "Data",
    "current",
  );
  expect(rows.map((row) => row.name)).toEqual([
    "Remote sharing",
    "right model",
  ]);
});

it("scopes Chat tools and Copilot evidence to one conversation and destination", async () => {
  const { conversationScope } = await import("./ai-routes");
  const pin = { connectionRef: "a", model: "m" };
  const key = conversationScope("local", "thread", pin);
  expect(
    new Set([
      key,
      conversationScope("local", "other", pin),
      conversationScope("remote", "thread", pin),
      conversationScope("local", "thread", { ...pin, model: "n" }),
      conversationScope("local", "thread", { ...pin, connectionRef: "b" }),
    ]).size,
  ).toBe(5);
});

it("uses the complete permission index and keeps Pause available for older active Tasks", async () => {
  const request = vi.fn(async (path: string) =>
    path === "tasks?view=permissions"
      ? [
          {
            id: "old",
            name: "Older",
            status: "active",
            approvalPolicy: "auto",
            expiresAt: 2000000000,
          },
        ]
      : [],
  );
  const rows = await permissionRows(
    {
      mode: "ready",
      instanceId: "local",
      stream: vi.fn(),
      request: request as import("./agents-v2").AgentV2CoreClient["request"],
    },
    "Tasks",
  );
  expect(rows).toMatchObject([
    { name: "Older", expiry: 2000000000, actions: [{ label: "Pause" }] },
  ]);
});
it("does not present frozen venue or archived EVM permissions as usable", async () => {
  const request = vi.fn(async (path: string) =>
    path === "wallets/venues"
      ? {
          accounts: [
            {
              name: "Venue",
              policy: {
                frozen: true,
                liveTradingEnabled: true,
                allowTasks: true,
                allowAgents: true,
                approvalMode: "bounded_auto",
              },
            },
          ],
        }
      : path === "evm/wallets"
        ? {
            wallets: [
              {
                name: "Archive",
                role: "trading",
                policy: { archived: true, allowAgents: true },
              },
            ],
          }
        : { wallets: [] },
  );
  const rows = await permissionRows(
    {
      mode: "ready",
      instanceId: "local",
      stream: vi.fn(),
      request: request as import("./agents-v2").AgentV2CoreClient["request"],
    },
    "Wallets",
  );
  expect(rows.map((r) => r.status)).toEqual(["Blocked", "Frozen"]);
  expect(rows.flatMap((r) => r.details)).not.toContain("Agents · Scoped");
  expect(rows.flatMap((r) => r.details)).not.toContain("Tasks · Scoped");
});

it("revokes a prepared bot start without running or editing the bot", async () => {
  const request = vi.fn().mockResolvedValue([
    {
      id: "bot",
      name: "Bot",
      status: "draft",
      approvalPolicy: "auto",
      startUntil: 2000000000,
    },
  ]);
  const rows = await permissionRows(
    { mode: "ready", instanceId: "local", stream: vi.fn(), request },
    "Tasks",
  );
  expect(rows[0]).toMatchObject({
    expiry: 2000000000,
    actions: [{ label: "Revoke" }],
  });
  await rows[0].actions![0].run();
  expect(request).toHaveBeenLastCalledWith(
    "tasks/bot/preapproval",
    "DELETE",
    {},
  );
});
it("does not present expired disclosures as usable or editable", async () => {
  const request = vi.fn().mockResolvedValue([
    {
      connectionRef: "a",
      model: "m",
      purpose: "chat",
      approved: true,
      classes: { financial: "full" },
      until: "2000-01-01T00:00:00Z",
      exact: true,
    },
  ]);
  const rows = await permissionRows(
    { mode: "ready", instanceId: "local", stream: vi.fn(), request },
    "Data",
  );
  expect(rows[1].status).toBe("Expired");
  expect(rows[1].details).toContain("financial · off");
  expect(rows[1].actions?.length ?? 0).toBe(0);
});
it("still offers revocation for a suspended grant, never wider access", async () => {
  const request = vi.fn().mockResolvedValue([
    {
      connectionRef: "a",
      model: "m",
      purpose: "chat",
      approved: false,
      classes: { financial: "full" },
      until: "2099-01-01T00:00:00Z",
      exact: true,
    },
  ]);
  const rows = await permissionRows(
    { mode: "ready", instanceId: "local", stream: vi.fn(), request },
    "Data",
  );
  expect(rows[1].actions?.map((a) => a.label)).toEqual(["Revoke"]);
});
it("exposes channel policies with DND respected and mining excluded", async () => {
  const channels = { telegram: true, webhook: true };
  const pref = { enabled: true, style: "banner", channels };
  const request = vi.fn(async (path: string) =>
    path === "automation/notifications/preferences"
      ? { engines: { news: pref, mine: pref }, dnd: true }
      : { tokens: [] },
  );
  const rows = await permissionRows(
    {
      mode: "ready",
      instanceId: "local",
      stream: vi.fn(),
      request: request as import("./agents-v2").AgentV2CoreClient["request"],
    },
    "Tools",
  );
  expect(rows.map((r) => [r.name, r.status])).toEqual([["news", "Off"]]);
});
it("labels an installed local Chat mask separately from cloud access", async () => {
  const request = vi.fn().mockResolvedValue([
    {
      provider: "local",
      method: "local",
      purpose: "chat",
      accountName: "Ollama",
      model: "qwen",
      approved: true,
      until: "2099-01-01T00:00:00Z",
      classes: { financial: "off" },
    },
  ]);
  const rows = await permissionRows(
    { mode: "ready", instanceId: "local", stream: vi.fn(), request },
    "Data",
  );
  expect(rows[1].status).toBe("Local mask");
});

it("names just the affected schedules, shows the earlier restriction and keeps Pause", async () => {
  const pin = {
    connectionRef: "personal",
    model: "m",
    inherited: true,
    interactive: true,
    scheduled: false,
    research: true,
    researchNode: true,
    shared: true,
    until: 2000000000,
    account: "Home",
  };
  const job = {
    name: "Digest",
    status: "active",
    approvalPolicy: "manual",
    nextRunAt: 2000000000,
    expiresAt: 2000000900,
    effectiveUntil: 2000000000,
    limit: "sharing",
    blockedBy: "sharing expiry",
    routes: [pin, pin],
  };
  const jobs = [
    job,
    { ...job, name: "Weekly" },
    {
      ...job,
      name: "Different",
      routes: [{ ...pin, connectionRef: "second" }],
    },
    { ...job, name: "New", routes: [{ ...pin, model: "new" }] },
    { ...job, name: "Draft", status: "draft" },
  ];
  const request = vi.fn(async (path: string) =>
    path === "tasks?view=permissions"
      ? jobs
      : [
          {
            ...pin,
            until: "2099-01-01T00:00:00Z",
            approved: true,
            purpose: "governor",
            classes: {},
          },
        ],
  );
  const core = {
    mode: "ready" as const,
    instanceId: "local",
    stream: vi.fn(),
    request: request as import("./agents-v2").AgentV2CoreClient["request"],
  };
  const data = await permissionRows(core, "Data");
  expect(data[1].details?.filter((d) => d.startsWith("Task ·"))).toEqual([
    "Task · Digest",
    "Task · Weekly",
  ]);
  const task = (await permissionRows(core, "Tasks"))[0];
  expect(task.expiry).toBe(2000000000);
  expect(task.status).toBe("Sharing ends before run");
  expect(task.details?.join(" ")).toContain("Next run");
  expect(task.details?.join(" ")).toContain("Home · m");
  expect(task.actions?.[0].label).toBe("Pause");
});

it("retains the winning restriction and deadline when a sharing change affects two Tasks", async () => {
  const model = { connectionRef: "primary", model: "m", purpose: "governor" };
  const job = {
    name: "Morning",
    status: "active",
    routes: [model],
    effectiveUntil: 2000000000,
    limit: "sharing",
    blockedBy: "sharing expiry",
  };
  const request = vi.fn(async (path: string) =>
    path.startsWith("tasks?")
      ? [
          job,
          {
            ...job,
            name: "Evening",
            limit: "task",
            effectiveUntil: 1999999999,
            blockedBy: "task expiry",
          },
        ]
      : [
          {
            ...model,
            accountName: "Local",
            approved: true,
            until: "2099-01-01T00:00:00Z",
            classes: {},
          },
        ],
  );
  const rows = await permissionRows(
    {
      mode: "ready",
      instanceId: "local",
      stream: vi.fn(),
      request: request as import("./agents-v2").AgentV2CoreClient["request"],
    },
    "Data",
  );
  const details = rows[1].details!.join(" ");
  expect(details).toContain("Sharing ends before run");
  expect(details).toContain("Task ends before run");
  for (const deadline of [2000000000, 1999999999])
    expect(details).toContain(new Date(deadline * 1000).toLocaleString());
});
