import type { TradeSession } from "./useTradeSession";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeAccountData } from "./useTradeAccountData";
import { type SummaryRow } from "../../components/wallets/StepUpModal";
import {
  discoverBrowserEvmProviders,
  extractWalletErrorMessage,
  signEip712WithBrowserWallet,
  signPersonalMessageWithBrowserWallet,
} from "../../components/wallets/browser-evm-signer";
import {
  cancelHyperliquidOrdersBatch,
  closeHyperliquidPosition,
  approveLighterIntegrator,
  approveVenueBuilderFee,
  changeLighterAccountTier,
  reverseHyperliquidPosition,
  scheduleHyperliquidCancel,
  submitHyperliquidBatchOrder,
  submitHyperliquidTwapOrder,
  updateHyperliquidIsolatedMargin,
  updateHyperliquidLeverage,
  type VenueAccountPublic,
  type VenuePosition,
} from "../../wallets";
export function useVenueActions(
  session: TradeSession,
  catalogs: TradeCatalogs,
  tradeAccountData: TradeAccountData,
) {
  const { selectedVenueAccount } = session;
  async function handleCloseVenuePosition(
    pos: VenuePosition,
    quantity?: number,
  ) {
    if (
      session.core.mode !== "ready" ||
      !selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    const isPartial =
      typeof quantity === "number" && quantity > 0 && quantity < pos.quantity;
    const summary: SummaryRow[] = [
      { label: session.t("Account"), value: selectedVenueAccount.name },
      { label: session.t("Symbol"), value: pos.symbol, mono: true },
      {
        label: session.t("Action"),
        value: `${session.t(isPartial ? "Partial close" : "Close")} ${pos.side.toUpperCase()} ${isPartial ? quantity : pos.quantity}`,
        mono: true,
      },
    ];
    try {
      await session.stepUp.runWithStepUp(
        session.activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          const out = await closeHyperliquidPosition(
            session.core,
            acctId,
            {
              symbol: pos.symbol,
              ...(isPartial ? { quantity } : {}),
              ...(session.activeHlVault
                ? { vaultAddress: session.activeHlVault }
                : {}),
            },
            stepUpToken,
          );
          session.setTradeNotice(
            `${session.t("Closed")} ${pos.symbol}${out.receipt?.VenueOrderID ? ` (${out.receipt.VenueOrderID})` : ""}`,
          );
          await tradeAccountData.refreshVenueAccountState(acctId);
          await tradeAccountData.refreshVenueHistoryTabs(
            acctId,
            session.activeBottomDockTab,
            session.activeHlVault,
          );
          await catalogs.refreshTrade();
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
        err instanceof Error ? err.message : session.t("Close position failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleReverseVenuePosition(pos: VenuePosition) {
    if (
      session.core.mode !== "ready" ||
      !selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    const summary: SummaryRow[] = [
      { label: session.t("Account"), value: selectedVenueAccount.name },
      { label: session.t("Symbol"), value: pos.symbol, mono: true },
      {
        label: session.t("Action"),
        value: `${session.t("Reverse")} ${pos.side.toUpperCase()} ${pos.quantity}`,
        mono: true,
      },
    ];
    try {
      await session.stepUp.runWithStepUp(
        session.activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          const out = await reverseHyperliquidPosition(
            session.core,
            acctId,
            {
              symbol: pos.symbol,
              ...(session.activeHlVault
                ? { vaultAddress: session.activeHlVault }
                : {}),
            },
            stepUpToken,
          );
          if (!out.reversed && out.nextStepUp) {
            const leg2 = out.nextStepUp;
            await tradeAccountData.refreshVenueAccountState(acctId);
            const openSummary: SummaryRow[] = [
              {
                label: session.t("Account"),
                value: selectedVenueAccount.name,
              },
              {
                label: session.t("Symbol"),
                value: pos.symbol,
                mono: true,
              },
              {
                label: session.t("Action"),
                value: session.t("Confirm opposite leg"),
                mono: true,
              },
            ];
            await session.stepUp.runWithStepUp(
              leg2.action || session.activeVenueSignAction,
              leg2.walletId || acctId,
              async (openTok) => {
                await reverseHyperliquidPosition(
                  session.core,
                  acctId,
                  {
                    symbol: pos.symbol,
                    prepareId: leg2.prepareId,
                    ...(session.activeHlVault
                      ? { vaultAddress: session.activeHlVault }
                      : {}),
                  },
                  openTok,
                );
                session.setTradeNotice(
                  `${session.t("Reversed")} ${pos.symbol}`,
                );
                await tradeAccountData.refreshVenueAccountState(acctId);
                await catalogs.refreshTrade();
              },
              undefined,
              leg2.bindingDigest,
              openSummary,
            );
            return;
          }
          session.setTradeNotice(`${session.t("Reversed")} ${pos.symbol}`);
          await tradeAccountData.refreshVenueAccountState(acctId);
          await catalogs.refreshTrade();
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
        err instanceof Error
          ? err.message
          : session.t("Reverse position failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleApproveBuilderFee(acct: VenueAccountPublic) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      const browserProviders = await discoverBrowserEvmProviders();
      if (browserProviders.length > 0 && acct.mainAddress) {
        const picked = await session.resolveBrowserProvider(
          acct.mainAddress,
          browserProviders,
        );
        if (picked) {
          const prep = await approveVenueBuilderFee(session.core, acct.id, {});
          if (prep.typedData && prep.nonce) {
            const { r, s, v } = await signEip712WithBrowserWallet({
              expectedAddress: acct.mainAddress,
              network: acct.network,
              typedData: prep.typedData,
              provider: picked.provider,
              providerName: picked.name,
            });
            const sub = await approveVenueBuilderFee(session.core, acct.id, {
              nonce: prep.nonce,
              r,
              s,
              v,
            });
            session.setVenueAccounts((prev) =>
              prev.map((a) => (a.id === acct.id ? sub.account : a)),
            );
            session.setTradeNotice(
              sub.message || session.t("Builder fee approved"),
            );
            return;
          }
        }
      }
      // Try 1-click local Custody V2 EVM wallet if mainAddress matches, else verify on-chain.
      try {
        let localRes: Awaited<
          ReturnType<typeof approveVenueBuilderFee>
        > | null = null;
        const ok = await session.stepUp.runWithStepUp(
          "evm-sign",
          acct.id,
          async (tok) => {
            localRes = await approveVenueBuilderFee(
              session.core,
              acct.id,
              { useLocalWallet: true },
              tok,
            );
          },
        );
        if (ok && localRes) {
          const confirmed = localRes as Awaited<
            ReturnType<typeof approveVenueBuilderFee>
          >;
          session.setVenueAccounts((prev) =>
            prev.map((a) => (a.id === acct.id ? confirmed.account : a)),
          );
          session.setTradeNotice(
            confirmed.message || session.t("Builder fee approved"),
          );
          return;
        }
      } catch {
        // No matching local EVM wallet; fall through to live on-chain maxBuilderFee verification.
      }
      const res = await approveVenueBuilderFee(session.core, acct.id, {
        verifyOnchainOnly: true,
      });
      session.setVenueAccounts((prev) =>
        prev.map((a) => (a.id === acct.id ? res.account : a)),
      );
      session.setTradeNotice(res.message || session.t("Builder fee verified"));
    } catch (err) {
      session.setTradeError(
        extractWalletErrorMessage(
          err,
          session.t("Could not verify builder fee"),
        ),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleChangeLighterTier(
    acct: VenueAccountPublic,
    tier: "plus" | "advanced",
  ) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      const res = await changeLighterAccountTier(session.core, acct.id, tier);
      session.setVenueAccounts((prev) =>
        prev.map((a) => (a.id === acct.id ? res.account : a)),
      );
      session.setTradeNotice(
        res.message ||
          `${session.t("Account tier")}: ${tier === "advanced" ? "Advanced" : "Plus"}`,
      );
    } catch (err) {
      session.setTradeError(
        extractWalletErrorMessage(
          err,
          session.t("Could not switch Lighter tier"),
        ),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleApproveLighterIntegrator(acct: VenueAccountPublic) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      const browserProviders = await discoverBrowserEvmProviders();
      if (browserProviders.length > 0 && acct.mainAddress) {
        const picked = await session.resolveBrowserProvider(
          acct.mainAddress,
          browserProviders,
        );
        if (picked) {
          let approvedRes: Awaited<
            ReturnType<typeof approveLighterIntegrator>
          > | null = null;
          const ok = await session.stepUp.runWithStepUp(
            "lighter-sign",
            acct.id,
            async (tok) => {
              const prep = await approveLighterIntegrator(
                session.core,
                acct.id,
                { useLocalWallet: false },
                tok,
              );
              if (prep.submitted) {
                approvedRes = prep;
                return;
              }
              if (!prep.prepareId || !prep.messageToSign) {
                throw new Error(
                  session.t("Could not prepare Lighter integrator challenge"),
                );
              }
              const { signature: l1Sig } =
                await signPersonalMessageWithBrowserWallet({
                  expectedAddress: acct.mainAddress,
                  message: prep.messageToSign,
                  provider: picked.provider,
                  providerName: picked.name,
                });
              approvedRes = await approveLighterIntegrator(
                session.core,
                acct.id,
                {
                  prepareId: prep.prepareId,
                  l1Sig,
                },
              );
            },
          );
          if (ok && approvedRes) {
            const done = approvedRes as Awaited<
              ReturnType<typeof approveLighterIntegrator>
            >;
            session.setVenueAccounts((prev) =>
              prev.map((a) => (a.id === acct.id ? done.account : a)),
            );
            session.setTradeNotice(
              done.message || session.t("Lighter integrator approved"),
            );
            return;
          }
          return;
        }
      }
      // Fallback: 1-click local Custody V2 EVM wallet if mainAddress matches; otherwise open Wallets -> API Wallets.
      let localRes: Awaited<
        ReturnType<typeof approveLighterIntegrator>
      > | null = null;
      const ok = await session.stepUp.runWithStepUp(
        "lighter-sign",
        acct.id,
        async (tok) => {
          localRes = await approveLighterIntegrator(
            session.core,
            acct.id,
            { useLocalWallet: true },
            tok,
          );
        },
      );
      if (ok && localRes) {
        const done = localRes as Awaited<
          ReturnType<typeof approveLighterIntegrator>
        >;
        session.setVenueAccounts((prev) =>
          prev.map((a) => (a.id === acct.id ? done.account : a)),
        );
        session.setTradeNotice(
          done.message || session.t("Lighter integrator approved"),
        );
      }
    } catch (err) {
      session.setTradeError(
        extractWalletErrorMessage(
          err,
          session.t("Could not approve Lighter integrator"),
        ),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleUpdateHyperliquidLeverage(req: {
    symbol: string;
    leverage: number;
    marginMode: "isolated" | "cross";
  }) {
    if (
      session.core.mode !== "ready" ||
      !selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    const summary: SummaryRow[] = [
      { label: session.t("Account"), value: selectedVenueAccount.name },
      { label: session.t("Symbol"), value: req.symbol, mono: true },
      {
        label: session.t("Leverage"),
        value: `${req.leverage}x · ${req.marginMode}`,
        mono: true,
      },
    ];
    try {
      await session.stepUp.runWithStepUp(
        session.activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          await updateHyperliquidLeverage(
            session.core,
            acctId,
            {
              ...req,
              ...(session.activeHlVault
                ? { vaultAddress: session.activeHlVault }
                : {}),
            },
            stepUpToken,
          );
          session.setTradeNotice(
            `${session.t("Leverage updated")}: ${req.symbol} ${req.leverage}x (${req.marginMode})`,
          );
          await tradeAccountData.refreshVenueAccountState(acctId);
        },
        undefined,
        undefined,
        summary,
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error
          ? err.message
          : session.t("Leverage update failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleSubmitHyperliquidBatch(req: {
    grouping?: "na" | "normalTpsl" | "positionTpsl";
    vaultAddress?: string;
    orders: Array<{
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
    }>;
  }) {
    if (
      session.core.mode !== "ready" ||
      !selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    try {
      await session.stepUp.runWithStepUp(
        session.activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          await submitHyperliquidBatchOrder(
            session.core,
            acctId,
            req,
            stepUpToken,
          );
          session.setTradeNotice(
            `${session.t("Batch order submitted")} (${req.orders.length})`,
          );
          await tradeAccountData.refreshVenueAccountState(
            acctId,
            session.activeHlVault,
          );
        },
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error
          ? err.message
          : session.t("Trade submission failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleSubmitHyperliquidTwap(req: {
    symbol: string;
    side: "buy" | "sell";
    quantity: number;
    minutes: number;
    randomize?: boolean;
    reduceOnly?: boolean;
    leverage?: number;
    marginMode?: "isolated" | "cross";
    vaultAddress?: string;
  }) {
    if (
      session.core.mode !== "ready" ||
      !selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    try {
      await session.stepUp.runWithStepUp(
        session.activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          await submitHyperliquidTwapOrder(
            session.core,
            acctId,
            req,
            stepUpToken,
          );
          session.setTradeNotice(
            `${session.t("TWAP order submitted")}: ${req.symbol} (${req.minutes}m)`,
          );
          await tradeAccountData.refreshVenueAccountState(
            acctId,
            session.activeHlVault,
          );
        },
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error
          ? err.message
          : session.t("Trade submission failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleCancelAllVenueOrders() {
    if (
      session.core.mode !== "ready" ||
      !selectedVenueAccount ||
      session.venueOrders.length === 0 ||
      session.tradeBusy
    ) {
      return;
    }
    const restingOrders = session.venueOrders.filter(
      (o) => !o.isTrigger && !o.isPositionTpsl,
    );
    if (restingOrders.length === 0) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await cancelHyperliquidOrdersBatch(
        session.core,
        selectedVenueAccount.id,
        {
          vaultAddress: session.activeHlVault || undefined,
          cancels: restingOrders
            .map((o) => ({
              symbol: o.symbol,
              orderId: Number.parseInt(o.orderId, 10) || 0,
            }))
            .filter((c) => c.orderId > 0),
        },
      );
      session.setTradeNotice(session.t("Orders cancelled"));
      await Promise.all([
        tradeAccountData.refreshVenueAccountState(
          selectedVenueAccount.id,
          session.activeHlVault,
        ),
        catalogs.refreshTrade(),
      ]);
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Cancel failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleUpdateIsolatedMargin(
    pos: VenuePosition,
    deltaUsd: number,
  ) {
    if (
      session.core.mode !== "ready" ||
      !selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    const acctId = selectedVenueAccount.id;
    try {
      await session.stepUp.runWithStepUp(
        session.activeVenueSignAction,
        acctId,
        async (stepUpToken) => {
          await updateHyperliquidIsolatedMargin(
            session.core,
            acctId,
            {
              symbol: pos.symbol,
              side: pos.side,
              deltaUsd,
              vaultAddress: session.activeHlVault || undefined,
            },
            stepUpToken,
          );
          session.setTradeNotice(
            `${session.t("Isolated margin updated")}: ${pos.symbol} (${deltaUsd > 0 ? "+" : ""}${deltaUsd} USDC)`,
          );
          await tradeAccountData.refreshVenueAccountState(
            acctId,
            session.activeHlVault,
          );
        },
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error
          ? err.message
          : session.t("Isolated margin update failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleScheduleHyperliquidCancel(delaySec: number) {
    if (
      session.core.mode !== "ready" ||
      !selectedVenueAccount ||
      session.tradeBusy
    )
      return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      const timeMs = delaySec > 0 ? Date.now() + delaySec * 1000 : 0;
      await scheduleHyperliquidCancel(
        session.core,
        selectedVenueAccount.id,
        timeMs,
        session.activeHlVault || undefined,
      );
      session.setHlDmsExpiresAtMs(timeMs > 0 ? timeMs : 0);
      session.setTradeNotice(
        timeMs > 0
          ? session.t("Dead-man's switch armed (auto-renewing)")
          : session.t("Dead-man's switch cleared"),
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Action failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  return {
    handleCloseVenuePosition,
    handleReverseVenuePosition,
    handleApproveBuilderFee,
    handleChangeLighterTier,
    handleApproveLighterIntegrator,
    handleUpdateHyperliquidLeverage,
    handleSubmitHyperliquidBatch,
    handleSubmitHyperliquidTwap,
    handleCancelAllVenueOrders,
    handleUpdateIsolatedMargin,
    handleScheduleHyperliquidCancel,
  };
}
export type VenueActions = ReturnType<typeof useVenueActions>;
