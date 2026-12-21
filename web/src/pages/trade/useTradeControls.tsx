import type { OrderActions } from "./useOrderActions";
import type { TradeSession } from "./useTradeSession";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeAccountData } from "./useTradeAccountData";
import type { ChartTiles } from "./useChartTiles";
import {
  setVenueAccountLiveTrading,
  updateMainnetLiveStatus,
} from "../../wallets";
import {
  cancelTradeOrder,
  closePaperPosition,
  deleteTradeBot,
  evaluateSolanaTriggers,
  evaluateTradeOrders,
  resetPaperAccount,
  reversePaperPosition,
  setGlobalKillSwitch,
  setTradeBotStatus,
  updatePaperAccount,
  type TradePaperAccountUpdate,
} from "../../trade-engine";
export function useTradeControls(
  orderActions: OrderActions,
  session: TradeSession,
  catalogs: TradeCatalogs,
  tradeAccountData: TradeAccountData,
  chartTiles: ChartTiles,
) {
  async function handleCancelTrade(id: string) {
    if (session.core.mode !== "ready" || session.pendingCancelIds.has(id))
      return;
    session.setPendingCancelIds((prev) => {
      const next = new Set(prev);
      next.add(id);
      return next;
    });
    session.setTradeError("");
    try {
      await cancelTradeOrder(session.core, id);
      await Promise.all([
        catalogs.refreshTrade(),
        session.selectedVenueAccount
          ? tradeAccountData.refreshVenueAccountState(
              session.selectedVenueAccount.id,
              session.activeHlVault,
            )
          : Promise.resolve(),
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
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    }
  }

  async function handleLimitPartialClose(pos: {
    source: "paper" | "venue";
    positionId?: string;
    venue: string;
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    limitPrice: number;
    leverage?: number;
    marginMode?: "isolated" | "cross";
  }) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    if (!(pos.quantity > 0 && pos.limitPrice > 0)) return;
    const closeSide: "buy" | "sell" = pos.side === "buy" ? "sell" : "buy";
    await orderActions.handleSubmitTrade({
      venue: pos.venue,
      symbol: pos.symbol,
      interval: chartTiles.activeTile?.interval ?? "1h",
      mode: "manual",
      strategy: "limit",
      side: closeSide,
      quantity: pos.quantity,
      entryPrice: pos.limitPrice,
      leverage: pos.leverage,
      marginMode: pos.marginMode,
      reduceOnly: true,
      timeInForce: "Gtc",
      accountId: session.selectedAccountId,
      executionMode: pos.source === "venue" ? "live" : "paper",
      ...(pos.source === "venue" && session.activeHlVault
        ? { vaultAddress: session.activeHlVault }
        : {}),
    });
  }

  async function handleEnableSelectedWalletLive() {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      if (
        session.selectedVenueAccount &&
        session.selectedVenueAccount.network === "mainnet"
      ) {
        const acct = session.selectedVenueAccount;
        await session.stepUp.runWithStepUp(
          "custody-mainnet-toggle",
          "*",
          async (tok) => {
            const res = await setVenueAccountLiveTrading(
              session.core,
              acct.id,
              true,
              tok,
            );
            session.setMainnetLiveEnabled(Boolean(res.mainnetLiveEnabled));
            session.setMainnetLiveForbidden(Boolean(res.mainnetLiveForbidden));
            session.setVenueAccounts((prev) =>
              prev.map((a) => (a.id === res.account.id ? res.account : a)),
            );
            window.dispatchEvent(new Event("fased:mainnet-live-changed"));
            session.setTradeNotice(
              `${acct.name}: ${session.t("Live trading enabled")}`,
            );
          },
          undefined,
          undefined,
          [
            { label: session.t("Wallet"), value: acct.name },
            {
              label: session.t("Network"),
              value: session.t("Mainnet"),
            },
          ],
        );
      } else if (session.selectedAccountId.startsWith("@wallet:")) {
        const wid = session.selectedAccountId.slice("@wallet:".length);
        const solW = session.solanaWallets.find((w) => w.id === wid);
        await session.stepUp.runWithStepUp(
          "custody-mainnet-toggle",
          "*",
          async (tok) => {
            const next = await updateMainnetLiveStatus(session.core, true, tok);
            session.setMainnetLiveEnabled(Boolean(next.mainnetLiveEnabled));
            session.setMainnetLiveForbidden(Boolean(next.mainnetLiveForbidden));
            window.dispatchEvent(new Event("fased:mainnet-live-changed"));
            session.setTradeNotice(
              `${solW?.name || session.t("Solana")}: ${session.t("Live trading enabled")}`,
            );
          },
          undefined,
          undefined,
          [
            {
              label: session.t("Wallet"),
              value: solW?.name || session.t("Solana"),
            },
            {
              label: session.t("Network"),
              value: session.t("Mainnet"),
            },
          ],
        );
      }
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Update failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleEvaluateTrades() {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      const tasks: Array<Promise<unknown>> = [
        evaluateTradeOrders(session.core),
        evaluateSolanaTriggers(session.core).catch(() => null),
      ];
      if (session.selectedVenueAccount) {
        tasks.push(
          tradeAccountData
            .refreshVenueAccountState(session.selectedVenueAccount.id)
            .catch(() => null),
          tradeAccountData
            .refreshVenueHistoryTabs(
              session.selectedVenueAccount.id,
              session.activeBottomDockTab,
              session.activeHlVault,
            )
            .catch(() => null),
        );
      }
      if (session.selectedAccountId.startsWith("@wallet:")) {
        session.setSwapMarkerRefreshNonce((n) => n + 1);
      }
      await Promise.all(tasks);
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Evaluation failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleToggleKill(active: boolean) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      if (active) {
        await setGlobalKillSwitch(
          session.core,
          true,
          "Owner halted trading in #trade",
        );
        await catalogs.refreshTrade();
        session.broadcastBusRef.current?.post({
          type: "refresh_orders",
          reason: "kill_switch",
        });
        session.setTradeNotice(session.t("Trading paused"));
        return;
      }
      const completed = await session.stepUp.runWithStepUp(
        "unfreeze",
        "global",
        async (stepUpToken) => {
          await setGlobalKillSwitch(
            session.core,
            false,
            "Owner resumed trading",
            stepUpToken,
          );
          await catalogs.refreshTrade();
          session.broadcastBusRef.current?.post({
            type: "refresh_orders",
            reason: "kill_switch",
          });
          session.setTradeNotice(session.t("Trading resumed"));
        },
        undefined,
        undefined,
        [
          {
            label: session.t("Action"),
            value: session.t("Resume trading"),
          },
        ],
      );
      if (!completed) return;
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Emergency stop failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleClosePaperPosition(idOrSym: string, quantity?: number) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await closePaperPosition(session.core, idOrSym, quantity);
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Save failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleReversePaperPosition(idOrSym: string) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await reversePaperPosition(session.core, idOrSym);
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Save failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleUpdatePaperAccount(upd: TradePaperAccountUpdate) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await updatePaperAccount(session.core, upd);
      await catalogs.refreshTrade();
      session.setTradeNotice(session.t("Paper settings saved"));
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Save failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleResetPaperAccount(initialCapitalUsd?: number) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await resetPaperAccount(session.core, initialCapitalUsd);
      await catalogs.refreshTrade();
      session.setTradeNotice(session.t("Paper account reset"));
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Save failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleBotAction(
    id: string,
    action: "start" | "pause" | "stop",
  ) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await setTradeBotStatus(session.core, id, action);
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Save failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleDeleteBot(id: string) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await deleteTradeBot(session.core, id);
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Delete failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  return {
    handleCancelTrade,
    handleLimitPartialClose,
    handleEnableSelectedWalletLive,
    handleEvaluateTrades,
    handleToggleKill,
    handleClosePaperPosition,
    handleReversePaperPosition,
    handleUpdatePaperAccount,
    handleResetPaperAccount,
    handleBotAction,
    handleDeleteBot,
  };
}
export type TradeControls = ReturnType<typeof useTradeControls>;
