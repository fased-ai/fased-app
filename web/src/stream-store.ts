import { useSyncExternalStore } from "react";
import type { SSEFrame } from "./lib/sse";
import type { CrosshairSyncPoint } from "./market-data";

// Display subscriptions are independent of account and automation streams.
export const marketPaneVisibility = {
  visible: () =>
    typeof document === "undefined" || document.visibilityState !== "hidden",
  subscribe(notify: () => void) {
    if (typeof document === "undefined") return () => {};
    document.addEventListener("visibilitychange", notify);
    return () => document.removeEventListener("visibilitychange", notify);
  },
};

export function useMarketPaneVisible(): boolean {
  return useSyncExternalStore(
    marketPaneVisibility.subscribe,
    marketPaneVisibility.visible,
    marketPaneVisibility.visible,
  );
}

// Display-only observers have a shorter lifetime than the jobs they display.
export function observeVisiblePane(start: (resumed: boolean) => () => void) {
  let stop: (() => void) | undefined;
  function sync(resumed: boolean) {
    if (!marketPaneVisibility.visible()) {
      stop?.();
      stop = undefined;
    } else if (!stop) stop = start(resumed);
  }
  sync(false);
  const remove = marketPaneVisibility.subscribe(() => sync(true));
  return () => {
    remove();
    stop?.();
  };
}

export function subscribeWorkspaceRefresh(
  client: Pick<FasedStreamClient, "subscribe"> | undefined,
  topics: string[],
  delay: number,
  reload: (full: boolean) => void,
) {
  return observeVisiblePane((resumed) => {
    let active = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const refresh = () => {
      clearTimeout(timer);
      reload(true);
    };
    const schedule = () => {
      if (!active) return;
      clearTimeout(timer);
      timer = setTimeout(() => reload(false), delay);
    };
    const stops = topics.map((topic) => client?.subscribe(topic, schedule));
    window.addEventListener("fased:workspace-refresh", refresh);
    if (resumed) refresh();
    return () => {
      active = false;
      clearTimeout(timer);
      window.removeEventListener("fased:workspace-refresh", refresh);
      for (const stop of stops) stop?.();
    };
  });
}

export type StreamStatus =
  "idle" | "connecting" | "ws" | "sse" | "reconnecting";

export type StreamEnvelope<T = unknown> = {
  type: string;
  topic?: string;
  event?: string;
  ts?: number;
  gap?: boolean;
  payload?: T;
  error?: string;
};

export type StreamCoreBinding = {
  mode: string;
  request: <T>(
    route: string,
    method?: string,
    body?: unknown,
    signal?: AbortSignal,
  ) => Promise<T>;
  streamGet: (
    route: string,
    options: {
      signal?: AbortSignal;
      onEvent: (frame: SSEFrame) => void;
    },
  ) => Promise<void>;
};

export type StreamListener = (msg: StreamEnvelope) => void;

type WebSocketLike = {
  readyState: number;
  onopen: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: string }) => void) | null;
  onerror: ((ev: unknown) => void) | null;
  onclose: ((ev: unknown) => void) | null;
  send: (data: string) => void;
  close: (code?: number, reason?: string) => void;
};

type StreamClientOptions = {
  createWebSocket?: (url: string, protocols: string[]) => WebSocketLike;
  isWails?: () => boolean;
  resolveWSURL?: () => string;
};

const WS_OPEN = 1;
const RETRY_DELAYS_MS = [500, 1000, 2000, 4000, 8000, 15000];
const MAX_TRADE_BATCH_PER_FRAME = 100;

function defaultIsWails(): boolean {
  if (typeof window === "undefined") return false;
  return (
    window.location.protocol === "wails:" ||
    window.location.hostname === "wails.localhost"
  );
}

function defaultResolveWSURL(): string {
  if (typeof window === "undefined") return "ws://127.0.0.1/api/v1/stream";
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${window.location.host}/api/v1/stream`;
}

function defaultCreateWS(url: string, protocols: string[]): WebSocketLike {
  return new WebSocket(url, protocols) as unknown as WebSocketLike;
}

/**
 * CrosshairBus propagates chart cursor timestamps across ChartTiles and
 * OrderflowPane outside React state so 4x4 grids stay render-silent at 60fps.
 */
export class CrosshairBus {
  private listeners = new Set<(pt: CrosshairSyncPoint) => void>();

  subscribe = (listener: (pt: CrosshairSyncPoint) => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  publish = (pt: CrosshairSyncPoint): void => {
    for (const listener of this.listeners) {
      listener(pt);
    }
  };
}

/**
 * FasedStreamClient maintains a single multiplexed Core <-> UI WebSocket
 * (with automatic Wails/error fallback to multiplexed SSE) outside React and
 * batches high-frequency ticks onto a 16ms requestAnimationFrame cadence.
 */
export class FasedStreamClient {
  private binding: StreamCoreBinding = {
    mode: "loading",
    request: () => Promise.reject(new Error("Core unavailable")),
    streamGet: () => Promise.reject(new Error("Core unavailable")),
  };
  private topics = new Map<string, Set<StreamListener>>();
  private status: StreamStatus = "idle";

  private ws: WebSocketLike | null = null;
  private sseStreams = new Map<
    string,
    { route: string; controller: AbortController }
  >();
  private sseDebounceTimer: ReturnType<typeof setTimeout> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private runGeneration = 0;
  private wsFailCount = 0;
  private retryAttempt = 0;
  private refreshOnConnect = false;
  private disposed = false;
  private gapRefreshTimer: ReturnType<typeof setTimeout> | null = null;

  private pendingLatest = new Map<string, StreamEnvelope>();
  private pendingTrades = new Map<string, StreamEnvelope[]>();
  private flushTimer: number | null = null;
  private flushUsesRAF = false;
  private backgroundFlushTimer: ReturnType<typeof setTimeout> | null = null;
  private visibilityListenerAttached = false;

  private readonly createWebSocket: (
    url: string,
    protocols: string[],
  ) => WebSocketLike;
  private readonly isWails: () => boolean;
  private readonly resolveWSURL: () => string;

  private readonly onVisibilityChange = (): void => {
    if (
      !this.disposed &&
      typeof document !== "undefined" &&
      document.visibilityState !== "hidden" &&
      (this.pendingLatest.size > 0 || this.pendingTrades.size > 0)
    ) {
      this.scheduleFlush();
    }
  };

  constructor(options: StreamClientOptions = {}) {
    this.createWebSocket = options.createWebSocket ?? defaultCreateWS;
    this.isWails = options.isWails ?? defaultIsWails;
    this.resolveWSURL = options.resolveWSURL ?? defaultResolveWSURL;
  }

  getStatus = (): StreamStatus => this.status;

  setCore(next: StreamCoreBinding): void {
    if (this.disposed) return;
    if (
      !this.visibilityListenerAttached &&
      typeof document !== "undefined" &&
      typeof document.addEventListener === "function"
    ) {
      document.addEventListener("visibilitychange", this.onVisibilityChange);
      this.visibilityListenerAttached = true;
    }
    const prevMode = this.binding.mode;
    const handlesChanged =
      this.binding.request !== next.request ||
      this.binding.streamGet !== next.streamGet;
    this.binding = next;

    if (next.mode !== "ready") {
      if (prevMode === "ready" || this.ws || this.sseStreams.size > 0) {
        this.teardownTransport();
        this.wsFailCount = 0;
        this.retryAttempt = 0;
      }
      return;
    }

    if (handlesChanged && prevMode === "ready") {
      this.teardownTransport();
    }
    if (this.topics.size > 0 && !this.ws && this.sseStreams.size === 0) {
      this.ensureConnected();
    }
  }

  subscribe(topic: string, listener: StreamListener): () => void {
    const cleanTopic = topic.trim();
    if (!cleanTopic) return () => {};

    let set = this.topics.get(cleanTopic);
    const isNewTopic = !set;
    if (!set) {
      set = new Set<StreamListener>();
      this.topics.set(cleanTopic, set);
    }
    set.add(listener);

    if (isNewTopic && this.binding.mode === "ready" && !this.disposed) {
      if (this.ws && this.ws.readyState === WS_OPEN) {
        this.safeSend({ op: "sub", topics: [cleanTopic] });
      } else if (this.sseStreams.size > 0) {
        this.scheduleSSERestart();
      } else {
        this.ensureConnected();
      }
    }

    let removed = false;
    return () => {
      if (removed) return;
      removed = true;
      const cur = this.topics.get(cleanTopic);
      if (!cur) return;
      cur.delete(listener);
      if (cur.size > 0) return;

      this.topics.delete(cleanTopic);
      this.pendingLatest.delete(cleanTopic);
      this.pendingTrades.delete(cleanTopic);

      if (this.topics.size === 0) {
        this.teardownTransport();
        return;
      }
      if (this.ws && this.ws.readyState === WS_OPEN) {
        this.safeSend({ op: "unsub", topics: [cleanTopic] });
      } else if (this.sseStreams.size > 0) {
        this.scheduleSSERestart();
      }
    };
  }

  dispose(): void {
    this.disposed = true;
    if (
      this.visibilityListenerAttached &&
      typeof document !== "undefined" &&
      typeof document.removeEventListener === "function"
    ) {
      document.removeEventListener("visibilitychange", this.onVisibilityChange);
      this.visibilityListenerAttached = false;
    }
    this.topics.clear();
    this.teardownTransport();
    this.clearFlush();
    this.pendingLatest.clear();
    this.pendingTrades.clear();
  }

  private safeSend(frame: unknown): void {
    if (!this.ws || this.ws.readyState !== WS_OPEN) return;
    try {
      this.ws.send(JSON.stringify(frame));
    } catch {
      /* close handler will transition reconnect */
    }
  }

  private invalidateRisk(): void {
    for (const [topic, listeners] of this.topics) {
      if (!topic.startsWith("hl_user:")) continue;
      for (const listener of [...listeners]) {
        listener({
          type: "event",
          topic,
          event: "riskSync",
          payload: { data: "pending" },
        });
      }
    }
  }

  private teardownTransport(): void {
    this.invalidateRisk();
    this.refreshOnConnect = false;
    this.runGeneration++;
    if (this.gapRefreshTimer !== null) {
      clearTimeout(this.gapRefreshTimer);
      this.gapRefreshTimer = null;
    }
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.sseDebounceTimer !== null) {
      clearTimeout(this.sseDebounceTimer);
      this.sseDebounceTimer = null;
    }
    if (this.sseStreams.size > 0) {
      for (const entry of this.sseStreams.values()) {
        entry.controller.abort();
      }
      this.sseStreams.clear();
    }
    if (this.ws) {
      const sock = this.ws;
      this.ws = null;
      sock.onopen = null;
      sock.onmessage = null;
      sock.onerror = null;
      sock.onclose = null;
      try {
        sock.close(1000, "client unsubscribed");
      } catch {
        /* ignore close errors */
      }
    }
    this.status = "idle";
  }

  private shouldUseSSE(): boolean {
    if (this.isWails()) return true;
    if (
      typeof WebSocket === "undefined" &&
      this.createWebSocket === defaultCreateWS
    ) {
      return true;
    }
    return this.wsFailCount >= 2;
  }

  private ensureConnected(): void {
    if (
      this.disposed ||
      this.binding.mode !== "ready" ||
      this.topics.size === 0
    ) {
      return;
    }
    if (this.ws) return;
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }

    if (this.shouldUseSSE()) {
      this.syncSSEStreams();
      return;
    }
    if (this.sseStreams.size > 0) return;
    void this.startWebSocket();
  }

  private transportReady(): void {
    this.retryAttempt = 0;
    // A restart can pause a Task while the client is offline, with no replay.
    if (this.refreshOnConnect) {
      this.refreshOnConnect = false;
      this.refreshAfterGap();
    }
  }

  private scheduleReconnect(): void {
    if (
      this.disposed ||
      this.binding.mode !== "ready" ||
      this.topics.size === 0 ||
      this.reconnectTimer !== null
    ) {
      return;
    }
    this.refreshOnConnect = true;
    this.invalidateRisk();
    this.status = "reconnecting";
    const delay =
      RETRY_DELAYS_MS[Math.min(this.retryAttempt, RETRY_DELAYS_MS.length - 1)];
    this.retryAttempt++;
    const gen = this.runGeneration;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (gen !== this.runGeneration) return;
      this.ensureConnected();
    }, delay);
  }

  private async startWebSocket(): Promise<void> {
    const gen = ++this.runGeneration;
    this.status = "connecting";
    try {
      const tok = await this.binding.request<{ ticket: string }>(
        "stream/ticket",
        "POST",
        {},
      );
      if (
        gen !== this.runGeneration ||
        this.disposed ||
        this.binding.mode !== "ready" ||
        this.topics.size === 0
      ) {
        return;
      }
      if (!tok?.ticket) {
        throw new Error("empty stream ticket");
      }
      const wsURL = this.resolveWSURL();
      const sock = this.createWebSocket(wsURL, [
        "fased.stream.v1",
        `fased.ticket.${tok.ticket}`,
      ]);
      this.ws = sock;
      let opened = false;

      sock.onopen = () => {
        if (gen !== this.runGeneration || this.ws !== sock) return;
        opened = true;
        this.wsFailCount = 0;
        this.transportReady();
        this.status = "ws";
        const active = [...this.topics.keys()];
        if (active.length > 0) {
          this.safeSend({ op: "sub", topics: active });
        }
      };

      sock.onmessage = (ev) => {
        if (gen !== this.runGeneration || this.ws !== sock) return;
        try {
          const parsed = JSON.parse(ev.data) as StreamEnvelope;
          if (parsed) this.receiveFrame(parsed);
        } catch {
          /* ignore malformed frames */
        }
      };

      sock.onerror = () => {
        /* onclose handles reconnect / SSE fallback */
      };

      sock.onclose = () => {
        if (this.ws === sock) {
          this.ws = null;
        }
        if (gen !== this.runGeneration || this.disposed) return;
        if (!opened) {
          this.wsFailCount++;
        }
        if (this.topics.size === 0 || this.binding.mode !== "ready") {
          this.status = "idle";
          return;
        }
        if (this.shouldUseSSE()) {
          this.retryAttempt = 0;
          this.ensureConnected();
        } else {
          this.scheduleReconnect();
        }
      };
    } catch {
      if (gen !== this.runGeneration || this.disposed) return;
      this.ws = null;
      this.wsFailCount++;
      if (this.topics.size === 0 || this.binding.mode !== "ready") {
        this.status = "idle";
        return;
      }
      if (this.shouldUseSSE()) {
        this.retryAttempt = 0;
        this.ensureConnected();
      } else {
        this.scheduleReconnect();
      }
    }
  }

  private scheduleSSERestart(): void {
    if (this.sseDebounceTimer !== null) {
      clearTimeout(this.sseDebounceTimer);
    }
    this.sseDebounceTimer = setTimeout(() => {
      this.sseDebounceTimer = null;
      if (
        this.disposed ||
        this.binding.mode !== "ready" ||
        this.topics.size === 0
      ) {
        return;
      }
      this.syncSSEStreams();
    }, 40);
  }

  private buildDesiredSSEStreams(): Map<string, string> {
    const desired = new Map<string, string>();
    const topics = [...this.topics.keys()].sort();
    if (topics.length === 0) {
      return desired;
    }
    const qs = new URLSearchParams({ topics: topics.slice(0, 64).join(",") });
    desired.set("unified", `stream/sse?${qs.toString()}`);
    return desired;
  }

  private syncSSEStreams(): void {
    const desired = this.buildDesiredSSEStreams();
    for (const [key, existing] of this.sseStreams.entries()) {
      const nextRoute = desired.get(key);
      if (nextRoute !== existing.route) {
        existing.controller.abort();
        this.sseStreams.delete(key);
      }
    }
    if (desired.size === 0) {
      this.status = "idle";
      return;
    }
    const gen = this.runGeneration;
    this.status = "sse";
    for (const [key, route] of desired.entries()) {
      if (this.sseStreams.has(key)) continue;
      this.startSingleSSEStream(gen, key, route);
    }
  }

  private startSingleSSEStream(gen: number, key: string, route: string): void {
    const controller = new AbortController();
    this.sseStreams.set(key, { route, controller });

    const onEvent = (frame: SSEFrame) => {
      if (gen !== this.runGeneration || controller.signal.aborted) return;
      this.transportReady();
      if (
        !frame.data ||
        frame.event === "heartbeat" ||
        frame.event === "ready"
      ) {
        return;
      }
      try {
        const msg = JSON.parse(frame.data) as StreamEnvelope;
        if (msg) this.receiveFrame(msg);
      } catch {
        /* ignore malformed SSE payload */
      }
    };

    void this.binding
      .streamGet(route, { signal: controller.signal, onEvent })
      .catch(() => {})
      .finally(() => {
        const cur = this.sseStreams.get(key);
        if (cur && cur.controller === controller) {
          this.sseStreams.delete(key);
        }
        if (
          gen !== this.runGeneration ||
          controller.signal.aborted ||
          this.disposed ||
          this.topics.size === 0 ||
          this.binding.mode !== "ready"
        ) {
          return;
        }
        this.scheduleReconnect();
      });
  }

  private isOrderedTopic(topic: string): boolean {
    return (
      topic.startsWith("trade:") ||
      topic === "automation" ||
      topic.startsWith("hl_user:") ||
      topic.startsWith("lighter_user:")
    );
  }

  private isBackgroundImmediateTopic(topic: string): boolean {
    return (
      topic === "automation" ||
      topic.startsWith("hl_user:") ||
      topic.startsWith("lighter_user:")
    );
  }

  private receiveFrame(msg: StreamEnvelope): void {
    const topic = msg.topic;
    const isEvent = msg.type === "event" && topic && this.topics.has(topic);
    if (!isEvent && msg.type !== "gap") return;

    if (msg.gap === true || msg.type === "gap") this.refreshAfterGap();
    // Deliver lifecycle changes synchronously so a queued ready signal
    // cannot cross a socket close or a hidden tab's animation-frame delay.
    if (isEvent && topic?.startsWith("hl_user:") && msg.event === "riskSync") {
      for (const listener of [...(this.topics.get(topic) ?? [])]) listener(msg);
      return;
    }
    if (isEvent && topic) this.enqueueFrame(topic, msg);
  }

  private refreshAfterGap(): void {
    // A dropped frame invalidates cached views. Refresh once per burst and
    // still deliver the current event without fabricating missing payloads.
    if (this.gapRefreshTimer === null && typeof window !== "undefined") {
      this.gapRefreshTimer = setTimeout(() => {
        this.gapRefreshTimer = null;
        if (
          !this.disposed &&
          this.binding.mode === "ready" &&
          this.topics.size > 0
        ) {
          window.dispatchEvent(new Event("fased:workspace-refresh"));
        }
      }, 200);
    }
  }

  private enqueueFrame(topic: string, msg: StreamEnvelope): void {
    if (!this.topics.has(topic)) return;
    if (this.isOrderedTopic(topic)) {
      let list = this.pendingTrades.get(topic);
      if (!list) {
        list = [];
        this.pendingTrades.set(topic, list);
      }
      list.push(msg);
      const cap = topic.startsWith("trade:") ? MAX_TRADE_BATCH_PER_FRAME : 256;
      if (list.length > cap) {
        list.splice(0, list.length - cap);
        list[0] = { ...list[0], gap: true };
        this.refreshAfterGap();
      }
    } else if (topic.startsWith("allmids:")) {
      const prev = this.pendingLatest.get(topic);
      const prevPayload = prev?.payload as
        | {
            venue?: string;
            full?: boolean;
            mids?: Record<string, number>;
            timestamp?: number;
          }
        | undefined;
      const nextPayload = msg.payload as
        | {
            venue?: string;
            full?: boolean;
            mids?: Record<string, number>;
            timestamp?: number;
          }
        | undefined;
      if (prevPayload?.mids && nextPayload?.mids && !nextPayload.full) {
        this.pendingLatest.set(topic, {
          ...msg,
          payload: {
            ...nextPayload,
            full: Boolean(prevPayload.full),
            mids: { ...prevPayload.mids, ...nextPayload.mids },
          },
        });
      } else {
        this.pendingLatest.set(topic, msg);
      }
    } else {
      this.pendingLatest.set(topic, msg);
    }
    const isHidden =
      typeof document !== "undefined" && document.visibilityState === "hidden";
    if (isHidden && this.isBackgroundImmediateTopic(topic)) {
      this.scheduleBackgroundFlush();
      return;
    }
    this.scheduleFlush();
  }

  private scheduleBackgroundFlush(): void {
    if (this.backgroundFlushTimer !== null) return;
    this.backgroundFlushTimer = setTimeout(() => {
      this.backgroundFlushTimer = null;
      this.flushBackgroundImmediate();
    }, 0);
  }

  private flushBackgroundImmediate(): void {
    if (this.disposed) return;
    const immediateEntries: [string, StreamEnvelope[]][] = [];
    for (const [topic, list] of this.pendingTrades.entries()) {
      if (this.isBackgroundImmediateTopic(topic)) {
        immediateEntries.push([topic, list]);
        this.pendingTrades.delete(topic);
      }
    }
    for (const [topic, list] of immediateEntries) {
      const listeners = this.topics.get(topic);
      if (!listeners) continue;
      for (const msg of list) {
        for (const fn of [...listeners]) {
          fn(msg);
        }
      }
    }
  }

  private scheduleFlush(): void {
    if (this.flushTimer !== null) return;
    const isHidden =
      typeof document !== "undefined" && document.visibilityState === "hidden";
    if (isHidden) {
      return;
    }
    if (typeof requestAnimationFrame === "function") {
      this.flushUsesRAF = true;
      this.flushTimer = requestAnimationFrame(() => {
        this.flushTimer = null;
        this.flush();
      });
    } else {
      this.flushUsesRAF = false;
      this.flushTimer = setTimeout(() => {
        this.flushTimer = null;
        this.flush();
      }, 16) as unknown as number;
    }
  }

  private clearFlush(): void {
    if (this.backgroundFlushTimer !== null) {
      clearTimeout(this.backgroundFlushTimer);
      this.backgroundFlushTimer = null;
    }
    if (this.flushTimer === null) return;
    if (this.flushUsesRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(this.flushTimer);
    } else {
      clearTimeout(this.flushTimer);
    }
    this.flushTimer = null;
  }

  private flush(): void {
    if (this.disposed) return;
    if (
      typeof document !== "undefined" &&
      document.visibilityState === "hidden"
    ) {
      return;
    }

    const latestEntries = [...this.pendingLatest.entries()];
    this.pendingLatest.clear();
    const tradeEntries = [...this.pendingTrades.entries()];
    this.pendingTrades.clear();

    for (const [topic, msg] of latestEntries) {
      const listeners = this.topics.get(topic);
      if (!listeners) continue;
      for (const fn of [...listeners]) {
        fn(msg);
      }
    }

    for (const [topic, list] of tradeEntries) {
      const listeners = this.topics.get(topic);
      if (!listeners) continue;
      for (const msg of list) {
        for (const fn of [...listeners]) {
          fn(msg);
        }
      }
    }
  }
}

export function buildHyperliquidUserTopic(
  accountId: string,
  vaultAddress?: string,
): string {
  const id = accountId.trim();
  const vault = (vaultAddress ?? "").trim();
  return vault ? `hl_user:${id}:${vault}` : `hl_user:${id}`;
}

export function buildLighterUserTopic(accountId: string): string {
  return `lighter_user:${accountId.trim()}`;
}

export function buildAllMidsTopic(
  network?: "mainnet" | "testnet",
  venue: "hyperliquid" | "lighter" | "binance" = "hyperliquid",
): string {
  if (venue === "binance") {
    return "allmids:binance";
  }
  if (venue === "lighter") {
    return network === "testnet"
      ? "allmids:lighter_testnet"
      : "allmids:lighter";
  }
  return network === "testnet"
    ? "allmids:hyperliquid_testnet"
    : "allmids:hyperliquid";
}
