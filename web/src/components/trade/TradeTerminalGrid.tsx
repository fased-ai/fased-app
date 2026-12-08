import { useEffect, useRef, useState } from "react";
import { CandlestickChart, ChevronDown } from "../../icons";
import {
  symbolOverlayKey,
  venueDisplayName,
  type ChartDrawing,
  type ChartTileConfig,
  type CustomFeedSummary,
  type Instrument,
  type OrderflowTab,
  type PaperOrderPreview,
  type TradeWorkspaceConfig,
  type WatchlistItem,
} from "../../market-data";
import type { IntelEvent } from "../../news";
import {
  formatCurrencyUSD,
  type DeskSnapshot,
  type LabScript,
} from "../../quantlab-desk";
import type { CrosshairBus, FasedStreamClient } from "../../stream-store";
import type {
  CreateSolanaTriggerRequest,
  SolanaTrigger,
  TradeAccountOption,
  TradeBot,
  TradeOrderRequest,
  TradeSnapshot,
} from "../../trade-engine";
import {
  BASE58_MINT_RE,
  type JupiterSwapQuoteRequest,
  type JupiterSwapQuoteResponse,
  type VenueAccountPublic,
  type VenueOpenOrder,
  type VenuePosition,
  type WalletBalanceResult,
} from "../../wallets";
import { shortAddress } from "../wallets/wallet-helpers";
import { BotAgentWidget } from "./BotAgentWidget";
import { ChartTile } from "./ChartTile";
import type { ChartLineModifyRequest } from "./FasedChartAdapter";
import { MarketPickerPopover } from "./MarketPickerPopover";
import { OrderExecutionWidget } from "./OrderExecutionWidget";
import { PositionsWidget } from "./PositionsWidget";
import { WatchlistPanel } from "./WatchlistPanel";

export type ComposerTab = "manual" | "semi_auto" | "bot";

export function TradeTerminalGrid({
  t,
  config,
  activeTile,
  visibleTiles,
  enabledExchanges,
  venueChoices,
  hlInstruments = [],
  activeInstrument = null,
  customFeeds = [],
  activeByokProviders = [],
  activeSolanaWalletId = "all",
  swapMarkerRefreshNonce = 0,
  refreshNonce = 0,
  qtyInputRef,
  isZeroState,
  feedsChecking,
  streamClient,
  crosshairBus,
  labScripts,
  desk,
  openDeskPositions,
  trade,
  accounts,
  bots,
  solanaTriggers,
  solanaBalance,
  selectedAccountId,
  selectedVenueAccount,
  venueAccounts = [],
  venuePositions,
  venueOrders,
  activeOrdersCount,
  intelEvents,
  showEvents,
  initialSolanaMint,
  prefillPrice,
  prefillSide,
  composerTab,
  tradeBusy,
  deskBusy,
  tradeError,
  tradeNotice,
  agentProfiles,
  onSelectActiveTile,
  onUpdateTile,
  onAddDrawing,
  onUpdateDrawing,
  onApplyModifyLine,
  onAddPaperOrder,
  onClearOverlays,
  onLoadWatchlistItem,
  onOpenNewsEvent,
  onCreateTaskFromEvent,
  onOpenDataSettings,
  onChangeOrderflowTab,
  onEvaluateTrades,
  onCancelTrade,
  onCancelVenueOrder,
  onCloseVenuePosition,
  onReverseVenuePosition,
  onPickPrice,
  onQuickSide,
  onSelectSolanaChartToken,
  onToggleSolanaTrigger,
  onCancelSolanaTrigger,
  onDeleteSolanaTrigger,
  onApproveTicket,
  onRejectTicket,
  onClosePosition,
  onBotAction,
  onDeleteBot,
  onChangeComposerTab,
  onOpenStrategies,
  onCreateBot,
  onAccountChange,
  onManageWallets,
  onClearJupiterQuote,
  onSubmitTrade,
  onQuoteJupiterSwap,
  onExecuteJupiterSwap,
  onCreateSolanaTrigger,
  onUpdateHyperliquidLeverage,
}: {
  t: (key: string) => string;
  config: TradeWorkspaceConfig;
  activeTile: ChartTileConfig | undefined;
  visibleTiles: ChartTileConfig[];
  enabledExchanges: string[] | null;
  venueChoices: string[];
  hlInstruments?: Instrument[];
  activeInstrument?: Instrument | null;
  customFeeds?: CustomFeedSummary[];
  activeByokProviders?: ("birdeye" | "coingecko_pro" | "mobula")[];
  activeSolanaWalletId?: string;
  swapMarkerRefreshNonce?: number;
  refreshNonce?: number;
  qtyInputRef?: React.RefObject<HTMLInputElement | null>;
  isZeroState: boolean;
  feedsChecking: boolean;
  streamClient?: FasedStreamClient;
  crosshairBus?: CrosshairBus;
  labScripts: LabScript[];
  desk: DeskSnapshot | null;
  openDeskPositions: DeskSnapshot["positions"];
  trade: TradeSnapshot | null;
  accounts: TradeAccountOption[];
  bots: TradeBot[];
  solanaTriggers: SolanaTrigger[];
  solanaBalance: WalletBalanceResult | null;
  selectedAccountId: string;
  selectedVenueAccount: VenueAccountPublic | null | undefined;
  venueAccounts?: VenueAccountPublic[];
  venuePositions: VenuePosition[];
  venueOrders: VenueOpenOrder[];
  activeOrdersCount: number;
  intelEvents: IntelEvent[];
  showEvents: boolean;
  initialSolanaMint: string;
  prefillPrice: { price: number; side?: "buy" | "sell"; nonce: number } | null;
  prefillSide: { side: "buy" | "sell"; nonce: number } | null;
  composerTab: ComposerTab;
  tradeBusy: boolean;
  deskBusy: boolean;
  tradeError: string;
  tradeNotice: string;
  agentProfiles: { id: string; name: string }[];
  onSelectActiveTile: (tileId: string) => void;
  onUpdateTile: (next: ChartTileConfig) => void;
  onAddDrawing: (tile: ChartTileConfig, d: ChartDrawing) => void;
  onUpdateDrawing?: (
    tile: ChartTileConfig,
    drawingId: string,
    newPrice: number,
  ) => void;
  onApplyModifyLine?: (req: ChartLineModifyRequest) => Promise<void> | void;
  onAddPaperOrder: (tile: ChartTileConfig, o: PaperOrderPreview) => void;
  onClearOverlays: (tile: ChartTileConfig) => void;
  onLoadWatchlistItem: (item: WatchlistItem) => void;
  onOpenNewsEvent: (eventId: string) => void;
  onCreateTaskFromEvent: (ev: IntelEvent) => void;
  onOpenDataSettings: () => void;
  onChangeOrderflowTab: (tab: OrderflowTab) => void;
  onEvaluateTrades: () => void;
  onCancelTrade: (plId: string) => void;
  onCancelVenueOrder: (acctId: string, ordId: string, sym: string) => void;
  onCloseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onReverseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onPickPrice: (price: number, side?: "buy" | "sell") => void;
  onQuickSide?: (side: "buy" | "sell", price?: number) => void;
  onSelectSolanaChartToken?: (mint: string, symbol?: string) => void;
  onToggleSolanaTrigger: (id: string, status: "active" | "paused") => void;
  onCancelSolanaTrigger: (id: string) => void;
  onDeleteSolanaTrigger: (id: string) => void;
  onApproveTicket: (tkId: string) => void;
  onRejectTicket: (tkId: string) => void;
  onClosePosition: (posId: string) => void;
  onBotAction: (id: string, action: "start" | "pause" | "stop") => void;
  onDeleteBot: (id: string) => void;
  onChangeComposerTab: (tab: ComposerTab) => void;
  onOpenStrategies: () => void;
  onCreateBot: (req: {
    name: string;
    kind: "fasedscript" | "ai_agent";
    accountId: string;
    venue: string;
    symbol: string;
    interval: string;
    scriptId?: string;
    agentId?: string;
    maxNotionalUsd: number;
  }) => void;
  onAccountChange: (nextId: string) => void;
  onManageWallets: () => void;
  onClearJupiterQuote: () => void;
  onSubmitTrade: (req: TradeOrderRequest) => void;
  onQuoteJupiterSwap: (
    req: JupiterSwapQuoteRequest,
  ) => Promise<JupiterSwapQuoteResponse | null>;
  onExecuteJupiterSwap: (req: JupiterSwapQuoteRequest) => void;
  onCreateSolanaTrigger: (req: CreateSolanaTriggerRequest) => Promise<void>;
  onUpdateHyperliquidLeverage?: (req: {
    symbol: string;
    leverage: number;
    marginMode: "isolated" | "cross";
  }) => Promise<void>;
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

  return (
    <div className="trd-grid">
      <aside className="trd-rail">
        {activeTile && (
          <div className="trd-rail-card">
            <div className="trade-tile-menu-anchor" ref={marketPickerRef}>
              <button
                type="button"
                className="wt-market-trigger"
                aria-expanded={marketPickerOpen}
                onClick={() => setMarketPickerOpen((o) => !o)}
              >
                <span className="wt-dot-ok" aria-hidden="true" />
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
                <ChevronDown size={13} aria-hidden="true" />
              </button>
              {marketPickerOpen && (
                <MarketPickerPopover
                  venues={venueChoices}
                  activeVenue={activeTile.venue}
                  activeSymbol={activeTile.symbol}
                  hlInstruments={hlInstruments}
                  solanaBalance={solanaBalance}
                  customFeeds={customFeeds}
                  onSelect={(sel) => {
                    onUpdateTile({
                      ...activeTile,
                      venue: sel.venue,
                      symbol: sel.symbol,
                      coinId: sel.coinId,
                      label: sel.label,
                      pool: undefined,
                      ...(sel.venue !== "solana"
                        ? { priceMode: undefined }
                        : {}),
                    });
                  }}
                  onClose={() => setMarketPickerOpen(false)}
                />
              )}
            </div>

            <div className="trd-account-kpis">
              <div className="trd-account-row">
                <span>{t("Equity")}</span>
                <strong className="mono">
                  {selectedVenueAccount
                    ? formatCurrencyUSD(
                        selectedVenueAccount.accountValueUsd || 0,
                      )
                    : desk
                      ? formatCurrencyUSD(desk.account.equityUsd)
                      : "—"}
                </strong>
              </div>
              <div className="trd-account-row">
                <span>{t("Open positions")}</span>
                <strong className="mono">
                  {selectedVenueAccount
                    ? venuePositions.length
                    : openDeskPositions.length}
                </strong>
              </div>
              <div className="trd-account-row">
                <span>{t("Orders")}</span>
                <strong className="mono">
                  {selectedVenueAccount
                    ? venueOrders.length + activeOrdersCount
                    : activeOrdersCount}
                </strong>
              </div>
            </div>
          </div>
        )}

        <div className="trd-rail-card trd-watchlist-wrap">
          <WatchlistPanel
            activeVenue={activeTile?.venue ?? "hyperliquid"}
            activeSymbol={activeTile?.symbol ?? "BTC"}
            enabledVenues={enabledExchanges ?? undefined}
            hlInstruments={hlInstruments}
            onSelectItem={onLoadWatchlistItem}
          />
        </div>
      </aside>

      <div className="trd-center">
        {isZeroState ? (
          <div className="trd-zero-state" data-testid="trade-zero-feeds">
            <CandlestickChart size={28} aria-hidden="true" />
            <h2>{t("No market data feeds enabled")}</h2>
            <button
              type="button"
              className="wt-btn-rose trd-zero-cta"
              onClick={onOpenDataSettings}
            >
              {t("Enable Data Feeds in Settings")}
            </button>
          </div>
        ) : feedsChecking ? (
          <div className="trd-zero-state">
            <span className="subtle">{t("Loading")}</span>
          </div>
        ) : (
          <div
            className={`trade-grid layout-${config.layout}`}
            data-testid="trade-chart-grid"
          >
            {visibleTiles.map((tile) => {
              const ovKey = symbolOverlayKey(tile.venue, tile.symbol);
              const tileDrawings =
                config.drawingsBySymbol?.[ovKey] ?? tile.drawings;
              const tileOrders =
                config.paperOrdersBySymbol?.[ovKey] ?? tile.paperOrders;
              return (
                <ChartTile
                  key={tile.id}
                  tile={tile}
                  active={tile.id === activeTile?.id}
                  enabledVenues={enabledExchanges ?? undefined}
                  hlInstruments={hlInstruments}
                  solanaBalance={solanaBalance}
                  customFeeds={customFeeds}
                  activeByokProviders={activeByokProviders}
                  activeSolanaWalletId={activeSolanaWalletId}
                  drawings={tileDrawings}
                  paperOrders={tileOrders}
                  streamClient={streamClient}
                  crosshairBus={crosshairBus}
                  syncCrosshair={config.syncCrosshair}
                  labScripts={labScripts}
                  deskPositions={openDeskPositions}
                  tradePlans={trade?.plans ?? []}
                  venuePositions={venuePositions}
                  venueOrders={venueOrders}
                  solanaTriggers={solanaTriggers}
                  intelEvents={intelEvents}
                  showEvents={showEvents}
                  swapMarkerRefreshNonce={swapMarkerRefreshNonce}
                  refreshNonce={refreshNonce}
                  onSelect={() => onSelectActiveTile(tile.id)}
                  onChangeTile={onUpdateTile}
                  onAddDrawing={(d) => onAddDrawing(tile, d)}
                  onUpdateDrawing={(dId, newPrice) =>
                    onUpdateDrawing?.(tile, dId, newPrice)
                  }
                  onApplyModifyLine={onApplyModifyLine}
                  onAddPaperOrder={(o) => onAddPaperOrder(tile, o)}
                  onPickPrice={(p) => onPickPrice(p)}
                  onQuickSide={onQuickSide}
                  onCloseVenuePosition={onCloseVenuePosition}
                  onReverseVenuePosition={onReverseVenuePosition}
                  onCloseDeskPosition={onClosePosition}
                  onClearOverlays={() => onClearOverlays(tile)}
                  onOpenNewsEvent={onOpenNewsEvent}
                  onCreateTaskFromEvent={onCreateTaskFromEvent}
                />
              );
            })}
          </div>
        )}

        <div className="trd-dock-card">
          <PositionsWidget
            venue={activeTile?.venue}
            symbol={activeTile?.symbol}
            interval={activeTile?.interval}
            trade={trade}
            desk={desk}
            bots={bots}
            solanaTriggers={solanaTriggers}
            solanaBalance={solanaBalance}
            selectedVenueAccount={selectedVenueAccount ?? undefined}
            venuePositions={venuePositions}
            venueOrders={venueOrders}
            orderflowTab={config.orderflowTab}
            streamClient={streamClient}
            crosshairBus={crosshairBus}
            syncCrosshair={config.syncCrosshair}
            tradeBusy={tradeBusy}
            deskBusy={deskBusy}
            onChangeOrderflowTab={onChangeOrderflowTab}
            onEvaluateTrades={onEvaluateTrades}
            onCancelTrade={onCancelTrade}
            onCancelVenueOrder={onCancelVenueOrder}
            onPickPrice={onPickPrice}
            onToggleSolanaTrigger={onToggleSolanaTrigger}
            onCancelSolanaTrigger={onCancelSolanaTrigger}
            onDeleteSolanaTrigger={onDeleteSolanaTrigger}
            onApproveTicket={onApproveTicket}
            onRejectTicket={onRejectTicket}
            onClosePosition={onClosePosition}
            onCloseVenuePosition={onCloseVenuePosition}
            onReverseVenuePosition={onReverseVenuePosition}
            onBotAction={onBotAction}
            onDeleteBot={onDeleteBot}
            onOpenBotComposer={() => onChangeComposerTab("bot")}
            onOpenStrategies={onOpenStrategies}
          />
        </div>
      </div>

      <aside className="trd-composer">
        {activeTile && (
          <div className="trd-composer-shell">
            <div className="trd-composer-tabs">
              <div className="wt-tabs-underline trd-tabs-flush" role="tablist">
                {(
                  [
                    { id: "manual", label: "Manual" },
                    { id: "semi_auto", label: "Semi-Auto" },
                    { id: "bot", label: "Bot" },
                  ] as const
                ).map((tab) => (
                  <button
                    key={tab.id}
                    type="button"
                    role="tab"
                    aria-selected={composerTab === tab.id}
                    className={composerTab === tab.id ? "is-selected" : ""}
                    onClick={() => onChangeComposerTab(tab.id)}
                  >
                    {t(tab.label)}
                  </button>
                ))}
              </div>
            </div>

            {composerTab === "bot" ? (
              <BotAgentWidget
                venue={activeTile.venue}
                symbol={activeTile.symbol}
                interval={activeTile.interval}
                scripts={labScripts}
                bots={bots}
                accounts={accounts}
                agentProfiles={agentProfiles}
                busy={tradeBusy}
                compactComposer={true}
                onCreateBot={onCreateBot}
              />
            ) : (
              <OrderExecutionWidget
                venue={activeTile.venue}
                symbol={activeTile.symbol}
                interval={activeTile.interval}
                activeInstrument={activeInstrument}
                trade={trade}
                accounts={accounts}
                selectedAccountId={selectedAccountId}
                selectedVenueAccount={selectedVenueAccount ?? undefined}
                venueAccounts={venueAccounts}
                solanaBalance={solanaBalance}
                initialSolanaMint={initialSolanaMint}
                prefillPrice={prefillPrice}
                prefillSide={prefillSide}
                qtyInputRef={qtyInputRef}
                onAccountChange={onAccountChange}
                onManageWallets={onManageWallets}
                onSelectSolanaChartToken={onSelectSolanaChartToken}
                busy={tradeBusy}
                error={tradeError}
                notice={tradeNotice}
                initialMode={composerTab}
                onClearJupiterQuote={onClearJupiterQuote}
                onSubmitTrade={onSubmitTrade}
                onQuoteJupiterSwap={onQuoteJupiterSwap}
                onExecuteJupiterSwap={onExecuteJupiterSwap}
                onCreateSolanaTrigger={onCreateSolanaTrigger}
                onUpdateHyperliquidLeverage={onUpdateHyperliquidLeverage}
              />
            )}
          </div>
        )}
      </aside>
    </div>
  );
}
