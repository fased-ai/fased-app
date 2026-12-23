import { useEffect, useState } from "react";
import { useCore } from "../../core";
import { useWorkspace } from "../../workspace";
import { useMarketMids } from "../../use-market-mids";
import { useMarketPaneVisible } from "../../stream-store";
import {
  fetchCandles,
  mergeCandlesAscending,
  effectiveHyperliquidStreamVenue,
  type Interval,
  type Candle,
} from "../../market-data";
export function useBridgeCandles(
  active: boolean,
  venue: string,
  symbol: string,
  interval: Interval,
  network: "mainnet" | "testnet",
) {
  const { streamClient } = useWorkspace();
  const core = useCore();
  const visible = useMarketPaneVisible();
  useMarketMids(core, streamClient, { hyperliquid: network, active });
  const topic = `candles:${effectiveHyperliquidStreamVenue(venue, network)}:${symbol}:${interval}`;
  const [series, setSeries] = useState<{ topic: string; bars: Candle[] }>();
  useEffect(() => {
    if (!visible || !active || core.mode !== "ready" || !symbol) return;
    const ac = new AbortController();
    let bars: Candle[] = [];
    const publish = (next: Candle[]) => {
      if (ac.signal.aborted) return;
      bars = next;
      setSeries({ topic, bars });
    };
    const stop = streamClient?.subscribe(topic, (msg) => {
      if (ac.signal.aborted) return;
      const p = msg.payload as { candle?: Candle } | Candle | undefined;
      const raw = p && "candle" in p ? p.candle : (p as Candle | undefined);
      if (
        !raw ||
        !Number.isFinite(raw.time) ||
        raw.time < (bars.at(-1)?.time ?? 0)
      )
        return;
      publish(mergeCandlesAscending(bars, [raw], 300));
    });
    void fetchCandles(
      core,
      venue,
      symbol,
      interval,
      "standard",
      240,
      ac.signal,
      {
        network:
          venue === "hyperliquid" || venue === "lighter" ? network : undefined,
      },
    )
      .then((res) => {
        // Live bars received during the initial read take precedence over its snapshot.
        if (!ac.signal.aborted)
          publish(mergeCandlesAscending(res.candles ?? [], bars, 300));
      })
      .catch(() => {});
    return () => {
      ac.abort();
      stop?.();
    };
  }, [
    active,
    visible,
    core.mode,
    core.request,
    streamClient,
    topic,
    venue,
    symbol,
    interval,
    network,
  ]);
  return series?.topic === topic ? series.bars : [];
}
