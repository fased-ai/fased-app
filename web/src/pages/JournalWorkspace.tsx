import "./TradeWorkspace.css";
import "./HubWorkspaces.css";
import { useEffect, useMemo, useRef, useState } from "react";
import { BookOpen, CandlestickChart, Zap } from "../icons";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { TradeJournalTab } from "../components/trade/TradeJournalTab";
import { stageTradeChartHandoff, type JournalEntry } from "../quantlab-desk";
import { getTradeState } from "../trade-engine";
import {
  getActiveWorkspace,
  loadTradeWorkspaceStore,
} from "../trade-workspaces";

const SOLANA_MINT_RE = /^[1-9A-HJ-NP-Za-km-z]{32,48}$/;

function normalizeReplayVenue(venue: string, symbol: string): string {
  const clean = (venue || "").trim().toLowerCase();
  if (clean && clean !== "paper" && clean !== "csv" && clean !== "manual") {
    return clean;
  }
  if (SOLANA_MINT_RE.test(symbol.trim()) && /[a-z]/.test(symbol.trim())) {
    return "solana";
  }
  return "hyperliquid";
}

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
  const core = useCore();
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const bodyRef = useRef<HTMLDivElement>(null);
  const [startingEquityUsd, setStartingEquityUsd] = useState<
    number | undefined
  >(undefined);

  const defaultSymbol = useMemo(() => readActiveTradeSymbol(), []);

  useEffect(() => {
    if (core.mode !== "ready") return;
    let alive = true;
    void getTradeState(core)
      .then((snap) => {
        if (!alive) return;
        const cap =
          snap?.paperAccount?.initialCapitalUsd ||
          snap?.paperAccount?.equityUsd ||
          0;
        if (Number.isFinite(cap) && cap > 0) {
          setStartingEquityUsd(cap);
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [core]);

  function handleReplayOnChart(
    venue: string,
    symbol: string,
    entry?: JournalEntry,
  ) {
    const sym = symbol || entry?.symbol || defaultSymbol;
    stageTradeChartHandoff({
      kind: "replay_journal",
      venue: normalizeReplayVenue(venue || entry?.venue || "", sym),
      symbol: sym,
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
          startingEquityUsd={startingEquityUsd}
          onReplayOnChart={handleReplayOnChart}
        />
      </div>

      <WorkspaceTelemetry
        left={<span className="wt-tbar-item">{t("Journal")}</span>}
      />
    </section>
  );
}
