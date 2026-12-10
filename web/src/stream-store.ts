import { useSyncExternalStore } from "react";
import type { SSEFrame } from "./lib/sse";
import type { CrosshairSyncPoint } from "./market-data";

export type StreamStatus =
  "idle" | "connecting" | "ws" | "sse" | "reconnecting";

export type StreamEnvelope<T = unknown> = {
  type: string;
  topic?: string;
  event?: string;
  ts?: number;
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
  private statusListeners = new Set<() => void>();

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
  private disposed = false;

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
    if (
      typeof document !== "undefined" &&
      typeof document.addEventListener === "function"
    ) {
      document.addEventListener("visibilitychange", this.onVisibilityChange);
      this.visibilityListenerAttached = true;
    }
  }

  getStatus = (): StreamStatus => this.status;

  subscribeStatus = (listener: () => void): (() => void) => {
    this.statusListeners.add(listener);
    return () => {
      this.statusListeners.delete(listener);
    };
  };

  private setStatus(next: StreamStatus): void {
    if (this.status === next) return;
    this.status = next;
    for (const listener of this.statusListeners) {
      listener();
    }
  }

  setCore(next: StreamCoreBinding): void {
    if (this.disposed) return;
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

  private teardownTransport(): void {
    this.runGeneration++;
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
    this.setStatus("idle");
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

  private scheduleReconnect(): void {
    if (
      this.disposed ||
      this.binding.mode !== "ready" ||
      this.topics.size === 0 ||
      this.reconnectTimer !== null
    ) {
      return;
    }
    this.setStatus("reconnecting");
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
    this.setStatus("connecting");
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
        this.retryAttempt = 0;
        this.setStatus("ws");
        const active = [...this.topics.keys()];
        if (active.length > 0) {
          this.safeSend({ op: "sub", topics: active });
        }
      };

      sock.onmessage = (ev) => {
        if (gen !== this.runGeneration || this.ws !== sock) return;
        try {
          const parsed = JSON.parse(ev.data) as StreamEnvelope;
          if (
            !parsed ||
            parsed.type === "ready" ||
            parsed.type === "pong" ||
            parsed.type === "ack"
          ) {
            return;
          }
          if (parsed.topic && parsed.type === "event") {
            this.enqueueFrame(parsed.topic, parsed);
          }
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
          this.setStatus("idle");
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
        this.setStatus("idle");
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

  private buildMarketSSESubs(): string {
    const entries: string[] = [];
    const seen = new Set<string>();
    for (const topic of this.topics.keys()) {
      const parts = topic.split(":");
      const kind = parts[0];
      let sub = "";
      if (kind === "liquidation" || kind === "composite") {
        if (parts.length < 2 || !parts[1]) continue;
        sub = `${kind}:${parts[1]}`;
      } else if (kind === "hl_user") {
        continue;
      } else {
        if (parts.length < 3) continue;
        if (kind === "candle" && parts.length >= 4) {
          const hasStyle =
            parts.length >= 5 &&
            VALID_CANDLE_STYLES.has(parts[parts.length - 1]);
          const ivIdx = hasStyle ? parts.length - 2 : parts.length - 1;
          const sym = parts.slice(2, ivIdx).join(":");
          sub = `${parts[1]}:${sym}:${parts[ivIdx] ?? "1h"}:${hasStyle ? parts[parts.length - 1] : "standard"}`;
        } else if (kind === "orderbook" || kind === "trade") {
          sub = `${parts[1]}:${parts.slice(2).join(":")}`;
        } else if (kind === "footprint" && parts.length >= 4) {
          const sym = parts.slice(2, parts.length - 1).join(":");
          sub = `${parts[1]}:${sym}:${parts[parts.length - 1] ?? "1h"}`;
        }
      }
      if (sub && !seen.has(sub)) {
        seen.add(sub);
        entries.push(sub);
      }
      if (entries.length >= 16) break;
    }
    return entries.join(",");
  }

  private getActiveSSETopics(): string[] {
    const out: string[] = [];
    for (const topic of ["tasks", "automation", "intel"]) {
      if (this.topics.has(topic)) out.push(topic);
    }
    return out;
  }

  private buildDesiredSSEStreams(): Map<string, string> {
    // Keep concurrent Wails SSE connections capped at 4 so #trade (market + tasks +
    // automation + intel) stays active while keeping HTTP/1.1 slots free for REST.
    const MAX_CONCURRENT_SSE = 4;
    const desired = new Map<string, string>();
    const hasMiningEvents = this.topics.has("mining");
    const hasMiningPrice = this.topics.has("mining:price");
    if (hasMiningEvents && hasMiningPrice) {
      desired.set("mining", "mining/stream?mode=all");
    } else if (hasMiningPrice) {
      desired.set("mining", "mining/stream?mode=price");
    } else if (hasMiningEvents) {
      desired.set("mining", "mining/stream?mode=events");
    }
    const subs = this.buildMarketSSESubs();
    if (subs && desired.size < MAX_CONCURRENT_SSE) {
      const qs = new URLSearchParams({ noSnapshot: "1", subs });
      desired.set("market", `market/stream?${qs.toString()}`);
    }
    const auxRoutes: Record<string, string> = {
      intel: "intel/stream",
      automation: "automation/stream",
      tasks: "tasks/stream",
    };
    for (const topic of this.getActiveSSETopics()) {
      if (desired.size >= MAX_CONCURRENT_SSE) break;
      const route = auxRoutes[topic];
      if (route) desired.set(topic, route);
    }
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
      this.setStatus("idle");
      return;
    }
    const gen = this.runGeneration;
    this.setStatus("sse");
    for (const [key, route] of desired.entries()) {
      if (this.sseStreams.has(key)) continue;
      this.startSingleSSEStream(gen, key, route);
    }
  }

  private startSingleSSEStream(gen: number, key: string, route: string): void {
    const controller = new AbortController();
    this.sseStreams.set(key, { route, controller });

    const onEvent =
      key === "market"
        ? (frame: SSEFrame) => {
            if (gen !== this.runGeneration || controller.signal.aborted) return;
            this.retryAttempt = 0;
            if (
              !frame.data ||
              frame.event === "heartbeat" ||
              frame.event === "ready"
            ) {
              return;
            }
            try {
              const ev = JSON.parse(frame.data) as {
                type?: string;
                venue?: string;
                symbol?: string;
                interval?: string;
                style?: string;
                timestamp?: number;
                payload?: unknown;
              };
              const evType = ev.type ?? frame.event;
              if (!evType || !ev.symbol) return;
              if (
                evType !== "liquidation" &&
                evType !== "composite" &&
                !ev.venue
              ) {
                return;
              }
              for (const topic of this.topics.keys()) {
                if (matchesTopicFromMarketSSE(topic, evType, ev)) {
                  this.enqueueFrame(topic, {
                    type: "event",
                    topic,
                    event: evType,
                    ts: ev.timestamp,
                    payload: ev.payload,
                  });
                }
              }
            } catch {
              /* ignore malformed SSE payload */
            }
          }
        : (frame: SSEFrame) => {
            if (gen !== this.runGeneration || controller.signal.aborted) return;
            this.retryAttempt = 0;
            if (
              !frame.data ||
              frame.event === "heartbeat" ||
              frame.event === "ready"
            ) {
              return;
            }
            try {
              const ev = JSON.parse(frame.data) as {
                type?: string;
                timestamp?: number;
              };
              const targetTopic =
                key === "mining"
                  ? frame.event === "tick"
                    ? "mining:price"
                    : "mining"
                  : key;
              if (!this.topics.has(targetTopic)) return;
              this.enqueueFrame(targetTopic, {
                type: "event",
                topic: targetTopic,
                event: frame.event || ev.type || targetTopic,
                ts: ev.timestamp,
                payload: ev,
              });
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
      topic.startsWith("hl_user:")
    );
  }

  private isBackgroundImmediateTopic(topic: string): boolean {
    return topic === "automation" || topic.startsWith("hl_user:");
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

const VALID_CANDLE_STYLES = new Set([
  "standard",
  "heikin_ashi",
  "renko",
  "footprint",
  "range",
  "kagi",
  "point_figure",
  "three_line_break",
  "tick",
  "volume",
]);

export function buildHyperliquidUserTopic(
  accountId: string,
  vaultAddress?: string,
): string {
  const id = accountId.trim();
  const vault = (vaultAddress ?? "").trim();
  return vault ? `hl_user:${id}:${vault}` : `hl_user:${id}`;
}

export function buildAllMidsTopic(
  network?: "mainnet" | "testnet",
  venue: "hyperliquid" | "lighter" = "hyperliquid",
): string {
  if (venue === "lighter") return "allmids:lighter";
  return network === "testnet"
    ? "allmids:hyperliquid_testnet"
    : "allmids:hyperliquid";
}

function normalizeSSESymbol(sym: string): string {
  const up = sym.trim().toUpperCase();
  return up.endsWith("-PERP") ? up.slice(0, -5) : up;
}

function matchesTopicFromMarketSSE(
  topic: string,
  evType: string,
  ev: { venue?: string; symbol?: string; interval?: string; style?: string },
): boolean {
  const parts = topic.split(":");
  if (parts[0] !== evType) return false;
  if (evType === "liquidation" || evType === "composite") {
    if (parts.length < 2 || !parts[1]) return false;
    return normalizeSSESymbol(parts[1]) === normalizeSSESymbol(ev.symbol ?? "");
  }
  if (parts.length < 3) return false;
  if (parts[1] !== ev.venue) return false;
  if (parts[0] === "candle" && parts.length >= 4) {
    const hasStyle =
      parts.length >= 5 && VALID_CANDLE_STYLES.has(parts[parts.length - 1]);
    const ivIdx = hasStyle ? parts.length - 2 : parts.length - 1;
    const sym = parts.slice(2, ivIdx).join(":");
    if (normalizeSSESymbol(sym) !== normalizeSSESymbol(ev.symbol ?? "")) {
      return false;
    }
    if (parts[ivIdx] && ev.interval && parts[ivIdx] !== ev.interval) {
      return false;
    }
    if (
      hasStyle &&
      parts[parts.length - 1] &&
      ev.style &&
      parts[parts.length - 1] !== ev.style
    ) {
      return false;
    }
    return true;
  }
  if (parts[0] === "footprint" && parts.length >= 4) {
    const sym = parts.slice(2, parts.length - 1).join(":");
    if (normalizeSSESymbol(sym) !== normalizeSSESymbol(ev.symbol ?? "")) {
      return false;
    }
    if (
      parts[parts.length - 1] &&
      ev.interval &&
      parts[parts.length - 1] !== ev.interval
    ) {
      return false;
    }
    return true;
  }
  const sym = parts.slice(2).join(":");
  return normalizeSSESymbol(sym) === normalizeSSESymbol(ev.symbol ?? "");
}

export function useStreamStatus(client: FasedStreamClient): StreamStatus {
  return useSyncExternalStore(
    client.subscribeStatus,
    client.getStatus,
    client.getStatus,
  );
}
