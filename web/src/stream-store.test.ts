import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { CoreError } from "./core";
import type { SSEFrame } from "./agents-v2";
import {
  CrosshairBus,
  FasedStreamClient,
  marketPaneVisibility,
} from "./stream-store";

class MockWebSocket {
  static instances: MockWebSocket[] = [];
  readyState = 0;
  onopen: ((ev: unknown) => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onerror: ((ev: unknown) => void) | null = null;
  onclose: ((ev: unknown) => void) | null = null;
  sent: string[] = [];
  closed = false;

  constructor(
    readonly url: string,
    readonly protocols: string[],
  ) {
    MockWebSocket.instances.push(this);
  }

  send(data: string): void {
    this.sent.push(data);
  }

  close(): void {
    this.closed = true;
    this.readyState = 3;
  }

  triggerOpen(): void {
    this.readyState = 1;
    this.onopen?.({});
  }

  triggerMessage(data: unknown): void {
    this.onmessage?.({ data: JSON.stringify(data) });
  }

  triggerClose(): void {
    this.readyState = 3;
    this.onclose?.({});
  }
}

describe("FasedStreamClient and CrosshairBus", () => {
  beforeEach(() => {
    MockWebSocket.instances = [];
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("bounds overload hints and ignores malformed or unrelated headers", () => {
    vi.setSystemTime(new Date("2026-12-01T00:00:00Z"));
    const hint = (status: number, value: string) =>
      CoreError.fromResponse(status, null, undefined, value).retryAfterMs;
    expect(hint(429, "12")).toBe(12000);
    expect(hint(503, "Tue, 01 Dec 2026 00:00:17 GMT")).toBe(17000);
    expect(hint(503, "999999999999999")).toBe(3600000);
    expect(hint(400, "15")).toBeUndefined();
    for (const bad of [
      "-1",
      "2.5",
      "garbage",
      "12 seconds",
      "Sun, 01 Jan 2023 00:00:00 GMT",
    ])
      expect(hint(429, bad)).toBeUndefined();
  });

  it.each(["ws", "sse"])(
    "respects %s server backoff across topic churn",
    async (mode) => {
      vi.spyOn(Math, "random").mockReturnValue(0.5);
      const failed = vi
        .fn()
        .mockRejectedValue(CoreError.fromResponse(429, null, undefined, "5"));
      const client = new FasedStreamClient({
        isWails: () => mode === "sse",
        createWebSocket: (url, p) => new MockWebSocket(url, p),
      });
      client.setCore({ mode: "ready", request: failed, streamGet: failed });
      const stop = client.subscribe("tasks", vi.fn());
      await vi.advanceTimersByTimeAsync(100);
      stop();
      client.subscribe("automation", vi.fn());
      await vi.advanceTimersByTimeAsync(4900);
      expect(failed).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(1000);
      expect(failed).toHaveBeenCalledTimes(2);
      await vi.advanceTimersByTimeAsync(3900);
      expect(failed).toHaveBeenCalledTimes(2);
      client.dispose();
    },
  );

  it("uses independent tickets per tab and backs off repeated brief opens", async () => {
    vi.spyOn(Math, "random").mockReturnValue(0);
    let calls = 0;
    const request = vi
      .fn()
      .mockImplementation(async () => ({ ticket: "tab-" + ++calls }));
    const clients = Array.from(
      { length: 2 },
      () =>
        new FasedStreamClient({
          isWails: () => false,
          createWebSocket: (url, p) => new MockWebSocket(url, p),
        }),
    );
    for (const c of clients) {
      c.setCore({ mode: "ready", request, streamGet: vi.fn() });
      for (let i = 0; i < 70; i++)
        c.subscribe("trade:hyperliquid:" + i, vi.fn());
    }
    await vi.advanceTimersByTimeAsync(0);
    expect(calls).toBe(2);
    expect(MockWebSocket.instances.map((s) => s.protocols[1])).toEqual([
      "fased.ticket.tab-1",
      "fased.ticket.tab-2",
    ]);
    const flap = () => {
      const ws = MockWebSocket.instances.at(-1)!;
      ws.triggerOpen();
      ws.triggerClose();
    };
    flap();
    await vi.advanceTimersByTimeAsync(500);
    expect(calls).toBe(3);
    flap();
    await vi.advanceTimersByTimeAsync(999);
    expect(calls).toBe(3);
    await vi.advanceTimersByTimeAsync(1);
    expect(calls).toBe(4);
    for (const c of clients) c.dispose();
  });

  it.each(["ws", "sse"])(
    "accounts for every %s topic and fences replacement traffic",
    async (mode) => {
      const topics = [
        ...Array.from({ length: 66 }, (_, i) => "trade:hyperliquid:SYMBOL" + i),
        "hl_user:acct",
        "lighter_user:530",
        "tasks",
        "automation",
      ];
      const request = vi.fn().mockResolvedValue({ ticket: "test" });
      const seen = vi.fn();
      let sent: string[] = [];
      let send = (_frame: unknown) => {};
      const binding = {
        mode: "ready",
        request,
        streamGet: (
          route: string,
          opts: { signal?: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) =>
          new Promise<void>((resolve) => {
            sent = new URLSearchParams(route.split("?")[1])
              .get("topics")!
              .split(",");
            send = (frame) =>
              opts.onEvent({ event: "frame", data: JSON.stringify(frame) });
            opts.signal?.addEventListener("abort", () => resolve(), {
              once: true,
            });
          }),
      };
      const client = new FasedStreamClient({
        isWails: () => mode === "sse",
        createWebSocket: (url, p) => new MockWebSocket(url, p),
      });
      try {
        client.setCore(binding);
        const stops = topics.map((topic) => client.subscribe(topic, seen));
        await vi.advanceTimersByTimeAsync(50);
        if (mode === "ws") {
          expect(request).toHaveBeenCalledTimes(1);
          const ws = MockWebSocket.instances[0];
          ws.triggerOpen();
          sent = JSON.parse(ws.sent[0]).topics;
          const cb = ws.onmessage!;
          send = (frame) => cb({ data: JSON.stringify(frame) });
        }
        expect(sent).toHaveLength(64);
        expect(sent).toEqual(expect.arrayContaining(topics.slice(-4)));
        expect(
          seen.mock.calls.filter(([m]) => m.type === "error"),
        ).toHaveLength(6);
        const topic = "hl_user:acct";
        const ready = {
          type: "event",
          topic,
          event: "riskSync",
          payload: { data: "ready" },
        };
        seen.mockClear();
        send(ready);
        expect(seen).not.toHaveBeenCalled();
        send({ type: "ack", event: "sub", topics: sent.slice(0, 63) });
        send({ type: "ack", event: "sub", topics: [topic, "unknown"] });
        send({ type: "error", topic: sent[63], error: "permission denied" });
        expect(seen).toHaveBeenCalledWith(ready);
        const coverage = client.getCoverage();
        expect(coverage.desired).toHaveLength(70);
        expect(coverage.acknowledged).toHaveLength(63);
        expect(coverage.rejected.size).toBe(7);
        expect(coverage.pending).toEqual([]);
        const old = send;
        send({
          type: "event",
          topic,
          event: "userFills",
          payload: { data: "old" },
        });
        seen.mockClear();
        client.setCore({
          ...binding,
          request: vi.fn().mockResolvedValue({ ticket: "next" }),
        });
        old(ready);
        await vi.advanceTimersByTimeAsync(60);
        expect(
          seen.mock.calls.map(([m]) => m.payload?.data).filter(Boolean),
        ).toEqual(["pending", "pending"]);
        expect(client.getCoverage().acknowledged).toEqual([]);
        stops.forEach((stop) => stop());
      } finally {
        client.dispose();
      }
    },
  );

  it("rejects missing acknowledgements and promotes omitted topics after unsubscribe", async () => {
    const client = new FasedStreamClient({
      isWails: () => false,
      createWebSocket: (url, p) => new MockWebSocket(url, p),
    });
    const topics = Array.from(
      { length: 65 },
      (_, i) => "trade:hyperliquid:T" + i,
    );
    try {
      const stops = topics.map((t) => client.subscribe(t, vi.fn()));
      client.setCore({
        mode: "ready",
        request: vi.fn().mockResolvedValue({ ticket: "local" }),
        streamGet: vi.fn(),
      });
      await Promise.resolve();
      const ws = MockWebSocket.instances[0];
      ws.triggerOpen();
      ws.triggerMessage({
        type: "ack",
        event: "sub",
        topics: topics.slice(0, 64),
      });
      expect(client.getCoverage().acknowledged).toHaveLength(64);
      expect([...client.getCoverage().rejected.keys()]).toEqual([topics[64]]);
      stops[0]();
      expect(ws.sent.slice(-2).map((r) => JSON.parse(r))).toEqual([
        { op: "unsub", topics: [topics[0]] },
        { op: "sub", topics: [topics[64]] },
      ]);
      expect(client.getCoverage().pending).toEqual([topics[64]]);
      await vi.advanceTimersByTimeAsync(10001);
      ws.triggerMessage({ type: "ack", event: "sub", topics: [topics[64]] });
      expect(client.getCoverage().rejected.get(topics[64])).toMatch(
        /timed out/,
      );
    } finally {
      client.dispose();
    }
  });

  it.each([
    ["gap", "hl_user:acct"],
    ["overflow", "hl_user:acct"],
    ["event gap", "lighter_user:530"],
    ["overflow", "lighter_user:530"],
  ])(
    "revokes private readiness synchronously on %s for %s",
    async (loss, topic) => {
      const seen = vi.fn();
      const client = new FasedStreamClient({
        isWails: () => false,
        createWebSocket: (url, p) => new MockWebSocket(url, p),
      });
      try {
        client.setCore({
          mode: "ready",
          request: vi.fn().mockResolvedValue({ ticket: "test" }),
          streamGet: vi.fn(),
        });
        client.subscribe(topic, seen);
        await Promise.resolve();
        const ws = MockWebSocket.instances[0];
        ws.triggerOpen();
        ws.triggerMessage({ type: "ack", event: "sub", topics: [topic] });
        ws.triggerMessage({
          type: "event",
          topic,
          event: "riskSync",
          payload: { data: "ready" },
        });
        if (loss === "gap") ws.triggerMessage({ type: "gap", gap: true });
        else if (loss === "event gap")
          ws.triggerMessage({
            type: "event",
            topic,
            event: "account",
            payload: { kind: "positions" },
            gap: true,
          });
        else
          for (let i = 0; i < 257; i++)
            ws.triggerMessage({
              type: "event",
              topic,
              event: "userFills",
              payload: i,
            });
        expect(seen.mock.calls.map(([m]) => m.payload.data)).toEqual([
          "ready",
          "pending",
        ]);
        expect(client.getStatus()).toBe("reconnecting");
        await vi.advanceTimersByTimeAsync(50);
        expect(seen).toHaveBeenCalledTimes(2);
      } finally {
        client.dispose();
      }
    },
  );

  it("cancels queued workspace refreshes on hide and reloads once on resume", async () => {
    const { subscribeWorkspaceRefresh } = await import("./stream-store");
    const doc = Object.assign(new EventTarget(), {
      visibilityState: "visible",
    });
    vi.stubGlobal("document", doc);
    vi.stubGlobal("window", new EventTarget());
    const release = vi.fn(),
      reload = vi.fn();
    const subscribe = vi.fn<FasedStreamClient["subscribe"]>(() => release);
    const dispose = subscribeWorkspaceRefresh(
      { subscribe },
      ["tasks", "automation"],
      200,
      reload,
    );
    const first = subscribe.mock.calls[0][1];
    first({ type: "data" });
    doc.visibilityState = "hidden";
    doc.dispatchEvent(new Event("visibilitychange"));
    expect(release).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(250);
    expect(reload).not.toHaveBeenCalled();
    doc.visibilityState = "visible";
    doc.dispatchEvent(new Event("visibilitychange"));
    expect(reload).toHaveBeenCalledExactlyOnceWith(true);
    first({ type: "data" });
    await vi.advanceTimersByTimeAsync(250);
    expect(reload).toHaveBeenCalledTimes(1);
    subscribe.mock.calls[2][1]({ type: "data" });
    subscribe.mock.calls[3][1]({ type: "data" });
    await vi.advanceTimersByTimeAsync(250);
    expect(reload).toHaveBeenCalledTimes(2);
    expect(reload).toHaveBeenLastCalledWith(false);
    dispose();
    window.dispatchEvent(new Event("fased:workspace-refresh"));
    expect(release).toHaveBeenCalledTimes(4);
    expect(reload).toHaveBeenCalledTimes(2);
  });

  it("detaches a hidden pane and keeps other owners subscribed", async () => {
    const doc = Object.assign(new EventTarget(), {
      visibilityState: "visible",
    });
    vi.stubGlobal("document", doc);
    const client = new FasedStreamClient({
      createWebSocket: (url, protocols) => new MockWebSocket(url, protocols),
      isWails: () => false,
      resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
    });
    client.setCore({
      mode: "ready",
      request: vi.fn().mockResolvedValue({ ticket: "local" }),
      streamGet: vi.fn(),
    });
    const topic = "trade:hyperliquid:BTC";
    const owner = vi.fn();
    const pane = vi.fn();
    const release = client.subscribe(topic, owner);
    let stop: (() => void) | undefined;
    const sync = () => {
      stop?.();
      if (marketPaneVisibility.visible()) stop = client.subscribe(topic, pane);
    };
    sync();
    const dispose = marketPaneVisibility.subscribe(sync);
    await vi.advanceTimersByTimeAsync(250);
    const socket = MockWebSocket.instances[0];
    socket.triggerOpen();
    doc.visibilityState = "hidden";
    doc.dispatchEvent(new Event("visibilitychange"));
    expect(socket.closed).toBe(false);
    release();
    expect(socket.closed).toBe(true);
    doc.visibilityState = "visible";
    doc.dispatchEvent(new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(250);
    expect(MockWebSocket.instances).toHaveLength(2);
    dispose();
    stop?.();
    client.dispose();
  });

  it("keeps each symbol's source clock when mids arrive in one paint", async () => {
    const { subscribeMids } = await import("./use-market-mids");
    const { livePriceStore } = await import("./live-price-store");
    const client = new FasedStreamClient({
      createWebSocket: (url, protocols) => new MockWebSocket(url, protocols),
      isWails: () => false,
      resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
    });
    client.setCore({
      mode: "ready",
      request: vi.fn().mockResolvedValue({ ticket: "local" }),
      streamGet: vi.fn(),
    });
    const topic = "allmids:lighter_testnet";
    const close = subscribeMids(client, "lighter", "testnet");
    try {
      await vi.advanceTimersByTimeAsync(0);
      const socket = MockWebSocket.instances[0];
      socket.triggerOpen();
      const frame = (mids: Record<string, number>, timestamp: number) =>
        socket.triggerMessage({
          type: "event",
          topic,
          payload: { venue: "lighter_testnet", mids, timestamp },
        });
      const get = (symbol: string) =>
        livePriceStore.getEntry("lighter", symbol, { network: "testnet" })!;
      const now = Date.now();
      frame({ BTC: 100 }, now - 30000);
      frame({ ETH: 10 }, now);
      await vi.advanceTimersByTimeAsync(20);
      expect(livePriceStore.observation(get("BTC"))?.at).toBe(now - 30000);
      expect(livePriceStore.observation(get("ETH"))?.at).toBe(now);
      frame({ BTC: 102 }, now - 1000);
      frame({ BTC: 99 }, now - 2000);
      await vi.advanceTimersByTimeAsync(20);
      expect(get("BTC").price).toBe(102);
    } finally {
      close();
      client.dispose();
      livePriceStore.reset();
    }
  });

  it("keeps wrong-network mids out of coalesced frames", async () => {
    const client = new FasedStreamClient({
      createWebSocket: (url, protocols) => new MockWebSocket(url, protocols),
      isWails: () => false,
      resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
    });
    client.setCore({
      mode: "ready",
      request: vi.fn().mockResolvedValue({ ticket: "local" }),
      streamGet: vi.fn(),
    });
    const topic = "allmids:lighter_testnet";
    const seen = vi.fn();
    client.subscribe(topic, seen);
    await vi.advanceTimersByTimeAsync(0);
    const socket = MockWebSocket.instances[0];
    socket.triggerOpen();
    const frame = (
      venue: string,
      mids: Record<string, number>,
      timestamp: number,
    ) =>
      socket.triggerMessage({
        type: "event",
        topic,
        payload: { venue, mids, timestamp },
      });
    frame("lighter", { BTC: 99 }, 1);
    frame("lighter_testnet", { ETH: 10 }, 2);
    await vi.advanceTimersByTimeAsync(20);
    frame("lighter_testnet", { BTC: 11 }, 3);
    frame("lighter", { ETH: 100 }, 4);
    await vi.advanceTimersByTimeAsync(20);
    expect(seen.mock.calls.map(([m]) => m.payload.mids)).toEqual([
      { ETH: 10 },
      { BTC: 11 },
    ]);
    client.dispose();
  });

  it("isolates a failing pane during flush and risk invalidation", async () => {
    const client = new FasedStreamClient({
      createWebSocket: (url, protocols) => new MockWebSocket(url, protocols),
      isWails: () => false,
      resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
    });
    client.setCore({
      mode: "ready",
      request: vi.fn().mockResolvedValue({ ticket: "local" }),
      streamGet: vi.fn(),
    });
    const fail = () => {
      throw new Error("failed pane");
    };
    const trades = vi.fn(),
      risk = vi.fn();
    const topic = "trade:hyperliquid:BTC",
      account = "hl_user:account:vault";
    client.subscribe(topic, fail);
    client.subscribe(topic, trades);
    client.subscribe(account, fail);
    client.subscribe(account, risk);
    await vi.advanceTimersByTimeAsync(0);
    const socket = MockWebSocket.instances[0];
    socket.triggerOpen();
    for (const payload of [1, 2])
      socket.triggerMessage({ type: "event", topic, payload });
    await vi.advanceTimersByTimeAsync(20);
    expect(trades.mock.calls.map(([m]) => m.payload)).toEqual([1, 2]);
    socket.triggerClose();
    expect(risk.mock.lastCall?.[0]).toMatchObject({
      event: "riskSync",
      payload: { data: "pending" },
    });
    expect(client.getCoverage().acknowledged).toEqual([]);
    client.dispose();
  });

  it("does not retain late subscriptions after disposal", () => {
    const client = new FasedStreamClient();
    client.dispose();
    const off = client.subscribe("tasks", vi.fn());
    expect(client.getCoverage().desired).toEqual([]);
    off();
  });

  it("invalidates Hyperliquid risk immediately on disconnect, including queued ready events", async () => {
    const client = new FasedStreamClient({
      createWebSocket: (url, protocols) => new MockWebSocket(url, protocols),
      isWails: () => false,
      resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
    });
    client.setCore({
      mode: "ready",
      request: vi.fn().mockResolvedValue({ ticket: "local" }),
      streamGet: vi.fn(),
    });
    const topic = "hl_user:account:vault";
    const seen = vi.fn(),
      other = vi.fn();
    client.subscribe(topic, seen);
    client.subscribe("lighter_user:530", other);
    await vi.advanceTimersByTimeAsync(250);
    const socket = MockWebSocket.instances[0];
    socket.triggerOpen();
    socket.triggerMessage({
      type: "event",
      topic,
      event: "riskSync",
      payload: { data: "ready" },
    });
    socket.triggerClose();
    await vi.advanceTimersByTimeAsync(100);
    expect(seen.mock.lastCall?.[0]).toMatchObject({
      event: "riskSync",
      payload: { data: "pending" },
    });
    expect(other.mock.lastCall?.[0]).toMatchObject({
      topic: "lighter_user:530",
      event: "riskSync",
      payload: { data: "pending" },
    });
    client.dispose();
  });

  it("marks an ordered market queue overflow and refreshes once", async () => {
    const target = new EventTarget();
    vi.stubGlobal("window", target);
    const refresh = vi.fn();
    target.addEventListener("fased:workspace-refresh", refresh);
    const client = new FasedStreamClient({
      createWebSocket: (url, protocols) => new MockWebSocket(url, protocols),
      isWails: () => false,
      resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
    });
    client.setCore({
      mode: "ready",
      request: vi.fn().mockResolvedValue({ ticket: "local" }),
      streamGet: vi.fn(),
    });
    const topic = "trade:hyperliquid:BTC";
    const seen = vi.fn();
    client.subscribe(topic, seen);
    await vi.advanceTimersByTimeAsync(250);
    const socket = MockWebSocket.instances[0];
    socket.triggerOpen();
    for (let n = 0; n < 105; n++)
      socket.triggerMessage({ type: "event", topic, payload: n });
    await vi.advanceTimersByTimeAsync(300);
    expect(seen).toHaveBeenCalledTimes(100);
    expect(seen.mock.calls[0][0]).toMatchObject({ gap: true, payload: 5 });
    expect(refresh).toHaveBeenCalledTimes(1);
    client.dispose();
  });

  it.each(["ws", "sse"])(
    "refreshes Task status after %s reconnect even without a new event",
    async (mode) => {
      const target = new EventTarget();
      vi.stubGlobal("window", target);
      const refresh = vi.fn();
      target.addEventListener("fased:workspace-refresh", refresh);
      let disconnect = () => {};
      const client = new FasedStreamClient({
        createWebSocket: (url, protocols) => new MockWebSocket(url, protocols),
        isWails: () => mode === "sse",
        resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
      });
      client.setCore({
        mode: "ready",
        request: vi.fn().mockResolvedValue({ ticket: "local" }),
        streamGet: async (_, opts) =>
          new Promise<void>((resolve) => {
            disconnect = resolve;
            opts.onEvent({ event: "ready", data: "{}" });
          }),
      });
      client.subscribe("tasks", vi.fn());
      await vi.advanceTimersByTimeAsync(250);
      if (mode === "ws") {
        const socket = MockWebSocket.instances[0];
        socket.triggerOpen();
        disconnect = () => socket.triggerClose();
      }
      await vi.advanceTimersByTimeAsync(250);
      expect(refresh).not.toHaveBeenCalled();
      disconnect();
      await vi.advanceTimersByTimeAsync(600);
      if (mode === "ws") MockWebSocket.instances[1].triggerOpen();
      await vi.advanceTimersByTimeAsync(250);
      expect(refresh).toHaveBeenCalledTimes(1);
      client.dispose();
    },
  );

  async function gapStream(mode: string, topic: string) {
    const target = new EventTarget();
    vi.stubGlobal("window", target);
    const refresh = vi.fn();
    target.addEventListener("fased:workspace-refresh", refresh);
    let send: (data: unknown) => void = () => {
      throw Error("not connected");
    };
    const client = new FasedStreamClient({
      createWebSocket: (url, protocols) => new MockWebSocket(url, protocols),
      isWails: () => mode === "sse",
      resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
    });
    const bind = () =>
      client.setCore({
        mode: "ready",
        request: vi.fn().mockResolvedValue({ ticket: "local" }),
        streamGet: async (_, opts) =>
          new Promise<void>((resolve) => {
            send = (data) =>
              opts.onEvent({ event: "message", data: JSON.stringify(data) });
            opts.signal?.addEventListener("abort", () => resolve(), {
              once: true,
            });
          }),
      });
    bind();
    const seen = vi.fn();
    const unsubscribe = client.subscribe(topic, seen);
    const connect = async () => {
      await vi.advanceTimersByTimeAsync(250);
      if (mode === "ws") {
        const sock = MockWebSocket.instances.at(-1)!;
        sock.triggerOpen();
        send = (data) => sock.triggerMessage(data);
      }
    };
    await connect();
    return {
      client,
      seen,
      unsubscribe,
      refresh,
      send: (data: unknown) => send(data),
      replace: async () => {
        bind();
        await connect();
      },
    };
  }

  it.each(["ws", "sse"])(
    "skips %s listeners removed by an earlier callback in the same delivery",
    async (mode) => {
      for (const topic of [
        "trade:hyperliquid:BTC",
        "tasks",
        "hl_user:account:vault",
      ]) {
        const { client, send, seen } = await gapStream(mode, topic);
        const removed = vi.fn();
        const off = client.subscribe(topic, removed);
        seen.mockImplementationOnce(off);
        send({
          type: "event",
          topic,
          event: topic.startsWith("hl_user") ? "riskSync" : "update",
          payload: { data: "pending" },
        });
        await vi.advanceTimersByTimeAsync(20);
        expect(seen).toHaveBeenCalledOnce();
        expect.soft(removed, topic).not.toHaveBeenCalled();
        client.dispose();
      }
    },
  );

  it.each(["ws", "sse"])(
    "preserves only the strongest %s task lookup gap across same-frame logs",
    async (mode) => {
      const { client, send, refresh, seen, replace } = await gapStream(
        mode,
        "tasks",
      );
      const withheld =
        "Task subscription lookup failed. Refresh the source before acting.";
      const limited =
        "Task subscription lookup failed. Replay protection is limited. Refresh the source before acting.";
      const gap = (reason: string) => ({
        type: "event",
        topic: "tasks",
        event: "tasks.resync",
        gap: true,
        payload: { reason, privateData: "never copy" },
      });
      const log = { type: "event", topic: "tasks", event: "task.log" };
      send(gap(withheld));
      send(log);
      await vi.advanceTimersByTimeAsync(199);
      expect(refresh).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(1);
      expect(seen).toHaveBeenLastCalledWith(log);
      expect(refresh.mock.calls[0][0].detail).toEqual({
        taskLookupGap: "withheld",
      });
      for (const reason of [withheld, limited, limited, withheld])
        send(gap(reason));
      send(log);
      await vi.advanceTimersByTimeAsync(200);
      expect(refresh).toHaveBeenCalledTimes(2);
      expect(refresh.mock.calls[1][0].detail).toEqual({
        taskLookupGap: "limited",
      });
      send(gap(withheld + " private error"));
      send({ ...gap(limited), event: "task.log" });
      send({ ...gap(limited), gap: false });
      await vi.advanceTimersByTimeAsync(200);
      expect(refresh).toHaveBeenCalledTimes(3);
      expect(refresh.mock.calls[2][0].detail).toBeUndefined();
      send(gap(limited));
      await replace();
      expect(refresh).toHaveBeenCalledTimes(3);
      send({ type: "gap", gap: true });
      await vi.advanceTimersByTimeAsync(200);
      expect(refresh.mock.calls[3][0].detail).toBeUndefined();
      send(gap(withheld));
      client.dispose();
      await vi.advanceTimersByTimeAsync(250);
      expect(refresh).toHaveBeenCalledTimes(4);
    },
  );

  it.each(["ws", "sse"])(
    "coalesces %s gaps into one workspace refresh without replay",
    async (mode) => {
      const { client, seen, unsubscribe, refresh, send } = await gapStream(
        mode,
        "intel",
      );
      send({ type: "event", topic: "inactive", gap: true });
      await vi.advanceTimersByTimeAsync(1000);
      expect(refresh).not.toHaveBeenCalled();
      send({ type: "gap", gap: true });
      send({ type: "gap", gap: true });
      await vi.advanceTimersByTimeAsync(1000);
      expect(refresh).toHaveBeenCalledTimes(1);
      expect(seen).not.toHaveBeenCalled();
      send({
        type: "event",
        topic: "intel",
        event: "prediction",
        gap: true,
        payload: { id: "current" },
      });
      await vi.advanceTimersByTimeAsync(1000);
      expect(refresh).toHaveBeenCalledTimes(2);
      expect(seen).toHaveBeenCalledTimes(1);
      send({ type: "gap", gap: true });
      unsubscribe();
      await vi.advanceTimersByTimeAsync(1000);
      expect(refresh).toHaveBeenCalledTimes(2);
      client.dispose();
    },
  );

  it("ref-counts subscriptions, coalesces 16ms candle ticks, and preserves trades in order", async () => {
    const request = vi.fn().mockResolvedValue({ ticket: "tk-123" });
    const streamGet = vi.fn().mockResolvedValue(undefined);

    const client = new FasedStreamClient({
      createWebSocket: (url, protos) => new MockWebSocket(url, protos),
      isWails: () => false,
      resolveWSURL: () => "ws://127.0.0.1:8080/api/v1/stream",
    });

    client.setCore({ mode: "ready", request, streamGet });

    const c1: unknown[] = [];
    const c2: unknown[] = [];
    const trades: unknown[] = [];
    const topicCandle = "candle:hyperliquid:BTC:1h:standard";
    const topicTrade = "trade:hyperliquid:BTC";

    const unsub1 = client.subscribe(topicCandle, (m) => c1.push(m.payload));
    const unsub2 = client.subscribe(topicCandle, (m) => c2.push(m.payload));
    const unsubTrade = client.subscribe(topicTrade, (m) =>
      trades.push(m.payload),
    );

    await vi.runAllTicks();
    await Promise.resolve();
    expect(request).toHaveBeenCalledWith("stream/ticket", "POST", {});
    expect(MockWebSocket.instances).toHaveLength(1);
    const sock = MockWebSocket.instances[0];
    expect(sock.protocols).toEqual(["fased.stream.v1", "fased.ticket.tk-123"]);

    sock.triggerOpen();
    expect(client.getStatus()).toBe("ws");
    expect(JSON.parse(sock.sent[0])).toEqual({
      op: "sub",
      topics: [topicCandle, topicTrade],
    });

    // Push 100 candle frames in one frame + 3 trades; candle must coalesce to 1 delivery (close=199).
    for (let i = 100; i < 200; i++) {
      sock.triggerMessage({
        type: "event",
        topic: topicCandle,
        event: "candle",
        payload: { time: 1760000000, close: i },
      });
    }
    for (const px of [101, 102, 103]) {
      sock.triggerMessage({
        type: "event",
        topic: topicTrade,
        event: "trade",
        payload: { id: `t-${px}`, price: px },
      });
    }

    expect(c1).toEqual([]);
    await vi.advanceTimersByTimeAsync(20);
    expect(c1).toEqual([{ time: 1760000000, close: 199 }]);
    expect(c2).toEqual([{ time: 1760000000, close: 199 }]);
    expect(trades).toEqual([
      { id: "t-101", price: 101 },
      { id: "t-102", price: 102 },
      { id: "t-103", price: 103 },
    ]);

    // Removing 1 of 2 candle listeners must NOT send unsub; removing the second DOES.
    unsub1();
    expect(sock.sent).toHaveLength(1);
    unsub2();
    expect(JSON.parse(sock.sent[1])).toEqual({
      op: "unsub",
      topics: [topicCandle],
    });

    // Removing last topic closes WS cleanly -> idle.
    unsubTrade();
    expect(sock.closed).toBe(true);
    expect(client.getStatus()).toBe("idle");
    client.dispose();
  });

  it("falls back to unified multiplexed SSE on Wails desktop or repeated WS failures", async () => {
    const request = vi.fn().mockRejectedValue(new Error("ws blocked"));
    let capturedRoute = "";
    const sink: { onEvent?: (f: SSEFrame) => void } = {};
    const streamGet = vi.fn().mockImplementation(
      (
        route: string,
        opts: { signal?: AbortSignal; onEvent: (f: SSEFrame) => void },
      ) =>
        new Promise<void>((resolve) => {
          capturedRoute = route;
          sink.onEvent = opts.onEvent;
          opts.signal?.addEventListener("abort", () => resolve(), {
            once: true,
          });
        }),
    );

    const wailsClient = new FasedStreamClient({
      createWebSocket: (url, protos) => new MockWebSocket(url, protos),
      isWails: () => true,
    });
    wailsClient.setCore({ mode: "ready", request, streamGet });

    const seen: unknown[] = [];
    const unsub = wailsClient.subscribe(
      "candle:hyperliquid:BTC:1h:standard",
      (m) => seen.push(m.payload),
    );
    await Promise.resolve();
    expect(request).not.toHaveBeenCalled();
    expect(wailsClient.getStatus()).toBe("sse");
    expect(decodeURIComponent(capturedRoute)).toBe(
      "stream/sse?topics=candle:hyperliquid:BTC:1h:standard",
    );

    sink.onEvent?.({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "candle:hyperliquid:BTC:1h:standard",
        event: "candle",
        payload: { time: 1760000000, close: 94555 },
      }),
    });
    await vi.advanceTimersByTimeAsync(20);
    expect(seen).toEqual([{ time: 1760000000, close: 94555 }]);

    // Locking core must abort active SSE stream and transition to idle.
    wailsClient.setCore({ mode: "locked", request, streamGet });
    expect(wailsClient.getStatus()).toBe("idle");
    unsub();
    wailsClient.dispose();

    // Non-Wails client falls back cleanly after 2 WS handshake failures.
    const fbClient = new FasedStreamClient({
      createWebSocket: (url, protos) => new MockWebSocket(url, protos),
      isWails: () => false,
    });
    fbClient.setCore({ mode: "ready", request, streamGet });
    const unsubFb = fbClient.subscribe(
      "candle:binance:BTCUSDT:1m:standard",
      () => {},
    );
    await Promise.resolve();
    await vi.advanceTimersByTimeAsync(600);
    await Promise.resolve();
    expect(fbClient.getStatus()).toBe("sse");
    unsubFb();
    fbClient.dispose();
  });

  it("multiplexes all topics including allmids:, hl_user:, intel, tasks, and candles on 1 unified Desktop SSE connection", async () => {
    const active = new Set<string>();
    const handlers = new Map<string, (f: SSEFrame) => void>();
    let latestRoute = "";
    const streamGet = vi.fn().mockImplementation(
      (
        route: string,
        opts: { signal?: AbortSignal; onEvent: (f: SSEFrame) => void },
      ) =>
        new Promise<void>((resolve) => {
          latestRoute = route;
          active.add(route);
          handlers.set(route, opts.onEvent);
          opts.signal?.addEventListener(
            "abort",
            () => {
              active.delete(route);
              resolve();
            },
            { once: true },
          );
        }),
    );

    const wailsClient = new FasedStreamClient({
      isWails: () => true,
      createWebSocket: () => {
        throw new Error("should not dial WS on Wails");
      },
    });
    wailsClient.setCore({
      mode: "ready",
      request: vi.fn(),
      streamGet,
    });

    const intelSeen: unknown[] = [];
    const tasksSeen: unknown[] = [];
    const candleSeen: unknown[] = [];
    const midsSeen: unknown[] = [];
    const hlUserSeen: unknown[] = [];
    const u1 = wailsClient.subscribe("intel", (m) => intelSeen.push(m.payload));
    const u2 = wailsClient.subscribe("tasks", (m) => tasksSeen.push(m.payload));
    const u3 = wailsClient.subscribe(
      "candle:hyperliquid:BTC-PERP:15m:heikin_ashi",
      (m) => candleSeen.push(m.payload),
    );
    const u4 = wailsClient.subscribe("allmids:hyperliquid", (m) =>
      midsSeen.push(m.payload),
    );
    const u5 = wailsClient.subscribe("hl_user:acct-1", (m) =>
      hlUserSeen.push(m.payload),
    );
    await vi.advanceTimersByTimeAsync(50);
    await Promise.resolve();
    expect(wailsClient.getStatus()).toBe("sse");
    // All 5 topics share a SINGLE unified SSE stream!
    expect(active.size).toBe(1);
    const decoded = decodeURIComponent(latestRoute);
    expect(decoded).toContain("allmids:hyperliquid");
    expect(decoded).toContain("hl_user:acct-1");
    expect(decoded).toContain("intel");
    expect(decoded).toContain("tasks");
    expect(decoded).toContain("candle:hyperliquid:BTC-PERP:15m:heikin_ashi");

    const emit = handlers.get(latestRoute)!;
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "intel",
        event: "sync_complete",
        ts: 1760000100000,
        payload: { type: "sync_complete", timestamp: 1760000100000 },
      }),
    });
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "tasks",
        event: "cycle_complete",
        ts: 1760000200000,
        payload: { type: "cycle_complete", timestamp: 1760000200000 },
      }),
    });
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "candle:hyperliquid:BTC-PERP:15m:heikin_ashi",
        event: "candle",
        ts: 1760000300000,
        payload: { time: 1760000300, close: 95123 },
      }),
    });
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "allmids:hyperliquid",
        event: "allmids",
        ts: 1760000310000,
        payload: { venue: "hyperliquid", mids: { BTC: 95200 } },
      }),
    });
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "hl_user:acct-1",
        event: "orderUpdates",
        ts: 1760000320000,
        payload: { channel: "orderUpdates", data: [{ oid: 77 }] },
      }),
    });

    await vi.advanceTimersByTimeAsync(20);
    expect(intelSeen).toEqual([
      { type: "sync_complete", timestamp: 1760000100000 },
    ]);
    expect(tasksSeen).toEqual([
      { type: "cycle_complete", timestamp: 1760000200000 },
    ]);
    expect(candleSeen).toEqual([{ time: 1760000300, close: 95123 }]);
    expect(midsSeen).toEqual([{ venue: "hyperliquid", mids: { BTC: 95200 } }]);
    expect(hlUserSeen).toEqual([
      { channel: "orderUpdates", data: [{ oid: 77 }] },
    ]);

    u1();
    u2();
    u3();
    u4();
    u5();
    wailsClient.dispose();
  });

  it("wires mining and mining:price over unified SSE on Wails desktop", async () => {
    let latestRoute = "";
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
          latestRoute = route;
          handlers.set(route, opts.onEvent);
          return new Promise<void>((resolve) => {
            opts.signal.addEventListener("abort", () => resolve(), {
              once: true,
            });
          });
        },
      );
    const wailsClient = new FasedStreamClient({
      isWails: () => true,
      createWebSocket: () => {
        throw new Error("should not dial WS on Wails");
      },
    });
    wailsClient.setCore({ mode: "ready", request: vi.fn(), streamGet });

    const ticks: unknown[] = [];
    const unsub = wailsClient.subscribe("mining:price", (m) =>
      ticks.push(m.payload),
    );
    await vi.runAllTicks();
    await Promise.resolve();

    expect(decodeURIComponent(latestRoute)).toBe(
      "stream/sse?topics=mining:price",
    );
    handlers.get(latestRoute)?.({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "mining:price",
        event: "tick",
        payload: {
          quote: 95123.5,
          activeFeed: "kraken",
          stale: false,
        },
      }),
    });
    await vi.advanceTimersByTimeAsync(20);
    expect(ticks).toEqual([
      { quote: 95123.5, activeFeed: "kraken", stale: false },
    ]);
    unsub();
    wailsClient.dispose();
  });

  it("delivers CrosshairBus updates synchronously to listeners outside React", () => {
    const bus = new CrosshairBus();
    const got: unknown[] = [];
    const unsub = bus.subscribe((pt) => got.push(pt));
    bus.publish({ sourceId: "tile-1", time: 1760000000, price: 94000 });
    unsub();
    bus.publish({ sourceId: "tile-1", time: 1760003600, price: 94100 });
    expect(got).toEqual([
      { sourceId: "tile-1", time: 1760000000, price: 94000 },
    ]);
  });

  it("defers frame flushes while document is hidden and flushes on visibilitychange", async () => {
    let visState: DocumentVisibilityState = "hidden";
    const target = new EventTarget();
    vi.stubGlobal("document", {
      get visibilityState() {
        return visState;
      },
      addEventListener: target.addEventListener.bind(target),
      removeEventListener: target.removeEventListener.bind(target),
      dispatchEvent: target.dispatchEvent.bind(target),
    });
    let latestRoute = "";
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
          latestRoute = route;
          handlers.set(route, opts.onEvent);
          return new Promise<void>((resolve) => {
            opts.signal.addEventListener("abort", () => resolve(), {
              once: true,
            });
          });
        },
      );
    const client = new FasedStreamClient({
      isWails: () => true,
      createWebSocket: () => {
        throw new Error("should not dial WS on Wails");
      },
    });
    try {
      client.setCore({ mode: "ready", request: vi.fn(), streamGet });
      const seen: unknown[] = [];
      const unsub = client.subscribe("tasks", (m) => seen.push(m.payload));
      await vi.runAllTicks();
      await Promise.resolve();

      expect(latestRoute).toBe("stream/sse?topics=tasks");
      handlers.get(latestRoute)?.({
        event: "frame",
        data: JSON.stringify({
          type: "event",
          topic: "tasks",
          event: "task_updated",
          payload: { id: "t-1", status: "active" },
        }),
      });
      await vi.advanceTimersByTimeAsync(200);
      expect(seen).toEqual([]);

      visState = "visible";
      document.dispatchEvent(new Event("visibilitychange"));
      await vi.advanceTimersByTimeAsync(20);
      expect(seen).toEqual([{ id: "t-1", status: "active" }]);

      unsub();
    } finally {
      client.dispose();
      vi.unstubAllGlobals();
    }
  });

  it("delivers multiple automation and hl_user frames losslessly and immediately while hidden (OS Push/audio)", async () => {
    const target = new EventTarget();
    vi.stubGlobal("document", {
      get visibilityState() {
        return "hidden" as DocumentVisibilityState;
      },
      addEventListener: target.addEventListener.bind(target),
      removeEventListener: target.removeEventListener.bind(target),
      dispatchEvent: target.dispatchEvent.bind(target),
    });
    let latestRoute = "";
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
          latestRoute = route;
          handlers.set(route, opts.onEvent);
          return new Promise<void>((resolve) => {
            opts.signal.addEventListener("abort", () => resolve(), {
              once: true,
            });
          });
        },
      );
    const client = new FasedStreamClient({
      isWails: () => true,
      createWebSocket: () => {
        throw new Error("should not dial WS on Wails");
      },
    });
    try {
      client.setCore({ mode: "ready", request: vi.fn(), streamGet });
      const seen: unknown[] = [];
      const hlSeen: unknown[] = [];
      const unsub = client.subscribe("automation", (m) => seen.push(m.payload));
      const unsubHL = client.subscribe("hl_user:acct-9", (m) =>
        hlSeen.push(m.payload),
      );
      await vi.advanceTimersByTimeAsync(50);
      await Promise.resolve();

      expect(decodeURIComponent(latestRoute)).toBe(
        "stream/sse?topics=automation,hl_user:acct-9",
      );
      const emit = handlers.get(latestRoute)!;
      emit({
        event: "frame",
        data: JSON.stringify({
          type: "event",
          topic: "automation",
          event: "notification",
          payload: { type: "notification", notification: { id: "n1" } },
        }),
      });
      emit({
        event: "frame",
        data: JSON.stringify({
          type: "event",
          topic: "automation",
          event: "notification",
          payload: { type: "notification", notification: { id: "n2" } },
        }),
      });
      emit({
        event: "frame",
        data: JSON.stringify({
          type: "event",
          topic: "automation",
          event: "trigger_fired",
          payload: { type: "trigger_fired", trigger: { id: "a1" } },
        }),
      });
      emit({
        event: "frame",
        data: JSON.stringify({
          type: "event",
          topic: "hl_user:acct-9",
          event: "userEvents",
          payload: { channel: "userEvents", fills: [{ oid: 9 }] },
        }),
      });
      await vi.advanceTimersByTimeAsync(10);
      expect(seen).toEqual([
        { type: "notification", notification: { id: "n1" } },
        { type: "notification", notification: { id: "n2" } },
        { type: "trigger_fired", trigger: { id: "a1" } },
      ]);
      expect(hlSeen).toEqual([{ channel: "userEvents", fills: [{ oid: 9 }] }]);
      unsub();
      unsubHL();
    } finally {
      client.dispose();
      vi.unstubAllGlobals();
    }
  });

  it("wires tasks, composite, liquidation, mining, intel, and automation on 1 unified SSE stream and cleanly resubscribes on topic changes", async () => {
    const active = new Set<string>();
    const aborted: string[] = [];
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    let latestRoute = "";
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
          latestRoute = route;
          active.add(route);
          handlers.set(route, opts.onEvent);
          return new Promise<void>((resolve) => {
            opts.signal.addEventListener(
              "abort",
              () => {
                active.delete(route);
                aborted.push(route);
                resolve();
              },
              { once: true },
            );
          });
        },
      );
    const wailsClient = new FasedStreamClient({
      isWails: () => true,
      createWebSocket: () => {
        throw new Error("should not dial WS on Wails");
      },
    });
    wailsClient.setCore({ mode: "ready", request: vi.fn(), streamGet });

    const miningEvents: unknown[] = [];
    const miningPrices: unknown[] = [];
    const liqSeen: unknown[] = [];
    const compSeen: unknown[] = [];
    const uMining = wailsClient.subscribe("mining", (m) =>
      miningEvents.push(m.payload),
    );
    const uPrice = wailsClient.subscribe("mining:price", (m) =>
      miningPrices.push(m.payload),
    );
    const uMarket = wailsClient.subscribe(
      "candle:hyperliquid:BTC:1m",
      () => {},
    );
    const uTasks = wailsClient.subscribe("tasks", () => {});
    const uIntel = wailsClient.subscribe("intel", () => {});
    const uAuto = wailsClient.subscribe("automation", () => {});
    const uLiq = wailsClient.subscribe("liquidation:BTC", (m) =>
      liqSeen.push(m.payload),
    );
    const uComp = wailsClient.subscribe("composite:BTC", (m) =>
      compSeen.push(m.payload),
    );
    await vi.advanceTimersByTimeAsync(50);

    // Every topic including intel + mining + market + tasks + automation shares 1 unified SSE slot.
    expect(active.size).toBe(1);
    const decoded = decodeURIComponent(latestRoute);
    expect(decoded).toContain("automation");
    expect(decoded).toContain("intel");
    expect(decoded).toContain("tasks");
    expect(decoded).toContain("mining");
    expect(decoded).toContain("mining:price");
    expect(decoded).toContain("liquidation:BTC");
    expect(decoded).toContain("composite:BTC");

    // Only sustained traffic resets backoff after a flapping transport.
    (wailsClient as unknown as { retryAttempt: number }).retryAttempt = 5;
    handlers.get(latestRoute)?.({
      event: "ready",
      data: JSON.stringify({ type: "ready" }),
    });
    expect(
      (wailsClient as unknown as { retryAttempt: number }).retryAttempt,
    ).toBe(5);
    vi.setSystemTime(Date.now() + 10000);
    handlers.get(latestRoute)?.({ event: "heartbeat", data: "{}" });
    expect(
      (wailsClient as unknown as { retryAttempt: number }).retryAttempt,
    ).toBe(0);

    const emit = handlers.get(latestRoute)!;
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "mining:price",
        event: "tick",
        payload: { priceUsd: 98100 },
      }),
    });
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "mining",
        event: "round",
        payload: { type: "round", roundId: 42 },
      }),
    });
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "liquidation:BTC",
        event: "liquidation",
        payload: { sizeUsd: 250000 },
      }),
    });
    emit({
      event: "frame",
      data: JSON.stringify({
        type: "event",
        topic: "composite:BTC",
        event: "composite",
        payload: { markPrice: 95200 },
      }),
    });
    await vi.advanceTimersByTimeAsync(20);
    expect(miningPrices).toEqual([{ priceUsd: 98100 }]);
    expect(miningEvents).toEqual([{ type: "round", roundId: 42 }]);
    expect(liqSeen).toEqual([{ sizeUsd: 250000 }]);
    expect(compSeen).toEqual([{ markPrice: 95200 }]);

    // Unsubscribing tasks debounces and reconnects the single unified stream without tasks.
    const prevRoute = latestRoute;
    uTasks();
    await vi.advanceTimersByTimeAsync(50);
    expect(aborted).toContain(prevRoute);
    expect(active.size).toBe(1);
    expect(decodeURIComponent(latestRoute)).not.toContain(",tasks");
    expect(decodeURIComponent(latestRoute)).toContain("intel");
    expect(decodeURIComponent(latestRoute)).toContain("automation");

    uMining();
    uPrice();
    uMarket();
    uIntel();
    uAuto();
    uLiq();
    uComp();
    wailsClient.dispose();
  });
});

it("does not leak visibility listeners from a discarded workspace render", () => {
  const addEventListener = vi.fn(),
    removeEventListener = vi.fn();
  vi.stubGlobal("document", { addEventListener, removeEventListener });
  try {
    new FasedStreamClient();
    expect(addEventListener).not.toHaveBeenCalled();
    const client = new FasedStreamClient();
    const binding = {
      mode: "ready" as const,
      request: vi.fn(),
      streamGet: vi.fn(),
    };
    client.setCore(binding);
    client.setCore(binding);
    expect(addEventListener).toHaveBeenCalledTimes(1);
    client.dispose();
    expect(removeEventListener).toHaveBeenCalledWith(
      "visibilitychange",
      addEventListener.mock.calls[0][1],
    );
  } finally {
    vi.unstubAllGlobals();
  }
});

it("shares a price publisher per stream and network until the last pane leaves", async () => {
  const { subscribeMids } = await import("./use-market-mids");
  const { livePriceStore } = await import("./live-price-store");
  const stop = vi.fn();
  const subscribe = vi.fn<FasedStreamClient["subscribe"]>(() => stop);
  const client = { subscribe };
  const apply = vi
    .spyOn(livePriceStore, "applyAllMids")
    .mockImplementation(() => {});
  try {
    const close = subscribeMids(client, "lighter", "testnet");
    const closeBridge = subscribeMids(client, "lighter", "testnet");
    const closeMain = subscribeMids(client, "lighter", "mainnet");
    expect(subscribe).toHaveBeenCalledTimes(2);
    const [topic, receive] = subscribe.mock.calls[0];
    expect(topic).toBe("allmids:lighter_testnet");
    receive({
      type: "data",
      payload: { venue: "lighter", mids: { BTC: 99 }, timestamp: 15 },
    });
    expect(apply).not.toHaveBeenCalled();
    receive({
      type: "data",
      payload: { venue: "lighter_testnet", mids: { BTC: 10 }, timestamp: 12 },
    });
    expect(apply).toHaveBeenCalledExactlyOnceWith(
      "lighter",
      { BTC: 10 },
      12,
      "testnet",
    );
    close();
    close();
    expect(stop).not.toHaveBeenCalled();
    closeBridge();
    const reopened = subscribeMids(client, "lighter", "testnet");
    receive({
      type: "data",
      payload: { venue: "lighter_testnet", mids: { BTC: 99 }, timestamp: 15 },
    });
    expect(apply).toHaveBeenCalledTimes(1);
    reopened();
    expect(stop).toHaveBeenCalledTimes(2);
    closeMain();
    expect(stop).toHaveBeenCalledTimes(3);
  } finally {
    apply.mockRestore();
  }
});
