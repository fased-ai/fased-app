import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  BookOpen,
  Check,
  ChevronDown,
  Copy,
  Database,
  LayoutDashboard,
  Plus,
  Radio,
  RefreshCw,
  RotateCcw,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Star,
  Trash2,
  Zap,
} from "../../icons";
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
import { useLivePrice } from "../../live-price-store";
import { MarketPickerPopover } from "./MarketPickerPopover";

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
  portfolioPill,
  workspaceMenu,
  killSwitchActive,
  tradeBusy,
  coreReady,
  onSelectMarket,
  onToggleFeeds,
  onToggleKill,
  onOpenStrategies,
  onOpenJournal,
  onOpenDataApis,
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
  portfolioPill?: ReactNode;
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
  onToggleFeeds: (enable: boolean) => void;
  onToggleKill: (active: boolean) => void;
  onOpenStrategies?: () => void;
  onOpenJournal?: () => void;
  onOpenDataApis?: () => void;
}) {
  const [marketPickerOpen, setMarketPickerOpen] = useState(false);
  const [auditOpen, setAuditOpen] = useState(false);
  const [templateMenuOpen, setTemplateMenuOpen] = useState(false);
  const [saveTplOpen, setSaveTplOpen] = useState(false);
  const [saveTplDraft, setSaveTplDraft] = useState("");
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
                    {isLighter ? t("Testnet (300)") : t("Testnet")}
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
                        <div className="trd-sol-audit-head">
                          <span className="trd-sol-audit-title">
                            {t("Token Security Audit")}
                          </span>
                          <div className="trd-sol-audit-head-right">
                            <span
                              className={`mono ${activeSolanaAudit.riskLevel === "danger" ? "wt-neg" : activeSolanaAudit.riskLevel === "safe" ? "wt-pos" : ""}`}
                            >
                              {`${activeSolanaAudit.riskScore}/100`}
                            </span>
                            {onRefreshSolanaAudit && (
                              <button
                                type="button"
                                className="f-icon-btn"
                                data-testid="trade-sol-audit-refresh"
                                aria-label={t("Refresh audit")}
                                title={t("Refresh audit")}
                                disabled={solanaAuditBusy}
                                onClick={() => void onRefreshSolanaAudit()}
                              >
                                <RefreshCw size={12} aria-hidden="true" />
                              </button>
                            )}
                          </div>
                        </div>
                        <div className="trd-sol-audit-grid mono">
                          <div>
                            <span className="f-muted">{t("Verified")}</span>
                            <span
                              className={
                                activeSolanaAudit.verified
                                  ? "wt-pos"
                                  : "f-muted"
                              }
                            >
                              {activeSolanaAudit.verified ? t("Yes") : t("No")}
                            </span>
                          </div>
                          <div>
                            <span className="f-muted">{t("Mint Auth")}</span>
                            <span
                              className={
                                activeSolanaAudit.mintAuthorityDisabled
                                  ? "wt-pos"
                                  : "wt-neg"
                              }
                            >
                              {activeSolanaAudit.mintAuthorityDisabled
                                ? t("Revoked")
                                : t("Active")}
                            </span>
                          </div>
                          <div>
                            <span className="f-muted">{t("Freeze Auth")}</span>
                            <span
                              className={
                                activeSolanaAudit.freezeAuthorityDisabled
                                  ? "wt-pos"
                                  : "wt-neg"
                              }
                            >
                              {activeSolanaAudit.freezeAuthorityDisabled
                                ? t("Revoked")
                                : t("Active")}
                            </span>
                          </div>
                          <div>
                            <span className="f-muted">{t("LP Locked")}</span>
                            <span>
                              {typeof activeSolanaAudit.lpLockedPct === "number"
                                ? `${activeSolanaAudit.lpLockedPct.toFixed(1)}%`
                                : "—"}
                            </span>
                          </div>
                          <div>
                            <span className="f-muted">{t("Top 10")}</span>
                            <span>
                              {typeof activeSolanaAudit.top10HoldersPct ===
                              "number"
                                ? `${activeSolanaAudit.top10HoldersPct.toFixed(1)}%`
                                : "—"}
                            </span>
                          </div>
                          <div>
                            <span className="f-muted">{t("Dev %")}</span>
                            <span>
                              {typeof activeSolanaAudit.devHoldingsPct ===
                              "number"
                                ? `${activeSolanaAudit.devHoldingsPct.toFixed(1)}%`
                                : "—"}
                            </span>
                          </div>
                          <div>
                            <span className="f-muted">{t("Bundled")}</span>
                            <span
                              className={
                                activeSolanaAudit.bundledDetected
                                  ? "wt-neg"
                                  : "wt-pos"
                              }
                            >
                              {activeSolanaAudit.bundledDetected
                                ? t("Detected")
                                : t("None")}
                            </span>
                          </div>
                          <div>
                            <span className="f-muted">{t("Token-2022")}</span>
                            <span>
                              {activeSolanaAudit.isToken2022
                                ? `${activeSolanaAudit.transferFeeBps ? `${(activeSolanaAudit.transferFeeBps / 100).toFixed(2)}% fee` : t("Yes")}`
                                : t("SPL")}
                            </span>
                          </div>
                        </div>
                        {(activeSolanaAudit.permanentDelegate ||
                          activeSolanaAudit.nonTransferable ||
                          activeSolanaAudit.defaultAccountFrozen ||
                          activeSolanaAudit.transferHook ||
                          (activeSolanaAudit.extensions ?? []).length > 0) && (
                          <div className="trd-sol-audit-ext mono f-muted">
                            {`${t("Extensions")}: ${[
                              ...(activeSolanaAudit.extensions ?? []),
                              ...(activeSolanaAudit.permanentDelegate
                                ? ["PermanentDelegate"]
                                : []),
                              ...(activeSolanaAudit.nonTransferable
                                ? ["NonTransferable"]
                                : []),
                              ...(activeSolanaAudit.defaultAccountFrozen
                                ? ["DefaultFrozen"]
                                : []),
                              ...(activeSolanaAudit.transferHook
                                ? ["TransferHook"]
                                : []),
                            ]
                              .filter((v, i, arr) => arr.indexOf(v) === i)
                              .join(", ")}`}
                          </div>
                        )}
                        {(activeSolanaAudit.risks ?? []).length > 0 && (
                          <ul className="trd-sol-audit-risks">
                            {(activeSolanaAudit.risks ?? []).map((r, idx) => (
                              <li
                                key={`${r.name}-${idx}`}
                                className={
                                  r.level === "danger" ? "wt-neg" : "f-muted"
                                }
                              >
                                <strong>{r.name}</strong>
                                {r.value ? ` · ${r.value}` : ""}
                                {r.description ? ` — ${r.description}` : ""}
                              </li>
                            ))}
                          </ul>
                        )}
                        {(activeSolanaAudit.sources ?? []).length > 0 && (
                          <div className="trd-sol-audit-src mono f-muted">
                            {`${t("Sources")}: ${(activeSolanaAudit.sources ?? []).join(" · ")}`}
                          </div>
                        )}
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
        {portfolioPill}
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
                setSaveTplOpen(false);
                setAddPaneOpen(false);
              }}
            >
              <LayoutDashboard size={14} aria-hidden="true" />
            </button>
            {templateMenuOpen && (
              <div
                className="trd-tpl-popover"
                role="menu"
                data-testid="trade-template-menu"
                aria-label={t("Templates")}
              >
                <div className="trd-tpl-section-head">
                  <span className="trd-ws-section-label">{t("Built-in")}</span>
                  {freeform && onResetLayout && (
                    <button
                      type="button"
                      className="trd-tpl-reset-btn"
                      data-testid="trade-freeform-reset"
                      onClick={() => {
                        onResetLayout();
                        setTemplateMenuOpen(false);
                      }}
                    >
                      <RotateCcw size={11} aria-hidden="true" />
                      <span>{t("Reset layout")}</span>
                    </button>
                  )}
                </div>
                {TRADE_TERMINAL_TEMPLATES.map((tpl) => {
                  const isCurrent =
                    (tpl.modular && freeform && terminalTemplate === tpl.id) ||
                    (!tpl.modular && !freeform);
                  return (
                    <button
                      key={tpl.id}
                      type="button"
                      role="menuitemradio"
                      aria-checked={isCurrent}
                      data-testid={`trade-template-btn-${tpl.id}`}
                      className={`trd-tpl-row ${isCurrent ? "is-selected" : ""}`}
                      onClick={() => {
                        onSelectTerminalTemplate(tpl.id);
                        setTemplateMenuOpen(false);
                      }}
                    >
                      <span className="trd-tpl-row-head">
                        <strong>{t(tpl.labelKey)}</strong>
                        {isCurrent && <Check size={12} aria-hidden="true" />}
                      </span>
                      <small className="subtle">{t(tpl.descriptionKey)}</small>
                    </button>
                  );
                })}
                {(onSaveCustomTemplate ||
                  onApplyCustomTemplate ||
                  customTemplates.length > 0) && (
                  <>
                    <div className="trd-ws-divider" />
                    <div className="trd-tpl-section-head">
                      <span className="trd-ws-section-label">
                        {t("Custom")}
                      </span>
                      {customTemplates.length > 0 && (
                        <span className="trd-ws-sym-hint mono">
                          {customTemplates.length}
                        </span>
                      )}
                    </div>
                    {customTemplates.length === 0 ? (
                      <div className="trd-ws-empty">
                        {t("No saved templates")}
                      </div>
                    ) : (
                      <div
                        className="trd-tpl-custom-list"
                        data-testid="trade-custom-templates-list"
                      >
                        {customTemplates.map((tpl) => (
                          <div key={tpl.id} className="trd-ws-saved-row">
                            <button
                              type="button"
                              role="menuitem"
                              className="trd-ws-saved-pick"
                              data-testid={`trade-custom-template-${tpl.id}`}
                              onClick={() => {
                                onApplyCustomTemplate?.(tpl.id);
                                setTemplateMenuOpen(false);
                              }}
                            >
                              <span>{tpl.name}</span>
                              <span className="trd-ws-sym-hint">
                                {workspaceLabelSummary(tpl.config)}
                              </span>
                            </button>
                            {onDeleteCustomTemplate && (
                              <button
                                type="button"
                                className="trd-ws-mini-icon"
                                data-testid={`trade-delete-template-${tpl.id}`}
                                aria-label={`${t("Delete")} ${tpl.name}`}
                                title={t("Delete")}
                                onClick={() => onDeleteCustomTemplate(tpl.id)}
                              >
                                <Trash2 size={12} aria-hidden="true" />
                              </button>
                            )}
                          </div>
                        ))}
                      </div>
                    )}
                    {onSaveCustomTemplate &&
                      (!saveTplOpen ? (
                        <button
                          type="button"
                          className="trd-ws-item trd-tpl-save-trigger"
                          data-testid="trade-save-template-btn"
                          onClick={() => {
                            setSaveTplDraft(
                              `${t(
                                getTradeTerminalTemplate(
                                  freeform ? terminalTemplate : "compact",
                                ).labelKey,
                              )} Custom`,
                            );
                            setSaveTplOpen(true);
                          }}
                        >
                          <Plus size={12} aria-hidden="true" />
                          <span>{t("Save as template...")}</span>
                        </button>
                      ) : (
                        <form
                          className="trd-ws-inline-form"
                          onSubmit={(e) => {
                            e.preventDefault();
                            if (saveTplDraft.trim()) {
                              onSaveCustomTemplate(saveTplDraft.trim());
                            }
                            setSaveTplDraft("");
                            setSaveTplOpen(false);
                          }}
                        >
                          <input
                            value={saveTplDraft}
                            onChange={(e) => setSaveTplDraft(e.target.value)}
                            maxLength={48}
                            autoFocus
                            data-testid="trade-save-template-input"
                            aria-label={t("Save as template...")}
                          />
                          <button
                            type="submit"
                            className="wt-btn-ghost"
                            data-testid="trade-save-template-submit"
                            aria-label={t("Save")}
                          >
                            <Check size={12} aria-hidden="true" />
                          </button>
                        </form>
                      ))}
                  </>
                )}
              </div>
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
        {workspaceMenu}

        {(onOpenStrategies || onOpenJournal || onOpenDataApis) && (
          <span className="trd-bar-sep" aria-hidden="true" />
        )}

        {onOpenStrategies && (
          <button
            type="button"
            className="f-icon-btn"
            data-testid="trade-open-strategies-btn"
            aria-label={t("Strategies & Indicators")}
            title={t("Strategies & Indicators")}
            onClick={onOpenStrategies}
          >
            <Zap size={14} aria-hidden="true" />
          </button>
        )}

        {onOpenJournal && (
          <button
            type="button"
            className="f-icon-btn"
            data-testid="trade-open-journal-btn"
            aria-label={t("Journal")}
            title={t("Journal")}
            onClick={onOpenJournal}
          >
            <BookOpen size={14} aria-hidden="true" />
          </button>
        )}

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
