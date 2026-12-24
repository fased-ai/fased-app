import { useEffect, useRef, useState } from "react";
import { useCore } from "../../core";
import type { IntelEvent } from "../../news";
import { useMarketPaneVisible } from "../../stream-store";
import { readWire } from "./pane-registry";

export function usePaneWire(events: IntelEvent[], needsWire = true) {
  const core = useCore();
  const paneRef = useRef<HTMLDivElement>(null);
  const shown = useMarketPaneVisible();
  const [inView, setInView] = useState(
    typeof IntersectionObserver === "undefined",
  );
  useEffect(() => {
    const el = paneRef.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) =>
      setInView(entry.isIntersecting),
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  const visible = shown && inView && core.mode === "ready";
  const load = visible && needsWire && !events.length;
  const [result, setResult] = useState<{
    client: typeof core;
    events: IntelEvent[];
    unavailable: boolean;
  }>();
  useEffect(() => {
    setResult(undefined);
    if (!load) return;
    const ctrl = new AbortController();
    const update = (items: IntelEvent[], unavailable: boolean) => {
      if (!ctrl.signal.aborted)
        setResult({ client: core, events: items, unavailable });
    };
    void readWire(core, ctrl.signal).then(
      (res) => update(res.events ?? [], false),
      () => update([], true),
    );
    return () => ctrl.abort();
  }, [core, load]);
  const current = load && result?.client === core ? result : undefined;
  return {
    core,
    paneRef,
    visible,
    wireEvents: current?.events ?? events,
    unavailable: current?.unavailable,
  };
}
