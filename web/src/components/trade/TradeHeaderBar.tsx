import type { ReactNode } from "react";
import { Crosshair, Newspaper, Pause, Play, Shield } from "../../icons";
import type { TradeLayoutMode } from "../../market-data";

export type TradeSubTab =
  "terminal" | "indicators" | "strategies" | "pools" | "desk" | "journal";

const LAYOUTS: { id: TradeLayoutMode; label: string }[] = [
  { id: "1x1", label: "1×1" },
  { id: "1x2", label: "1×2" },
  { id: "2x1", label: "2×1" },
  { id: "2x2", label: "2×2" },
];

const SUB_TABS: readonly {
  id: TradeSubTab;
  label: string;
  testId: string;
}[] = [
  { id: "terminal", label: "Terminal", testId: "trade-tab-terminal" },
  { id: "indicators", label: "Indicators", testId: "trade-tab-indicators" },
  { id: "strategies", label: "Strategies", testId: "lab-tab-scripts" },
  { id: "pools", label: "Pools", testId: "trade-tab-pools" },
  { id: "desk", label: "Desk", testId: "lab-tab-desk" },
  { id: "journal", label: "Journal", testId: "lab-tab-journal" },
];

export function subTabFromRoute(route: string): TradeSubTab {
  if (route === "trade/indicators") return "indicators";
  if (route === "trade/strategies") return "strategies";
  if (route === "trade/pools") return "pools";
  if (route === "trade/desk") return "desk";
  if (route === "trade/journal") return "journal";
  return "terminal";
}

export function routeForSubTab(tab: TradeSubTab): string {
  if (tab === "indicators") return "trade/indicators";
  if (tab === "strategies") return "trade/strategies";
  if (tab === "pools") return "trade/pools";
  if (tab === "desk") return "trade/desk";
  if (tab === "journal") return "trade/journal";
  return "trade";
}

export function TradeHeaderBar({
  t,
  subTab,
  layout,
  syncCrosshair,
  syncSymbol = false,
  syncInterval = false,
  showEvents,
  feedsActive,
  feedsBusy,
  workspaceMenu,
  killSwitchActive,
  tradeBusy,
  coreReady,
  onNavigateTab,
  onSetLayout,
  onToggleCrosshair,
  onToggleSyncSymbol,
  onToggleSyncInterval,
  onToggleEvents,
  onToggleFeeds,
  onToggleKill,
}: {
  t: (key: string) => string;
  subTab: TradeSubTab;
  layout: TradeLayoutMode;
  syncCrosshair: boolean;
  syncSymbol?: boolean;
  syncInterval?: boolean;
  showEvents: boolean;
  feedsActive: boolean;
  feedsBusy: boolean;
  workspaceMenu?: ReactNode;
  killSwitchActive: boolean;
  tradeBusy: boolean;
  coreReady: boolean;
  onNavigateTab: (tab: TradeSubTab) => void;
  onSetLayout: (layout: TradeLayoutMode) => void;
  onToggleCrosshair: () => void;
  onToggleSyncSymbol?: () => void;
  onToggleSyncInterval?: () => void;
  onToggleEvents: () => void;
  onToggleFeeds: (enable: boolean) => void;
  onToggleKill: (active: boolean) => void;
}) {
  return (
    <header className="wt-subbar trd-subbar">
      <div className="wt-subbar-left trd-subbar-left">
        <h1 className="sr-only">{t("Trade")}</h1>

        <div
          className="wt-subbar-nav"
          role="tablist"
          aria-label={t("Trade views")}
        >
          {SUB_TABS.map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              data-testid={item.testId}
              aria-selected={subTab === item.id}
              className={`wt-subbar-tab ${subTab === item.id ? "is-active" : ""}`}
              onClick={() => onNavigateTab(item.id)}
            >
              {t(item.label)}
            </button>
          ))}
        </div>

        {subTab === "terminal" && workspaceMenu}
      </div>

      <div className="wt-subbar-actions trd-subbar-right">
        {subTab === "terminal" && (
          <>
            <div
              className="trd-layout-seg"
              role="group"
              aria-label={t("Grid layout")}
            >
              {LAYOUTS.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  className={layout === item.id ? "is-selected" : ""}
                  aria-pressed={layout === item.id}
                  onClick={() => onSetLayout(item.id)}
                >
                  {item.label}
                </button>
              ))}
            </div>

            <button
              type="button"
              className={`f-icon-btn ${syncCrosshair ? "is-selected" : ""}`}
              aria-label={t("Sync crosshairs")}
              aria-pressed={syncCrosshair}
              title={t("Sync crosshairs")}
              onClick={onToggleCrosshair}
            >
              <Crosshair size={14} aria-hidden="true" />
            </button>

            {layout !== "1x1" && onToggleSyncSymbol && (
              <button
                type="button"
                className={`trade-mini-btn ${syncSymbol ? "is-selected" : ""}`}
                aria-label={t("Sync symbol")}
                aria-pressed={syncSymbol}
                onClick={onToggleSyncSymbol}
              >
                {t("Sym")}
              </button>
            )}

            {layout !== "1x1" && onToggleSyncInterval && (
              <button
                type="button"
                className={`trade-mini-btn ${syncInterval ? "is-selected" : ""}`}
                aria-label={t("Sync interval")}
                aria-pressed={syncInterval}
                onClick={onToggleSyncInterval}
              >
                {t("TF")}
              </button>
            )}

            <button
              type="button"
              className={`f-icon-btn ${showEvents ? "is-selected" : ""}`}
              aria-label={t("Events")}
              aria-pressed={showEvents}
              title={t("Events")}
              onClick={onToggleEvents}
            >
              <Newspaper size={14} aria-hidden="true" />
            </button>
          </>
        )}

        <button
          type="button"
          className={feedsActive ? "trade-mini-btn" : "wt-btn-rose-sm"}
          data-testid="trade-feeds-toggle-btn"
          disabled={feedsBusy || !coreReady}
          onClick={() => onToggleFeeds(!feedsActive)}
        >
          {feedsActive ? (
            <Pause size={13} aria-hidden="true" />
          ) : (
            <Play size={13} aria-hidden="true" />
          )}
          <span>{t(feedsActive ? "Stop Feeds" : "Start Feeds")}</span>
        </button>

        {killSwitchActive ? (
          <button
            type="button"
            className="wt-btn-rose-sm"
            data-testid="trade-kill-toggle-btn"
            disabled={tradeBusy || !coreReady}
            onClick={() => onToggleKill(false)}
          >
            <Shield size={13} aria-hidden="true" />
            <span>{t("Resume trading")}</span>
          </button>
        ) : (
          <button
            type="button"
            className="trade-mini-btn trade-danger-btn"
            data-testid="trade-kill-toggle-btn"
            disabled={tradeBusy || !coreReady}
            onClick={() => onToggleKill(true)}
          >
            <Shield size={13} aria-hidden="true" />
            <span>{t("Emergency stop")}</span>
          </button>
        )}
      </div>
    </header>
  );
}
