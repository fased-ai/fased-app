import { useEffect, useState } from "react";
import { useCore } from "../../core";
import {
  fetchPortfolioDrawdown,
  type PortfolioDrawdownStatus,
} from "../../trade-engine";

// Journal and Overview use the same complete, production-only margin snapshot.
export function liveUnrealized(
  snapshot: PortfolioDrawdownStatus | undefined,
  now: number,
) {
  if (!snapshot?.venues?.length || !Number.isFinite(snapshot.unrealizedPnlUsd))
    return;
  if (
    snapshot.venues.every(
      (v) =>
        v.mode === "live" &&
        v.asOfMs != null &&
        v.asOfMs <= now &&
        now - v.asOfMs <= 60000,
    )
  )
    return snapshot.unrealizedPnlUsd;
}

export function useLiveMargin() {
  const { instanceId, request, mode } = useCore();
  const [value, setValue] = useState<number>();
  useEffect(() => {
    setValue(undefined);
    if (mode !== "ready") return;
    let stopped = false;
    let next: ReturnType<typeof setTimeout>;
    let expiry: ReturnType<typeof setTimeout>;
    async function read() {
      const snapshot = await fetchPortfolioDrawdown({ request }).catch(
        () => undefined,
      );
      if (stopped) return;
      clearTimeout(expiry);
      const now = Date.now();
      setValue(liveUnrealized(snapshot, now));
      if (snapshot?.venues?.length) {
        const oldest = Math.min(...snapshot.venues.map((v) => v.asOfMs ?? 0));
        expiry = setTimeout(
          () => setValue(undefined),
          Math.max(0, oldest + 60001 - now),
        );
      }
      next = setTimeout(read, 30000);
    }
    void read();
    return () => {
      stopped = true;
      clearTimeout(next);
      clearTimeout(expiry);
    };
  }, [instanceId, request, mode]);
  return value;
}
