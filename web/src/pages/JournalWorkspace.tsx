import "./TradeWorkspace.css";
import "./HubWorkspaces.css";
import { useMemo, useRef } from "react";
import { BookOpen, CandlestickChart, Zap } from "../icons";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { TradeJournalTab } from "../components/trade/TradeJournalTab";
import { stageTradeChartHandoff, type JournalEntry } from "../quantlab-desk";
import {
  getActiveWorkspace,
  loadTradeWorkspaceStore,
} from "../trade-workspaces";

function readActiveTradeSymbol(): string {
  try {
    const store = loadTradeWorkspaceStore(
      typeof window !== "undefined" ? window.localStorage : null,
    );
    const cfg = getActiveWorkspace(store).config;
    const tile =
      cfg.tiles.find((item) => item.id === cfg.activeTileId) ?? cfg.tiles[0];
    if (tile?.symbol) return tile.symbol;
  } catch {
    // Fallback to BTC.
  }
  return "BTC";
}

export function JournalWorkspace() {
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const bodyRef = useRef<HTMLDivElement>(null);

  const defaultSymbol = useMemo(() => readActiveTradeSymbol(), []);

  function handleReplayOnChart(
    venue: string,
    symbol: string,
    entry?: JournalEntry,
  ) {
    stageTradeChartHandoff({
      kind: "replay_journal",
      venue: venue || entry?.venue || "hyperliquid",
      symbol: symbol || entry?.symbol || defaultSymbol,
      entry,
    });
    navigate("trade");
  }

  return (
    <section
      className="wt wt-pane-shell hub-shell trd-shell"
      aria-label={t("Journal")}
    >
      <h1 className="sr-only">{t("Journal")}</h1>

      <header className="wt-subbar">
        <div className="hub-subbar-tabs">
          <span className="hub-subbar-tab is-active">
            <BookOpen size={14} aria-hidden="true" />
            <span>{t("Journal")}</span>
          </span>
        </div>

        <div className="wt-subbar-actions">
          <button
            type="button"
            className="f-icon-btn"
            data-testid="journal-open-trade-btn"
            aria-label={t("Trade")}
            title={t("Trade")}
            onClick={() => navigate("trade")}
          >
            <CandlestickChart size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            data-testid="journal-open-strategies-btn"
            aria-label={t("Strategies")}
            title={t("Strategies")}
            onClick={() => navigate("strategies")}
          >
            <Zap size={14} aria-hidden="true" />
          </button>
        </div>
      </header>

      <div className="trd-body" ref={bodyRef}>
        <TradeJournalTab
          defaultSymbol={defaultSymbol}
          onReplayOnChart={handleReplayOnChart}
        />
      </div>

      <WorkspaceTelemetry
        left={<span className="wt-tbar-item">{t("Journal")}</span>}
      />
    </section>
  );
}
