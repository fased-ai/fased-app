import { useState } from "react";
import { Plus, RefreshCw } from "../../icons";
import { useUI } from "../../ui-preferences";
import {
  formatCurrencyUSD,
  formatPrice,
  type DeskSnapshot,
} from "../../quantlab-desk";
import {
  venueDisplayName,
  type Instrument,
  type Interval,
  type OrderflowTab,
  type WatchlistItem,
} from "../../market-data";
import {
  orderStatusDisplayName,
  strategyDisplayName,
  tradeSourceDisplayName,
  type SolanaTrigger,
  type TradeBot,
  type TradeSnapshot,
} from "../../trade-engine";
import type {
  VenueAccountPublic,
  VenueOpenOrder,
  VenuePosition,
  WalletBalanceResult,
} from "../../wallets";
import type { CrosshairBus, FasedStreamClient } from "../../stream-store";
import { TokenAvatar } from "../wallets/TokenAvatar";
import { formatUsdValue } from "../wallets/wallet-helpers";
import { BotAgentWidget } from "./BotAgentWidget";
import { OrderflowPane } from "./OrderflowPane";
import { WatchlistPanel } from "./WatchlistPanel";

type DockTab =
  | "positions"
  | "plans"
  | "triggers"
  | "bots"
  | "orderflow"
  | "watchlist"
  | "history";

export function PositionsWidget({
  venue = "hyperliquid",
  symbol = "BTC",
  interval = "15m",
  trade,
  desk,
  bots = [],
  solanaTriggers = [],
  solanaBalance = null,
  selectedVenueAccount = null,
  venuePositions = [],
  venueOrders = [],
  orderflowTab = "dom",
  enabledVenues,
  hlInstruments = [],
  streamClient,
  crosshairBus,
  syncCrosshair = true,
  tradeBusy,
  deskBusy,
  onChangeOrderflowTab,
  onSelectWatchlistItem,
  onEvaluateTrades,
  onCancelTrade,
  onCancelVenueOrder,
  onPickPrice,
  onToggleSolanaTrigger,
  onCancelSolanaTrigger,
  onDeleteSolanaTrigger,
  onApproveTicket,
  onRejectTicket,
  onClosePosition,
  onCloseVenuePosition,
  onReverseVenuePosition,
  onBotAction,
  onDeleteBot,
  onOpenBotComposer,
  onOpenStrategies,
}: {
  venue?: string;
  symbol?: string;
  interval?: Interval;
  trade: TradeSnapshot | null;
  desk: DeskSnapshot | null;
  bots?: TradeBot[];
  solanaTriggers?: SolanaTrigger[];
  solanaBalance?: WalletBalanceResult | null;
  selectedVenueAccount?: VenueAccountPublic | null;
  venuePositions?: VenuePosition[];
  venueOrders?: VenueOpenOrder[];
  orderflowTab?: OrderflowTab;
  enabledVenues?: string[];
  hlInstruments?: Instrument[];
  streamClient?: FasedStreamClient;
  crosshairBus?: CrosshairBus;
  syncCrosshair?: boolean;
  tradeBusy: boolean;
  deskBusy: boolean;
  onChangeOrderflowTab?: (tab: OrderflowTab) => void;
  onSelectWatchlistItem?: (item: WatchlistItem) => void;
  onEvaluateTrades: () => void;
  onCancelTrade: (id: string) => void;
  onCancelVenueOrder?: (
    acctId: string,
    orderId: string,
    symbol: string,
  ) => void;
  onPickPrice?: (price: number, side: "buy" | "sell") => void;
  onToggleSolanaTrigger?: (id: string, nextStatus: "active" | "paused") => void;
  onCancelSolanaTrigger?: (id: string) => void;
  onDeleteSolanaTrigger?: (id: string) => void;
  onApproveTicket: (id: string) => void;
  onRejectTicket: (id: string) => void;
  onClosePosition: (id: string) => void;
  onCloseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onReverseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onBotAction?: (id: string, action: "start" | "pause" | "stop") => void;
  onDeleteBot?: (id: string) => void;
  onOpenBotComposer?: () => void;
  onOpenStrategies?: () => void;
}) {
  const { t } = useUI();
  const [tab, setTab] = useState<DockTab>("positions");
  const [reverseConfirmSym, setReverseConfirmSym] = useState<string | null>(
    null,
  );

  const pendingTickets = (desk?.tickets ?? []).filter(
    (tk) => tk.status === "PENDING_PM",
  );
  const openPositions = (desk?.positions ?? []).filter(
    (p) => p.status === "OPEN",
  );
  const allPlans = trade?.plans ?? [];
  const activePlans = allPlans.filter(
    (p) =>
      p.status === "active" || p.status === "pending" || p.status === "queued",
  );
  const historyPlans = allPlans.filter(
    (p) =>
      p.status !== "active" && p.status !== "pending" && p.status !== "queued",
  );
  const activeTriggers = solanaTriggers.filter(
    (tr) =>
      tr.status === "active" ||
      tr.status === "waiting_entry" ||
      tr.status === "armed_exit" ||
      tr.status === "paused",
  );

  return (
    <div
      className="trade-positions-widget wt-dock"
      data-testid="trade-bottom-dock"
    >
      <div className="wt-dock-top">
        <div className="wt-tabs-underline trd-tabs-flush" role="tablist">
          {(
            [
              {
                id: "positions",
                label: "Positions",
                count:
                  openPositions.length +
                  pendingTickets.length +
                  venuePositions.length,
              },
              {
                id: "plans",
                label: "Orders",
                count: activePlans.length + venueOrders.length,
              },
              {
                id: "triggers",
                label: "Solana",
                count: activeTriggers.length,
              },
              { id: "bots", label: "Bots", count: bots.length },
              { id: "orderflow", label: "Book & Tape" },
              ...(onSelectWatchlistItem
                ? [{ id: "watchlist", label: "Watchlist" } as const]
                : []),
              { id: "history", label: "History", count: historyPlans.length },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={tab === item.id}
              className={tab === item.id ? "is-selected" : ""}
              onClick={() => setTab(item.id)}
            >
              <span>{t(item.label)}</span>
              {"count" in item && item.count > 0 && (
                <span className="f-tab-count mono">{item.count}</span>
              )}
            </button>
          ))}
        </div>

        <div className="trade-desk-actions">
          {tab === "bots" && onOpenBotComposer && (
            <button
              type="button"
              className="icon-button"
              aria-label={t("Add bot")}
              title={t("Add bot")}
              onClick={onOpenBotComposer}
            >
              <Plus size={14} aria-hidden="true" />
            </button>
          )}
          <button
            type="button"
            className="icon-button"
            aria-label={t("Refresh orders")}
            title={t("Refresh orders")}
            disabled={tradeBusy}
            onClick={onEvaluateTrades}
          >
            <RefreshCw size={14} aria-hidden="true" />
          </button>
          {onOpenStrategies && (
            <button
              type="button"
              className="trade-mini-btn"
              onClick={onOpenStrategies}
            >
              {t("Strategies")}
            </button>
          )}
        </div>
      </div>

      {tab === "positions" && (
        <div className="wt-hairline-table">
          {pendingTickets.map((tk) => (
            <div className="wt-hairline-row" key={tk.id}>
              <span>
                <span className="trade-source-pill">{t("Pending review")}</span>{" "}
                {`${tk.symbol} ${t(tk.side === "buy" ? "Buy" : "Sell")} @ ${formatPrice(tk.entryPrice)} · ${t("Risk/Reward")} ${tk.riskReward.toFixed(2)}x`}
              </span>
              <div className="trade-desk-actions">
                <button
                  type="button"
                  className="trade-mini-btn is-selected"
                  disabled={deskBusy}
                  onClick={() => onApproveTicket(tk.id)}
                >
                  {t("Approve")}
                </button>
                <button
                  type="button"
                  className="trade-mini-btn"
                  disabled={deskBusy}
                  onClick={() => onRejectTicket(tk.id)}
                >
                  {t("Reject")}
                </button>
              </div>
            </div>
          ))}
          {openPositions.map((pos) => (
            <div className="wt-hairline-row" key={pos.id}>
              <span className="mono">
                {`${pos.symbol} ${t(pos.side === "buy" ? "Buy" : "Sell")} · ${pos.quantity} @ ${formatPrice(pos.entryPrice)}`}
              </span>
              <div className="trade-desk-actions">
                <span
                  className={pos.unrealizedPnlUsd >= 0 ? "wt-pos" : "wt-neg"}
                >
                  {formatCurrencyUSD(pos.unrealizedPnlUsd)}
                </span>
                <button
                  type="button"
                  className="trade-mini-btn"
                  disabled={deskBusy}
                  onClick={() => onClosePosition(pos.id)}
                >
                  {t("Close")}
                </button>
              </div>
            </div>
          ))}
          {venuePositions.map((vp, idx) => (
            <div
              className="wt-hairline-row"
              key={`vp-${vp.venue}-${vp.symbol}-${idx}`}
            >
              <span className="mono">
                <span className="trade-source-pill">
                  {venueDisplayName(vp.venue)}
                </span>{" "}
                {`${vp.symbol} ${t(vp.side === "long" ? "Buy" : "Sell")} · ${vp.quantity} @ ${formatPrice(vp.entryPrice)}`}
                {(vp.markPrice ?? 0) > 0
                  ? ` · ${t("Mark")} ${formatPrice(vp.markPrice!)}`
                  : ""}
                {(vp.liquidationPrice ?? 0) > 0
                  ? ` · ${t("Liq")} ${formatPrice(vp.liquidationPrice!)}`
                  : ""}
                {vp.leverage ? ` · ${vp.leverage}x` : ""}
                {vp.marginMode
                  ? ` ${vp.marginMode === "isolated" ? t("iso") : t("cross")}`
                  : ""}
              </span>
              <div className="trade-desk-actions">
                <span
                  className={
                    vp.unrealizedPnl >= 0 ? "wt-pos mono" : "wt-neg mono"
                  }
                >
                  {formatCurrencyUSD(vp.unrealizedPnl)}
                </span>
                {onReverseVenuePosition && (
                  <button
                    type="button"
                    className={`trade-mini-btn ${
                      reverseConfirmSym === vp.symbol ? "is-selected" : ""
                    }`}
                    disabled={tradeBusy}
                    onClick={() => {
                      if (reverseConfirmSym === vp.symbol) {
                        setReverseConfirmSym(null);
                        void onReverseVenuePosition(vp);
                      } else {
                        setReverseConfirmSym(vp.symbol);
                      }
                    }}
                  >
                    {reverseConfirmSym === vp.symbol
                      ? t("Confirm")
                      : t("Reverse")}
                  </button>
                )}
                {onCloseVenuePosition && (
                  <button
                    type="button"
                    className="trade-danger-btn"
                    disabled={tradeBusy}
                    onClick={() => {
                      setReverseConfirmSym(null);
                      void onCloseVenuePosition(vp);
                    }}
                  >
                    {t("Close")}
                  </button>
                )}
              </div>
            </div>
          ))}
          {openPositions.length === 0 &&
            pendingTickets.length === 0 &&
            venuePositions.length === 0 && (
              <p className="subtle">{t("No open positions")}</p>
            )}
        </div>
      )}

      {tab === "plans" && (
        <div className="wt-hairline-table">
          {venueOrders.map((vo) => (
            <div className="wt-hairline-row" key={`vo-${vo.orderId}`}>
              <span className="mono">
                <span className="trade-source-pill">
                  {venueDisplayName(vo.venue)}
                </span>{" "}
                {`${vo.symbol} · ${vo.orderType.toUpperCase()} ${t(vo.side === "buy" ? "Buy" : "Sell")} · ${vo.quantity}${vo.price > 0 ? ` @ ${formatPrice(vo.price)}` : ""}`}
              </span>
              {selectedVenueAccount && onCancelVenueOrder && (
                <button
                  type="button"
                  className="trade-mini-btn"
                  disabled={tradeBusy}
                  onClick={() =>
                    onCancelVenueOrder(
                      selectedVenueAccount.id,
                      vo.orderId,
                      vo.symbol,
                    )
                  }
                >
                  {t("Cancel")}
                </button>
              )}
            </div>
          ))}
          {activePlans.map((pl) => (
            <div className="wt-hairline-row" key={pl.id}>
              <span className="mono">
                <span className="trade-source-pill">
                  {t(tradeSourceDisplayName(pl.source || pl.mode || "manual"))}
                </span>{" "}
                {`${venueDisplayName(pl.venue)} ${pl.symbol} · ${t(strategyDisplayName(pl.strategy))} ${t(pl.side === "buy" ? "Buy" : "Sell")} · ${pl.quantity}`}
              </span>
              <button
                type="button"
                className="trade-mini-btn"
                disabled={tradeBusy}
                onClick={() => onCancelTrade(pl.id)}
              >
                {t("Cancel")}
              </button>
            </div>
          ))}
          {activePlans.length === 0 && venueOrders.length === 0 && (
            <p className="subtle">{t("No active orders")}</p>
          )}
        </div>
      )}

      {tab === "triggers" && (
        <div className="wt-hairline-table" data-testid="trade-solana-dock">
          {solanaBalance && (
            <div className="wt-hairline-row">
              <div className="wt-tok-left">
                <TokenAvatar
                  mint="So11111111111111111111111111111111111111112"
                  symbol="SOL"
                  logoUri="/wen/sol-icon.svg"
                  size={20}
                />
                <span className="mono">
                  {`SOL · ${solanaBalance.sol} SOL${solanaBalance.solValueUsd ? ` (${formatUsdValue(solanaBalance.solValueUsd)})` : ""}`}
                </span>
              </div>
              {solanaBalance.totalUsd ? (
                <span className="mono subtle">
                  {`${t("Wallet")}: ${formatUsdValue(solanaBalance.totalUsd)}`}
                </span>
              ) : null}
            </div>
          )}
          {(solanaBalance?.tokens ?? []).slice(0, 8).map((tok) => (
            <div className="wt-hairline-row" key={`bal-${tok.mint}`}>
              <div className="wt-tok-left">
                <TokenAvatar
                  mint={tok.mint}
                  symbol={tok.symbol || tok.mint.slice(0, 4)}
                  logoUri={tok.logoUri}
                  size={20}
                />
                <span className="mono">
                  {`${tok.symbol || tok.mint.slice(0, 6)} · ${tok.amountHuman}`}
                </span>
              </div>
              {tok.valueUsd ? (
                <span className="mono subtle">
                  {formatUsdValue(tok.valueUsd)}
                </span>
              ) : null}
            </div>
          ))}
          {solanaTriggers.map((tr) => {
            const isOpen =
              tr.status === "active" ||
              tr.status === "waiting_entry" ||
              tr.status === "armed_exit" ||
              tr.status === "paused";
            const summary =
              tr.kind === "limit"
                ? tr.targetMode === "market_cap_usd"
                  ? `MCap ${tr.direction === "above" ? "≥" : "≤"} ${formatCurrencyUSD(tr.targetMarketCapUsd || 0)}`
                  : `${tr.direction === "above" ? "≥" : "≤"} ${formatPrice(tr.targetPriceUsd || 0)}`
                : tr.kind === "trailing_stop"
                  ? `Trail ${((tr.trailBps || 0) / 100).toFixed(1)}%${tr.peakPriceUsd ? ` (Peak ${formatPrice(tr.peakPriceUsd)})` : ""}`
                  : tr.kind === "oco" || tr.kind === "otoco"
                    ? `TP ${formatPrice(tr.takeProfitPriceUsd || 0)} / SL ${formatPrice(tr.stopLossPriceUsd || 0)}`
                    : `DCA ${tr.executedSlices || 0}/${tr.totalSlices || 0}`;
            return (
              <div className="wt-hairline-row" key={tr.id}>
                <span className="mono">
                  <span className="trade-source-pill">
                    {tr.engine === "onchain_jupiter_v1"
                      ? t("On-Chain")
                      : t("Local")}
                  </span>{" "}
                  {`${tr.kind.toUpperCase()} · ${tr.amountHuman} ${tr.inputSymbol} → ${tr.outputSymbol} · ${summary}`}
                </span>
                <div className="trade-desk-actions">
                  <span className="mono subtle">{tr.status}</span>
                  {isOpen &&
                    tr.engine === "local_sovereign" &&
                    onToggleSolanaTrigger && (
                      <button
                        type="button"
                        className="trade-mini-btn"
                        disabled={tradeBusy}
                        onClick={() =>
                          onToggleSolanaTrigger(
                            tr.id,
                            tr.status === "paused" ? "active" : "paused",
                          )
                        }
                      >
                        {tr.status === "paused" ? t("Resume") : t("Pause")}
                      </button>
                    )}
                  {isOpen && onCancelSolanaTrigger && (
                    <button
                      type="button"
                      className="trade-mini-btn"
                      disabled={tradeBusy}
                      onClick={() => onCancelSolanaTrigger(tr.id)}
                    >
                      {t("Cancel")}
                    </button>
                  )}
                  {!isOpen && onDeleteSolanaTrigger && (
                    <button
                      type="button"
                      className="trade-mini-btn"
                      disabled={tradeBusy}
                      onClick={() => onDeleteSolanaTrigger(tr.id)}
                    >
                      {t("Remove")}
                    </button>
                  )}
                </div>
              </div>
            );
          })}
          {solanaTriggers.length === 0 && !solanaBalance && (
            <p className="subtle">
              {t("Select a Solana wallet to view holdings and triggers")}
            </p>
          )}
        </div>
      )}

      {tab === "bots" && (
        <BotAgentWidget
          venue={venue}
          symbol={symbol}
          interval={interval}
          scripts={[]}
          bots={bots}
          busy={tradeBusy}
          compactComposer={false}
          onBotAction={onBotAction}
          onDeleteBot={onDeleteBot}
          onOpenBotComposer={onOpenBotComposer}
        />
      )}

      {tab === "orderflow" && (
        <OrderflowPane
          venue={venue}
          symbol={symbol}
          interval={interval}
          tab={orderflowTab}
          streamClient={streamClient}
          crosshairBus={crosshairBus}
          syncCrosshair={syncCrosshair}
          onChangeTab={(nextTab) => onChangeOrderflowTab?.(nextTab)}
          onPickPrice={onPickPrice}
        />
      )}

      {tab === "watchlist" && onSelectWatchlistItem && (
        <WatchlistPanel
          activeVenue={venue}
          activeSymbol={symbol}
          enabledVenues={enabledVenues}
          hlInstruments={hlInstruments}
          onSelectItem={onSelectWatchlistItem}
        />
      )}

      {tab === "history" && (
        <div className="wt-hairline-table">
          {historyPlans.slice(0, 20).map((pl) => (
            <div className="wt-hairline-row" key={pl.id}>
              <span className="mono">
                {`${venueDisplayName(pl.venue)} ${pl.symbol} · ${t(strategyDisplayName(pl.strategy))} ${t(pl.side === "buy" ? "Buy" : "Sell")} · ${pl.quantity}`}
              </span>
              <span
                className={`mono ${pl.status === "filled" ? "wt-pos" : "subtle"}`}
              >
                {t(orderStatusDisplayName(pl.status))}
              </span>
            </div>
          ))}
          {historyPlans.length === 0 && <p className="subtle">{t("None")}</p>}
        </div>
      )}
    </div>
  );
}
