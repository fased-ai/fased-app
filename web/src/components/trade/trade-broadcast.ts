import type { Interval, TradeLinkGroup } from "../../market-data";

export const TRADE_BROADCAST_CHANNEL = "fased-trade-ws";

export type TradeBroadcastMessage =
  | {
      type: "link_symbol";
      senderId: string;
      group: Exclude<TradeLinkGroup, "none">;
      venue: string;
      symbol: string;
      coinId?: string;
      label?: string;
      interval?: Interval;
    }
  | {
      type: "refresh_orders";
      senderId: string;
      reason: "order" | "kill_switch" | "workspace";
    }
  | {
      type: "pick_price";
      senderId: string;
      price: number;
      side?: "buy" | "sell";
      venue?: string;
      symbol?: string;
    };

export interface TradeBroadcastBus {
  readonly senderId: string;
  post: (
    msg:
      | Omit<
          Extract<TradeBroadcastMessage, { type: "link_symbol" }>,
          "senderId"
        >
      | Omit<
          Extract<TradeBroadcastMessage, { type: "refresh_orders" }>,
          "senderId"
        >
      | Omit<
          Extract<TradeBroadcastMessage, { type: "pick_price" }>,
          "senderId"
        >,
  ) => void;
  close: () => void;
}

function makeSenderId(): string {
  if (
    typeof crypto !== "undefined" &&
    typeof crypto.randomUUID === "function"
  ) {
    return crypto.randomUUID();
  }
  return `tab-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
}

/**
 * Creates a lightweight cross-tab BroadcastChannel bridge for linked chart workspaces and order refreshes.
 */
export function createTradeBroadcastBus(
  onMessage: (msg: TradeBroadcastMessage) => void,
  channelName = TRADE_BROADCAST_CHANNEL,
): TradeBroadcastBus {
  const senderId = makeSenderId();
  if (typeof BroadcastChannel === "undefined") {
    return {
      senderId,
      post: () => {},
      close: () => {},
    };
  }
  const channel = new BroadcastChannel(channelName);
  const listener = (ev: MessageEvent) => {
    const data = ev.data as TradeBroadcastMessage | null | undefined;
    if (!data || typeof data !== "object" || data.senderId === senderId) {
      return;
    }
    if (
      data.type === "link_symbol" &&
      (data.group === "red" ||
        data.group === "blue" ||
        data.group === "green") &&
      typeof data.venue === "string" &&
      typeof data.symbol === "string"
    ) {
      onMessage(data);
      return;
    }
    if (data.type === "refresh_orders") {
      onMessage(data);
      return;
    }
    if (
      data.type === "pick_price" &&
      typeof data.price === "number" &&
      Number.isFinite(data.price) &&
      data.price > 0
    ) {
      onMessage(data);
    }
  };
  channel.addEventListener("message", listener);
  return {
    senderId,
    post: (msg) => {
      try {
        channel.postMessage({ ...msg, senderId });
      } catch {
        // Ignore closed-channel races on tab unload.
      }
    },
    close: () => {
      channel.removeEventListener("message", listener);
      try {
        channel.close();
      } catch {
        // Ignore already-closed channel.
      }
    },
  };
}
