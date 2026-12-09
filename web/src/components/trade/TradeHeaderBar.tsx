import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  BookOpen,
  CandlestickChart,
  Check,
  ChevronDown,
  Copy,
  Database,
  Droplets,
  Radio,
  Shield,
  ShieldAlert,
  ShieldCheck,
  SlidersHorizontal,
  Zap,
} from "../../icons";
import {
  formatCompactMarketCap,
  formatCompactVolume,
  formatHyperliquidDisplayPair,
  formatHyperliquidFunding8h,
  formatMarketPrice,
  isReferenceOnlyVenue,
  venueDisplayName,
  type ChartTileConfig,
  type CustomFeedSummary,
  type Instrument,
} from "../../market-data";
import {
  BASE58_MINT_RE,
  type SolanaTokenMeta,
  type SolanaTokenSecurityAudit,
  type WalletBalanceResult,
} from "../../wallets";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { shortAddress } from "../wallets/wallet-helpers";
import { MarketPickerPopover } from "./MarketPickerPopover";

export type TradeSubTab =
  "terminal" | "indicators" | "strategies" | "pools" | "journal";

const SUB_TABS: readonly {
  id: TradeSubTab;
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
  if (route === "trade/journal") return "journal";
  return "terminal";
}

export function routeForSubTab(tab: TradeSubTab): string {
  if (tab === "indicators") return "trade/indicators";
  if (tab === "strategies") return "trade/strategies";
  if (tab === "pools") return "trade/pools";
  if (tab === "journal") return "trade/journal";
  return "trade";
}

export function TradeHeaderBar({
  t,
  subTab,
  activeTile,
  activeInstrument = null,
  activeSolanaMeta = null,
  activeSolanaAudit = null,
  enabledExchanges = [],
  hlNetwork = "mainnet",
  hlInstruments = [],
  solanaBalance = null,
  customFeeds = [],
  showReferenceFeeds = false,
  onToggleReferenceFeeds,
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
  onOpenDataApis,
}: {
  t: (key: string) => string;
  subTab: TradeSubTab;
  activeTile?: ChartTileConfig;
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  activeSolanaAudit?: SolanaTokenSecurityAudit | null;
  enabledExchanges?: string[];
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  solanaBalance?: WalletBalanceResult | null;
  customFeeds?: CustomFeedSummary[];
  showReferenceFeeds?: boolean;
  onToggleReferenceFeeds?: (show: boolean) => void;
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
  onOpenDataApis?: () => void;
}) {
  const [marketPickerOpen, setMarketPickerOpen] = useState(false);
  const [mintCopied, setMintCopied] = useState(false);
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

  const normVenue = activeTile?.venue.trim().toLowerCase() || "";
  const isHl = normVenue === "hyperliquid";
  const isSol = normVenue === "solana";
  const changePct = isSol
    ? (activeSolanaMeta?.change24hPct ?? undefined)
    : activeInstrument?.change24hPct;
  const vol24h = activeInstrument?.volume24hUsd;
  const funding8hText = isHl
    ? formatHyperliquidFunding8h(activeInstrument)
    : "—";
  const oiUsd = activeInstrument?.openInterestUsd;
  const displayPrice = isSol
    ? activeSolanaMeta?.priceUsd
    : activeInstrument?.markPrice;
  const activeTabTitle =
    subTab === "indicators"
      ? t("Indicators")
      : subTab === "strategies"
        ? t("Strategies")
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
                {isSol && activeTile && (
                  <TokenAvatar
                    mint={activeTile.symbol}
                    symbol={
                      activeSolanaMeta?.symbol ||
                      activeTile.label ||
                      activeTile.symbol
                    }
                    logoUri={activeSolanaMeta?.logoUri}
                    size={20}
                  />
                )}
                <strong>
                  {isHl
                    ? formatHyperliquidDisplayPair(
                        activeInstrument ||
                          activeTile.label ||
                          activeTile.symbol,
                      )
                    : isSol
                      ? activeSolanaMeta?.symbol ||
                        activeTile.label ||
                        (BASE58_MINT_RE.test(activeTile.symbol)
                          ? shortAddress(activeTile.symbol)
                          : activeTile.symbol)
                      : activeTile.label || activeTile.symbol}
                </strong>
                {isHl && activeInstrument?.dex && (
                  <span className="trd-hl-dex-pill mono">
                    {activeInstrument.dex}
                  </span>
                )}
                {isHl && hlNetwork === "testnet" && (
                  <span
                    className="wt-role-chip"
                    data-testid="trade-hl-testnet-pill"
                  >
                    {t("Testnet")}
                  </span>
                )}
                {isSol && activeSolanaMeta?.verified && (
                  <ShieldCheck
                    size={13}
                    className="wt-pos"
                    aria-label={t("Verified")}
                  />
                )}
                <span className="wt-venue-tag">
                  {isReferenceOnlyVenue(activeTile.venue)
                    ? `${venueDisplayName(activeTile.venue)} · ${t("Ref")}`
                    : venueDisplayName(activeTile.venue)}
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
                  showReferenceFeeds={showReferenceFeeds}
                  onToggleReferenceFeeds={onToggleReferenceFeeds}
                  onSelect={(sel) => {
                    void onSelectMarket?.(sel);
                  }}
                  onClose={() => setMarketPickerOpen(false)}
                />
              )}
            </div>

            {displayPrice ? (
              <strong className="trd-ms-price mono">
                {isSol
                  ? `$${formatMarketPrice(displayPrice)}`
                  : formatMarketPrice(displayPrice)}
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
            {isHl && typeof vol24h === "number" && vol24h > 0 && (
              <span className="trd-ms-stat mono">
                <span className="trd-ms-stat-lbl">{t("Vol")}</span>{" "}
                <b>${formatCompactVolume(vol24h)}</b>
              </span>
            )}
            {isHl && activeInstrument && !activeInstrument.isSpot && (
              <>
                <span
                  className="trd-ms-stat mono"
                  data-testid="trade-hl-funding-stat"
                >
                  <span className="trd-ms-stat-lbl">{t("8h Funding")}</span>{" "}
                  <b>{funding8hText}</b>
                </span>
                {typeof oiUsd === "number" && oiUsd > 0 && (
                  <span
                    className="trd-ms-stat mono"
                    data-testid="trade-hl-oi-stat"
                  >
                    <span className="trd-ms-stat-lbl">{t("OI")}</span>{" "}
                    <b>${formatCompactVolume(oiUsd)}</b>
                  </span>
                )}
              </>
            )}
            {isSol && (
              <>
                {typeof activeSolanaMeta?.marketCapUsd === "number" &&
                  activeSolanaMeta.marketCapUsd > 0 && (
                    <span className="trd-ms-stat mono">
                      <span className="trd-ms-stat-lbl">{t("MCap")}</span>{" "}
                      <b>
                        {formatCompactMarketCap(activeSolanaMeta.marketCapUsd)}
                      </b>
                    </span>
                  )}
                {typeof activeSolanaMeta?.liquidityUsd === "number" &&
                  activeSolanaMeta.liquidityUsd > 0 && (
                    <span className="trd-ms-stat mono">
                      <span className="trd-ms-stat-lbl">{t("Liq")}</span>{" "}
                      <b>
                        {formatCompactMarketCap(activeSolanaMeta.liquidityUsd)}
                      </b>
                    </span>
                  )}
                {BASE58_MINT_RE.test(activeTile.symbol) && (
                  <button
                    type="button"
                    className="trd-sol-mint-copy mono"
                    data-testid="trade-sol-mint-copy"
                    aria-label={t("Copy mint address")}
                    onClick={() => {
                      void navigator.clipboard
                        ?.writeText(activeTile.symbol)
                        .catch(() => {});
                      setMintCopied(true);
                      window.setTimeout(() => setMintCopied(false), 1200);
                    }}
                  >
                    <span>{shortAddress(activeTile.symbol)}</span>
                    {mintCopied ? (
                      <Check size={11} aria-hidden="true" />
                    ) : (
                      <Copy size={11} aria-hidden="true" />
                    )}
                  </button>
                )}
                {activeSolanaAudit && (
                  <span
                    className={`f-pill mono ${activeSolanaAudit.riskLevel === "danger" ? "wt-neg" : activeSolanaAudit.riskLevel === "safe" ? "wt-pos" : ""}`}
                    data-testid="trade-sol-audit-badge"
                  >
                    {activeSolanaAudit.riskLevel.toUpperCase()}
                    {activeSolanaAudit.isToken2022 ? " · T22" : ""}
                  </span>
                )}
              </>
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
            const isSelected = subTab === item.id;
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

        {onOpenDataApis && (
          <button
            type="button"
            className="f-icon-btn"
            data-testid="trade-data-apis-btn"
            aria-label={t("Data & APIs")}
            title={t("Data & APIs")}
            onClick={onOpenDataApis}
          >
            <Database size={14} aria-hidden="true" />
          </button>
        )}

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
