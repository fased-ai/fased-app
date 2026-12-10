import "./TradeWorkspace.css";
import "./HubWorkspaces.css";
import { useEffect, useMemo, useRef } from "react";
import {
  BookOpen,
  CandlestickChart,
  Database,
  SlidersHorizontal,
  Zap,
} from "../icons";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { TradeStrategiesTab } from "../components/trade/TradeStrategiesTab";
import { TradeIndicatorsTab } from "../components/trade/TradeIndicatorsTab";
import {
  stageTradeChartHandoff,
  type LabScript,
  type TradeFill,
} from "../quantlab-desk";
import {
  getActiveWorkspace,
  loadTradeWorkspaceStore,
  pruneDeletedTradeWorkspaceScripts,
} from "../trade-workspaces";

type StrategiesSubTab = "strategies" | "indicators";

function resolveStrategiesTab(rawTab: string): StrategiesSubTab {
  return rawTab === "indicators" ? "indicators" : "strategies";
}

function readActiveTradeDefaults(): {
  venue: string;
  symbol: string;
  interval: string;
} {
  try {
    const store = loadTradeWorkspaceStore(
      typeof window !== "undefined" ? window.localStorage : null,
    );
    const cfg = getActiveWorkspace(store).config;
    const tile =
      cfg.tiles.find((item) => item.id === cfg.activeTileId) ?? cfg.tiles[0];
    if (tile) {
      return {
        venue: tile.venue || "hyperliquid",
        symbol: tile.symbol || "BTC",
        interval: tile.interval || "1h",
      };
    }
  } catch {
    // Fallback to default Hyperliquid BTC 1h context.
  }
  return { venue: "hyperliquid", symbol: "BTC", interval: "1h" };
}

export function StrategiesWorkspace() {
  const { t } = useUI();
  const { tab, navigate } = useWorkspace();
  const activeTab = resolveStrategiesTab(tab);
  const bodyRef = useRef<HTMLDivElement>(null);

  const defaults = useMemo(() => readActiveTradeDefaults(), []);

  useEffect(() => {
    if (bodyRef.current) bodyRef.current.scrollTop = 0;
  }, [activeTab]);

  function handleScriptsChanged(nextScripts: LabScript[]) {
    if (nextScripts.length === 0) return;
    pruneDeletedTradeWorkspaceScripts(new Set(nextScripts.map((s) => s.id)));
  }

  function handlePlotOnChart(
    venue: string,
    symbol: string,
    interval: string,
    scriptId: string,
  ) {
    stageTradeChartHandoff({
      kind: "plot_script",
      venue,
      symbol,
      interval,
      scriptId,
    });
    navigate("trade");
  }

  function handlePlotBacktestOnChart(
    venue: string,
    symbol: string,
    interval: string,
    scriptId: string,
    scriptName: string,
    trades: TradeFill[],
  ) {
    stageTradeChartHandoff({
      kind: "plot_backtest",
      venue,
      symbol,
      interval,
      scriptId,
      scriptName,
      trades,
    });
    navigate("trade");
  }

  return (
    <section
      className="wt wt-pane-shell hub-shell trd-shell"
      aria-label={t("Strategies")}
    >
      <h1 className="sr-only">{t("Strategies")}</h1>

      <header className="wt-subbar">
        <div
          className="hub-subbar-tabs"
          role="tablist"
          aria-label={t("Strategies & Indicators")}
        >
          <button
            type="button"
            role="tab"
            data-testid="trade-studio-strategies"
            aria-selected={activeTab === "strategies"}
            className={`hub-subbar-tab${activeTab === "strategies" ? " is-active" : ""}`}
            onClick={() => navigate("strategies")}
          >
            <Zap size={14} aria-hidden="true" />
            <span>{t("Strategies")}</span>
          </button>
          <button
            type="button"
            role="tab"
            data-testid="trade-tab-indicators"
            aria-selected={activeTab === "indicators"}
            className={`hub-subbar-tab${activeTab === "indicators" ? " is-active" : ""}`}
            onClick={() => navigate("strategies/indicators")}
          >
            <SlidersHorizontal size={14} aria-hidden="true" />
            <span>{t("Indicators")}</span>
          </button>
        </div>

        <div className="wt-subbar-actions">
          <button
            type="button"
            className="f-icon-btn"
            data-testid="strategies-open-trade-btn"
            aria-label={t("Trade")}
            title={t("Trade")}
            onClick={() => navigate("trade")}
          >
            <CandlestickChart size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            data-testid="strategies-open-journal-btn"
            aria-label={t("Journal")}
            title={t("Journal")}
            onClick={() => navigate("journal")}
          >
            <BookOpen size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            data-testid="strategies-open-data-btn"
            aria-label={t("Data & APIs")}
            title={t("Data & APIs")}
            onClick={() => navigate("data/exchanges")}
          >
            <Database size={14} aria-hidden="true" />
          </button>
        </div>
      </header>

      <div className="trd-body" ref={bodyRef}>
        {activeTab === "indicators" ? (
          <TradeIndicatorsTab
            defaultVenue={defaults.venue}
            defaultSymbol={defaults.symbol}
            defaultInterval={defaults.interval}
            onScriptsChanged={handleScriptsChanged}
            onPlotOnChart={handlePlotOnChart}
          />
        ) : (
          <TradeStrategiesTab
            defaultVenue={defaults.venue}
            defaultSymbol={defaults.symbol}
            defaultInterval={defaults.interval}
            onScriptsChanged={handleScriptsChanged}
            onPlotOnChart={handlePlotOnChart}
            onPlotBacktestOnChart={handlePlotBacktestOnChart}
            onOpenTasksTrigger={() => navigate("tasks")}
            onOpenTasks={() => navigate("tasks")}
          />
        )}
      </div>

      <WorkspaceTelemetry
        left={
          <span className="wt-tbar-item">
            {activeTab === "indicators" ? t("Indicators") : t("Strategies")}
          </span>
        }
      />
    </section>
  );
}
