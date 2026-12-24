import { useMemo, useState } from "react";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import {
  cleanWireHeadline,
  formatRelativeTime,
  setNewsFocusEvent,
  type IntelEvent,
} from "../../news";
import { deduplicateHeadlines } from "../news/NewsHeadlineDedupe";
import { usePaneWire } from "./usePaneWire";

export function WorkspaceWirePane({
  intelEvents,
  activeSymbol,
  onTicker: handleOpenTicker,
}: {
  intelEvents: IntelEvent[];
  activeSymbol: string;
  onTicker: (symbol: string) => void;
}) {
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const { paneRef, wireEvents, unavailable } = usePaneWire(intelEvents);
  const [wireOnlySignal, setWireOnlySignal] = useState(false);
  const dedupedWire = useMemo(() => {
    const items = deduplicateHeadlines(wireEvents);
    if (!wireOnlySignal) return items.slice(0, 60);
    return items
      .filter((row) => {
        const ev = row.primary;
        return (
          ev.lane === "fast" ||
          (typeof ev.urgency === "number" && ev.urgency >= 0.7) ||
          (ev.importance ?? 0) >= 65
        );
      })
      .slice(0, 60);
  }, [wireEvents, wireOnlySignal]);
  return (
    <div
      className="trd-bridge-pane is-flush"
      ref={paneRef}
      data-testid="trade-bridge-pane-news_wire"
    >
      <div className="trd-bridge-bar is-padded">
        <div className="trd-bridge-seg" role="group" aria-label={t("Filter")}>
          <button
            type="button"
            aria-pressed={!wireOnlySignal}
            className={!wireOnlySignal ? "is-active" : ""}
            onClick={() => setWireOnlySignal(false)}
          >
            {t("All")}
          </button>
          <button
            type="button"
            aria-pressed={wireOnlySignal}
            className={wireOnlySignal ? "is-active" : ""}
            onClick={() => setWireOnlySignal(true)}
          >
            {t("Signal")}
          </button>
        </div>
        <button
          type="button"
          className="trade-mini-btn"
          onClick={() => navigate("news")}
        >
          {t("Open in News")}
        </button>
      </div>
      <div className="trd-bridge-wire-list">
        {dedupedWire.map(({ primary: ev, corroborating }) => {
          const sent = (ev.sentiment ?? "").toLowerCase();
          const barCls =
            sent === "bullish"
              ? "is-sent-bull"
              : sent === "bearish"
                ? "is-sent-bear"
                : "is-sent-neutral";
          const tickers = (ev.tickers ?? []).slice(0, 3);
          return (
            <div key={ev.id} className="trd-bridge-wire-item">
              <button
                type="button"
                className="trd-bridge-wire-title"
                onClick={() => {
                  setNewsFocusEvent(ev.id);
                  navigate("news");
                }}
              >
                {cleanWireHeadline(ev.title)}
              </button>
              <div className="trd-bridge-wire-meta">
                <span className="trd-bridge-wire-meta-left subtle">
                  <span
                    className={`nws-wire-sent-bar ${barCls}`}
                    aria-hidden="true"
                  />
                  <span>
                    {ev.sourceName} · {formatRelativeTime(ev.publishedAt)}
                    {corroborating.length > 0
                      ? ` · +${corroborating.length}`
                      : ""}
                  </span>
                </span>
                <span className="trd-bridge-wire-tickers">
                  {tickers.map((sym) => (
                    <button
                      key={sym}
                      type="button"
                      className={`trd-bridge-ticker-btn f-mono ${sym.toUpperCase() === activeSymbol.toUpperCase() ? "is-current" : ""}`}
                      onClick={() => handleOpenTicker(sym)}
                    >
                      {sym}
                    </button>
                  ))}
                </span>
              </div>
            </div>
          );
        })}
        {dedupedWire.length === 0 && (
          <p className="subtle trd-rpanel-msg">
            {unavailable ? t("News unavailable") : t("No recent headlines")}
          </p>
        )}
      </div>
    </div>
  );
}
