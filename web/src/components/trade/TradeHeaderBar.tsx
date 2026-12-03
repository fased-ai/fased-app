import { Crosshair, Newspaper, Settings, Shield } from "../../icons";
import type { TradeLayoutMode } from "../../market-data";

export type TradeSubTab =
  "terminal" | "strategies" | "pools" | "desk" | "journal";

const LAYOUTS: { id: TradeLayoutMode; label: string }[] = [
  { id: "1x1", label: "1×1" },
  { id: "1x2", label: "1×2" },
  { id: "2x2", label: "2×2" },
];

const SUB_TABS: readonly {
  id: TradeSubTab;
  label: string;
  testId: string;
}[] = [
  { id: "terminal", label: "Terminal", testId: "trade-tab-terminal" },
  { id: "strategies", label: "Strategies", testId: "lab-tab-scripts" },
  { id: "pools", label: "Pools", testId: "trade-tab-pools" },
  { id: "desk", label: "Paper Desk", testId: "lab-tab-desk" },
  { id: "journal", label: "Journal", testId: "lab-tab-journal" },
];

export function subTabFromRoute(route: string): TradeSubTab {
  if (route === "trade/strategies") return "strategies";
  if (route === "trade/pools") return "pools";
  if (route === "trade/desk") return "desk";
  if (route === "trade/journal") return "journal";
  return "terminal";
}

export function routeForSubTab(tab: TradeSubTab): string {
  if (tab === "strategies") return "trade/strategies";
  if (tab === "pools") return "trade/pools";
  if (tab === "desk") return "trade/desk";
  if (tab === "journal") return "trade/journal";
  return "trade";
}

export function TradeHeaderBar({
  t,
  subTab,
  hasLiveAccount,
  layout,
  syncCrosshair,
  showEvents,
  killSwitchActive,
  tradeBusy,
  coreReady,
  onNavigateTab,
  onSetLayout,
  onToggleCrosshair,
  onToggleEvents,
  onOpenDataSettings,
  onToggleKill,
}: {
  t: (key: string) => string;
  subTab: TradeSubTab;
  hasLiveAccount: boolean;
  layout: TradeLayoutMode;
  syncCrosshair: boolean;
  showEvents: boolean;
  killSwitchActive: boolean;
  tradeBusy: boolean;
  coreReady: boolean;
  onNavigateTab: (tab: TradeSubTab) => void;
  onSetLayout: (layout: TradeLayoutMode) => void;
  onToggleCrosshair: () => void;
  onToggleEvents: () => void;
  onOpenDataSettings: () => void;
  onToggleKill: (active: boolean) => void;
}) {
  return (
    <>
      <header className="trd-subbar">
        <div className="trd-subbar-left">
          <div className="trd-title-cluster">
            <h1>{t("Trade")}</h1>
            <span
              className={`trd-mode-pill ${hasLiveAccount ? "is-live" : ""}`}
            >
              <i aria-hidden="true" />
              <span>{t(hasLiveAccount ? "Live" : "Paper")}</span>
            </span>
          </div>

          <div
            className="wt-tabs-underline trd-nav-tabs"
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
                className={subTab === item.id ? "is-selected" : ""}
                onClick={() => onNavigateTab(item.id)}
              >
                {t(item.label)}
              </button>
            ))}
          </div>
        </div>

        <div className="trd-subbar-right">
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
                className={`icon-button ${syncCrosshair ? "is-selected" : ""}`}
                aria-label={t("Sync crosshairs")}
                aria-pressed={syncCrosshair}
                title={t("Sync crosshairs")}
                onClick={onToggleCrosshair}
              >
                <Crosshair size={14} aria-hidden="true" />
              </button>

              <button
                type="button"
                className={`icon-button ${showEvents ? "is-selected" : ""}`}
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
            className="icon-button"
            aria-label={t("Data & Feeds")}
            title={t("Data & Feeds")}
            onClick={onOpenDataSettings}
          >
            <Settings size={14} aria-hidden="true" />
          </button>

          {killSwitchActive ? (
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={tradeBusy}
              onClick={() => onToggleKill(false)}
            >
              <Shield size={13} aria-hidden="true" />
              <span>{t("Resume trading")}</span>
            </button>
          ) : (
            <button
              type="button"
              className="trade-mini-btn trade-danger-btn"
              disabled={tradeBusy || !coreReady}
              onClick={() => onToggleKill(true)}
            >
              <Shield size={13} aria-hidden="true" />
              <span>{t("Emergency stop")}</span>
            </button>
          )}
        </div>
      </header>

      {killSwitchActive && (
        <div className="trd-halt-banner" role="status">
          <span>{t("Trading paused by emergency stop")}</span>
          <button
            type="button"
            className="wt-btn-rose-sm"
            disabled={tradeBusy}
            onClick={() => onToggleKill(false)}
          >
            {t("Resume trading")}
          </button>
        </div>
      )}
    </>
  );
}
