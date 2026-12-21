import type { TradeSession } from "./useTradeSession";
import type { TradeCatalogs } from "./useTradeCatalogs";
import type { TradeInstruments } from "./useTradeInstruments";
import { type SummaryRow } from "../../components/wallets/StepUpModal";
import {
  executeBatchSolanaSwap,
  executeNativeWalletReview,
  quoteTradeJupiterSwap,
  type BatchSwapRequest,
  type BatchSwapResponse,
  type JupiterSwapQuoteRequest,
  type JupiterSwapQuoteResponse,
} from "../../wallets";
import { SOL_NATIVE_MINT } from "../../market-data";
import {
  cancelSolanaTrigger,
  createSolanaTrigger,
  deleteSolanaTrigger,
  reconcileSolanaTriggers,
  updateSolanaTrigger,
  type CreateSolanaTriggerRequest,
} from "../../trade-engine";
export function useSwapActions(
  session: TradeSession,
  catalogs: TradeCatalogs,
  tradeInstruments: TradeInstruments,
) {
  async function handleInstantSellSolanaToken(mint: string, pct: number) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    const tok = session.solanaBalance?.tokens?.find((tk) => tk.mint === mint);
    if (!tok || !tok.amountRaw) {
      session.setTradeError(session.t("No balance found for token"));
      return;
    }
    const walletId =
      tradeInstruments.activeSolanaWalletId &&
      tradeInstruments.activeSolanaWalletId !== "all"
        ? tradeInstruments.activeSolanaWalletId
        : session.solanaWallets.find((w) => w.custody === "native_signer")?.id;
    if (!walletId) {
      session.setTradeError(session.t("Select a Solana wallet first"));
      return;
    }
    let rawAmt = 0n;
    try {
      const full = BigInt(tok.amountRaw);
      rawAmt = pct >= 100 ? full : (full * BigInt(Math.round(pct))) / 100n;
    } catch {
      rawAmt = 0n;
    }
    if (rawAmt <= 0n) {
      session.setTradeError(session.t("Sell amount is too small"));
      return;
    }
    const targetWallet = session.solanaWallets.find((w) => w.id === walletId);
    const maxPolicySlip = targetWallet?.policy?.maxSlippageBps;
    const instantSlip =
      typeof maxPolicySlip === "number" && maxPolicySlip > 0
        ? Math.min(maxPolicySlip, 100)
        : 100;
    await handleExecuteJupiterSwap({
      walletId,
      inputMint: mint,
      outputMint: SOL_NATIVE_MINT,
      amountRaw: rawAmt.toString(),
      inputDecimals: tok.decimals,
      slippageBps: instantSlip,
    });
  }

  async function handleQuoteJupiterSwap(
    req: JupiterSwapQuoteRequest,
  ): Promise<JupiterSwapQuoteResponse | null> {
    if (session.core.mode !== "ready") return null;
    const epoch = ++session.quoteReqRef.current;
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      const res = await quoteTradeJupiterSwap(session.core, {
        ...req,
        prepareReview: false,
      });
      if (!session.mountedRef.current || epoch !== session.quoteReqRef.current)
        return null;
      return res;
    } catch (err) {
      throw err;
    }
  }

  async function handleCreateSolanaTrigger(req: CreateSolanaTriggerRequest) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      const submit = async (stepUp?: string) => {
        const created = await createSolanaTrigger(session.core, req, stepUp);
        session.setTradeNotice(
          `${session.t("Trigger armed")}: ${created.kind.toUpperCase()} (${created.inputSymbol} → ${created.outputSymbol})`,
        );
        await catalogs.refreshTrade();
      };
      if (
        req.engine === "onchain_jupiter_v1" ||
        req.engine === "onchain_jupiter_recurring"
      ) {
        await session.stepUp.runWithStepUp(
          "trigger-order",
          req.walletId,
          submit,
          undefined,
          undefined,
          [
            {
              label: session.t("Action"),
              value: session.t("Order"),
            },
          ],
        );
      } else {
        await submit();
      }
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Failed to arm trigger"),
      );
      throw err;
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleToggleSolanaTrigger(
    id: string,
    nextStatus: "active" | "paused",
  ) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await updateSolanaTrigger(session.core, id, { status: nextStatus });
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error
          ? err.message
          : session.t("Failed to update trigger"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleReconcileSolanaTriggers() {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      const res = await reconcileSolanaTriggers(session.core);
      session.setTradeNotice(
        res.updated > 0
          ? `${session.t("Synced")} ${res.updated}`
          : session.t("On-chain orders up to date"),
      );
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error
          ? err.message
          : session.t("Failed to sync triggers"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleCancelSolanaTrigger(id: string) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      const target = session.solanaTriggers.find((tr) => tr.id === id);
      const submit = async (stepUp?: string) => {
        await cancelSolanaTrigger(session.core, id, stepUp);
        await catalogs.refreshTrade();
      };
      if (
        (target?.engine === "onchain_jupiter_v1" ||
          target?.engine === "onchain_jupiter_recurring") &&
        target.walletId
      ) {
        await session.stepUp.runWithStepUp(
          "trigger-order",
          target.walletId,
          submit,
          undefined,
          undefined,
          [
            {
              label: session.t("Action"),
              value: session.t("Cancel"),
            },
          ],
        );
      } else {
        await submit();
      }
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Cancel failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleDeleteSolanaTrigger(id: string) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    try {
      await deleteSolanaTrigger(session.core, id);
      await catalogs.refreshTrade();
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Delete failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleExecuteJupiterSwap(req: JupiterSwapQuoteRequest) {
    if (session.core.mode !== "ready" || session.tradeBusy) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      const res = await quoteTradeJupiterSwap(session.core, {
        ...req,
        prepareReview: true,
      });
      const rev = res.review;
      if (!rev) {
        throw new Error(session.t("Signer review unavailable for swap"));
      }
      if (!rev.simulationOk) {
        throw new Error(
          rev.simulationError ||
            session.t("Swap simulation failed; execution blocked"),
        );
      }
      const feeSol = (Number(rev.estimatedFeeLamports || 0) / 1e9).toFixed(6);
      const summary: SummaryRow[] = [
        {
          label: session.t("Wallet"),
          value: res.walletHandle,
          mono: true,
        },
        {
          label: session.t("Swap"),
          value: `${res.amountHuman} ${res.inputSymbol} → ${res.outAmountHuman} ${res.outputSymbol}`,
          mono: true,
        },
        {
          label: session.t("Minimum received"),
          value: `${res.minOutAmountHuman} ${res.outputSymbol} (${(res.slippageBps / 100).toFixed(2)}%)`,
          mono: true,
        },
        {
          label: session.t("Network fee"),
          value: `${feeSol} SOL`,
          mono: true,
        },
      ];
      const technical: SummaryRow[] = [
        { label: "Input Mint", value: res.inputMint, mono: true },
        { label: "Output Mint", value: res.outputMint, mono: true },
        {
          label: "Estimated fee",
          value: `${rev.estimatedFeeLamports} lamports`,
          mono: true,
        },
        { label: "Tx Digest", value: rev.txDigest, mono: true },
      ];
      if (rev.simPreview) {
        session.setPendingSwapReview({ quote: res, summary, technical });
        return;
      }
      await session.stepUp.runWithStepUp(
        "execute",
        res.walletId,
        async (stepUpToken) => {
          const out = await executeNativeWalletReview(
            session.core,
            res.walletId,
            rev.id,
            stepUpToken,
          );
          session.setTradeNotice(
            `${session.t("Swap submitted")} (${out.entry.state})`,
          );
          session.setSwapMarkerRefreshNonce((n) => n + 1);
          await catalogs.refreshTrade();
        },
        undefined,
        rev.txDigest,
        summary,
        technical,
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Swap failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleConfirmPendingSwapReview() {
    if (
      !session.pendingSwapReview ||
      session.core.mode !== "ready" ||
      session.tradeBusy
    )
      return;
    const { quote: res, summary, technical } = session.pendingSwapReview;
    const rev = res.review;
    session.setPendingSwapReview(null);
    if (!rev) return;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      await session.stepUp.runWithStepUp(
        "execute",
        res.walletId,
        async (stepUpToken) => {
          const out = await executeNativeWalletReview(
            session.core,
            res.walletId,
            rev.id,
            stepUpToken,
          );
          session.setTradeNotice(
            `${session.t("Swap submitted")} (${out.entry.state})`,
          );
          session.setSwapMarkerRefreshNonce((n) => n + 1);
          await catalogs.refreshTrade();
        },
        undefined,
        rev.txDigest,
        summary,
        technical,
      );
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Swap failed"),
      );
    } finally {
      session.setTradeBusy(false);
    }
  }

  async function handleBatchSolanaSwap(
    req: BatchSwapRequest,
  ): Promise<BatchSwapResponse | null> {
    if (session.core.mode !== "ready" || session.tradeBusy) return null;
    session.setTradeBusy(true);
    session.setTradeError("");
    session.setTradeNotice("");
    try {
      if (req.dryRun) {
        const res = await executeBatchSolanaSwap(session.core, req);
        session.setTradeNotice(
          `${session.t("Batch quote")}: ${res.quoted} ${session.t("quoted")}, ${res.skipped} ${session.t("skipped")}`,
        );
        return res;
      }
      let finalRes: BatchSwapResponse | null = null;
      const summary: SummaryRow[] = [
        {
          label: session.t("Wallets"),
          value: String(req.walletIds.length),
          mono: true,
        },
        {
          label: session.t("Swap"),
          value: `${req.amountMode === "percent" ? `${req.percent ?? 0}%` : req.amountHuman || "0"} · ${req.inputMint.slice(0, 6)} → ${req.outputMint.slice(0, 6)}`,
          mono: true,
        },
      ];
      await session.stepUp.runWithStepUp(
        "execute-batch",
        "*",
        async (stepUpToken) => {
          const out = await executeBatchSolanaSwap(
            session.core,
            req,
            stepUpToken,
          );
          finalRes = out;
          session.setTradeNotice(
            `${session.t("Batch swap submitted")}: ${out.executed}/${req.walletIds.length} ${session.t("executed")}`,
          );
          session.setSwapMarkerRefreshNonce((n) => n + 1);
          await catalogs.refreshTrade();
        },
        undefined,
        undefined,
        summary,
      );
      return finalRes;
    } catch (err) {
      session.setTradeError(
        err instanceof Error ? err.message : session.t("Batch swap failed"),
      );
      return null;
    } finally {
      session.setTradeBusy(false);
    }
  }

  return {
    handleInstantSellSolanaToken,
    handleQuoteJupiterSwap,
    handleCreateSolanaTrigger,
    handleToggleSolanaTrigger,
    handleReconcileSolanaTriggers,
    handleCancelSolanaTrigger,
    handleDeleteSolanaTrigger,
    handleExecuteJupiterSwap,
    handleConfirmPendingSwapReview,
    handleBatchSolanaSwap,
  };
}
export type SwapActions = ReturnType<typeof useSwapActions>;
