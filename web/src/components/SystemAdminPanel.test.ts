import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import { SystemAdminPanel } from "./SystemAdminPanel";

const core = vi.hoisted(() => ({ mode: "ready", request: vi.fn() }));
vi.mock("../core", () => ({ useCore: () => core }));
vi.mock("../ui-preferences", () => ({ useUI: () => ({ t: String }) }));
vi.mock("./SystemBackupRestoreModal", () => ({
  SystemBackupRestoreModal: () => null,
}));

const write = vi.fn();
const state = vi.fn((initial: unknown) => [initial, write]);
let refresh: () => Promise<void>;
let cleanup: (() => void) | undefined;
vi.mock("react", async (original) => ({
  ...(await original<typeof import("react")>()),
  useRef: (current: unknown) => ({ current }),
  useCallback: (run: typeof refresh) => (refresh = run),
  useEffect: (run: () => typeof cleanup) => {
    cleanup = run();
  },
  useState: (initial: unknown) => state(initial),
}));

it.each(["after", "during", "unmount"])(
  "discards the initial health check %s a backup refresh or cleanup",
  async (order) => {
    let finish!: () => void;
    const delayed = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const old = { lastBackupAt: 1, staleWarning: false };
    const current = {
      lastBackupAt: 2,
      staleWarning: true,
      staleReason: "vault_keys_excluded",
    };
    core.request
      .mockReset()
      .mockReturnValueOnce(delayed)
      .mockResolvedValueOnce({})
      .mockResolvedValueOnce(old);
    SystemAdminPanel();
    let finishNext!: () => void;
    let next: Promise<void> | undefined;
    if (order === "unmount") cleanup?.();
    else {
      const doctor = new Promise<void>((resolve) => {
        finishNext = resolve;
      });
      core.request
        .mockReturnValueOnce(doctor)
        .mockResolvedValueOnce({})
        .mockResolvedValueOnce(current);
      next = refresh();
      if (order === "after") {
        finishNext();
        await next;
        expect(write).toHaveBeenCalledWith(current);
      }
    }
    write.mockClear();
    finish();
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(write).not.toHaveBeenCalled();
    if (order === "during") {
      finishNext();
      await next;
      expect(write).toHaveBeenCalledWith(current);
      expect(write).toHaveBeenLastCalledWith(false);
    }
  },
);

const fresh = {
  lastBackupAt: Date.now(),
  lastBackupMode: "full",
  lastBackupVersion: "fixture",
  lastBackupCustody: true,
  lastWalletCount: 1,
  currentWalletCount: 1,
  walletsCreatedSince: 0,
  staleWarning: false,
  custodyAvailable: true,
  custodyLocked: true,
  passkeyEnabled: true,
};

it.each([
  [null, false, "Unavailable"],
  [{}, false, "Unavailable"],
  [{ lastBackupAt: 1, staleWarning: false }, false, "Unavailable"],
  [fresh, true, "Loading"],
  [fresh, false, "Last backup"],
  [
    { ...fresh, staleWarning: true, staleReason: "inventory_unavailable" },
    false,
    "Wallet inventory unavailable",
  ],
  [
    {
      ...fresh,
      lastBackupAt: undefined,
      staleWarning: true,
      staleReason: "never_backed_up",
    },
    false,
    "Never backed up",
  ],
  [
    {
      ...fresh,
      lastBackupAt: undefined,
      staleWarning: true,
      staleReason: "delivery_unavailable",
    },
    false,
    "Unavailable",
  ],
] as const)(
  "renders backup status %j loading=%s as %s",
  (status, loading, label) => {
    // Supply the settled doctor, audit, backup and loading state without a DOM.
    for (const value of [null, null, status, loading])
      state.mockReturnValueOnce([value, write]);
    core.mode = "ready";
    core.request.mockReset().mockResolvedValue(null);
    const html = renderToStaticMarkup(SystemAdminPanel());
    cleanup?.();
    expect(html).toContain('id="sys-backup-status" role="status"');
    expect(html.match(/aria-describedby="sys-backup-status"/g)).toHaveLength(2);
    expect(html).toContain('data-testid="system-backup-freshness">' + label);
    expect(html.includes("sys-pill-ok")).toBe(label === "Last backup");
  },
);

it.each([
  ["idle", 0, "Idle · Active 0", true],
  ["running", 2, "Running · Active 2", true],
  ["draining", 1, "Finishing work · Active 1", false],
  ["draining", 0, "Finishing work · Active 0", false],
  ["stopped", 0, "Stopped · Active 0", false],
  ["stalled", 0, "Stalled · Active 0", false],
  ["stalled", 3, "Stalled · Active 3", false],
  ["stalled", -1, "Unavailable", false],
  ["unavailable", 0, "Unavailable", false],
  [undefined, 0, "Unavailable", false],
  ["private detail", 1, "Unavailable", false],
  ["idle", 1, "Unavailable", false],
  ["running", 0, "Running · Active 0", true],
  ["running", -1, "Unavailable", false],
  ["running", 1.5, "Unavailable", false],
  ["running", "private detail", "Unavailable", false],
  ["stopped", 1, "Unavailable", false],
] as const)(
  "reports worker %s with active=%s without leaking diagnostic fields",
  (name, active, label, healthy) => {
    const doctor = {
      healthy: true,
      signer: { connected: true },
      databases: [],
      taskWorker:
        name === undefined
          ? undefined
          : { state: name, active, detail: "private detail" },
    };
    for (const value of [doctor, null, null, false])
      state.mockReturnValueOnce([value, write]);
    core.request.mockReset().mockResolvedValue(null);
    const html = renderToStaticMarkup(SystemAdminPanel());
    cleanup?.();
    expect(html.match(/data-testid="system-task-worker"/g)).toHaveLength(1);
    expect(html).toContain('data-testid="system-task-worker">' + label);
    const finishing = name === "draining";
    const needsReview =
      finishing ||
      (name === "stopped" && active === 0) ||
      (name === "stalled" && active >= 0);
    expect(html.includes("Wait for pending work to finish.")).toBe(finishing);
    expect(
      html.includes("Check outstanding orders and charges before restarting."),
    ).toBe(needsReview);
    expect(html.includes('aria-describedby="sys-worker-guidance"')).toBe(
      needsReview,
    );
    for (const button of html.match(/<button\b.*?<\/button>/gs) ?? [])
      expect(button).not.toMatch(/restart/i);
    expect(html).not.toContain("private detail");
    expect(html).toContain(healthy ? ">Healthy<" : ">Needs attention<");
  },
);

it.each([
  [true, true, "Loading"],
  [false, false, "Running · Active 4"],
] as const)(
  "keeps health conservative during loading=%s with Core healthy=%s",
  (loading, healthy, label) => {
    const doctor = {
      healthy,
      signer: { connected: true },
      databases: [],
      taskWorker: { state: "running", active: 4 },
    };
    for (const value of [doctor, null, null, loading])
      state.mockReturnValueOnce([value, write]);
    core.request.mockReset().mockResolvedValue(null);
    const html = renderToStaticMarkup(SystemAdminPanel());
    cleanup?.();
    expect(html).toContain('data-testid="system-task-worker">' + label);
    expect(html).not.toContain(">Healthy<");
    if (loading) expect(html).not.toContain("Active 4");
    else expect(html).toContain(">Needs attention<");
  },
);

it("shows only known background issues and withholds healthy until recovery", () => {
  const doctor = {
    healthy: true,
    signer: { connected: true },
    databases: [],
    taskWorker: { state: "running", active: 0 },
    workers: {
      "trade evaluator": { state: "retrying", detail: "private detail" },
      drawdown: { state: "stalled" },
      "private detail": { state: "failed" },
    },
  };
  for (const value of [doctor, null, null, false])
    state.mockReturnValueOnce([value, write]);
  core.request.mockReset().mockResolvedValue(null);
  const html = renderToStaticMarkup(SystemAdminPanel());
  cleanup?.();
  expect(html).toContain("trade evaluator");
  expect(html).toContain("drawdown");
  expect(html).toContain("Needs attention");
  expect(html).not.toContain("private detail");
});

it.each([
  "failed",
  "stopped",
  "loading",
  "invalid",
  "overdue",
  "unknown",
  "recovered",
])("shows only relevant background worker timestamps for %s", (scenario) => {
  const now = Date.now();
  const check = {
    state:
      scenario === "stopped"
        ? "stopped"
        : scenario === "recovered"
          ? "ok"
          : "failed",
    lastSuccess: now - 60000,
    lastFailure: now - 1000,
    nextCheck: scenario === "overdue" ? now - 500 : now + 60000,
    detail: "private detail",
  };
  const doctor = {
    healthy: false,
    signer: {},
    databases: [],
    workers: {
      [scenario === "unknown" ? "private detail" : "worldintel-sync"]:
        scenario === "invalid"
          ? {
              ...check,
              lastSuccess: "private detail",
              lastFailure: now + 60000,
              nextCheck: Number.MAX_SAFE_INTEGER,
            }
          : check,
    },
  };
  for (const value of [doctor, null, null, scenario === "loading"])
    state.mockReturnValueOnce([value, write]);
  core.request.mockReset().mockResolvedValue(null);
  const html = renderToStaticMarkup(SystemAdminPanel());
  cleanup?.();
  expect(html).not.toContain("private detail");
  const history = ["failed", "stopped", "overdue"].includes(scenario);
  expect(html.includes("Last success")).toBe(history);
  expect(html.includes("Last failure")).toBe(history);
  expect(html.includes("Next check")).toBe(scenario === "failed");
  if (history) {
    expect(html).toContain(new Date(check.lastSuccess).toISOString());
    expect(html).toContain(new Date(check.lastFailure).toISOString());
  }
  if (scenario === "failed")
    expect(html).toContain(new Date(check.nextCheck).toISOString());
  for (const button of html.match(/<button\b.*?<\/button>/gs) ?? [])
    expect(button).not.toMatch(/restart/i);
});
