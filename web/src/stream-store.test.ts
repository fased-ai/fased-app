import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SSEFrame } from "./agents-v2";
import { CrosshairBus, FasedStreamClient } from "./stream-store";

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
  });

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

  it("falls back to multiplexed SSE on Wails desktop or repeated WS failures", async () => {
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
    expect(capturedRoute).toContain("market/stream?noSnapshot=1");

    sink.onEvent?.({
      event: "candle",
      data: JSON.stringify({
        type: "candle",
        venue: "hyperliquid",
        symbol: "BTC",
        interval: "1h",
        style: "standard",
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

  it("delivers Wails SSE intel/desk non-market streams and matches heikin_ashi + aliased symbols", async () => {
    const routes: string[] = [];
    const handlers = new Map<string, (f: SSEFrame) => void>();
    const streamGet = vi.fn().mockImplementation(
      (
        route: string,
        opts: { signal?: AbortSignal; onEvent: (f: SSEFrame) => void },
      ) =>
        new Promise<void>((resolve) => {
          routes.push(route);
          handlers.set(route, opts.onEvent);
          opts.signal?.addEventListener("abort", () => resolve(), {
            once: true,
          });
        }),
    );

    const wailsClient = new FasedStreamClient({
      isWails: () => true,
    });
    wailsClient.setCore({
      mode: "ready",
      request: vi.fn(),
      streamGet,
    });

    const intelSeen: unknown[] = [];
    const tasksSeen: unknown[] = [];
    const candleSeen: unknown[] = [];
    const u1 = wailsClient.subscribe("intel", (m) => intelSeen.push(m.payload));
    const u2 = wailsClient.subscribe("tasks", (m) => tasksSeen.push(m.payload));
    const u3 = wailsClient.subscribe(
      "candle:hyperliquid:BTC-PERP:15m:heikin_ashi",
      (m) => candleSeen.push(m.payload),
    );
    await vi.advanceTimersByTimeAsync(50);
    await Promise.resolve();
    expect(wailsClient.getStatus()).toBe("sse");
    expect(routes).toContain("intel/stream");
    expect(routes).toContain("tasks/stream");
    const marketRoute = routes.find((r) => r.startsWith("market/stream"));
    expect(marketRoute).toBeTruthy();

    handlers.get("intel/stream")?.({
      event: "sync_complete",
      data: JSON.stringify({ type: "sync_complete", timestamp: 1760000100000 }),
    });
    handlers.get("tasks/stream")?.({
      event: "cycle_complete",
      data: JSON.stringify({
        type: "cycle_complete",
        timestamp: 1760000200000,
      }),
    });
    handlers.get(marketRoute!)?.({
      event: "candle",
      data: JSON.stringify({
        type: "candle",
        venue: "hyperliquid",
        symbol: "BTC",
        interval: "15m",
        style: "heikin_ashi",
        payload: { time: 1760000300, close: 95123 },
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

    u1();
    u2();
    u3();
    wailsClient.dispose();
  });

  it("wires mining and mining:price over SSE on Wails desktop", async () => {
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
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

    expect(handlers.has("mining/stream?mode=price")).toBe(true);
    handlers.get("mining/stream?mode=price")?.({
      event: "tick",
      data: JSON.stringify({
        quote: 95123.5,
        activeFeed: "kraken",
        stale: false,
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
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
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

      expect(handlers.has("tasks/stream")).toBe(true);
      handlers.get("tasks/stream")?.({
        event: "task_updated",
        data: JSON.stringify({ id: "t-1", status: "active" }),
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

  it("delivers multiple automation frames losslessly and immediately while hidden (OS Push/audio)", async () => {
    const target = new EventTarget();
    vi.stubGlobal("document", {
      get visibilityState() {
        return "hidden" as DocumentVisibilityState;
      },
      addEventListener: target.addEventListener.bind(target),
      removeEventListener: target.removeEventListener.bind(target),
      dispatchEvent: target.dispatchEvent.bind(target),
    });
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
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
      const unsub = client.subscribe("automation", (m) => seen.push(m.payload));
      await vi.runAllTicks();
      await Promise.resolve();

      expect(handlers.has("automation/stream")).toBe(true);
      handlers.get("automation/stream")?.({
        event: "notification",
        data: JSON.stringify({
          type: "notification",
          notification: { id: "n1" },
        }),
      });
      handlers.get("automation/stream")?.({
        event: "notification",
        data: JSON.stringify({
          type: "notification",
          notification: { id: "n2" },
        }),
      });
      handlers.get("automation/stream")?.({
        event: "trigger_fired",
        data: JSON.stringify({ type: "trigger_fired", trigger: { id: "a1" } }),
      });
      await vi.advanceTimersByTimeAsync(10);
      expect(seen).toEqual([
        { type: "notification", notification: { id: "n1" } },
        { type: "notification", notification: { id: "n2" } },
        { type: "trigger_fired", trigger: { id: "a1" } },
      ]);
      unsub();
    } finally {
      client.dispose();
      vi.unstubAllGlobals();
    }
  });

  it("wires tasks/stream and composite/liquidation SSE subs on Wails desktop", async () => {
    const routes: string[] = [];
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
          routes.push(route);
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

    const tasksSeen: unknown[] = [];
    const liqSeen: unknown[] = [];
    const compSeen: unknown[] = [];
    const u1 = wailsClient.subscribe("tasks", (m) => tasksSeen.push(m.payload));
    const u2 = wailsClient.subscribe("liquidation:BTC", (m) =>
      liqSeen.push(m.payload),
    );
    const u3 = wailsClient.subscribe("composite:BTC", (m) =>
      compSeen.push(m.payload),
    );
    await vi.advanceTimersByTimeAsync(50);
    await Promise.resolve();

    expect(routes).toContain("tasks/stream");
    const marketRoute = routes.find((r) => r.startsWith("market/stream"));
    expect(marketRoute).toBeTruthy();
    expect(decodeURIComponent(marketRoute!)).toContain("liquidation:BTC");
    expect(decodeURIComponent(marketRoute!)).toContain("composite:BTC");

    handlers.get("tasks/stream")?.({
      event: "task_created",
      data: JSON.stringify({ id: "t-9" }),
    });
    handlers.get(marketRoute!)?.({
      event: "liquidation",
      data: JSON.stringify({
        type: "liquidation",
        symbol: "BTC-PERP",
        payload: { sizeUsd: 250000 },
      }),
    });
    handlers.get(marketRoute!)?.({
      event: "composite",
      data: JSON.stringify({
        type: "composite",
        symbol: "BTC",
        payload: { markPrice: 95200 },
      }),
    });

    await vi.advanceTimersByTimeAsync(20);
    expect(tasksSeen).toEqual([{ id: "t-9" }]);
    expect(liqSeen).toEqual([{ sizeUsd: 250000 }]);
    expect(compSeen).toEqual([{ markPrice: 95200 }]);

    u1();
    u2();
    u3();
    wailsClient.dispose();
  });

  it("caps Wails SSE connections at 4 by priority, consolidates mining streams, and resets backoff", async () => {
    const active = new Set<string>();
    const aborted: string[] = [];
    const started: string[] = [];
    const handlers = new Map<string, (frame: SSEFrame) => void>();
    const streamGet = vi
      .fn()
      .mockImplementation(
        (
          route: string,
          opts: { signal: AbortSignal; onEvent: (frame: SSEFrame) => void },
        ) => {
          started.push(route);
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
    await vi.advanceTimersByTimeAsync(50);

    // Mining events + mining:price share one mining/stream?mode=all slot,
    // keeping total SSE slots at 4 (mining + market + tasks + automation) and deferring intel.
    expect(active.size).toBe(4);
    expect(started).toContain("mining/stream?mode=all");
    expect(started.some((s) => s.startsWith("market/stream"))).toBe(true);
    expect(started).toContain("tasks/stream");
    expect(started).toContain("automation/stream");
    expect(started).not.toContain("intel/stream");

    // Simulate elevated backoff before ready frame and confirm ready resets retryAttempt to 0.
    (wailsClient as unknown as { retryAttempt: number }).retryAttempt = 5;
    handlers.get("mining/stream?mode=all")?.({
      event: "ready",
      data: JSON.stringify({ mode: "all" }),
    });
    expect(
      (wailsClient as unknown as { retryAttempt: number }).retryAttempt,
    ).toBe(0);

    // Consolidated stream routes tick frames to mining:price and mining frames to mining.
    handlers.get("mining/stream?mode=all")?.({
      event: "tick",
      data: JSON.stringify({ priceUsd: 98100 }),
    });
    handlers.get("mining/stream?mode=all")?.({
      event: "mining",
      data: JSON.stringify({ type: "round", roundId: 42 }),
    });
    await vi.advanceTimersByTimeAsync(20);
    expect(miningPrices).toEqual([{ priceUsd: 98100 }]);
    expect(miningEvents).toEqual([{ type: "round", roundId: 42 }]);

    // Unsubscribing tasks aborts only tasks and promotes intel without disturbing automation.
    const abortsBefore = aborted.length;
    uTasks();
    await vi.advanceTimersByTimeAsync(50);
    expect(aborted.slice(abortsBefore)).toEqual(["tasks/stream"]);
    expect(active.has("automation/stream")).toBe(true);
    expect(active.has("intel/stream")).toBe(true);

    uMining();
    uPrice();
    uMarket();
    uIntel();
    uAuto();
    wailsClient.dispose();
  });
});
