import type { NewsSession } from "./useNewsSession";
import type { NewsFilters } from "./useNewsFilters";
import { useEffect, useMemo } from "react";
import { DATA_PLUGINS_CHANGED_EVENT } from "../../data-plugins";
import { useMarketMids } from "../../use-market-mids";
export function usePredictionMarkets(
  session: NewsSession,
  newsFilters: NewsFilters,
) {
  const { streamClient } = session;
  useEffect(() => {
    const onPluginsChanged = () => newsFilters.setMidsSyncNonce((n) => n + 1);
    window.addEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    return () => {
      window.removeEventListener(DATA_PLUGINS_CHANGED_EVENT, onPluginsChanged);
    };
  }, []);

  useMarketMids(session.reqCore, streamClient, {
    refresh: newsFilters.midsSyncNonce,
  });
  const visibleMarkets = useMemo(() => {
    return (session.predictions?.markets ?? []).filter(
      (m) => m.venue.toLowerCase() === "polymarket",
    );
  }, [session.predictions]);

  return { visibleMarkets };
}
export type PredictionMarkets = ReturnType<typeof usePredictionMarkets>;
