import { afterEach, describe, expect, it, vi } from "vitest";
import {
  createTradeBroadcastBus,
  type TradeBroadcastMessage,
} from "./trade-broadcast";

class MockBroadcastChannel {
  static channels = new Map<string, Set<MockBroadcastChannel>>();
  private listeners = new Set<(ev: MessageEvent) => void>();
  readonly name: string;

  constructor(name: string) {
    this.name = name;
    let set = MockBroadcastChannel.channels.get(name);
    if (!set) {
      set = new Set();
      MockBroadcastChannel.channels.set(name, set);
    }
    set.add(this);
  }

  addEventListener(type: string, cb: (ev: MessageEvent) => void) {
    if (type === "message") this.listeners.add(cb);
  }

  removeEventListener(type: string, cb: (ev: MessageEvent) => void) {
    if (type === "message") this.listeners.delete(cb);
  }

  postMessage(data: unknown) {
    const peers = MockBroadcastChannel.channels.get(this.name);
    if (!peers) return;
    for (const peer of peers) {
      const ev = { data } as MessageEvent;
      for (const cb of peer.listeners) {
        cb(ev);
      }
    }
  }

  close() {
    MockBroadcastChannel.channels.get(this.name)?.delete(this);
    this.listeners.clear();
  }
}

afterEach(() => {
  MockBroadcastChannel.channels.clear();
  vi.unstubAllGlobals();
});

describe("trade-broadcast cross-tab sync", () => {
  it("delivers link_symbol and refresh_orders across tabs while filtering self-echoes", () => {
    vi.stubGlobal("BroadcastChannel", MockBroadcastChannel);

    const receivedA: TradeBroadcastMessage[] = [];
    const receivedB: TradeBroadcastMessage[] = [];
    const busA = createTradeBroadcastBus((m) => receivedA.push(m));
    const busB = createTradeBroadcastBus((m) => receivedB.push(m));

    busA.post({
      type: "link_symbol",
      group: "blue",
      venue: "binance",
      symbol: "ETHUSDT",
      interval: "15m",
    });
    expect(receivedA).toHaveLength(0);
    expect(receivedB).toHaveLength(1);
    expect(receivedB[0]).toMatchObject({
      type: "link_symbol",
      group: "blue",
      venue: "binance",
      symbol: "ETHUSDT",
      interval: "15m",
    });

    busB.post({ type: "refresh_orders", reason: "order" });
    expect(receivedA).toHaveLength(1);
    expect(receivedA[0]).toMatchObject({
      type: "refresh_orders",
      reason: "order",
    });

    busA.close();
    busB.close();
  });

  it("degrades safely when BroadcastChannel is unavailable", () => {
    vi.stubGlobal("BroadcastChannel", undefined);
    const bus = createTradeBroadcastBus(() => {});
    expect(() =>
      bus.post({ type: "refresh_orders", reason: "kill_switch" }),
    ).not.toThrow();
    expect(() => bus.close()).not.toThrow();
  });
});
