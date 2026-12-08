import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  BookOpen,
  CandlestickChart,
  ChevronDown,
  Droplets,
  Radio,
  Shield,
  ShieldAlert,
  SlidersHorizontal,
  Zap,
} from "../../icons";
import {
  formatCompactVolume,
  formatMarketPrice,
  venueDisplayName,
  type ChartTileConfig,
  type CustomFeedSummary,
  type Instrument,
} from "../../market-data";
import { BASE58_MINT_RE, type WalletBalanceResult } from "../../wallets";
import { shortAddress } from "../wallets/wallet-helpers";
import { MarketPickerPopover } from "./MarketPickerPopover";

export type TradeSubTab =
  "terminal" | "indicators" | "strategies" | "pools" | "desk" | "journal";

const SUB_TABS: readonly {
  id: Exclude<TradeSubTab, "desk">;
  label: string;
  testId: string;
  icon: "terminal" | "indicators" | "strategies" | "pools" | "journal";
}[] = [
  {
    id: "terminal",
    label: "Terminal",
    testId: "trade-tab-terminal",
    icon: "terminal",
  },
  {
    id: "indicators",
    label: "Indicators",
    testId: "trade-tab-indicators",
    icon: "indicators",
  },
  {
    id: "strategies",
    label: "Strategies",
    testId: "lab-tab-scripts",
    icon: "strategies",
  },
  { id: "pools", label: "Pools", testId: "trade-tab-pools", icon: "pools" },
  {
    id: "journal",
    label: "Journal",
    testId: "lab-tab-journal",
    icon: "journal",
  },
];

function SubTabGlyph({
  kind,
}: {
  kind: "terminal" | "indicators" | "strategies" | "pools" | "journal";
}) {
  if (kind === "terminal")
    return <CandlestickChart size={14} aria-hidden="true" />;
  if (kind === "indicators") {
    return <SlidersHorizontal size={14} aria-hidden="true" />;
  }
  if (kind === "strategies") return <Zap size={14} aria-hidden="true" />;
  if (kind === "pools") return <Droplets size={14} aria-hidden="true" />;
  return <BookOpen size={14} aria-hidden="true" />;
}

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
  activeTile,
  activeInstrument = null,
  enabledExchanges = [],
  hlInstruments = [],
  solanaBalance = null,
  customFeeds = [],
  feedsActive,
  feedsBusy,
  workspaceMenu,
  killSwitchActive,
  tradeBusy,
  coreReady,
  onSelectMarket,
  onNavigateTab,
  onToggleFeeds,
  onToggleKill,
}: {
  t: (key: string) => string;
  subTab: TradeSubTab;
  activeTile?: ChartTileConfig;
  activeInstrument?: Instrument | null;
  enabledExchanges?: string[];
  hlInstruments?: Instrument[];
  solanaBalance?: WalletBalanceResult | null;
  customFeeds?: CustomFeedSummary[];
  feedsActive: boolean;
  feedsBusy: boolean;
  workspaceMenu?: ReactNode;
  killSwitchActive: boolean;
  tradeBusy: boolean;
  coreReady: boolean;
  onSelectMarket?: (sel: {
    venue: string;
    symbol: string;
    coinId?: string;
    label?: string;
  }) => Promise<void> | void;
  onNavigateTab: (tab: TradeSubTab) => void;
  onToggleFeeds: (enable: boolean) => void;
  onToggleKill: (active: boolean) => void;
}) {
  const [marketPickerOpen, setMarketPickerOpen] = useState(false);
  const marketPickerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!marketPickerOpen) return;
    const onDown = (e: Event) => {
      if (!marketPickerRef.current?.contains(e.target as Node)) {
        setMarketPickerOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMarketPickerOpen(false);
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [marketPickerOpen]);

  const changePct = activeInstrument?.change24hPct;
  const vol24h = activeInstrument?.volume24hUsd;
  const funding = activeInstrument?.fundingRate;
  const activeTabTitle =
    subTab === "indicators"
      ? t("Indicators")
      : subTab === "strategies"
        ? t("Strategies")
        : subTab === "desk"
          ? `${t("Strategies")} · ${t("Desk")}`
          : subTab === "pools"
            ? t("Pools")
            : subTab === "journal"
              ? t("Journal")
              : t("Terminal");

  return (
    <header className="wt-subbar trd-subbar trd-unified-bar">
      <div className="wt-subbar-left trd-subbar-left">
        <h1 className="sr-only">{t("Trade")}</h1>

        {subTab === "terminal" && activeTile ? (
          <div className="trd-ms-left" data-testid="trade-market-strip">
            <div className="trade-tile-menu-anchor" ref={marketPickerRef}>
              <button
                type="button"
                className="wt-market-trigger trd-ms-picker-btn"
                data-testid="trade-market-picker-btn"
                data-symbol={activeTile.symbol}
                data-venue={activeTile.venue}
                aria-expanded={marketPickerOpen}
                onClick={() => setMarketPickerOpen((o) => !o)}
              >
                <span
                  className={feedsActive ? "wt-dot-ok" : "wt-dot-muted"}
                  aria-hidden="true"
                />
                <strong>
                  {activeTile.label ||
                    (activeTile.venue.trim().toLowerCase() === "solana" &&
                    BASE58_MINT_RE.test(activeTile.symbol)
                      ? shortAddress(activeTile.symbol)
                      : activeTile.symbol)}
                </strong>
                <span className="wt-venue-tag">
                  {venueDisplayName(activeTile.venue)}
                </span>
                <ChevronDown size={12} aria-hidden="true" />
              </button>
              {marketPickerOpen && (
                <MarketPickerPopover
                  venues={enabledExchanges}
                  activeVenue={activeTile.venue}
                  activeSymbol={activeTile.symbol}
                  hlInstruments={hlInstruments}
                  solanaBalance={solanaBalance}
                  customFeeds={customFeeds}
                  onSelect={(sel) => {
                    void onSelectMarket?.(sel);
                  }}
                  onClose={() => setMarketPickerOpen(false)}
                />
              )}
            </div>

            {activeInstrument?.markPrice ? (
              <strong className="trd-ms-price mono">
                {formatMarketPrice(activeInstrument.markPrice)}
              </strong>
            ) : null}
            {typeof changePct === "number" && Number.isFinite(changePct) && (
              <span
                className={`trd-ms-chg mono ${changePct >= 0 ? "wt-pos" : "wt-neg"}`}
              >
                {changePct >= 0 ? "+" : ""}
                {changePct.toFixed(2)}%
              </span>
            )}
            {typeof vol24h === "number" && vol24h > 0 && (
              <span className="trd-ms-stat mono">
                <span className="trd-ms-stat-lbl">{t("Vol")}</span>{" "}
                <b>{formatCompactVolume(vol24h)}</b>
              </span>
            )}
            {typeof funding === "number" &&
              Number.isFinite(funding) &&
              !activeInstrument?.isSpot && (
                <span className="trd-ms-stat mono">
                  <span className="trd-ms-stat-lbl">{t("Funding")}</span>{" "}
                  <b>{(funding * 100).toFixed(4)}%</b>
                </span>
              )}
          </div>
        ) : (
          <span className="trd-subview-heading">{activeTabTitle}</span>
        )}
      </div>

      <div className="wt-subbar-actions trd-subbar-right">
        <div
          className="trd-subnav-icons"
          role="tablist"
          aria-label={t("Trade views")}
        >
          {SUB_TABS.map((item) => {
            const isSelected =
              item.id === "strategies"
                ? subTab === "strategies" || subTab === "desk"
                : subTab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                role="tab"
                data-testid={item.testId}
                aria-selected={isSelected}
                aria-label={t(item.label)}
                title={t(item.label)}
                className={`f-icon-btn trd-nav-icon-btn ${isSelected ? "is-selected is-active" : ""}`}
                onClick={() => onNavigateTab(item.id)}
              >
                <SubTabGlyph kind={item.icon} />
              </button>
            );
          })}
        </div>

        <span className="trd-bar-sep" aria-hidden="true" />

        {subTab === "terminal" && workspaceMenu}

        <button
          type="button"
          className={`f-icon-btn trd-feeds-icon-btn ${feedsActive ? "is-live" : "is-off"}`}
          data-testid="trade-feeds-toggle-btn"
          aria-label={t(feedsActive ? "Stop Feeds" : "Start Feeds")}
          aria-pressed={feedsActive}
          title={t(feedsActive ? "Stop Feeds" : "Start Feeds")}
          disabled={feedsBusy || !coreReady}
          onClick={() => onToggleFeeds(!feedsActive)}
        >
          <Radio size={14} aria-hidden="true" />
          <span className="trd-feeds-dot" aria-hidden="true" />
        </button>

        {killSwitchActive ? (
          <button
            type="button"
            className="f-icon-btn trd-kill-icon-btn is-halted"
            data-testid="trade-kill-toggle-btn"
            aria-label={t("Resume trading")}
            aria-pressed={true}
            title={t("Resume trading")}
            disabled={tradeBusy || !coreReady}
            onClick={() => onToggleKill(false)}
          >
            <ShieldAlert size={14} aria-hidden="true" />
          </button>
        ) : (
          <button
            type="button"
            className="f-icon-btn trd-kill-icon-btn"
            data-testid="trade-kill-toggle-btn"
            aria-label={t("Emergency stop")}
            aria-pressed={false}
            title={t("Emergency stop")}
            disabled={tradeBusy || !coreReady}
            onClick={() => onToggleKill(true)}
          >
            <Shield size={14} aria-hidden="true" />
          </button>
        )}
      </div>
    </header>
  );
}
