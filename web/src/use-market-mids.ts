import { useEffect } from "react";
import { fetchAllMids, type MarketRequestClient } from "./market-data";
import { livePriceStore } from "./live-price-store";
import {
  buildAllMidsTopic,
  useMarketPaneVisible,
  type FasedStreamClient,
} from "./stream-store";

type Stream = Pick<FasedStreamClient, "subscribe">;
type Venue = "hyperliquid" | "lighter" | "binance";
type Network = "mainnet" | "testnet";

// The client multiplexes transport. Share the publication callback too, so
// overlapping hosts apply each delta to the price store exactly once.
const publishers = new WeakMap<
  Stream,
  Map<string, { users: number; stop: () => void }>
>();
export function subscribeMids(client: Stream, venue: Venue, network: Network) {
  const topic = buildAllMidsTopic(network, venue);
  let feeds = publishers.get(client);
  if (!feeds) {
    feeds = new Map();
    publishers.set(client, feeds);
  }
  let feed = feeds.get(topic);
  if (!feed) {
    const expectedVenue = topic.slice("allmids:".length);
    const stop = client.subscribe(topic, (frame) => {
      if (feeds.get(topic) !== feed) return;
      const data = frame.payload as
        | { venue?: string; mids?: Record<string, number>; timestamp?: number }
        | undefined;
      if (data?.mids && data.venue === expectedVenue)
        livePriceStore.applyAllMids(venue, data.mids, data.timestamp, network);
    });
    feed = { users: 0, stop };
    feeds.set(topic, feed);
  }
  feed.users++;
  let closed = false;
  return () => {
    if (closed) return;
    closed = true;
    if (--feed.users === 0) {
      feeds.delete(topic);
      feed.stop();
    }
  };
}

export function useMarketMids(
  core: MarketRequestClient,
  client: Stream | undefined,
  options: {
    active?: boolean;
    hyperliquid?: Network;
    lighter?: Network | false;
    binance?: boolean;
    refresh?: number;
  } = {},
) {
  const visible = useMarketPaneVisible();
  const {
    active = true,
    hyperliquid = "mainnet",
    lighter = "mainnet",
    binance = true,
    refresh = 0,
  } = options;
  useEffect(() => {
    if (!active || !visible || core.mode !== "ready") return;
    const ctrl = new AbortController();
    const stops: (() => void)[] = [];
    function watch(venue: Venue, network: Network) {
      // fetchAllMids already publishes the shared REST seed.
      void fetchAllMids(
        core,
        { venue, network, force: refresh > 0 },
        ctrl.signal,
      ).catch(() => {});
      if (client) stops.push(subscribeMids(client, venue, network));
    }
    watch("hyperliquid", hyperliquid);
    if (lighter) watch("lighter", lighter);
    if (binance) watch("binance", "mainnet");
    return () => {
      ctrl.abort();
      for (const stop of stops) stop();
    };
  }, [
    active,
    visible,
    core.mode,
    core.request,
    client,
    hyperliquid,
    lighter,
    binance,
    refresh,
  ]);
}
