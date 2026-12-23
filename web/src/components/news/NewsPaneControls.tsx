import {
  Activity,
  BarChart3,
  ExternalLink,
  LayoutGrid,
  List,
} from "../../icons";

import type { NewsPaneView } from "./useNewsDesk";
import { type NewsPaneInstance } from "./news-desk-templates";

import type { NewsCommandTerminalProps } from "./NewsCommandTerminal";

export function NewsPaneControls({
  t,
  pane,
  isPrimary,
  view,
  onOpenFullWire,
  onOpenFullCalendar,
}: Pick<
  NewsCommandTerminalProps,
  "t" | "onOpenFullCalendar" | "onOpenFullWire"
> & {
  pane: NewsPaneInstance;
  isPrimary: boolean;
  view: NewsPaneView;
}) {
  const {
    heatmapMode,
    velocityView,
    wireQualityMode,
    calCompactImpact,
    calCompactView,
    screenerTab,
    set,
  } = view;
  if (pane.kind === "heatmap") {
    return (
      <div
        className="nws-reader-view-seg is-bento-seg"
        role="group"
        aria-label={t("Market & Sentiment Heatmap")}
      >
        <button
          type="button"
          data-testid={isPrimary ? "heatmap-mode-price" : undefined}
          title={t("Price 24h")}
          aria-pressed={heatmapMode === "price"}
          className={heatmapMode === "price" ? "is-active" : ""}
          onClick={() => set("heatmapMode")("price")}
        >
          24h
        </button>
        <button
          type="button"
          data-testid={isPrimary ? "heatmap-mode-sentiment" : undefined}
          title={t("Sentiment")}
          aria-pressed={heatmapMode === "sentiment"}
          className={heatmapMode === "sentiment" ? "is-active" : ""}
          onClick={() => set("heatmapMode")("sentiment")}
        >
          {t("Mood")}
        </button>
      </div>
    );
  }
  if (pane.kind === "scatter") {
    return (
      <div
        className="nws-reader-view-seg is-bento-seg is-icon-seg"
        role="group"
        aria-label={t("Velocity")}
      >
        <button
          type="button"
          data-testid={isPrimary ? "velocity-view-bars" : undefined}
          title={t("Bars")}
          aria-label={t("Bars")}
          aria-pressed={velocityView === "bars"}
          className={velocityView === "bars" ? "is-active" : ""}
          onClick={() => set("velocityView")("bars")}
        >
          <BarChart3 size={11} aria-hidden="true" />
        </button>
        <button
          type="button"
          data-testid={isPrimary ? "velocity-view-plot" : undefined}
          title={t("Scatter")}
          aria-label={t("Scatter")}
          aria-pressed={velocityView === "plot"}
          className={velocityView === "plot" ? "is-active" : ""}
          onClick={() => set("velocityView")("plot")}
        >
          <Activity size={11} aria-hidden="true" />
        </button>
      </div>
    );
  }
  if (pane.kind === "wire") {
    return (
      <>
        <div
          className="nws-reader-view-seg is-bento-seg"
          role="group"
          aria-label={t("News Wire")}
        >
          <button
            type="button"
            data-testid={isPrimary ? "wire-mode-all" : undefined}
            aria-pressed={wireQualityMode === "all"}
            className={wireQualityMode === "all" ? "is-active" : ""}
            onClick={() => set("wireQualityMode")("all")}
          >
            {t("All")}
          </button>
          <button
            type="button"
            data-testid={isPrimary ? "wire-mode-signal" : undefined}
            aria-pressed={wireQualityMode === "signal"}
            className={wireQualityMode === "signal" ? "is-active" : ""}
            onClick={() => set("wireQualityMode")("signal")}
          >
            {t("Signal")}
          </button>
        </div>
        <button
          type="button"
          className="nws-bento-act-btn"
          title={t("Open full wire")}
          aria-label={t("Open full wire")}
          onClick={onOpenFullWire}
        >
          <ExternalLink size={11} aria-hidden="true" />
        </button>
      </>
    );
  }
  if (pane.kind === "calendar") {
    return (
      <>
        <div
          className="nws-reader-view-seg is-bento-seg"
          role="group"
          aria-label={t("Calendar")}
        >
          <button
            type="button"
            data-testid={isPrimary ? "cal-impact-all" : undefined}
            aria-pressed={calCompactImpact === "all"}
            className={calCompactImpact === "all" ? "is-active" : ""}
            onClick={() => set("calCompactImpact")("all")}
          >
            {t("All")}
          </button>
          <button
            type="button"
            data-testid={isPrimary ? "cal-impact-high" : undefined}
            aria-pressed={calCompactImpact === "high"}
            className={calCompactImpact === "high" ? "is-active" : ""}
            onClick={() => set("calCompactImpact")("high")}
          >
            {t("High")}
          </button>
        </div>
        <div
          className="nws-reader-view-seg is-bento-seg is-icon-seg"
          role="group"
          aria-label={t("Calendar")}
        >
          <button
            type="button"
            data-testid={isPrimary ? "cal-compact-list" : undefined}
            title={t("Agenda")}
            aria-label={t("Agenda")}
            aria-pressed={calCompactView === "list"}
            className={calCompactView === "list" ? "is-active" : ""}
            onClick={() => set("calCompactView")("list")}
          >
            <List size={11} aria-hidden="true" />
          </button>
          <button
            type="button"
            data-testid={isPrimary ? "cal-compact-grid" : undefined}
            title={t("Grid")}
            aria-label={t("Grid")}
            aria-pressed={calCompactView === "grid"}
            className={calCompactView === "grid" ? "is-active" : ""}
            onClick={() => set("calCompactView")("grid")}
          >
            <LayoutGrid size={11} aria-hidden="true" />
          </button>
        </div>
        {onOpenFullCalendar && (
          <button
            type="button"
            className="nws-bento-act-btn"
            title={t("Calendar")}
            aria-label={t("Calendar")}
            onClick={onOpenFullCalendar}
          >
            <ExternalLink size={11} aria-hidden="true" />
          </button>
        )}
      </>
    );
  }
  if (pane.kind === "screener") {
    return (
      <div
        className="nws-reader-view-seg is-bento-seg"
        role="group"
        aria-label={t("Screener")}
      >
        <button
          type="button"
          aria-pressed={screenerTab === "screener"}
          className={screenerTab === "screener" ? "is-active" : ""}
          onClick={() => set("screenerTab")("screener")}
        >
          {t("Screener")}
        </button>
        <button
          type="button"
          aria-pressed={screenerTab === "seasonality"}
          className={screenerTab === "seasonality" ? "is-active" : ""}
          onClick={() => set("screenerTab")("seasonality")}
        >
          {t("Seasonality")}
        </button>
      </div>
    );
  }
  return null;
}
