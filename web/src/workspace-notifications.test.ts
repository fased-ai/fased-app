import { afterEach, expect, it, vi } from "vitest";
import { createElement as h } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { WorkspaceStreamContext } from "./workspace-stream";
import { WorkspaceNotificationsProvider } from "./workspace-notifications";
import type { FasedStreamClient, StreamEnvelope } from "./stream-store";

const { effects, request } = vi.hoisted(() => ({
  effects: [] as Array<() => void | (() => void)>,
  request: vi.fn(async () => ({ notifications: [], unreadCount: 0 })),
}));
vi.mock("react", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react")>()),
  useEffect: (fn: () => void | (() => void)) => {
    effects.push(fn);
  },
}));
vi.mock("./core", () => ({
  useCore: () => ({ mode: "ready", instanceId: "one", request }),
}));
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  effects.length = 0;
  request.mockClear();
});

it("silently reloads the inbox once for a revision burst and drops pending refresh on cleanup", async () => {
  vi.useFakeTimers();
  vi.stubGlobal("window", new EventTarget());
  vi.stubGlobal(
    "document",
    Object.assign(new EventTarget(), { visibilityState: "visible" }),
  );
  let deliver!: (e: StreamEnvelope) => void;
  const unsubscribe = vi.fn();
  const client = {
    subscribe: (topic: string, fn: typeof deliver) => {
      expect(topic).toBe("automation");
      deliver = fn;
      return unsubscribe;
    },
  };
  renderToStaticMarkup(
    h(
      WorkspaceStreamContext.Provider,
      { value: client as unknown as FasedStreamClient },
      h(WorkspaceNotificationsProvider, { children: null }),
    ),
  );
  const cleanup = effects.map((fn) => fn());
  await vi.advanceTimersByTimeAsync(0);
  request.mockClear();
  let release!: () => void;
  const stale = vi.fn((): never[] => []);
  request.mockImplementationOnce(async () => {
    await new Promise<void>((resolve) => {
      release = resolve;
    });
    return {
      get notifications() {
        return stale();
      },
      unreadCount: 5,
    };
  });
  const changed = {
    type: "event",
    event: "notifications_changed",
    payload: { type: "notifications_changed", source: "news" },
  };
  for (let i = 0; i < 20; i++) deliver(changed);
  await vi.advanceTimersByTimeAsync(250);
  expect(request.mock.calls).toEqual([["automation/notifications?limit=50"]]);
  deliver({ type: "event", gap: true, topic: "automation" });
  await vi.advanceTimersByTimeAsync(250);
  expect(request).toHaveBeenCalledTimes(2);
  release();
  await vi.advanceTimersByTimeAsync(0);
  expect(stale).not.toHaveBeenCalled();
  deliver(changed);
  for (const close of cleanup) close?.();
  await vi.advanceTimersByTimeAsync(250);
  expect(request).toHaveBeenCalledTimes(2);
  expect(unsubscribe).toHaveBeenCalledOnce();
});
