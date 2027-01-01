import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  Check,
  ChevronDown,
  CirclePlay,
  CircleStop,
  Copy,
  LayoutDashboard,
  PanelTop,
  Plus,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Star,
} from "../../icons";
import { TerminalTemplatesPopover } from "../terminal/TerminalTemplatesPopover";
import {
  workspaceLabelSummary,
  type TradeWorkspaceTemplate,
} from "../../trade-workspaces";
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
  type FreeformPaneId,
  type Instrument,
  type TradeTerminalTemplateId,
} from "../../market-data";
import {
  getTradeTerminalTemplate,
  TRADE_PANE_CATALOG,
  TRADE_TERMINAL_TEMPLATES,
} from "./trade-terminal-templates";
import {
  BASE58_MINT_RE,
  type SolanaTokenMeta,
  type SolanaTokenSecurityAudit,
  type WalletBalanceResult,
} from "../../wallets";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { shortAddress } from "../wallets/wallet-helpers";
import {
  livePriceStore,
  useLivePrice,
  type LivePriceEntry,
} from "../../live-price-store";
import { MarketPickerPopover } from "./MarketPickerPopover";
import { SolanaTokenAuditPanel } from "./SolanaTokenAuditPanel";

function PriceAge({
  quote,
  t,
}: {
  quote?: LivePriceEntry;
  t: (key: string) => string;
}) {
  const [, tick] = useState(0);
  useEffect(() => {
    const update = () => tick((n) => n + 1);
    const timer = window.setInterval(update, 1000);
    window.addEventListener("offline", update);
    window.addEventListener("online", update);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("offline", update);
      window.removeEventListener("online", update);
    };
  }, []);
  const locale =
    typeof document === "undefined"
      ? undefined
      : document.documentElement.lang || undefined;
  const relative = useMemo(
    () => new Intl.RelativeTimeFormat(locale, { style: "narrow" }),
    [locale],
  );
  const offline =
    typeof navigator !== "undefined" && navigator.onLine === false;
  const observation = quote && livePriceStore.observation(quote);
  const now = Date.now();
  const valid =
    observation &&
    Number.isSafeInteger(observation.at) &&
    observation.at > 0 &&
    observation.at <= now;
  const seconds = valid ? Math.floor((now - observation.at) / 1000) : 0;
  const [unit, scale] =
    seconds >= 86400
      ? (["day", 86400] as const)
      : seconds >= 3600
        ? (["hour", 3600] as const)
        : seconds >= 60
          ? (["minute", 60] as const)
          : (["second", 1] as const);
  const label = valid
    ? observation.clock === "source"
      ? t("Source")
      : t("Received")
    : t("Observed");
  return (
    <span
      className="trd-ms-stat mono"
      data-testid="trade-price-age"
      data-clock={valid ? observation.clock : "unknown"}
      data-offline={offline}
    >
      {offline ? t("Offline") + " · " : ""}
      {label}{" "}
      {valid ? relative.format(-Math.floor(seconds / scale), unit) : "—"}
    </span>
  );
}

export function TradeHeaderBar({
  t,
  activeTile,
  activeInstrument = null,
  activeSolanaMeta = null,
  activeSolanaAudit = null,
  solanaAuditBusy = false,
  onRefreshSolanaAudit,
  enabledExchanges = [],
  hlNetwork = "mainnet",
  lighterNetwork = "mainnet",
  hlInstruments = [],
  solanaBalance = null,
  customFeeds = [],
  showReferenceFeeds = false,
  onToggleReferenceFeeds,
  isWatchlisted = false,
  onToggleWatchlist,
  feedsActive,
  feedsBusy,
  terminalTemplate = "compact",
  freeform = false,
  customTemplates = [],
  onSelectTerminalTemplate,
  onResetLayout,
  onSaveCustomTemplate,
  onApplyCustomTemplate,
  onDeleteCustomTemplate,
  onAddPane,
  addPaneMenuNonce = 0,
  workspaceBarOpen = false,
  onToggleWorkspaceBar,
  workspaceMenu,
  killSwitchActive,
  tradeBusy,
  coreReady,
  onSelectMarket,
  onToggleFeeds,
  onToggleKill,
}: {
  t: (key: string) => string;
  activeTile?: ChartTileConfig;
  activeInstrument?: Instrument | null;
  activeSolanaMeta?: SolanaTokenMeta | null;
  activeSolanaAudit?: SolanaTokenSecurityAudit | null;
  solanaAuditBusy?: boolean;
  onRefreshSolanaAudit?: () => Promise<void> | void;
  enabledExchanges?: string[];
  hlNetwork?: "mainnet" | "testnet";
  lighterNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  solanaBalance?: WalletBalanceResult | null;
  customFeeds?: CustomFeedSummary[];
  showReferenceFeeds?: boolean;
  onToggleReferenceFeeds?: (show: boolean) => void;
  isWatchlisted?: boolean;
  onToggleWatchlist?: () => void;
  feedsActive: boolean;
  feedsBusy: boolean;
  terminalTemplate?: TradeTerminalTemplateId;
  freeform?: boolean;
  customTemplates?: TradeWorkspaceTemplate[];
  onSelectTerminalTemplate?: (tpl: TradeTerminalTemplateId) => void;
  onResetLayout?: () => void;
  onSaveCustomTemplate?: (name: string) => void;
  onApplyCustomTemplate?: (templateId: string) => void;
  onDeleteCustomTemplate?: (templateId: string) => void;
  onAddPane?: (paneId: FreeformPaneId) => void;
  addPaneMenuNonce?: number;
  workspaceBarOpen?: boolean;
  onToggleWorkspaceBar?: () => void;
  workspaceMenu?: ReactNode;
  killSwitchActive: boolean | undefined;
  tradeBusy: boolean;
  coreReady: boolean;
  onSelectMarket?: (sel: {
    venue: string;
    symbol: string;
    coinId?: string;
    label?: string;
  }) => Promise<void> | void;
  onToggleFeeds: (enable: boolean) => void;
  onToggleKill: (active: boolean) => void;
}) {
  const [marketPickerOpen, setMarketPickerOpen] = useState(false);
  const [auditOpen, setAuditOpen] = useState(false);
  const [templateMenuOpen, setTemplateMenuOpen] = useState(false);
  const [addPaneOpen, setAddPaneOpen] = useState(false);
  const [mintCopied, setMintCopied] = useState(false);
  const marketPickerRef = useRef<HTMLDivElement | null>(null);
  const auditPopoverRef = useRef<HTMLDivElement | null>(null);
  const templateMenuRef = useRef<HTMLDivElement | null>(null);
  const addPaneMenuRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (addPaneMenuNonce > 0) {
      setAddPaneOpen(true);
      setTemplateMenuOpen(false);
    }
  }, [addPaneMenuNonce]);

  useEffect(() => {
    if (!marketPickerOpen && !auditOpen && !templateMenuOpen && !addPaneOpen) {
      return;
    }
    const onDown = (e: Event) => {
      if (
        marketPickerOpen &&
        !marketPickerRef.current?.contains(e.target as Node)
      ) {
        setMarketPickerOpen(false);
      }
      if (auditOpen && !auditPopoverRef.current?.contains(e.target as Node)) {
        setAuditOpen(false);
      }
      if (
        templateMenuOpen &&
        !templateMenuRef.current?.contains(e.target as Node)
      ) {
        setTemplateMenuOpen(false);
      }
      if (addPaneOpen && !addPaneMenuRef.current?.contains(e.target as Node)) {
        setAddPaneOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMarketPickerOpen(false);
        setAuditOpen(false);
        setTemplateMenuOpen(false);
        setAddPaneOpen(false);
      }
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [marketPickerOpen, auditOpen, templateMenuOpen, addPaneOpen]);

  const normVenue = activeTile?.venue.trim().toLowerCase() || "";
  const isHl = normVenue === "hyperliquid";
  const isLighter = normVenue === "lighter";
  const isSol = normVenue === "solana";
  const liveQuote = useLivePrice(activeTile?.venue, activeTile?.symbol, {
    coinId: activeInstrument?.coinId ?? activeTile?.coinId,
    network: isHl ? hlNetwork : isLighter ? lighterNetwork : undefined,
  });
  const changePct =
    typeof liveQuote?.change24hPct === "number" &&
    Number.isFinite(liveQuote.change24hPct)
      ? liveQuote.change24hPct
      : isSol
        ? (activeSolanaMeta?.change24hPct ?? undefined)
        : activeInstrument?.change24hPct;
  const vol24h = liveQuote?.volume24hUsd ?? activeInstrument?.volume24hUsd;
  const funding8hText =
    isHl || isLighter ? formatHyperliquidFunding8h(activeInstrument) : "—";
  const oiUsd = liveQuote?.openInterestUsd ?? activeInstrument?.openInterestUsd;
  const displayPrice =
    liveQuote && liveQuote.price > 0
      ? liveQuote.price
      : isSol
        ? activeSolanaMeta?.priceUsd
        : activeInstrument?.markPrice;

  const stopped = killSwitchActive === true;
  const killLabel = stopped
    ? t("Resume trading")
    : killSwitchActive === false
      ? t("Emergency stop")
      : `${t("Trading status unknown")} · ${t("Emergency stop")}`;
  return (
    <header className="wt-subbar trd-subbar trd-unified-bar">
      <div className="wt-subbar-left trd-subbar-left">
        <h1 className="sr-only">{t("Trade")}</h1>

        {activeTile && (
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
                {((isHl && hlNetwork === "testnet") ||
                  (isLighter && lighterNetwork === "testnet")) && (
                  <span
                    className="wt-role-chip"
                    data-testid={
                      isLighter
                        ? "trade-lighter-testnet-pill"
                        : "trade-hl-testnet-pill"
                    }
                  >
                    {`${t("Market")} · ${t("Testnet")}`}
                  </span>
                )}
                {((isHl && hlNetwork === "mainnet") ||
                  (isLighter && lighterNetwork === "mainnet")) && (
                  <span className="wt-role-chip">
                    {t("Market")} · {t("Mainnet")}
                  </span>
                )}
                {isSol && activeSolanaMeta?.verified && (
                  <ShieldCheck
                    size={13}
                    className="wt-pos"
                    aria-label={t("Verified")}
                  />
                )}
                {isReferenceOnlyVenue(activeTile.venue) && (
                  <span className="wt-venue-tag">
                    {`${venueDisplayName(activeTile.venue)} · ${t("Ref")}`}
                  </span>
                )}
                <ChevronDown size={12} aria-hidden="true" />
              </button>
              {marketPickerOpen && (
                <MarketPickerPopover
                  venues={enabledExchanges}
                  activeVenue={activeTile.venue}
                  activeSymbol={activeTile.symbol}
                  hlNetwork={hlNetwork}
                  lighterNetwork={lighterNetwork}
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

            {onToggleWatchlist && (
              <button
                type="button"
                className={`icon-button trd-ms-star-btn ${isWatchlisted ? "is-starred" : ""}`}
                data-testid="trade-watchlist-star-btn"
                aria-label={t("Watchlist")}
                aria-pressed={isWatchlisted}
                title={t("Watchlist")}
                onClick={onToggleWatchlist}
              >
                <Star
                  size={14}
                  fill={isWatchlisted ? "currentColor" : "none"}
                  aria-hidden="true"
                />
              </button>
            )}

            {displayPrice ? (
              <strong className="trd-ms-price mono">
                {isSol
                  ? `$${formatMarketPrice(displayPrice)}`
                  : formatMarketPrice(displayPrice)}
              </strong>
            ) : null}
            <PriceAge quote={liveQuote} t={t} />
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
                {typeof activeSolanaMeta?.volume24hUsd === "number" &&
                  activeSolanaMeta.volume24hUsd > 0 && (
                    <span className="trd-ms-stat mono">
                      <span className="trd-ms-stat-lbl">{t("Vol")}</span>{" "}
                      <b>
                        ${formatCompactVolume(activeSolanaMeta.volume24hUsd)}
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
                  <div className="trd-sol-audit-anchor" ref={auditPopoverRef}>
                    <button
                      type="button"
                      className={`f-pill mono trd-sol-audit-trigger ${activeSolanaAudit.riskLevel === "danger" ? "wt-neg" : activeSolanaAudit.riskLevel === "safe" ? "wt-pos" : ""}`}
                      data-testid="trade-sol-audit-badge"
                      aria-expanded={auditOpen}
                      aria-haspopup="dialog"
                      onClick={() => setAuditOpen((v) => !v)}
                    >
                      {activeSolanaAudit.riskLevel === "danger" ? (
                        <ShieldAlert size={11} aria-hidden="true" />
                      ) : activeSolanaAudit.riskLevel === "safe" ? (
                        <ShieldCheck size={11} aria-hidden="true" />
                      ) : (
                        <Shield size={11} aria-hidden="true" />
                      )}
                      <span>
                        {activeSolanaAudit.riskLevel.toUpperCase()}
                        {activeSolanaAudit.isToken2022 ? " · T22" : ""}
                      </span>
                    </button>
                    {auditOpen && (
                      <div
                        className="trd-sol-audit-popover"
                        role="dialog"
                        aria-label={t("Token Security Audit")}
                        data-testid="trade-sol-audit-popover"
                      >
                        <SolanaTokenAuditPanel
                          mint={activeTile.symbol}
                          meta={activeSolanaMeta}
                          audit={activeSolanaAudit}
                          busy={solanaAuditBusy}
                          refreshTestId="trade-sol-audit-refresh"
                          onRefresh={onRefreshSolanaAudit}
                        />
                      </div>
                    )}
                  </div>
                )}
              </>
            )}
          </div>
        )}
      </div>

      <div className="wt-subbar-actions trd-subbar-right">
        {onSelectTerminalTemplate && (
          <div className="trd-ws-anchor" ref={templateMenuRef}>
            <button
              type="button"
              className={`f-icon-btn ${templateMenuOpen || freeform ? "is-active" : ""}`}
              data-testid="trade-template-trigger"
              aria-haspopup="menu"
              aria-expanded={templateMenuOpen}
              aria-label={t("Templates")}
              title={`${t("Templates")}: ${t(
                getTradeTerminalTemplate(
                  freeform ? terminalTemplate : "compact",
                ).labelKey,
              )}`}
              onClick={() => {
                setTemplateMenuOpen((v) => !v);
                setAddPaneOpen(false);
              }}
            >
              <LayoutDashboard size={14} aria-hidden="true" />
            </button>
            {templateMenuOpen && (
              <TerminalTemplatesPopover
                t={t}
                menuTestId="trade-template-menu"
                resetTestId="trade-freeform-reset"
                customListTestId="trade-custom-templates-list"
                saveBtnTestId="trade-save-template-btn"
                saveInputTestId="trade-save-template-input"
                saveSubmitTestId="trade-save-template-submit"
                defaultCustomName={`${t(
                  getTradeTerminalTemplate(
                    freeform ? terminalTemplate : "compact",
                  ).labelKey,
                )} Custom`}
                builtIn={TRADE_TERMINAL_TEMPLATES.map((tpl) => {
                  const isCurrent =
                    (tpl.modular && freeform && terminalTemplate === tpl.id) ||
                    (!tpl.modular && !freeform);
                  return {
                    id: tpl.id,
                    label: t(tpl.labelKey),
                    description: t(tpl.descriptionKey),
                    active: isCurrent,
                    testId: `trade-template-btn-${tpl.id}`,
                  };
                })}
                customTemplates={customTemplates.map((tpl) => ({
                  id: tpl.id,
                  name: tpl.name,
                  meta: workspaceLabelSummary(tpl.config),
                  testId: `trade-custom-template-${tpl.id}`,
                  deleteTestId: `trade-delete-template-${tpl.id}`,
                }))}
                onSelectBuiltIn={(id) => {
                  onSelectTerminalTemplate(id as TradeTerminalTemplateId);
                  setTemplateMenuOpen(false);
                }}
                onResetLayout={
                  onResetLayout
                    ? () => {
                        onResetLayout();
                        setTemplateMenuOpen(false);
                      }
                    : undefined
                }
                onApplyCustomTemplate={
                  onApplyCustomTemplate
                    ? (id) => {
                        onApplyCustomTemplate(id);
                        setTemplateMenuOpen(false);
                      }
                    : undefined
                }
                onDeleteCustomTemplate={onDeleteCustomTemplate}
                onSaveCustomTemplate={onSaveCustomTemplate}
              />
            )}
          </div>
        )}
        {onAddPane && (
          <div className="trd-ws-anchor" ref={addPaneMenuRef}>
            <button
              type="button"
              className={`f-icon-btn ${addPaneOpen ? "is-active" : ""}`}
              data-testid="trade-add-pane-trigger"
              aria-haspopup="menu"
              aria-expanded={addPaneOpen}
              aria-label={t("Add pane")}
              title={t("Add pane")}
              onClick={() => {
                setAddPaneOpen((v) => !v);
                setTemplateMenuOpen(false);
              }}
            >
              <Plus size={14} aria-hidden="true" />
            </button>
            {addPaneOpen && (
              <div
                className="trd-pane-catalog-popover"
                role="menu"
                data-testid="trade-add-pane-menu"
                aria-label={t("Add pane")}
              >
                {(
                  [
                    { id: "trading", label: "Trading" },
                    { id: "workflow", label: "Workflow" },
                    { id: "news", label: "News" },
                  ] as const
                ).map((grp) => (
                  <div className="trd-pane-cat-group" key={grp.id}>
                    <span className="trd-ws-section-label">{t(grp.label)}</span>
                    <div className="trd-pane-cat-grid">
                      {TRADE_PANE_CATALOG.filter((p) => p.group === grp.id).map(
                        (pane) => (
                          <button
                            key={pane.id}
                            type="button"
                            role="menuitem"
                            data-testid={`trade-add-pane-${pane.id}`}
                            className="trd-pane-cat-btn"
                            title={t(pane.descriptionKey)}
                            onClick={() => {
                              onAddPane(pane.id);
                              setAddPaneOpen(false);
                            }}
                          >
                            {t(pane.labelKey)}
                          </button>
                        ),
                      )}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
        {onToggleWorkspaceBar && (
          <button
            type="button"
            className={`f-icon-btn ${workspaceBarOpen ? "is-active" : ""}`}
            data-testid="trade-ws-bar-toggle"
            aria-pressed={workspaceBarOpen}
            aria-label={t(
              workspaceBarOpen ? "Hide workspace bar" : "Show workspace bar",
            )}
            title={t(
              workspaceBarOpen ? "Hide workspace bar" : "Show workspace bar",
            )}
            onClick={onToggleWorkspaceBar}
          >
            <PanelTop size={14} aria-hidden="true" />
          </button>
        )}
        {workspaceMenu}

        <span className="trd-bar-sep" aria-hidden="true" />

        <button
          type="button"
          className={`f-icon-btn trd-feeds-icon-btn ${feedsActive ? "is-live" : "is-off"}`}
          data-testid="trade-feeds-toggle-btn"
          aria-label={t(feedsActive ? "Pause quotes" : "Resume quotes")}
          aria-pressed={feedsActive}
          title={t(feedsActive ? "Pause quotes" : "Resume quotes")}
          disabled={feedsBusy || !coreReady}
          onClick={() => onToggleFeeds(!feedsActive)}
        >
          {feedsActive ? (
            <CircleStop size={14} aria-hidden="true" />
          ) : (
            <CirclePlay size={14} aria-hidden="true" />
          )}
        </button>

        <button
          type="button"
          className={`f-icon-btn trd-kill-icon-btn${stopped ? " is-halted" : ""}`}
          key={stopped ? "resume" : "stop"}
          data-testid="trade-kill-toggle-btn"
          aria-label={killLabel}
          aria-pressed={
            typeof killSwitchActive === "boolean" ? stopped : undefined
          }
          title={killLabel}
          disabled={tradeBusy || !coreReady}
          onClick={() => onToggleKill(!stopped)}
        >
          {stopped ? (
            <ShieldAlert size={14} aria-hidden="true" />
          ) : (
            <Shield size={14} aria-hidden="true" />
          )}
          <span>{stopped ? t("Resume trading") : t("Emergency stop")}</span>
        </button>
      </div>
    </header>
  );
}
