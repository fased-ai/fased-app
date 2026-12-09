import { useState } from "react";
import { Plus, RefreshCw } from "../../icons";
import { useUI } from "../../ui-preferences";
import { formatCurrencyUSD, formatPrice } from "../../quantlab-desk";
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
  type TradePaperPosition,
  type TradeSnapshot,
} from "../../trade-engine";
import type {
  HyperliquidSpotBalance,
  VenueAccountPublic,
  VenueOpenOrder,
  VenuePosition,
  WalletBalanceResult,
  WalletSolanaPnLResponse,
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
  paperPositions = [],
  bots = [],
  solanaTriggers = [],
  solanaBalance = null,
  solanaPnL = null,
  selectedVenueAccount = null,
  venuePositions = [],
  venueOrders = [],
  spotBalances = [],
  orderflowTab = "dom",
  enabledVenues,
  hlNetwork = "mainnet",
  hlInstruments = [],
  streamClient,
  crosshairBus,
  syncCrosshair = true,
  tradeBusy,
  onChangeOrderflowTab,
  onSelectWatchlistItem,
  onEvaluateTrades,
  onCancelTrade,
  onCancelVenueOrder,
  onCancelAllVenueOrders,
  onUpdateIsolatedMargin,
  onScheduleHyperliquidCancel,
  onPickPrice,
  onToggleSolanaTrigger,
  onCancelSolanaTrigger,
  onDeleteSolanaTrigger,
  onQuickSellSolanaToken,
  onSelectSolanaChartToken,
  onClosePaperPosition,
  onReversePaperPosition,
  onCloseVenuePosition,
  onReverseVenuePosition,
  onBotAction,
  onDeleteBot,
  onOpenBotComposer,
}: {
  venue?: string;
  symbol?: string;
  interval?: Interval;
  trade: TradeSnapshot | null;
  paperPositions?: TradePaperPosition[];
  bots?: TradeBot[];
  solanaTriggers?: SolanaTrigger[];
  solanaBalance?: WalletBalanceResult | null;
  solanaPnL?: WalletSolanaPnLResponse | null;
  selectedVenueAccount?: VenueAccountPublic | null;
  venuePositions?: VenuePosition[];
  venueOrders?: VenueOpenOrder[];
  spotBalances?: HyperliquidSpotBalance[];
  orderflowTab?: OrderflowTab;
  enabledVenues?: string[];
  hlNetwork?: "mainnet" | "testnet";
  hlInstruments?: Instrument[];
  streamClient?: FasedStreamClient;
  crosshairBus?: CrosshairBus;
  syncCrosshair?: boolean;
  tradeBusy: boolean;
  onChangeOrderflowTab?: (tab: OrderflowTab) => void;
  onSelectWatchlistItem?: (item: WatchlistItem) => void;
  onEvaluateTrades: () => void;
  onCancelTrade: (id: string) => void;
  onCancelVenueOrder?: (
    acctId: string,
    orderId: string,
    symbol: string,
  ) => void;
  onCancelAllVenueOrders?: () => Promise<void> | void;
  onUpdateIsolatedMargin?: (
    pos: VenuePosition,
    deltaUsd: number,
  ) => Promise<void> | void;
  onScheduleHyperliquidCancel?: (delaySec: number) => Promise<void> | void;
  onPickPrice?: (price: number, side: "buy" | "sell") => void;
  onToggleSolanaTrigger?: (id: string, nextStatus: "active" | "paused") => void;
  onCancelSolanaTrigger?: (id: string) => void;
  onDeleteSolanaTrigger?: (id: string) => void;
  onQuickSellSolanaToken?: (mint: string, pct: number) => void;
  onSelectSolanaChartToken?: (mint: string, symbol?: string) => void;
  onClosePaperPosition?: (id: string, quantity?: number) => void;
  onReversePaperPosition?: (id: string) => void;
  onCloseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onReverseVenuePosition?: (pos: VenuePosition) => Promise<void> | void;
  onBotAction?: (id: string, action: "start" | "pause" | "stop") => void;
  onDeleteBot?: (id: string) => void;
  onOpenBotComposer?: () => void;
}) {
  const { t } = useUI();
  const [tab, setTab] = useState<DockTab>("positions");
  const [reverseConfirmSym, setReverseConfirmSym] = useState<string | null>(
    null,
  );
  const [marginEditSym, setMarginEditSym] = useState<string | null>(null);
  const [marginDeltaInput, setMarginDeltaInput] = useState("25");
  const [dmsActive, setDmsActive] = useState(false);

  const openPositions = paperPositions.filter(
    (p) => p.status === "open" && p.quantity > 0,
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
                count: openPositions.length + venuePositions.length,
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
          {selectedVenueAccount?.accountType === "hyperliquid_api" &&
            onScheduleHyperliquidCancel && (
              <button
                type="button"
                className={`trade-mini-btn ${dmsActive ? "is-selected" : ""}`}
                data-testid="trade-hl-dms-btn"
                disabled={tradeBusy}
                onClick={() => {
                  const next = !dmsActive;
                  setDmsActive(next);
                  void onScheduleHyperliquidCancel(next ? 300 : 0);
                }}
              >
                {dmsActive ? t("Clear DMS") : t("DMS 5m")}
              </button>
            )}
          {tab === "plans" &&
            venueOrders.length > 0 &&
            onCancelAllVenueOrders && (
              <button
                type="button"
                className="trade-danger-btn"
                data-testid="trade-cancel-all-orders-btn"
                disabled={tradeBusy}
                onClick={() => void onCancelAllVenueOrders()}
              >
                {t("Cancel All")}
              </button>
            )}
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
        </div>
      </div>

      {tab === "positions" && (
        <div className="wt-hairline-table">
          {openPositions.map((pos) => (
            <div className="wt-hairline-row" key={pos.id}>
              <span className="mono">
                <span className="trade-source-pill">{t("Paper")}</span>{" "}
                <span className="trade-source-pill">
                  {venueDisplayName(pos.venue)}
                </span>{" "}
                {`${pos.symbol} ${t(pos.side === "buy" ? "Buy" : "Sell")} · ${pos.quantity} @ ${formatPrice(pos.entryPrice)}`}
                {pos.markPrice > 0
                  ? ` · ${t("Mark")} ${formatPrice(pos.markPrice)}`
                  : ""}
                {pos.liquidationPrice > 0
                  ? ` · ${t("Liq")} ${formatPrice(pos.liquidationPrice)}`
                  : ""}
                {pos.leverage > 1 ? ` · ${pos.leverage}x` : ""}
                {pos.marginMode
                  ? ` ${pos.marginMode === "isolated" ? t("iso") : t("cross")}`
                  : ""}
              </span>
              <div className="trade-desk-actions">
                <span
                  className={
                    pos.unrealizedPnlUsd >= 0 ? "wt-pos mono" : "wt-neg mono"
                  }
                >
                  {formatCurrencyUSD(pos.unrealizedPnlUsd)}
                </span>
                {onReversePaperPosition && (
                  <button
                    type="button"
                    className={`trade-mini-btn ${reverseConfirmSym === pos.id ? "is-selected" : ""}`}
                    disabled={tradeBusy}
                    onClick={() => {
                      if (reverseConfirmSym === pos.id) {
                        setReverseConfirmSym(null);
                        onReversePaperPosition(pos.id);
                      } else {
                        setReverseConfirmSym(pos.id);
                      }
                    }}
                  >
                    {reverseConfirmSym === pos.id ? t("Confirm") : t("Reverse")}
                  </button>
                )}
                {onClosePaperPosition && (
                  <button
                    type="button"
                    className="trade-danger-btn"
                    disabled={tradeBusy}
                    onClick={() => {
                      setReverseConfirmSym(null);
                      onClosePaperPosition(pos.id);
                    }}
                  >
                    {t("Close")}
                  </button>
                )}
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
                {vp.marginMode === "isolated" && onUpdateIsolatedMargin && (
                  <>
                    <button
                      type="button"
                      className={`trade-mini-btn ${marginEditSym === vp.symbol ? "is-selected" : ""}`}
                      data-testid={`trade-iso-margin-btn-${vp.symbol}`}
                      disabled={tradeBusy}
                      onClick={() =>
                        setMarginEditSym((cur) =>
                          cur === vp.symbol ? null : vp.symbol,
                        )
                      }
                    >
                      ± Margin
                    </button>
                    {marginEditSym === vp.symbol && (
                      <span className="wt-chip-group">
                        <input
                          type="number"
                          min="1"
                          step="5"
                          style={{ width: 64 }}
                          aria-label={t("Margin delta USD")}
                          value={marginDeltaInput}
                          onChange={(e) => setMarginDeltaInput(e.target.value)}
                        />
                        <button
                          type="button"
                          className="trade-mini-btn"
                          disabled={tradeBusy}
                          onClick={() => {
                            const d = Math.abs(Number(marginDeltaInput) || 0);
                            if (d > 0) {
                              void onUpdateIsolatedMargin(vp, d);
                              setMarginEditSym(null);
                            }
                          }}
                        >
                          +
                        </button>
                        <button
                          type="button"
                          className="trade-mini-btn"
                          disabled={tradeBusy}
                          onClick={() => {
                            const d = Math.abs(Number(marginDeltaInput) || 0);
                            if (d > 0) {
                              void onUpdateIsolatedMargin(vp, -d);
                              setMarginEditSym(null);
                            }
                          }}
                        >
                          -
                        </button>
                      </span>
                    )}
                  </>
                )}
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
            venuePositions.length === 0 &&
            spotBalances.length === 0 && (
              <p className="subtle">{t("No open positions")}</p>
            )}
          {spotBalances.length > 0 &&
            spotBalances.map((sb) => (
              <div
                className="wt-hairline-row"
                key={`hl-spot-${sb.coin}`}
                data-testid={`hl-spot-balance-${sb.coin}`}
              >
                <span className="mono">
                  <span className="trade-source-pill">{t("Spot")}</span>{" "}
                  {`${sb.coin} · ${sb.total}`}
                  {Number(sb.hold || "0") > 0
                    ? ` (${t("Hold")} ${sb.hold})`
                    : ""}
                </span>
              </div>
            ))}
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
                {vo.timeInForce ? ` · ${vo.timeInForce}` : ""}
                {vo.reduceOnly ? ` · ${t("RO")}` : ""}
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
          {solanaBalance &&
            (() => {
              const solMint = "So11111111111111111111111111111111111111112";
              const solPnl = solanaPnL?.byMint?.[solMint];
              return (
                <div className="wt-hairline-row">
                  <div className="wt-tok-left">
                    <TokenAvatar
                      mint={solMint}
                      symbol="SOL"
                      logoUri="/wen/sol-icon.svg"
                      size={20}
                    />
                    <span className="mono">
                      {`SOL · ${solanaBalance.sol} SOL${solanaBalance.solValueUsd ? ` (${formatUsdValue(solanaBalance.solValueUsd)})` : ""}`}
                    </span>
                  </div>
                  <div className="trade-desk-actions mono">
                    {solPnl && solPnl.avgEntryUsd > 0 && (
                      <span
                        className="subtle"
                        data-testid={`sol-pnl-${solMint}`}
                      >
                        {`Avg ${formatPrice(solPnl.avgEntryUsd)} · uPnL ${solPnl.unrealizedPnlUsd >= 0 ? "+" : "-"}$${Math.abs(solPnl.unrealizedPnlUsd).toFixed(2)} (${solPnl.unrealizedPnlPct >= 0 ? "+" : ""}${solPnl.unrealizedPnlPct.toFixed(1)}%)`}
                      </span>
                    )}
                    {solanaBalance.totalUsd ? (
                      <span className="subtle">
                        {`${t("Wallet")}: ${formatUsdValue(solanaBalance.totalUsd)}`}
                      </span>
                    ) : null}
                  </div>
                </div>
              );
            })()}
          {(solanaBalance?.tokens ?? []).map((tok) => {
            const pnlRow = solanaPnL?.byMint?.[tok.mint];
            const sellable = Number(tok.amountHuman || "0") > 0;
            return (
              <div
                className="wt-hairline-row"
                key={`bal-${tok.mint}`}
                data-testid={`sol-holding-row-${tok.mint}`}
              >
                <div className="wt-tok-left">
                  <TokenAvatar
                    mint={tok.mint}
                    symbol={tok.symbol || tok.mint.slice(0, 4)}
                    logoUri={tok.logoUri}
                    size={20}
                  />
                  {onSelectSolanaChartToken ? (
                    <button
                      type="button"
                      className="trd-link-btn mono"
                      onClick={() =>
                        onSelectSolanaChartToken(tok.mint, tok.symbol)
                      }
                    >
                      {`${tok.symbol || tok.mint.slice(0, 6)} · ${tok.amountHuman}`}
                    </button>
                  ) : (
                    <span className="mono">
                      {`${tok.symbol || tok.mint.slice(0, 6)} · ${tok.amountHuman}`}
                    </span>
                  )}
                  {tok.valueUsd ? (
                    <span className="mono subtle">
                      {formatUsdValue(tok.valueUsd)}
                    </span>
                  ) : null}
                </div>
                <div className="trade-desk-actions mono">
                  {pnlRow && pnlRow.avgEntryUsd > 0 ? (
                    <span
                      className={
                        pnlRow.unrealizedPnlUsd >= 0 ? "wt-pos" : "wt-neg"
                      }
                      data-testid={`sol-pnl-${tok.mint}`}
                    >
                      {`Avg ${formatPrice(pnlRow.avgEntryUsd)} · Cost $${(pnlRow.netPosition * pnlRow.costBasisUsd).toFixed(2)} · uPnL ${pnlRow.unrealizedPnlUsd >= 0 ? "+" : "-"}$${Math.abs(pnlRow.unrealizedPnlUsd).toFixed(2)} (${pnlRow.unrealizedPnlPct >= 0 ? "+" : ""}${pnlRow.unrealizedPnlPct.toFixed(1)}%)`}
                    </span>
                  ) : null}
                  {sellable && onQuickSellSolanaToken && (
                    <span className="trd-sol-sell-group">
                      {[25, 50, 100].map((pct) => (
                        <button
                          key={pct}
                          type="button"
                          className="trade-mini-btn"
                          data-testid={`sol-holding-sell-${pct}-${tok.mint}`}
                          disabled={tradeBusy}
                          onClick={() => onQuickSellSolanaToken(tok.mint, pct)}
                        >
                          {`${t("Sell")} ${pct}%`}
                        </button>
                      ))}
                    </span>
                  )}
                </div>
              </div>
            );
          })}
          {!solanaBalance?.tokens?.length &&
            (solanaPnL?.holdings ?? [])
              .filter(
                (h) => h.mint !== "So11111111111111111111111111111111111111112",
              )
              .map((h) => (
                <div
                  className="wt-hairline-row"
                  key={`pnl-${h.mint}`}
                  data-testid={`sol-pnl-${h.mint}`}
                >
                  <span className="mono">
                    {`${h.symbol || h.mint.slice(0, 6)} · ${h.netPosition.toFixed(4)}`}
                  </span>
                  <div className="trade-desk-actions mono">
                    <span
                      className={h.unrealizedPnlUsd >= 0 ? "wt-pos" : "wt-neg"}
                    >
                      {`Avg ${formatPrice(h.avgEntryUsd)} · Cost $${(h.netPosition * h.costBasisUsd).toFixed(2)} · uPnL ${h.unrealizedPnlUsd >= 0 ? "+" : "-"}$${Math.abs(h.unrealizedPnlUsd).toFixed(2)} (${h.unrealizedPnlPct >= 0 ? "+" : ""}${h.unrealizedPnlPct.toFixed(1)}%)`}
                    </span>
                  </div>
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
                    {tr.engine === "onchain_jupiter_v1" ||
                    tr.engine === "onchain_jupiter_recurring"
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
          hlNetwork={hlNetwork}
          symbol={symbol}
          interval={interval}
          tab={orderflowTab}
          streamClient={streamClient}
          crosshairBus={crosshairBus}
          syncCrosshair={syncCrosshair}
          onChangeTab={(nextTab) => onChangeOrderflowTab?.(nextTab)}
          onPickPrice={onPickPrice}
          onSelectSymbol={
            onSelectWatchlistItem
              ? (v, sym) => onSelectWatchlistItem({ venue: v, symbol: sym })
              : undefined
          }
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
