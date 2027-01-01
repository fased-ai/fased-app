import type { VenueActions } from "./useVenueActions";
import type { TradeSession } from "./useTradeSession";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeAccountData } from "./useTradeAccountData";
import type { ChartTiles } from "./useChartTiles";
import { type SummaryRow } from "../../components/wallets/StepUpModal";
import {
  cancelHyperliquidOrdersBatch,
  cancelHyperliquidTwapOrder,
  cancelVenueAccountOrder,
  modifyHyperliquidOrder,
  type VenueOpenOrder,
} from "../../wallets";
import { isReferenceOnlyVenue, venueDisplayName } from "../../market-data";
import {
  cancelTradeOrder,
  getTradeState,
  PendingTradeSubmission,
  submitTradeOrder,
  updatePaperPositionTPSL,
  type OptimisticTradeOrder,
  selectedTradeAccount,
  type TradeOrderRequest,
} from "../../trade-engine";
export function useOrderActions(
  venueActions: VenueActions,
  session: TradeSession,
  catalogs: TradeCatalogs,
  tradeAccountData: TradeAccountData,
  chartTiles: ChartTiles,
) {
  async function handleSubmitTrade(req: TradeOrderRequest) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    const selected = selectedTradeAccount(
      session.accounts,
      session.selectedAccountId,
      req.venue,
    );
    if (
      !selected ||
      req.accountId !== selected.id ||
      req.executionMode !== selected.executionMode
    ) {
      session.setTradeError(
        session.t("Account unavailable. Select an account again."),
      );
      return;
    }
    if (
      req.executionMode === "live" &&
      isReferenceOnlyVenue(req.venue || chartTiles.activeTile?.venue || "")
    ) {
      session.setTradeError(session.t("Read-only reference feed"));
      return;
    }
    session.setTradeBusy(true);
    session.setSubmittingOrder(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctLower = (req.accountId || "").trim().toLowerCase();
    const normReqVenue = req.venue.trim().toLowerCase();
    const isHlCustodyLive =
      req.executionMode === "live" &&
      normReqVenue === "hyperliquid" &&
      acctLower.startsWith("venue:");
    const isLighterCustodyLive =
      req.executionMode === "live" &&
      normReqVenue === "lighter" &&
      acctLower.startsWith("venue:");
    const stepAction = isLighterCustodyLive
      ? "lighter-sign"
      : isHlCustodyLive
        ? "hyperliquid-sign"
        : "execute";
    const stepTarget =
      isHlCustodyLive || isLighterCustodyLive
        ? (req.accountId || "").trim().slice("venue:".length)
        : req.accountId?.startsWith("@wallet:")
          ? req.accountId.slice("@wallet:".length)
          : `trade:${req.venue}`;
    const acctLabel =
      session.selectedVenueAccount?.name ||
      session.accounts.find((a) => a.id === req.accountId)?.label ||
      req.accountId ||
      session.t("Paper");
    const orderSummary: SummaryRow[] = [
      { label: session.t("Account"), value: acctLabel },
      { label: session.t("Venue"), value: venueDisplayName(req.venue) },
      { label: session.t("Symbol"), value: req.symbol, mono: true },
      {
        label: session.t("Order"),
        value: `${session.t(req.side === "buy" ? "Buy" : "Sell")} ${req.quantity} (${(req.strategy || "market").toUpperCase()})`,
        mono: true,
      },
      ...(req.entryPrice && req.entryPrice > 0
        ? [
            {
              label: session.t("Entry price"),
              value: String(req.entryPrice),
              mono: true,
            },
          ]
        : []),
    ];
    try {
      const payloadReq: TradeOrderRequest =
        isHlCustodyLive && session.activeHlVault && !req.vaultAddress
          ? { ...req, vaultAddress: session.activeHlVault }
          : req;
      await session.stepUp.runWithStepUp(
        stepAction,
        stepTarget,
        async (stepUpToken) => {
          const strat = payloadReq.strategy || "market";
          let tempId: string | null = null;
          if (strat !== "market") {
            tempId = `opt-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
            const optEntry: OptimisticTradeOrder = {
              tempId,
              venue: payloadReq.venue,
              symbol: payloadReq.symbol,
              side: payloadReq.side,
              orderType: strat.toUpperCase(),
              price: payloadReq.entryPrice || payloadReq.triggerPrice || 0,
              size: payloadReq.quantity,
              flags: [
                payloadReq.timeInForce || "",
                payloadReq.reduceOnly ? "RO" : "",
              ]
                .filter(Boolean)
                .join(" · "),
              createdAt: Date.now(),
            };
            session.setOptimisticOrders((prev) => [optEntry, ...prev]);
          }
          try {
            try {
              await submitTradeOrder(session.core, payloadReq, stepUpToken);
            } catch (error) {
              if (!(error instanceof PendingTradeSubmission)) throw error;
              session.pushNotification({
                source: "trade",
                category: "order",
                tone: "warn",
                styleOverride: "toast",
                title: session.t("Pending verification"),
                detail:
                  acctLabel +
                  " · " +
                  req.symbol +
                  " · " +
                  session.t("Check orders and fills before submitting again."),
                actionLabel: session.t("Orders & fills"),
                onAction: () => {
                  session.setActiveBottomDockTab(
                    strat === "market" ? "fills" : "orders",
                  );
                  void catalogs.refreshTrade();
                },
              });
              return;
            }
            await catalogs.refreshTrade();
            if (session.selectedVenueAccount) {
              await tradeAccountData.refreshVenueAccountState(
                session.selectedVenueAccount.id,
              );
            }
            session.broadcastBusRef.current?.post({
              type: "refresh_orders",
              reason: "order",
            });
          } finally {
            if (tempId) {
              session.setOptimisticOrders((prev) =>
                prev.filter((o) => o.tempId !== tempId),
              );
            }
          }
        },
        undefined,
        undefined,
        orderSummary,
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error
          ? err.message
          : session.t("Trade submission failed"),
      );
    } finally {
      session.setSubmittingOrder(false);
      session.setTradeBusy(false);
    }
  }

  async function handleCancelVenueOrder(
    acctId: string,
    orderId: string,
    sym: string,
  ) {
    if (session.core.mode !== "ready" || session.pendingCancelIds.has(orderId))
      return;
    session.setPendingCancelIds((prev) => {
      const next = new Set(prev);
      next.add(orderId);
      return next;
    });
    session.setTradeError("");
    try {
      await cancelVenueAccountOrder(
        session.core,
        acctId,
        orderId,
        sym,
        session.activeHlVault || undefined,
      );
      await Promise.all([
        tradeAccountData.refreshVenueAccountState(acctId),
        catalogs.refreshTrade(),
      ]);
      session.broadcastBusRef.current?.post({
        type: "refresh_orders",
        reason: "order",
      });
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Cancel failed"),
      );
    } finally {
      session.setPendingCancelIds((prev) => {
        if (!prev.has(orderId)) return prev;
        const next = new Set(prev);
        next.delete(orderId);
        return next;
      });
    }
  }

  async function handleModifyVenueOrder(
    order: VenueOpenOrder,
    nextPrice: number,
    nextSize: number,
  ) {
    if (
      session.core.mode !== "ready" ||
      !session.selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctId = session.selectedVenueAccount.id;
    const summary: SummaryRow[] = [
      {
        label: session.t("Account"),
        value: session.selectedVenueAccount.name,
      },
      { label: session.t("Symbol"), value: order.symbol, mono: true },
      {
        label: session.t("Modify"),
        value: `${nextSize} @ ${nextPrice}`,
        mono: true,
      },
    ];
    try {
      await session.stepUp.runWithStepUp(
        session.activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          const tifRaw = (order.timeInForce || "").trim().toLowerCase();
          const tif: "Gtc" | "Ioc" | "Alo" =
            tifRaw === "alo" ? "Alo" : tifRaw === "ioc" ? "Ioc" : "Gtc";
          await modifyHyperliquidOrder(
            session.core,
            acctId,
            order.orderId,
            {
              symbol: order.symbol,
              side: order.side === "sell" ? "sell" : "buy",
              price: nextPrice,
              size: nextSize,
              timeInForce: tif,
              reduceOnly: order.reduceOnly,
              ...(session.activeHlVault
                ? { vaultAddress: session.activeHlVault }
                : {}),
            },
            stepUpToken,
          );
          session.setTradeNotice(`${session.t("Modified")} ${order.symbol}`);
          await Promise.all([
            tradeAccountData.refreshVenueAccountState(acctId),
            catalogs.refreshTrade(),
          ]);
          session.broadcastBusRef.current?.post({
            type: "refresh_orders",
            reason: "order",
          });
        },
        undefined,
        undefined,
        summary,
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Modify failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleEditPositionTPSL(pos: {
    source: "paper" | "venue";
    positionId?: string;
    venue: string;
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    tpPrice?: number;
    slPrice?: number;
    leverage?: number;
    marginMode?: "isolated" | "cross";
  }) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    const closeSide: "buy" | "sell" = pos.side === "buy" ? "sell" : "buy";
    if (pos.source === "venue" && session.selectedVenueAccount) {
      const existingPosTpsl = session.venueOrders.filter(
        (o) =>
          o.isPositionTpsl &&
          o.symbol.trim().toUpperCase() === pos.symbol.trim().toUpperCase(),
      );
      if (existingPosTpsl.length > 0) {
        const acctId = session.selectedVenueAccount.id;
        await cancelHyperliquidOrdersBatch(session.core, acctId, {
          cancels: existingPosTpsl
            .map((o) => ({
              symbol: o.symbol,
              orderId: Number(o.orderId),
            }))
            .filter((c) => Number.isFinite(c.orderId) && c.orderId > 0),
          ...(session.activeHlVault
            ? { vaultAddress: session.activeHlVault }
            : {}),
        });
      }
      const batchOrders: Array<{
        symbol: string;
        side: "buy" | "sell";
        quantity: number;
        price?: number;
        orderType?: string;
        leverage?: number;
        marginMode?: "isolated" | "cross";
        reduceOnly?: boolean;
        timeInForce?: string;
        triggerPrice?: number;
        triggerIsMarket?: boolean;
        tpsl?: "tp" | "sl";
      }> = [];
      if (pos.tpPrice && pos.tpPrice > 0) {
        batchOrders.push({
          symbol: pos.symbol,
          side: closeSide,
          quantity: pos.quantity,
          price: pos.tpPrice,
          orderType: "trigger",
          leverage: pos.leverage,
          marginMode: pos.marginMode,
          reduceOnly: true,
          timeInForce: "Gtc",
          triggerPrice: pos.tpPrice,
          triggerIsMarket: true,
          tpsl: "tp",
        });
      }
      if (pos.slPrice && pos.slPrice > 0) {
        batchOrders.push({
          symbol: pos.symbol,
          side: closeSide,
          quantity: pos.quantity,
          price: pos.slPrice,
          orderType: "trigger",
          leverage: pos.leverage,
          marginMode: pos.marginMode,
          reduceOnly: true,
          timeInForce: "Gtc",
          triggerPrice: pos.slPrice,
          triggerIsMarket: true,
          tpsl: "sl",
        });
      }
      if (batchOrders.length > 0) {
        await venueActions.handleSubmitHyperliquidBatch({
          grouping: "positionTpsl",
          vaultAddress: session.activeHlVault || undefined,
          orders: batchOrders,
        });
      } else if (existingPosTpsl.length > 0) {
        session.setTradeNotice(`${session.t("TP/SL cleared")}: ${pos.symbol}`);
        await tradeAccountData.refreshVenueAccountState(
          session.selectedVenueAccount.id,
        );
      }
      return;
    }

    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      const targetId = pos.positionId || pos.symbol;
      await updatePaperPositionTPSL(session.core, targetId, {
        ...(pos.slPrice !== undefined ? { stopPrice: pos.slPrice } : {}),
        ...(pos.tpPrice !== undefined ? { targetPrice: pos.tpPrice } : {}),
      });
      session.setTradeNotice(`${session.t("TP/SL updated")}: ${pos.symbol}`);
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Failed to set TP/SL"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleCancelTwapOrder(twapId: number, symbol: string) {
    if (
      session.core.mode !== "ready" ||
      !session.selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctId = session.selectedVenueAccount.id;
    try {
      await session.stepUp.runWithStepUp(
        session.activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          void stepUpToken;
          await cancelHyperliquidTwapOrder(
            session.core,
            acctId,
            twapId,
            symbol,
            session.activeHlVault || undefined,
          );
          session.setTradeNotice(`${session.t("Cancelled TWAP")} #${twapId}`);
          await tradeAccountData.refreshVenueAccountState(acctId);
          await tradeAccountData.refreshVenueHistoryTabs(
            acctId,
            "twap",
            session.activeHlVault,
          );
        },
        undefined,
        undefined,
        [
          {
            label: session.t("Account"),
            value: session.selectedVenueAccount.name,
          },
          {
            label: session.t("TWAP ID"),
            value: String(twapId),
            mono: true,
          },
          { label: session.t("Symbol"), value: symbol, mono: true },
        ],
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("TWAP cancel failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleCancelAllOrders() {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    if (session.selectedVenueAccount || session.selectedAccountId !== "paper") {
      if (session.selectedVenueAccount && session.venueOrders.length > 0)
        await venueActions.handleCancelAllVenueOrders();
      return;
    }
    const resting = (session.trade?.plans ?? []).filter(
      (pl) =>
        pl.simulated &&
        (!pl.executionMode || pl.executionMode === "paper") &&
        (!pl.accountId || pl.accountId === "paper") &&
        pl.status === "active" &&
        pl.strategy === "limit" &&
        !pl.filledQty &&
        !pl.reduceOnly &&
        !pl.triggerPrice &&
        !pl.tpsl &&
        !pl.stopOrderId &&
        !pl.takeProfitLegs?.length,
    );
    if (!resting.length) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      const results = await Promise.allSettled(
        resting.map(async (pl) => {
          if (!pl.cancelRevision) throw new Error("missing revision");
          return cancelTradeOrder(session.core, pl.id, pl.cancelRevision);
        }),
      );
      const epoch = ++session.tradeReqRef.current;
      const snap = await getTradeState(session.core);
      if (session.mountedRef.current && epoch === session.tradeReqRef.current)
        session.setTrade({ ...snap, readEpoch: epoch });
      const ids = new Set(resting.map((p) => p.id));
      if (
        results.some(
          (r) => r.status === "rejected" || r.value.status !== "cancelled",
        ) ||
        snap.plans.some((p) => ids.has(p.id) && p.status === "active")
      )
        session.setTradeError(session.t("Cancel all failed"));
      else session.setTradeNotice(session.t("Cancelled open orders"));
      session.broadcastBusRef.current?.post({
        type: "refresh_orders",
        reason: "order",
      });
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Cancel all failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  return {
    handleSubmitTrade,
    handleCancelVenueOrder,
    handleModifyVenueOrder,
    handleEditPositionTPSL,
    handleCancelTwapOrder,
    handleCancelAllOrders,
  };
}
export type OrderActions = ReturnType<typeof useOrderActions>;
